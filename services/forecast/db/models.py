"""
SQLAlchemy ORM models for the forecast metadata tables.

The tables are created by db/scripts/init_schema.sql, not by Base.metadata.create_all,
so these models must match that file. tests/unit/test_db_models.py checks this.
"""

import uuid
from datetime import datetime
from enum import StrEnum
from typing import Optional

from sqlalchemy import (
    BigInteger,
    CheckConstraint,
    DateTime,
    FetchedValue,
    ForeignKey,
    Identity,
    Index,
    PrimaryKeyConstraint,
    String,
    Text,
    func,
    text,
)
from sqlalchemy.dialects.postgresql import JSONB, UUID
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column


class ConnectorStatus(StrEnum):
    """The values that chk_connectors_status allows. The column stays TEXT; a member is equal to its string."""

    ACCEPTED = "ACCEPTED"
    TRAINING = "TRAINING"
    TRAINED = "TRAINED"
    FAILED = "FAILED"


class JobStatus(StrEnum):
    """The values that chk_jobs_status allows. The column stays TEXT; a member is equal to its string."""

    RUNNING = "RUNNING"
    COMPLETED = "COMPLETED"
    FAILED = "FAILED"


class ForecasterStatus(StrEnum):
    """The values that chk_forecasters_status allows. The column stays TEXT; a member is equal to its string."""

    READY = "ready"
    RETIRING = "retiring"


class Base(DeclarativeBase):
    """Base class for all ORM models."""


class Connector(Base):
    """Connection details of one source database. Maps to 'connectors'."""

    __tablename__ = "connectors"

    id: Mapped[uuid.UUID] = mapped_column(UUID(as_uuid=True), primary_key=True, default=uuid.uuid4)
    name: Mapped[str] = mapped_column(String(255), nullable=False, unique=True)
    type: Mapped[str] = mapped_column(Text, nullable=False)
    # Safe fields in plaintext, secret fields encrypted.
    connection_details: Mapped[dict] = mapped_column(
        JSONB, nullable=False, server_default=text("'{}'")
    )
    attached_at: Mapped[datetime] = mapped_column(
        DateTime(timezone=True), nullable=False, server_default=func.current_timestamp()
    )
    # Kept current by the update_connectors_updated_at database trigger.
    updated_at: Mapped[datetime] = mapped_column(
        DateTime(timezone=True),
        nullable=False,
        server_default=func.current_timestamp(),
        server_onupdate=FetchedValue(),
    )
    last_trained_at: Mapped[Optional[datetime]] = mapped_column(
        DateTime(timezone=True), nullable=True
    )
    status: Mapped[str] = mapped_column(Text, nullable=False)
    message: Mapped[Optional[str]] = mapped_column(Text, nullable=True)
    # Every job the connector finished, kept when run history deletes the job rows.
    jobs_completed: Mapped[int] = mapped_column(BigInteger, nullable=False, server_default=text("0"))
    jobs_failed: Mapped[int] = mapped_column(BigInteger, nullable=False, server_default=text("0"))

    __table_args__ = (
        CheckConstraint(
            "status IN (" + ", ".join(f"'{status.value}'" for status in ConnectorStatus) + ")",
            name="chk_connectors_status",
        ),
    )

    def __repr__(self) -> str:
        return f"<Connector(id='{self.id}', name='{self.name}', status='{self.status}')>"


class TrainingConfig(Base):
    """Training details given when the connector was created. Maps to 'training_configs'."""

    __tablename__ = "training_configs"

    connector_id: Mapped[uuid.UUID] = mapped_column(
        UUID(as_uuid=True), ForeignKey("connectors.id", ondelete="CASCADE"), primary_key=True
    )
    source_table: Mapped[str] = mapped_column(Text, nullable=False)
    target_column: Mapped[str] = mapped_column(Text, nullable=False)
    # ["COLUMN_A", "COLUMN_B", ...]
    input_columns: Mapped[list] = mapped_column(JSONB, nullable=False)
    # hourly, daily, weekly, monthly or yearly. NULL: only the first training runs.
    schedule: Mapped[Optional[str]] = mapped_column(Text, nullable=True)

    __table_args__ = (
        CheckConstraint(
            "schedule IS NULL OR lower(schedule) IN ('hourly', 'daily', 'weekly', 'monthly', 'yearly')",
            name="chk_training_configs_schedule",
        ),
    )

    def __repr__(self) -> str:
        return f"<TrainingConfig(connector_id='{self.connector_id}', source_table='{self.source_table}')>"


