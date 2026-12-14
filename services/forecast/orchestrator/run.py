"""
One training run, from the APScheduler job to the forecaster in Triton.

``run_training`` is the function that APScheduler fires for a connector, for the first training and for
the scheduled ones. Under an in-process lock, so that only one training runs at a time (a run that fires
meanwhile is skipped), it inserts the connector's job as RUNNING and
runs an *attempt*: the data loader subprocess, then the training worker subprocess, each in its own
process group with a time limit (the worker also with a memory limit). A failed attempt is run again
after TRAINING_RETRY_DELAY_SECONDS, up to TRAINING_MAX_ATTEMPTS in total, unless the process exited
with the code for a failure that would only repeat. Each attempt starts from an empty scratch
directory, so a retry reads the source again.

Only after a successful attempt does the API publish the model directory to the repository volume,
load it into Triton and record it in ``forecasters``. The publish and the record run once. The load is
retried on its own, with the same number of tries and the same wait as the attempts, because a failed
load must not train the model again. The job ends COMPLETED or FAILED, and an unexpected error ends it
FAILED too, so a RUNNING row never blocks later trainings.

Neither the data loader nor the training worker has database access. The API tells the loader what to
read in ``load.json`` and the worker what to train in ``job.json`` and, after each ends, copies what
it reported in ``failure.json`` (and the worker's ``result.json``) to jobs.message and jobs.training_metrics
(forecast.utils.job_files). A process that was killed, or that died before it could report, leaves no
message, so the API writes one. Both inherit the API's environment without the database settings. The
loader keeps the encryption key, which it needs to decrypt the connector's secrets, and the worker does
not get it.
"""
import asyncio
import os
import shutil
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Callable, Optional

from sqlalchemy.exc import IntegrityError

from common.misc_utils import get_logger
from forecast.db import runs
from forecast.errors import EXIT_PERMANENT, PermanentFailure
from forecast.orchestrator.process import ProcessResult, run_process
from forecast.orchestrator.publish import publish
from forecast.settings import settings
from forecast.triton_client.triton import TritonLoadError, load_model, unload_and_wait, unload_model
from forecast.utils import job_files
from forecast.utils.names import forecaster_name

logger = get_logger("forecast_orchestrator")

# The loader's own client timeouts (connect and query) fire first and give a message. The time limit of
# its process is only the backstop behind them.
LOADER_GRACE_S = 60
# DEFAULT_TIME_LIMIT_SECONDS bounds AutoGluon's fit. Reading the data, the split and the ONNX export
# come on top of it.
WORKER_GRACE_S = 300

# Neither process has any use for the database: the settings of the API's database (POSTGRES_*, DB_*) are
# not passed on. The loader keeps the encryption key (DB_ENCRYPTION_KEY) to decrypt the connector's secrets;
# the worker, which never sees them, does not get it.
_DATABASE_SETTINGS = ("POSTGRES_", "DB_")
_ENCRYPTION_KEY = "DB_ENCRYPTION_KEY"

_MAX_MESSAGE_CHARS = job_files.MAX_MESSAGE_CHARS
_UNEXPECTED_FAILURE = "The training run failed with an unexpected {name}. The details are in the log."
# What a RUNNING job says once its data is read, until the job ends: a failure replaces it, the end of the
# job and the start of the next attempt clear it.
_TRAINING = "Data loaded. Training the model."

# Named here so that a test can replace the wait between attempts without touching asyncio.
_sleep = asyncio.sleep

# One training at a time. The unique index on RUNNING jobs enforces it in the database as well.
_lock = asyncio.Lock()
_SINGLE_RUNNING_INDEX = "idx_jobs_single_running"


# True while a training publishes its model, loads it into Triton and applies the retention: the steps that
# change what Triton must serve. The training itself, the longest step, does not touch Triton.
_publishing = False


