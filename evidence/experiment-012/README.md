# Experiment 012 — Live Disconnect Detection & Phase 6 Checkpoint

## Overview

Experiment 012 verifies that the Phase 6.5 automatic monitoring loop (`chaospilot-api`) detects and clears a **fail-fast downstream connection interruption** (`payment-service` proxy disabled via Toxiproxy, `enabled=false`, zero active toxics) as an **`http_error_ratio_5xx` anomaly only** — with HTTP `502` responses, `dependency_requests_total{outcome="transport_error"}`, zero sustained latency anomaly, and `payment-service` remaining scrapeable (`up=1`) while receiving zero business traffic. It also provides the **first live verification** of the revised explicit `./scripts/fault-clear.sh --enable-proxy` restoration flag (`ADR-014`).

- **Date (UTC):** `2026-12-20`
- **Fault:** Toxiproxy `payment-service` proxy disabled (`enabled=false`, `toxics: []`).
- **Restoration:** Manual `./scripts/fault-clear.sh --enable-proxy` at `17:42:32Z` (verified final state `enabled=true`, `toxics: []`).
- **Control-plane config:** `monitor_enabled=true`, `interval=5s`, `window=60s`, `max_sample_age=15s`, `consecutive_breaches=3`, `consecutive_recoveries=3` (`http_error_ratio_5xx`: open `> 0.10`, recover `<= 0.05`; `http_p95_latency`: open `> 0.5 s`, recover `<= 0.3 s`).
- **Prometheus export window:** `2026-12-20T17:40:00Z` to `2026-12-20T17:44:50Z` (`step=5s`, UTC confirmed).

> [!IMPORTANT]
> **Scope Boundary — Not Autonomous Remediation or Milestone 2 Complete:** Restoration at `17:42:32Z` was **manual**. Automatic anomaly clearance at `17:43:43.355Z` is **not** autonomous recovery or `MTTR`. One run (`n=1`) does **not** establish aggregate `MTTD`. Milestone 2 remains **in progress** because `contracts/`, PostgreSQL persistence, and the incident manager are not yet implemented.

---

## Verified Monitoring Log Audit (`chaospilot-api.log`)

The container has been running continuously since `2026-12-20T17:00:59.768Z` (`555` total lines, `34` non-`/healthz`/`/readyz` lines covering Experiments 010, 011, and 012). Inside the Experiment 012 window (`>= 2026-12-20T17:35:00Z`):

- **Baseline (`17:40:39.125Z`):** Both `order-service` and `payment-service` transitioned `unknown → healthy`.
- **Total transitions:** **`1` `anomaly_opened`**, **`1` `anomaly_cleared`**, **`0` duplicates**, **`0` unrelated anomalies** (no latency anomaly opened; `payment-service` opened zero anomalies).
  1. **`anomaly_opened` — `http_error_ratio_5xx`** (`17:41:03.984Z`, `WARN`):
     - `service`: `order-service`, `first_observed_at`: `2026-12-20T17:40:54.117087454Z`, `confirmed_at`: `2026-12-20T17:41:03.969420629Z`
     - `threshold`: `0.1` `ratio_0_1`, `consecutive_count`: `3`, `reason`: `error_ratio_threshold_exceeded`, `observed`: `0.625301577841162`
  2. **`anomaly_cleared` — `http_error_ratio_5xx`** (`17:43:43.362Z`, `INFO`):
     - `service`: `order-service`, `first_observed_at`: `2026-12-20T17:43:33.354598445Z`, `confirmed_at`: `2026-12-20T17:43:43.354896457Z`
     - `threshold`: `0.05` `ratio_0_1`, `consecutive_count`: `3`, `reason`: `ok`, `observed`: `0`
- **No-traffic isolation on `payment-service`:** At `17:41:33.839Z`, `payment-service` moved `healthy → unknown` (below minimum traffic `10`, **not** `abnormal`) because zero business requests reached it while the proxy was disabled; after restoration, it returned `unknown → healthy` at `17:42:43.586Z`.
- **Live hysteresis deadband observation:** At `17:43:28.478Z`, `order-service` assessment flipped `abnormal → healthy` (Prometheus `17:43:25Z` showed `err_ratio = 0.0594`, which is `<= 0.10` opening threshold but `> 0.05` recovery threshold). The stateful detector correctly **held the anomaly active** through the `(0.05, 0.10]` deadband until `err_ratio` dropped to `0` (`17:43:30Z`), starting the `3`-obs recovery streak at `17:43:33.355Z`.

---

## Timeline & Derived Durations

Injection (`17:40:40Z`) and restoration (`17:42:32Z`) timestamps have **second-level precision (`±1 s`)**.

