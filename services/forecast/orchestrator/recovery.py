"""
Boot recovery: bring the service to a clean state after a restart.

The API runs it once at startup, before the scheduler starts, so that nothing runs while it works.
No training survives a restart, so every job that is still unfinished is marked FAILED. The API alone
creates and deletes directories on the repository volume (design, sections 10.3 and 10.4), so it also
removes what an interrupted run left there: the staging directories of a publish that did not end, and
the forecaster directories that no ``forecasters`` row accounts for (a row's presence means the
forecaster is ready).
"""
import shutil
from pathlib import Path

from common.misc_utils import get_logger
from forecast.db import runs
from forecast.orchestrator.publish import STAGING
from forecast.settings import settings

logger = get_logger("forecast_recovery")

FORECASTER_PREFIX = "fc_"


def _remove(path: Path) -> None:
    """Delete a directory, or a file or link that is in its place. A failure is logged, not raised."""
    try:
        if path.is_dir() and not path.is_symlink():
            shutil.rmtree(path)
        else:
            path.unlink()
    except OSError as exc:
        logger.error(f"Boot recovery could not remove {path}: {exc}")


def clean_repository(repository: Path, live: set[str]) -> None:
    """Remove ``.staging/*`` and every ``fc_*`` entry of ``repository`` whose name is not in ``live``."""
    if not repository.is_dir():
        logger.info(f"Boot recovery: {repository} does not exist, nothing to clean")
        return

    staging = repository / STAGING
    for leftover in sorted(staging.iterdir()) if staging.is_dir() else []:
        logger.warning(f"Boot recovery: removing the leftover staging entry {leftover.name}")
        _remove(leftover)

    for entry in sorted(repository.iterdir()):
        if entry.name.startswith(FORECASTER_PREFIX) and entry.name not in live:
            logger.warning(f"Boot recovery: removing {entry.name}, which has no forecaster row")
            _remove(entry)


def recover() -> None:
    """Mark the unfinished jobs FAILED and clean the repository volume. Blocking; call it before the scheduler starts."""
    failed = runs.fail_unfinished_jobs()
    if failed:
        logger.warning(f"Boot recovery: marked the unfinished jobs {failed} FAILED")
    clean_repository(settings.forecast.model_repo_path, runs.list_forecaster_names())
    logger.info("Boot recovery finished")
