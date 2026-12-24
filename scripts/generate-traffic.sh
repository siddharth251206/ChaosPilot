#!/usr/bin/env bash
set -euo pipefail

ORDER_URL="${ORDER_URL:-http://127.0.0.1:8081/orders}"
COUNT=""
DURATION=""
INTERVAL="0.5"
TIMEOUT="5"
AMOUNT_CENTS="2500"
CURRENCY="USD"
CUSTOMER_PREFIX="cust-load"
ITEM_ID="sku-keyboard"
QUIET=0

usage() {
  cat <<'EOF'
Usage: generate-traffic.sh [OPTIONS]

Single-concurrency closed-loop traffic generator for Order Service.
Defaults to finite execution (20 requests). Never retries failed payments.

Options:
  --url URL            Target orders endpoint (default: $ORDER_URL or http://127.0.0.1:8081/orders)
  --count N            Finite request count (default: 20 if --duration not given)
  --duration SEC       Run for at most SEC seconds (mutually exclusive with --count)
  --interval SEC       Sleep interval between requests in seconds (default: 0.5, >= 0)
  --timeout SEC        Per-request curl timeout in seconds (default: 5, > 0)
  --amount-cents N     Order amount in minor currency units (default: 2500)
  --currency CODE      Three uppercase ASCII letters (default: USD)
  --customer-id PREFIX Customer ID prefix (default: cust-load)
  --item-id ID         Item SKU (default: sku-keyboard)
  --quiet              Suppress per-request lines (print summary only)
  -h, --help           Show this help message and exit

Limitations:
  Sequential single-concurrency closed-loop model: request pacing slows down when
  downstream latency increases. Do not use results as maximum capacity benchmarks.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --url) [[ $# -ge 2 ]] || { echo "error: --url requires a value" >&2; exit 2; }; ORDER_URL="$2"; shift 2 ;;
    --count) [[ $# -ge 2 ]] || { echo "error: --count requires a value" >&2; exit 2; }; COUNT="$2"; shift 2 ;;
    --duration) [[ $# -ge 2 ]] || { echo "error: --duration requires a value" >&2; exit 2; }; DURATION="$2"; shift 2 ;;
    --interval) [[ $# -ge 2 ]] || { echo "error: --interval requires a value" >&2; exit 2; }; INTERVAL="$2"; shift 2 ;;
    --timeout) [[ $# -ge 2 ]] || { echo "error: --timeout requires a value" >&2; exit 2; }; TIMEOUT="$2"; shift 2 ;;
    --amount-cents) [[ $# -ge 2 ]] || { echo "error: --amount-cents requires a value" >&2; exit 2; }; AMOUNT_CENTS="$2"; shift 2 ;;
    --currency) [[ $# -ge 2 ]] || { echo "error: --currency requires a value" >&2; exit 2; }; CURRENCY="$2"; shift 2 ;;
    --customer-id) [[ $# -ge 2 ]] || { echo "error: --customer-id requires a value" >&2; exit 2; }; CUSTOMER_PREFIX="$2"; shift 2 ;;
    --item-id) [[ $# -ge 2 ]] || { echo "error: --item-id ID requires a value" >&2; exit 2; }; ITEM_ID="$2"; shift 2 ;;
    --quiet) QUIET=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "error: unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ "$ORDER_URL" =~ ^https?://[^[:space:]]+$ ]] || { echo "error: invalid --url: $ORDER_URL" >&2; exit 2; }
if [[ -n "$COUNT" && -n "$DURATION" ]]; then
  echo "error: --count and --duration are mutually exclusive" >&2
  exit 2
fi
if [[ -z "$COUNT" && -z "$DURATION" ]]; then
  COUNT="20"
fi
if [[ -n "$COUNT" ]]; then
  [[ "$COUNT" =~ ^[0-9]+$ ]] && (( COUNT >= 1 && COUNT <= 100000 )) || {
    echo "error: --count must be an integer between 1 and 100000" >&2
    exit 2
  }
fi
if [[ -n "$DURATION" ]]; then
  [[ "$DURATION" =~ ^[0-9]+$ ]] && (( DURATION >= 1 && DURATION <= 86400 )) || {
    echo "error: --duration must be an integer between 1 and 86400 seconds" >&2
    exit 2
  }
fi
awk -v v="$INTERVAL" 'BEGIN { exit !(v ~ /^[0-9]+(\.[0-9]+)?$/ && v >= 0 && v <= 60) }' || {
  echo "error: --interval must be a number in [0, 60]" >&2
  exit 2
}
awk -v v="$TIMEOUT" 'BEGIN { exit !(v ~ /^[0-9]+(\.[0-9]+)?$/ && v > 0 && v <= 60) }' || {
  echo "error: --timeout must be a number in (0, 60]" >&2
  exit 2
}
[[ "$AMOUNT_CENTS" =~ ^[0-9]+$ ]] && (( AMOUNT_CENTS >= 1 )) || {
  echo "error: --amount-cents must be a positive integer" >&2
  exit 2
}
[[ "$CURRENCY" =~ ^[A-Z]{3}$ ]] || {
  echo "error: --currency must be three uppercase ASCII letters" >&2
  exit 2
}
[[ -n "$CUSTOMER_PREFIX" && -n "$ITEM_ID" ]] || {
  echo "error: --customer-id and --item-id must be non-empty" >&2
  exit 2
}

start_ns="$(date +%s%N)"
deadline_s=""
if [[ -n "$DURATION" ]]; then
  deadline_s=$(( $(date +%s) + DURATION ))
fi

total=0
c_2xx=0
c_402=0
c_4xx_other=0
c_5xx=0
c_transport=0
sum_ms=0
min_ms=""
max_ms=""
run_tag="$(date -u +%Y%m%dT%H%M%SZ)-$$"
resp_file="$(mktemp)"
stop_requested=0
sleep_pid=""
on_term() {
  stop_requested=1
  if [[ -n "$sleep_pid" ]]; then
    kill "$sleep_pid" 2>/dev/null || true
  fi
}
trap 'on_term' TERM INT
trap 'rm -f "$resp_file"' EXIT

while true; do
  if (( stop_requested )); then
    break
  fi
  if [[ -n "$COUNT" ]] && (( total >= COUNT )); then
    break
  fi
  if [[ -n "$deadline_s" ]] && (( $(date +%s) >= deadline_s )); then
    break
  fi

  total=$(( total + 1 ))
  req_id="cp-${run_tag}-${total}"
  ts="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
  payload="$(jq -nc \
    --arg cust "${CUSTOMER_PREFIX}-${total}" \
    --arg item "$ITEM_ID" \
    --argjson amt "$AMOUNT_CENTS" \
    --arg cur "$CURRENCY" \
    '{customer_id:$cust,item_id:$item,quantity:1,amount_cents:$amt,currency:$cur}')"

  set +e
  result="$(curl -sS --max-time "$TIMEOUT" \
    -X POST "$ORDER_URL" \
    -H 'Content-Type: application/json' \
    -H "X-Request-ID: ${req_id}" \
    -d "$payload" \
    -o "$resp_file" \
    -w "%{http_code} %{time_total}")"
  curl_rc=$?
  set -e

  if (( stop_requested )) && [[ "$curl_rc" -ne 0 ]]; then
    # Interrupted in-flight request by SIGTERM/SIGINT; do not record as a fake transport error.
    total=$(( total - 1 ))
    break
  fi

  read -r http_code time_total <<< "${result:-000 0}"
  lat_ms="$(awk -v t="${time_total:-0}" 'BEGIN { printf "%.2f", t * 1000 }')"

  if [[ "$curl_rc" -ne 0 ]]; then
    c_transport=$(( c_transport + 1 ))
    outcome="transport_error(curl_rc=${curl_rc})"
  else
    sum_ms="$(awk -v s="$sum_ms" -v l="$lat_ms" 'BEGIN { printf "%.2f", s + l }')"
    if [[ -z "$min_ms" ]] || awk -v a="$lat_ms" -v b="$min_ms" 'BEGIN { exit !(a < b) }'; then min_ms="$lat_ms"; fi
    if [[ -z "$max_ms" ]] || awk -v a="$lat_ms" -v b="$max_ms" 'BEGIN { exit !(a > b) }'; then max_ms="$lat_ms"; fi

    if [[ "$http_code" -ge 200 && "$http_code" -lt 300 ]]; then
      c_2xx=$(( c_2xx + 1 ))
      outcome="http_${http_code}"
    elif [[ "$http_code" -eq 402 ]]; then
      c_402=$(( c_402 + 1 ))
      outcome="http_402"
    elif [[ "$http_code" -ge 400 && "$http_code" -lt 500 ]]; then
      c_4xx_other=$(( c_4xx_other + 1 ))
      outcome="http_${http_code}"
    elif [[ "$http_code" -ge 500 && "$http_code" -lt 600 ]]; then
      c_5xx=$(( c_5xx + 1 ))
      outcome="http_${http_code}"
    else
      c_transport=$(( c_transport + 1 ))
      outcome="unexpected_http_${http_code}"
    fi
  fi

  if [[ "$QUIET" -eq 0 ]]; then
    printf "%s seq=%d req_id=%s status=%s outcome=%s latency_ms=%s\n" "$ts" "$total" "$req_id" "$http_code" "$outcome" "$lat_ms"
  fi

  # Sleep only if another request may execute (interruptible by SIGTERM/SIGINT)
  if [[ "$INTERVAL" != "0" && "$INTERVAL" != "0.0" ]]; then
    if (( stop_requested )); then
      break
    fi
    if [[ -n "$COUNT" ]] && (( total >= COUNT )); then
      break
    fi
    if [[ -n "$deadline_s" ]] && (( $(date +%s) >= deadline_s )); then
      break
    fi
    sleep "$INTERVAL" &
    sleep_pid=$!
    wait "$sleep_pid" 2>/dev/null || true
    sleep_pid=""
  fi
done

end_ns="$(date +%s%N)"
elapsed_s="$(awk -v a="$start_ns" -v b="$end_ns" 'BEGIN { printf "%.3f", (b - a) / 1e9 }')"
http_total=$(( c_2xx + c_402 + c_4xx_other + c_5xx ))
avg_ms="n/a"
if (( http_total > 0 )); then
  avg_ms="$(awk -v s="$sum_ms" -v n="$http_total" 'BEGIN { printf "%.2f", s / n }')"
fi
rps="$(awk -v n="$total" -v e="$elapsed_s" 'BEGIN { if (e > 0) printf "%.3f", n / e; else print "0.000" }')"

echo "--- Summary ---"
echo "total=${total} http_2xx=${c_2xx} http_402=${c_402} http_4xx_other=${c_4xx_other} http_5xx=${c_5xx} transport_errors=${c_transport}"
echo "elapsed_s=${elapsed_s} effective_rps=${rps} latency_ms_min=${min_ms:-n/a} latency_ms_avg=${avg_ms} latency_ms_max=${max_ms:-n/a}"
