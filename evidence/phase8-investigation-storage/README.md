# Phase 8.5.1 — Durable Investigation Storage Verification

## Overview

Isolated PostgreSQL verification of additive migration [0003_incident_investigations.sql](../../deploy/postgres/migrations/0003_incident_investigations.sql), least-privilege role grants (`provision-app-role.sh`), and the transactional Go repository (`services/api/internal/storage/postgres/investigations.go`). Executed against a throwaway database (`chaospilot_it_phase851`) and restricted role (`chaospilot_app_it851`), both dropped automatically on exit. The main `chaospilot` database was **not** modified.

- **Date (UTC):** `2026-12-21`
- **Artifacts:**
  - [migrate-0003.txt](migrate-0003.txt) — initial apply (`0001`–`0003`), idempotent rerun (`SKIP 0001`–`0003`), and `--status`.
  - [role-audit.txt](role-audit.txt) — effective privilege audit (`incident_investigations` `SEL/INS/UPD` only; `incident_events` append-only; `schema_migrations` denied; `0` `PUBLIC` grants).
  - [live-integration-tests.txt](live-integration-tests.txt) — `TestLivePostgresIncidentRepositorySuite` (`0.13s`), `TestLivePostgresInvestigationsSuite` (`0.14s`, incl. `ErrLeaseExpired` rejection before `ReconcileExpiredLeases`), `TestLivePostgresPaginationQueries` (`0.16s`); earlier pre-hardening run reported `0.21s` / `0.15s` / `0.14s`.
  - [rollback-and-main-check.txt](rollback-and-main-check.txt) — atomic rollback (`rev99_rows=0`) and main DB untouched (`0001`/`0002`, `inc-ceecf6d702b7435874fe2769cdadbaa2|OPEN|6`).

## Manual Verification Commands

```bash
# Apply migration 0003 to main DB ONLY after developer approval:
./deploy/postgres/migrate.sh
./deploy/postgres/migrate.sh --status

# Re-run provisioning to grant SELECT/INSERT/UPDATE on incident_investigations and audit:
./deploy/postgres/provision-app-role.sh --audit
```
