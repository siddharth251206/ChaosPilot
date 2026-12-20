# Experiment 010 — Live Automatic Latency Anomaly Detection

## Overview

Experiment 010 is the first live, end-to-end verification of the Phase 6.5 automatic monitoring loop (`chaospilot-api`) against the Docker Compose stack (`order-service`, `toxiproxy`, `payment-service`, `prometheus`).

- **Date (UTC):** `2026-12-20`
- **Fault:** Toxiproxy `latency` toxic (`1000 ms`, jitter `0 ms`, toxicity `1.0`, stream `downstream`) on proxy `payment-service`.
- **Target monitored:** `order-service` and `payment-service` (Order Service dependency timeout `2000 ms`).
- **Control-plane config:** `monitor_enabled=true`, `interval=5s`, `window=60s`, `max_sample_age=15s`, `prometheus_timeout=3s`, `consecutive_breaches=3`, `consecutive_recoveries=3`, `http_p95_latency` opening threshold `> 0.5 s`, recovery threshold `<= 0.3 s`.
- **Prometheus:** `prom/prometheus:v3.17.0` (`5s` scrape interval, `19`-bucket classic histograms per `ADR-012`).
- **Query export window:** `2026-12-20T17:08:00Z` to `2026-12-20T17:16:00Z` (`step=5s`, UTC confirmed).

> [!IMPORTANT]
> **Scope Boundary — Not Autonomous Remediation:** Fault removal at `17:13:09Z` was performed **manually**. The `anomaly_cleared` event at `17:14:16.010513382Z` verifies **automatic anomaly clearance following manual fault removal**, **not** autonomous recovery or `MTTR`. Likewise, a single live run does **not** establish a statistically representative `MTTD` or false-positive rate.

---

## Verified Monitoring Log Audit (`chaospilot-api.log`)

Inspected the complete container log (`243` total lines captured via `docker logs --timestamps chaospilot-chaospilot-api-1`; `16` non-`/healthz`/`/readyz` lines):

- **Startup (`17:00:59.768Z`):** `chaospilot-api` started with `monitor_enabled: true`, `interval: 5s`, `max_sample_age: 15s`, `prometheus_base_url: http://prometheus:9090`.
- **Initial collection (`17:00:59.803Z`):** `status: "complete"`, `queries_succeeded: 10`, `queries_failed: 0`; both services initialized to `unknown`.
- **Pre-experiment transient suppression (`17:01:04.815Z` → `17:01:14.677Z`):** `order-service` flipped `unknown → abnormal → unknown` without emitting `anomaly_opened`, demonstrating that hysteresis suppressed a transient non-sustained assessment flip (Prometheus range export begins at `17:08:00Z`, so the underlying `17:01Z` metric cause was not exported here).
- **Healthy transition (`17:08:47.459Z`):** Both `order-service` and `payment-service` moved `unknown → healthy`.
- **`anomaly_opened` count: `1`** (logged `2026-12-20T17:11:11.822137573Z`, `WARN`):
  - `service`: `order-service`
  - `rule_id`: `http_p95_latency`
  - `first_observed_at`: `2026-12-20T17:11:01.95655001Z`
  - `confirmed_at`: `2026-12-20T17:11:11.802515294Z`
  - `threshold`: `0.5` `seconds` (`consecutive_count: 3`, `reason: "latency_threshold_exceeded"`)
  - `observed`: `1.318181818181818` `seconds`
- **`anomaly_cleared` count: `1`** (logged `2026-12-20T17:14:16.015144384Z`, `INFO`):
  - `service`: `order-service`
  - `rule_id`: `http_p95_latency`
  - `first_observed_at`: `2026-12-20T17:14:06.160441748Z`
  - `confirmed_at`: `2026-12-20T17:14:16.010513382Z`
  - `threshold`: `0.3` `seconds` (`consecutive_count: 3`, `reason: "ok"`)
  - `observed`: `0.0024543478260869566` `seconds`
- **Post-traffic return to idle (`17:15:30.767Z`):** Both services returned `healthy → unknown` once traffic ended.
- **Unrelated anomalies / duplicates:** `0`. `payment-service` remained `healthy` throughout active traffic and opened zero anomalies.

---

## Timeline & Derived Durations

Injection (`17:10:49Z`) and removal (`17:13:09Z`) timestamps are developer-recorded at **second-level precision** (`±1 s`). Detection and clearance timestamps come directly from `chaospilot-api.log` (nanosecond precision).

