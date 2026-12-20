# ChaosPilot PostgreSQL Migrations & Verification (`deploy/postgres/`)

PostgreSQL (`postgres:17.12-alpine3.24`) stores ChaosPilot's incident lifecycle state and immutable audit timeline. It runs strictly on the internal Compose network (no published host port by default) with persistent named volume `postgres-data:/var/lib/postgresql/data`.

> **Credential & Role Separation:** Copy `deploy/.env.example` to `deploy/.env` (gitignored) and replace `POSTGRES_PASSWORD` before starting PostgreSQL. Never commit `deploy/.env` or print credentials in logs/evidence. The bootstrap `POSTGRES_USER` (`chaospilot`) is a PostgreSQL **superuser** reserved for initialization and `migrate.sh` DDL runs only; Phase 7.3 must create a restricted least-privilege Go application role (`NOSUPERUSER`, DML-only, no writes to `schema_migrations`).

## Migration Files

- [migrations/0001_initial_incident_schema.sql](migrations/0001_initial_incident_schema.sql):
  - `incidents` — lifecycle state, `schema_version`, `version >= 1`, conditional `RESOLVED`/`ESCALATED` invariants, partial unique index `incidents_one_unresolved_per_service_idx` (`WHERE status <> 'RESOLVED'`).
  - `incident_anomalies` — rule episodes linked to `incidents`, unique `opening_event_id`/`clearing_event_id`, partial unique index preventing concurrent active duplicate episodes of the same rule while permitting repeated sequential episodes.
  - `incident_events` — immutable JSONB audit timeline (`source_anomaly_event_id` nullable & unique when non-null) storing both anomaly events and lifecycle transitions.
  - `recovery_actions` is **deferred** until policy/action semantics are defined.

> **Escalation semantics:** Because `incidents_one_unresolved_per_service_idx` excludes only `RESOLVED`, an `ESCALATED` incident continues blocking new automated incidents for that service (automation halted, not proven resolved). Manual escalation resolution/reopen handling is deferred.

## Migration Runner (`migrate.sh`)

- Uses `psql -v ON_ERROR_STOP=1` inside the running `postgres` Compose container (no host `psql` required).
- Holds session-level `pg_advisory_lock(72401001)` across the entire run so concurrent runners cannot race.
- Wraps each pending migration + its `schema_migrations` insert inside a single `BEGIN ... COMMIT` transaction (failure rolls back cleanly and stops execution).
- Verifies SHA-256 checksums of already-applied migrations and aborts on mismatch.
- Never runs destructive resets or volume deletions.
- Do **not** include top-level `BEGIN;` or `COMMIT;` statements inside migration files.

## Developer Commands

```bash
# 1. Create untracked local credentials file (once)
cp deploy/.env.example deploy/.env
# Edit deploy/.env and set a local POSTGRES_PASSWORD

# 2. Start PostgreSQL without restarting existing workload/monitoring containers
docker compose -f deploy/compose.yaml up -d postgres
docker compose -f deploy/compose.yaml ps postgres

# 3. Check migration status and apply migrations to main DB
./deploy/postgres/migrate.sh --status
./deploy/postgres/migrate.sh
./deploy/postgres/migrate.sh   # idempotent rerun (skips 0001)

# 4. Inspect schema
docker compose -f deploy/compose.yaml exec -T postgres \
  sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "\dt" -c "SELECT version, filename, applied_at FROM schema_migrations ORDER BY version;"'
```

## Isolated Database Verification (Non-Destructive)

```bash
# Create a dedicated throwaway database (never run verify-isolated.sql on 'chaospilot')
docker compose -f deploy/compose.yaml exec -T postgres \
  sh -c 'psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -c "CREATE DATABASE chaospilot_verify;"'

# Apply migrations (and rerun for idempotency) against chaospilot_verify
./deploy/postgres/migrate.sh --database chaospilot_verify
./deploy/postgres/migrate.sh --database chaospilot_verify

# Run constraint/FK/uniqueness/rollback assertions (verify-isolated.sql ends with ROLLBACK)
docker compose -f deploy/compose.yaml exec -T postgres \
  sh -c 'psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d chaospilot_verify' \
  < deploy/postgres/verify-isolated.sql

# Optional: verify migration failure rollback with a temporary broken SQL file in a temp dir
TMP_MIG="$(mktemp -d)"
cp deploy/postgres/migrations/0001_initial_incident_schema.sql "$TMP_MIG/"
printf 'CREATE TABLE should_rollback(id INT);\nSELECT 1/0;\n' > "$TMP_MIG/0002_bad_test.sql"
./deploy/postgres/migrate.sh --database chaospilot_verify --dir "$TMP_MIG" || true
# Confirm 0002 is absent from schema_migrations and should_rollback does not exist:
docker compose -f deploy/compose.yaml exec -T postgres \
  sh -c 'psql -U "$POSTGRES_USER" -d chaospilot_verify -c "SELECT version FROM schema_migrations;" -c "\dt"'
rm -rf "$TMP_MIG"
```

