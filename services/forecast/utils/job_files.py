"""
The files that the API, the data loader and the training worker exchange in the scratch directory of a run.

Neither the loader nor the worker has database access. The API tells the loader what to read in ``load.json``
and the worker what to train in ``job.json``. It reads what they report from ``result.json`` and
``failure.json``, then writes ``jobs.training_metrics`` and ``jobs.message`` itself. The worker is the less trusted
side: it runs AutoGluon and loads model code on table data. The API therefore reads the two files it gets
back with a size limit, takes only the keys that it knows and checks their types, and caps the length of
the message. Anything else in them is ignored.

Every file is written whole or not at all (a temporary file in the same directory, then a rename),
so a worker that is killed in the middle of a write leaves the previous content or none.
"""
import json
import math
import os
import stat
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Optional
from uuid import UUID

from forecast.errors import PermanentFailure

LOAD_FILE = "load.json"
JOB_FILE = "job.json"
RESULT_FILE = "result.json"
FAILURE_FILE = "failure.json"

# The job and load files list up to 1000 column names of up to 128 characters, and the load file adds the
# connection details (a certificate of up to 65,536 characters, encrypted). The files that the loader and
# the worker write hold a few numbers or one message.
MAX_JOB_FILE_BYTES = 1024 * 1024
MAX_REPORT_FILE_BYTES = 64 * 1024

MAX_MESSAGE_CHARS = 1000
_MAX_TEXT_CHARS = 100

_NUMBER = (int, float)
# The keys of jobs.training_metrics that the worker may set, and the types that they may have.
RESULT_KEYS: dict[str, tuple[type, ...]] = {
    "rows_read": (int,),
    "algorithm": (str,),
    "validation_metric": (str,),
    "validation_score": _NUMBER,
    "test_score": _NUMBER,
    "training_seconds": _NUMBER,
    "input_columns": (list,),  # Only reported when the worker chose them, and only a list of names is kept.
}


@dataclass(frozen=True)
class LoadJob:
    """What the loader needs to read the source of one job."""

    connector_id: UUID
    source_table: str
    columns: list[str]  # The input columns, then the target. Empty: every column of the table.
    connection_details: dict  # The connector's, with the secret fields still encrypted.


@dataclass(frozen=True)
class TrainingJob:
    """What the worker needs to know about one job."""

    job_id: int  # jobs.seq
    model_version: int  # The version that the forecaster gets: the connector's newest version + 1
    connector_id: UUID
    source_table: str
    target_column: str
    input_names: list[str]

    @property
    def columns(self) -> list[str]:
        """The input columns, then the target."""
        return [*self.input_names, self.target_column]


def write_json(path: Path, content: dict) -> None:
    """Write ``content`` to ``path`` whole or not at all."""
    handle, temporary = tempfile.mkstemp(dir=path.parent, prefix=f".{path.name}.")
    try:
        with os.fdopen(handle, "w") as file:
            json.dump(content, file)
        os.replace(temporary, path)
    except BaseException:
        Path(temporary).unlink(missing_ok=True)
        raise


def read_json(path: Path, max_bytes: int) -> Optional[dict]:
    """Return the JSON object in ``path``, or None when the file is missing, not a regular file, too large or invalid.

    A symbolic link is not followed, and a named pipe is not opened for reading, so a file that the worker
    replaced cannot make the API read something else or wait for it.
    """
    try:
        descriptor = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except OSError:
        return None
    try:
        if not stat.S_ISREG(os.fstat(descriptor).st_mode):
            return None
        with os.fdopen(descriptor, "rb", closefd=False) as file:
            raw = file.read(max_bytes + 1)
    finally:
        os.close(descriptor)
    if len(raw) > max_bytes:
        return None
    try:
        content = json.loads(raw)
    except ValueError:
        return None
    return content if isinstance(content, dict) else None


# ---------------------------------------------------------------------------
# load.json: from the API to the loader
# ---------------------------------------------------------------------------


