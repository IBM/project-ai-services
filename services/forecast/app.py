"""
Forecast service — FastAPI application entry point.

This file is responsible only for:
  - Application lifespan (startup / shutdown)
  - Middleware (request-ID injection)
  - Exception handler registration
  - The health check
  - Connector and forecasting API routes
"""

import asyncio
import os
import re
import uuid
from contextlib import asynccontextmanager

import uvicorn
from fastapi import FastAPI, HTTPException, Request, status
from fastapi.responses import RedirectResponse

from common.auth import AuthConfigError, AuthMiddleware, get_verifier
from common.auth.openapi import add_bearer_auth_to_openapi
from common.diagnostic_logger import setup_comprehensive_crash_handler
from common.misc_utils import (
    configure_uvicorn_logging,
    get_logger,
    set_log_level,
    set_request_id,
)
from forecast.settings import settings

set_log_level(settings.common.app.log_level)

from forecast.api.v1 import connectors, forecast as forecast_routes  # noqa: E402
from forecast.db.connection import check_db_configured, close_db_connections, engine  # noqa: E402
from forecast.errors import register_exception_handlers  # noqa: E402
from forecast.orchestrator.recovery import (  # noqa: E402
    reconcile_forecasters_forever,
    recover,
    reload_forecasters,
)
from forecast.training.scheduler import register_missing_scheduled_jobs, start_scheduler, stop_scheduler  # noqa: E402
from forecast.triton_client.triton import triton_url_check  # noqa: E402
from forecast.utils.encryption import EncryptionKeyError, validate_cipher  # noqa: E402
from forecast.utils.http_client import close_client  # noqa: E402

logger = get_logger("forecast_server")
# AutoGluon probes for GPUs with `import torch`. Torch is not installed on purpose (only LightGBM and
# CatBoost are trained), AutoGluon falls back to 0 GPUs and logs this line, which is not a crash.
# The training worker inherits this process's stderr, so the monitor would report it as one.
_TORCH_PROBE_MESSAGE = (
    b"Failed to import torch or check CUDA availability!"
    b"Please ensure you have the correct version of PyTorch installed by running `pip install -U torch`"
)
diagnostic_logger, stderr_monitor, signal_handler = setup_comprehensive_crash_handler(
    logger, ignore_stderr_patterns=[_TORCH_PROBE_MESSAGE]
)

SERVICE_PORT = 8500


# ------------------------------------------------------------------ #
# Lifespan                                                            #
# ------------------------------------------------------------------ #

@asynccontextmanager
async def lifespan(app: FastAPI):
    """Manage application lifespan events (startup and shutdown)."""
    # Fail closed: refuse to start without a complete, safe auth configuration. This runs
    # before anything touches the database, the model repository or Triton. The catalog need
    # not be reachable yet; /ready reports that.
    try:
        get_verifier()
    except AuthConfigError as exc:
        logger.error(f"Startup aborted, authentication is not configured: {exc}")
        raise

    configure_uvicorn_logging(settings.common.app.log_level, ["/health", "/ready"])
    logger.info("Forecast service starting up...")

    # What the API publishes to the model repository (orchestrator/publish.py) must be readable by
    # Triton's user, which is not the API's: directories 0755 and files 0644.
    os.umask(0o022)

    # Without a valid key the service cannot store connector secrets. It still starts, so that
    # POST /v1/connectors can store the connector as FAILED with the reason in its message.
    try:
        validate_cipher()
    except EncryptionKeyError as exc:
        logger.error(f"{exc} Connectors cannot be accepted until it is fixed.")
    check_db_configured()

    # Cap thread limiter to DB pool max capacity so pool exhaustion queues in AnyIO
    try:
        import anyio.to_thread

        anyio.to_thread.current_default_thread_limiter().total_tokens = (
            settings.database.pool_size + settings.database.max_overflow
        )
    except Exception as exc:
        logger.warning(f"Could not set thread limiter tokens: {exc}")

    triton_url_check()

    # Boot recovery finishes before the scheduler starts, so that no training runs while it works.
    # It runs in a thread: it reads the database and the repository volume.
    await asyncio.to_thread(recover)

    # The API does not serve until every ready forecaster is loaded into Triton, so that no forecast
    # answers 503 for a model that is only waiting to be loaded. It waits up to TRITON_STARTUP_WAIT_S for Triton,
    # then loads one model at a time. It never raises: a Triton that stays down or a model that fails to
    # load is logged, and the API starts without it. It runs before the scheduler, so no training publishes
    # a forecaster while the models load.
    await reload_forecasters()

    # Triton can restart while the API runs, and it forgets every model then. This brings them back.
    reconciler = None
    if settings.forecast.triton_reconcile_interval_s > 0:
        reconciler = asyncio.create_task(
            reconcile_forecasters_forever(settings.forecast.triton_reconcile_interval_s)
        )

    # Every training run starts from the scheduler, so it starts last, when the API can serve.
    start_scheduler(engine)
    # Only a scheduled connector without a job gets one: the others keep their stored next run time.
    await asyncio.to_thread(register_missing_scheduled_jobs)

    yield

    logger.info("Forecast service shutting down...")
    if reconciler is not None:
        reconciler.cancel()
        await asyncio.gather(reconciler, return_exceptions=True)
    try:
        stop_scheduler()
    except Exception as exc:
        logger.error(f"Error stopping the training scheduler: {exc}", exc_info=True)
    try:
        await close_client()
    except Exception as exc:
        logger.error(f"Error closing the Triton client: {exc}", exc_info=True)
    try:
        close_db_connections()
    except Exception as exc:
        logger.error(f"Error closing database connections: {exc}", exc_info=True)

    stderr_monitor.stop()