def publish_in_progress() -> bool:
    """True while a training publishes, loads into Triton or retires forecasters (not while it only trains)."""
    return _publishing


@dataclass(frozen=True)
class AttemptFailure:
    """Why an attempt failed. ``message`` is written for the user."""

    message: str
    permanent: bool


def _loader_env() -> dict[str, str]:
    return {
        key: value
        for key, value in os.environ.items()
        if key == _ENCRYPTION_KEY or not key.startswith(_DATABASE_SETTINGS)
    }


def _worker_env() -> dict[str, str]:
    return {key: value for key, value in os.environ.items() if not key.startswith(_DATABASE_SETTINGS)}


def _scratch(job_id: int) -> Path:
    return settings.forecast.scratch_dir / f"run-{job_id}"


def _describe(who: str, result: ProcessResult, limit_s: int, memory_limit_mb: Optional[int]) -> Optional[str]:
    """The message for a process that was stopped, or None when it exited by itself."""
    if result.timed_out:
        return f"The {who} was stopped after the time limit of {limit_s} s."
    if result.memory_exceeded:
        return f"The {who} was stopped after it used more than {memory_limit_mb} MB of memory."
    if result.exit_code < 0:
        return f"The {who} was killed by signal {-result.exit_code}."
    return None


def _failed(
    job_id: int,
    who: str,
    result: ProcessResult,
    limit_s: int,
    reported: Callable[[], Optional[str]],
    memory_limit_mb: Optional[int] = None,
) -> AttemptFailure:
    """Turn the end of a failed process into an AttemptFailure, and store its message in jobs.message.

    ``reported`` returns the message that the process left in failure.json, or None. A process that was
    stopped could not have left one that is trustworthy, and one that left none gets a message from the API.
    """
    stopped = _describe(who, result, limit_s, memory_limit_mb)
    permanent = result.exit_code == EXIT_PERMANENT and stopped is None
    left = None if stopped else reported()
    message = stopped or left or f"The {who} exited with code {result.exit_code}."
    runs.set_message(job_id, message)
    return AttemptFailure(message, permanent)


async def _attempt(job_id: int) -> Optional[AttemptFailure]:
    """Run the loader, then the worker, on an empty scratch directory. Return None on success."""
    config = settings.forecast
    scratch = _scratch(job_id)
    shutil.rmtree(scratch, ignore_errors=True)
    scratch.mkdir(mode=0o755, parents=True)
    # The message and the result of the attempt before must not outlive it.
    runs.start_attempt(job_id)

    try:
        load = runs.read_load_job(job_id)
    except PermanentFailure as exc:
        runs.set_message(job_id, str(exc))
        return AttemptFailure(str(exc), permanent=True)
    load_file = await asyncio.to_thread(job_files.write_load, scratch, load)

    data, model = scratch / "data.parquet", scratch / "model"
    loader_limit = config.connector_connect_timeout_s + config.connector_query_timeout_s + LOADER_GRACE_S
    loader = await run_process(
        [sys.executable, "-m", "forecast.data_loader", str(load_file), str(data)],
        name="data loader",
        timeout_s=loader_limit,
        env=_loader_env(),
    )
    if not loader.ok:
        return _failed(job_id, "data loader", loader, loader_limit, lambda: job_files.read_failure(scratch))

    try:
        # The job or its connector may be gone by now.
        job = runs.read_training_job(job_id)
    except PermanentFailure as exc:
        runs.set_message(job_id, str(exc))
        return AttemptFailure(str(exc), permanent=True)
    job_file = await asyncio.to_thread(job_files.write_job, scratch, job)
    # The loader is done: say what the job is doing now.
    runs.set_message(job_id, _TRAINING)

    worker_limit = config.default_time_limit_seconds + WORKER_GRACE_S
    worker = await run_process(
        [sys.executable, "-m", "forecast.training", str(job_file), str(data), str(model)],
        name="training worker",
        timeout_s=worker_limit,
        memory_limit_mb=config.worker_memory_limit_mb,
        env=_worker_env(),
    )
    # What the worker reported is kept whether it succeeded or not: a failed job shows the rows it read.
    # The files are read once the process is gone, so nothing is written to them any more.
    result = await asyncio.to_thread(job_files.read_result, scratch)
    if result:
        runs.set_training_metrics(job_id, result)
    if not worker.ok:
        return _failed(
            job_id, "training worker", worker, worker_limit,
            lambda: job_files.read_failure(scratch), config.worker_memory_limit_mb,
        )
    if not result:
        # The worker exited 0, so it wrote its final result. An empty one means result.json is missing, corrupt or
        # over the size limit. Without the columns it trained on, the forecast API could not validate rows.
        # Training again leaves the same file, so this does not get another attempt.
        message = f"The training worker left no usable {job_files.RESULT_FILE}."
        logger.error("Job %s: %s", job_id, message)
        runs.set_message(job_id, message)
        return AttemptFailure(message, permanent=True)
    return None


