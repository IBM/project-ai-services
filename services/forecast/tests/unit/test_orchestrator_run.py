"""
Unit tests of one training run (orchestrator/run.py).

The subprocesses are replaced by a script of outcomes (their own tests are in test_process.py and
test_data_loader_main.py), the database by a recording fake, and Triton by a stand-in. The
publish to the repository volume and the scratch directories are real, on a temporary directory.
Neither subprocess has database access: what the loader needs reaches it in load.json, and the
failure of either one comes back in failure.json.
"""
import asyncio
import inspect
import json
import stat
from pathlib import Path
from types import SimpleNamespace
from uuid import UUID

import pytest
from sqlalchemy.exc import IntegrityError

from forecast.db import runs as real_runs
from forecast.errors import EXIT_FAILURE, EXIT_PERMANENT, PermanentFailure
from forecast.orchestrator import run as orchestrator
from forecast.orchestrator.process import ProcessResult
from forecast.settings import settings
from forecast.triton_client.triton import TritonLoadError
from forecast.utils import job_files
from forecast.utils.job_files import LoadJob, TrainingJob

pytestmark = pytest.mark.unit


CONNECTOR_ID = str(UUID("c9e66790-7425-40de-944b-e07fc1f90ae7"))
JOB_ID = 7
MODEL_VERSION = 6  # Not the job id: failed and skipped jobs use up a job id, not a version.
NAME = f"fc_{CONNECTOR_ID}_{MODEL_VERSION}"

OK = ProcessResult(exit_code=0)
FAILS = ProcessResult(exit_code=EXIT_FAILURE)
FAILS_FOR_GOOD = ProcessResult(exit_code=EXIT_PERMANENT)
TIMED_OUT = ProcessResult(exit_code=-9, timed_out=True)
OUT_OF_MEMORY = ProcessResult(exit_code=-9, memory_exceeded=True)
KILLED = ProcessResult(exit_code=-9)

TRAINING_JOB = TrainingJob(
    job_id=JOB_ID,
    model_version=MODEL_VERSION,
    connector_id=UUID(CONNECTOR_ID),
    source_table="ORDERS",
    target_column="LATE",
    input_names=["REGION", "QUANTITY"],
)
LOAD_JOB = LoadJob(
    connector_id=UUID(CONNECTOR_ID),
    source_table="ORDERS",
    columns=["REGION", "QUANTITY", "LATE"],
    connection_details={"host": "h", "password": "encrypted"},
)


class FakeRuns:
    """Stands in for forecast.db.runs. Records the writes, and returns what the test sets."""

    def __init__(self):
        self.message = None  # jobs.message
        self.result = None  # jobs.training_metrics
        self.written_messages = []
        self.written_results = []
        self.attempt_starts = 0
        self.job = TRAINING_JOB
        self.job_error = None
        self.load = LOAD_JOB
        self.load_error = None
        self.completed = None
        self.failed = None
        self.start_error = None
        self.started = []  # The connectors whose job was started.
        self.complete_error = None
        self.retiring = []  # What mark_retiring returns: the versions that retention has to finish.
        self.retiring_error = None
        self.retention_calls = []  # (connector_id, keep)
        self.deleted = []  # The versions whose forecaster row was deleted.
        self.evictions = []  # (connector_id, keep) of each eviction of finished jobs.
        self.evict_error = None

    def evict_jobs(self, connector_id, keep):
        self.evictions.append((connector_id, keep))
        if self.evict_error:
            raise self.evict_error
        return 0

    def mark_retiring(self, connector_id, keep):
        self.retention_calls.append((connector_id, keep))
        if self.retiring_error:
            raise self.retiring_error
        return list(self.retiring)

    def delete_forecaster(self, connector_id, version):
        self.deleted.append(version)

    def start_job(self, connector_id):
        if self.start_error:
            raise self.start_error
        self.started.append(connector_id)
        return JOB_ID

    def start_attempt(self, job_id):
        self.attempt_starts += 1
        self.message = None
        self.result = None

    def read_load_job(self, job_id):
        if self.load_error:
            raise self.load_error
        return self.load

    def read_training_job(self, job_id):
        if self.job_error:
            raise self.job_error
        return self.job

    def set_training_metrics(self, job_id, result):
        self.result = result
        self.written_results.append(result)

    def set_message(self, job_id, message):
        self.message = message
        self.written_messages.append(message)

    def next_version(self, connector_id, session=None):
        return MODEL_VERSION

    def mark_completed(self, job_id, version, attempts):
        if self.complete_error:
            raise self.complete_error
        self.completed = (job_id, version, attempts)

    def mark_failed(self, job_id, message, attempts):
        self.failed = (job_id, message, attempts)


