"""
Scheduling of connector training jobs.

APScheduler starts every training run, inside the API process. The job store is the service's
PostgreSQL database, in the ``scheduler`` schema that the init container creates, so scheduled jobs
survive a restart. ``POST /v1/connectors`` registers a one-off job that fires at once and runs the
connector's first training (orchestrator/run.py), which inserts its own RUNNING job. A connector with a
schedule also gets a cron job, in UTC, that calls the same function. At startup the API registers a cron
job only for a connector that has none, so that the jobs that exist keep their stored next run time.
"""
from datetime import datetime, timezone
from typing import Optional

from apscheduler.events import EVENT_JOB_MAX_INSTANCES, EVENT_JOB_MISSED, JobExecutionEvent, JobSubmissionEvent
from apscheduler.jobstores.sqlalchemy import SQLAlchemyJobStore
from apscheduler.schedulers.asyncio import AsyncIOScheduler
from apscheduler.triggers.cron import CronTrigger
from sqlalchemy.engine import Engine

from common.misc_utils import get_logger
from forecast.db import runs

logger = get_logger("forecast_scheduler")

SCHEDULER_SCHEMA = "scheduler"
# A run that is late by more than this, for example because the API was down, is skipped, not run late.
MISFIRE_GRACE_S = 60
TRAIN_FUNCTION = "forecast.orchestrator.run:run_training"

# The cron fields of each cadence, all in UTC: on the hour, at midnight, on Monday, on the 1st, on 1 January.
CRON_FIELDS = {
    "hourly": {"minute": 0},
    "daily": {"hour": 0, "minute": 0},
    "weekly": {"day_of_week": "mon", "hour": 0, "minute": 0},
    "monthly": {"day": 1, "hour": 0, "minute": 0},
    "yearly": {"month": 1, "day": 1, "hour": 0, "minute": 0},
}

_scheduler: Optional[AsyncIOScheduler] = None


def _first_job_id(connector_id: str) -> str:
    return f"train-first-{connector_id}"


def _cron_job_id(connector_id: str) -> str:
    return f"train-cron-{connector_id}"


def _log_skipped_run(event: JobExecutionEvent | JobSubmissionEvent) -> None:
    """Log a run that APScheduler skipped, with the reason. The run itself is never held back."""
    if event.code == EVENT_JOB_MISSED:
        due = event.scheduled_run_time
        reason = f"it was more than {MISFIRE_GRACE_S}s late, for example because the API was down"
    else:
        due = event.scheduled_run_times[0]
        reason = "the previous run of the job is still going"
    logger.warning(f"Run of {event.job_id} due at {due} skipped: {reason}")


def start_scheduler(engine: Engine) -> AsyncIOScheduler:
    """Create the scheduler on the database ``engine`` and start it. Call it inside the running event loop."""
    global _scheduler
    store = SQLAlchemyJobStore(engine=engine, tableschema=SCHEDULER_SCHEMA)
    _scheduler = AsyncIOScheduler(jobstores={"default": store}, timezone=timezone.utc)
    # Added before the start, so that a run missed while the API was down is logged when the scheduler starts.
    _scheduler.add_listener(_log_skipped_run, EVENT_JOB_MISSED | EVENT_JOB_MAX_INSTANCES)
    _scheduler.start()
    logger.info("Training scheduler started")
    return _scheduler


def stop_scheduler() -> None:
    """Stop the scheduler without waiting for a running training: the API is shutting down."""
    global _scheduler
    scheduler, _scheduler = _scheduler, None
    if scheduler is not None and scheduler.running:
        scheduler.shutdown(wait=False)


def _add_cron_job(connector_id: str, schedule: str, replace: bool) -> None:
    _scheduler.add_job(
        TRAIN_FUNCTION,
        trigger=CronTrigger(timezone=timezone.utc, **CRON_FIELDS[schedule.lower()]),
        args=[connector_id],
        id=_cron_job_id(connector_id),
        replace_existing=replace,
        misfire_grace_time=MISFIRE_GRACE_S,
        max_instances=1,
        coalesce=True,
    )


def register_connector_job(connector_id: str, schedule: Optional[str]) -> None:
    """Register the jobs of a new connector: the first training, which fires at once, and its cron job.

    ``schedule`` is the connector's cadence. When it is None, only the first training runs.

    Raises:
        RuntimeError: the scheduler is not running.
    """
    if _scheduler is None:
        raise RuntimeError("The training scheduler is not running")
    _scheduler.add_job(
        TRAIN_FUNCTION,
        trigger="date",
        run_date=datetime.now(timezone.utc),
        args=[connector_id],
        id=_first_job_id(connector_id),
        replace_existing=True,
        misfire_grace_time=MISFIRE_GRACE_S,
        max_instances=1,
    )
    if schedule:
        _add_cron_job(connector_id, schedule, replace=True)


def register_missing_cron_jobs() -> None:
    """At startup, register the cron job of every connector with a schedule that has none.

    A job that exists is left alone, so it keeps the next run time that the job store holds. Blocking: it
    reads the database. A connector whose job cannot be registered is logged and does not stop the others.

    Raises:
        RuntimeError: the scheduler is not running.
    """
    if _scheduler is None:
        raise RuntimeError("The training scheduler is not running")
    for connector_id, schedule in runs.list_scheduled_connectors():
        if _scheduler.get_job(_cron_job_id(connector_id)) is not None:
            continue
        try:
            _add_cron_job(connector_id, schedule, replace=False)
        except Exception:
            logger.exception(f"The {schedule} training of connector {connector_id} could not be scheduled")
            continue
        logger.info(f"Registered the {schedule} training of connector {connector_id}")
