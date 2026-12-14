"""
Configuration settings for the Forecast service.

Every variable in the Configuration section of the proposal is read here,
except POSTGRES_HOST/PORT/DB/USER/PASSWORD, which common.db.connection reads.
Values can be overridden via environment variables of the same name.
"""
from pathlib import Path

from pydantic import Field, SecretStr, field_validator
from pydantic_settings import BaseSettings, SettingsConfigDict

from common.settings import Settings as CommonSettings


class ForecastConfig(BaseSettings):
    """Forecast-specific settings."""

    # Storage
    model_repo_path: Path = Field(
        default=Path("/models"),
        description="Root of the shared repository volume (Triton model repository)",
    )

    scratch_dir: Path = Field(
        default=Path("/var/cache/forecast/scratch"),
        description="Local scratch of a run (data file, model directory, AutoGluon files), not shared",
    )

    data_dir: Path = Field(
        default=Path("/data"),
        description="Read-only root of CSV training files; CSV paths in jobs are relative to it",
    )

    # Secrets
    db_encryption_key: SecretStr = Field(
        default=SecretStr(""),
        repr=False,
        description="32-byte AES-256-GCM key for connector secrets",
    )

    # Triton
    triton_url: str = Field(
        default="",
        description="Triton endpoint used for model control and inference",
    )

    triton_startup_wait_s: int = Field(
        default=120,
        ge=0,
        description="How long the API waits for Triton to report ready at boot",
    )

    triton_reconcile_interval_s: int = Field(
        default=30,
        ge=0,
        description=(
            "Seconds between two checks that Triton serves every ready forecaster, and loads the ones it lost "
            "(for example after a Triton restart). 0 turns the check off"
        ),
    )

    triton_load_timeout_s: int = Field(
        default=120,
        ge=1,
        description="Timeout for one load or unload call and for the wait on the model state",
    )

    triton_infer_timeout_s: int = Field(
        default=30,
        ge=1,
        description="Timeout for one inference request forwarded to Triton",
    )

    # Retention and training
    forecaster_retention_count: int = Field(
        default=5,
        ge=1,
        description="Forecasters kept per connector. Twice this many finished runs are kept per connector",
    )

    default_time_limit_seconds: int = Field(
        default=1800,
        ge=1,
        description="Time limit applied to each training job",
    )

    training_max_attempts: int = Field(
        default=2,
        ge=1,
        description="Attempts per job (loader, then worker) and loads into Triton, the first one included",
    )

    training_retry_delay_seconds: int = Field(
        default=60,
        ge=0,
        description="Wait between two attempts of the same job, and between two loads into Triton",
    )

    max_inference_rows: int = Field(
        default=5000,
        ge=1,
        description="Largest row count a forecast may use for inference",
    )

    loader_chunk_rows: int = Field(
        default=100_000,
        ge=1,
        description="Rows per chunk when streaming the source to scratch",
    )

    parquet_compression: str = Field(
        default="snappy",
        description="Parquet compression codec for data extracted to scratch",
    )

    # Db2 for i connectors (Mapepire)
    mapepire_port: int = Field(
        default=8076,
        ge=1,
        le=65535,
        description="Mapepire daemon port used when the connector does not specify one",
    )

    connector_connect_timeout_s: int = Field(
        default=30,
        ge=1,
        description="Timeout for opening a connection to the source database",
    )

    connector_query_timeout_s: int = Field(
        default=3600,
        ge=1,
        description="Timeout for a streaming extraction query on the source database",
    )

    # 0 means no cap, and it is the default: the forecast's own resource requirements have not been
    # calculated yet, so no value is set until they are. When it is set, it must stay below the
    # container's memory limit. An empty WORKER_MEMORY_LIMIT_MB also means no cap.
    # The worker's memory grows with the table and the design sets no row limit, so a table that needs
    # more fails once it passes the cap.
    # The cap is meant for this: the worker is a child of the API in the same container, so without it
    # a training that outgrows the container is killed by the container's out-of-memory kill, which
    # takes the API down too. With it, only the worker is stopped and the job fails with a message.
    # The API enforces it with a watchdog on the resident memory of the worker's process group
    # (orchestrator/process.py), because no cgroup can be created inside the container. The worker also
    # logs its peak memory ("peak memory MB", training/main.py), which is the figure to size it from.
    worker_memory_limit_mb: int = Field(
        default=0,
        ge=0,
        description="Hard memory cap in MB applied to the worker subprocess; 0 or empty means no cap",
    )

    @field_validator("worker_memory_limit_mb", mode="before")
    @classmethod
    def blank_means_no_cap(cls, value):
        """Treat an empty or blank environment value as 0, which means no cap."""
        if isinstance(value, str) and not value.strip():
            return 0
        return value


class DatabaseConfig(BaseSettings):
    """Database connection pool configuration."""

    pool_size: int = Field(
        default=5,
        ge=1,
        description="Number of connections to keep in the pool",
    )

    max_overflow: int = Field(
        default=5,
        ge=0,
        description="Maximum number of connections that can be created beyond pool_size",
    )

    pool_timeout: int = Field(
        default=30,
        ge=1,
        description="Timeout in seconds for getting a connection from the pool",
    )

    pool_recycle: int = Field(
        default=3600,
        ge=1,
        description="Time in seconds after which connections are recycled (1 hour default)",
    )

    model_config = SettingsConfigDict(env_prefix="DB_")


class Settings(BaseSettings):
    """Settings of the Forecast service."""

    common: CommonSettings = Field(default_factory=CommonSettings)
    forecast: ForecastConfig = Field(default_factory=ForecastConfig)
    database: DatabaseConfig = Field(default_factory=DatabaseConfig)


# Global settings instance
settings = Settings()
