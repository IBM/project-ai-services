"""
Unit tests of the boot recovery (orchestrator/recovery.py).

The database is a fake, and the repository volume is a real temporary directory.
"""
import pytest

from forecast.orchestrator import recovery
from forecast.settings import settings

pytestmark = pytest.mark.unit

LIVE = "fc_c9e66790-7425-40de-944b-e07fc1f90ae7_7"
ORPHAN = "fc_c9e66790-7425-40de-944b-e07fc1f90ae7_8"


@pytest.fixture
def repository(tmp_path, monkeypatch):
    monkeypatch.setattr(settings.forecast, "model_repo_path", tmp_path)
    return tmp_path


@pytest.fixture
def database(monkeypatch):
    calls = []

    class Runs:
        failed = [3, 4]
        names = {LIVE}

        def fail_unfinished_jobs(self):
            calls.append("fail_unfinished_jobs")
            return self.failed

        def list_forecaster_names(self):
            calls.append("list_forecaster_names")
            return self.names

    fake = Runs()
    fake.calls = calls
    monkeypatch.setattr(recovery, "runs", fake)
    return fake


def make_tree(root):
    for name in (LIVE, ORPHAN):
        (root / name / "1").mkdir(parents=True)
        (root / name / "1" / "model.onnx").write_bytes(b"onnx")
    (root / ".staging" / "9" / "1").mkdir(parents=True)
    (root / ".staging" / "9" / "1" / "model.onnx").write_bytes(b"half")
    (root / ".staging" / "stray-file").write_bytes(b"x")


def test_unfinished_jobs_are_failed_before_the_volume_is_cleaned(repository, database):
    make_tree(repository)

    recovery.recover()

    assert database.calls == ["fail_unfinished_jobs", "list_forecaster_names"]


def test_staging_is_emptied_but_kept(repository, database):
    make_tree(repository)

    recovery.recover()

    assert (repository / ".staging").is_dir()
    assert list((repository / ".staging").iterdir()) == []


def test_a_forecaster_directory_with_no_row_is_removed_and_one_with_a_row_is_kept(repository, database):
    make_tree(repository)

    recovery.recover()

    assert not (repository / ORPHAN).exists()
    assert (repository / LIVE / "1" / "model.onnx").read_bytes() == b"onnx"


def test_entries_that_are_not_forecasters_are_left_alone(repository, database):
    make_tree(repository)
    (repository / "something_else").mkdir()

    recovery.recover()

    assert (repository / "something_else").is_dir()


def test_a_repository_without_staging_is_fine(repository, database):
    (repository / ORPHAN).mkdir()

    recovery.recover()

    assert list(repository.iterdir()) == []


def test_a_missing_repository_does_not_stop_the_recovery(tmp_path, monkeypatch, database):
    monkeypatch.setattr(settings.forecast, "model_repo_path", tmp_path / "absent")

    recovery.recover()

    assert database.calls == ["fail_unfinished_jobs", "list_forecaster_names"]


def test_a_symbolic_link_is_removed_and_not_followed(repository, database, tmp_path_factory):
    outside = tmp_path_factory.mktemp("outside")
    (outside / "keep.txt").write_text("keep")
    (repository / ORPHAN).symlink_to(outside, target_is_directory=True)

    recovery.recover()

    assert not (repository / ORPHAN).is_symlink()
    assert (outside / "keep.txt").read_text() == "keep"


def test_an_entry_that_cannot_be_removed_is_logged_and_the_others_are_still_removed(
    repository, database, monkeypatch, caplog
):
    make_tree(repository)
    real = recovery.shutil.rmtree

    def rmtree(path, *args, **kwargs):
        if path.name == "9":
            raise PermissionError("denied")
        real(path, *args, **kwargs)

    monkeypatch.setattr(recovery.shutil, "rmtree", rmtree)
    with caplog.at_level("ERROR"):
        recovery.recover()

    assert "could not remove" in caplog.text and "denied" in caplog.text
    assert not (repository / ORPHAN).exists()