class Processes:
    """Stands in for run_process. ``loader`` and ``worker`` are the outcomes of the successive attempts.

    An outcome is a ProcessResult, or ``(ProcessResult, message)`` when the process reported a failure
    before it ended, in failure.json. A process that ends well leaves its output where the real one
    would. Every worker, whatever its outcome, writes ``result`` to result.json (nothing when it is
    None), and then calls ``on_worker(scratch_directory)``.
    """

    def __init__(self, fake_runs, loader=(OK,), worker=(OK,)):
        self.runs = fake_runs
        self.script = {"data loader": list(loader), "training worker": list(worker)}
        self.calls = []
        self.result = {"rows_read": 5, "input_columns": ["A", "B"]}
        self.on_worker = None
        self.writes_model = True  # False: a worker that exits 0 and leaves no model directory.

    async def __call__(self, args, *, name, timeout_s, memory_limit_mb=None, env=None, **_):
        worker = name == "training worker"
        data_file = Path(args[-2]) if worker else Path(args[-1])
        scratch = data_file.parent
        job_file = Path(args[-3]) if worker else None
        load_file = None if worker else Path(args[-2])
        self.calls.append(
            SimpleNamespace(
                name=name,
                args=list(args),
                timeout_s=timeout_s,
                memory_limit_mb=memory_limit_mb,
                env=env,
                scratch=sorted(p.name for p in scratch.iterdir()),  # What the attempt starts with.
                message=self.runs.message,
                job=json.loads(job_file.read_text()) if worker else None,
                load=json.loads(load_file.read_text()) if load_file else None,
                load_mode=stat.S_IMODE(load_file.stat().st_mode) if load_file else None,
            )
        )
        outcome = self.script[name].pop(0)
        result, message = outcome if isinstance(outcome, tuple) else (outcome, None)
        if message:
            job_files.write_failure(scratch, message)
        if worker:
            if self.result is not None:
                job_files.write_result(scratch, self.result)
            if self.on_worker:
                self.on_worker(scratch)
        if result.ok and not worker:
            data_file.write_bytes(b"parquet")
        if result.ok and worker and self.writes_model:
            model = Path(args[-1])
            (model / "1").mkdir(parents=True)
            (model / "1" / "model.onnx").write_bytes(b"onnx")
            (model / "config.pbtxt").write_text("config")
        return result

    def of(self, name):
        return [call for call in self.calls if call.name == name]


@pytest.fixture
def env(tmp_path, monkeypatch):
    """Everything around a run: settings, a fake database, a script of subprocesses, Triton and sleep."""
    config = settings.forecast
    monkeypatch.setattr(config, "scratch_dir", tmp_path / "scratch")
    monkeypatch.setattr(config, "model_repo_path", tmp_path / "models")
    monkeypatch.setattr(config, "training_max_attempts", 2)
    monkeypatch.setattr(config, "training_retry_delay_seconds", 5)
    monkeypatch.setattr(config, "default_time_limit_seconds", 100)
    monkeypatch.setattr(config, "worker_memory_limit_mb", 2048)
    (tmp_path / "models").mkdir()

    fake_runs = FakeRuns()
    monkeypatch.setattr(orchestrator, "runs", fake_runs)

    sleeps = []

    async def sleep(seconds):
        sleeps.append(seconds)

    monkeypatch.setattr(orchestrator, "_sleep", sleep)

    loaded = []

    async def load_model(name):
        load_model.calls += 1
        # ``outcomes`` is what the next loads do, one each. Then ``outcome``, for every load that is left.
        outcome = load_model.outcomes.pop(0) if load_model.outcomes else load_model.outcome
        if isinstance(outcome, Exception):
            raise outcome
        loaded.append(name)

    load_model.outcome = None
    load_model.outcomes = []
    load_model.calls = 0
    monkeypatch.setattr(orchestrator, "load_model", load_model)

    unloaded = []

    async def unload_model(name):
        # Recorded with the state of the repository at that moment: the unload comes before the removal.
        unloaded.append((name, (tmp_path / "models" / name).exists()))

    monkeypatch.setattr(orchestrator, "unload_model", unload_model)

    retired = []

    async def unload_and_wait(name):
        # Recorded with the state of the repository at that moment: the directory is removed afterwards.
        if unload_and_wait.error:
            raise unload_and_wait.error
        retired.append((name, (tmp_path / "models" / name).exists()))

    unload_and_wait.error = None
    monkeypatch.setattr(orchestrator, "unload_and_wait", unload_and_wait)

    state = SimpleNamespace(
        runs=fake_runs,
        sleeps=sleeps,
        loaded=loaded,
        unloaded=unloaded,
        retired=retired,
        unload_and_wait=unload_and_wait,
        load_model=load_model,
        repository=tmp_path / "models",
        scratch=tmp_path / "scratch" / f"run-{JOB_ID}",
        processes=None,
    )

    def script(loader=(OK,), worker=(OK,)):
        state.processes = Processes(fake_runs, loader, worker)
        monkeypatch.setattr(orchestrator, "run_process", state.processes)
        return state.processes

    state.script = script
    script()
    return state


def run_training():
    asyncio.run(orchestrator.run_training(CONNECTOR_ID))


def test_the_fake_database_has_the_signatures_of_the_real_module():
    """A change to a function of forecast.db.runs must fail here, not only against a real database."""
    fakes = [name for name, member in vars(FakeRuns).items() if inspect.isfunction(member) and not name.startswith("_")]

    assert fakes
    for name in fakes:
        real = getattr(real_runs, name)  # AttributeError: the fake has a function that the module lacks.
        assert list(inspect.signature(real).parameters) == list(inspect.signature(getattr(FakeRuns, name)).parameters)[1:], name
    used = {
        "start_job", "start_attempt", "read_load_job", "read_training_job", "set_training_metrics", "set_message",
        "next_version", "mark_completed", "mark_failed", "mark_retiring", "delete_forecaster", "evict_jobs",
    }
    assert used <= set(fakes)


