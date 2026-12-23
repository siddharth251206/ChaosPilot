-- ChaosPilot Migration 0007: Durable Post-Action Recovery Verifications (Phase 9.4)
--
-- Purely additive (does NOT modify 0001 through 0006, and does NOT alter historical rows).
-- Wrapped in an explicit transaction by deploy/postgres/migrate.sh; do NOT add
-- top-level BEGIN; or COMMIT; statements to this file.
--
-- Corresponds to:
--   contracts/recovery-verification.v1.schema.json (v1.0)
--   services/api/internal/verifier (ADR-036)
--
-- Design invariants:
--   1. At most one verification record per recovery_actions.action_id.
--   2. measurement_starts_at MUST be >= action_completed_at + lookback_window_seconds so
--      rolling pre-action Prometheus samples cannot certify recovery.
--   3. deadline_at is persisted and NEVER reset across process restarts.
--   4. recovery_verification_observations is append-only (SELECT, INSERT only for chaospilot_app).
--   5. An incident may transition VERIFYING -> RESOLVED only after VERIFIED_RECOVERED
--      with zero conflicting active anomalies.

CREATE TABLE recovery_verifications (
    verification_id              TEXT             PRIMARY KEY,
    schema_version               TEXT             NOT NULL DEFAULT '1.0',
    action_id                    TEXT             NOT NULL UNIQUE REFERENCES recovery_actions(action_id) ON DELETE RESTRICT,
    incident_id                  TEXT             NOT NULL,
    opening_event_id             TEXT             NOT NULL,
    service                      TEXT             NOT NULL,
    status                       TEXT             NOT NULL,

    action_completed_at          TIMESTAMPTZ      NOT NULL,
    lookback_window_seconds      INTEGER          NOT NULL,
    measurement_starts_at        TIMESTAMPTZ      NOT NULL,
    started_at                   TIMESTAMPTZ      NOT NULL,
    deadline_at                  TIMESTAMPTZ      NOT NULL,
    completed_at                 TIMESTAMPTZ,

    required_consecutive_healthy INTEGER          NOT NULL,
    max_latency_p95_seconds      DOUBLE PRECISION NOT NULL,
    max_error_ratio_5xx          DOUBLE PRECISION NOT NULL,
    min_request_count            DOUBLE PRECISION NOT NULL,
    max_sample_age_seconds       INTEGER          NOT NULL,

    consecutive_healthy          INTEGER          NOT NULL DEFAULT 0,
    consecutive_unhealthy        INTEGER          NOT NULL DEFAULT 0,
    total_observations           INTEGER          NOT NULL DEFAULT 0,
    last_eval_time               TIMESTAMPTZ,
    last_sample_timestamp        DOUBLE PRECISION,
    outcome_reason               TEXT,

    updated_at                   TIMESTAMPTZ      NOT NULL,
    version                      INTEGER          NOT NULL DEFAULT 1,

    CONSTRAINT recovery_verifications_episode_fk
        FOREIGN KEY (incident_id, opening_event_id)
        REFERENCES incident_anomalies (incident_id, opening_event_id)
        ON DELETE RESTRICT,
    CONSTRAINT recovery_verifications_id_fmt_chk
        CHECK (verification_id ~ '^rver-[0-9a-f]{32}$'),
    CONSTRAINT recovery_verifications_schema_ver_chk
        CHECK (schema_version = '1.0'),
    CONSTRAINT recovery_verifications_service_chk
        CHECK (char_length(service) BETWEEN 1 AND 128 AND btrim(service) = service),
    CONSTRAINT recovery_verifications_status_chk
        CHECK (status IN (
            'PENDING',
            'IN_PROGRESS',
            'VERIFIED_RECOVERED',
            'VERIFICATION_FAILED',
            'INSUFFICIENT_EVIDENCE',
            'UNCERTAIN'
        )),
    CONSTRAINT recovery_verifications_clean_window_chk
        CHECK (
            lookback_window_seconds >= 1
            AND measurement_starts_at >= action_completed_at + make_interval(secs => lookback_window_seconds)
            AND deadline_at > measurement_starts_at
        ),
    CONSTRAINT recovery_verifications_thresholds_chk
        CHECK (
            required_consecutive_healthy >= 1
            AND max_latency_p95_seconds > 0
            AND max_error_ratio_5xx >= 0 AND max_error_ratio_5xx <= 1
            AND min_request_count > 0
            AND max_sample_age_seconds >= 1
        ),
    CONSTRAINT recovery_verifications_counts_chk
        CHECK (
            consecutive_healthy >= 0
            AND consecutive_unhealthy >= 0
            AND total_observations >= 0
        ),
    CONSTRAINT recovery_verifications_version_pos_chk
        CHECK (version >= 1),
    CONSTRAINT recovery_verifications_terminal_chk
        CHECK (
            (status IN ('PENDING', 'IN_PROGRESS') AND completed_at IS NULL)
            OR (status IN ('VERIFIED_RECOVERED', 'VERIFICATION_FAILED', 'INSUFFICIENT_EVIDENCE', 'UNCERTAIN') AND completed_at IS NOT NULL)
        )
);

CREATE INDEX recovery_verifications_active_deadline_idx
    ON recovery_verifications (deadline_at ASC, verification_id ASC)
    WHERE status IN ('PENDING', 'IN_PROGRESS');

CREATE INDEX recovery_verifications_incident_idx
    ON recovery_verifications (incident_id, started_at DESC, verification_id DESC);

-- Append-only history of every verification observation evaluated against Prometheus telemetry.
CREATE TABLE recovery_verification_observations (
    observation_id          TEXT             PRIMARY KEY,
    verification_id         TEXT             NOT NULL REFERENCES recovery_verifications(verification_id) ON DELETE RESTRICT,
    eval_time               TIMESTAMPTZ      NOT NULL,
    source_sample_timestamp DOUBLE PRECISION,
    classification          TEXT             NOT NULL,
    reason_codes            JSONB            NOT NULL,
    measured_values         JSONB            NOT NULL,
    recorded_at             TIMESTAMPTZ      NOT NULL DEFAULT clock_timestamp(),

    CONSTRAINT recovery_verif_obs_id_fmt_chk
        CHECK (observation_id ~ '^rvob-[0-9a-f]{32}$'),
    CONSTRAINT recovery_verif_obs_class_chk
        CHECK (classification IN (
            'QUALIFYING_HEALTHY',
            'BREACHED',
            'INSUFFICIENT_TRAFFIC',
            'MISSING_OR_STALE',
            'PRE_WINDOW_IGNORED',
            'DUPLICATE_SAMPLE',
            'CONFLICTING_ANOMALY'
        )),
    CONSTRAINT recovery_verif_obs_reasons_arr_chk
        CHECK (jsonb_typeof(reason_codes) = 'array'),
    CONSTRAINT recovery_verif_obs_values_obj_chk
        CHECK (jsonb_typeof(measured_values) = 'object')
);

CREATE INDEX recovery_verif_obs_verif_eval_idx
    ON recovery_verification_observations (verification_id, eval_time ASC, observation_id ASC);