# ------------------------------------------------------------------ #
# Application                                                         #
# ------------------------------------------------------------------ #

tags_metadata = [
    {
        "name": "health",
        "description": "Health check and service status",
    },
    {
        "name": "connectors",
        "description": "Source database connectors and training configuration",
    },
    {
        "name": "forecast",
        "description": "Tabular forecasting and inference endpoints",
    },
]

app = FastAPI(
    title="AI-Services Forecast API",
    description=(
        "Trains tabular forecasters on data from Db2 for i, serves them on Triton "
        "and returns a prediction with a confidence per row."
    ),
    version="1.0.0",
    lifespan=lifespan,
    openapi_tags=tags_metadata,
    # Swagger UI at /docs is public (see AuthMiddleware).
    docs_url="/docs",
    swagger_ui_oauth2_redirect_url=None,
    redoc_url=None,
)

register_exception_handlers(app)
# POST and PATCH /v1/connectors are called by the catalog only: they are hidden from the schema per route.
app.include_router(connectors.router, prefix="/v1/connectors", tags=["connectors"])
app.include_router(forecast_routes.router, prefix="/v1/connectors", tags=["forecast"])


# ------------------------------------------------------------------ #
# Middleware                                                          #
# ------------------------------------------------------------------ #

_REQUEST_ID_REGEX = re.compile(r"^[\w\-]{1,128}$")


@app.middleware("http")
async def add_request_id(request: Request, call_next):
    """Extract or generate a request ID, and return it in the X-Request-ID header."""
    request_id = request.headers.get("X-Request-ID")
    if not request_id or not _REQUEST_ID_REGEX.fullmatch(request_id):
        request_id = str(uuid.uuid4())
    set_request_id(request_id)
    response = await call_next(request)
    response.headers["X-Request-ID"] = request_id
    return response


# Added last, so it is the outermost layer: every request is authenticated (deny by
# default) before any other middleware or route code runs, and before a body is read.
app.add_middleware(AuthMiddleware)
add_bearer_auth_to_openapi(app, service="forecast")


# ------------------------------------------------------------------ #
# Health                                                              #
# ------------------------------------------------------------------ #

@app.get("/", include_in_schema=False)
def swagger_root():
    """Redirect root path to Swagger documentation."""
    return RedirectResponse(url="/docs", status_code=status.HTTP_307_TEMPORARY_REDIRECT)


@app.get(
    "/health",
    status_code=status.HTTP_200_OK,
    tags=["health"],
    summary="Health check",
    description="Check if the service is running and healthy. Used for liveness probes.",
    response_description="Service health status",
)
async def health_check():
    """Perform a basic health check.

    Returns:
        dict: A dictionary indicating the service is running and healthy.
    """
    return {"status": "ok"}


@app.get(
    "/ready",
    status_code=status.HTTP_200_OK,
    tags=["health"],
    summary="Readiness check",
    description="Returns 200 when the service can verify tokens, that is, the JWKS keys are available.",
)
async def readiness_check():
    """Perform a readiness check requiring one JWKS fetch."""
    try:
        await get_verifier().jwks.check()
    except Exception as exc:
        logger.error(f"Readiness check failed, JWKS is unavailable: {exc}")
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE,
            detail="JWKS is unavailable",
        )
    return {"status": "ready"}


if __name__ == "__main__":
    uvicorn.run(app, host="0.0.0.0", port=SERVICE_PORT)
