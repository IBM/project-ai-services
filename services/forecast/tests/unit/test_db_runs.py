"""
Unit tests of the API's database access for a training run (db/runs.py).

The session is a mock that stands in for get_db_session, so the tests check what is written and the
SQL that is sent. They do not run the statements: the claim, and its conflict on idx_jobs_single_running,
are not tested against PostgreSQL.
"""
from contextlib import contextmanager
from unittest.mock import MagicMock
from uuid import UUID

import pytest
from sqlalchemy.dialects import postgresql
from sqlalchemy.exc import IntegrityError

from forecast.db import runs
from forecast.db.models import Connector, Forecaster, Job, TrainingConfig
from forecast.errors import PermanentFailure

pytestmark = pytest.mark.unit

CONNECTOR_ID = UUID("c9e66790-7425-40de-944b-e07fc1f90ae7")


def sql(statement) -> str:
    return str(statement.compile(dialect=postgresql.dialect(), compile_kwargs={"literal_binds": True}))


@pytest.fixture
def database(monkeypatch):
    """``database()`` makes runs.get_db_session yield a mock session and returns it.

    ``database.opened`` lists the sessions that were opened: one session is one transaction.
    """
    opened = []

    def install(session=None):
        session = session or MagicMock(name="session")

        @contextmanager
        def get_db_session():
            opened.append(session)
            yield session

        monkeypatch.setattr(runs, "get_db_session", get_db_session)
        return session

    install.opened = opened
    return install


def make_session(database, job=None, connector=None):
    session = database()
    objects = {(Job, 7): job, (Connector, CONNECTOR_ID): connector}
    session.get.side_effect = lambda model, key: objects[(model, key)]
    return session


def test_start_job_inserts_a_running_job_and_sets_the_connector_training(database):
    session = database()
    session.execute.return_value.scalar_one.return_value = 7

    assert runs.start_job(CONNECTOR_ID) == 7

    job_insert, connector_update = (sql(call.args[0]) for call in session.execute.call_args_list)
    assert job_insert.startswith("INSERT INTO jobs (connector_id, status, started_at)")
    assert str(CONNECTOR_ID) in job_insert and "'RUNNING'" in job_insert and "'QUEUED'" not in job_insert
    assert "RETURNING jobs.seq" in job_insert
    assert "UPDATE connectors SET status='TRAINING', message=NULL" in connector_update
    assert str(CONNECTOR_ID) in connector_update


def test_start_job_does_not_touch_the_connector_when_the_insert_fails(database):
    session = database()
    session.execute.side_effect = IntegrityError("insert", {}, Exception("idx_jobs_single_running"))

    with pytest.raises(IntegrityError):
        runs.start_job(CONNECTOR_ID)

    assert session.execute.call_count == 1


def test_the_message_is_replaced(database):
    session = database()

    runs.set_message(7, None)

    assert "message=NULL" in sql(session.execute.call_args.args[0])


def test_an_attempt_starts_without_the_message_and_the_metrics_of_the_one_before(database):
    session = database()

    runs.start_attempt(7)

    update = sql(session.execute.call_args.args[0])
    assert "UPDATE jobs SET message=NULL, training_metrics=NULL WHERE jobs.seq = 7" in update  # SQL NULL, not JSON null.


def test_the_result_that_the_worker_reported_replaces_the_training_metrics(database):
    session = database()

    runs.set_training_metrics(7, {"rows_read": 400})

    compiled = session.execute.call_args.args[0].compile(dialect=postgresql.dialect())
    assert str(compiled).startswith("UPDATE jobs SET training_metrics=")
    assert compiled.params["training_metrics"] == {"rows_read": 400} and compiled.params["seq_1"] == 7


def job_row(connector=True, config=True):
    training_config = TrainingConfig(
        connector_id=CONNECTOR_ID,
        source_table="ORDERS",
        target_column="LATE",
        input_columns=["REGION", "QUANTITY"],  # Stored as a list of names, as the API validates it.
    )
    return (CONNECTOR_ID if connector else None, training_config if config else None)


def test_the_training_job_has_what_the_worker_needs_and_not_the_connector(database):
    session = database()
    session.execute.return_value.first.return_value = job_row()

    session.scalar.return_value = 4  # The connector's newest forecaster.

    job = runs.read_training_job(7)

    assert (job.job_id, job.connector_id, job.source_table, job.target_column) == (7, CONNECTOR_ID, "ORDERS", "LATE")
    assert job.model_version == 5  # The version after the newest forecaster, not the job's seq.
    assert job.input_names == ["REGION", "QUANTITY"] and job.columns == ["REGION", "QUANTITY", "LATE"]
    query = sql(session.execute.call_args.args[0])
    assert "connectors" not in query  # The credentials stay with the loader.


