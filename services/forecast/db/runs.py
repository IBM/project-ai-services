"""
The API's database access for a training run, with the API's role.

Neither the data loader nor the training worker has database access. Everything about a run belongs to
the API: the status of the job and of the connector, the timestamps, what the loader reads (the API puts
it in a file) and ``jobs.training_metrics`` and ``jobs.message`` (which the API copies from the files that the
loader and the worker wrote, see forecast.utils.job_files), the number of attempts and the
``forecasters`` row.

Every function is blocking and runs in one transaction of its own: it opens a session, commits when
it returns and rolls back when it raises. The orchestrator calls them directly: the database is
dedicated to this service and the calls are short.
"""
from datetime import datetime, timezone
from typing import Optional
from uuid import UUID

from sqlalchemy import delete, func, insert, null, select, update
from sqlalchemy.orm import Session

from forecast.db.connection import get_db_session
from forecast.db.models import Connector, ConnectorStatus, Forecaster, ForecasterStatus, Job, JobStatus, TrainingConfig
from forecast.errors import PermanentFailure
from forecast.utils.job_files import LoadJob, TrainingJob
from forecast.utils.names import forecaster_name

_INTERRUPTED = "The API stopped before the job finished."


def _now() -> datetime:
    return datetime.now(timezone.utc)


def next_version(connector_id: UUID | str, session: Optional[Session] = None) -> int:
    """The version after the connector's newest forecaster, ``retiring`` ones included. 1 for the first.

    The version counts the forecasters that were published, not the jobs: a job that fails or is skipped
    does not use one up. Only one training runs at a time and retention keeps the newest forecaster, so
    the number cannot repeat. The primary key of ``forecasters`` is the last guard.

    Without ``session`` it runs in a transaction of its own, like the other functions of this module.
    """
    if session is None:
        with get_db_session() as own_session:
            return next_version(connector_id, own_session)
    newest = session.scalar(select(func.max(Forecaster.version)).where(Forecaster.connector_id == connector_id))
    return (newest or 0) + 1


def start_job(connector_id: UUID | str) -> int:
    """Insert a RUNNING job for the connector, set the connector TRAINING and return the job's ``seq``.

    A job exists only from the moment it runs: there is no QUEUED state. The unique index on RUNNING
    jobs is what keeps two trainings from running at once.

    Raises:
        sqlalchemy.exc.IntegrityError: another job is RUNNING (idx_jobs_single_running), or the connector
            does not exist.
    """
    with get_db_session() as session:
        job_id = session.execute(
            insert(Job).values(connector_id=connector_id, status=JobStatus.RUNNING, started_at=_now()).returning(Job.seq)
        ).scalar_one()
        session.execute(
            update(Connector).where(Connector.id == connector_id).values(status=ConnectorStatus.TRAINING, message=None)
        )
        return job_id


def read_load_job(job_id: int) -> LoadJob:
    """Read what the loader needs to read the source: the table, the columns and the connector's details.

    The secret fields of the connection details are still encrypted: only the loader holds the key.

    Raises:
        PermanentFailure: the job, its connector or its training configuration does not exist.
    """
    with get_db_session() as session:
        row = session.execute(
            select(Job.connector_id, TrainingConfig, Connector)
            .select_from(Job)
            .outerjoin(TrainingConfig, TrainingConfig.connector_id == Job.connector_id)
            .outerjoin(Connector, Connector.id == Job.connector_id)
            .where(Job.seq == job_id)
        ).first()
        if row is None:
            raise PermanentFailure(f"Job {job_id} does not exist")
        connector_id, config, connector = row
        if connector_id is None or connector is None:  # The connector was deleted after the job started.
            raise PermanentFailure(f"The connector of job {job_id} does not exist")
        if config is None:
            raise PermanentFailure(f"Connector {connector_id} has no training configuration")
        return LoadJob(
            connector_id=connector_id,
            source_table=config.source_table,
            # Columns to read from the source. Empty means every readable column of the table. The worker
            # then drops the target from the features (training/main.py), so reading it only supplies the labels.
            columns=[*config.input_columns, config.target_column] if config.input_columns else [],
            connection_details=dict(connector.connection_details),
        )


