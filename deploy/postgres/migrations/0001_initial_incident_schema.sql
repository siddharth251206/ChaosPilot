-- ChaosPilot Migration 0001: Initial Incident Schema (Phase 7.2)
--
-- Wrapped in an explicit transaction by deploy/postgres/migrate.sh; do NOT add
-- top-level BEGIN; or COMMIT; statements to this file.
--
-- Corresponds to:
--   contracts/anomaly-event.v1.schema.json (v1.0)
--   contracts/incident.v1.schema.json (v1.0)
--   services/api/internal/incident (ADR-020, ADR-021)
--
-- recovery_actions is intentionally deferred until policy/action semantics are defined.

CREATE TABLE incidents (
    incident_id       TEXT        PRIMARY KEY,
    schema_version    TEXT        NOT NULL DEFAULT '1.0',
    service           TEXT        NOT NULL,
    status            TEXT        NOT NULL,
    opened_at         TIMESTAMPTZ NOT NULL,
    updated_at        TIMESTAMPTZ NOT NULL,
    resolved_at       TIMESTAMPTZ,
    escalated_at      TIMESTAMPTZ,
    escalation_reason TEXT,
    version           INTEGER     NOT NULL DEFAULT 1,

    CONSTRAINT incidents_id_format_chk
        CHECK (incident_id ~ '^inc-[0-9a-zA-Z_-]{8,128}$'),
    CONSTRAINT incidents_schema_version_chk
        CHECK (schema_version = '1.0'),
    CONSTRAINT incidents_service_chk
        CHECK (char_length(service) BETWEEN 1 AND 128 AND btrim(service) = service),
    CONSTRAINT incidents_status_chk
        CHECK (status IN (
            'OPEN',
            'INVESTIGATING',
            'RECOVERY_PENDING',
            'RECOVERING',
            'VERIFYING',
            'RESOLVED',
            'ESCALATED'
        )),
    CONSTRAINT incidents_updated_after_opened_chk
        CHECK (updated_at >= opened_at),
    CONSTRAINT incidents_version_positive_chk
        CHECK (version >= 1),
    CONSTRAINT incidents_lifecycle_fields_chk
        CHECK (
            (
                status = 'RESOLVED'
                AND resolved_at IS NOT NULL
                AND resolved_at >= opened_at
                AND resolved_at <= updated_at
                AND escalated_at IS NULL
                AND escalation_reason IS NULL
            )
            OR (
                status = 'ESCALATED'
                AND escalated_at IS NOT NULL
                AND escalated_at >= opened_at
                AND escalated_at <= updated_at
                AND escalation_reason IS NOT NULL
                AND char_length(escalation_reason) BETWEEN 1 AND 512
                AND btrim(escalation_reason) = escalation_reason
                AND resolved_at IS NULL
            )
            OR (
                status IN ('OPEN', 'INVESTIGATING', 'RECOVERY_PENDING', 'RECOVERING', 'VERIFYING')
                AND resolved_at IS NULL
                AND escalated_at IS NULL
                AND escalation_reason IS NULL
            )
        )
);

-- Single-target MVP invariant: at most one unresolved incident per service.
-- NOTE: ESCALATED is intentionally NOT excluded here; automation is halted and
-- the incident is not proven resolved, so a new automated incident must not
-- silently bypass an open escalation. Manual escalation handling is deferred.
CREATE UNIQUE INDEX incidents_one_unresolved_per_service_idx
    ON incidents (service)
    WHERE status <> 'RESOLVED';

CREATE INDEX incidents_status_opened_at_idx
    ON incidents (status, opened_at DESC);

CREATE INDEX incidents_service_opened_at_idx
    ON incidents (service, opened_at DESC);

-- Tracks individual rule anomaly episodes attached to an incident.
-- Correlation of multiple rules onto one incident represents related symptoms,
-- NOT a confirmed common root cause.
CREATE TABLE incident_anomalies (
    id                BIGSERIAL   PRIMARY KEY,
    incident_id       TEXT        NOT NULL REFERENCES incidents(incident_id) ON DELETE RESTRICT,
    rule_id           TEXT        NOT NULL,
    opening_event_id  TEXT        NOT NULL UNIQUE,
    clearing_event_id TEXT        UNIQUE,
    opened_at         TIMESTAMPTZ NOT NULL,
    cleared_at        TIMESTAMPTZ,

    CONSTRAINT incident_anomalies_rule_id_chk
        CHECK (rule_id IN ('availability', 'http_error_ratio_5xx', 'http_p95_latency')),
    CONSTRAINT incident_anomalies_opening_event_id_chk
        CHECK (opening_event_id ~ '^anom-[0-9a-f]{64}$'),
    CONSTRAINT incident_anomalies_clearing_event_id_chk
        CHECK (clearing_event_id IS NULL OR clearing_event_id ~ '^anom-[0-9a-f]{64}$'),
    CONSTRAINT incident_anomalies_clearing_consistency_chk
        CHECK (
            (clearing_event_id IS NULL AND cleared_at IS NULL)
            OR (
                clearing_event_id IS NOT NULL
                AND cleared_at IS NOT NULL
                AND cleared_at >= opened_at
                AND clearing_event_id <> opening_event_id
            )
        )
);

-- Prevents duplicate concurrently active episodes of the same rule within one
-- incident while allowing repeated sequential episodes after prior clearance.
CREATE UNIQUE INDEX incident_anomalies_one_active_rule_per_incident_idx
    ON incident_anomalies (incident_id, rule_id)
    WHERE cleared_at IS NULL;

CREATE INDEX incident_anomalies_incident_opened_at_idx
    ON incident_anomalies (incident_id, opened_at);

-- Immutable audit timeline storing both anomaly events and lifecycle transitions.
CREATE TABLE incident_events (
    event_id                TEXT        PRIMARY KEY,
    incident_id             TEXT        NOT NULL REFERENCES incidents(incident_id) ON DELETE RESTRICT,
    event_type              TEXT        NOT NULL,
    source_anomaly_event_id TEXT        UNIQUE,
    recorded_at             TIMESTAMPTZ NOT NULL,
    payload                 JSONB       NOT NULL,

    CONSTRAINT incident_events_id_chk
        CHECK (char_length(event_id) BETWEEN 1 AND 128 AND btrim(event_id) = event_id),
    CONSTRAINT incident_events_type_chk
        CHECK (char_length(event_type) BETWEEN 1 AND 64 AND btrim(event_type) = event_type),
    CONSTRAINT incident_events_source_anomaly_id_chk
        CHECK (source_anomaly_event_id IS NULL OR source_anomaly_event_id ~ '^anom-[0-9a-f]{64}$'),
    CONSTRAINT incident_events_payload_object_chk
        CHECK (jsonb_typeof(payload) = 'object')
);

CREATE INDEX incident_events_incident_recorded_at_idx
    ON incident_events (incident_id, recorded_at, event_id);

CREATE INDEX incident_events_type_recorded_at_idx
    ON incident_events (event_type, recorded_at DESC);
