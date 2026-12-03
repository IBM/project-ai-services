"""
Unit tests of the training scheduler (training/scheduler.py).

The job store is replaced by APScheduler's in-memory one, so the tests run the real scheduler on the
real event loop: the job that POST /v1/connectors registers fires at once and calls the job function with
the connector id, also when the endpoint (a plain function in a worker thread) registers it.
"""
import asyncio
from datetime import datetime, timedelta, timezone
from unittest.mock import MagicMock

import pytest
from apscheduler.jobstores.memory import MemoryJobStore
from apscheduler.triggers.date import DateTrigger
from apscheduler.triggers.interval import IntervalTrigger

from forecast.orchestrator import run as orchestrator
from forecast.training import scheduler

pytestmark = pytest.mark.unit

CONNECTOR_ID = "c9e66790-7425-40de-944b-e07fc1f90ae7"


@pytest.fixture
def store(monkeypatch):
    """The scheduler's job store, replaced by an in-memory one that records how it was made."""
    made = MagicMock(side_effect=lambda **kwargs: MemoryJobStore())
    monkeypatch.setattr(scheduler, "SQLAlchemyJobStore", made)
    monkeypatch.setattr(scheduler, "_scheduler", None)
    return made


@pytest.fixture
def fired(monkeypatch):
    """Replace the job function, which APScheduler resolves from its text reference when a job is added."""
    calls = []

    async def run_training(connector_id):
        calls.append(connector_id)

    monkeypatch.setattr(orchestrator, "run_training", run_training)
    return calls


async def until(condition, seconds=5.0):
    for _ in range(int(seconds / 0.05)):
        if condition():
            return True
        await asyncio.sleep(0.05)
    return False


def test_register_before_the_scheduler_started_is_an_error(store):
    with pytest.raises(RuntimeError, match="not running"):
        scheduler.register_connector_job(CONNECTOR_ID, None)


def test_the_job_store_is_the_scheduler_schema_of_the_service_database(store):
    engine = object()

    async def scenario():
        scheduler.start_scheduler(engine)
        scheduler.stop_scheduler()

    asyncio.run(scenario())

    store.assert_called_once_with(engine=engine, tableschema="scheduler")


def test_the_first_training_fires_at_once_with_the_connector_id(store, fired):
    async def scenario():
        scheduler.start_scheduler(object())
        try:
            scheduler.register_connector_job(CONNECTOR_ID, None)
            return await until(lambda: fired)
        finally:
            scheduler.stop_scheduler()

    assert asyncio.run(scenario())
    assert fired == [CONNECTOR_ID]


def test_the_endpoint_registers_the_job_from_a_worker_thread(store, fired):
    async def scenario():
        scheduler.start_scheduler(object())
        try:
            await asyncio.to_thread(scheduler.register_connector_job, CONNECTOR_ID, "daily")
            return await until(lambda: fired)
        finally:
            scheduler.stop_scheduler()

    assert asyncio.run(scenario())
    assert fired == [CONNECTOR_ID]


def test_the_job_is_registered_once_per_connector_and_skipped_when_late(store, fired):
    async def scenario():
        sched = scheduler.start_scheduler(object())
        try:
            # Paused, so that the job stays in the store to inspect.
            sched.pause()
            scheduler.register_connector_job(CONNECTOR_ID, None)
            scheduler.register_connector_job(CONNECTOR_ID, None)
            return sched.get_jobs()
        finally:
            scheduler.stop_scheduler()

    (job,) = asyncio.run(scenario())

    assert job.id == f"train-{CONNECTOR_ID}"
    assert job.args == (CONNECTOR_ID,)
    assert job.misfire_grace_time == scheduler.MISFIRE_GRACE_S
    assert job.max_instances == 1


def test_the_job_function_is_named_by_reference_so_that_the_job_store_can_pickle_it():
    # SQLAlchemyJobStore pickles the job, which works for a function that it can import again.
    import importlib

    module, _, name = "forecast.orchestrator.run:run_training".partition(":")
    assert getattr(importlib.import_module(module), name) is orchestrator.run_training


def test_stop_scheduler_is_safe_before_start_and_twice(store):
    scheduler.stop_scheduler()

    async def scenario():
        scheduler.start_scheduler(object())
        scheduler.stop_scheduler()
        scheduler.stop_scheduler()

    asyncio.run(scenario())

    assert scheduler._scheduler is None


# ---------------------------------------------------------------------------
# Interval jobs, startup registration and skipped runs
# ---------------------------------------------------------------------------

OTHER_ID = "0b8f6a4e-1d7c-4c53-9a39-5f0e4c1a2b11"


@pytest.fixture
def scheduled(monkeypatch):
    """The connectors that the database says have a schedule."""
    rows = []
    monkeypatch.setattr(scheduler.runs, "list_scheduled_connectors", lambda: rows)
    return rows


def paused(scenario):
    """Run ``scenario(sched)`` on a started scheduler that is paused, so that the jobs stay in the store."""

    async def main():
        sched = scheduler.start_scheduler(object())
        try:
            sched.pause()
            return scenario(sched)
        finally:
            scheduler.stop_scheduler()

    return asyncio.run(main())


def test_a_schedule_registers_one_job_with_an_interval_trigger(store, fired):
    def scenario(sched):
        scheduler.register_connector_job(CONNECTOR_ID, "daily")
        return sched.get_jobs()

    (job,) = paused(scenario)

    assert job.id == f"train-{CONNECTOR_ID}"
    assert isinstance(job.trigger, IntervalTrigger)
    assert job.args == (CONNECTOR_ID,)
    assert job.misfire_grace_time == scheduler.MISFIRE_GRACE_S and job.max_instances == 1