async def _attempts(job_id: int) -> tuple[int, Optional[AttemptFailure]]:
    """Run attempts until one succeeds, one fails for good or TRAINING_MAX_ATTEMPTS is reached."""
    config = settings.forecast
    attempt = 0
    while True:
        attempt += 1
        failure = await _attempt(job_id)
        if failure is None or failure.permanent or attempt >= config.training_max_attempts:
            return attempt, failure
        logger.warning(
            "Job %s attempt %s of %s failed: %s Retrying in %s s",
            job_id, attempt, config.training_max_attempts, failure.message, config.training_retry_delay_seconds,
        )
        await _sleep(config.training_retry_delay_seconds)


async def _load_with_retries(name: str, job_id: int) -> None:
    """Load the published forecaster into Triton, again after TRAINING_RETRY_DELAY_SECONDS when it fails.

    At most TRAINING_MAX_ATTEMPTS loads in total. Only the load is repeated, not the training, which is
    already done. A load that failed or timed out on the client may still have completed in Triton, so
    it is unloaded before the next one.

    Raises:
        TritonLoadError: the last load failed.
    """
    config = settings.forecast
    attempt = 0
    while True:
        attempt += 1
        try:
            await load_model(name)
            return
        except TritonLoadError as exc:
            if attempt >= config.training_max_attempts:
                raise
            logger.warning(
                "Job %s load %s of %s failed: %s Retrying in %s s",
                job_id, attempt, config.training_max_attempts, exc, config.training_retry_delay_seconds,
            )
            await unload_model(name)
            await _sleep(config.training_retry_delay_seconds)


async def _publish_and_load(connector_id: str, job_id: int, attempts: int) -> None:
    """Publish the worker's model directory, load it into Triton and record it.

    The publish and the record are made once. The load is retried (``_load_with_retries``), without
    training again. A published directory that Triton does not load, or that cannot be recorded, is
    removed again, after a best-effort unload so that Triton does not keep serving a forecaster that has
    no record. A load that failed or timed out on the client may still have completed in Triton, hence
    the unload there too.

    Raises:
        TritonLoadError: Triton could not load the forecaster.
    """
    global _publishing
    _publishing = True
    try:
        # The worker named the model the same way: nothing else trains for this connector in between.
        version = runs.next_version(connector_id)
        name = forecaster_name(connector_id, version)
        published = await asyncio.to_thread(
            publish, settings.forecast.model_repo_path, job_id, name, _scratch(job_id) / "model"
        )
        try:
            await _load_with_retries(name, job_id)
            runs.mark_completed(job_id, version, attempts)
        except BaseException:
            try:
                await unload_model(name)
            finally:  # Also when this wait is cancelled in turn, as at shutdown: the directory must go.
                shutil.rmtree(published, ignore_errors=True)
            raise
        await _apply_retention(connector_id)
    finally:
        _publishing = False


