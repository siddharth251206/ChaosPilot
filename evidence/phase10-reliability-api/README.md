# Phase 10.3.1 — Live Reliability API Verification Archive

Archived verbatim from developer-captured live responses in `$HOME/chaospilot-evidence/phase10-reliability-api/` on `2026-12-24` (`ADR-038`, `EV-049`).

## Archived Artifacts

* [experiment-019-report.json](experiment-019-report.json) — `GET /api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/reliability?opening_event_id=anom-9bd837d2899ccb6ac1ec8cd98e069a9c9f74c9c51304ea151b1da357eb52ee9a` (`4055` bytes, `generated_at: 2026-12-24T17:26:24.903247Z`).
* [experiment-020-report.json](experiment-020-report.json) — `GET /api/v1/incidents/inc-1c47777e2157a96e820af25331f040dc/reliability?opening_event_id=anom-cefd44f7040c0bc9f2720112fa623246c47a44fc1501859f608ac31cd6c8ca15` (`3301` bytes, `generated_at: 2026-12-24T17:26:31.764205Z`).

## Verified Results (`2026-12-24`)

* **Schema validation:** Both live reports passed Draft 2020-12 validation against `contracts/reliability-report.v1.schema.json`.
* **Source cross-checks:** Both matched live read-only PostgreSQL rows and archived historical evidence (`evidence/experiment-019/postgres-audit.json`, `evidence/experiment-020/postgres-after.json`).
  * Exp 019: `RESOLVED` / `v23`, `dispatch_mode: "manual"`, `model_workflow_duration_ms: 3639.925`, `total_tokens: 23285`, `execution_duration_ms: 19.847`, `verification: VERIFIED_RECOVERED` (`15` obs, `3` consecutive healthy), `verification.incident_resolved_at: null` (`causal_resolution_linkage_not_persisted`), `external_ground_truth.fault_injected_at.value: null`.
  * Exp 020: `OPEN` / `v4`, `dispatch_mode: "automatic"`, `model_workflow_duration_ms: 5963.847`, `queue_wait_ms: 936.823`, `total_dispatch_ms: 7121.532`, `reserved_model_attempts: 2`, `consumed_model_attempts: 1`, `recoveries: []`, `external_ground_truth.fault_injected_at.value: null`.
* **Live HTTP contract checks (`127.0.0.1:8080`):**
  * Valid `GET` → `200 OK` (`application/json; charset=utf-8`).
  * Valid `HEAD` → `200 OK` (`Content-Length: 4055`, empty body).
  * `POST` → `405 Method Not Allowed` (`Allow: GET, HEAD`).
  * Missing `opening_event_id`, invalid `opening_event_id`, unknown query param `extra=1` → `400 invalid_request`.
  * Unknown episode / unknown incident → `404 not_found`.
* **Safety & database invariants:**
  * Dispatch budget: `6 | 0 | 5` (`max | reserved | consumed`).
  * `recovery_actions`: `1`, `recovery_verifications`: `1`, `active_anomalies`: `0`.
  * `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false`, `CHAOSPILOT_RECOVERY_ENABLED=false`, `CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED=false`.
  * Toxiproxy `payment-service`: `enabled: true`, `toxics: []`.
