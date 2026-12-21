# Phase 7.5 — Live Read-Only Incident HTTP API Verification

## Overview

Live verification of ChaosPilot's bounded, read-only incident HTTP APIs (`GET`/`HEAD` on `/api/v1/incidents`, `/api/v1/incidents/{incident_id}`, `/anomalies`, `/events`), additive migration `0002`, and isolated keyset pagination tests against PostgreSQL `17.12`.

- **Date (UTC):** `2026-12-21`
- **Main Experiment 013 incident:** `inc-ceecf6d702b7435874fe2769cdadbaa2` (`order-service`, `OPEN`, `version=4`, `2` cleared episodes, `4` immutable audit events).
- **Migration `0002` applied:** `2026-12-21 06:52:56.660521+00` (`f07ba865563b72991e3d8e7232733b6bd3e3f0743bfbd1f14412e6fb9ad7f892`, matches disk `sha256sum`).
- **Durability vs. Active Reconciliation:** Experiment 013's **historical records** survived stack shutdown/startup intact (`OPEN`, `version=4`, `2` episodes, `4` events). **Live active-anomaly restart reconciliation** (restarting `chaospilot-api` while uncleared episodes are actively breaching) remains **pending** — distinct from Phase 7.4.2's isolated simulated test (`EV-026`).

## Summary of Captures

| Check | Result | Artifact |
|---|---|---|
| Container health (`6/6` running, `postgres` internal `5432/tcp` only) | PASS | [container-status.txt](container-status.txt) |
| Migration `0002` registry, SHA-256 & `19` btree indexes | PASS (checksum matches disk) | [migration-0002-and-indexes.txt](migration-0002-and-indexes.txt) |
| All `4` read endpoints, filters, `limit=1` pagination & negative tests (`22` requests) | PASS (`200`, `400`, `404`, `405` w/ `Allow: GET, HEAD`, SQLi `400`, `HEAD` empty body) | [http-captures.json](http-captures.json) |
| Equal-timestamp audit-event tie-breaker (`limit=1` × 4 pages) | PASS (`a71f053f`, `c75ed54e`, `19f32c39`, `b050edb8`; `0` dupes/skips) | [http-captures.json](http-captures.json) |
| Cross-check vs. `evidence/experiment-013/postgres-records.json` | PASS (exact match incl. ns JSONB timestamps) | [http-captures.json](http-captures.json) |
| Go unit, `-race`, `vet`, `gofmt`, `go build` | PASS (all `10` tested pkgs) | [go-unit-and-race.txt](go-unit-and-race.txt) |
| Isolated `TestLivePostgresPaginationQueries` (temp DB/role dropped after) | PASS | [live-pagination-test.txt](live-pagination-test.txt) |
| Post-verification DB check (Exp 013 unchanged, temp DB/role absent) | PASS | [post-verification-db-check.txt](post-verification-db-check.txt) |

## Remaining Limitations

- Unauthenticated, read-only local MVP APIs bound to `127.0.0.1:8080` (**not** suitable for public exposure).
- Audit `event_id` tie-breaking guarantees deterministic pagination on equal timestamps — **not** transaction commit ordering.
- `GetIncident` returns all `trigger_event_ids` inline (large-aggregate limitation on extreme-churn incidents).
- Live active-anomaly restart reconciliation, mutation APIs, AI investigation, and recovery execution remain pending.

## Reproduction Commands

```bash
curl -sS "http://127.0.0.1:8080/api/v1/incidents?service=order-service&status=OPEN"
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2"
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/anomalies?limit=1"
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/events?limit=1"
curl -i -X POST "http://127.0.0.1:8080/api/v1/incidents"
```