| Event / Interval | Timestamp / Duration | Provenance |
|---|---|---|
| Proxy disabled (manual) | `2026-12-20T17:40:40Z` (±1 s) | Developer-reported |
| First error-rate breach | `2026-12-20T17:40:54.117087454Z` (`+14.117 s`) | `MEASURED` / `DERIVED` |
| Confirmed `anomaly_opened` | `2026-12-20T17:41:03.969420629Z` | `MEASURED` |
| Proxy re-enabled (`--enable-proxy`) | `2026-12-20T17:42:32Z` (±1 s) | Developer-reported |
| Evaluator `healthy` (deadband `(0.05, 0.10]`) | `2026-12-20T17:43:28.477525648Z` | `MEASURED` |
| First qualifying recovery (`<= 0.05`) | `2026-12-20T17:43:33.354598445Z` (`+61.355 s`) | `MEASURED` / `DERIVED` |
| Confirmed `anomaly_cleared` | `2026-12-20T17:43:43.354896457Z` | `MEASURED` |
| Approximate fault duration | **`112.0 s`** (±1–2 s) | `DERIVED` |
| Time to detection (single run) | **`23.969 s`** (`14.117 s` onset + `9.852 s` confirm) | `DERIVED` |
| Breach confirmation (obs 1 → 3) | **`9.852 s`** | `DERIVED` |
| Manual restoration to clearance | **`71.355 s`** (`61.355 s` aging + `10.000 s` confirm) | `DERIVED` |
| Recovery confirmation (obs 1 → 3) | **`10.000 s`** | `DERIVED` |
| Active anomaly duration | **`159.385 s`** | `DERIVED` |

---

## Independent Verification: Traffic, Failure Fingerprint & Payment Isolation

### Raw Traffic Log ([traffic.log](traffic.log))

Copied verbatim from `/tmp/chaospilot-experiment-012-traffic.log` (`473` per-request lines; **no `--- Summary ---` footer line present**, so no script-printed `elapsed_s` is available and none was fabricated):

- **Window of captured lines:** `2026-12-20T17:40:29Z` (`seq=1`) → `2026-12-20T17:44:44Z` (`seq=473`), `255 s` second-precision span (**`~1.855 req/s` derived**).
- **Status distribution:** `267` HTTP `201` (**`56.4482%`**), **`206` HTTP `502`** (**`43.5518%`**), `0` `402`, `0` other `4xx`, `0` `504`, `0` generator transport errors; `473/473` unique `X-Request-ID`s.
- **Contiguous fault sequence:** All `206` `502` responses occurred contiguously across `seq=23` (`17:40:40Z`, `4.51 ms`) through `seq=228` (`17:42:31Z`, `4.11 ms`).
- **Client latencies:**
  - All `473` requests: `min=1.56 ms`, `avg=3.29 ms`, `max=12.85 ms` (`seq=1`).
  - `201` responses (`267`): `min=1.67 ms`, `avg=3.23 ms`, `max=12.85 ms`.
  - `502` responses (`206`): `min=1.56 ms`, `avg=3.37 ms`, `max=11.58 ms` — fail-fast error signature.

### Prometheus Failure Fingerprint ([queries/](queries/))

- **Scrape availability (`01_up.json`):** `59/59` samples `up == 1` for both `order-service` and `payment-service`.
- **Exact counter agreement (`09_`, `10_`):**
  - `order-service` `http_requests_total{code="201"}`: `970 → 1237` (**`+267`**).
  - `order-service` `http_requests_total{code="502"}`: series created at `7` → `206` (**`206` total**).
  - `order-service` `http_requests_total{code="504"}`: `41 → 41` (**`+0`**).
  - `dependency_requests_total{outcome="success"}`: `970 → 1237` (**`+267`**).
  - `dependency_requests_total{outcome="timeout"}`: `41 → 41` (**`+0`**).
  - `dependency_requests_total{outcome="transport_error"}`: series created at `7` → `206` (**`206` total**).
  - `payment-service` `http_requests_total{code="200"}`: `1011 → 1278` (**`+267`**). Frozen at exactly **`1033`** across `17:40:45Z–17:42:35Z` (`0` business requests received during the disconnect).
- **No sustained latency anomaly (`05_`, `06_`, `08_`):** `order-service` `p95` peaked at `24.25 ms` (warm-up at `17:40:30Z`) and stayed `2.4–4.4 ms` throughout the disconnect (`<< 0.5 s` threshold).
- **Note on `17:40:45Z` `err_ratio=0`:** Because the `502` series did not exist prior to `17:40:45Z`, `rate(http_requests_total{code="502"}[60s])` required `>= 2` scrapes (`17:40:45Z`, `17:40:50Z`) before emitting a non-empty value (`0.3835` at `17:40:50Z`).
- **Final stack state:** [toxiproxy-proxies.json](toxiproxy-proxies.json) shows `enabled: true`, `toxics: []`; [prometheus-targets.json](prometheus-targets.json) shows both targets `up`.

### Why Generator `transport_errors=0` Coexists with Downstream `transport_error`

`transport_errors=0` in `traffic.log` measures only the **client → `order-service`** hop. `order-service` stayed reachable, received connection-refused errors internally on the **`order-service → toxiproxy:8666`** hop (`dependency_requests_total{outcome="transport_error"}`), and returned valid HTTP `502 Bad Gateway` responses to the traffic generator.

---

