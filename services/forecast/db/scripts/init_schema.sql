-- Database initialization script for forecast metadata
-- This script is idempotent and safe to run multiple times.

-- Schema for the APScheduler job store.
-- SQLAlchemyJobStore creates its own table under this schema but cannot create
-- the schema itself, so it must exist before the API starts.
CREATE SCHEMA IF NOT EXISTS scheduler;

-- Connectors: connection details of one source database.
-- Safe fields are stored in plaintext inside connection_details, secret fields are encrypted.
CREATE TABLE IF NOT EXISTS connectors (
    id                 UUID         PRIMARY KEY,
    name               VARCHAR(255) NOT NULL UNIQUE,
    type               TEXT         NOT NULL,
    connection_details JSONB        NOT NULL DEFAULT '{}',
    attached_at        TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,  -- When the connector was attached (UTC)
    updated_at         TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,  -- Last modification time (UTC)
    last_trained_at    TIMESTAMPTZ,                                      -- When training last completed (UTC); NULL until then
    status             TEXT         NOT NULL,
    message            TEXT,
    jobs_completed     BIGINT       NOT NULL DEFAULT 0,                  -- Jobs that completed, ever: run history deletes old job rows, not this count
    jobs_failed        BIGINT       NOT NULL DEFAULT 0,                  -- Jobs that failed, ever
    CONSTRAINT chk_connectors_status CHECK (status IN ('ACCEPTED', 'TRAINING', 'TRAINED', 'FAILED'))
);

-- Training details given when the connector was created. Removed with the connector.
CREATE TABLE IF NOT EXISTS training_configs (
    connector_id      UUID        PRIMARY KEY REFERENCES connectors(id) ON DELETE CASCADE,
    source_table      TEXT        NOT NULL,
    target_column     TEXT        NOT NULL,
    input_columns     JSONB       NOT NULL,  -- ["COLUMN_A", "COLUMN_B", ...]
    -- Training cadence as the API receives and returns it. The API turns it into the
    -- cron expression (UTC) when it registers the APScheduler job. NULL: only the
    -- first training runs. Compared in lower case, so the API owns the letter case.
    schedule          TEXT,
    CONSTRAINT chk_training_configs_schedule CHECK (
        schedule IS NULL OR lower(schedule) IN ('hourly', 'daily', 'weekly', 'monthly', 'yearly')
    )
);

-- Training jobs, also the run history. seq is the primary key: the database assigns it (GENERATED ALWAYS).
-- It is not the forecaster version: that is the connector's newest forecaster version + 1.
-- Deleting a connector sets connector_id to NULL on its jobs. For a RUNNING job that violates
-- chk_jobs_active_has_connector, so the delete fails.
-- training_metrics is a JSON object. The worker has no database access: it reports in result.json, and the API
-- replaces the whole value with the keys it knows from that file once the worker has exited:
--   rows_read          reported by the worker once it has read the data file; repeated in the final report
--   validation_metric  reported by the worker when training finishes: the metric AutoGluon validated on
--   validation_score   reported by the worker when training finishes: AutoGluon's score on its own validation rows
--   test_score         reported by the worker when training finishes: the same metric on a held-out 20% of the rows
--   training_seconds   reported by the worker when training finishes
--   model_version      the API, when the job completes: the forecaster version it published
--   attempts           the API, when the job ends (merged onto the metrics)
-- The algorithm the worker reports is kept in the forecasters row, not here.
-- Keys can be missing while a job runs or after it fails.
-- updated_at is kept current by the update_jobs_updated_at trigger. A job starts as it is inserted, so there is no
-- created_at: started_at is the start.
CREATE TABLE IF NOT EXISTS jobs (
    seq               BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    connector_id      UUID        REFERENCES connectors(id) ON DELETE SET NULL,
    status            TEXT        NOT NULL,
    message           TEXT,
    training_metrics  JSONB,
    started_at        TIMESTAMPTZ,                                     -- When the job started running (UTC)
    finished_at       TIMESTAMPTZ,                                     -- When the job completed or failed (UTC)
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,  -- Last change of the job (UTC)
    CONSTRAINT chk_jobs_status CHECK (status IN ('RUNNING', 'COMPLETED', 'FAILED')),
    CONSTRAINT chk_jobs_active_has_connector CHECK (status <> 'RUNNING' OR connector_id IS NOT NULL)
);

-- At most one running job: a second row with status 'RUNNING' violates the unique index.
CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_single_running
    ON jobs (status) WHERE status = 'RUNNING';

-- Supports the per-connector active-job check and run-history pruning.
CREATE INDEX IF NOT EXISTS idx_jobs_connector_seq
    ON jobs (connector_id, seq DESC);

-- Forecasters: one row per forecaster the API has loaded into Triton.
-- The row outlives its job: deleting an old job only clears job_id.
-- status: 'ready' (loaded and served) or 'retiring' (retention has started: being unloaded and removed).
-- Retention deletes the row once the forecaster is unloaded and its directory removed.
CREATE TABLE IF NOT EXISTS forecasters (
    connector_id  UUID        NOT NULL REFERENCES connectors(id) ON DELETE CASCADE,
    job_id        BIGINT      REFERENCES jobs(seq) ON DELETE SET NULL,
    version       BIGINT      NOT NULL,
    metrics       JSONB,                                   -- algorithm, validation_metric, validation_score, test_score and training_seconds, copied from what the worker reported
    status        TEXT        NOT NULL DEFAULT 'ready',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (connector_id, version),
    CONSTRAINT chk_forecasters_status CHECK (status IN ('ready', 'retiring'))
);

-- Trigger function to keep connectors.updated_at current on every UPDATE
CREATE OR REPLACE FUNCTION update_connectors_updated_at_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgname = 'update_connectors_updated_at' AND tgrelid = 'connectors'::regclass
    ) THEN
        CREATE TRIGGER update_connectors_updated_at BEFORE UPDATE ON connectors
            FOR EACH ROW EXECUTE FUNCTION update_connectors_updated_at_column();
    END IF;
END
$$;

-- Trigger function to keep jobs.updated_at current on every UPDATE
CREATE OR REPLACE FUNCTION update_jobs_updated_at_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgname = 'update_jobs_updated_at' AND tgrelid = 'jobs'::regclass
    ) THEN
        CREATE TRIGGER update_jobs_updated_at BEFORE UPDATE ON jobs
            FOR EACH ROW EXECUTE FUNCTION update_jobs_updated_at_column();
    END IF;
END
$$;