def write_load(directory: Path, load: LoadJob) -> Path:
    """Write the load file into ``directory`` and return its path.

    The file holds the connector's secret fields as they are stored, encrypted. It is readable by its
    owner only, and the key to decrypt them is in the loader's environment alone.
    """
    path = directory / LOAD_FILE
    write_json(
        path,
        {
            "connector_id": str(load.connector_id),
            "source_table": load.source_table,
            "columns": load.columns,
            "connection_details": load.connection_details,
        },
    )
    return path


def read_load(path: Path) -> LoadJob:
    """Read the load file.

    Raises:
        PermanentFailure: the file is missing or does not describe a load. The API writes it, so a
            retry would find the same file.
    """
    content = read_json(path, MAX_JOB_FILE_BYTES)
    try:
        columns = content["columns"]
        if not (isinstance(columns, list) and all(isinstance(column, str) for column in columns)):
            raise TypeError
        details = content["connection_details"]
        if not isinstance(details, dict):
            raise TypeError
        return LoadJob(
            connector_id=UUID(content["connector_id"]),
            source_table=_text(content["source_table"]),
            columns=columns,
            connection_details=details,
        )
    except (TypeError, KeyError, ValueError):
        raise PermanentFailure("The load file of the data loader is missing or invalid") from None


# ---------------------------------------------------------------------------
# job.json: from the API to the worker
# ---------------------------------------------------------------------------


def write_job(directory: Path, job: TrainingJob) -> Path:
    """Write the job file into ``directory`` and return its path."""
    path = directory / JOB_FILE
    write_json(
        path,
        {
            "job_id": job.job_id,
            "model_version": job.model_version,
            "connector_id": str(job.connector_id),
            "source_table": job.source_table,
            "target_column": job.target_column,
            "input_names": job.input_names,
        },
    )
    return path


def read_job(path: Path) -> TrainingJob:
    """Read the job file.

    Raises:
        PermanentFailure: the file is missing or does not describe a job. The API writes it, so a
            retry would find the same file.
    """
    content = read_json(path, MAX_JOB_FILE_BYTES)
    try:
        names = content["input_names"]
        if not (isinstance(names, list) and all(isinstance(name, str) for name in names)):
            raise TypeError
        job_id = content["job_id"]
        model_version = content["model_version"]
        if type(job_id) is not int or type(model_version) is not int:
            raise TypeError
        return TrainingJob(
            job_id=job_id,
            model_version=model_version,
            connector_id=UUID(content["connector_id"]),
            source_table=_text(content["source_table"]),
            target_column=_text(content["target_column"]),
            input_names=names,
        )
    except (TypeError, KeyError, ValueError):
        raise PermanentFailure("The job file of the training worker is missing or invalid") from None


def _text(value: Any) -> str:
    if not isinstance(value, str):
        raise TypeError
    return value


# ---------------------------------------------------------------------------
# result.json and failure.json: from the loader and the worker to the API
# ---------------------------------------------------------------------------


def write_result(directory: Path, result: dict) -> None:
    """Replace the result file of the run in ``directory``."""
    write_json(directory / RESULT_FILE, result)


def read_result(directory: Path) -> dict:
    """Return the result that the worker wrote: the known keys with a value of the right type, else {}."""
    content = read_json(directory / RESULT_FILE, MAX_REPORT_FILE_BYTES) or {}
    result = {}
    for key, types in RESULT_KEYS.items():
        value = content.get(key)
        if isinstance(value, bool) or not isinstance(value, types):
            continue
        if isinstance(value, float) and not math.isfinite(value):
            continue
        if isinstance(value, list) and not all(isinstance(item, str) for item in value):
            continue
        result[key] = value[:_MAX_TEXT_CHARS] if isinstance(value, str) else value
    return result


def write_failure(directory: Path, message: str) -> None:
    """Write the failure message of the run in ``directory``."""
    write_json(directory / FAILURE_FILE, {"message": message})


def read_failure(directory: Path) -> Optional[str]:
    """Return the failure message that the loader or the worker wrote, cut to ``MAX_MESSAGE_CHARS``, or None."""
    content = read_json(directory / FAILURE_FILE, MAX_REPORT_FILE_BYTES) or {}
    message = content.get("message")
    if not isinstance(message, str) or not message.strip():
        return None
    return message[:MAX_MESSAGE_CHARS]
