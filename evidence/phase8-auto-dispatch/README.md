# Phase 8.6.1 — Durable Automatic Investigation Dispatch Foundation Verification

## Overview

Isolated PostgreSQL and deterministic unit/`-race` verification of Phase 8.6.1: additive migration [0004_investigation_dispatch_jobs.sql](../../deploy/postgres/migrations/0004_investigation_dispatch_jobs.sql), transactional outbox enqueue inside `CreateIncident` / `AttachAnomaly`, decoupled bounded worker pool (`services/api/internal/dispatcher`), conservative correlated-rule suppression, per-service cooldowns, durable global model-call budget reserving worst-case `max_model_attempts`, and fail-closed `UNCERTAIN` lease reconciliation.

- **Date (UTC):** `2026-12-21`
- **Disabled by default:** `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false`; no live Gemini calls executed; main `chaospilot` DB untouched (`0001/0002/0003`, `3` investigation records preserved).
- **Artifacts:**
  - [migrate-0004.txt](migrate-0004.txt) — `APPLY 0001`–`0004`, idempotent `SKIP 0001`–`0004`, `--status`.
  - [role-audit.txt](role-audit.txt) — `SEL/INS/UPD` on `incident_investigations`, `investigation_dispatch_jobs`, `investigation_dispatch_budget`, `investigation_service_cooldowns`; `incident_events` append-only; `schema_migrations` denied; `0` `PUBLIC` grants.
  - [live-dispatch-tests.txt](live-dispatch-tests.txt) — initial `TestLiveAutoDispatchFoundationSuite` (`0.42s`) covering disabled default / historical episodes never auto-enqueued, concurrent replay dedup (`4`-way → `1` job), rollback leaves `0` extra jobs, correlated suppression (`correlated_recent_job`), queue saturation backpressure (`queue_capacity_exceeded`), cleared anomaly suppression (`anomaly_already_cleared`), service cooldown (`service_cooldown`), expired `DISPATCHING` lease → `UNCERTAIN` with conservative full reservation charge (`consumed_model_attempts=NULL`), late owner rejected, durable budget exhaustion (`budget_exhausted`), and complete `dispatch_*` audit trail.
  - [live-dispatch-tests-review.txt](live-dispatch-tests-review.txt) — review-hardening rerun (`0.30s`) adding startup `VerifyDispatchSchema` verification.
  - [main-db-check.txt](main-db-check.txt) — confirms main DB untouched (`0001/0002/0003`, `3` investigation rows).

## Manual Deployment & Verification Commands (Run Only After Review Approval)

```bash
# 1. Apply additive migration 0004 to the main DB
./deploy/postgres/migrate.sh
./deploy/postgres/migrate.sh --status

# 2. Grant least-privilege permissions on dispatch tables WITHOUT rotating password
./deploy/postgres/provision-app-role.sh --grants-only
./deploy/postgres/provision-app-role.sh --audit

# 3. Verify Go + Python offline suites (zero Gemini quota)
cd services/api && go test -race -count=1 ./... && go build -o /dev/null ./cmd/api
cd ../../agents && .venv/bin/ruff check . && .venv/bin/python -m pytest -v
```
