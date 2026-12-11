"""
Boot recovery: bring the service to a clean state after a restart.

The API runs it once at startup, before the scheduler starts, so that nothing runs while it works.
No training survives a restart, so every job that is still unfinished is marked FAILED. The API alone
creates and deletes directories on the repository volume (design, sections 10.3 and 10.4), so it also
removes what an interrupted run left there: the staging directories of a publish that did not end, and
the forecaster directories that no ``forecasters`` row accounts for (a ``ready`` or ``retiring`` row
accounts for its directory).

Triton runs in explicit model control mode, so it forgets every model when it restarts. The files stay on
the volume, so after the clean-up the API loads every ready forecaster that Triton does not serve
(``reload_forecasters``). That needs no retraining.
"""
import asyncio
import shutil
from pathlib import Path

from common.misc_utils import get_logger
from forecast.db import runs
from forecast.orchestrator.publish import STAGING
from forecast.settings import settings
from forecast.triton_client import triton
from forecast.triton_client.triton import TritonLoadError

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


async def reload_forecasters() -> None:
    """Load into Triton every ready forecaster that it does not serve. Never raises.

    Waits up to TRITON_STARTUP_WAIT_S for Triton to be ready and gives up when it is not. It runs once, and the
    API waits for it before it serves, so the API starts after at most the wait for Triton plus the loads, even
    when Triton is down. Loads one forecaster at a time, newest first. A forecaster that fails to load is logged
    and skipped, so the others still load.
    """
    try:
        if not await triton.wait_until_ready(settings.forecast.triton_startup_wait_s):
            logger.warning("Triton is not ready, so the forecasters are not loaded. Restart the API to try again")
            return

        wanted = await asyncio.to_thread(runs.list_ready_forecaster_names)
        if not wanted:
            return
        index = await triton._repository_index()
        served = {entry.get("name") for entry in index if isinstance(entry, dict) and entry.get("state") == "READY"}

        for name in wanted:
            if name in served:
                continue
            try:
                await triton.load_model(name)
            except TritonLoadError as exc:
                logger.error(f"Could not load forecaster {name} into Triton: {exc}")
            else:
                logger.info(f"Loaded forecaster {name} into Triton")
    except TritonLoadError as exc:
        logger.warning(f"Could not read Triton's repository index, so the forecasters are not loaded: {exc}")
    except Exception:
        logger.exception("Loading the forecasters into Triton failed")