@pytest.mark.parametrize(
    "row, message",
    [
        (None, "Job 7 does not exist"),
        (job_row(connector=False, config=False), "connector of job 7 does not exist"),
        (job_row(config=False), "has no training configuration"),
    ],
)
def test_a_missing_job_connector_or_configuration_is_a_permanent_failure(row, message, database):
    session = database()
    session.execute.return_value.first.return_value = row

    with pytest.raises(PermanentFailure, match=message):
        runs.read_training_job(7)


def load_row(job=True, connector=True, config=True):
    """The row of read_load_job: the job's connector id, its training configuration and the connector."""
    if not job:
        return None
    connector_id, training_config = job_row(connector=connector, config=config)
    row_connector = Connector(id=CONNECTOR_ID, connection_details={"host": "h", "password": "encrypted"})
    return (connector_id, training_config, row_connector if connector else None)


def test_the_load_job_has_what_the_loader_needs_and_the_secrets_still_encrypted(database):
    session = database()
    session.execute.return_value.first.return_value = load_row()

    load = runs.read_load_job(7)

    assert load.connector_id == CONNECTOR_ID and load.source_table == "ORDERS"
    assert load.columns == ["REGION", "QUANTITY", "LATE"]  # The input columns, then the target.
    assert load.connection_details == {"host": "h", "password": "encrypted"}
    assert "connectors" in sql(session.execute.call_args.args[0])


def test_the_load_job_of_a_connector_without_input_columns_asks_for_every_column(database):
    session = database()
    connector_id, training_config, connector = load_row()
    training_config.input_columns = []
    session.execute.return_value.first.return_value = (connector_id, training_config, connector)

    assert runs.read_load_job(7).columns == []


def test_the_load_job_is_read_in_one_transaction(database):
    database().execute.return_value.first.return_value = load_row()

    runs.read_load_job(7)

    assert len(database.opened) == 1


@pytest.mark.parametrize(
    "row, message",
    [
        (load_row(job=False), "Job 7 does not exist"),
        (load_row(connector=False, config=False), "connector of job 7 does not exist"),  # ON DELETE SET NULL.
        ((CONNECTOR_ID, job_row()[1], None), "connector of job 7 does not exist"),
        (load_row(config=False), "has no training configuration"),
    ],
)
def test_a_load_job_that_cannot_be_read_is_a_permanent_failure(row, message, database):
    session = database()
    session.execute.return_value.first.return_value = row

    with pytest.raises(PermanentFailure, match=message):
        runs.read_load_job(7)


def test_mark_completed_records_the_forecaster_and_completes_the_job_and_the_connector(database):
    job = Job(
        seq=7,
        connector_id=CONNECTOR_ID,
        status="RUNNING",
        message="an old message",
        training_metrics={
            "rows_read": 400, "algorithm": "CatBoost", "training_seconds": 12.5,
            "validation_metric": "accuracy", "validation_score": 0.9, "test_score": 0.88,
        },
    )
    connector = Connector(id=CONNECTOR_ID, status="TRAINING", message="old")
    session = make_session(database, job, connector)

    runs.mark_completed(7, 3, attempts=2)

    (forecaster,) = [c.args[0] for c in session.add.call_args_list]
    assert isinstance(forecaster, Forecaster)
    assert (forecaster.connector_id, forecaster.job_id, forecaster.version) == (CONNECTOR_ID, 7, 3)  # The job is 7, the version is not.
    assert forecaster.metrics == {
        "algorithm": "CatBoost", "validation_metric": "accuracy", "validation_score": 0.9,
        "test_score": 0.88, "training_seconds": 12.5,
    }
    assert job.status == "COMPLETED" and job.message is None and job.finished_at is not None
    assert job.training_metrics["attempts"] == 2 and job.training_metrics["rows_read"] == 400  # What the worker wrote is kept.
    assert job.training_metrics["model_version"] == 3  # The published model version is recorded on the job.
    assert "algorithm" not in job.training_metrics  # Only the forecaster keeps it.
    assert connector.status == "TRAINED" and connector.message is None
    assert connector.last_trained_at == job.finished_at


