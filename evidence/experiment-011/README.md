# Experiment 011 — Automatic Multi-Rule Anomaly Detection

## Overview

Experiment 011 verifies that the Phase 6.5 automatic monitoring loop (`chaospilot-api`) detects and clears **two independent anomaly rules simultaneously** (`http_p95_latency` and `http_error_ratio_5xx`) on `order-service` when a `3000 ms` downstream Toxiproxy latency fault exceeds Order Service's `2000 ms` dependency timeout.

- **Date (UTC):** `2026-12-20`
- **Fault:** Toxiproxy `latency` toxic (`3000 ms`, jitter `0 ms`, toxicity `1.0`, stream `downstream`) on proxy `payment-service`.
- **Dependency timeout:** `2000 ms` (`CHAOSPILOT_PAYMENT_TIMEOUT=2s`).
- **Control-plane config:** `monitor_enabled=true`, `interval=5s`, `window=60s`, `max_sample_age=15s`, `prometheus_timeout=3s`, `consecutive_breaches=3`, `consecutive_recoveries=3`.
  - `http_p95_latency`: open `> 0.5 s`, recover `<= 0.3 s`
  - `http_error_ratio_5xx`: open `> 0.10`, recover `<= 0.05`
- **Prometheus:** `prom/prometheus:v3.17.0` (`5s` scrape interval, `19`-bucket classic histograms per `ADR-012`).
- **Query export window:** `2026-12-20T17:23:30Z` to `2026-12-20T17:32:00Z` (`step=5s`, UTC confirmed).

> [!IMPORTANT]
> **Scope Boundary — Not Autonomous Remediation or Incident Grouping:** Fault removal at `17:28:00Z` was performed **manually**. Automatic clearance at `17:29:02.157Z` is **not** autonomous recovery or `MTTR`. A single run (`n=1`) does **not** establish aggregate `MTTD`, false-positive rate, or production-scale performance. The two rules fired independently; incident grouping is **not** yet implemented.

---

## Verified Monitoring Log Audit (`chaospilot-api.log`)

The `chaospilot-chaospilot-api-1` container has been running continuously since `2026-12-20T17:00:59.768Z`, so [chaospilot-api.log](chaospilot-api.log) (`423` total lines, `26` non-`/healthz`/`/readyz` lines) contains both Experiment 010 (`17:11Z–17:14Z`) and Experiment 011 (`17:24Z–17:31Z`).

Inside the Experiment 011 window (`>= 2026-12-20T17:20:00Z`):

- **Baseline healthy transition:** `payment-service` moved `unknown → healthy` (`17:24:28.288Z`), `order-service` moved `unknown → healthy` (`17:24:33.289Z`).
- **Total transitions:** **`2` `anomaly_opened`**, **`2` `anomaly_cleared`**, **`0` duplicates**, **`0` unrelated anomalies**. `payment-service` remained `healthy` throughout active traffic and opened zero anomalies.
  1. **`anomaly_opened` — `http_p95_latency`** (logged `17:26:47.694Z`, `WARN`):
     - `service`: `order-service`, `first_observed_at`: `2026-12-20T17:26:37.680935796Z`, `confirmed_at`: `2026-12-20T17:26:47.681619436Z`
     - `threshold`: `0.5` `seconds`, `consecutive_count`: `3`, `reason`: `latency_threshold_exceeded`, `observed`: `2.0695`
  2. **`anomaly_opened` — `http_error_ratio_5xx`** (logged `17:26:52.709Z`, `WARN`):
     - `service`: `order-service`, `first_observed_at`: `2026-12-20T17:26:42.68179189Z`, `confirmed_at`: `2026-12-20T17:26:52.683511726Z`
     - `threshold`: `0.1` `ratio_0_1`, `consecutive_count`: `3`, `reason`: `error_ratio_threshold_exceeded`, `observed`: `0.22994578348237515`
  3. **`anomaly_cleared` — `http_error_ratio_5xx`** (logged `17:29:02.168Z`, `INFO`):
     - `service`: `order-service`, `first_observed_at`: `2026-12-20T17:28:52.153636444Z`, `confirmed_at`: `2026-12-20T17:29:02.156892377Z`
     - `threshold`: `0.05` `ratio_0_1`, `consecutive_count`: `3`, `reason`: `ok`, `observed`: `0`
  4. **`anomaly_cleared` — `http_p95_latency`** (logged `17:29:02.168Z`, `INFO`):
     - `service`: `order-service`, `first_observed_at`: `2026-12-20T17:28:52.153636444Z`, `confirmed_at`: `2026-12-20T17:29:02.156892377Z`
     - `threshold`: `0.3` `seconds`, `consecutive_count`: `3`, `reason`: `ok`, `observed`: `0.0024452941176470585`