# ---------------------------------------------------------------------------
# A successful run
# ---------------------------------------------------------------------------


def test_a_successful_run_publishes_loads_and_completes_the_job(env):
    run_training()

    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1)
    assert env.runs.failed is None
    assert env.loaded == [NAME]
    assert env.unloaded == []
    assert (env.repository / NAME / "1" / "model.onnx").read_bytes() == b"onnx"
    assert (env.repository / NAME / "config.pbtxt").is_file()
    assert not (env.repository / ".staging" / str(JOB_ID)).exists()


def test_the_loader_runs_before_the_worker_on_the_same_data_file(env):
    run_training()

    loader, worker = env.processes.calls
    assert (loader.name, worker.name) == ("data loader", "training worker")
    assert loader.args[1:] == [
        "-m",
        "forecast.data_loader",
        str(env.scratch / "load.json"),
        str(env.scratch / "data.parquet"),
    ]
    assert worker.args[1:] == [
        "-m",
        "forecast.training",
        str(env.scratch / "job.json"),
        str(env.scratch / "data.parquet"),
        str(env.scratch / "model"),
    ]


def test_the_worker_has_a_memory_limit_and_a_time_limit_and_the_loader_a_time_limit(env):
    config = settings.forecast

    run_training()

    loader, worker = env.processes.calls
    assert loader.timeout_s == config.connector_connect_timeout_s + config.connector_query_timeout_s + orchestrator.LOADER_GRACE_S
    assert loader.memory_limit_mb is None
    assert worker.timeout_s == 100 + orchestrator.WORKER_GRACE_S
    assert worker.memory_limit_mb == 2048


def test_the_loader_gets_the_load_file_and_the_job_file_the_worker(env):
    run_training()

    loader, worker = env.processes.calls
    assert loader.load == {
        "connector_id": CONNECTOR_ID,
        "source_table": "ORDERS",
        "columns": ["REGION", "QUANTITY", "LATE"],  # The input columns, then the target.
        "connection_details": {"host": "h", "password": "encrypted"},  # Still encrypted.
    }
    assert loader.load_mode == 0o600
    assert worker.job["source_table"] == "ORDERS"
    assert "connection_details" not in worker.job  # The worker never sees the connector.


_DATABASE_ENV = {
    "POSTGRES_USER": "api", "POSTGRES_PASSWORD": "api-secret", "POSTGRES_HOST": "db", "POSTGRES_PORT": "5432",
    "POSTGRES_DB": "forecast_metadata", "DB_POOL_SIZE": "5", "DB_ENCRYPTION_KEY": "key",
    "SCRATCH_DIR": "/var/cache/forecast/scratch",
}


def test_the_loader_gets_no_database_settings_but_keeps_the_encryption_key(env, monkeypatch):
    for name, value in _DATABASE_ENV.items():
        monkeypatch.setenv(name, value)

    run_training()

    loader, _ = env.processes.calls
    assert not [name for name in loader.env if name.startswith(("POSTGRES_", "DB_")) and name != "DB_ENCRYPTION_KEY"]
    assert loader.env["DB_ENCRYPTION_KEY"] == "key"  # It decrypts the connector's secrets.
    assert loader.env["SCRATCH_DIR"] == "/var/cache/forecast/scratch"
    assert "PATH" in loader.env


def test_the_worker_gets_no_database_settings_and_no_encryption_key(env, monkeypatch):
    for name, value in _DATABASE_ENV.items():
        monkeypatch.setenv(name, value)

    run_training()

    _, worker = env.processes.calls
    assert not [name for name in worker.env if name.startswith(("POSTGRES_", "DB_"))]
    assert worker.env["SCRATCH_DIR"] == "/var/cache/forecast/scratch"
    assert "PATH" in worker.env


def test_the_job_file_tells_the_worker_what_to_train(env):
    run_training()

    (worker,) = env.processes.of("training worker")
    assert worker.job == {
        "job_id": JOB_ID,
        "model_version": MODEL_VERSION,
        "connector_id": CONNECTOR_ID,
        "source_table": "ORDERS",
        "target_column": "LATE",
        "input_names": ["REGION", "QUANTITY"],
    }


def test_the_scratch_directory_is_removed_after_a_successful_run(env):
    run_training()

    assert not env.scratch.exists()


def test_the_message_and_result_of_an_earlier_attempt_are_cleared_when_a_run_starts(env):
    env.runs.message = "left over"
    env.runs.result = {"rows_read": 99}

    run_training()

    assert env.processes.calls[0].message is None
    assert env.runs.written_results == [{"rows_read": 5, "input_columns": ["A", "B"]}]


def test_the_job_says_that_it_is_training_once_the_data_is_loaded(env):
    run_training()

    loader, worker = env.processes.calls
    assert loader.message is None  # Nothing is said while the data is read.
    assert worker.message == orchestrator._TRAINING  # It is there when the worker starts.
    assert env.runs.written_messages == [orchestrator._TRAINING]


