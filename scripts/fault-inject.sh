#!/usr/bin/env bash
set -euo pipefail

TOXIPROXY_URL="${TOXIPROXY_URL:-http://127.0.0.1:8474}"
PROXY="payment-service"
MODE=""
LATENCY_MS=""
JITTER_MS="0"
TOXICITY="1.0"
MANAGED_LATENCY_NAME="chaospilot-latency"

usage() {
  cat <<'EOF'
Usage: fault-inject.sh [OPTIONS] <latency|timeout|disconnect> [FAULT_OPTIONS]

Inject a deterministic, developer-controlled fault on a Toxiproxy proxy.
Never stacks incompatible script-managed faults and never deletes unrelated toxics.

Global Options:
  --url URL           Toxiproxy management API URL (default: $TOXIPROXY_URL or http://127.0.0.1:8474)
  --proxy NAME        Proxy name (default: payment-service)
  -h, --help          Show this help message and exit

Modes:
  latency             Add downstream latency toxic (default: 1000 ms, managed name: chaospilot-latency)
  timeout             Same downstream latency toxic with default 3000 ms (> 2000 ms order timeout)
  disconnect          Disable proxy listener (enabled: false) -> connection refused (502 / transport_error)

Fault Options (for latency | timeout):
  --latency-ms N      Integer delay in ms, 1..30000
  --jitter-ms N       Integer jitter in ms, 0..10000 (default: 0)
  --toxicity F        Float in (0.0, 1.0] (default: 1.0)

Examples:
  ./scripts/fault-inject.sh latency --latency-ms 1000
  ./scripts/fault-inject.sh timeout --latency-ms 3000
  ./scripts/fault-inject.sh disconnect
EOF
}

if [[ $# -eq 0 ]]; then
  usage >&2
  exit 2
fi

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
    --latency-ms)
      [[ $# -ge 2 ]] || { echo "error: --latency-ms requires a value" >&2; exit 2; }
      LATENCY_MS="$2"
      shift 2
      ;;
    --jitter-ms)
      [[ $# -ge 2 ]] || { echo "error: --jitter-ms requires a value" >&2; exit 2; }
      JITTER_MS="$2"
      shift 2
      ;;
    --toxicity)
      [[ $# -ge 2 ]] || { echo "error: --toxicity requires a value" >&2; exit 2; }
      TOXICITY="$2"
      shift 2
      ;;
    latency|timeout|disconnect)
      [[ -z "$MODE" ]] || { echo "error: multiple modes specified: $MODE and $1" >&2; exit 2; }
      MODE="$1"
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

[[ -n "$MODE" ]] || { echo "error: missing mode (latency|timeout|disconnect)" >&2; usage >&2; exit 2; }
[[ "$TOXIPROXY_URL" =~ ^https?://[^[:space:]]+$ ]] || { echo "error: invalid --url: $TOXIPROXY_URL" >&2; exit 2; }
[[ "$PROXY" =~ ^[a-zA-Z0-9._-]+$ ]] || { echo "error: invalid --proxy: $PROXY" >&2; exit 2; }

if [[ "$MODE" == "disconnect" ]]; then
  if [[ -n "$LATENCY_MS" || "$JITTER_MS" != "0" || "$TOXICITY" != "1.0" ]]; then
    echo "error: latency/jitter/toxicity options are not valid for mode 'disconnect'" >&2
    exit 2
  fi
else
  if [[ -z "$LATENCY_MS" ]]; then
    if [[ "$MODE" == "latency" ]]; then
      LATENCY_MS="1000"
    else
      LATENCY_MS="3000"
    fi
  fi
  [[ "$LATENCY_MS" =~ ^[0-9]+$ ]] && (( LATENCY_MS >= 1 && LATENCY_MS <= 30000 )) || {
    echo "error: --latency-ms must be an integer between 1 and 30000 (got: $LATENCY_MS)" >&2
    exit 2
  }
  [[ "$JITTER_MS" =~ ^[0-9]+$ ]] && (( JITTER_MS >= 0 && JITTER_MS <= 10000 )) || {
    echo "error: --jitter-ms must be an integer between 0 and 10000 (got: $JITTER_MS)" >&2
    exit 2
  }
  awk -v t="$TOXICITY" 'BEGIN { exit !(t ~ /^[0-9]+(\.[0-9]+)?$/ && t > 0 && t <= 1) }' || {
    echo "error: --toxicity must be a number in (0.0, 1.0] (got: $TOXICITY)" >&2
    exit 2
  }
  if [[ "$MODE" == "timeout" ]] && (( LATENCY_MS <= 2000 )); then
    echo "warning: --latency-ms=${LATENCY_MS} may not exceed Order Service's default 2000 ms timeout" >&2
  fi
fi

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

api_call() {
  local method="$1" path="$2" body="${3:-}"
  local out="${tmp_dir}/resp.json"
  local code
  if [[ -n "$body" ]]; then
    code="$(curl -sS --max-time 5 -X "$method" -H 'Content-Type: application/json' -d "$body" -o "$out" -w "%{http_code}" "${TOXIPROXY_URL}${path}")" || {
      echo "error: failed to reach Toxiproxy at ${TOXIPROXY_URL}${path}" >&2
      exit 1
    }
  else
    code="$(curl -sS --max-time 5 -X "$method" -o "$out" -w "%{http_code}" "${TOXIPROXY_URL}${path}")" || {
      echo "error: failed to reach Toxiproxy at ${TOXIPROXY_URL}${path}" >&2
      exit 1
    }
  fi
  if [[ "$code" -lt 200 || "$code" -ge 300 ]]; then
    echo "error: ${method} ${path} returned HTTP ${code}: $(cat "$out")" >&2
    exit 1
  fi
}

# Inspect current state before mutating
api_call GET "/proxies/${PROXY}"
state_file="${tmp_dir}/state.json"
cp "${tmp_dir}/resp.json" "$state_file"

enabled="$(jq -r '.enabled' "$state_file")"
other_managed="$(jq -r --arg keep "$MANAGED_LATENCY_NAME" '(.toxics // []) | map(select(.name | startswith("chaospilot-")) | select(.name != $keep) | .name) | join(",")' "$state_file")"
has_latency="$(jq -r --arg name "$MANAGED_LATENCY_NAME" '((.toxics // []) | any(.name == $name))' "$state_file")"
unrelated="$(jq -r '(.toxics // []) | map(select(.name | startswith("chaospilot-") | not) | .name) | join(",")' "$state_file")"

if [[ -n "$unrelated" ]]; then
  echo "warning: unrelated non-managed toxics exist on ${PROXY} (will not be modified): ${unrelated}" >&2
fi

ts="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"

if [[ "$MODE" == "disconnect" ]]; then
  if [[ "$has_latency" == "true" || -n "$other_managed" ]]; then
    echo "error: incompatible script-managed toxic(s) active on ${PROXY}; run fault-clear.sh first" >&2
    exit 2
  fi
  if [[ "$enabled" == "false" ]]; then
    echo "${ts} proxy=${PROXY} mode=disconnect state=already_disabled (no-op)"
    exit 0
  fi
  api_call POST "/proxies/${PROXY}" '{"enabled":false}'
  echo "${ts} proxy=${PROXY} mode=disconnect action=disabled"
  exit 0
fi

# mode is latency or timeout
if [[ "$enabled" != "true" ]]; then
  echo "error: proxy ${PROXY} is currently disabled (disconnect fault active); run fault-clear.sh --enable-proxy first" >&2
  exit 2
fi
if [[ -n "$other_managed" ]]; then
  echo "error: incompatible script-managed toxic(s) active on ${PROXY} (${other_managed}); run fault-clear.sh first" >&2
  exit 2
fi

payload="$(jq -n \
  --arg name "$MANAGED_LATENCY_NAME" \
  --argjson latency "$LATENCY_MS" \
  --argjson jitter "$JITTER_MS" \
  --argjson toxicity "$TOXICITY" \
  '{name:$name,type:"latency",stream:"downstream",toxicity:$toxicity,attributes:{latency:$latency,jitter:$jitter}}')"

if [[ "$has_latency" == "true" ]]; then
  update_payload="$(jq -n \
    --argjson latency "$LATENCY_MS" \
    --argjson jitter "$JITTER_MS" \
    --argjson toxicity "$TOXICITY" \
    '{toxicity:$toxicity,attributes:{latency:$latency,jitter:$jitter}}')"
  api_call POST "/proxies/${PROXY}/toxics/${MANAGED_LATENCY_NAME}" "$update_payload"
  echo "${ts} proxy=${PROXY} mode=${MODE} toxic=${MANAGED_LATENCY_NAME} action=updated latency_ms=${LATENCY_MS} jitter_ms=${JITTER_MS} toxicity=${TOXICITY}"
else
  api_call POST "/proxies/${PROXY}/toxics" "$payload"
  echo "${ts} proxy=${PROXY} mode=${MODE} toxic=${MANAGED_LATENCY_NAME} action=created latency_ms=${LATENCY_MS} jitter_ms=${JITTER_MS} toxicity=${TOXICITY}"
fi