| Event / Interval | Timestamp / Duration | Provenance |
|---|---|---|
| Fault injected (manual) | `2026-12-20T17:10:49Z` (±1 s) | Developer-reported |
| First qualifying breach observed | `2026-12-20T17:11:01.956550010Z` (`+12.957 s`) | `MEASURED` / `DERIVED` |
| Confirmed `anomaly_opened` | `2026-12-20T17:11:11.802515294Z` | `MEASURED` |
| Fault removed (manual) | `2026-12-20T17:13:09Z` (±1 s) | Developer-reported |
| First qualifying recovery observed | `2026-12-20T17:14:06.160441748Z` (`+57.160 s`) | `MEASURED` / `DERIVED` |
| Confirmed `anomaly_cleared` | `2026-12-20T17:14:16.010513382Z` | `MEASURED` |
| Approximate fault duration | **`140.0 s`** (±1–2 s) | `DERIVED` |
| **Time to detection (single run)** | **`22.803 s`** (`~22.80 s`, ±1 s) | `DERIVED` |
| Breach confirmation duration (obs 1 → obs 3) | **`9.846 s`** | `DERIVED` |
| Removal to automatic clearance | **`67.011 s`** (`~67.01 s`, ±1 s) | `DERIVED` |
| Recovery confirmation duration (obs 1 → obs 3) | **`9.850 s`** | `DERIVED` |
| Total active anomaly duration (open → clear) | **`184.208 s`** | `DERIVED` |

---

## Exported Prometheus Observations (`17:08:00Z`–`17:16:00Z`)

- **Scrape availability (`01_up.json`):** `97/97` samples `up == 1` for both `order-service` and `payment-service`.
- **HTTP `5xx` error ratio (`04_http_5xx_error_ratio.json`):** `0.0` across all `82/82` active samples for both services (`1000 ms < 2000 ms` timeout).
- **Order Service latency (`05_inbound_avg_latency_sec.json`, `06_inbound_p95_latency_sec.json`):**
  - Pre-fault (`17:10:35Z`–`17:10:50Z`): `avg ≈ 1.50–1.54 ms`, `p95 ≈ 2.46 ms`.
  - Onset (`17:10:55Z` → `17:11:10Z`): at `17:10:55Z`, `avg = 11.76 ms` while `p95 = 2.48 ms` (slow requests still `< 5%` of `[60s]` window); at `17:11:00Z`, `p95 = 1.040 s`; at `17:11:10Z`, `p95 = 1.318181818 s` (exact match to `anomaly_opened`).
  - Sustained fault plateau (`17:11:50Z`–`17:13:10Z`): `avg ≈ 1.0023 s`, `p95 = 1.475 s`.
  - Recovery tail (`17:13:15Z`–`17:14:15Z`): at `17:14:05Z`, `avg = 21.75 ms` while `p95` already dropped to `2.479 ms` (slow requests fell below `5%` of `[60s]`); at `17:14:15Z`, `p95 = 0.002454347 s` (exact match to `anomaly_cleared`).
- **Payment Service latency (`05_`, `06_`):** Remained flat (`avg ≈ 0.111–0.156 ms`, `p95 ≈ 0.950 ms`) across the entire experiment, isolating the delay to the downstream link rather than Payment Service processing.
- **Raw counter totals (`09_`, `10_`):** Both `http_requests_total` (`201` on `order-service`, `200` on `payment-service`) and `dependency_requests_total` (`outcome="success"`) reached `498`, matching the developer-reported traffic summary (`498/498` HTTP `2xx`).

### Developer-Reported Traffic Generator Summary

Not captured as a raw stdout file; recorded as developer-reported measurements consistent with Prometheus counter total `498`:

- `total_requests`: `498` (`http_2xx`: `498`, `http_402`: `0`, `http_4xx_other`: `0`, `http_5xx`: `0`, `transport_errors`: `0`)
- Derived HTTP success rate: `498 / 498 = 100.0%`
- `duration_s`: `359.596 s`, `effective_rps`: `1.385 req/s`
- Client latency: `min = 1.53 ms`, `avg = 185.17 ms`, `max = 1023.09 ms`

### Final Post-Experiment Stack State

- `toxiproxy-proxies.json`: `payment-service` proxy `enabled: true`, `toxics: []` (`0` active toxics).
- `prometheus-targets.json`: both `order-service:8081` and `payment-service:8082` `health: "up"`.

---

## Why the Timing & Values Behaved This Way

