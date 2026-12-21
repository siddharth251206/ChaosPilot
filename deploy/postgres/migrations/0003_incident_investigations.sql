-- ChaosPilot Migration 0003: Durable Investigation Management (Phase 8.5.1)
--
-- Purely additive (does NOT modify 0001 or 0002 or alter any historical incident rows).
-- Wrapped in an explicit transaction by deploy/postgres/migrate.sh; do NOT add
-- top-level BEGIN; or COMMIT; statements to this file.
--
-- Corresponds to:
--   contracts/investigation-record.v1.schema.json (v1.0)
--   services/api/internal/investigation (ADR-030)
--
-- Design invariants:
--   1. Composite FK guarantees opening_event_id belongs to the exact incident_id.
--   2. Historical completed/failed revisions are preserved; fresh runs create new linked revisions.
--   3. At most one active execution (QUEUED/RUNNING) per anomaly episode.
--   4. Execution ownership token + lease fencing prevent stale owners from overwriting terminal state.
--   5. Honest nullable telemetry: NULL means unknown/unreported, never fabricated zero.
--   6. Non-finite/negative duration_ms values are rejected at the database layer.
--   7. AI proposal_payload is strictly untrusted data, completely separate from future recovery_actions.

-- Required supporting unique constraint for composite FK enforcement.
ALTER TABLE incident_anomalies
    ADD CONSTRAINT incident_anomalies_incident_opening_event_uk
    UNIQUE (incident_id, opening_event_id);

