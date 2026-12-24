# ChaosPilot API

`services/api` is the initial Go HTTP control-plane service foundation for **ChaosPilot**. It provides structured JSON logging, explicit HTTP server timeouts, liveness/readiness endpoints, and graceful signal-driven shutdown (`SIGINT` / `SIGTERM`) using only the Go standard library.

---

## Endpoints

All responses use `Content-Type: application/json; charset=utf-8`.

| Method | Path | Success Status | Description |
| :--- | :--- | :--- | :--- |
| `GET`, `HEAD` | `/healthz` | `200 OK` | Liveness probe. Returns `{"status":"alive"}` while the process is running (`HEAD` omits body). |
| `GET`, `HEAD` | `/readyz` | `200 OK` / `503 Service Unavailable` | Readiness probe. Returns `{"status":"ready"}` when accepting traffic, or `{"status":"not_ready"}` during shutdown/unready state (`HEAD` omits body). |
| `GET`, `HEAD` | `/` | `200 OK` | Service metadata (`service`, `version`, `status`) (`HEAD` omits body). |
| `GET`, `HEAD` | `/api/v1/incidents` | `200 OK` / `503` | Paginated `IncidentSummary` list (`service`, `status`, `limit` `1..100` [default `20`], `cursor`). |
| `GET`, `HEAD` | `/api/v1/incidents/{incident_id}` | `200 OK` / `404` / `503` | Full `incident.Incident` detail (note: `trigger_event_ids` returned inline). |
| `GET`, `HEAD` | `/api/v1/incidents/{incident_id}/anomalies` | `200 OK` / `404` / `503` | Paginated anomaly episodes (`limit`, `cursor`; `ASC` by `opened_at, opening_event_id`). |
| `GET`, `HEAD` | `/api/v1/incidents/{incident_id}/events` | `200 OK` / `404` / `503` | Paginated sanitized audit events (`limit`, `cursor`; `ASC` by `recorded_at, event_id`). |
| `GET`, `HEAD` | `/api/v1/incidents/{incident_id}/evidence` | `200 OK` / `400` / `404` / `503` | Episode-scoped retrospective diagnostic evidence snapshot (`?opening_event_id=anom-...`; `120s` window ending at opening confirmation, `5s` step, `60s` rate window). |
| `GET`, `HEAD` | `/api/v1/incidents/{incident_id}/reliability` | `200 OK` / `400` / `404` / `503` | Deterministic, read-only per-episode reliability report (`?opening_event_id=anom-...`; `REPEATABLE READ, READ ONLY` snapshot, zero migrations, never fabricates TTD/TTR/MTTD/MTTR). |

> **Security & Consistency Notice:** Incident endpoints are **unauthenticated, read-only local MVP APIs** bound to `127.0.0.1:8080` in `deploy/compose.yaml` and are **not suitable for public deployment**. Unknown/duplicate query params and malformed inputs return `400`; disabled persistence or unavailable storage returns `503`; unexpected errors return sanitized `500`. Audit `event_id` tie-breaking ensures deterministic pagination on equal timestamps — **not** database transaction commit order. `GetIncident` returns all `trigger_event_ids` inline (large-aggregate limitation on extreme-churn incidents).

* Unknown paths return `404 Not Found` with `{"error":"not_found","message":"..."}`.
* Unsupported HTTP methods on known paths return `405 Method Not Allowed` with an `Allow: GET, HEAD` header and `{"error":"method_not_allowed","message":"..."}`.

---

## Configuration

Configuration is loaded from environment variables at startup:

| Variable | Default | Valid Values / Format | Description |
| :--- | :--- | :--- | :--- |
| `CHAOSPILOT_LISTEN_ADDR` | `:8080` | Non-empty host:port | TCP address the HTTP server binds to. |
| `CHAOSPILOT_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` | Minimum `log/slog` JSON log level. |
| `CHAOSPILOT_SHUTDOWN_TIMEOUT` | `10s` | Positive Go duration (e.g. `5s`, `30s`) | Maximum time allowed for graceful shutdown before exiting. |
| `CHAOSPILOT_PROMETHEUS_BASE_URL` | `http://127.0.0.1:9090` | `http`/`https` base URL (no query/fragment) | Prometheus endpoint used by `internal/prometheus` (`http://prometheus:9090` in Compose). Does **not** affect `/readyz`. |
| `CHAOSPILOT_PROMETHEUS_TIMEOUT` | `3s` | Positive Go duration | Per-query outbound timeout for Prometheus instant queries. |
| `CHAOSPILOT_MONITOR_ENABLED` | `false` | `true` / `false` | Enables the periodic monitoring loop (`true` in Compose). |
| `CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED` | `false` | `true` / `false` | Enables PostgreSQL incident persistence & startup reconciliation (requires `CHAOSPILOT_MONITOR_ENABLED=true`). Fails explicitly if DB is unreachable at boot. Does **not** alter `/healthz` or `/readyz` semantics. |
| `CHAOSPILOT_DB_HOST` / `PORT` / `NAME` / `SSLMODE` | `postgres` / `5432` / `chaospilot` / `disable` | Non-empty host/db, port `1..65535` | PostgreSQL connection parameters when persistence is enabled. |
| `CHAOSPILOT_DB_APP_USER` / `CHAOSPILOT_DB_APP_PASSWORD` | *(none)* | Required when enabled; rejects `chaospilot` | Restricted least-privilege application role credentials (bootstrap superuser explicitly rejected). |
| `CHAOSPILOT_DB_MAX_CONNS` / `CONNECT_TIMEOUT` / `QUERY_TIMEOUT` | `5` / `5s` / `5s` | Int `>= 1`, positive durations | Provisional bounded `pgxpool` sizing and timeouts. |
| `CHAOSPILOT_MONITOR_MAX_PENDING_BATCH` | `64` | Int `>= 1` | Bounded FIFO pending-transition batch retained across transient DB outages. |

