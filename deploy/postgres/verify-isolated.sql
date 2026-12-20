-- ChaosPilot Isolated Schema Verification Script (Phase 7.2)
--
-- MUST be executed against a dedicated throwaway database (e.g. chaospilot_verify),
-- NEVER against the main 'chaospilot' database.
-- All test rows are inserted inside a transaction ending with ROLLBACK so even on a
-- dedicated test database no fixture rows persist after verification.

\set ON_ERROR_STOP on

DO $$
BEGIN
    IF current_database() = 'chaospilot' THEN
        RAISE EXCEPTION 'Refusing to run verification fixtures against main database "chaospilot". Use a dedicated test database such as "chaospilot_verify".';
    END IF;
END
$$;

BEGIN;

-- 1. Helper assertion procedure: expect a SQL statement to fail with a specific SQLSTATE.
CREATE FUNCTION pg_temp.assert_fails(label TEXT, sql_stmt TEXT, expected_sqlstate TEXT) RETURNS VOID AS $$
BEGIN
    BEGIN
        EXECUTE sql_stmt;
    EXCEPTION WHEN OTHERS THEN
        IF SQLSTATE = expected_sqlstate THEN
            RAISE NOTICE 'PASS [%] rejected as expected (SQLSTATE %)', label, SQLSTATE;
            RETURN;
        END IF;
        RAISE EXCEPTION 'FAIL [%] expected SQLSTATE %, got %: %', label, expected_sqlstate, SQLSTATE, SQLERRM;
    END;
    RAISE EXCEPTION 'FAIL [%] unexpectedly succeeded: %', label, sql_stmt;
END
$$ LANGUAGE plpgsql;

-- 2. Valid OPEN incident & invalid lifecycle field checks.
INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, version)
VALUES ('inc-verify-0001', 'order-service', 'OPEN', '2026-12-20T17:26:47Z', '2026-12-20T17:26:47Z', 1);

SELECT pg_temp.assert_fails(
    'invalid status rejected',
    $$INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, version)
      VALUES ('inc-verify-bad1', 'payment-service', 'BOGUS', '2026-12-20T17:26:47Z', '2026-12-20T17:26:47Z', 1)$$,
    '23514'
);

SELECT pg_temp.assert_fails(
    'RESOLVED without resolved_at rejected',
    $$INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, version)
      VALUES ('inc-verify-bad2', 'payment-service', 'RESOLVED', '2026-12-20T17:26:47Z', '2026-12-20T17:26:47Z', 1)$$,
    '23514'
);

SELECT pg_temp.assert_fails(
    'ESCALATED without escalation_reason rejected',
    $$INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, escalated_at, version)
      VALUES ('inc-verify-bad3', 'payment-service', 'ESCALATED', '2026-12-20T17:26:47Z', '2026-12-20T17:26:48Z', '2026-12-20T17:26:48Z', 1)$$,
    '23514'
);

-- 3. Two unresolved incidents for the same service must be rejected.
SELECT pg_temp.assert_fails(
    'second unresolved incident for same service rejected',
    $$INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, version)
      VALUES ('inc-verify-0002', 'order-service', 'INVESTIGATING', '2026-12-20T17:26:50Z', '2026-12-20T17:26:50Z', 1)$$,
    '23505'
);

-- 4. ESCALATED still blocks a second unresolved incident for that service.
INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, escalated_at, escalation_reason, version)
VALUES ('inc-verify-esc1', 'payment-service', 'ESCALATED', '2026-12-20T17:26:47Z', '2026-12-20T17:26:48Z', '2026-12-20T17:26:48Z', 'policy denied', 2);

SELECT pg_temp.assert_fails(
    'ESCALATED incident still blocks new incident for same service',
    $$INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, version)
      VALUES ('inc-verify-esc2', 'payment-service', 'OPEN', '2026-12-20T17:27:00Z', '2026-12-20T17:27:00Z', 1)$$,
    '23505'
);

