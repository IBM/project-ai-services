"""
Scheduling of connector training jobs.

APScheduler starts every training run, inside the API process. The job store is the service's
PostgreSQL database, in the ``scheduler`` schema that the init container creates, so scheduled jobs
survive a restart. There is one job per connector, and it calls the connector's training
(orchestrator/run.py), which inserts its own RUNNING job. ``POST /v1/connectors`` registers it: a one-off
job that fires at once when the connector has no schedule, or an interval job whose first run is at once
and which then recurs when it has one. At startup the API registers a job only for
a scheduled connector that has none, so that the jobs that exist keep their stored next run time.
"""
from datetime import datetime, timedelta, timezone
from typing import Optional

from apscheduler.events import EVENT_JOB_MAX_INSTANCES, EVENT_JOB_MISSED, JobExecutionEvent, JobSubmissionEvent
from apscheduler.jobstores.sqlalchemy import SQLAlchemyJobStore
from apscheduler.schedulers.asyncio import AsyncIOScheduler
from apscheduler.triggers.date import DateTrigger
from apscheduler.triggers.interval import IntervalTrigger
from sqlalchemy.engine import Engine

from common.misc_utils import get_logger
from forecast.db import runs

logger = get_logger("forecast_scheduler")

SCHEDULER_SCHEMA = "scheduler"
# A run that is late by more than this, for example because the API was down, is skipped, not run late.
MISFIRE_GRACE_S = 60
TRAIN_FUNCTION = "forecast.orchestrator.run:run_training"

# An interval has no calendar months or years: a month is 30 days and a year is 365 days. A job keeps the
# phase of its first run, so a run is not at a fixed time of day or of the week.
INTERVAL_SECONDS = {
    "hourly": 60 * 60,
    "daily": 24 * 60 * 60,
    "weekly": 7 * 24 * 60 * 60,
    "monthly": 30 * 24 * 60 * 60,
    "yearly": 365 * 24 * 60 * 60,
}

_scheduler: Optional[AsyncIOScheduler] = None


def _job_id(connector_id: str) -> str:
    return f"train-{connector_id}"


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


def register_connector_job(connector_id: str, schedule: Optional[str], fire_immediately: bool = True) -> None:
    """Register the training job of a connector.

    ``schedule`` is the connector's cadence: the job then recurs at that interval. When it is None, the job
    is one-off. ``fire_immediately`` makes the first run happen now, as for a new connector, instead of one
    interval from now.

    Raises:
        RuntimeError: the scheduler is not running.
        KeyError: ``schedule`` is not a known cadence.
    """
    if _scheduler is None:
        raise RuntimeError("The training scheduler is not running")
    now = datetime.now(timezone.utc)
    job_kwargs: dict = {}
    if schedule:
        seconds = INTERVAL_SECONDS[schedule.lower()]
        start_date = now if fire_immediately else now + timedelta(seconds=seconds)
        trigger = IntervalTrigger(seconds=seconds, start_date=start_date, timezone=timezone.utc)
        # The first run of an interval job is otherwise one interval after its start date.
        if fire_immediately:
            job_kwargs["next_run_time"] = now
    else:
        trigger = DateTrigger(run_date=now, timezone=timezone.utc)
    _scheduler.add_job(
        TRAIN_FUNCTION,
        trigger=trigger,
        args=[connector_id],
        id=_job_id(connector_id),
        replace_existing=True,
        misfire_grace_time=MISFIRE_GRACE_S,
        max_instances=1,
        coalesce=True,
        **job_kwargs,
    )


def register_missing_scheduled_jobs() -> None:
    """At startup, register the job of every connector with a schedule that has none.

    A job that exists is left alone, so it keeps the next run time that the job store holds. A job that is
    registered here waits one interval: the connector's first training ran long ago. Blocking: it reads the
    database. A connector whose job cannot be registered is logged and does not stop the others.

    Raises:
        RuntimeError: the scheduler is not running.
    """
    if _scheduler is None:
        raise RuntimeError("The training scheduler is not running")
    for connector_id, schedule in runs.list_scheduled_connectors():
        if _scheduler.get_job(_job_id(connector_id)) is not None:
            continue
        try:
            register_connector_job(connector_id, schedule, fire_immediately=False)
        except Exception:
            logger.exception(f"The {schedule} training of connector {connector_id} could not be scheduled")
            continue
        logger.info(f"Registered the {schedule} training of connector {connector_id}")