def test_the_job_does_not_say_that_it_is_training_when_the_loader_failed(env):
    env.script(loader=[(FAILS_FOR_GOOD, "Table ORDERS does not exist")])

    run_training()

    assert env.processes.of("training worker") == []
    assert orchestrator._TRAINING not in env.runs.written_messages
    assert env.runs.failed == (JOB_ID, "Table ORDERS does not exist", 1)


def test_a_failed_worker_replaces_the_progress_text_and_each_attempt_sets_it_again(env):
    env.script(loader=[OK, OK], worker=[FAILS, FAILS])

    run_training()

    failure = f"The training worker exited with code {EXIT_FAILURE}."
    assert env.runs.written_messages == [orchestrator._TRAINING, failure, orchestrator._TRAINING, failure]
    assert env.runs.message == failure
    assert env.runs.failed == (JOB_ID, failure, 2)


def test_every_attempt_starts_by_clearing_the_database_row_once(env):
    env.script(loader=[(FAILS, "lost"), OK], worker=[OK])

    run_training()

    assert env.runs.attempt_starts == 2


# ---------------------------------------------------------------------------
# What the worker reports in files
# ---------------------------------------------------------------------------


def test_what_the_worker_reported_is_stored_in_jobs_result(env):
    env.processes.result = {
        "rows_read": 300, "algorithm": "LightGBM", "validation_metric": "accuracy",
        "validation_score": 0.9, "test_score": 0.8, "training_seconds": 12.5, "input_columns": ["A", "B"],
    }

    run_training()

    assert env.runs.result == env.processes.result
    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1)


def test_the_result_of_a_failed_worker_is_kept_too(env):
    env.script(worker=[(FAILS_FOR_GOOD, "Table ORDERS has no rows")])
    env.processes.result = {"rows_read": 0}

    run_training()

    assert env.runs.result == {"rows_read": 0}
    assert env.runs.failed == (JOB_ID, "Table ORDERS has no rows", 1)


def test_only_the_keys_that_the_api_knows_are_stored(env):
    env.processes.result = {"rows_read": 3, "evil": "x", "algorithm": ["not", "text"], "input_columns": ["A"]}

    run_training()

    assert env.runs.result == {"rows_read": 3, "input_columns": ["A"]}


@pytest.mark.parametrize(
    "write",
    [
        pytest.param(lambda scratch: (scratch / "result.json").write_text("{not json"), id="corrupt"),
        pytest.param(
            lambda scratch: (scratch / "result.json").write_text('{"rows_read": 1, "pad": "' + "x" * 70000 + '"}'),
            id="oversized",
        ),
        pytest.param(lambda scratch: (scratch / "result.json").write_text("[1, 2]"), id="not an object"),
        pytest.param(lambda scratch: None, id="missing"),
    ],
)
def test_a_result_file_that_cannot_be_used_fails_the_job_at_once(env, write):
    # Without the columns that were trained on, the forecast API could not validate a row. The same
    # worker would leave the same file, so the job is not tried again.
    env.processes.result = None
    env.processes.on_worker = write

    run_training()

    message = "The training worker left no usable result.json."
    assert env.runs.written_results == []
    assert env.runs.completed is None
    assert env.runs.failed == (JOB_ID, message, 1)
    assert env.runs.message == message


def test_a_failed_worker_without_a_result_keeps_its_own_message(env):
    env.script(worker=[(FAILS_FOR_GOOD, "Table ORDERS has no rows")])
    env.processes.result = None

    run_training()

    assert env.runs.failed == (JOB_ID, "Table ORDERS has no rows", 1)  # Not the one about the result file.


def test_a_failure_the_worker_reported_becomes_the_message_of_the_job(env):
    env.script(worker=[(FAILS_FOR_GOOD, "Column PRICE is missing in the data of table ORDERS")])

    run_training()

    assert env.runs.failed == (JOB_ID, "Column PRICE is missing in the data of table ORDERS", 1)
    assert env.runs.message == "Column PRICE is missing in the data of table ORDERS"
    assert len(env.processes.of("training worker")) == 1  # Exit code 3 is not retried.


def test_a_long_message_of_the_worker_is_cut(env):
    env.script(worker=[(FAILS_FOR_GOOD, "x" * 5000)])

    run_training()

    assert len(env.runs.failed[1]) == 1000
    assert len(env.runs.message) == 1000


@pytest.mark.parametrize("content", ['{"message": ""}', '{"message": 5}', "{not json", "[]"])
def test_a_failure_file_without_a_usable_message_gives_the_api_text(env, content):
    env.script(worker=[FAILS_FOR_GOOD])
    env.processes.on_worker = lambda scratch: (scratch / "failure.json").write_text(content)

    run_training()

    assert env.runs.failed == (JOB_ID, f"The training worker exited with code {EXIT_PERMANENT}.", 1)


def test_a_stopped_worker_is_not_believed_when_it_left_a_failure_file(env):
    env.script(loader=[OK, OK], worker=[(TIMED_OUT, "Everything is fine"), (TIMED_OUT, "Everything is fine")])

    run_training()

    assert env.runs.failed[1].startswith("The training worker was stopped after the time limit")
    assert "Everything is fine" not in env.runs.written_messages