## Live Verification of Explicit `--enable-proxy` Safety (`ADR-014`)

Previously, `fault-clear.sh` auto-enabled disabled proxies by default (Experiment 009 used that historical interface). After Phase 5.4's safety correction (`ADR-014`), default `fault-clear.sh` leaves disabled proxies disabled. Experiment 012 is the **first live verification** of `./scripts/fault-clear.sh --enable-proxy` restoring a disabled proxy (`enabled=false → true`, `toxics: []`) cleanly on the running stack.

---

## Consolidated Comparison: Experiments 010, 011, and 012

| Dimension | Exp 010 (`EV-019`) | Exp 011 (`EV-020`) | Exp 012 (`EV-021`) |
|---|---|---|---|
| Fault injected | `1000 ms` downstream delay | `3000 ms` downstream delay (`> 2s` timeout) | Proxy disabled (`disconnect`, `enabled=false`) |
| Fault duration (approx, ±1 s) | `~140.0 s` | `~105.0 s` | `~112.0 s` |
| HTTP outcomes | `498` `201` (`100%`) | `472` `201` (`92.01%`), `41` `504` (`7.99%`) | `267` `201` (`56.45%`), `206` `502` (`43.55%`) |
| Dependency fault outcome | `success` (slow) | `timeout` (`41`) | `transport_error` (`206`) |
| Client latency (`min / avg / max`) | `1.53 / 185.17 / 1023.09 ms` | `1.56 / 163.73 / 2030.37 ms` | `1.56 / 3.29 / 12.85 ms` (`502` avg `3.37 ms`) |
| Rules opened on `order-service` | `http_p95_latency` | `http_p95_latency` + `http_error_ratio_5xx` | `http_error_ratio_5xx` |
| Opening observed value(s) | `1.318 s` | `2.0695 s` / `0.2299` | `0.6253` |
| Single-run TTD (±1 s) | `~22.803 s` | `~32.682 s` (lat) / `~37.684 s` (err) | `~23.969 s` |
| Manual restoration to clearance | `~67.011 s` | `~62.157 s` (both) | `~71.355 s` (held by `(0.05, 0.10]` deadband) |
| `payment-service` behavior | `up=1`, `+498` `200`, `p95 ≈ 0.95 ms` | `up=1`, `+513` `200`, `p95 < 1 ms` | `up=1`, **`+0` reqs during disconnect**, `unknown` |
| Raw traffic log preserved | No (summary only) | Yes (`513` + summary) | Yes (`473`, no summary footer) |

---

## Phase 6 Detection Foundation Checkpoint & Remaining Limitations

**Verified in Phase 6 (`EV-014`–`EV-021`):**
- Stdlib-only Prometheus instant-query client (`ADR-015`, `EV-014`) with strict validation and `NaN`/`±Inf`/empty distinction.
- Deterministic telemetry collector with raw `timestamp(...)` freshness queries (`ADR-016`, `ADR-019`, `EV-015`, `EV-018`).
- Pure rule evaluator & stateful detector with `3`-observation hysteresis, deadbands, and duplicate-source suppression (`ADR-017`, `ADR-018`, `EV-016`, `EV-017`).
- Live automatic detection & clearance across all three core fault signatures: latency (`EV-019`), timeout multi-rule (`EV-020`), and fail-fast disconnect (`EV-021`).

**Remaining Limitations (Why Milestone 2 Is Not Complete):**
- In-memory detector state only (lost on restart; no persistent deduplication or audit log).
- No `contracts/` schemas, PostgreSQL migrations, or incident manager / incident grouping yet.
- Single-target-per-service `max by (job) (timestamp(...))` assumption (`ADR-019`).
- Provisional thresholds (`0.5 s`/`0.3 s`, `0.10`/`0.05`, min traffic `10`, `15 s` max sample age).
- `[60s]` rolling-window lag dominates clearance (`~62–71 s`).
- Limited sample size (`n=1` per fault signature); no statistical `MTTD`, false-positive rate, or autonomous recovery/`MTTR`.

## Artifact Inventory & Reproduction

| File | Description |
|---|---|
| `chaospilot-api.log` | Full container log (`555` lines; Exps 010–012, UTC) |
| `traffic.log` | Exact copy of `/tmp/chaospilot-experiment-012-traffic.log` (`473` lines, no summary footer) |
| `environment.json`, `query_definitions.json`, `queries/01_*.json`–`10_*.json` | Prometheus metadata and `10` `/api/v1/query_range` exports |
| `prometheus-targets.json`, `toxiproxy-proxies.json` | Post-experiment target & proxy snapshots (`enabled: true`, `toxics: []`) |
| `summary.json` | Machine-readable summary of verified counts, timestamps, and durations |

```bash
./scripts/generate-traffic.sh --duration 360 --interval 0.5 | tee /tmp/chaospilot-experiment-012-traffic.log
./scripts/fault-inject.sh disconnect
./scripts/fault-clear.sh --enable-proxy
docker logs --timestamps chaospilot-chaospilot-api-1 | grep -vE '"/readyz"|"/healthz"'
```