def read_training_job(job_id: int) -> TrainingJob:
    """Read what the worker needs to know about the job. The connector's credentials are not read.

    Raises:
        PermanentFailure: the job, its connector or its training configuration does not exist.
    """
    with get_db_session() as session:
        row = session.execute(
            select(Job.connector_id, TrainingConfig)
            .select_from(Job)
            .outerjoin(TrainingConfig, TrainingConfig.connector_id == Job.connector_id)
            .where(Job.seq == job_id)
        ).first()
        if row is None:
            raise PermanentFailure(f"Job {job_id} does not exist")
        connector_id, config = row
        if connector_id is None:  # The connector was deleted after the job started.
            raise PermanentFailure(f"The connector of job {job_id} does not exist")
        if config is None:
            raise PermanentFailure(f"Connector {connector_id} has no training configuration")
        return TrainingJob(
            job_id=job_id,
            model_version=next_version(connector_id, session),
            connector_id=connector_id,
            source_table=config.source_table,
            target_column=config.target_column,
            input_names=list(config.input_columns),
        )


def start_attempt(job_id: int) -> None:
    """Empty jobs.message and jobs.training_metrics, so that an attempt does not keep what the one before it left."""
    with get_db_session() as session:
        session.execute(update(Job).where(Job.seq == job_id).values(message=None, training_metrics=null()))


def set_training_metrics(job_id: int, result: dict) -> None:
    """Replace jobs.training_metrics with what the worker reported. ``attempts`` is added when the job ends."""
    with get_db_session() as session:
        session.execute(update(Job).where(Job.seq == job_id).values(training_metrics=result))


def set_message(job_id: int, message: Optional[str]) -> None:
    """Replace jobs.message."""
    with get_db_session() as session:
        session.execute(update(Job).where(Job.seq == job_id).values(message=message))


def _finish(session: Session, job: Job, status: JobStatus, message: Optional[str], attempts: int) -> Optional[Connector]:
    # The API copied the worker's result into jobs.training_metrics. Readers tolerate missing keys.
    # The algorithm belongs to the forecaster's metrics, so the job does not keep it.
    metrics = {key: value for key, value in (job.training_metrics or {}).items() if key != "algorithm"}
    job.training_metrics = {**metrics, "attempts": attempts}
    job.status = status
    job.message = message
    job.finished_at = _now()
    connector = session.get(Connector, job.connector_id) if job.connector_id else None
    if connector is not None:
        # Counted here, not from the jobs table: run history deletes old jobs, the counts only grow.
        if status == JobStatus.COMPLETED:
            connector.jobs_completed = (connector.jobs_completed or 0) + 1
        else:
            connector.jobs_failed = (connector.jobs_failed or 0) + 1
    return connector


def mark_completed(job_id: int, version: int, attempts: int) -> None:
    """Record the forecaster ``version`` that the job published, then set the job COMPLETED and its connector TRAINED.

    Raises:
        sqlalchemy.exc.IntegrityError: the forecaster is already recorded.
    """
    with get_db_session() as session:
        job = session.get(Job, job_id)
        result = job.training_metrics or {}
        # The shape of the API's samples: the algorithm, the validation metric, its score, the score on the
        # held-out test rows and the training time. A key that the result lacks is left out.
        wanted = {
            "algorithm": "algorithm",
            "validation_metric": "validation_metric",
            "validation_score": "validation_score",
            "test_score": "test_score",
            "training_seconds": "training_seconds",
            "input_columns": "input_columns",  # What the worker trained on: the forecast API reads it back.
        }
        # The version that this job published, so the run history says which forecaster a job produced.
        job.training_metrics = {**result, "model_version": version}
        session.add(
            Forecaster(
                connector_id=job.connector_id,
                job_id=job_id,
                version=version,
                status=ForecasterStatus.READY,
                metrics={name: result[key] for name, key in wanted.items() if key in result},
            )
        )
        connector = _finish(session, job, JobStatus.COMPLETED, None, attempts)
        if connector is not None:
            connector.status = ConnectorStatus.TRAINED
            connector.message = None
            connector.last_trained_at = job.finished_at


def mark_retiring(connector_id: UUID | str, keep: int) -> list[int]:
    """Mark the ``ready`` forecasters of the connector beyond the newest ``keep`` as ``retiring``.

    Returns the versions of every ``retiring`` forecaster of the connector, oldest first: the ones just
    marked and any that an earlier retention left behind. Versions only grow, so the oldest forecaster has
    the lowest version.
    """
    with get_db_session() as session:
        excess = (
            select(Forecaster.version)
            .where(Forecaster.connector_id == connector_id, Forecaster.status == ForecasterStatus.READY)
            .order_by(Forecaster.version.desc())
            .offset(keep)
        )
        session.execute(
            update(Forecaster)
            .where(Forecaster.connector_id == connector_id, Forecaster.version.in_(excess))
            .values(status=ForecasterStatus.RETIRING)
        )
        return list(
            session.scalars(
                select(Forecaster.version)
                .where(Forecaster.connector_id == connector_id, Forecaster.status == ForecasterStatus.RETIRING)
                .order_by(Forecaster.version.asc())
            ).all()
        )