-- 5. Multiple rule episodes belonging to one incident + active duplicate rejection.
INSERT INTO incident_anomalies (incident_id, rule_id, opening_event_id, opened_at)
VALUES (
    'inc-verify-0001',
    'http_p95_latency',
    'anom-' || repeat('a', 64),
    '2026-12-20T17:26:47Z'
);

SELECT pg_temp.assert_fails(
    'foreign key rejects unknown incident_id',
    $$INSERT INTO incident_anomalies (incident_id, rule_id, opening_event_id, opened_at)
      VALUES ('inc-verify-missing', 'http_p95_latency', 'anom-' || repeat('b', 64), '2026-12-20T17:26:47Z')$$,
    '23503'
);

SELECT pg_temp.assert_fails(
    'duplicate active episode for same rule in same incident rejected',
    $$INSERT INTO incident_anomalies (incident_id, rule_id, opening_event_id, opened_at)
      VALUES ('inc-verify-0001', 'http_p95_latency', 'anom-' || repeat('c', 64), '2026-12-20T17:26:50Z')$$,
    '23505'
);

-- Different rule on same incident allowed (Exp 011 style).
INSERT INTO incident_anomalies (incident_id, rule_id, opening_event_id, opened_at)
VALUES (
    'inc-verify-0001',
    'http_error_ratio_5xx',
    'anom-' || repeat('d', 64),
    '2026-12-20T17:26:52Z'
);

-- Repeated sequential episode of the same rule allowed after prior episode cleared.
UPDATE incident_anomalies
   SET clearing_event_id = 'anom-' || repeat('e', 64),
       cleared_at = '2026-12-20T17:29:02Z'
 WHERE opening_event_id = 'anom-' || repeat('a', 64);

INSERT INTO incident_anomalies (incident_id, rule_id, opening_event_id, opened_at)
VALUES (
    'inc-verify-0001',
    'http_p95_latency',
    'anom-' || repeat('f', 64),
    '2026-12-20T17:30:00Z'
);

-- 6. incident_events uniqueness on source_anomaly_event_id and JSON object check.
INSERT INTO incident_events (event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload)
VALUES (
    'anom-' || repeat('a', 64),
    'inc-verify-0001',
    'anomaly_opened',
    'anom-' || repeat('a', 64),
    '2026-12-20T17:26:47Z',
    '{"schema_version":"1.0","rule_id":"http_p95_latency"}'::jsonb
);

SELECT pg_temp.assert_fails(
    'duplicate source_anomaly_event_id rejected',
    $$INSERT INTO incident_events (event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload)
      VALUES ('evt-dup-1', 'inc-verify-0001', 'anomaly_opened', 'anom-' || repeat('a', 64), '2026-12-20T17:26:48Z', '{}'::jsonb)$$,
    '23505'
);

-- 7. Multiple historical incidents allowed after verified RESOLVED.
UPDATE incidents
   SET status = 'RESOLVED',
       updated_at = '2026-12-20T17:35:00Z',
       resolved_at = '2026-12-20T17:35:00Z',
       version = 6
 WHERE incident_id = 'inc-verify-0001';

INSERT INTO incidents (incident_id, service, status, opened_at, updated_at, version)
VALUES ('inc-verify-0003', 'order-service', 'OPEN', '2026-12-20T17:40:00Z', '2026-12-20T17:40:00Z', 1);

-- 8. Non-object JSONB payload rejected.
SELECT pg_temp.assert_fails(
    'non-object JSONB payload rejected',
    $$INSERT INTO incident_events (event_id, incident_id, event_type, recorded_at, payload)
      VALUES ('evt-arr-1', 'inc-verify-0003', 'lifecycle_transition', '2026-12-20T17:40:00Z', '[]'::jsonb)$$,
    '23514'
);

DO $$
BEGIN
    RAISE NOTICE 'ALL PHASE 7.2 ISOLATED SCHEMA ASSERTIONS PASSED (rolling back test rows)';
END
$$;
ROLLBACK;
