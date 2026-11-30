"""
Unit tests of the data loader's entry point (data_loader/main.py).

The loader is replaced by a stand-in and the load file is a real one, so the tests check what the
entry point reads, what it hands to the loader, and which exit code and failure file each failure gets.
The entry point has no database access: nothing here fakes a session.
"""
import json
import runpy
import subprocess
import sys
from types import SimpleNamespace
from uuid import UUID

import pytest

from forecast.data_loader import main as loader_main
from forecast.errors import EXIT_FAILURE, EXIT_OK, EXIT_PERMANENT, PermanentFailure, TransientFailure
from forecast.utils import job_files
from forecast.utils.job_files import LoadJob

pytestmark = pytest.mark.unit

CONNECTOR_ID = UUID("c9e66790-7425-40de-944b-e07fc1f90ae7")
CONNECTION = {"host": "h", "password": "encrypted"}
LOAD = LoadJob(
    connector_id=CONNECTOR_ID,
    source_table="SALES.ORDERS",
    columns=["REGION", "QUANTITY", "LATE"],  # The input columns, then the target.
    connection_details=CONNECTION,
)


@pytest.fixture
def load_file(tmp_path):
    return job_files.write_load(tmp_path, LOAD)


def stand_in_loader(monkeypatch, outcome=None):
    """Replace the loader and record its calls. ``outcome`` is an exception to raise, or None."""
    calls = []

    def load_training_data(**kwargs):
        calls.append(kwargs)
        if outcome:
            raise outcome
        return SimpleNamespace(rows_written=123)

    monkeypatch.setattr(loader_main, "load_training_data", load_training_data)
    return calls


def test_reads_the_load_file_and_hands_the_loader_what_it_needs(monkeypatch, tmp_path, load_file):
    calls = stand_in_loader(monkeypatch)
    output = tmp_path / "scratch" / "attempt" / "data.parquet"

    assert loader_main.main([str(load_file), str(output)]) == EXIT_OK

    assert calls == [
        {
            "table": "SALES.ORDERS",
            "columns": ["REGION", "QUANTITY", "LATE"],
            "output_path": output,
            "connector_id": str(CONNECTOR_ID),
            "connection_details": CONNECTION,  # Still encrypted; only the loader decrypts it.
        }
    ]
    assert output.parent.is_dir()
    assert job_files.read_failure(tmp_path) is None


def test_a_missing_load_file_fails_permanently_and_leaves_a_message(monkeypatch, tmp_path):
    calls = stand_in_loader(monkeypatch)

    assert loader_main.main([str(tmp_path / "load.json"), str(tmp_path / "data.parquet")]) == EXIT_PERMANENT

    assert calls == []
    assert job_files.read_failure(tmp_path) == "The load file of the data loader is missing or invalid"


def test_a_load_file_that_does_not_describe_a_load_fails_permanently(monkeypatch, tmp_path):
    calls = stand_in_loader(monkeypatch)
    (tmp_path / "load.json").write_text(json.dumps({"source_table": "T"}))

    assert loader_main.main([str(tmp_path / "load.json"), str(tmp_path / "data.parquet")]) == EXIT_PERMANENT

    assert calls == []
    assert job_files.read_failure(tmp_path) == "The load file of the data loader is missing or invalid"


def test_a_permanent_failure_of_the_loader_exits_3_and_leaves_its_message(monkeypatch, tmp_path, load_file):
    stand_in_loader(monkeypatch, PermanentFailure("Table SALES.ORDERS does not exist"))

    assert loader_main.main([str(load_file), str(tmp_path / "data.parquet")]) == EXIT_PERMANENT

    assert job_files.read_failure(tmp_path) == "Table SALES.ORDERS does not exist"


def test_a_permanent_failure_is_logged_with_its_cause_and_reported_without_it(monkeypatch, tmp_path, load_file):
    try:
        raise RuntimeError("driver text for host 10.1.2.3")
    except RuntimeError as cause:
        failure = PermanentFailure("Authentication to the Db2 source failed.")
        failure.__cause__ = cause
    stand_in_loader(monkeypatch, failure)
    logged = []
    monkeypatch.setattr(loader_main.logger, "error", lambda *args, **kwargs: logged.append(kwargs))

    assert loader_main.main([str(load_file), str(tmp_path / "data.parquet")]) == EXIT_PERMANENT

    assert job_files.read_failure(tmp_path) == "Authentication to the Db2 source failed."
    assert logged == [{"exc_info": failure}]  # The traceback, with the cause and its text, is in the log.


def test_a_transient_failure_of_the_loader_exits_1_and_leaves_its_message(monkeypatch, tmp_path, load_file):
    stand_in_loader(monkeypatch, TransientFailure("Connection to the source was lost"))

    assert loader_main.main([str(load_file), str(tmp_path / "data.parquet")]) == EXIT_FAILURE

    assert job_files.read_failure(tmp_path) == "Connection to the source was lost"


def test_an_unexpected_error_is_reported_as_a_fixed_text_without_its_details(monkeypatch, tmp_path, load_file):
    stand_in_loader(monkeypatch, OSError("connect to 10.1.2.3 as AIS failed"))

    assert loader_main.main([str(load_file), str(tmp_path / "data.parquet")]) == EXIT_FAILURE

    assert job_files.read_failure(tmp_path) == (
        "Reading the source failed with an unexpected OSError. The details are in the loader log."
    )


def test_a_long_message_is_cut(monkeypatch, tmp_path, load_file):
    stand_in_loader(monkeypatch, PermanentFailure("x" * 5000))

    loader_main.main([str(load_file), str(tmp_path / "data.parquet")])

    assert len(job_files.read_failure(tmp_path)) == 1000


def test_a_failure_file_that_cannot_be_written_does_not_change_the_exit_code(monkeypatch, tmp_path, load_file):
    stand_in_loader(monkeypatch, PermanentFailure("Table SALES.ORDERS does not exist"))

    def cannot_write(directory, message):
        raise OSError("read-only file system")

    monkeypatch.setattr(loader_main, "write_failure", cannot_write)

    assert loader_main.main([str(load_file), str(tmp_path / "data.parquet")]) == EXIT_PERMANENT


def test_the_load_file_is_required(tmp_path):
    with pytest.raises(SystemExit) as raised:
        loader_main.parse_args([])

    assert raised.value.code == 2  # argparse's code, which the exit codes leave free.


def test_python_dash_m_runs_main(monkeypatch):
    monkeypatch.setattr(sys, "argv", ["forecast.data_loader", "--help"])

    with pytest.raises(SystemExit) as raised:
        runpy.run_module("forecast.data_loader", run_name="__main__")

    assert raised.value.code == 0


def test_the_loader_does_not_import_the_database_layer():
    """The loader holds the connector's key, so it must not be able to reach the database either."""
    code = (
        "import sys, forecast.data_loader.main;"
        "bad = sorted(m for m in sys.modules if m == 'sqlalchemy' or m.startswith(('forecast.db', 'sqlalchemy.')));"
        "print(bad)"
    )

    output = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True, check=True).stdout

    assert output.strip() == "[]"