---

## Running Locally

From `services/api/`:

```bash
go run ./cmd/api
```

With custom environment variables:

```bash
CHAOSPILOT_LISTEN_ADDR="127.0.0.1:8080" \
CHAOSPILOT_LOG_LEVEL="debug" \
CHAOSPILOT_SHUTDOWN_TIMEOUT="15s" \
go run ./cmd/api
```

Press `Ctrl+C` (`SIGINT`) or send `SIGTERM` to trigger graceful shutdown.

---

## Running Tests & Static Checks

From `services/api/`:

```bash
gofmt -l .
go vet ./...
go test -v ./...
go test -race ./...
```

---

## Example `curl` Requests

```bash
# Service info
curl -i http://localhost:8080/

# Liveness check
curl -i http://localhost:8080/healthz

# Readiness check
curl -i http://localhost:8080/readyz

# Unknown route (404 JSON)
curl -i http://localhost:8080/unknown

# Unsupported method (405 JSON)
curl -i -X POST http://localhost:8080/healthz

# Read-only incident APIs (after applying migration 0002 and rebuilding chaospilot-api)
curl -sS "http://127.0.0.1:8080/api/v1/incidents?limit=20"
curl -sS "http://127.0.0.1:8080/api/v1/incidents?service=order-service&status=OPEN"
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2"
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/anomalies?limit=20"
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/events?limit=20"

# Diagnostic evidence snapshot (after rebuilding chaospilot-api for Phase 8.1)
# Experiment 013 timeout episode:
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/evidence?opening_event_id=anom-c75ed54ecbdec1c887252da0d199705413dbbd8fdc06e4d618d4e7184283bec6"
# Experiment 014 latency-only episode:
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/evidence?opening_event_id=anom-5b1daa16cc40427e342ee95525e620edac264a5df1475ac34d084637e4d80e83"
```

---

## Opt-In Live Prometheus Client Verification

```bash
cd services/api
CHAOSPILOT_RUN_LIVE_PROMETHEUS_TESTS=1 go test -v ./internal/prometheus -run TestLivePrometheusQueries
```

## Opt-In Live Telemetry Collector Verification

```bash
# Optionally generate recent healthy traffic first from repo root:
./scripts/generate-traffic.sh --count 30 --interval 0.5

cd services/api
CHAOSPILOT_RUN_LIVE_TELEMETRY_TESTS=1 go test -v ./internal/telemetry -run TestLiveTelemetrySnapshot
```

## Internal Packages (Milestone 2 Progress)

