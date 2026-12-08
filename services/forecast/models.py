"""Request and response models of the Forecast service API."""

import warnings
from typing import Annotated, Any, Literal, Optional, Union
from uuid import UUID

from pydantic import (
    BaseModel,
    ConfigDict,
    Field,
    RootModel,
    StrictBool,
    StringConstraints,
    field_validator,
    model_validator,
)

# SQL identifier pattern: allows letters, numbers, underscores, and common SQL/Db2 special chars ($, #, @).
_SQL_IDENTIFIER_PATTERN = r"^[A-Za-z_][A-Za-z0-9_$#@]{0,127}$"

_MAX_CERTIFICATE_LENGTH = 65536
_PEM_BEGIN = "-----BEGIN CERTIFICATE-----"
_PEM_END = "-----END CERTIFICATE-----"

Schedule = Literal["hourly", "daily", "weekly", "monthly", "yearly"]

# ---------------------------------------------------------------------------
# Request models
# ---------------------------------------------------------------------------


# The API field is called "schema". pydantic warns that it shadows BaseModel.schema(), the
# deprecated v1 method, which nothing here calls. Only that warning is silenced, and only here.
with warnings.catch_warnings():
    warnings.filterwarnings(
        "ignore", message='Field name "schema" in .* shadows an attribute', category=UserWarning
    )

    class Db2ForIDetails(BaseModel):
        """connection_details of a db2_for_i connector. Unknown fields are rejected.

        schema is the Db2 for i schema (library) of the source table. The table name comes from
        service_settings.forecast.table, which holds the name only, so the table is read from
        this schema.
        certificate is the PEM certificate the server's TLS certificate is verified against.
        With allow_insecure_connection true the server's certificate is not verified.
        """

        model_config = ConfigDict(extra="forbid")

        host: str = Field(min_length=1, max_length=255, pattern=r"^[A-Za-z0-9._:\-]+$")
        port: Optional[int] = Field(default=None, ge=1, le=65535)
        schema: str = Field(min_length=1, max_length=128)
        username: str = Field(min_length=1, max_length=128)
        password: str = Field(min_length=1, max_length=1024)
        allow_insecure_connection: StrictBool = False
        certificate: Optional[str] = Field(default=None, max_length=_MAX_CERTIFICATE_LENGTH)

        @field_validator("certificate")
        @classmethod
        def _certificate_is_pem(cls, value: Optional[str]) -> Optional[str]:
            """Reject a value that holds no PEM certificate block."""
            if value is not None and not (_PEM_BEGIN in value and _PEM_END in value):
                raise ValueError("certificate must be a PEM certificate")
            return value

    class Db2ForIDetailsPatch(BaseModel):
        """Partial connection_details for PUT. Only the supplied keys are changed.

        Values are not typed here: the merged details are validated by Db2ForIDetails,
        so every invalid value is answered with the same 400.
        """

        model_config = ConfigDict(extra="forbid")

        host: Any = None
        port: Any = None
        schema: Any = None
        username: Any = None
        password: Any = None
        allow_insecure_connection: Any = None
        certificate: Any = None


# The name of an input column. Its type is not given: the forecaster reads every input as text.
InputColumn = Annotated[str, StringConstraints(min_length=1, max_length=128, pattern=_SQL_IDENTIFIER_PATTERN)]


class ForecastSettings(BaseModel):
    """The `forecast` settings of the service: the training data and the training schedule.

    Unknown fields are ignored. The keys are camelCase, as the catalog sends them.
    """

    model_config = ConfigDict(extra="ignore")

    table: str = Field(min_length=1, max_length=128, pattern=_SQL_IDENTIFIER_PATTERN)
    target_column: str = Field(
        alias="targetColumn", min_length=1, max_length=128, pattern=_SQL_IDENTIFIER_PATTERN
    )
    # Optional: without input columns, every column of the table except the target is an input column.
    input_columns: Optional[list[InputColumn]] = Field(
        default=None, alias="inputColumns", min_length=1, max_length=1000
    )
    schedule: Optional[Schedule] = None

    @model_validator(mode="after")
    def _validate_columns(self) -> "ForecastSettings":
        """Reject duplicate input column names and a target that is also an input column."""
        names = [name.upper() for name in self.input_columns or []]
        if len(set(names)) != len(names):
            raise ValueError("inputColumns must not contain duplicate column names")
        if self.target_column.upper() in names:
            raise ValueError("targetColumn must not be present in inputColumns")
        return self


class ServiceSettings(BaseModel):
    """Settings chosen when the service is deployed, grouped by the part of the service they are for.

    Unknown fields are ignored: the catalog forwards every setting of the deployed service,
    and the service cannot tell which of them are meant for the connector.
    """

    model_config = ConfigDict(extra="ignore")

    forecast: ForecastSettings


class ForecastRequest(RootModel[list[dict[str, Any]]]):
    """Request body of POST /v1/connectors/{connector_id}/forecasts: a JSON array with one object per row to forecast."""


class ConnectorCreateRequest(BaseModel):
    """Payload to create a new database connector."""

    model_config = ConfigDict(extra="forbid")

    id: UUID
    name: str = Field(min_length=1, max_length=255)
    type: Literal["db2_for_i"]
    connection_details: Db2ForIDetails
    service_settings: ServiceSettings