- **Post-traffic return to idle (`17:31:16.522Z`):** Both services transitioned `healthy → unknown`.

---

## Timeline & Derived Durations

Injection (`17:26:15Z`) and removal (`17:28:00Z`) timestamps have **second-level precision (`±1 s`)**. Transition timestamps come directly from `chaospilot-api.log` (nanosecond precision).

| Event / Interval | Timestamp / Duration | Provenance |
|---|---|---|
| Fault injected (manual) | `2026-12-20T17:26:15Z` (±1 s) | Developer-reported |
| `http_p95_latency` first breach | `2026-12-20T17:26:37.680935796Z` (`+22.681 s`) | `MEASURED` / `DERIVED` |
| `http_p95_latency` confirmed open | `2026-12-20T17:26:47.681619436Z` | `MEASURED` |
| `http_error_ratio_5xx` first breach | `2026-12-20T17:26:42.681791890Z` (`+27.682 s`) | `MEASURED` / `DERIVED` |
| `http_error_ratio_5xx` confirmed open | `2026-12-20T17:26:52.683511726Z` | `MEASURED` |
| Fault removed (manual) | `2026-12-20T17:28:00Z` (±1 s) | Developer-reported |
| First qualifying recovery (both rules) | `2026-12-20T17:28:52.153636444Z` (`+52.154 s`) | `MEASURED` / `DERIVED` |
| Confirmed clearance (both rules) | `2026-12-20T17:29:02.156892377Z` | `MEASURED` |
| Approximate fault duration | **`105.0 s`** (±1–2 s) | `DERIVED` |
| Latency TTD (single run) | **`32.682 s`** (`10.001 s` breach confirm) | `DERIVED` |
| Error-rate TTD (single run) | **`37.684 s`** (`10.002 s` breach confirm) | `DERIVED` |
| Opening stagger (error minus latency) | **`5.002 s`** (1 poll cycle) | `DERIVED` |
| Manual removal to clearance (both rules) | **`62.157 s`** (`52.154 s` aging + `10.003 s` confirm) | `DERIVED` |
| Active anomaly duration — latency | **`134.475 s`** | `DERIVED` |
| Active anomaly duration — error ratio | **`129.473 s`** | `DERIVED` |

---

## Independent Verification of Traffic, Prometheus & Payment Service

### Raw Traffic Log ([traffic.log](traffic.log))

Copied verbatim from `/tmp/chaospilot-experiment-011-traffic.log` (`516` lines = `513` per-request records + summary):

- **Window:** `2026-12-20T17:24:19Z` (`seq=1`) → `2026-12-20T17:30:18Z` (`seq=513`), `elapsed_s=359.964`, `effective_rps=1.425`.
- **Outcomes:** `472` HTTP `201` (**`92.0078%`**), **`41` HTTP `504`** (**`7.9922%`**), `0` `402`, `0` other `4xx`, `0` `transport_errors`.
- **Contiguous fault sequence:** All `41` `504` responses occurred contiguously across `seq=216` (`17:26:15Z`, `1999.64 ms`) through `seq=256` (`17:27:57Z`, `1982.50 ms`), with `504` client latencies `1981.76–2030.37 ms` (avg `1994.43 ms`, max `2030.37 ms` at `seq=224`).
- **In-flight transition request:** `seq=257` (`17:27:59Z`) returned `201` in `690.69 ms` as the toxic cleared at `17:28:00Z`.
- **Remaining `471` normal `201`s:** `min=1.56 ms`, `avg=3.25 ms`, `max=17.35 ms` (`seq=1`).
- **Overall client latency:** `min=1.56 ms`, `avg=163.73 ms`, `max=2030.37 ms`.

### Prometheus Counter & Series Verification ([queries/](queries/))

