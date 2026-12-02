"""
Forecast REST API endpoints.

Mounted at /v1/connectors by app.py, because forecasters and forecasts belong to a connector.

Endpoints:
  GET    /v1/connectors/{connector_id}/forecasters (connector forecasters)
  POST   /v1/connectors/{connector_id}/forecasts   (forecast on connector)
"""

from typing import Optional
from uuid import UUID

from fastapi import Depends, APIRouter, Query, status
from common.auth import require_role
from fastapi.concurrency import run_in_threadpool

from common.error_utils import APIError, ErrorCode, http_error_responses
from common.misc_utils import get_logger
from forecast.db import connectors as connectors_db
from forecast.db.connection import get_db_session
from forecast.models import ForecasterItem, ForecastRequest, ForecastResponse
from forecast.utils.api_utils import handle_database_errors
from forecast.utils.forecast_utils import (
    forecaster_item,
    resolve_connector,
    run_forecast,
)

router = APIRouter()
logger = get_logger("forecast_api")


# ---------------------------------------------------------------------------
# GET /v1/connectors/{connector_id}/forecasters
# ---------------------------------------------------------------------------


@router.get(
    "/{connector_id}/forecasters",
    dependencies=[Depends(require_role("read"))],
    response_model=list[ForecasterItem],
    responses={
        200: {
            "content": {
                "application/json": {
                    "example": [
                        {
                            "version": 12,
                            "is_default": True,
                            "algorithm": "LightGBM",
                            "metrics": {
                                "validation_metric": "accuracy",
                                "validation_score": 0.91,
                                "test_score": 0.89,
                                "training_seconds": 412,
                            },
                            "created_at": "2026-10-26T09:12:00Z",
                        },
                        {
                            "version": 11,
                            "is_default": False,
                            "algorithm": "LightGBM",
                            "metrics": {
                                "validation_metric": "accuracy",
                                "validation_score": 0.90,
                                "test_score": 0.88,
                                "training_seconds": 399,
                            },
                            "created_at": "2026-10-25T09:12:00Z",
                        },
                    ]
                }
            }
        },
        404: http_error_responses[404],
        422: http_error_responses[422],
        429: http_error_responses[429],
        500: http_error_responses[500],
    },
    summary="List forecasters of a connector",
    description=(
        "List of forecasters for a connector. Bounded and ordered newest first. "
        "The newest one is the default: a forecast without a version uses it."
    ),
    response_description="List of all forecasters for the connector",
)
def list_connector_forecasters(connector_id: UUID) -> list[ForecasterItem]:
    """Return every forecaster of the connector, newest version first."""
    cid = str(connector_id)
    with handle_database_errors("listing forecasters", cid), get_db_session() as session:
        connector = connectors_db.get_connector(session, cid)
        if connector is None:
            logger.warning(f"List forecasters: connector {cid} not found")
            APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, f"Connector {cid!r} not found")

        rows = connectors_db.list_forecasters(session, cid)

    # Newest first, and the newest is the one that validate_version picks when no version is given.
    return [forecaster_item(row, is_default=index == 0) for index, row in enumerate(rows)]


# ---------------------------------------------------------------------------
# POST /v1/connectors/{connector_id}/forecasts
# ---------------------------------------------------------------------------


@router.post(
    "/{connector_id}/forecasts",
    dependencies=[Depends(require_role("write"))],
    status_code=status.HTTP_200_OK,
    response_model=ForecastResponse,
    responses={
        400: http_error_responses[400],
        404: http_error_responses[404],
        422: http_error_responses[422],
        429: http_error_responses[429],
        500: http_error_responses[500],
        503: http_error_responses[503],
    },
    summary="Run a forecast on a connector",
    description=(
        "Runs a forecast against the connector's trained forecaster on the rows in the request. "
        "Selects the newest forecaster by default, or the specified version."
    ),
    response_description="Forecast predictions and confidence per row",
)
async def forecast_connector(
    connector_id: UUID,
    body: ForecastRequest,
    version: Optional[int] = Query(None, description="Specific retained forecaster version"),
) -> ForecastResponse:
    """Run inference against a specific connector's forecaster."""
    cid = str(connector_id)
    target_version, input_columns = await run_in_threadpool(resolve_connector, cid, version)
    return await run_forecast(cid, target_version, input_columns, body.root)
