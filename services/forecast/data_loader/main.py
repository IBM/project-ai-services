"""
Entry point of the data loader: ``python -m forecast.data_loader <load_file> <output_path>``.

The API runs it as a subprocess before the training worker. It has no database access: the API tells
it what to read in ``load_file`` (``load.json``, see forecast.utils.job_files), which holds the table,
the columns and the connector's connection details with the secret fields still encrypted. The loader
decrypts them with ``DB_ENCRYPTION_KEY``, extracts the whole source table to a Parquet file at
``output_path`` and exits. The worker reads that file. Running it apart from the worker keeps the
connector's credentials out of the training process, and a slow or hung source cannot use the training
time limit or block the API's event loop.

A failure message for the user goes to ``failure.json`` next to the load file, and the API stores it in
jobs.message. It names the connector, table or columns and never a secret. The loader's errors are
written that way: the text of the driver or of the library that failed is kept off the message and
stays in the exception's cause. Any other exception is reported as a fixed text with its class name.
The details, including every cause, go to the log only, because the text of a driver error can carry
hosts, user names or rows.

Exit codes (``forecast.errors``), the same as the worker's: 0 success, 1 failure that a retry
may fix, 3 failure that would only repeat. The output file is written whole or not at all.
"""
import argparse
from pathlib import Path

from common.misc_utils import get_logger
from forecast.errors import EXIT_FAILURE, EXIT_OK, EXIT_PERMANENT, PermanentFailure, TrainingFailure
from forecast.orchestrator.source import load_training_data
from forecast.utils.job_files import MAX_MESSAGE_CHARS, read_load, write_failure

logger = get_logger("forecast_loader")

_UNEXPECTED_FAILURE = "Reading the source failed with an unexpected {name}. The details are in the loader log."


def parse_args(argv: list[str]) -> argparse.Namespace:
    """Parse the command line of the loader."""
    parser = argparse.ArgumentParser(prog="forecast.data_loader", description="Read the source table of one job.")
    parser.add_argument("load_file", type=Path, help="The load.json that the API wrote. failure.json goes next to it")
    parser.add_argument("output_path", type=Path, help="Parquet file to write")
    return parser.parse_args(argv)


def run(load_file: Path, output_path: Path) -> int:
    """Write the table named in ``load_file`` to ``output_path`` and return the number of rows read.

    Raises:
        PermanentFailure: the load file is missing or invalid, or the source cannot be read for good.
    """
    load = read_load(load_file)
    output_path.parent.mkdir(mode=0o755, parents=True, exist_ok=True)
    result = load_training_data(
        table=load.source_table,
        columns=load.columns,
        output_path=output_path,
        connector_id=str(load.connector_id),
        connection_details=load.connection_details,
    )
    return result.rows_written


def _record_failure(report_dir: Path, exc: Exception) -> None:
    message = str(exc) if isinstance(exc, TrainingFailure) else _UNEXPECTED_FAILURE.format(name=type(exc).__name__)
    try:
        write_failure(report_dir, message[:MAX_MESSAGE_CHARS])
    except Exception:
        logger.exception("Could not write the failure file in %s", report_dir)


def main(argv: list[str]) -> int:
    """Read the source of the job named on the command line and return the exit code."""
    args = parse_args(argv)
    report_dir = args.load_file.parent
    try:
        rows = run(args.load_file, args.output_path)
    except PermanentFailure as exc:
        logger.error("Load file %s: the source cannot be read: %s", args.load_file, exc, exc_info=exc)
        _record_failure(report_dir, exc)
        return EXIT_PERMANENT
    except Exception as exc:
        logger.exception("Load file %s: reading the source failed", args.load_file)
        _record_failure(report_dir, exc)
        return EXIT_FAILURE
    logger.info("Load file %s: wrote %s rows to %s", args.load_file, rows, args.output_path)
    return EXIT_OK
