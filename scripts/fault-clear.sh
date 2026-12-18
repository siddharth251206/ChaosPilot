#!/usr/bin/env bash
set -euo pipefail

TOXIPROXY_URL="${TOXIPROXY_URL:-http://127.0.0.1:8474}"
PROXY="payment-service"
CLEAR_TOXICS=1
ENABLE_PROXY=0
SAW_ONLY_TOXICS=0
SAW_ONLY_ENABLE=0
SAW_ENABLE_PROXY=0

usage() {
  cat <<'EOF'
Usage: fault-clear.sh [OPTIONS]

Idempotently clear script-managed toxics (chaospilot-*) on a Toxiproxy proxy.
By default, does NOT change the proxy's enabled state so a manually disabled
proxy is never re-enabled unintentionally. Does NOT delete unrelated toxics.

Options:
  --url URL        Toxiproxy management API URL (default: $TOXIPROXY_URL or http://127.0.0.1:8474)
  --proxy NAME     Proxy name (default: payment-service)
  --enable-proxy   Remove chaospilot-* toxics AND explicitly re-enable the proxy
  --only-enable    Re-enable a disabled proxy ONLY (do not remove toxics)
  --only-toxics    Remove chaospilot-* toxics ONLY (default behavior; kept for compatibility)
  -h, --help       Show this help message and exit
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --url)
      [[ $# -ge 2 ]] || { echo "error: --url requires a value" >&2; exit 2; }
      TOXIPROXY_URL="${2%/}"
      shift 2
      ;;
    --proxy)
      [[ $# -ge 2 ]] || { echo "error: --proxy requires a value" >&2; exit 2; }
      PROXY="$2"
      shift 2
      ;;
    --enable-proxy)
      SAW_ENABLE_PROXY=1
      CLEAR_TOXICS=1
      ENABLE_PROXY=1
      shift
      ;;
    --only-toxics)
      SAW_ONLY_TOXICS=1
      CLEAR_TOXICS=1
      ENABLE_PROXY=0
      shift
      ;;
    --only-enable)
      SAW_ONLY_ENABLE=1
      CLEAR_TOXICS=0
      ENABLE_PROXY=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if (( SAW_ONLY_TOXICS + SAW_ONLY_ENABLE + SAW_ENABLE_PROXY > 1 )); then
  echo "error: --only-toxics, --only-enable, and --enable-proxy are mutually exclusive" >&2
  exit 2
fi
[[ "$TOXIPROXY_URL" =~ ^https?://[^[:space:]]+$ ]] || { echo "error: invalid --url: $TOXIPROXY_URL" >&2; exit 2; }
[[ "$PROXY" =~ ^[a-zA-Z0-9._-]+$ ]] || { echo "error: invalid --proxy: $PROXY" >&2; exit 2; }

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

api_call() {
  local method="$1" path="$2" body="${3:-}"
  local out="${tmp_dir}/resp.json"
  local code
  if [[ -n "$body" ]]; then
    code="$(curl -sS --max-time 5 -X "$method" -H 'Content-Type: application/json' -d "$body" -o "$out" -w "%{http_code}" "${TOXIPROXY_URL}${path}")" || {
      echo "error: failed to reach Toxiproxy at ${TOXIPROXY_URL}${path}" >&2
      return 1
    }
  else
    code="$(curl -sS --max-time 5 -X "$method" -o "$out" -w "%{http_code}" "${TOXIPROXY_URL}${path}")" || {
      echo "error: failed to reach Toxiproxy at ${TOXIPROXY_URL}${path}" >&2
      return 1
    }
  fi
  if [[ "$code" -lt 200 || "$code" -ge 300 ]]; then
    echo "error: ${method} ${path} returned HTTP ${code}: $(cat "$out")" >&2
    return 1
  fi
  return 0
}

api_call GET "/proxies/${PROXY}" || exit 1
state_file="${tmp_dir}/state.json"
cp "${tmp_dir}/resp.json" "$state_file"

ts="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
changed=0
failures=0

if [[ "$CLEAR_TOXICS" -eq 1 ]]; then
  mapfile -t managed < <(jq -r '(.toxics // [])[] | select(.name | startswith("chaospilot-")) | .name' "$state_file")
  for name in "${managed[@]}"; do
    [[ -n "$name" ]] || continue
    if api_call DELETE "/proxies/${PROXY}/toxics/${name}"; then
      echo "${ts} proxy=${PROXY} toxic=${name} action=removed"
      changed=1
    else
      echo "${ts} proxy=${PROXY} toxic=${name} action=remove_failed" >&2
      failures=$(( failures + 1 ))
    fi
  done
  unrelated="$(jq -r '(.toxics // []) | map(select(.name | startswith("chaospilot-") | not) | .name) | join(",")' "$state_file")"
  if [[ -n "$unrelated" ]]; then
    echo "${ts} proxy=${PROXY} note=preserved_unrelated_toxics names=${unrelated}"
  fi
fi

enabled="$(jq -r '.enabled' "$state_file")"
if [[ "$ENABLE_PROXY" -eq 1 ]]; then
  if [[ "$enabled" == "false" ]]; then
    if api_call POST "/proxies/${PROXY}" '{"enabled":true}'; then
      echo "${ts} proxy=${PROXY} action=enabled"
      changed=1
    else
      echo "${ts} proxy=${PROXY} action=enable_failed" >&2
      failures=$(( failures + 1 ))
    fi
  fi
fi

# Verify resulting proxy state after any attempted mutation
if [[ "$changed" -eq 1 || "$failures" -gt 0 ]]; then
  if api_call GET "/proxies/${PROXY}"; then
    verify_file="${tmp_dir}/verify.json"
    cp "${tmp_dir}/resp.json" "$verify_file"
    v_enabled="$(jq -r '.enabled' "$verify_file")"
    v_managed="$(jq -r '(.toxics // []) | map(select(.name | startswith("chaospilot-")) | .name) | join(",")' "$verify_file")"
    echo "${ts} proxy=${PROXY} verified enabled=${v_enabled} remaining_managed_toxics=${v_managed:-none}"
    if [[ "$CLEAR_TOXICS" -eq 1 && -n "$v_managed" ]]; then
      echo "error: verification failed: managed toxic(s) still present: ${v_managed}" >&2
      failures=$(( failures + 1 ))
    fi
    if [[ "$ENABLE_PROXY" -eq 1 && "$v_enabled" != "true" ]]; then
      echo "error: verification failed: proxy ${PROXY} is still disabled" >&2
      failures=$(( failures + 1 ))
    fi
    enabled="$v_enabled"
  else
    echo "error: failed to verify final state for proxy ${PROXY}" >&2
    failures=$(( failures + 1 ))
  fi
fi

if (( failures > 0 )); then
  echo "${ts} proxy=${PROXY} status=partial_or_failed failures=${failures}" >&2
  exit 1
fi

if [[ "$changed" -eq 0 ]]; then
  echo "${ts} proxy=${PROXY} action=none (already clean)"
fi

if [[ "$ENABLE_PROXY" -eq 0 && "$enabled" == "false" ]]; then
  echo "${ts} proxy=${PROXY} note=proxy_remains_disabled hint=\"run ./scripts/fault-clear.sh --proxy ${PROXY} --enable-proxy to re-enable\""
fi