1. **`60s` Rolling Window (`rate(...[60s])`):**
   - Dominates **clearance lag**: after manual removal at `17:13:09Z`, fault-period requests remained inside `[60s]` until roughly `17:14:05Z` (`+57.16 s` before `first_recovery_observed` at `17:14:06.160Z`).
   - Also delays initial onset slightly until slow requests exceed `5%` of the `[60s]` request count (`17:10:55Z` had `p95 = 2.48 ms` even though `avg` rose to `11.76 ms`).
2. **`5s` Monitoring Interval + `3`-Observation Hysteresis:**
   - Opening confirmation (`17:11:01.957Z` → `17:11:11.803Z`) took **`9.846 s`**, and recovery confirmation (`17:14:06.160Z` → `17:14:16.011Z`) took **`9.850 s`** — each spanning two `~4.92 s` intervals between consecutive polls #1 and #3.
   - Total detection time (`22.803 s`) ≈ rolling-window/scrape onset (`12.957 s`) + hysteresis confirmation (`9.846 s`).
   - Total clearance time (`67.011 s`) ≈ rolling-window aging (`57.160 s`) + hysteresis confirmation (`9.850 s`).
3. **Raw-Source Freshness Validation (`max_sample_age=15s`):**
   - Because `telemetry.Collector` queries `max by (job) (timestamp(...))` and `monitoring.Runner` skips repeated scrapes (`RuleDuplicateSource`), the `3` consecutive breaches and `3` consecutive recoveries were guaranteed to come from distinct underlying Prometheus scrapes rather than repeated polls of a single stale sample.
4. **Classic Histogram Linear Interpolation:**
   - The client reported `max = 1023.09 ms`, yet Prometheus reported `p95 = 1.318 s` at opening and `1.475 s` at sustained plateau. Under `ADR-012`'s `19`-bucket schema, requests near `1.002 s` fall inside `(1.0, 1.5]`, so `histogram_quantile(0.95, ...)` linearly interpolates toward `1.5 s` (exact full-window plateau `1.0 + 0.5 × 0.95 = 1.475 s`). That estimate reflects bucket resolution, not a `1.475 s` real request duration.

---

## Limitations & Missing Evidence

- **Second-level precision** on manual fault injection (`17:10:49Z`) and removal (`17:13:09Z`) introduces `±1 s` uncertainty into `fault_duration`, `time_to_detection`, and `removal_to_clearance`.
- **Single-run sample (`n=1`):** Does not establish a statistical `MTTD`, false-positive rate, or multi-fault deduplication behavior.
- **No traffic-generator raw stdout file:** Summary figures are transcribed from developer output and cross-checked against Prometheus counter total `498`.
- **Pre-experiment window omitted:** The exported Prometheus window starts at `17:08:00Z`, so the `17:01:04Z–17:01:14Z` transient `unknown → abnormal → unknown` flip is verified in `chaospilot-api.log` only.
- **No incident persistence or autonomous action:** State lived in memory inside `chaospilot-api`; PostgreSQL incidents, AI RCA, and recovery actuators are not yet implemented.

---

## Artifact Inventory

| File | Description |
|---|---|
| `chaospilot-api.log` | Complete container log (`243` lines, UTC timestamps) |
| `environment.json` | Prometheus `buildinfo`/`runtimeinfo`, UTC timezone, query window |
| `query_definitions.json` | All `10` exported `/api/v1/query_range` PromQL expressions |
| `queries/01_*.json` – `10_*.json` | Raw Prometheus JSON range responses |
| `prometheus-targets.json` | Post-experiment `/api/v1/targets` snapshot |
| `toxiproxy-proxies.json` | Post-experiment Toxiproxy `/proxies` snapshot (`enabled: true`, `toxics: []`) |
| `summary.json` | Machine-readable summary of verified counts, timestamps, and durations |

## Reproduction Commands

```bash
# 1. Start the Compose stack with monitoring enabled
docker compose -f deploy/compose.yaml up -d

# 2. Generate continuous traffic in terminal A (e.g., ~360s)
./scripts/generate-traffic.sh --duration 360 --interval 0.5

# 3. Inject 1000ms downstream latency in terminal B, wait ~140s, then clear
./scripts/fault-inject.sh latency --latency-ms 1000
./scripts/fault-clear.sh

# 4. Inspect control-plane monitoring logs
docker logs --timestamps chaospilot-chaospilot-api-1 | grep -vE '"/readyz"|"/healthz"'
```