async def _apply_retention(connector_id: str) -> None:
    """Retire the connector's forecasters beyond the newest FORECASTER_RETENTION_COUNT.

    Per forecaster, oldest first: its row becomes ``retiring``, Triton unloads it and reports it
    UNAVAILABLE, its directory is deleted, and its row is deleted. The new forecaster is already loaded
    and recorded, so a failure here never fails the job: the forecaster stays ``retiring`` with its
    directory, and the next retention finishes it.
    """
    try:
        versions = runs.mark_retiring(connector_id, settings.forecast.forecaster_retention_count)
        for version in versions:
            name = forecaster_name(connector_id, version)
            await unload_and_wait(name)
            await asyncio.to_thread(shutil.rmtree, settings.forecast.model_repo_path / name, ignore_errors=True)
            runs.delete_forecaster(connector_id, version)
            logger.info("Forecaster %s retired", name)
    except Exception:
        logger.exception("Retention of connector %s did not finish", connector_id)


def _evict_jobs(connector_id: str) -> None:
    """Delete the finished jobs of the connector beyond the newest twice FORECASTER_RETENTION_COUNT.

    A failure is logged: the run history is not worth failing a job for.
    """
    try:
        evicted = runs.evict_jobs(connector_id, 2 * settings.forecast.forecaster_retention_count)
        if evicted:
            logger.info("Evicted %s finished job(s) of connector %s", evicted, connector_id)
    except Exception:
        logger.exception("Eviction of the jobs of connector %s did not finish", connector_id)


def _fail(job_id: int, message: str, attempts: int) -> None:
    try:
        runs.mark_failed(job_id, message[:_MAX_MESSAGE_CHARS], attempts)
    except Exception:
        # The database is down. The job stays RUNNING until the boot recovery fails it.
        logger.exception("Could not mark job %s FAILED", job_id)


async def run_training(connector_id: str) -> None:
    """Train the connector: insert a RUNNING job for it and run it. This is the function that APScheduler fires.

    A run that fires while another training is running is skipped, not held back.
    """
    # No await between this check and the acquire, so no other run can take the lock in between.
    if _lock.locked():
        logger.warning("Training of connector %s skipped: a training is already running", connector_id)
        return
    async with _lock:
        try:
            job_id = runs.start_job(connector_id)
        except IntegrityError as exc:
            if _SINGLE_RUNNING_INDEX in str(exc.orig):
                logger.warning("Training of connector %s skipped: another job is RUNNING", connector_id)
            else:  # For example, the connector no longer exists.
                logger.exception("Training of connector %s skipped: its job could not be started", connector_id)
            return
        except Exception:
            # No job was inserted, so nothing was started. The connector keeps its status.
            logger.exception("Training of connector %s skipped: its job could not be started", connector_id)
            return

        attempts = 0
        try:
            attempts, failure = await _attempts(job_id)
            if failure is not None:
                logger.error("Job %s failed after %s attempt(s): %s", job_id, attempts, failure.message)
                _fail(job_id, failure.message, attempts)
                return
            # Not part of _attempts: the model is trained by now. A retry because Triton did not load it
            # would train it again, the longest step, to repeat a step that did not fail. So the load is
            # retried on its own (_load_with_retries), and a failed publish, load or record fails the job.
            await _publish_and_load(connector_id, job_id, attempts)
            logger.info("Job %s completed after %s attempt(s)", job_id, attempts)
        except TritonLoadError as exc:
            logger.error("Job %s failed: %s", job_id, exc)
            _fail(job_id, str(exc), attempts)
        except Exception as exc:
            logger.exception("Job %s failed", job_id)
            _fail(job_id, _UNEXPECTED_FAILURE.format(name=type(exc).__name__), attempts)
        finally:
            shutil.rmtree(_scratch(job_id), ignore_errors=True)
            _evict_jobs(connector_id)
