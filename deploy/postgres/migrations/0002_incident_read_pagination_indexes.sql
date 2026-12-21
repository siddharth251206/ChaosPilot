-- ChaosPilot Migration 0002: Keyset Pagination Indexes for Read-Only Incident APIs (Phase 7.5)
--
-- Purely additive (does not modify 0001_initial_incident_schema.sql or drop existing indexes).
-- Wrapped in an explicit transaction by deploy/postgres/migrate.sh; do NOT add
-- top-level BEGIN; or COMMIT; statements to this file.
--
-- Note: incident_events_incident_recorded_at_idx from migration 0001 already covers
-- (incident_id, recorded_at ASC, event_id ASC) for audit-history pagination.
-- On small MVP tables PostgreSQL may still choose sequential scans; these indexes
-- support deterministic keyset pagination as incident history grows.

CREATE INDEX incidents_opened_at_id_desc_idx
    ON incidents (opened_at DESC, incident_id DESC);

CREATE INDEX incidents_status_opened_at_id_desc_idx
    ON incidents (status, opened_at DESC, incident_id DESC);

CREATE INDEX incidents_service_opened_at_id_desc_idx
    ON incidents (service, opened_at DESC, incident_id DESC);

CREATE INDEX incident_anomalies_incident_opened_at_event_id_idx
    ON incident_anomalies (incident_id, opened_at ASC, opening_event_id ASC);