CREATE TABLE incident_investigations (
    investigation_id              TEXT             PRIMARY KEY,
    schema_version                TEXT             NOT NULL DEFAULT '1.0',
    incident_id                   TEXT             NOT NULL REFERENCES incidents(incident_id) ON DELETE RESTRICT,
    opening_event_id              TEXT             NOT NULL,
    logical_scope_key             TEXT             NOT NULL,
    revision                      INTEGER          NOT NULL,
    previous_investigation_id     TEXT             REFERENCES incident_investigations(investigation_id) ON DELETE RESTRICT,
    attempt_number                INTEGER          NOT NULL,
    authorization_reason          TEXT,
    status                        TEXT             NOT NULL,

    -- Frozen pre-execution evidence identity (prepared prior to paid model invocation).
    snapshot_id                   TEXT             NOT NULL,
    evidence_content_digest       TEXT             NOT NULL,
    frozen_context_digest         TEXT             NOT NULL,
    preparation_completed_at      TIMESTAMPTZ      NOT NULL,

    -- Execution configuration & model metadata.
    prompt_version                TEXT             NOT NULL,
    provider_name                 TEXT             NOT NULL,
    configured_model              TEXT             NOT NULL,
    execution_config_digest       TEXT             NOT NULL,
    model_version                 TEXT,
    finish_reason                 TEXT,

    -- Execution ownership fencing (required iff status = 'RUNNING').
    owner_token                   TEXT,
    lease_expires_at              TIMESTAMPTZ,

    -- Honest execution telemetry (NULL = unknown/unreported; never fabricated 0).
    evidence_fetches              INTEGER,
    model_requests_initiated      INTEGER,
    model_responses_completed     INTEGER,
    validation_retries            INTEGER,
    prompt_tokens                 INTEGER,
    output_tokens                 INTEGER,
    thought_tokens                INTEGER,
    cached_tokens                 INTEGER,
    total_tokens                  INTEGER,
    duration_ms                   DOUBLE PRECISION,

    -- Outcome & untrusted proposal payload.
    failure_reason                TEXT,
    error_detail                  TEXT,
    proposal_payload              JSONB,
    uncertainty_notes             JSONB            NOT NULL DEFAULT '[]'::jsonb,

    -- Lifecycle timestamps & optimistic concurrency.
    requested_at                  TIMESTAMPTZ      NOT NULL,
    started_at                    TIMESTAMPTZ,
    completed_at                  TIMESTAMPTZ,
    updated_at                    TIMESTAMPTZ      NOT NULL,
    version                       INTEGER          NOT NULL DEFAULT 1,

    CONSTRAINT incident_investigations_episode_fk
        FOREIGN KEY (incident_id, opening_event_id)
        REFERENCES incident_anomalies (incident_id, opening_event_id)
        ON DELETE RESTRICT,

    CONSTRAINT incident_investigations_id_fmt_chk
        CHECK (investigation_id ~ '^inv-[0-9a-f]{32,64}$'),
    CONSTRAINT incident_investigations_schema_ver_chk
        CHECK (schema_version = '1.0'),
    CONSTRAINT incident_investigations_lsk_fmt_chk
        CHECK (logical_scope_key ~ '^lsk-[0-9a-f]{64}$'),
    CONSTRAINT incident_investigations_revision_chk
        CHECK (revision >= 1),
    CONSTRAINT incident_investigations_attempt_chk
        CHECK (attempt_number >= 1),
    CONSTRAINT incident_investigations_auth_reason_chk
        CHECK (authorization_reason IS NULL OR (char_length(authorization_reason) BETWEEN 1 AND 256 AND btrim(authorization_reason) = authorization_reason)),
    CONSTRAINT incident_investigations_no_self_prev_chk
        CHECK (previous_investigation_id IS NULL OR previous_investigation_id <> investigation_id),
    CONSTRAINT incident_investigations_status_chk
        CHECK (status IN (
            'QUEUED',
            'RUNNING',
            'COMPLETED',
            'INSUFFICIENT_EVIDENCE',
            'FAILED',
            'TIMED_OUT',
            'UNCERTAIN'
        )),

    CONSTRAINT incident_investigations_snapshot_fmt_chk
        CHECK (snapshot_id ~ '^evid-[0-9a-f]{64}$'),
    CONSTRAINT incident_investigations_digest_fmt_chk
        CHECK (evidence_content_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT incident_investigations_frozen_digest_fmt_chk
        CHECK (frozen_context_digest ~ '^sha256:[0-9a-f]{64}$' AND frozen_context_digest = evidence_content_digest),
    CONSTRAINT incident_investigations_cfg_digest_fmt_chk
        CHECK (execution_config_digest ~ '^sha256:[0-9a-f]{64}$'),

    CONSTRAINT incident_investigations_prompt_ver_chk
        CHECK (char_length(prompt_version) BETWEEN 1 AND 64 AND btrim(prompt_version) = prompt_version),
    CONSTRAINT incident_investigations_provider_chk
        CHECK (char_length(provider_name) BETWEEN 1 AND 64 AND btrim(provider_name) = provider_name),
    CONSTRAINT incident_investigations_model_chk
        CHECK (char_length(configured_model) BETWEEN 1 AND 128 AND btrim(configured_model) = configured_model),

    CONSTRAINT incident_investigations_owner_fmt_chk
        CHECK (owner_token IS NULL OR owner_token ~ '^own-[0-9a-f]{32}$'),

    -- Telemetry non-negativity & internal consistency.
    CONSTRAINT incident_investigations_telemetry_nonneg_chk
        CHECK (
            (evidence_fetches IS NULL OR evidence_fetches >= 0)
            AND (model_requests_initiated IS NULL OR model_requests_initiated >= 0)
            AND (model_responses_completed IS NULL OR model_responses_completed >= 0)
            AND (validation_retries IS NULL OR validation_retries >= 0)
            AND (prompt_tokens IS NULL OR prompt_tokens >= 0)
            AND (output_tokens IS NULL OR output_tokens >= 0)
            AND (thought_tokens IS NULL OR thought_tokens >= 0)
            AND (cached_tokens IS NULL OR cached_tokens >= 0)
            AND (total_tokens IS NULL OR total_tokens >= 0)
        ),
    CONSTRAINT incident_investigations_attempts_consistency_chk
        CHECK (
            (model_responses_completed IS NULL OR model_requests_initiated IS NULL OR model_responses_completed <= model_requests_initiated)
            AND (validation_retries IS NULL OR model_requests_initiated IS NULL OR validation_retries < model_requests_initiated OR (validation_retries = 0 AND model_requests_initiated = 0))
        ),
    CONSTRAINT incident_investigations_duration_finite_chk
        CHECK (
            duration_ms IS NULL
            OR (
                duration_ms >= 0
                AND duration_ms <> 'NaN'::double precision
                AND duration_ms <> 'Infinity'::double precision
                AND duration_ms <> '-Infinity'::double precision
            )
        ),

    CONSTRAINT incident_investigations_proposal_obj_chk
        CHECK (proposal_payload IS NULL OR jsonb_typeof(proposal_payload) = 'object'),
    CONSTRAINT incident_investigations_uncertainty_arr_chk
        CHECK (jsonb_typeof(uncertainty_notes) = 'array'),

    CONSTRAINT incident_investigations_version_pos_chk
        CHECK (version >= 1),
    CONSTRAINT incident_investigations_updated_after_req_chk
        CHECK (updated_at >= requested_at),

    -- Strict lifecycle state invariants.
    CONSTRAINT incident_investigations_lifecycle_chk
        CHECK (
            (
                status = 'QUEUED'
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND started_at IS NULL
                AND completed_at IS NULL
                AND proposal_payload IS NULL
                AND failure_reason IS NULL
            )
            OR (
                status = 'RUNNING'
                AND owner_token IS NOT NULL
                AND lease_expires_at IS NOT NULL
                AND started_at IS NOT NULL
                AND started_at >= requested_at
                AND lease_expires_at >= started_at
                AND completed_at IS NULL
                AND proposal_payload IS NULL
                AND failure_reason IS NULL
            )
            OR (
                status = 'COMPLETED'
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND started_at IS NOT NULL
                AND completed_at IS NOT NULL
                AND completed_at >= started_at
                AND proposal_payload IS NOT NULL
                AND failure_reason IS NULL
            )
            OR (
                status IN ('INSUFFICIENT_EVIDENCE', 'FAILED', 'TIMED_OUT', 'UNCERTAIN')
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND completed_at IS NOT NULL
                AND completed_at >= requested_at
                AND (started_at IS NULL OR completed_at >= started_at)
                AND proposal_payload IS NULL
                AND failure_reason IS NOT NULL
                AND char_length(failure_reason) BETWEEN 1 AND 64
                AND btrim(failure_reason) = failure_reason
            )
        )
);

-- Single-flight guard: at most one active (QUEUED/RUNNING) execution per anomaly episode.
CREATE UNIQUE INDEX incident_investigations_one_active_per_episode_idx
    ON incident_investigations (incident_id, opening_event_id)
    WHERE status IN ('QUEUED', 'RUNNING');

-- Strictly monotonic revision sequence per episode (historical records never overwritten).
CREATE UNIQUE INDEX incident_investigations_episode_revision_uk
    ON incident_investigations (incident_id, opening_event_id, revision);

-- Deterministic keyset pagination indexes.
CREATE INDEX incident_investigations_incident_requested_idx
    ON incident_investigations (incident_id, requested_at DESC, investigation_id DESC);

CREATE INDEX incident_investigations_episode_requested_idx
    ON incident_investigations (incident_id, opening_event_id, requested_at DESC, investigation_id DESC);

-- Lookup index for expired-lease reconciliation sweep.
CREATE INDEX incident_investigations_running_lease_idx
    ON incident_investigations (lease_expires_at ASC, investigation_id ASC)
    WHERE status = 'RUNNING';