class Job(Base):
    """
    Training job and run history. Maps to 'jobs'.

    seq is the primary key. The database assigns it, so it is never set from Python.
    It is not the forecaster version: that is the connector's newest forecaster version + 1.
    """

    __tablename__ = "jobs"

    seq: Mapped[int] = mapped_column(BigInteger, Identity(always=True), primary_key=True)
    connector_id: Mapped[Optional[uuid.UUID]] = mapped_column(
        UUID(as_uuid=True), ForeignKey("connectors.id", ondelete="SET NULL"), nullable=True
    )
    status: Mapped[str] = mapped_column(Text, nullable=False)
    message: Mapped[Optional[str]] = mapped_column(Text, nullable=True)
    # rows_read, validation_metric, validation_score, test_score, training_seconds (reported by the worker in
    # result.json, stored by the API), attempts and model_version (added by the API). The algorithm is not kept
    # here, only in the forecaster's metrics. Keys can be missing.
    training_metrics: Mapped[Optional[dict]] = mapped_column(JSONB, nullable=True)
    started_at: Mapped[Optional[datetime]] = mapped_column(DateTime(timezone=True), nullable=True)
    finished_at: Mapped[Optional[datetime]] = mapped_column(DateTime(timezone=True), nullable=True)
    # Kept current by the update_jobs_updated_at database trigger.
    updated_at: Mapped[datetime] = mapped_column(
        DateTime(timezone=True),
        nullable=False,
        server_default=func.current_timestamp(),
        server_onupdate=FetchedValue(),
    )

    __table_args__ = (
        CheckConstraint(
            "status IN ('RUNNING', 'COMPLETED', 'FAILED')",
            name="chk_jobs_status",
        ),
        CheckConstraint(
            "status <> 'RUNNING' OR connector_id IS NOT NULL",
            name="chk_jobs_active_has_connector",
        ),
        # At most one running job.
        Index(
            "idx_jobs_single_running",
            "status",
            unique=True,
            postgresql_where=text("status = 'RUNNING'"),
        ),
        Index("idx_jobs_connector_seq", "connector_id", text("seq DESC")),
    )

    def __repr__(self) -> str:
        return f"<Job(seq={self.seq}, connector_id='{self.connector_id}', status='{self.status}')>"


class Forecaster(Base):
    """One forecaster loaded into Triton. Maps to 'forecasters'."""

    __tablename__ = "forecasters"

    connector_id: Mapped[uuid.UUID] = mapped_column(
        UUID(as_uuid=True), ForeignKey("connectors.id", ondelete="CASCADE"), nullable=False
    )
    job_id: Mapped[Optional[int]] = mapped_column(
        BigInteger, ForeignKey("jobs.seq", ondelete="SET NULL"), nullable=True
    )
    version: Mapped[int] = mapped_column(BigInteger, nullable=False)
    # {algorithm, validation_metric, validation_score, test_score, training_seconds}, copied from what the worker reported.
    metrics: Mapped[Optional[dict]] = mapped_column(JSONB, nullable=True)
    # ready: served. retiring: retention has started; the row is deleted once the forecaster is unloaded and its directory removed.
    status: Mapped[str] = mapped_column(
        Text, nullable=False, server_default=text(f"'{ForecasterStatus.READY.value}'")
    )
    created_at: Mapped[datetime] = mapped_column(
        DateTime(timezone=True), nullable=False, server_default=func.current_timestamp()
    )

    __table_args__ = (
        PrimaryKeyConstraint("connector_id", "version"),
        CheckConstraint(
            "status IN (" + ", ".join(f"'{status.value}'" for status in ForecasterStatus) + ")",
            name="chk_forecasters_status",
        ),
    )

    def __repr__(self) -> str:
        return f"<Forecaster(connector_id='{self.connector_id}', version={self.version})>"
