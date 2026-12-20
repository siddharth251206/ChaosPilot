# Phase 7.2 — Live PostgreSQL Verification & Migration Safety Evidence

## Overview

Independent live verification of PostgreSQL (`postgres:17.12-alpine3.24`), the initial ChaosPilot incident schema (`0001_initial_incident_schema.sql`), isolated constraint assertions (`verify-isolated.sql`), transactional failure rollback, SHA-256 checksum enforcement, and advisory-lock concurrency serialization.

- **Date (UTC):** `2026-12-20`
- **Container:** `chaospilot-postgres-1` (`postgres:17.12-alpine3.24`, `Up ... (healthy)`, internal `5432/tcp` only — no host port published).
- **Server version:** `PostgreSQL 17.12 on x86_64-pc-linux-musl, compiled by gcc (Alpine 15.2.0) 15.2.0, 64-bit`.
- **Main DB `0001` applied:** `2026-12-20 18:23:05.724874+00` (checksum `40154032b9914d9c29a9a67ecb5ed10e80c2767f5f7fa1389a6f888f382dd0a8`).
- **Preserved databases:** `chaospilot`, `chaospilot_verify` (`0` rows in `incidents`, `incident_anomalies`, `incident_events`; `1` row in `schema_migrations` in both). Temporary test databases (`chaospilot_migtest_phase72`, `chaospilot_conctest_phase72`) were dropped after verification.

## Verification Summary

| Check | Result | Artifact |
|---|---|---|
| Container health & internal-only port | PASS (`healthy`, `5432/tcp` only) | [container-status.txt](container-status.txt) |
| Schema, tables, indexes, constraints & registry | PASS (`4` tables, `0001` recorded) | [schema-main.txt](schema-main.txt) |
| Leftover fixture-row check (`chaospilot` & `chaospilot_verify`) | PASS (`0` rows in all 3 domain tables) | [row-counts.txt](row-counts.txt) |
| `--status` & idempotent rerun on `chaospilot_verify` | PASS (`APPLIED 0001`, `SKIP 0001`) | [migrate-status.txt](migrate-status.txt), [migrate-idempotent-rerun.txt](migrate-idempotent-rerun.txt) |
| All 9 negative assertions + `ROLLBACK` (`verify-isolated.sql`) | PASS (exact SQLSTATEs `23514`, `23505`, `23503`) | [verify-isolated-output.txt](verify-isolated-output.txt) |
| Failed migration rollback (`0002` `CREATE TABLE` + `1/0`) | PASS (`EXIT_CODE=3`; table & `0002` absent) | [migration-rollback-test.txt](migration-rollback-test.txt) |
| Tampered applied migration checksum check | PASS (`EXIT_CODE=3`; checksum unchanged) | [migration-checksum-test.txt](migration-checksum-test.txt) |
| Concurrent runners (`pg_advisory_lock(72401001)` + `pg_sleep(1.5)`) | PASS (`RC1=0`, `RC2=0`; `SKIP 0001/0002`; `2` rows) | [migration-concurrency-test.txt](migration-concurrency-test.txt) |
| Bootstrap vs future app-role privilege audit | Documented (see below) | [roles-and-databases.txt](roles-and-databases.txt) |

*Note on concurrency timestamps:* In `migration-concurrency-test.txt`, `0002`'s `applied_at` (`18:33:21.693489+00`) reflects PostgreSQL's `now()` (transaction start timestamp) prior to `pg_sleep(1.5)`; total wall-clock execution (`18:33:21.031Z → 18:33:23.270Z`, `2.239 s`) reflects Runner 2 blocking on the advisory lock until Runner 1 committed.

## Role Privilege Review (Bootstrap vs. Future Go Application Role)

[roles-and-databases.txt](roles-and-databases.txt) confirms that `chaospilot` (created automatically by the official image via `POSTGRES_USER`) holds full bootstrap privileges: `Superuser, Create role, Create DB, Replication, Bypass RLS`.

- **Bootstrap / migration role (`chaospilot`):** Reserved strictly for container initialization, database creation, and explicit `migrate.sh` DDL runs (`CREATE TABLE`/`INDEX`, `schema_migrations` writes).
- **Future Go application role (Phase 7.3 — not created yet):** Must connect as a dedicated least-privilege role (`LOGIN`, `NOSUPERUSER`, `NOCREATEDB`, `NOCREATEROLE`, `NOREPLICATION`, `NOBYPASSRLS`) granted `USAGE` on schema `public`, DML-only (`SELECT`, `INSERT`, `UPDATE`, no `DELETE` or DDL) on `incidents`/`incident_anomalies`/`incident_events`, `USAGE, SELECT` on `incident_anomalies_id_seq`, and **no write access** to `schema_migrations`.

## Remaining Limitations

- Go control-plane (`chaospilot-api`) is not connected to PostgreSQL yet (no `pgx`/`database/sql` driver).
- `recovery_actions` table is intentionally deferred until policy/action semantics are defined.
- `ESCALATED` remains unresolved in `incidents_one_unresolved_per_service_idx`; manual escalation resolution/reopen handling is deferred.
- Concurrent migration test used `2` runners and one slow fixture on a local Compose instance — not a multi-host HA benchmark.

## Artifact Inventory

- [container-status.txt](container-status.txt)
- [schema-main.txt](schema-main.txt)
- [roles-and-databases.txt](roles-and-databases.txt)
- [row-counts.txt](row-counts.txt)
- [migrate-status.txt](migrate-status.txt)
- [migrate-idempotent-rerun.txt](migrate-idempotent-rerun.txt)
- [verify-isolated-output.txt](verify-isolated-output.txt)
- [migration-rollback-test.txt](migration-rollback-test.txt)
- [migration-checksum-test.txt](migration-checksum-test.txt)
- [migration-concurrency-test.txt](migration-concurrency-test.txt)