def test_a_worker_that_left_no_failure_file_gets_a_message_from_the_api(env):
    env.script(loader=[OK, OK], worker=[FAILS, FAILS])

    run_training()

    assert env.runs.failed == (JOB_ID, "The training worker exited with code 1.", 2)


def test_a_failure_file_of_an_earlier_attempt_does_not_outlive_it(env):
    env.script(loader=[OK, OK], worker=[(FAILS, "first attempt failed"), FAILS])

    run_training()

    first, second = env.processes.of("training worker")
    assert second.scratch == ["data.parquet", "job.json", "load.json"]  # No failure.json, no model of the first attempt.
    assert env.runs.failed == (JOB_ID, "The training worker exited with code 1.", 2)


def test_a_job_or_connector_that_is_gone_before_the_loader_fails_the_job_without_running_either_process(env):
    env.runs.load_error = PermanentFailure("The connector of job 7 does not exist")

    run_training()

    assert env.runs.failed == (JOB_ID, "The connector of job 7 does not exist", 1)
    assert env.processes.calls == []
    assert env.sleeps == []
    assert env.runs.message == "The connector of job 7 does not exist"
    assert not env.scratch.exists()


def test_a_job_or_connector_that_is_gone_fails_the_job_without_running_the_worker(env):
    env.runs.job_error = PermanentFailure("The connector of job 7 does not exist")

    run_training()

    assert env.runs.failed == (JOB_ID, "The connector of job 7 does not exist", 1)
    assert env.processes.of("training worker") == []
    assert len(env.processes.of("data loader")) == 1
    assert env.sleeps == []
    assert env.runs.message == "The connector of job 7 does not exist"


# ---------------------------------------------------------------------------
# Runs that are skipped
# ---------------------------------------------------------------------------


def test_a_run_inserts_the_running_job_of_the_connector(env):
    run_training()

    assert env.runs.started == [CONNECTOR_ID]
    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1)


def test_a_second_running_job_in_the_database_is_skipped(env, caplog):
    env.runs.start_error = IntegrityError("insert", {}, Exception("duplicate key: idx_jobs_single_running"))

    with caplog.at_level("WARNING"):
        run_training()

    assert env.processes.calls == []
    assert env.runs.completed is None and env.runs.failed is None
    assert "another job is RUNNING" in caplog.text


def test_an_integrity_error_that_is_not_the_single_running_index_is_logged_as_an_error(env, caplog):
    env.runs.start_error = IntegrityError("insert", {}, Exception("violates foreign key constraint"))

    with caplog.at_level("WARNING"):
        run_training()

    assert env.processes.calls == []
    assert "its job could not be started" in caplog.text
    assert "another job is RUNNING" not in caplog.text


def test_a_database_error_while_starting_the_job_skips_the_run_and_logs_it(env, caplog):
    env.runs.start_error = RuntimeError("connection pool timeout")

    with caplog.at_level("ERROR"):
        run_training()  # Does not raise, so APScheduler gets no error.

    assert env.processes.calls == []
    assert env.runs.failed is None
    assert "its job could not be started" in caplog.text


def test_a_run_that_fires_during_a_training_is_skipped_not_held_back(env, monkeypatch, caplog):
    active, most_active = 0, 0

    async def slow_process(args, *, name, **_):
        nonlocal active, most_active
        active += 1
        most_active = max(most_active, active)
        await asyncio.sleep(0.01)  # The second run fires here, while the first one holds the lock.
        active -= 1
        return FAILS_FOR_GOOD

    monkeypatch.setattr(orchestrator, "run_process", slow_process)
    monkeypatch.setattr(orchestrator, "_lock", asyncio.Lock())

    async def both():
        await asyncio.gather(orchestrator.run_training(CONNECTOR_ID), orchestrator.run_training(CONNECTOR_ID))

    with caplog.at_level("WARNING"):
        asyncio.run(both())

    assert most_active == 1
    assert env.runs.started == [CONNECTOR_ID]  # Only the first run inserted a job.
    assert "a training is already running" in caplog.text


# ---------------------------------------------------------------------------
# Failures and retries
# ---------------------------------------------------------------------------


def test_a_failure_that_would_only_repeat_is_not_retried(env):
    env.script(loader=[(FAILS_FOR_GOOD, "Table ORDERS does not exist")])

    run_training()

    assert len(env.processes.of("data loader")) == 1
    assert env.processes.of("training worker") == []
    assert env.runs.failed == (JOB_ID, "Table ORDERS does not exist", 1)
    assert env.sleeps == []
    assert env.loaded == [] and list(env.repository.iterdir()) == []


def test_a_failed_attempt_is_run_again_after_the_retry_delay(env):
    env.script(loader=[(FAILS, "Connection to the source was lost"), OK], worker=[OK])

    run_training()

    assert [call.name for call in env.processes.calls] == ["data loader", "data loader", "training worker"]
    assert env.sleeps == [5]
    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 2)
    assert env.loaded == [NAME]


def test_a_retry_starts_from_an_empty_scratch_directory_and_without_the_last_message(env):
    env.script(
        loader=[OK, OK], worker=[(FAILS, "Training failed"), OK],
    )

    run_training()

    second_loader = env.processes.of("data loader")[1]
    assert second_loader.scratch == ["load.json"]  # The data file of the first attempt is gone.
    assert second_loader.message is None


