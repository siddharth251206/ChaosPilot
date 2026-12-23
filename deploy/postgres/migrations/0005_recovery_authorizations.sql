-- ChaosPilot Migration 0005: Durable Recovery Authorizations & Policy History (Phase 9.2)
--
-- Purely additive (does NOT modify 0001, 0002, 0003, or 0004, and does NOT alter
-- any historical incident, anomaly, investigation, or dispatch rows).
-- Wrapped in an explicit transaction by deploy/postgres/migrate.sh; do NOT add
-- top-level BEGIN; or COMMIT; statements to this file.
--
-- Corresponds to:
--   contracts/recovery-policy-decision.v1.schema.json (v1.0)
--   contracts/recovery-action.v1.schema.json (v1.0)
--   services/api/internal/recovery (ADR-034)
--
-- Design invariants:
--   1. Composite FKs guarantee incident_id, opening_event_id, and investigation_id all belong
--      to the exact same incident and anomaly episode at the database layer.
--   2. recovery_policy_decisions is append-only (SELECT, INSERT only for chaospilot_app);
--      is_execution_authorization is ALWAYS FALSE (ADR-033).
--   3. recovery_approvals enforces single-use replay protection via UNIQUE consumed_by_action_id.
--   4. recovery_actions enforces idempotency_key uniqueness, single-flight active execution per
--      target_component and per incident_id, strict lifecycle invariants, and future execution
--      ownership token/lease fencing.
--   5. recovery_service_guards and recovery_global_guard provide durable cooldown, rate-window,
--      and global blast-radius capacity reservations surviving process restarts.

-- Supporting unique constraint for composite FK enforcement tying investigations to their exact episode.
ALTER TABLE incident_investigations
    ADD CONSTRAINT incident_investigations_id_inc_open_uk
    UNIQUE (investigation_id, incident_id, opening_event_id);