def test_no_schedule_means_a_one_off_job(store, fired):
    def scenario(sched):
        scheduler.register_connector_job(CONNECTOR_ID, None)
        return sched.get_jobs()

    (job,) = paused(scenario)

    assert job.id == f"train-{CONNECTOR_ID}"
    assert isinstance(job.trigger, DateTrigger)


@pytest.mark.parametrize(
    "schedule, seconds",
    [
        ("hourly", 3600),
        ("daily", 86400),
        ("weekly", 7 * 86400),
        ("monthly", 30 * 86400),  # No calendar months in an interval.
        ("yearly", 365 * 86400),  # No calendar years either.
        ("Daily", 86400),  # The database compares in lower case, so the case is not significant.
    ],
)
def test_each_cadence_is_an_interval_in_seconds(store, fired, schedule, seconds):
    def scenario(sched):
        scheduler.register_connector_job(CONNECTOR_ID, schedule)
        return sched.get_job(f"train-{CONNECTOR_ID}")

    job = paused(scenario)

    assert job.trigger.interval == timedelta(seconds=seconds)


def test_every_cadence_of_the_api_is_known_to_the_scheduler():
    from typing import get_args

    from forecast.models import Schedule

    assert set(get_args(Schedule)) == set(scheduler.INTERVAL_SECONDS)


def test_a_new_connector_fires_at_once_and_a_late_registration_waits_one_interval(store, fired):
    def scenario(sched):
        scheduler.register_connector_job(CONNECTOR_ID, "daily")
        scheduler.register_connector_job(OTHER_ID, "daily", fire_immediately=False)
        return sched.get_job(f"train-{CONNECTOR_ID}").next_run_time, sched.get_job(f"train-{OTHER_ID}").next_run_time

    now = datetime.now(timezone.utc)
    first, later = paused(scenario)

    assert abs((first - now).total_seconds()) < 5
    assert abs((later - now - timedelta(days=1)).total_seconds()) < 5


def test_the_first_training_of_a_scheduled_connector_fires_at_once_and_recurs(store, fired, monkeypatch):
    # An interval of one second instead of an hour, so that the test does not wait.
    monkeypatch.setitem(scheduler.INTERVAL_SECONDS, "hourly", 1)

    async def scenario():
        scheduler.start_scheduler(object())
        try:
            scheduler.register_connector_job(CONNECTOR_ID, "hourly")
            return await until(lambda: len(fired) >= 2, seconds=5)
        finally:
            scheduler.stop_scheduler()

    assert asyncio.run(scenario())
    assert fired[:2] == [CONNECTOR_ID, CONNECTOR_ID]  # The first training, then a recurring run.


def test_startup_registers_a_job_only_for_a_connector_that_has_none(store, fired, scheduled):
    scheduled.extend([(CONNECTOR_ID, "daily"), (OTHER_ID, "weekly")])

    def scenario(sched):
        scheduler.register_connector_job(CONNECTOR_ID, "daily")
        stored = sched.get_job(f"train-{CONNECTOR_ID}")
        sched.modify_job(stored.id, next_run_time=datetime.now(timezone.utc) + timedelta(hours=5))
        kept = sched.get_job(stored.id).next_run_time

        scheduler.register_missing_scheduled_jobs()

        return kept, sched.get_job(stored.id).next_run_time, sched.get_job(f"train-{OTHER_ID}")

    kept, after, added = paused(scenario)

    assert after == kept  # The job that existed keeps its stored next run time.
    assert added is not None and added.args == (OTHER_ID,)


def test_a_job_registered_at_startup_waits_one_interval(store, fired, scheduled):
    scheduled.append((OTHER_ID, "weekly"))

    def scenario(sched):
        scheduler.register_missing_scheduled_jobs()
        return sched.get_job(f"train-{OTHER_ID}").next_run_time

    now = datetime.now(timezone.utc)
    next_run = paused(scenario)

    assert abs((next_run - now - timedelta(days=7)).total_seconds()) < 5


def test_startup_registers_nothing_for_a_connector_without_a_schedule(store, fired, scheduled):
    def scenario(sched):
        scheduler.register_missing_scheduled_jobs()
        return sched.get_jobs()

    assert paused(scenario) == []


def test_startup_goes_on_when_one_connector_cannot_be_scheduled(store, fired, scheduled, caplog):
    scheduled.extend([(CONNECTOR_ID, "fortnightly"), (OTHER_ID, "daily")])

    def scenario(sched):
        scheduler.register_missing_scheduled_jobs()
        return [job.id for job in sched.get_jobs()]

    with caplog.at_level("ERROR"):
        ids = paused(scenario)

    assert ids == [f"train-{OTHER_ID}"]
    assert CONNECTOR_ID in caplog.text


def test_startup_registration_needs_a_running_scheduler(store, scheduled):
    with pytest.raises(RuntimeError, match="not running"):
        scheduler.register_missing_scheduled_jobs()


def test_a_run_missed_while_the_api_was_down_is_skipped_and_logged_with_the_reason(store, fired, caplog):
    async def scenario():
        sched = scheduler.start_scheduler(object())
        try:
            late = datetime.now(timezone.utc) - timedelta(seconds=scheduler.MISFIRE_GRACE_S + 30)
            sched.add_job(
                scheduler.TRAIN_FUNCTION,
                trigger="date",
                run_date=late,
                args=[CONNECTOR_ID],
                id="late",
                misfire_grace_time=scheduler.MISFIRE_GRACE_S,
                # APScheduler runs a job that is already late at once, in the first wakeup, and skips it there.
            )
            return await until(lambda: "skipped" in caplog.text)
        finally:
            scheduler.stop_scheduler()

    with caplog.at_level("WARNING"):
        assert asyncio.run(scenario())

    assert fired == []
    assert "Run of late due at" in caplog.text and "API was down" in caplog.text