def test_the_last_error_and_the_attempts_are_recorded_when_every_attempt_fails(env):
    env.script(loader=[OK, OK], worker=[(FAILS, "first error"), (FAILS, "last error")])

    run_training()

    assert env.runs.failed == (JOB_ID, "last error", 2)
    assert env.runs.completed is None
    assert len(env.processes.of("training worker")) == 2
    assert not env.scratch.exists()
    assert list(env.repository.iterdir()) == []


def test_a_single_attempt_means_no_retry(env, monkeypatch):
    monkeypatch.setattr(settings.forecast, "training_max_attempts", 1)
    env.script(loader=[(FAILS, "boom")])

    run_training()

    assert env.runs.failed == (JOB_ID, "boom", 1)
    assert env.sleeps == []


@pytest.mark.parametrize(
    "result, message",
    [
        (TIMED_OUT, "The training worker was stopped after the time limit of 400 s."),
        (OUT_OF_MEMORY, "The training worker was stopped after it used more than 2048 MB of memory."),
        (KILLED, "The training worker was killed by signal 9."),
    ],
)
def test_a_stopped_worker_is_retried_and_the_api_writes_the_message(env, result, message):
    env.script(loader=[OK, OK], worker=[result, result])

    run_training()

    assert len(env.processes.of("training worker")) == 2  # Not a failure that the worker called permanent.
    assert env.runs.failed == (JOB_ID, message, 2)
    assert message in env.runs.written_messages


def test_a_stopped_process_is_retried_even_when_it_was_killed_with_the_permanent_code(env):
    env.script(loader=[ProcessResult(exit_code=EXIT_PERMANENT, timed_out=True), OK])

    run_training()

    assert len(env.processes.of("data loader")) == 2


def test_a_stopped_loader_gets_its_message_too(env):
    env.script(loader=[TIMED_OUT, TIMED_OUT])

    run_training()

    limit = settings.forecast.connector_connect_timeout_s + settings.forecast.connector_query_timeout_s + 60
    assert env.runs.failed == (JOB_ID, f"The data loader was stopped after the time limit of {limit} s.", 2)


def test_a_stopped_process_does_not_keep_a_message_that_an_earlier_one_wrote(env):
    # The loader of attempt 1 wrote a message and failed. The worker of attempt 2 is then killed.
    env.script(loader=[(FAILS, "stale"), OK], worker=[TIMED_OUT])

    run_training()

    assert env.runs.failed[1].startswith("The training worker was stopped")


def test_a_process_that_leaves_no_message_gets_one_from_the_api(env):
    env.script(loader=[ProcessResult(exit_code=EXIT_FAILURE), ProcessResult(exit_code=EXIT_FAILURE)])

    run_training()

    assert env.runs.failed == (JOB_ID, "The data loader exited with code 1.", 2)
    assert "The data loader exited with code 1." in env.runs.written_messages


def test_a_long_message_is_cut(env):
    env.script(loader=[(FAILS_FOR_GOOD, "x" * 5000)])

    run_training()

    assert len(env.runs.failed[1]) == 1000


# ---------------------------------------------------------------------------
# After the worker: publish, Triton, the database
# ---------------------------------------------------------------------------


def test_a_forecaster_that_triton_cannot_load_is_removed_and_the_job_fails_after_the_last_load(env):
    env.load_model.outcome = TritonLoadError("Triton could not load forecaster x: bad model")

    run_training()

    assert env.runs.failed == (JOB_ID, "Triton could not load forecaster x: bad model", 1)
    assert env.runs.completed is None
    assert not (env.repository / NAME).exists()
    # Unloaded after each load that failed, with the directory still there: a load that timed out on the
    # client may have completed. The second one is the clean-up after the last load.
    assert env.unloaded == [(NAME, True), (NAME, True)]
    assert env.load_model.calls == 2  # TRAINING_MAX_ATTEMPTS, as the tests set it.
    assert env.sleeps == [5]  # TRAINING_RETRY_DELAY_SECONDS, between the two loads only.
    assert not env.scratch.exists()


def test_a_load_that_fails_once_is_retried_without_training_again(env):
    env.load_model.outcomes = [TritonLoadError("Triton cannot be reached")]

    run_training()

    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1)  # The attempts of the training, not the loads.
    assert env.runs.failed is None
    assert env.loaded == [NAME]
    assert env.load_model.calls == 2
    assert env.unloaded == [(NAME, True)]  # Before the second load, with the directory in place.
    assert env.sleeps == [5]
    assert (env.repository / NAME / "1" / "model.onnx").read_bytes() == b"onnx"  # Published once, kept.
    assert len(env.processes.of("data loader")) == 1 and len(env.processes.of("training worker")) == 1


def test_a_load_is_not_retried_when_only_one_attempt_is_allowed(env, monkeypatch):
    monkeypatch.setattr(settings.forecast, "training_max_attempts", 1)
    env.load_model.outcome = TritonLoadError("Triton cannot be reached")

    run_training()

    assert env.runs.failed == (JOB_ID, "Triton cannot be reached", 1)
    assert env.load_model.calls == 1
    assert env.unloaded == [(NAME, True)]  # Only the clean-up.
    assert env.sleeps == []