## Least-Privilege Application Role (`provision-app-role.sh`)

Run **after** migrations have created the tables. Never prints or commits passwords:

```bash
# Provision or rotate password (load CHAOSPILOT_DB_APP_PASSWORD from untracked deploy/.env)
set -a && source deploy/.env && set +a
./deploy/postgres/provision-app-role.sh --database chaospilot_verify

# Audit effective privileges (including inherited PUBLIC grants)
./deploy/postgres/provision-app-role.sh --database chaospilot_verify --audit
```

## Internal-Network Go Integration Tests (No Published DB Port)

Use an untracked `0600` `--env-file` and discrete `CHAOSPILOT_TEST_PG*` variables so passwords are never placed on process `argv` and special characters (`@`, `:`, `/`, `?`, `#`, `%`, `&`) are safely encoded by `postgres.BuildDSN`:

```bash
# 1. Compile static Linux test binary
(cd services/api && CGO_ENABLED=0 GOOS=linux go test -c -o /tmp/chaospilot-pg.test ./internal/storage/postgres)

# 2. Write untracked mode-0600 env file (never commit; delete after test)
TEST_ENV="$(mktemp)"
chmod 600 "$TEST_ENV"
{
  printf 'CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS=1\n'
  printf 'CHAOSPILOT_TEST_PGHOST=postgres\n'
  printf 'CHAOSPILOT_TEST_PGPORT=5432\n'
  printf 'CHAOSPILOT_TEST_PGDATABASE=chaospilot_verify\n'
  printf 'CHAOSPILOT_TEST_PGUSER=%s\n' "$CHAOSPILOT_DB_APP_USER"
  printf 'CHAOSPILOT_TEST_PGPASSWORD=%s\n' "$CHAOSPILOT_DB_APP_PASSWORD"
  printf 'CHAOSPILOT_TEST_PGSSLMODE=disable\n'
} > "$TEST_ENV"

# 3. Run inside Compose network chaospilot_default (no published DB port)
docker run --rm --network chaospilot_default \
  --env-file "$TEST_ENV" \
  -v /tmp/chaospilot-pg.test:/pg.test:ro \
  --entrypoint /pg.test \
  postgres:17.12-alpine3.24 -test.v -test.run TestLivePostgresIncidentRepositorySuite

rm -f "$TEST_ENV" /tmp/chaospilot-pg.test
```

## Enabling Live Incident Persistence on `chaospilot-api` (Manual Developer Steps)

1. Provision the restricted least-privilege role on the main `chaospilot` database (ensure `CHAOSPILOT_DB_APP_USER` and `CHAOSPILOT_DB_APP_PASSWORD` are set in untracked `deploy/.env` — **never** use `chaospilot`):

```bash
set -a && source deploy/.env && set +a
./deploy/postgres/provision-app-role.sh --database chaospilot
./deploy/postgres/provision-app-role.sh --database chaospilot --audit
```

2. Add `CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED=true` to `deploy/.env`.
3. Rebuild and recreate **only** `chaospilot-api` (does not restart `postgres`, `prometheus`, `toxiproxy`, or workload containers):

```bash
docker compose -f deploy/compose.yaml up -d --build --no-deps chaospilot-api
docker logs --tail 40 chaospilot-chaospilot-api-1
```

4. Inspect persisted incident records safely (no credentials printed):

```bash
docker compose -f deploy/compose.yaml exec -T postgres sh -eu -c '
  psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
    -c "SELECT incident_id, service, status, version, opened_at, updated_at FROM incidents ORDER BY opened_at DESC;" \
    -c "SELECT incident_id, rule_id, opening_event_id, clearing_event_id, opened_at, cleared_at FROM incident_anomalies ORDER BY opened_at DESC;" \
    -c "SELECT event_id, incident_id, event_type, recorded_at FROM incident_events ORDER BY recorded_at DESC LIMIT 20;"
'
```
