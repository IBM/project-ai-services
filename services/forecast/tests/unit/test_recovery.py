"""
Unit tests of the boot recovery (orchestrator/recovery.py).

The database is a fake, and the repository volume is a real temporary directory. The reload of the
forecasters into Triton (reload_forecasters) runs against a fake Triton.
"""
import asyncio

import pytest

from forecast.orchestrator import recovery
from forecast.settings import settings
from forecast.triton_client.triton import TritonLoadError, TritonUnreachableError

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


# ---------------------------------------------------------------------------
# Reload of the forecasters into Triton
# ---------------------------------------------------------------------------

A, B, C = "fc_a_2", "fc_b_2", "fc_a_1"  # Newest first, as the database lists them.


class FakeTriton:
    """``ready`` is whether Triton comes up, ``served`` the models it serves, ``failing`` the ones that do not load."""

    def __init__(self, ready=True, served=(), failing=(), index_error=None, unreachable=()):
        self.ready = ready
        self.served = set(served)
        self.failing = set(failing)
        self.unreachable = set(unreachable)
        self.index_error = index_error
        self.waits = []
        self.loads = []

    async def wait_until_ready(self, timeout_s):
        self.waits.append(timeout_s)
        return self.ready

    async def _repository_index(self):
        if self.index_error:
            raise self.index_error
        return [{"name": name, "state": "READY"} for name in sorted(self.served)] + [
            {"name": "unloaded", "state": "UNAVAILABLE"}
        ]

    async def load_model(self, name):
        self.loads.append(name)
        if name in self.unreachable:
            raise TritonUnreachableError("Triton cannot be reached")
        if name in self.failing:
            raise TritonLoadError(f"Triton could not load forecaster {name}")
        self.served.add(name)


@pytest.fixture
def reload_env(monkeypatch):
    def install(triton, wanted):
        monkeypatch.setattr(recovery, "triton", triton)
        monkeypatch.setattr(recovery.runs, "list_ready_forecaster_names", lambda: list(wanted))
        return triton

    return install


def test_the_forecasters_that_triton_does_not_serve_are_loaded_newest_first(reload_env):
    triton = reload_env(FakeTriton(served={B}), wanted=[A, B, C])

    asyncio.run(recovery.reload_forecasters())

    assert triton.loads == [A, C]
    assert triton.served == {A, B, C}


def test_nothing_is_loaded_when_triton_serves_every_forecaster(reload_env):
    triton = reload_env(FakeTriton(served={A, B}), wanted=[A, B])

    asyncio.run(recovery.reload_forecasters())

    assert triton.loads == []


def test_a_forecaster_that_triton_lists_without_serving_it_is_loaded(reload_env):
    triton = reload_env(FakeTriton(), wanted=["unloaded"])

    asyncio.run(recovery.reload_forecasters())

    assert triton.loads == ["unloaded"]


def test_the_wait_for_triton_is_the_startup_wait(reload_env):
    triton = reload_env(FakeTriton(), wanted=[A])

    asyncio.run(recovery.reload_forecasters())

    assert triton.waits == [settings.forecast.triton_startup_wait_s]


def test_a_triton_that_does_not_come_up_is_given_up_with_a_warning(reload_env, caplog):
    triton = reload_env(FakeTriton(ready=False), wanted=[A])

    with caplog.at_level("WARNING"):
        asyncio.run(recovery.reload_forecasters())  # Does not raise.

    assert triton.loads == []
    assert "Triton is not ready" in caplog.text


def test_an_index_that_cannot_be_read_is_given_up_with_a_warning(reload_env, caplog):
    triton = reload_env(FakeTriton(index_error=TritonLoadError("Triton cannot be reached")), wanted=[A])

    with caplog.at_level("WARNING"):
        asyncio.run(recovery.reload_forecasters())

    assert triton.loads == []
    assert "Triton cannot be reached" in caplog.text


def test_a_forecaster_that_fails_to_load_does_not_stop_the_others(reload_env, caplog):
    triton = reload_env(FakeTriton(failing={A}), wanted=[A, B, C])

    with caplog.at_level("ERROR"):
        asyncio.run(recovery.reload_forecasters())

    assert triton.loads == [A, B, C]
    assert triton.served == {B, C}
    assert f"Could not load forecaster {A} into Triton" in caplog.text


def test_the_index_is_not_read_when_there_is_nothing_to_load(reload_env):
    triton = reload_env(FakeTriton(index_error=AssertionError("the index was read")), wanted=[])

    asyncio.run(recovery.reload_forecasters())

    assert triton.loads == []


def test_an_unexpected_error_is_logged_and_does_not_escape(reload_env, monkeypatch, caplog):
    reload_env(FakeTriton(), wanted=[A])

    def broken():
        raise RuntimeError("database down")

    monkeypatch.setattr(recovery.runs, "list_ready_forecaster_names", broken)

    with caplog.at_level("ERROR"):
        asyncio.run(recovery.reload_forecasters())

    assert "Loading the forecasters into Triton failed" in caplog.text


# ---------------------------------------------------------------------------
# Reconcile: Triton restarts while the API keeps running
# ---------------------------------------------------------------------------


