import pytest
from common.validation_utils import resolve_within, safe_filename, validate_id, validate_uuid


@pytest.mark.unit
class TestValidationUtils:
    def test_validate_id_valid_cases(self):
        assert validate_id("doc-123") == "doc-123"
        assert validate_id("550e8400-e29b-41d4-a716-446655440000") == "550e8400-e29b-41d4-a716-446655440000"
        assert validate_id("a.b") == "a.b"
        assert validate_id("a..b") == "a..b"
        assert validate_id("x" * 128) == "x" * 128

    @pytest.mark.parametrize("invalid_id", [
        "",
        "x" * 129,
        "../victim",
        "../../opt/ai-services",
        "/etc/passwd",
        "doc/sub",
        "doc\\sub",
        "doc*",
        ".",
        "..",
        "-leading-dash",
        "_leading-underscore",
        ".leading-dot",
        "doc-123\n",
        "doc-123\r\n",
    ])
    def test_validate_id_invalid_cases(self, invalid_id):
        with pytest.raises(ValueError, match="Illegal identifier format"):
            validate_id(invalid_id)

    def test_validate_uuid_valid_cases(self):
        assert validate_uuid(None) is None
        valid = "550e8400-e29b-41d4-a716-446655440000"
        assert validate_uuid(valid) == valid

    @pytest.mark.parametrize("invalid_uuid", [
        "",
        "not-a-uuid",
        "550e8400-e29b-41d4-a716-446655440000\n",
        "12345",
        "../../../victim",
    ])
    def test_validate_uuid_invalid_cases(self, invalid_uuid):
        with pytest.raises(ValueError, match="id must be a valid UUID"):
            validate_uuid(invalid_uuid)

    def test_resolve_within_valid(self, tmp_path):
        base = tmp_path / "base"
        base.mkdir()
        target = resolve_within(base, "file.txt")
        assert target == (base / "file.txt").resolve()

    def test_resolve_within_traversal_rejected(self, tmp_path):
        base = tmp_path / "base"
        base.mkdir()
        with pytest.raises(ValueError, match="Path traversal detected or invalid subpath"):
            resolve_within(base, "../victim")
        with pytest.raises(ValueError, match="Subpath name cannot be empty"):
            resolve_within(base, "")

    def test_safe_filename(self, tmp_path):
        job_dir = tmp_path / "job"
        job_dir.mkdir()
        path = safe_filename("test.txt", job_dir)
        assert path == job_dir / "test.txt"

        path_traversal = safe_filename("../../evil.txt", job_dir)
        assert path_traversal == job_dir / "evil.txt"
