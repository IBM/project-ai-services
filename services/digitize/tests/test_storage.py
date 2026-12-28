import pytest
from digitize.utils.storage import StorageManager
import digitize.utils.storage as storage_mod
from common.misc_utils import cleanup_staging_directory


@pytest.mark.unit
class TestStorageManagerPathTraversal:
    """Tests for StorageManager and staging cleanup path traversal protections."""

    def test_get_content_path_valid(self, tmp_path, monkeypatch):
        cache_dir = tmp_path / "cache"
        digitized_dir = cache_dir / "digitized"
        digitized_dir.mkdir(parents=True)
        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)

        mgr = StorageManager()
        path = mgr.get_content_path("doc-123", "json")
        assert path == digitized_dir / "doc-123.json"

    def test_get_content_path_valid_with_dots_and_uuid(self, tmp_path, monkeypatch):
        cache_dir = tmp_path / "cache"
        digitized_dir = cache_dir / "digitized"
        digitized_dir.mkdir(parents=True)
        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)

        mgr = StorageManager()
        path_dots = mgr.get_content_path("a..b", "json")
        assert path_dots == digitized_dir / "a..b.json"

        path_uuid = mgr.get_content_path("550e8400-e29b-41d4-a716-446655440000", "txt")
        assert path_uuid == digitized_dir / "550e8400-e29b-41d4-a716-446655440000.txt"

    @pytest.mark.parametrize("invalid_id", [
        "../../../victim",
        "../../opt/ai-services/victim",
        "/etc/passwd",
        "victim/file",
        "victim\\file",
        "victim*",
        ".",
        "..",
        "-leading-dash",
        "_leading-underscore",
    ])
    def test_get_content_path_rejects_path_traversal(self, invalid_id, tmp_path, monkeypatch):
        cache_dir = tmp_path / "cache"
        digitized_dir = cache_dir / "digitized"
        digitized_dir.mkdir(parents=True)
        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)

        mgr = StorageManager()
        with pytest.raises(ValueError):
            mgr.get_content_path(invalid_id, "json")

    def test_delete_document_content_by_id_does_not_escape(self, tmp_path, monkeypatch):
        cache_dir = tmp_path / "cache"
        digitized_dir = cache_dir / "digitized"
        digitized_dir.mkdir(parents=True)
        victim_dir = tmp_path / "opt" / "ai-services"
        victim_dir.mkdir(parents=True)
        victim_file = victim_dir / "victim.txt"
        victim_file.write_text("should not be deleted")

        legit_file = digitized_dir / "doc-1.json"
        legit_file.write_text("{}")

        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)
        mgr = StorageManager()

        # Attempt to delete with traversal pattern
        mgr.delete_document_content_by_id("../../../opt/ai-services/victim")
        assert victim_file.exists(), "Victim file outside digitized_dir must not be deleted"

        # Attempt to delete with wildcard traversal
        mgr.delete_document_content_by_id("../../../opt/ai-services/*")
        assert victim_file.exists(), "Victim file outside digitized_dir must not be deleted via glob wildcard"

        # Legit file deletion works
        mgr.delete_document_content_by_id("doc-1")
        assert not legit_file.exists()

    @pytest.mark.asyncio
    async def test_stage_upload_files_valid(self, tmp_path, monkeypatch):
        cache_dir = tmp_path / "cache"
        staging_dir = cache_dir / "staging"
        staging_dir.mkdir(parents=True)
        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)
        mgr = StorageManager()

        await mgr.stage_upload_files("job-123", ["test.txt"], [b"hello world"])
        staged_file = staging_dir / "job-123" / "test.txt"
        assert staged_file.exists()
        assert staged_file.read_bytes() == b"hello world"

    @pytest.mark.asyncio
    async def test_stage_upload_files_rejects_traversal_job_id(self, tmp_path, monkeypatch):
        cache_dir = tmp_path / "cache"
        staging_dir = cache_dir / "staging"
        staging_dir.mkdir(parents=True)
        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)
        mgr = StorageManager()

        victim_dir = tmp_path / "victim"
        victim_dir.mkdir(parents=True)

        with pytest.raises(ValueError):
            await mgr.stage_upload_files("../../../victim", ["file.txt"], [b"hello"])

        # Assert nothing was created in or outside the staging directory
        assert not (victim_dir / "file.txt").exists()
        assert list(staging_dir.iterdir()) == []

    def test_cleanup_staging_directory_valid(self, tmp_path):
        staging_base = tmp_path / "staging"
        job_dir = staging_base / "job-1"
        job_dir.mkdir(parents=True)
        (job_dir / "file.txt").write_text("data")

        assert cleanup_staging_directory("job-1", staging_base) is True
        assert not job_dir.exists()

    def test_cleanup_staging_directory_rejects_traversal(self, tmp_path):
        staging_base = tmp_path / "staging"
        staging_base.mkdir(parents=True)

        victim_dir = tmp_path / "victim"
        victim_dir.mkdir(parents=True)
        victim_file = victim_dir / "important.txt"
        victim_file.write_text("do not delete")

        assert cleanup_staging_directory("../victim", staging_base) is False
        assert victim_file.exists()
        assert victim_dir.exists()

    def test_storage_manager_cleanup_staging(self, tmp_path, monkeypatch):
        cache_dir = tmp_path / "cache"
        staging_dir = cache_dir / "staging"
        job_dir = staging_dir / "job-abc"
        job_dir.mkdir(parents=True)
        (job_dir / "sample.txt").write_text("content")

        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)
        mgr = StorageManager()

        mgr.cleanup_staging("job-abc")
        assert not job_dir.exists()