@pytest.fixture
def reconcile_env(reload_env, monkeypatch):
    clock = {"now": 1000.0}
    training = {"running": False}
    monkeypatch.setattr(recovery, "_monotonic", lambda: clock["now"])
    monkeypatch.setattr(recovery, "publish_in_progress", lambda: training["running"])
    monkeypatch.setattr(recovery, "_retry_after", {})

    def install(triton, wanted):
        reload_env(triton, wanted)
        return triton, clock, training

    return install


def test_reconcile_loads_the_forecasters_that_triton_lost(reconcile_env):
    triton, _, _ = reconcile_env(FakeTriton(served=set()), wanted=[A, B])

    asyncio.run(recovery.reconcile_forecasters_once())

    assert triton.loads == [A, B]
    assert triton.waits == [0]  # One poll, no wait for Triton.


def test_reconcile_does_nothing_when_triton_serves_every_forecaster(reconcile_env):
    triton, _, _ = reconcile_env(FakeTriton(served={A, B}), wanted=[A, B])

    asyncio.run(recovery.reconcile_forecasters_once())

    assert triton.loads == []


def test_reconcile_leaves_a_triton_that_is_not_ready_for_the_next_check(reconcile_env):
    triton, _, _ = reconcile_env(FakeTriton(ready=False), wanted=[A])

    asyncio.run(recovery.reconcile_forecasters_once())

    assert triton.loads == []


def test_reconcile_does_nothing_while_a_training_publishes(reconcile_env):
    triton, _, training = reconcile_env(FakeTriton(), wanted=[A])
    training["running"] = True

    asyncio.run(recovery.reconcile_forecasters_once())

    assert triton.loads == [] and triton.waits == []


def test_reconcile_stops_loading_when_a_publish_starts_in_between(reconcile_env):
    triton, _, training = reconcile_env(FakeTriton(), wanted=[A, B, C])
    load = triton.load_model

    async def load_then_train(name):
        await load(name)
        training["running"] = True

    triton.load_model = load_then_train

    asyncio.run(recovery.reconcile_forecasters_once())

    assert triton.loads == [A]


def test_reconcile_does_not_retry_a_failing_forecaster_before_the_backoff(reconcile_env, caplog):
    triton, clock, _ = reconcile_env(FakeTriton(failing={A}), wanted=[A, B])

    with caplog.at_level("ERROR"):
        asyncio.run(recovery.reconcile_forecasters_once())
    assert triton.loads == [A, B]

    clock["now"] += recovery._LOAD_RETRY_BACKOFF_S - 1
    asyncio.run(recovery.reconcile_forecasters_once())
    assert triton.loads == [A, B]  # B is served, A is still backed off.

    clock["now"] += 1
    asyncio.run(recovery.reconcile_forecasters_once())
    assert triton.loads == [A, B, A]


def test_reconcile_sets_no_backoff_when_triton_cannot_be_reached(reconcile_env, caplog):
    triton, _, _ = reconcile_env(FakeTriton(unreachable={A}), wanted=[A, B])

    with caplog.at_level("WARNING"):
        asyncio.run(recovery.reconcile_forecasters_once())

    assert triton.loads == [A]  # The check ends at the first unreachable load.
    assert recovery._retry_after == {}
    assert "Triton cannot be reached" in caplog.text

    triton.unreachable.clear()  # Triton is back: the very next check loads both, with no wait.
    asyncio.run(recovery.reconcile_forecasters_once())
    assert triton.loads == [A, A, B]


def test_reconcile_forgets_the_backoff_of_a_forecaster_that_is_no_longer_ready(reconcile_env):
    triton, _, _ = reconcile_env(FakeTriton(failing={A}), wanted=[A])
    asyncio.run(recovery.reconcile_forecasters_once())
    assert A in recovery._retry_after

    recovery.runs.list_ready_forecaster_names = lambda: [B]
    asyncio.run(recovery.reconcile_forecasters_once())

    assert A not in recovery._retry_after


def test_reconcile_does_not_raise_when_the_index_cannot_be_read(reconcile_env, caplog):
    triton, _, _ = reconcile_env(FakeTriton(index_error=TritonLoadError("Triton cannot be reached")), wanted=[A])

    with caplog.at_level("WARNING"):
        asyncio.run(recovery.reconcile_forecasters_once())

    assert triton.loads == []
    assert "Triton cannot be reached" in caplog.text


def test_reconcile_does_not_raise_on_an_unexpected_error(reconcile_env, monkeypatch, caplog):
    reconcile_env(FakeTriton(), wanted=[A])
    monkeypatch.setattr(recovery.runs, "list_ready_forecaster_names", lambda: (_ for _ in ()).throw(RuntimeError("db")))

    with caplog.at_level("ERROR"):
        asyncio.run(recovery.reconcile_forecasters_once())

    assert "Checking that Triton serves the forecasters failed" in caplog.text


def test_the_reconcile_loop_checks_every_interval_and_stops_when_cancelled(monkeypatch):
    sleeps, checks = [], []

    async def sleep(seconds):
        sleeps.append(seconds)
        if len(sleeps) > 2:
            raise asyncio.CancelledError

    async def check():
        checks.append(1)

    monkeypatch.setattr(recovery, "_sleep", sleep)
    monkeypatch.setattr(recovery, "reconcile_forecasters_once", check)

    with pytest.raises(asyncio.CancelledError):
        asyncio.run(recovery.reconcile_forecasters_forever(30))

    assert sleeps == [30, 30, 30] and len(checks) == 2