def test_mark_completed_records_the_forecaster_as_ready(database):
    job = Job(seq=7, connector_id=CONNECTOR_ID, status="RUNNING", training_metrics=None)
    session = make_session(database, job, Connector(id=CONNECTOR_ID, status="TRAINING"))

    runs.mark_completed(7, 3, attempts=1)

    assert session.add.call_args.args[0].status == "ready"


def test_mark_completed_keeps_the_input_columns_the_worker_chose_with_the_forecaster(database):
    job = Job(
        seq=7, connector_id=CONNECTOR_ID, status="RUNNING",
        training_metrics={"rows_read": 400, "input_columns": ["REGION", "QUANTITY"]},
    )
    session = make_session(database, job, Connector(id=CONNECTOR_ID, status="TRAINING"))

    runs.mark_completed(7, 3, attempts=1)

    assert session.add.call_args.args[0].metrics == {"input_columns": ["REGION", "QUANTITY"]}


def test_the_first_forecaster_of_a_connector_is_version_1(database):
    session = database()
    session.scalar.return_value = None

    assert runs.next_version(CONNECTOR_ID) == 1


def test_the_next_version_follows_the_newest_forecaster_whatever_its_status_and_not_the_jobs(database):
    session = database()
    session.scalar.return_value = 9

    assert runs.next_version(CONNECTOR_ID) == 10

    query = sql(session.scalar.call_args.args[0])
    assert "max(forecasters.version)" in query and str(CONNECTOR_ID) in query
    assert "status" not in query and "jobs" not in query  # A retiring forecaster still holds its number.


def test_mark_retiring_marks_the_ready_forecasters_beyond_the_newest_and_returns_the_retiring_ones(database):
    session = database()
    session.scalars.return_value.all.return_value = [3, 5]

    assert runs.mark_retiring(CONNECTOR_ID, 2) == [3, 5]

    update_sql = sql(session.execute.call_args.args[0])
    assert "UPDATE forecasters SET status='retiring'" in update_sql
    assert "status = 'ready'" in update_sql and "ORDER BY forecasters.version DESC" in update_sql
    assert "OFFSET 2" in update_sql and str(CONNECTOR_ID) in update_sql
    select_sql = sql(session.scalars.call_args.args[0])
    assert "status = 'retiring'" in select_sql and "ORDER BY forecasters.version ASC" in select_sql
    assert len(database.opened) == 1  # One transaction.


def test_delete_forecaster_deletes_the_row(database):
    session = database()

    runs.delete_forecaster(CONNECTOR_ID, 5)

    statement = sql(session.execute.call_args.args[0])
    assert statement.startswith("DELETE FROM forecasters")
    assert "version = 5" in statement and str(CONNECTOR_ID) in statement


def test_evict_jobs_removes_only_the_finished_jobs_beyond_the_newest_keep(database):
    session = database()
    session.execute.return_value.rowcount = 3

    assert runs.evict_jobs(CONNECTOR_ID, 10) == 3

    statement = sql(session.execute.call_args.args[0])
    assert statement.startswith("DELETE FROM jobs")
    assert str(CONNECTOR_ID) in statement
    assert "'COMPLETED'" in statement and "'FAILED'" in statement and "'RUNNING'" not in statement
    assert "ORDER BY jobs.seq DESC" in statement and "OFFSET 10" in statement


def test_mark_completed_tolerates_a_result_with_missing_keys(database):
    job = Job(seq=7, connector_id=CONNECTOR_ID, status="RUNNING", training_metrics=None)
    session = make_session(database, job, Connector(id=CONNECTOR_ID, status="TRAINING"))

    runs.mark_completed(7, 3, attempts=1)

    assert session.add.call_args.args[0].metrics == {}
    assert job.training_metrics == {"model_version": 3, "attempts": 1}


def test_mark_failed_keeps_what_the_worker_reported_and_fails_the_connector(database):
    job = Job(seq=7, connector_id=CONNECTOR_ID, status="RUNNING", training_metrics={"rows_read": 400})
    connector = Connector(id=CONNECTOR_ID, status="TRAINING", message=None)
    session = make_session(database, job, connector)

    runs.mark_failed(7, "Table X has no rows", attempts=1)

    assert job.status == "FAILED" and job.message == "Table X has no rows" and job.finished_at is not None
    assert job.training_metrics == {"rows_read": 400, "attempts": 1}
    assert connector.status == "FAILED" and connector.message == "Table X has no rows"
    session.add.assert_not_called()