- **Scrape availability (`01_up.json`):** `103/103` samples `up == 1` for both `order-service` and `payment-service`.
- **Exact counter agreement (`09_`, `10_`):**
  - `order-service` `http_requests_total{code="201"}`: `498 → 970` (**`+472`**).
  - `order-service` `http_requests_total{code="504"}`: series appeared at `1` → `41` (**`41` total**; `last - first = 40`).
  - `dependency_requests_total{outcome="success"}`: `498 → 970` (**`+472`**).
  - `dependency_requests_total{outcome="timeout"}`: series appeared at `1` → `41` (**`41` total**).
  - `payment-service` `http_requests_total{code="200"}`: `498 → 1011` (**`+513`**).
- **Metric behavior around transitions:**
  - `17:26:35Z`: `order-service` `p95` jumped to `2.0375 s` (`> 0.5 s`) while `err_ratio` was still `0.0799` (`<= 0.10`).
  - `17:26:40Z`: `err_ratio` crossed `0.1166` (`> 0.10`), explaining why `http_error_ratio_5xx` opened exactly **one `5s` poll cycle (`5.002 s`)** after `http_p95_latency`.
  - `17:26:45Z`: `p95 = 2.0695 s` (exact match to `http_p95_latency` `anomaly_opened`).
  - `17:27:15Z–17:28:00Z` (sustained fault plateau): `err_ratio = 1.0`, `ord_avg ≈ 2.002 s`, `ord_p95 = 2.095 s`, `dep_to_rps ≈ 0.402 req/s`.
  - `17:28:45Z → 17:28:50Z`: both `p95` (`2.017 → 0.00875 s`, `<= 0.3 s`) and `err_ratio` (`0.0602 → 0.0333`, `<= 0.05`) crossed their recovery thresholds in the same `5s` interval, so both cleared simultaneously at `17:29:02.157Z`.
  - `17:29:00Z`: `p95 = 0.002445294 s`, `err_ratio = 0` (exact match to both `anomaly_cleared` records).
- **Payment Service isolation:** `payment-service` stayed flat (`err_ratio = 0`, `avg = 0.130–0.965 ms`, `p95 = 0.950–0.970 ms`) while processing all `513` requests (`472 + 41`). Because the `3000 ms` delay was on the **downstream** (response) stream, requests reached Payment Service immediately and were approved before Toxiproxy delayed the response past Order Service's `2000 ms` timeout. *(Aggregate counter agreement supports ambiguous-outcome behavior; per-request cross-service pairing would require `X-Request-ID` log correlation.)*

### Final Post-Experiment Stack State

- [toxiproxy-proxies.json](toxiproxy-proxies.json): `payment-service` proxy `enabled: true`, `toxics: []`.
- [prometheus-targets.json](prometheus-targets.json): both `order-service:8081` and `payment-service:8082` `health: "up"`.

---

## Why `transport_errors=0` Coexists with Dependency Timeouts & HTTP `5xx`

In `traffic.log`, `transport_errors=0` reports the **client → `order-service`** HTTP leg only: `order-service` remained reachable, accepted every TCP connection, waited up to its `2000 ms` dependency timeout (`CHAOSPILOT_PAYMENT_TIMEOUT=2s`), caught the timeout on the **`order-service → toxiproxy:8666`** leg (`dependency_requests_total{outcome="timeout"}`), and returned a valid, well-formed **HTTP `504 Gateway Timeout`** response to the traffic generator (which has a `5 s` client timeout). Thus the generator received HTTP responses for all `513` requests (`0` generator transport errors) while `order-service` logged `41` dependency timeouts and `41` HTTP `504` responses.

---

## Independent Rule Anomalies vs. Correlated Incidents

In Experiment 011, a **single underlying fault** (`3000 ms` downstream delay on `payment-service`) produced **two independent rule anomaly lifecycles** on `order-service`:

- `http_p95_latency` opened at `17:26:47.682Z` and cleared at `17:29:02.157Z`.
- `http_error_ratio_5xx` opened `5.002 s` later at `17:26:52.684Z` and cleared at `17:29:02.157Z`.

This matches `ADR-018`'s design: per-rule state machines stay simple, deterministic, and independently testable. However, for downstream incident management, AI root-cause investigation, and recovery orchestration, treating those two events as **two separate incidents** would trigger alert noise, duplicate LLM investigations, and conflicting recovery actions for one root cause. Future **incident grouping** (Milestone 2 Incident Manager, not implemented here) should attach overlapping anomalies on the same service/dependency window to a single deduplicated incident while preserving individual rule transition records in `incident_events`.