def test_a_load_that_fails_for_another_reason_than_triton_is_not_retried(env):
    env.load_model.outcome = RuntimeError("not a TritonLoadError")

    run_training()

    assert env.load_model.calls == 1
    assert env.runs.failed == (
        JOB_ID, "The training run failed with an unexpected RuntimeError. The details are in the log.", 1
    )
    assert env.sleeps == []


def test_a_cancel_between_two_loads_unloads_and_removes_the_published_directory(env, monkeypatch):
    env.load_model.outcome = TritonLoadError("Triton cannot be reached")
    waiting = asyncio.Event()

    async def sleep(seconds):
        waiting.set()
        await asyncio.Event().wait()

    monkeypatch.setattr(orchestrator, "_sleep", sleep)

    async def run():
        task = asyncio.ensure_future(orchestrator.run_training(CONNECTOR_ID))
        await waiting.wait()
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task

    asyncio.run(run())

    assert env.unloaded == [(NAME, True), (NAME, True)]  # Before the wait, and the clean-up of the cancel.
    assert not (env.repository / NAME).exists()
    assert env.runs.completed is None
    assert not env.scratch.exists()
    assert not orchestrator._lock.locked()


def test_a_forecaster_that_cannot_be_recorded_is_removed_again(env):
    env.runs.complete_error = RuntimeError("password=secret host=10.1.2.3")

    run_training()

    assert env.loaded == [NAME]
    assert env.unloaded == [(NAME, True)]  # Loaded, so unloaded again before the directory goes.
    assert not (env.repository / NAME).exists()
    assert env.runs.failed == (
        JOB_ID, "The training run failed with an unexpected RuntimeError. The details are in the log.", 1
    )


# ---------------------------------------------------------------------------
# Retention, after the forecaster is loaded and recorded
# ---------------------------------------------------------------------------

OLD_VERSIONS = [3, 5]
OLD_NAMES = [f"fc_{CONNECTOR_ID}_{version}" for version in OLD_VERSIONS]


def _publish_old(env):
    for name in OLD_NAMES:
        (env.repository / name / "1").mkdir(parents=True)
        (env.repository / name / "1" / "model.onnx").write_bytes(b"old")


def test_retention_runs_after_the_load_with_the_configured_count(env, monkeypatch):
    monkeypatch.setattr(settings.forecast, "forecaster_retention_count", 3)

    run_training()

    assert env.runs.retention_calls == [(CONNECTOR_ID, 3)]
    assert env.retired == [] and env.runs.deleted == []  # Nothing is beyond the count.
    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1)


def test_retention_retires_the_oldest_first_in_the_order_of_the_design(env):
    _publish_old(env)
    env.runs.retiring = OLD_VERSIONS

    run_training()

    # Unloaded, with the directory still there, and only then removed and marked deleted.
    assert env.retired == [(name, True) for name in OLD_NAMES]
    assert env.runs.deleted == OLD_VERSIONS
    assert all(not (env.repository / name).exists() for name in OLD_NAMES)
    assert (env.repository / NAME / "1" / "model.onnx").is_file()  # The new forecaster stays.
    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1) and env.runs.failed is None


def test_a_forecaster_that_triton_does_not_unload_keeps_its_directory_and_stays_retiring(env):
    _publish_old(env)
    env.runs.retiring = OLD_VERSIONS
    env.unload_and_wait.error = TritonLoadError("not UNAVAILABLE")

    run_training()

    assert env.runs.deleted == []
    assert all((env.repository / name).exists() for name in OLD_NAMES)
    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1) and env.runs.failed is None  # The new forecaster is served.
    assert env.unloaded == []  # The new forecaster is not unloaded.
    assert (env.repository / NAME).exists()


def test_a_failure_of_the_retention_does_not_fail_the_job(env, caplog):
    env.runs.retiring_error = RuntimeError("database down")

    run_training()

    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1) and env.runs.failed is None
    assert (env.repository / NAME).exists()
    assert any("Retention of connector" in r.getMessage() for r in caplog.records)


def test_finished_jobs_beyond_twice_the_retention_count_are_evicted_when_the_job_completes(env, monkeypatch):
    monkeypatch.setattr(settings.forecast, "forecaster_retention_count", 3)

    run_training()

    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1)
    assert env.runs.evictions == [(CONNECTOR_ID, 6)]


def test_finished_jobs_are_evicted_when_the_job_fails(env):
    env.load_model.outcome = TritonLoadError("bad model")

    run_training()

    assert env.runs.failed is not None
    assert env.runs.evictions == [(CONNECTOR_ID, 2 * settings.forecast.forecaster_retention_count)]


def test_a_failure_of_the_job_eviction_does_not_fail_the_job(env, caplog):
    env.runs.evict_error = RuntimeError("database down")

    run_training()

    assert env.runs.completed == (JOB_ID, MODEL_VERSION, 1) and env.runs.failed is None
    assert any("Eviction of the jobs" in r.getMessage() for r in caplog.records)


def test_retention_does_not_run_when_the_load_fails(env):
    env.load_model.outcome = TritonLoadError("bad model")

    run_training()

    assert env.runs.retention_calls == []