def test_the_job_counts_of_the_connector_only_grow(database):
    completed = Job(seq=7, connector_id=CONNECTOR_ID, status="RUNNING", training_metrics=None)
    connector = Connector(id=CONNECTOR_ID, status="TRAINING", jobs_completed=4, jobs_failed=1)
    make_session(database, completed, connector)
    runs.mark_completed(7, 3, attempts=1)
    assert (connector.jobs_completed, connector.jobs_failed) == (5, 1)

    failed = Job(seq=7, connector_id=CONNECTOR_ID, status="RUNNING", training_metrics=None)
    make_session(database, failed, connector)
    runs.mark_failed(7, "boom", attempts=1)
    assert (connector.jobs_completed, connector.jobs_failed) == (5, 2)


def test_mark_failed_fails_a_job_whose_connector_was_deleted(database):
    job = Job(seq=7, connector_id=None, status="RUNNING", training_metrics=None)
    session = make_session(database, job)

    runs.mark_failed(7, "The connector of job 7 does not exist", attempts=1)

    assert job.status == "FAILED"
    session.get.assert_called_once_with(Job, 7)


@pytest.mark.parametrize(
    "call",
    [
        lambda: runs.start_job(CONNECTOR_ID),
        lambda: runs.start_attempt(7),
        lambda: runs.set_message(7, "m"),
        lambda: runs.set_training_metrics(7, {}),
        lambda: runs.mark_completed(7, 3, attempts=1),
        lambda: runs.mark_failed(7, "m", attempts=1),
    ],
    ids=["start_job", "start_attempt", "set_message", "set_training_metrics", "mark_completed", "mark_failed"],
)
def test_every_function_runs_in_one_transaction_of_its_own(database, call):
    """The orchestrator calls them from threads, so none may depend on a session that the caller holds."""
    make_session(database, Job(seq=7, connector_id=CONNECTOR_ID, status="RUNNING"), Connector(id=CONNECTOR_ID))

    call()

    assert len(database.opened) == 1


# ---------------------------------------------------------------------------
# Boot recovery
# ---------------------------------------------------------------------------


def test_fail_unfinished_jobs_fails_every_running_job_and_its_training_connector(database):
    session = database()
    session.execute.return_value.all.return_value = [(3, CONNECTOR_ID), (4, None)]

    assert runs.fail_unfinished_jobs() == [3, 4]

    jobs_update, connectors_update = (sql(call.args[0]) for call in session.execute.call_args_list)
    assert "UPDATE jobs SET status='FAILED'" in jobs_update and "message='The API stopped" in jobs_update
    assert "finished_at=" in jobs_update and "WHERE jobs.status = 'RUNNING'" in jobs_update
    assert "QUEUED" not in jobs_update
    assert "UPDATE connectors SET status='FAILED'" in connectors_update
    assert "jobs_failed=(connectors.jobs_failed + 1)" in connectors_update
    assert str(CONNECTOR_ID) in connectors_update and "connectors.status = 'TRAINING'" in connectors_update


def test_fail_unfinished_jobs_leaves_the_connectors_alone_when_nothing_was_running(database):
    session = database()
    session.execute.return_value.all.return_value = []

    assert runs.fail_unfinished_jobs() == []

    assert session.execute.call_count == 1


def test_forecaster_names_are_the_directory_names_of_the_rows(database):
    session = database()
    session.execute.return_value.all.return_value = [(CONNECTOR_ID, 7), (CONNECTOR_ID, 9)]

    assert runs.list_forecaster_names() == {f"fc_{CONNECTOR_ID}_7", f"fc_{CONNECTOR_ID}_9"}


def test_ready_forecaster_names_leave_out_the_retiring_rows_and_start_with_the_newest(database):
    session = database()
    session.execute.return_value.all.return_value = [(CONNECTOR_ID, 9), (CONNECTOR_ID, 7)]

    assert runs.list_ready_forecaster_names() == [f"fc_{CONNECTOR_ID}_9", f"fc_{CONNECTOR_ID}_7"]

    statement = sql(session.execute.call_args.args[0])
    assert "forecasters.status = 'ready'" in statement
    assert "ORDER BY forecasters.version DESC" in statement


def test_scheduled_connectors_are_those_with_a_schedule(database):
    session = database()
    session.execute.return_value.all.return_value = [(CONNECTOR_ID, "daily")]

    assert runs.list_scheduled_connectors() == [(str(CONNECTOR_ID), "daily")]
    assert "training_configs.schedule IS NOT NULL" in sql(session.execute.call_args.args[0])