---

## Comparison: Experiment 010 vs. Experiment 011

| Dimension | Experiment 010 (`EV-019`) | Experiment 011 (`EV-020`) |
|---|---|---|
| Injected downstream delay | `1000 ms` (`< 2000 ms` timeout) | `3000 ms` (`> 2000 ms` timeout) |
| Fault duration (approx, ±1 s) | `~140.0 s` | `~105.0 s` |
| HTTP outcomes (`2xx` / `504`) | `498` / `0` (`100.0%` success) | `472` / `41` (`92.01%` / `7.99%`) |
| Client max latency | `1023.09 ms` | `2030.37 ms` |
| Raw traffic log preserved | No (summary only) | Yes ([traffic.log](traffic.log)) |
| Rules opened on `order-service` | `1` (`http_p95_latency`) | `2` (`http_p95_latency` + `http_error_ratio_5xx`) |
| Opening `p95` observed | `1.318 s` (interpolated in `(1.0, 1.5]`) | `2.0695 s` (interpolated in `(2.0, 2.1]`) |
| Opening `5xx` error ratio | `0` (did not breach) | `0.2299` |
| Latency TTD (single run) | `~22.803 s` | `~32.682 s` (`~10 s` slower due to lower fault-period req/s inside `[60s]`) |
| Error-rate TTD (single run) | N/A | `~37.684 s` (`+5.002 s` after latency) |
| Manual removal to clearance | `~67.011 s` | `~62.157 s` (both rules together) |
| `payment-service` anomalies | `0` | `0` (`+513` HTTP `200`s, `p95 < 1 ms`) |

*Note on latency TTD difference:* Under `3000 ms` delay, each closed-loop request blocked for `~2.0 s` (instead of `~1.0 s`), lowering request arrival rate during onset and pushing the moment `5%` of the `[60s]` window consisted of slow requests slightly later (`~22.7 s` vs `~13.0 s` post-injection).

---

## Limitations & Qualifications

- **Second-level precision (`±1 s`)** on manual fault injection (`17:26:15Z`) and removal (`17:28:00Z`).
- **Single-run sample (`n=1`):** Does not establish aggregate `MTTD`, false-positive rate, or production-scale capacity.
- **Manual remediation only:** Automatic clearance after manual toxic removal is **not** autonomous recovery or `MTTR`.
- **No per-request cross-service trace:** Aggregate counters (`472 + 41 = 513`) corroborate Payment Service approval during downstream timeouts, without pairing individual `X-Request-ID`s across both service logs.
- **No persistent incidents or grouping:** Detection state remains in-memory inside `chaospilot-api`.
- **Classic histogram interpolation:** Sustained plateau `p95 = 2.095 s` reflects linear interpolation in `(2.0, 2.1]`, while client-side `504` max was `2030.37 ms`.

---

## Artifact Inventory

| File | Description |
|---|---|
| `chaospilot-api.log` | Complete container log (`423` lines; contains Exp 010 + Exp 011, UTC timestamps) |
| `traffic.log` | Complete raw output from `scripts/generate-traffic.sh` (`513` requests + summary) |
| `environment.json` | Prometheus `buildinfo`/`runtimeinfo`, UTC timezone, query window |
| `query_definitions.json` | All `10` exported `/api/v1/query_range` PromQL expressions |
| `queries/01_*.json` – `10_*.json` | Raw Prometheus JSON range responses |
| `prometheus-targets.json` | Post-experiment `/api/v1/targets` snapshot |
| `toxiproxy-proxies.json` | Post-experiment Toxiproxy `/proxies` snapshot (`enabled: true`, `toxics: []`) |
| `summary.json` | Machine-readable summary of verified counts, timestamps, and durations |

## Reproduction Commands

```bash
# 1. Generate continuous traffic in terminal A (saving raw output)
./scripts/generate-traffic.sh --duration 360 --interval 0.5 | tee /tmp/chaospilot-experiment-011-traffic.log

# 2. Inject 3000ms downstream latency in terminal B (> 2000ms timeout), wait ~105s, then clear
./scripts/fault-inject.sh timeout --latency-ms 3000
./scripts/fault-clear.sh

# 3. Inspect control-plane monitoring logs
docker logs --timestamps chaospilot-chaospilot-api-1 | grep -vE '"/readyz"|"/healthz"'
```