def test_publish_in_progress_is_true_while_the_forecaster_is_published_and_loaded_not_while_training(env, monkeypatch):
    seen = {}
    env.processes.on_worker = lambda scratch: seen.update(training=orchestrator.publish_in_progress())
    load = env.load_model

    async def load_and_look(name):
        seen["load"] = orchestrator.publish_in_progress()
        await load(name)

    monkeypatch.setattr(orchestrator, "load_model", load_and_look)

    run_training()

    assert seen == {"training": False, "load": True}
    assert not orchestrator.publish_in_progress()


def test_publish_in_progress_is_false_again_when_the_load_fails(env):
    env.load_model.outcome = TritonLoadError("bad model")

    run_training()

    assert env.runs.failed is not None
    assert not orchestrator.publish_in_progress()


async def _cancel_during_the_load(env, monkeypatch, cancel_the_unload_too):
    """Cancel run_training while Triton loads, and again while the handler unloads if asked to."""
    in_load, in_unload = asyncio.Event(), asyncio.Event()

    async def load_model(name):
        in_load.set()
        await asyncio.Event().wait()

    async def unload_model(name):
        env.unloaded.append((name, (env.repository / name).exists()))
        in_unload.set()
        if cancel_the_unload_too:
            await asyncio.Event().wait()

    monkeypatch.setattr(orchestrator, "load_model", load_model)
    monkeypatch.setattr(orchestrator, "unload_model", unload_model)
    task = asyncio.ensure_future(orchestrator.run_training(CONNECTOR_ID))
    await in_load.wait()
    task.cancel()
    if cancel_the_unload_too:
        await in_unload.wait()
        task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task


@pytest.mark.parametrize("cancel_the_unload_too", [False, True])
def test_a_cancel_during_the_load_unloads_and_removes_the_published_directory(env, monkeypatch, cancel_the_unload_too):
    asyncio.run(_cancel_during_the_load(env, monkeypatch, cancel_the_unload_too))

    # The unload ran first, with the directory in place. A second cancel, which ends the wait on Triton,
    # still lets the directory go.
    assert env.unloaded == [(NAME, True)]
    assert not (env.repository / NAME).exists()
    assert env.runs.completed is None
    assert not env.scratch.exists()


async def _cancel_while(env, monkeypatch, where):
    """Cancel run_training while the process named ``where`` waits for ever."""
    reached = asyncio.Event()
    scripted = env.processes

    async def process(args, *, name, **kwargs):
        if name == where:
            reached.set()
            await asyncio.Event().wait()
        return await scripted(args, name=name, **kwargs)

    monkeypatch.setattr(orchestrator, "run_process", process)

    task = asyncio.ensure_future(orchestrator.run_training(CONNECTOR_ID))
    await reached.wait()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task


@pytest.mark.parametrize("where", ["data loader", "training worker"])
def test_a_cancel_during_a_run_removes_its_scratch_directory_and_releases_the_lock(env, monkeypatch, where):
    asyncio.run(_cancel_while(env, monkeypatch, where))

    assert not env.scratch.exists()
    assert env.runs.completed is None
    assert env.loaded == [] and list(env.repository.iterdir()) == []  # Nothing was published.
    assert not orchestrator._lock.locked()  # Or no later training could start.


def test_a_cancel_during_a_run_is_not_retried(env, monkeypatch):
    asyncio.run(_cancel_while(env, monkeypatch, "data loader"))

    assert env.sleeps == []
    assert env.runs.attempt_starts == 1


def test_a_worker_that_exits_zero_without_a_model_directory_fails_the_job(env):
    env.script(loader=[OK], worker=[OK]).writes_model = False

    run_training()

    assert env.runs.failed == (
        JOB_ID, "The training run failed with an unexpected FileNotFoundError. The details are in the log.", 1
    )
    assert env.runs.completed is None
    assert env.loaded == [] and env.unloaded == []  # Nothing was handed to Triton.
    assert list(env.repository.iterdir()) == []
    assert not env.scratch.exists()


def test_a_publish_that_fails_fails_the_job_with_a_fixed_text(env):
    (env.repository / NAME).mkdir()  # The target exists.

    run_training()

    assert env.runs.failed == (
        JOB_ID, "The training run failed with an unexpected FileExistsError. The details are in the log.", 1
    )
    assert env.loaded == []
    assert env.unloaded == []  # Nothing was handed to Triton.


def test_an_unexpected_error_fails_the_job_and_its_details_stay_out_of_the_message(env, monkeypatch):
    async def explode(*args, **kwargs):
        raise OSError("connect to 10.1.2.3 as AIS failed")

    monkeypatch.setattr(orchestrator, "run_process", explode)

    run_training()

    assert env.runs.failed == (
        JOB_ID, "The training run failed with an unexpected OSError. The details are in the log.", 0
    )
    assert not env.scratch.exists()


def test_a_database_that_cannot_record_the_failure_does_not_raise(env, caplog):
    env.script(loader=[(FAILS_FOR_GOOD, "gone")])

    def broken(job_id, message, attempts):
        raise RuntimeError("database is down")

    env.runs.mark_failed = broken

    with caplog.at_level("ERROR"):
        run_training()

    assert "Could not mark job 7 FAILED" in caplog.text
