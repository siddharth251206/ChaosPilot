#!/usr/bin/env bash
# ChaosPilot explicit PostgreSQL migration runner (runs psql inside Compose container).
# - Acquires a session-level PostgreSQL advisory lock so concurrent runners cannot race.
# - Records applied versions and SHA-256 checksums in schema_migrations.
# - Applies each pending migration + schema_migrations INSERT atomically inside BEGIN..COMMIT.
# - Rejects modified checksums on already-applied migrations.
# - Never runs destructive resets or volume deletions.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
COMPOSE_FILE="${DEPLOY_DIR}/compose.yaml"
MIGRATIONS_DIR="${SCRIPT_DIR}/migrations"
TARGET_DB=""
STATUS_ONLY=0
LOCK_ID="72401001"

usage() {
  cat <<'EOF'
Usage: migrate.sh [OPTIONS]

Apply versioned SQL migrations from deploy/postgres/migrations/ using psql inside
the running Docker Compose postgres container (no host psql required).

Options:
  --compose-file PATH   Path to Compose file (default: deploy/compose.yaml)
  --dir PATH            Path to migrations directory (default: deploy/postgres/migrations)
  --database NAME       Target database name (default: container $POSTGRES_DB)
  --status              List applied/pending migrations without applying changes
  -h, --help            Show this help message and exit

Rules:
  - Migration filenames must match NNNN_<name>.sql (e.g. 0001_initial_incident_schema.sql).
  - Do not put top-level BEGIN; / COMMIT; inside migration files (the runner wraps each file).
  - Never edit an already-applied migration; checksum mismatches abort immediately.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --compose-file)
      [[ $# -ge 2 ]] || { echo "error: --compose-file requires a path" >&2; exit 2; }
      COMPOSE_FILE="$2"
      shift 2
      ;;
    --dir)
      [[ $# -ge 2 ]] || { echo "error: --dir requires a path" >&2; exit 2; }
      MIGRATIONS_DIR="$2"
      shift 2
      ;;
    --database)
      [[ $# -ge 2 ]] || { echo "error: --database requires a database name" >&2; exit 2; }
      [[ "$2" =~ ^[a-zA-Z_][a-zA-Z0-9_]*$ ]] || { echo "error: invalid database name '$2'" >&2; exit 2; }
      TARGET_DB="$2"
      shift 2
      ;;
    --status)
      STATUS_ONLY=1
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
[[ -d "$MIGRATIONS_DIR" ]] || { echo "error: migrations directory not found: $MIGRATIONS_DIR" >&2; exit 2; }
command -v sha256sum >/dev/null 2>&1 || { echo "error: sha256sum is required" >&2; exit 1; }
command -v docker >/dev/null 2>&1 || { echo "error: docker is required" >&2; exit 1; }

mapfile -t MIGRATION_FILES < <(
  LC_ALL=C find "$MIGRATIONS_DIR" -maxdepth 1 -type f -name '[0-9][0-9][0-9][0-9]_*.sql' | LC_ALL=C sort
)

if [[ ${#MIGRATION_FILES[@]} -eq 0 ]]; then
  echo "No migration files found in $MIGRATIONS_DIR"
  exit 0
fi

# Validate filenames, unique version prefixes, and absence of stray top-level BEGIN/COMMIT.
declare -A SEEN_VERSIONS=()
for file in "${MIGRATION_FILES[@]}"; do
  base="$(basename "$file")"
  version="${base%%_*}"
  if [[ -n "${SEEN_VERSIONS[$version]:-}" ]]; then
    echo "error: duplicate migration version '$version' ($base and ${SEEN_VERSIONS[$version]})" >&2
    exit 1
  fi
  SEEN_VERSIONS["$version"]="$base"
  if grep -Eqi '^[[:space:]]*(BEGIN|COMMIT)[[:space:]]*;' "$file"; then
    echo "error: migration $base contains top-level BEGIN/COMMIT; runner owns the transaction" >&2
    exit 1
  fi
done

run_psql() {
  docker compose -f "$COMPOSE_FILE" exec -T postgres sh -eu -c '
    db="${1:-$POSTGRES_DB}"
    exec psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$db"
  ' -- "$TARGET_DB"
}

if [[ "$STATUS_ONLY" -eq 1 ]]; then
  APPLIED_ROWS="$(
    run_psql <<'SQL'
\pset tuples_only on
\pset format unaligned
SELECT CASE WHEN to_regclass('public.schema_migrations') IS NOT NULL THEN 'HAS_TABLE' ELSE 'NO_TABLE' END;
SQL
  )"
  if [[ "$APPLIED_ROWS" == "NO_TABLE" ]]; then
    echo "schema_migrations table does not exist yet."
    for file in "${MIGRATION_FILES[@]}"; do
      base="$(basename "$file")"
      echo "PENDING  ${base%%_*}  ${base}"
    done
  else
    MAP_OUTPUT="$(
      run_psql <<'SQL'
\pset tuples_only on
\pset format unaligned
SELECT version || '|' || checksum_sha256 || '|' || applied_at FROM schema_migrations ORDER BY version;
SQL
    )"
    declare -A APPLIED_SUM=()
    declare -A APPLIED_AT=()
    while IFS='|' read -r v c a; do
      [[ -n "$v" ]] || continue
      APPLIED_SUM["$v"]="$c"
      APPLIED_AT["$v"]="$a"
    done <<< "$MAP_OUTPUT"
    for file in "${MIGRATION_FILES[@]}"; do
      base="$(basename "$file")"
      version="${base%%_*}"
      checksum="$(sha256sum "$file" | awk '{print $1}')"
      if [[ -z "${APPLIED_SUM[$version]:-}" ]]; then
        echo "PENDING           ${version}  ${base}"
      elif [[ "${APPLIED_SUM[$version]}" == "$checksum" ]]; then
        echo "APPLIED           ${version}  ${base}  (${APPLIED_AT[$version]})"
      else
        echo "CHECKSUM_MISMATCH ${version}  ${base}"
      fi
    done
  fi
  exit 0
fi

# Build ONE SQL stream executed inside a single psql session holding pg_advisory_lock.
SQL_STREAM="$(mktemp)"
trap 'rm -f "$SQL_STREAM"' EXIT

cat > "$SQL_STREAM" <<EOF
\set ON_ERROR_STOP on
SELECT pg_advisory_lock(${LOCK_ID});

CREATE TABLE IF NOT EXISTS schema_migrations (
    version         TEXT        PRIMARY KEY,
    filename        TEXT        NOT NULL UNIQUE,
    checksum_sha256 TEXT        NOT NULL CHECK (checksum_sha256 ~ '^[0-9a-f]{64}$'),
    applied_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
EOF

for file in "${MIGRATION_FILES[@]}"; do
  base="$(basename "$file")"
  version="${base%%_*}"
  checksum="$(sha256sum "$file" | awk '{print $1}')"

  # Note: psql executes the DO block to validate checksums and skip already-applied files.
  # Each unapplied file is then wrapped atomically in BEGIN ... INSERT ... COMMIT.
  cat >> "$SQL_STREAM" <<EOF

DO \$\$
DECLARE
    existing_checksum TEXT;
    existing_filename TEXT;
BEGIN
    SELECT checksum_sha256, filename
      INTO existing_checksum, existing_filename
      FROM schema_migrations
     WHERE version = '${version}';

    IF FOUND THEN
        IF existing_checksum <> '${checksum}' THEN
            RAISE EXCEPTION 'Migration checksum mismatch for % (%): recorded %, file %',
                '${version}', existing_filename, existing_checksum, '${checksum}';
        END IF;
        PERFORM set_config('chaospilot.apply_migration', '0', false);
        RAISE NOTICE 'SKIP % (%)', '${version}', '${base}';
    ELSE
        PERFORM set_config('chaospilot.apply_migration', '1', false);
        RAISE NOTICE 'APPLY % (%)', '${version}', '${base}';
    END IF;
END
\$\$;

SELECT current_setting('chaospilot.apply_migration', true) = '1' AS should_apply \gset
\if :should_apply
BEGIN;
EOF
  cat "$file" >> "$SQL_STREAM"
  cat >> "$SQL_STREAM" <<EOF

INSERT INTO schema_migrations (version, filename, checksum_sha256)
VALUES ('${version}', '${base}', '${checksum}');
COMMIT;
\endif
EOF
done

echo "SELECT pg_advisory_unlock(${LOCK_ID});" >> "$SQL_STREAM"

run_psql < "$SQL_STREAM"
echo "Migrations up to date (${#MIGRATION_FILES[@]} file(s) checked)."
