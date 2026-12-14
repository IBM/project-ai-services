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
Triton can also restart while the API keeps running. ``reconcile_forecasters_forever`` covers that: it checks every
TRITON_RECONCILE_INTERVAL_S that Triton serves every ready forecaster, and loads the ones it lost.
"""
import asyncio
import shutil
import time
from pathlib import Path

from common.misc_utils import get_logger
from forecast.db import runs
from forecast.orchestrator.publish import STAGING
from forecast.orchestrator.run import publish_in_progress
from forecast.settings import settings
from forecast.triton_client import triton
from forecast.triton_client.triton import TritonLoadError, TritonUnreachableError

logger = get_logger("forecast_recovery")

FORECASTER_PREFIX = "fc_"

# A forecaster that Triton refused to load is not tried again for this long, so that one broken model does not
# fail (and log) on every check. A Triton that cannot be reached is not a refusal and sets no backoff.
_LOAD_RETRY_BACKOFF_S = 300.0
# Named here so that a test can replace the clock and the wait without touching asyncio or time.
_monotonic = time.monotonic
_sleep = asyncio.sleep
# Forecaster name -> the time (``_monotonic``) before which the reconcile does not try to load it again.
_retry_after: dict[str, float] = {}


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
            logger.warning("Triton is not ready, so the forecasters are not loaded at boot. The periodic check loads them once Triton is ready")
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


async def reconcile_forecasters_once() -> None:
    """Load into Triton every ready forecaster that it does not serve. One check of ``reconcile_forecasters_forever``.

    Unlike ``reload_forecasters`` it does not wait for Triton: a Triton that is not ready is left for the next check.
    It does nothing while a training publishes, loads or retires a forecaster, because that changes what Triton
    should serve, and loading a forecaster that retention is about to unload would undo it. The training itself
    does not touch Triton, so it does not hold the check back. A forecaster that Triton refused to load is not tried
    again for ``_LOAD_RETRY_BACKOFF_S``; a Triton that cannot be reached ends the check without a backoff.
    Raises nothing but ``asyncio.CancelledError``.
    """
    try:
        if publish_in_progress() or not await triton.wait_until_ready(0):
            return

        wanted = await asyncio.to_thread(runs.list_ready_forecaster_names)
        for name in [name for name in _retry_after if name not in wanted]:
            del _retry_after[name]
        if not wanted:
            return
        index = await triton._repository_index()
        served = {entry.get("name") for entry in index if isinstance(entry, dict) and entry.get("state") == "READY"}

        for name in wanted:
            if name in served or _retry_after.get(name, 0.0) > _monotonic():
                continue
            if publish_in_progress():  # One that started during the loads: leave the rest to the next check.
                return
            try:
                await triton.load_model(name)
            except TritonUnreachableError as exc:  # Nothing is known of the model: no backoff, the next check retries.
                logger.warning(f"Triton could not be reached while loading forecaster {name}: {exc}")
                return
            except TritonLoadError as exc:
                _retry_after[name] = _monotonic() + _LOAD_RETRY_BACKOFF_S
                logger.error(f"Could not load forecaster {name} into Triton: {exc}")
            else:
                _retry_after.pop(name, None)
                logger.info(f"Loaded forecaster {name} into Triton, which had lost it")
    except TritonLoadError as exc:
        logger.warning(f"Could not read Triton's repository index, so the forecasters are not checked: {exc}")
    except Exception:
        logger.exception("Checking that Triton serves the forecasters failed")


async def reconcile_forecasters_forever(interval_s: float) -> None:
    """Run ``reconcile_forecasters_once`` every ``interval_s`` seconds until cancelled.

    It brings back the forecasters that Triton lost while the API kept running, for example when Triton restarted:
    Triton runs in explicit model control mode, so it forgets every model then. The forecasters that are ready in
    the database are the ones Triton must serve, so the check needs no sign of the restart: it compares the two.
    """
    while True:
        await _sleep(interval_s)
        await reconcile_forecasters_once()