-- Immutable, append-only history of every policy evaluation (ALLOW, DENY, REQUIRE_APPROVAL).
-- Application role receives SELECT, INSERT only (no UPDATE, DELETE, TRUNCATE).
CREATE TABLE recovery_policy_decisions (
    decision_id                TEXT        PRIMARY KEY,
    schema_version             TEXT        NOT NULL DEFAULT '1.0',
    policy_version             TEXT        NOT NULL,
    policy_config_digest       TEXT        NOT NULL,
    incident_id                TEXT        NOT NULL,
    opening_event_id           TEXT        NOT NULL,
    investigation_id           TEXT        NOT NULL,
    incident_version           INTEGER     NOT NULL,
    snapshot_id                TEXT        NOT NULL,
    evidence_content_digest    TEXT        NOT NULL,
    action_type                TEXT        NOT NULL,
    action_category            TEXT        NOT NULL,
    target_component           TEXT        NOT NULL,
    outcome                    TEXT        NOT NULL,
    reasons                    JSONB       NOT NULL,
    approval_id                TEXT,
    approval_present           BOOLEAN     NOT NULL DEFAULT FALSE,
    capability_available       BOOLEAN     NOT NULL DEFAULT FALSE,
    is_execution_authorization BOOLEAN     NOT NULL DEFAULT FALSE,
    evaluated_at               TIMESTAMPTZ NOT NULL,
    recorded_at                TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),

    CONSTRAINT recovery_policy_decisions_episode_fk
        FOREIGN KEY (incident_id, opening_event_id)
        REFERENCES incident_anomalies (incident_id, opening_event_id)
        ON DELETE RESTRICT,
    CONSTRAINT recovery_policy_decisions_investigation_fk
        FOREIGN KEY (investigation_id, incident_id, opening_event_id)
        REFERENCES incident_investigations (investigation_id, incident_id, opening_event_id)
        ON DELETE RESTRICT,

    CONSTRAINT recovery_policy_decisions_id_fmt_chk
        CHECK (decision_id ~ '^pdec-[0-9a-f]{64}$'),
    CONSTRAINT recovery_policy_decisions_schema_ver_chk
        CHECK (schema_version = '1.0'),
    CONSTRAINT recovery_policy_decisions_policy_ver_chk
        CHECK (policy_version = 'policy-v1.0'),
    CONSTRAINT recovery_policy_decisions_cfg_digest_chk
        CHECK (policy_config_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT recovery_policy_decisions_inc_ver_chk
        CHECK (incident_version >= 1),
    CONSTRAINT recovery_policy_decisions_snapshot_fmt_chk
        CHECK (snapshot_id ~ '^evid-[0-9a-f]{64}$'),
    CONSTRAINT recovery_policy_decisions_ev_digest_chk
        CHECK (evidence_content_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT recovery_policy_decisions_action_cat_chk
        CHECK (action_category IN ('diagnostic_only', 'executable_recovery', 'unknown')),
    CONSTRAINT recovery_policy_decisions_outcome_chk
        CHECK (outcome IN ('ALLOW', 'DENY', 'REQUIRE_APPROVAL')),
    CONSTRAINT recovery_policy_decisions_reasons_arr_chk
        CHECK (jsonb_typeof(reasons) = 'array' AND jsonb_array_length(reasons) >= 1),
    CONSTRAINT recovery_policy_decisions_not_exec_auth_chk
        CHECK (is_execution_authorization = FALSE)
);

CREATE INDEX recovery_policy_decisions_incident_eval_idx
    ON recovery_policy_decisions (incident_id, evaluated_at DESC, decision_id DESC);

-- Scope-bound, expiring, single-use operator approvals.
CREATE TABLE recovery_approvals (
    approval_id           TEXT        PRIMARY KEY,
    incident_id           TEXT        NOT NULL,
    incident_version      INTEGER     NOT NULL,
    opening_event_id      TEXT        NOT NULL,
    investigation_id      TEXT        NOT NULL,
    action_type           TEXT        NOT NULL,
    target_component      TEXT        NOT NULL,
    approved_by           TEXT        NOT NULL,
    approved_at           TIMESTAMPTZ NOT NULL,
    expires_at            TIMESTAMPTZ NOT NULL,
    consumed_by_action_id TEXT        UNIQUE,
    consumed_at           TIMESTAMPTZ,

    CONSTRAINT recovery_approvals_episode_fk
        FOREIGN KEY (incident_id, opening_event_id)
        REFERENCES incident_anomalies (incident_id, opening_event_id)
        ON DELETE RESTRICT,
    CONSTRAINT recovery_approvals_investigation_fk
        FOREIGN KEY (investigation_id, incident_id, opening_event_id)
        REFERENCES incident_investigations (investigation_id, incident_id, opening_event_id)
        ON DELETE RESTRICT,

    CONSTRAINT recovery_approvals_id_fmt_chk
        CHECK (approval_id ~ '^appr-[0-9a-zA-Z_-]{4,128}$'),
    CONSTRAINT recovery_approvals_inc_ver_chk
        CHECK (incident_version >= 1),
    CONSTRAINT recovery_approvals_action_type_chk
        CHECK (action_type IN ('restart_service', 'enable_circuit_breaker')),
    CONSTRAINT recovery_approvals_target_chk
        CHECK (char_length(target_component) BETWEEN 1 AND 128 AND btrim(target_component) = target_component),
    CONSTRAINT recovery_approvals_by_chk
        CHECK (char_length(approved_by) BETWEEN 1 AND 128 AND btrim(approved_by) = approved_by),
    CONSTRAINT recovery_approvals_window_chk
        CHECK (expires_at > approved_at),
    CONSTRAINT recovery_approvals_consumed_pair_chk
        CHECK (
            (consumed_by_action_id IS NULL AND consumed_at IS NULL)
            OR (consumed_by_action_id IS NOT NULL AND consumed_at IS NOT NULL)
        )
);

-- Durable authorized/executing/terminal recovery actions.
CREATE TABLE recovery_actions (
    action_id                TEXT        PRIMARY KEY,
    idempotency_key          TEXT        NOT NULL UNIQUE,
    schema_version           TEXT        NOT NULL DEFAULT '1.0',
    incident_id              TEXT        NOT NULL,
    opening_event_id         TEXT        NOT NULL,
    investigation_id         TEXT        NOT NULL,
    incident_version         INTEGER     NOT NULL,

    policy_decision_id       TEXT        NOT NULL UNIQUE REFERENCES recovery_policy_decisions(decision_id) ON DELETE RESTRICT,
    policy_version           TEXT        NOT NULL,
    policy_config_digest     TEXT        NOT NULL,
    snapshot_id              TEXT        NOT NULL,
    evidence_content_digest  TEXT        NOT NULL,

    action_type              TEXT        NOT NULL,
    target_component         TEXT        NOT NULL,
    authorization_outcome    TEXT        NOT NULL,
    reason_codes             JSONB       NOT NULL,
    blast_radius             INTEGER     NOT NULL,

    approval_id              TEXT        UNIQUE REFERENCES recovery_approvals(approval_id) ON DELETE RESTRICT,
    approved_by              TEXT,
    approved_at              TIMESTAMPTZ,

    status                   TEXT        NOT NULL,
    owner_token              TEXT,
    lease_expires_at         TIMESTAMPTZ,

    authorized_at            TIMESTAMPTZ NOT NULL,
    authorization_expires_at TIMESTAMPTZ NOT NULL,
    execution_started_at     TIMESTAMPTZ,
    completed_at             TIMESTAMPTZ,
    failure_reason           TEXT,
    updated_at               TIMESTAMPTZ NOT NULL,
    version                  INTEGER     NOT NULL DEFAULT 1,

    CONSTRAINT recovery_actions_episode_fk
        FOREIGN KEY (incident_id, opening_event_id)
        REFERENCES incident_anomalies (incident_id, opening_event_id)
        ON DELETE RESTRICT,
    CONSTRAINT recovery_actions_investigation_fk
        FOREIGN KEY (investigation_id, incident_id, opening_event_id)
        REFERENCES incident_investigations (investigation_id, incident_id, opening_event_id)
        ON DELETE RESTRICT,

    CONSTRAINT recovery_actions_id_fmt_chk
        CHECK (action_id ~ '^ract-[0-9a-f]{32}$'),
    CONSTRAINT recovery_actions_idem_fmt_chk
        CHECK (idempotency_key ~ '^rkey-[0-9a-f]{64}$'),
    CONSTRAINT recovery_actions_schema_ver_chk
        CHECK (schema_version = '1.0'),
    CONSTRAINT recovery_actions_inc_ver_chk
        CHECK (incident_version >= 1),
    CONSTRAINT recovery_actions_policy_ver_chk
        CHECK (policy_version = 'policy-v1.0'),
    CONSTRAINT recovery_actions_cfg_digest_chk
        CHECK (policy_config_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT recovery_actions_snapshot_fmt_chk
        CHECK (snapshot_id ~ '^evid-[0-9a-f]{64}$'),
    CONSTRAINT recovery_actions_ev_digest_chk
        CHECK (evidence_content_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT recovery_actions_action_type_chk
        CHECK (action_type IN ('restart_service', 'enable_circuit_breaker')),
    CONSTRAINT recovery_actions_target_chk
        CHECK (char_length(target_component) BETWEEN 1 AND 128 AND btrim(target_component) = target_component),
    CONSTRAINT recovery_actions_outcome_chk
        CHECK (authorization_outcome = 'ALLOW'),
    CONSTRAINT recovery_actions_reasons_arr_chk
        CHECK (jsonb_typeof(reason_codes) = 'array' AND jsonb_array_length(reason_codes) >= 1),
    CONSTRAINT recovery_actions_blast_radius_chk
        CHECK (blast_radius >= 1),
    CONSTRAINT recovery_actions_approval_tuple_chk
        CHECK (
            (approval_id IS NULL AND approved_by IS NULL AND approved_at IS NULL)
            OR (approval_id IS NOT NULL AND approved_by IS NOT NULL AND char_length(approved_by) BETWEEN 1 AND 128 AND btrim(approved_by) = approved_by AND approved_at IS NOT NULL)
        ),
    CONSTRAINT recovery_actions_owner_fmt_chk
        CHECK (owner_token IS NULL OR owner_token ~ '^own-[0-9a-f]{32}$'),
    CONSTRAINT recovery_actions_auth_window_chk
        CHECK (authorization_expires_at > authorized_at),
    CONSTRAINT recovery_actions_updated_after_auth_chk
        CHECK (updated_at >= authorized_at),
    CONSTRAINT recovery_actions_version_pos_chk
        CHECK (version >= 1),
    CONSTRAINT recovery_actions_status_chk
        CHECK (status IN (
            'AUTHORIZED',
            'EXECUTING',
            'COMPLETED',
            'FAILED',
            'UNCERTAIN',
            'CANCELLED',
            'EXPIRED'
        )),
    CONSTRAINT recovery_actions_lifecycle_chk
        CHECK (
            (
                status = 'AUTHORIZED'
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND execution_started_at IS NULL
                AND completed_at IS NULL
                AND failure_reason IS NULL
            )
            OR (
                status = 'EXECUTING'
                AND owner_token IS NOT NULL
                AND lease_expires_at IS NOT NULL
                AND execution_started_at IS NOT NULL
                AND execution_started_at >= authorized_at
                AND lease_expires_at >= execution_started_at
                AND completed_at IS NULL
                AND failure_reason IS NULL
            )
            OR (
                status = 'COMPLETED'
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND execution_started_at IS NOT NULL
                AND completed_at IS NOT NULL
                AND completed_at >= execution_started_at
                AND failure_reason IS NULL
            )
            OR (
                status IN ('FAILED', 'UNCERTAIN')
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND execution_started_at IS NOT NULL
                AND completed_at IS NOT NULL
                AND completed_at >= execution_started_at
                AND failure_reason IS NOT NULL
                AND char_length(failure_reason) BETWEEN 1 AND 128
                AND btrim(failure_reason) = failure_reason
            )
            OR (
                status IN ('CANCELLED', 'EXPIRED')
                AND owner_token IS NULL
                AND lease_expires_at IS NULL
                AND execution_started_at IS NULL
                AND completed_at IS NOT NULL
                AND completed_at >= authorized_at
                AND failure_reason IS NOT NULL
                AND char_length(failure_reason) BETWEEN 1 AND 128
                AND btrim(failure_reason) = failure_reason
            )
        )
);

-- Link consumed approvals back to the exact recovery action (single-use DB invariant).
ALTER TABLE recovery_approvals
    ADD CONSTRAINT recovery_approvals_consumed_action_fk
    FOREIGN KEY (consumed_by_action_id)
    REFERENCES recovery_actions (action_id)
    ON DELETE RESTRICT;

-- Single-flight guards: at most one active (AUTHORIZED/EXECUTING) action per target AND per incident.
CREATE UNIQUE INDEX recovery_actions_one_active_per_target_idx
    ON recovery_actions (target_component)
    WHERE status IN ('AUTHORIZED', 'EXECUTING');

CREATE UNIQUE INDEX recovery_actions_one_active_per_incident_idx
    ON recovery_actions (incident_id)
    WHERE status IN ('AUTHORIZED', 'EXECUTING');

-- Expiration sweep index for stale AUTHORIZED records.
CREATE INDEX recovery_actions_authorized_expiry_idx
    ON recovery_actions (authorization_expires_at ASC, action_id ASC)
    WHERE status = 'AUTHORIZED';

CREATE INDEX recovery_actions_incident_auth_idx
    ON recovery_actions (incident_id, authorized_at DESC, action_id DESC);

-- Durable per-service cooldown & rate-limit window guard.
CREATE TABLE recovery_service_guards (
    service           TEXT        PRIMARY KEY,
    cooldown_until    TIMESTAMPTZ,
    window_started_at TIMESTAMPTZ,
    actions_in_window INTEGER     NOT NULL DEFAULT 0,
    last_action_id    TEXT        REFERENCES recovery_actions(action_id) ON DELETE RESTRICT,
    last_action_at    TIMESTAMPTZ,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),

    CONSTRAINT recovery_service_guards_service_chk
        CHECK (char_length(service) BETWEEN 1 AND 128 AND btrim(service) = service),
    CONSTRAINT recovery_service_guards_count_nonneg_chk
        CHECK (actions_in_window >= 0)
);

-- Durable global blast-radius capacity guard.
CREATE TABLE recovery_global_guard (
    guard_key           TEXT        PRIMARY KEY,
    active_blast_radius INTEGER     NOT NULL DEFAULT 0,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),

    CONSTRAINT recovery_global_guard_key_chk
        CHECK (guard_key = 'global'),
    CONSTRAINT recovery_global_guard_radius_nonneg_chk
        CHECK (active_blast_radius >= 0)
);

INSERT INTO recovery_global_guard (guard_key, active_blast_radius)
VALUES ('global', 0)
ON CONFLICT (guard_key) DO NOTHING;