class ConnectorUpdateRequest(BaseModel):
    """Payload to update an existing database connector."""

    model_config = ConfigDict(extra="forbid")

    connection_details: Optional[Db2ForIDetailsPatch] = None


# ---------------------------------------------------------------------------
# Response models
# ---------------------------------------------------------------------------


class ConnectorCreateResponse(BaseModel):
    """Response body for POST /v1/connectors (202 Accepted)."""

    id: str = Field(..., description="Unique identifier of the created connector")

    model_config = {"json_schema_extra": {"example": {"id": "c1d2e3f4-a5b6-7890-abcd-ef1234567890"}}}


class ConnectorListItem(BaseModel):
    """One connector in the list response. Timestamps are UTC ISO 8601 strings."""

    id: str
    name: str
    type: str
    created_at: Optional[str] = None
    last_trained_at: Optional[str] = None
    status: str
    table: Optional[str] = None
    target_column: Optional[str] = None
    message: str = ""


class ConnectorListResponse(BaseModel):
    """Paginated response for GET /v1/connectors. The envelope is the one digitize returns."""

    total: int
    limit: int
    offset: int
    items: list[ConnectorListItem]

    model_config = {
        "json_schema_extra": {
            "example": {
                "total": 1,
                "limit": 50,
                "offset": 0,
                "items": [
                    {
                        "id": "c1d2e3f4-a5b6-7890-abcd-ef1234567890",
                        "name": "prod-sales-db",
                        "type": "db2_for_i",
                        "created_at": "2026-10-26T08:55:00Z",
                        "last_trained_at": "2026-10-26T09:10:00Z",
                        "status": "TRAINED",
                        "table": "ORDERS",
                        "target_column": "PRICE",
                        "message": "",
                    }
                ],
            }
        }
    }


class ConnectorResponse(BaseModel):
    """Response of GET /v1/connectors/{connector_id}."""

    id: str
    name: str
    type: str
    table: Optional[str] = None
    target_column: Optional[str] = None
    # Not typed as Schedule: the database compares the value in lower case, so a
    # stored "Daily" must still be returned and not turn into a 500.
    schedule: Optional[str] = None
    # Only the safe fields of the connector type. The fields depend on the type,
    # so they are not modelled here, and secrets are never part of it.
    connection_details: dict[str, Any]
    status: str
    last_trained_at: Optional[str] = None
    message: str = ""
    created_at: Optional[str] = None
    updated_at: Optional[str] = None


class OverallJobStats(BaseModel):
    """Every job the connector has finished, including the ones that run history has deleted."""

    jobs_completed: int
    jobs_failed: int


class TrainingMetrics(BaseModel):
    """Known keys of jobs.training_metrics. Any other key is left out of responses.

    The algorithm is not part of it: the forecasters response has it.
    """

    rows_read: Optional[int] = None
    training_seconds: Optional[int | float] = None
    attempts: Optional[int] = None
    # The forecaster version that the job published: only on a COMPLETED job.
    model_version: Optional[int] = None


class JobItem(BaseModel):
    """One training job in the jobs response."""

    seq: int
    status: str
    started_at: Optional[str] = None
    finished_at: Optional[str] = None
    updated_at: Optional[str] = None
    message: str = ""
    # Keys can be missing while a job runs or after it fails.
    training_metrics: Optional[TrainingMetrics] = None


class ConnectorJobsResponse(BaseModel):
    """Response of GET /v1/connectors/{connector_id}/jobs (developer use only)."""

    connector_id: str
    overall_job_stats: OverallJobStats
    jobs: list[JobItem]

    model_config = {
        "json_schema_extra": {
            "example": {
                "connector_id": "c1d2e3f4-a5b6-7890-abcd-ef1234567890",
                "overall_job_stats": {"jobs_completed": 5, "jobs_failed": 1},
                "jobs": [
                    {
                        "seq": 12,
                        "status": "COMPLETED",
                        "started_at": "2026-10-26T09:05:00Z",
                        "finished_at": "2026-10-26T09:12:00Z",
                        "updated_at": "2026-10-26T09:12:00Z",
                        "message": "",
                        "training_metrics": {
                            "rows_read": 120000,
                            "training_seconds": 412,
                            "attempts": 1,
                            "model_version": 12,
                        },
                    },
                    {
                        "seq": 11,
                        "status": "FAILED",
                        "started_at": "2026-10-25T09:05:00Z",
                        "finished_at": "2026-10-25T09:07:00Z",
                        "updated_at": "2026-10-25T09:07:00Z",
                        "message": "Table ORDERS has no rows",
                        "training_metrics": {"rows_read": 0, "attempts": 1},
                    },
                ],
            }
        }
    }


class ForecasterItem(BaseModel):
    """One forecaster in a list response."""

    version: int
    # True for the forecaster that a forecast without a version uses: the newest one.
    is_default: bool = False
    algorithm: Optional[str] = None
    # validation_metric, validation_score, test_score and training_seconds. Keys can be missing.
    metrics: Optional[dict[str, Any]] = None
    created_at: Optional[str] = None


class Prediction(BaseModel):
    """Prediction and confidence for one input row."""

    prediction: Union[str, int, float, bool]
    confidence: float = Field(ge=0.0, le=1.0)


class ForecastResponse(BaseModel):
    """Forecast answer: the version that responded and one result per row."""

    version: int
    predictions: list[Prediction]
