-- ChaosPilot Migration 0004: Durable Automatic Investigation Dispatch Queue & Budget (Phase 8.6.1)
--
-- Purely additive (does NOT modify 0001, 0002, or 0003, and does NOT alter or backfill
-- any historical incident, anomaly, or investigation records).
-- Wrapped in an explicit transaction by deploy/postgres/migrate.sh; do NOT add
-- top-level BEGIN; or COMMIT; statements to this file.
--
-- Design invariants (ADR-032):
--   1. At most one automatic dispatch job per anomaly opening_event_id (idempotent outbox).
--   2. Composite FK ensures opening_event_id belongs to the exact incident_id.
--   3. Queue depth, correlation suppression, per-service cooldown, and global model-call
--      budget are durable in PostgreSQL (surviving restarts).
--   4. Worst-case model_attempts are reserved atomically BEFORE calling the investigator;
--      ambiguous/UNCERTAIN/expired outcomes conservatively retain the reservation in
--      consumed_calls and NEVER auto-retry.
--   5. Job ownership uses cryptographically random owner_token + lease_expires_at evaluated
--      against PostgreSQL clock_timestamp().

CREATE TABLE investigation_dispatch_jobs (
    job_id                   TEXT        PRIMARY KEY,
    incident_id              TEXT        NOT NULL,
    opening_event_id         TEXT        NOT NULL,
    service                  TEXT        NOT NULL,
    rule_id                  TEXT        NOT NULL,
    status                   TEXT        NOT NULL,
    reason                   TEXT,
    investigation_id         TEXT        REFERENCES incident_investigations(investigation_id) ON DELETE RESTRICT,

    -- Worst-case budget accounting (NULL consumed_model_attempts = unknown on UNCERTAIN).
    reserved_model_attempts  INTEGER     NOT NULL DEFAULT 0,
    consumed_model_attempts  INTEGER,

    -- Worker ownership fencing (required iff status = 'DISPATCHING').
    owner_token              TEXT,
    lease_expires_at         TIMESTAMPTZ,

    enqueued_at              TIMESTAMPTZ NOT NULL,
    claimed_at               TIMESTAMPTZ,
    completed_at             TIMESTAMPTZ,
    updated_at               TIMESTAMPTZ NOT NULL,
    version                  INTEGER     NOT NULL DEFAULT 1,

    CONSTRAINT dispatch_jobs_episode_fk
        FOREIGN KEY (incident_id, opening_event_id)
        REFERENCES incident_anomalies (incident_id, opening_event_id)
        ON DELETE RESTRICT,
    CONSTRAINT dispatch_jobs_opening_event_uk
        UNIQUE (opening_event_id),
    CONSTRAINT dispatch_jobs_id_fmt_chk
        CHECK (job_id ~ '^job-[0-9a-f]{32}$'),
    CONSTRAINT dispatch_jobs_service_chk
        CHECK (char_length(service) BETWEEN 1 AND 128 AND btrim(service) = service),
    CONSTRAINT dispatch_jobs_rule_chk
        CHECK (rule_id IN ('availability', 'http_error_ratio_5xx', 'http_p95_latency')),
    CONSTRAINT dispatch_jobs_status_chk
        CHECK (status IN (
            'PENDING',
            'DISPATCHING',
            'DISPATCHED',
            'SUPPRESSED',
            'SKIPPED_HISTORICAL',
            'FAILED',
            'UNCERTAIN'
        )),
    CONSTRAINT dispatch_jobs_owner_fmt_chk
        CHECK (owner_token IS NULL OR owner_token ~ '^own-[0-9a-f]{32}$'),
    CONSTRAINT dispatch_jobs_attempts_nonneg_chk
        CHECK (reserved_model_attempts >= 0 AND (consumed_model_attempts IS NULL OR consumed_model_attempts >= 0)),
    CONSTRAINT dispatch_jobs_version_pos_chk
        CHECK (version >= 1),
    CONSTRAINT dispatch_jobs_lifecycle_chk
        CHECK (
            (
                status = 'PENDING'
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND claimed_at IS NULL
                AND completed_at IS NULL
            )
            OR (
                status = 'DISPATCHING'
                AND owner_token IS NOT NULL
                AND lease_expires_at IS NOT NULL
                AND claimed_at IS NOT NULL
                AND completed_at IS NULL
                AND reserved_model_attempts >= 1
            )
            OR (
                status IN ('DISPATCHED', 'SUPPRESSED', 'SKIPPED_HISTORICAL', 'FAILED', 'UNCERTAIN')
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND completed_at IS NOT NULL
            )
        )
);

CREATE INDEX dispatch_jobs_pending_fifo_idx
    ON investigation_dispatch_jobs (enqueued_at ASC, job_id ASC)
    WHERE status = 'PENDING';

CREATE INDEX dispatch_jobs_running_lease_idx
    ON investigation_dispatch_jobs (lease_expires_at ASC, job_id ASC)
    WHERE status = 'DISPATCHING';

CREATE INDEX dispatch_jobs_incident_enqueued_idx
    ON investigation_dispatch_jobs (incident_id, enqueued_at DESC);

CREATE INDEX dispatch_jobs_service_completed_idx
    ON investigation_dispatch_jobs (service, completed_at DESC)
    WHERE completed_at IS NOT NULL;

CREATE TABLE investigation_dispatch_budget (
    budget_key      TEXT        PRIMARY KEY,
    max_model_calls INTEGER     NOT NULL,
    reserved_calls  INTEGER     NOT NULL DEFAULT 0,
    consumed_calls  INTEGER     NOT NULL DEFAULT 0,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),

    CONSTRAINT dispatch_budget_key_chk
        CHECK (char_length(budget_key) BETWEEN 1 AND 64 AND btrim(budget_key) = budget_key),
    CONSTRAINT dispatch_budget_nonneg_chk
        CHECK (max_model_calls >= 0 AND reserved_calls >= 0 AND consumed_calls >= 0)
);

CREATE TABLE investigation_service_cooldowns (
    service        TEXT        PRIMARY KEY,
    cooldown_until TIMESTAMPTZ NOT NULL,
    last_job_id    TEXT        NOT NULL REFERENCES investigation_dispatch_jobs(job_id) ON DELETE RESTRICT,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),

    CONSTRAINT dispatch_cooldowns_service_chk
        CHECK (char_length(service) BETWEEN 1 AND 128 AND btrim(service) = service)
);
