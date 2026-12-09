"""
Helpers of the forecast endpoints (api/v1/forecast.py).

Formatting of forecaster rows, validation and selection of the forecaster version, the
database lookups of a forecast request, and the call to Triton for a forecast.
"""

from typing import Any, Optional

from sqlalchemy.orm import Session

from common.error_utils import APIError, ErrorCode
from common.misc_utils import get_logger
from forecast.db import connectors as connectors_db
from forecast.db.connection import get_db_session
from forecast.db.connectors import ForecasterRow
from forecast.models import ForecasterItem, ForecastResponse, Prediction
from forecast.settings import settings
from forecast.triton_client import triton
from forecast.utils.api_utils import format_timestamp, handle_database_errors
from forecast.utils.inference_validation import validate_inference_instances
from forecast.utils.names import forecaster_name

logger = get_logger("forecast_api")


def forecaster_item(row: ForecasterRow, is_default: bool = False) -> ForecasterItem:
    """Format a forecaster row into the list response item.

    The algorithm is stored with the metrics and returned beside them.
    """
    metrics = dict(row.metrics) if row.metrics is not None else None
    algorithm = metrics.pop("algorithm", None) if metrics is not None else None
    if metrics is not None:
        metrics.pop("input_columns", None)  # Not a metric: the forecast endpoint reads it.
    return ForecasterItem(
        version=row.version,
        is_default=is_default,
        algorithm=algorithm,
        metrics=metrics,
        created_at=format_timestamp(row.created_at),
    )


def validate_version(session: Session, cid: str, version: Optional[int]) -> ForecasterRow:
    """Return the forecaster to use: the requested version, or the newest ready one.

    Raises 400 when ``version`` is given and is not a positive integer, and 404 when the
    requested version, or any ready version, does not exist.
    """
    if version is not None:
        if version < 1:
            APIError.raise_error(
                ErrorCode.INVALID_REQUEST,
                "version query parameter must be a positive integer.",
            )
        forecaster = connectors_db.get_forecaster(session, cid, version)
        if forecaster is None:
            logger.warning(f"Forecast: version {version} not found for connector {cid}")
            APIError.raise_error(
                ErrorCode.RESOURCE_NOT_FOUND,
                f"Forecaster version {version} not found for connector {cid!r}",
            )
        return forecaster

    forecaster = connectors_db.get_newest_forecaster(session, cid)
    if forecaster is None:
        logger.warning(f"Forecast: no ready forecaster for connector {cid}")
        APIError.raise_error(
            ErrorCode.RESOURCE_NOT_FOUND,
            f"No ready forecaster found for connector {cid!r}",
        )
    return forecaster


def resolve_connector(cid: str, version: Optional[int]) -> tuple[int, list[str]]:
    """Return the version to use and its input columns.

    The columns are the ones the forecaster was trained on, which the training reports: they differ from the
    connector's when it has no input columns configured, or when the training left some out (a binary type
    cannot be read). A forecaster that was trained before the training reported them gets the connector's
    configured ones.

    Blocking (database), so the endpoints call it through ``run_in_threadpool``.
    """
    with handle_database_errors("getting forecaster", cid), get_db_session() as session:
        connector = connectors_db.get_connector(session, cid)
        if connector is None:
            logger.warning(f"Forecast: connector {cid} not found")
            APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, f"Connector {cid!r} not found")

        forecaster = validate_version(session, cid, version)
        trained_on = (forecaster.metrics or {}).get("input_columns")
        return forecaster.version, trained_on or connector.input_columns or []


async def run_forecast(
    cid: str, version: int, input_columns: list[str], instances: list[dict[str, Any]]
) -> ForecastResponse:
    """Validate the rows, forward them to Triton and return the predictions of the forecaster."""
    validate_inference_instances(
        instances, input_columns, max_rows=settings.forecast.max_inference_rows
    )
    model_name = forecaster_name(cid, version)
    predictions = await triton.run_inference(
        model_name=model_name, instances=instances, input_columns=input_columns
    )
    return ForecastResponse(
        version=version,
        predictions=[Prediction(**prediction) for prediction in predictions],
    )
