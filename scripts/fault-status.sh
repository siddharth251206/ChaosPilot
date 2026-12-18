#!/usr/bin/env bash
set -euo pipefail

TOXIPROXY_URL="${TOXIPROXY_URL:-http://127.0.0.1:8474}"
PROXY="payment-service"
JSON_OUT=0

usage() {
  cat <<'EOF'
Usage: fault-status.sh [OPTIONS]

Inspect the current Toxiproxy proxy state and active toxics (read-only).

Options:
  --url URL       Toxiproxy management API URL (default: $TOXIPROXY_URL or http://127.0.0.1:8474)
  --proxy NAME    Proxy name (default: payment-service)
  --json          Output raw proxy JSON from Toxiproxy
  -h, --help      Show this help message and exit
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
    --json)
      JSON_OUT=1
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

[[ "$TOXIPROXY_URL" =~ ^https?://[^[:space:]]+$ ]] || { echo "error: invalid --url: $TOXIPROXY_URL" >&2; exit 2; }
[[ "$PROXY" =~ ^[a-zA-Z0-9._-]+$ ]] || { echo "error: invalid --proxy: $PROXY" >&2; exit 2; }

resp_file="$(mktemp)"
trap 'rm -f "$resp_file"' EXIT

http_code="$(curl -sS --max-time 5 -o "$resp_file" -w "%{http_code}" "${TOXIPROXY_URL}/proxies/${PROXY}")" || {
  echo "error: failed to reach Toxiproxy at ${TOXIPROXY_URL}" >&2
  exit 1
}

if [[ "$http_code" -lt 200 || "$http_code" -ge 300 ]]; then
  echo "error: GET /proxies/${PROXY} returned HTTP ${http_code}: $(cat "$resp_file")" >&2
  exit 1
fi

if [[ "$JSON_OUT" -eq 1 ]]; then
  jq '.' "$resp_file"
  exit 0
fi

ts="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
echo "Timestamp:  ${ts}"
echo "Endpoint:   ${TOXIPROXY_URL}"
jq -r '
  "Proxy:      \(.name)",
  "Enabled:    \(.enabled)",
  "Listen:     \(.listen)",
  "Upstream:   \(.upstream)",
  "Toxics:     \((.toxics // []) | length)",
  (
    (.toxics // [])[]
    | (if (.name | startswith("chaospilot-")) then "managed" else "unrelated" end) as $scope
    | "  - \(.name) [\($scope)] type=\(.type) stream=\(.stream) toxicity=\(.toxicity) attrs=\(.attributes | tojson)"
  )
' "$resp_file"