def delete_forecaster(connector_id: UUID | str, version: int) -> None:
    """Delete the row of a forecaster that is unloaded from Triton and whose directory is removed."""
    with get_db_session() as session:
        session.execute(
            delete(Forecaster).where(Forecaster.connector_id == connector_id, Forecaster.version == version)
        )


def evict_jobs(connector_id: UUID | str, keep: int) -> int:
    """Delete the finished jobs of the connector beyond the newest ``keep``, and return how many went.

    Only ``COMPLETED`` and ``FAILED`` jobs are evicted: a ``RUNNING`` job is never deleted. A forecaster
    keeps its row, because ``forecasters.job_id`` is set to NULL.
    """
    with get_db_session() as session:
        excess = (
            select(Job.seq)
            .where(Job.connector_id == connector_id, Job.status.in_([JobStatus.COMPLETED, JobStatus.FAILED]))
            .order_by(Job.seq.desc())
            .offset(keep)
        )
        result = session.execute(delete(Job).where(Job.seq.in_(excess)))
        return result.rowcount


def mark_failed(job_id: int, message: str, attempts: int) -> None:
    """Set the job FAILED with ``message``, and its connector FAILED."""
    with get_db_session() as session:
        job = session.get(Job, job_id)
        connector = _finish(session, job, JobStatus.FAILED, message, attempts)
        if connector is not None:
            connector.status = ConnectorStatus.FAILED
            connector.message = message


def fail_unfinished_jobs() -> list[int]:
    """Boot recovery: set every job that is still RUNNING FAILED, and the connector that was TRAINING for it.

    No training survives a restart of the API, so a RUNNING job found at startup is one that was cut off.
    There is no QUEUED state: a job exists only from the moment it runs. Returns the ``seq`` of the jobs.
    """
    with get_db_session() as session:
        rows = session.execute(
            update(Job)
            .where(Job.status == JobStatus.RUNNING)
            .values(status=JobStatus.FAILED, message=_INTERRUPTED, finished_at=_now())
            .returning(Job.seq, Job.connector_id)
        ).all()
        connector_ids = {connector_id for _, connector_id in rows if connector_id is not None}
        if connector_ids:
            session.execute(
                update(Connector)
                .where(Connector.id.in_(connector_ids), Connector.status == ConnectorStatus.TRAINING)
                .values(
                    status=ConnectorStatus.FAILED,
                    message=_INTERRUPTED,
                    jobs_failed=Connector.jobs_failed + 1,
                )
            )
        return [seq for seq, _ in rows]


def list_forecaster_names() -> set[str]:
    """The name (directory and Triton model) of every forecaster that has a row, whether its status is ``ready`` or ``retiring``."""
    with get_db_session() as session:
        rows = session.execute(select(Forecaster.connector_id, Forecaster.version)).all()
        return {forecaster_name(connector_id, version) for connector_id, version in rows}


def list_ready_forecaster_names() -> list[str]:
    """The name (directory and Triton model) of every forecaster that serves forecasts: status ``ready``.

    Ordered by version number, newest first, then by connector. A version number counts per connector, so the order
    does not put every connector's newest forecaster first.
    A ``retiring`` forecaster has a row too, but it is on its way out and Triton must not get it back.
    """
    with get_db_session() as session:
        rows = session.execute(
            select(Forecaster.connector_id, Forecaster.version)
            .where(Forecaster.status == ForecasterStatus.READY)
            .order_by(Forecaster.version.desc(), Forecaster.connector_id)
        ).all()
        return [forecaster_name(connector_id, version) for connector_id, version in rows]


def list_scheduled_connectors() -> list[tuple[str, str]]:
    """The ``(connector_id, schedule)`` of every connector whose training configuration has a schedule."""
    with get_db_session() as session:
        rows = session.execute(
            select(TrainingConfig.connector_id, TrainingConfig.schedule).where(TrainingConfig.schedule.is_not(None))
        ).all()
        return [(str(connector_id), schedule) for connector_id, schedule in rows]