- `internal/prometheus` — stdlib-only read-only instant-query and bounded matrix range-query (`QueryRange`) client (`ADR-015`, `ADR-026`).
- `internal/telemetry` — deterministic snapshot collector with explicit validity states (`ADR-016`).
- `internal/detection` — pure, stateless rule evaluator (`ADR-017`) and in-memory stateful anomaly detector with hysteresis & transition events (`ADR-018`).
- `internal/monitoring` — opt-in (`CHAOSPILOT_MONITOR_ENABLED=true`) non-overlapping periodic loop with raw-source freshness validation & structured transition logging (`ADR-019`; enabled in `deploy/compose.yaml`, no DB/incidents/remediation yet).
- `internal/incident` — versioned v1.0 anomaly event adapter (deterministic SHA-256 `event_id`) and pure deterministic incident lifecycle state machine (`ADR-020`; matches `contracts/*.v1.schema.json`).
- `internal/storage/postgres` — bounded `pgx/v5` (`v5.13.0`) connection pool and transactional `IncidentRepository` with DB-level concurrent idempotency, payload-conflict detection, optimistic concurrency, and keyset-paginated read queries (`ADR-022`, `ADR-025`).
- `internal/coordinator` — deterministic application-layer incident coordinator implementing same-service symptom correlation, global replay detection, bounded race retries, and `ESCALATED` blocking (`ADR-023`).
- `internal/evidence` — episode-scoped retrospective diagnostic evidence collector combining cutoff-filtered incident events, static topology, and bounded predefined Prometheus range queries (`ADR-026`).
- `internal/investigation` — pure deterministic durable investigation domain model, canonical `logical_scope_key` (`lsk-<64 hex>`), execution config digest, `VerifyFrozenContextDigest`, untrusted Python result validator (`ValidateFrozenResult`), `7×7` transition matrix, and honest nullable telemetry validation (`ADR-030`, `ADR-031`).
- `internal/investigatorclient` — narrow, bounded, zero-retry HTTP client to Python `/prepare` and `/execute-frozen` (`ADR-031`).
- `internal/investigator` — two-stage frozen-context orchestrator (`prepare → freeze → verify → reserve/claim → execute-frozen outside DB tx → validate → finalize`) wired to manual durable HTTP endpoints (`POST`/`GET`/`HEAD /api/v1/incidents/{incident_id}/investigations`, `GET`/`HEAD /api/v1/incidents/{incident_id}/investigations/{investigation_id}`, disabled by default via `CHAOSPILOT_INVESTIGATOR_ENABLED=false`; unauthenticated loopback MVP, `ADR-031`).
- `internal/dispatcher` — decoupled bounded worker pool consuming durable PostgreSQL transactional outbox jobs (`0004_investigation_dispatch_jobs.sql`, disabled by default via `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false`) with correlation suppression, per-service cooldowns, worst-case global model-call budget reservation, eligibility rechecks, and fail-closed `UNCERTAIN` lease reconciliation (`ADR-032`).
- `internal/policy` — pure, zero-I/O deterministic recovery policy evaluator (`policy-v1.0`, recovery disabled by default, fail-closed `ALLOW` / `DENY` / `REQUIRE_APPROVAL`, diagnostic vs. executable action separation, fresh telemetry & approval expiry checks, `IsExecutionAuthorization: false`; `ADR-033`). No actuator or Docker/shell execution exists.
- `internal/recovery` & `internal/storage/postgres/recovery.go` — durable transactional recovery authorization domain, fail-closed `CapabilityRegistry` (`NoopCapabilityRegistry` default returning `false`), additive migration `0005_recovery_authorizations.sql`, canonical 6-table `FOR UPDATE` lock ordering, authoritative DB `proposal_payload` check, append-only `recovery_policy_decisions`, single-use `recovery_approvals`, single-flight `recovery_actions`, durable cooldown/rate/blast-radius guards, and `ExpireAuthorizedActions` (`ADR-034`).
- `internal/actuator`, `internal/executor` & `internal/storage/postgres/recovery_exec.go` — bounded recovery executor (fenced claim → external execution outside DB tx → DB-clock fenced finalize, zero blind retries, `ReconcileExpiredRecoveryLeases`) and opt-in controlled Toxiproxy lab actuator (`remove_managed_latency_toxic`, disabled by default, fixed destination, allowlisted `payment-service`, read-before-write + single `DELETE` + read-after-write, preserves unrelated toxics; `ADR-035`). Additive migration `0006_recovery_execution_and_lab_action.sql`.
- `internal/verifier`, `internal/storage/postgres/recovery_verify.go`, `internal/server/recovery.go` & `cmd/api/recovery.go` — durable post-action verification (`0007_recovery_verifications.sql`, clean `60s` post-action rolling window, append-only observations, legitimate `VERIFYING -> RESOLVED / ESCALATED` lifecycle progression) and disabled-by-default runtime endpoints (`GET`/`HEAD` read-only recovery/verification status + `POST /api/v1/incidents/{incident_id}/lab-recoveries` protected by constant-time `X-ChaosPilot-Operator-Token`; `ADR-036`). See [deploy/experiment-017-runbook.md](../../deploy/experiment-017-runbook.md).
- `internal/reliability`, `internal/storage/postgres/reliability.go` & `internal/server/reliability.go` — deterministic, read-only per-episode reliability report (`GET`/`HEAD /api/v1/incidents/{incident_id}/reliability?opening_event_id=anom-...`, `REPEATABLE READ, READ ONLY` snapshot, `LEFT JOIN` dispatch linkage, bounded `100` items/collection with per-collection `truncation` flags, `null` causal resolution attribution without persisted ID linkage, nullable RFC 3339 `fault_injected_at`, zero new migrations; `ADR-038`).
