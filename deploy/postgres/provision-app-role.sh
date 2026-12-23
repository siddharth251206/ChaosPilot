#!/usr/bin/env bash
# ChaosPilot least-privilege PostgreSQL application role provisioning.
# - Safe for repeated execution and password rotation.
# - Never prints or logs APP_DB_PASSWORD.
# - Grants DML-only privileges on incident tables; incident_events is append-only (SELECT, INSERT).
# - Grants ZERO privileges on schema_migrations and ZERO DDL/DELETE/TRUNCATE privileges.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
COMPOSE_FILE="${DEPLOY_DIR}/compose.yaml"
TARGET_DB=""
APP_USER="${CHAOSPILOT_DB_APP_USER:-chaospilot_app}"
AUDIT_ONLY=0
GRANTS_ONLY=0

usage() {
  cat <<'EOF'
Usage: provision-app-role.sh [OPTIONS]

Create or update (including password rotation) the restricted least-privilege
PostgreSQL application role for ChaosPilot using the bootstrap role inside the
Compose postgres container.

Options:
  --compose-file PATH   Path to Compose file (default: deploy/compose.yaml)
  --database NAME       Target database name (default: container $POSTGRES_DB)
  --app-user NAME       Application role name (default: $CHAOSPILOT_DB_APP_USER or chaospilot_app)
  --grants-only         Update least-privilege grants on an EXISTING role without rotating its password
  --audit               Inspect effective privileges without mutating roles or grants
  -h, --help            Show this help message and exit

Environment:
  CHAOSPILOT_DB_APP_PASSWORD   Required when creating/rotating password (not used with --grants-only or --audit)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --compose-file)
      [[ $# -ge 2 ]] || { echo "error: --compose-file requires a path" >&2; exit 2; }
      COMPOSE_FILE="$2"
      shift 2
      ;;
    --database)
      [[ $# -ge 2 ]] || { echo "error: --database requires a name" >&2; exit 2; }
      [[ "$2" =~ ^[a-zA-Z_][a-zA-Z0-9_]*$ ]] || { echo "error: invalid database name '$2'" >&2; exit 2; }
      TARGET_DB="$2"
      shift 2
      ;;
    --app-user)
      [[ $# -ge 2 ]] || { echo "error: --app-user requires a name" >&2; exit 2; }
      [[ "$2" =~ ^[a-zA-Z_][a-zA-Z0-9_]*$ ]] || { echo "error: invalid role name '$2'" >&2; exit 2; }
      APP_USER="$2"
      shift 2
      ;;
    --grants-only)
      GRANTS_ONLY=1
      shift
      ;;
    --audit)
      AUDIT_ONLY=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown option '$1'" >&2
      usage >&2
      exit 2
      ;;
  esac
done

[[ -f "$COMPOSE_FILE" ]] || { echo "error: compose file not found: $COMPOSE_FILE" >&2; exit 2; }
command -v docker >/dev/null 2>&1 || { echo "error: docker is required" >&2; exit 1; }

run_audit() {
  docker compose -f "$COMPOSE_FILE" exec -T -e "AUDIT_ROLE=$APP_USER" postgres sh -eu -c '
    db="${1:-$POSTGRES_DB}"
    exec psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$db" -v role="$AUDIT_ROLE" -v db="$db"
  ' -- "$TARGET_DB" <<'SQL'
SELECT rolname, rolsuper, rolinherit, rolcreaterole, rolcreatedb, rolcanlogin, rolreplication, rolbypassrls
  FROM pg_roles
 WHERE rolname = :'role';

SELECT :'db' AS database,
       has_database_privilege(:'role', :'db', 'CONNECT') AS can_connect,
       has_database_privilege(:'role', :'db', 'CREATE') AS db_create,
       has_schema_privilege(:'role', 'public', 'USAGE') AS schema_usage,
       has_schema_privilege(:'role', 'public', 'CREATE') AS schema_create;

SELECT t.tbl,
       has_table_privilege(:'role', 'public.' || t.tbl, 'SELECT')   AS sel,
       has_table_privilege(:'role', 'public.' || t.tbl, 'INSERT')   AS ins,
       has_table_privilege(:'role', 'public.' || t.tbl, 'UPDATE')   AS upd,
       has_table_privilege(:'role', 'public.' || t.tbl, 'DELETE')   AS del,
       has_table_privilege(:'role', 'public.' || t.tbl, 'TRUNCATE') AS trunc
  FROM (VALUES ('incidents'), ('incident_anomalies'), ('incident_events'), ('incident_investigations'), ('investigation_dispatch_jobs'), ('investigation_dispatch_budget'), ('investigation_service_cooldowns'), ('recovery_policy_decisions'), ('recovery_approvals'), ('recovery_actions'), ('recovery_service_guards'), ('recovery_global_guard'), ('recovery_verifications'), ('recovery_verification_observations'), ('schema_migrations')) AS t(tbl)
 WHERE to_regclass('public.' || t.tbl) IS NOT NULL
 ORDER BY t.tbl;

SELECT has_sequence_privilege(:'role', 'public.incident_anomalies_id_seq', 'USAGE') AS seq_usage,
       has_sequence_privilege(:'role', 'public.incident_anomalies_id_seq', 'SELECT') AS seq_select,
       has_sequence_privilege(:'role', 'public.incident_anomalies_id_seq', 'UPDATE') AS seq_update
 WHERE to_regclass('public.incident_anomalies_id_seq') IS NOT NULL;

SELECT grantee, privilege_type, table_name
  FROM information_schema.role_table_grants
 WHERE grantee = 'PUBLIC' AND table_schema = 'public'
 ORDER BY table_name, privilege_type;
SQL
}

if [[ "$AUDIT_ONLY" -eq 1 && "$GRANTS_ONLY" -eq 1 ]]; then
  echo "error: --audit and --grants-only are mutually exclusive" >&2
  exit 2
fi

if [[ "$AUDIT_ONLY" -eq 1 ]]; then
  run_audit
  exit 0
fi

# Prevent accidentally downgrading/modifying the bootstrap superuser.
BOOTSTRAP_USER="$(docker compose -f "$COMPOSE_FILE" exec -T postgres sh -eu -c 'printf "%s" "$POSTGRES_USER"')"
if [[ "$APP_USER" == "$BOOTSTRAP_USER" ]]; then
  echo "error: --app-user must differ from bootstrap role '$BOOTSTRAP_USER'" >&2
  exit 2
fi

if [[ "$GRANTS_ONLY" -eq 1 ]]; then
  docker compose -f "$COMPOSE_FILE" exec -T \
    -e "APP_ROLE=$APP_USER" \
    postgres sh -eu -c '
      db="${1:-$POSTGRES_DB}"
      exec psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$db" -v db="$db"
    ' -- "$TARGET_DB" <<'SQL'
\getenv app_role APP_ROLE

SELECT CASE
    WHEN EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'app_role')
    THEN format('ALTER ROLE %I WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', :'app_role')
    ELSE format('DO $e$ BEGIN RAISE EXCEPTION ''role %% does not exist; omit --grants-only to create it'', %L; END $e$', :'app_role')
END \gexec

SELECT format('REVOKE ALL ON DATABASE %I FROM PUBLIC', :'db') \gexec
SELECT format('GRANT CONNECT ON DATABASE %I TO %I', :'db', :'app_role') \gexec
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
SELECT format('GRANT USAGE ON SCHEMA public TO %I', :'app_role') \gexec

SELECT format('REVOKE ALL ON TABLE incidents, incident_anomalies, incident_events, schema_migrations FROM PUBLIC, %I', :'app_role') \gexec
SELECT format('GRANT SELECT, INSERT, UPDATE ON TABLE incidents TO %I', :'app_role') \gexec
SELECT format('GRANT SELECT, INSERT, UPDATE ON TABLE incident_anomalies TO %I', :'app_role') \gexec
SELECT CASE WHEN to_regclass('public.incident_investigations') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE incident_investigations FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE incident_investigations TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
-- Dispatch queue/budget/cooldown tables (additive migration 0004; no DELETE/TRUNCATE/DDL).
SELECT CASE WHEN to_regclass('public.investigation_dispatch_jobs') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE investigation_dispatch_jobs, investigation_dispatch_budget, investigation_service_cooldowns FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE investigation_dispatch_jobs, investigation_dispatch_budget, investigation_service_cooldowns TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
-- Recovery authorization tables (additive migration 0005).
-- recovery_policy_decisions is append-only (SELECT, INSERT only; no UPDATE/DELETE/TRUNCATE).
SELECT CASE WHEN to_regclass('public.recovery_policy_decisions') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_policy_decisions FROM PUBLIC, %I; GRANT SELECT, INSERT ON TABLE recovery_policy_decisions TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
SELECT CASE WHEN to_regclass('public.recovery_actions') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_approvals, recovery_actions, recovery_service_guards, recovery_global_guard FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE recovery_approvals, recovery_actions, recovery_service_guards, recovery_global_guard TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
-- Recovery verification tables (additive migration 0007; observations are append-only).
SELECT CASE WHEN to_regclass('public.recovery_verifications') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_verifications FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE recovery_verifications TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
SELECT CASE WHEN to_regclass('public.recovery_verification_observations') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_verification_observations FROM PUBLIC, %I; GRANT SELECT, INSERT ON TABLE recovery_verification_observations TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
SELECT format('GRANT SELECT, INSERT ON TABLE incident_events TO %I', :'app_role') \gexec
SELECT format('GRANT USAGE, SELECT ON SEQUENCE incident_anomalies_id_seq TO %I', :'app_role') \gexec
SQL

  echo "Updated least-privilege grants for existing role '${APP_USER}' (password unchanged)."
  exit 0
fi

APP_PW="${CHAOSPILOT_DB_APP_PASSWORD:-}"
if [[ -z "$APP_PW" ]]; then
  echo "error: CHAOSPILOT_DB_APP_PASSWORD must be set in environment (never passed on CLI)" >&2
  exit 2
fi
if [[ ${#APP_PW} -lt 12 ]]; then
  echo "error: CHAOSPILOT_DB_APP_PASSWORD must be at least 12 characters" >&2
  exit 2
fi

# Pass password via exec env (off argv and off stdout/stderr); escape inside Postgres with format(%I/%L).
docker compose -f "$COMPOSE_FILE" exec -T \
  -e "APP_ROLE=$APP_USER" \
  -e "APP_PW=$APP_PW" \
  postgres sh -eu -c '
    db="${1:-$POSTGRES_DB}"
    exec psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$db" -v db="$db"
  ' -- "$TARGET_DB" <<'SQL'
\getenv app_role APP_ROLE
\getenv app_pw APP_PW

SELECT CASE
    WHEN EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'app_role')
    THEN format('ALTER ROLE %I WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', :'app_role', :'app_pw')
    ELSE format('CREATE ROLE %I WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', :'app_role', :'app_pw')
END \gexec

-- Ensure role cannot rely on PUBLIC grants.
SELECT format('REVOKE ALL ON DATABASE %I FROM PUBLIC', :'db') \gexec
SELECT format('GRANT CONNECT ON DATABASE %I TO %I', :'db', :'app_role') \gexec
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
SELECT format('GRANT USAGE ON SCHEMA public TO %I', :'app_role') \gexec

-- Revoke broad defaults on all ChaosPilot tables, then apply explicit least-privilege grants.
SELECT format('REVOKE ALL ON TABLE incidents, incident_anomalies, incident_events, schema_migrations FROM PUBLIC, %I', :'app_role') \gexec
SELECT format('GRANT SELECT, INSERT, UPDATE ON TABLE incidents TO %I', :'app_role') \gexec
SELECT format('GRANT SELECT, INSERT, UPDATE ON TABLE incident_anomalies TO %I', :'app_role') \gexec
-- incident_investigations stores durable investigation revisions & telemetry (no DELETE/TRUNCATE/DDL).
SELECT CASE WHEN to_regclass('public.incident_investigations') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE incident_investigations FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE incident_investigations TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
-- Dispatch queue/budget/cooldown tables (additive migration 0004; no DELETE/TRUNCATE/DDL).
SELECT CASE WHEN to_regclass('public.investigation_dispatch_jobs') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE investigation_dispatch_jobs, investigation_dispatch_budget, investigation_service_cooldowns FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE investigation_dispatch_jobs, investigation_dispatch_budget, investigation_service_cooldowns TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
-- Recovery authorization tables (additive migration 0005).
-- recovery_policy_decisions is append-only (SELECT, INSERT only; no UPDATE/DELETE/TRUNCATE).
SELECT CASE WHEN to_regclass('public.recovery_policy_decisions') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_policy_decisions FROM PUBLIC, %I; GRANT SELECT, INSERT ON TABLE recovery_policy_decisions TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
SELECT CASE WHEN to_regclass('public.recovery_actions') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_approvals, recovery_actions, recovery_service_guards, recovery_global_guard FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE recovery_approvals, recovery_actions, recovery_service_guards, recovery_global_guard TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
-- Recovery verification tables (additive migration 0007; observations are append-only).
SELECT CASE WHEN to_regclass('public.recovery_verifications') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_verifications FROM PUBLIC, %I; GRANT SELECT, INSERT, UPDATE ON TABLE recovery_verifications TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
SELECT CASE WHEN to_regclass('public.recovery_verification_observations') IS NOT NULL
    THEN format('REVOKE ALL ON TABLE recovery_verification_observations FROM PUBLIC, %I; GRANT SELECT, INSERT ON TABLE recovery_verification_observations TO %I', :'app_role', :'app_role')
    ELSE 'SELECT 1'
END \gexec
-- incident_events is append-only for the application role (no UPDATE/DELETE/TRUNCATE).
SELECT format('GRANT SELECT, INSERT ON TABLE incident_events TO %I', :'app_role') \gexec
-- Sequence privilege for incident_anomalies.id BIGSERIAL inserts.
SELECT format('GRANT USAGE, SELECT ON SEQUENCE incident_anomalies_id_seq TO %I', :'app_role') \gexec
SQL

echo "Provisioned least-privilege role '${APP_USER}' (password not printed)."
