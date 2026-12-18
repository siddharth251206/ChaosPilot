# Experiment 006 — Live Histogram Refinement Verification

This directory preserves raw Prometheus `/api/v1/query_range` exports and comparison calculations for **Experiment 006**, repeating the dependency outage experiment after rebuilding the workload containers with the `19`-bucket histogram schema (`ADR-012`).

## 1. Environment & Interval

- **Timezone:** `UTC` (`Etc/UTC`, `+0000`, verified via host `date -u` and Prometheus `runtimeinfo`).
- **Exported Window:** `2026-12-18T17:24:00Z` – `2026-12-18T17:31:00Z` (`5s` step, matching `scrape_interval`).
- **Schema Isolation:** Containers were rebuilt fresh (`prom/prometheus:v3.17.0`), so Experiment 006 queries do not mix the old `12`-bucket and revised `19`-bucket schemas.

## 2. Measured Results (`UTC`)

- **Outage (`up{job="payment-service"} == 0`):** `25` consecutive scrapes (`17:26:20Z` – `17:28:20Z`).
- **Sustained `100%` `5xx` / `timeout` window (`17:27:10Z` – `17:28:25Z`, `16` samples):**
  - Inbound & dependency `p95`: **`2.095000 s`** (constant across all `16` samples)
  - Inbound `avg` latency: **`1.990924 s`** mean (`2.001142 s` peak)
  - Dependency `avg` latency: **`1.990695 s`** mean (`2.000923 s` peak)
  - Inbound throughput: **`0.382851 req/s`** mean (`0.327326`–`0.398847`)
- **Recovered `0%` `5xx` window (`17:29:25Z` – `17:30:40Z`, `16` samples):**
  - Inbound `avg` latency: **`0.925 ms`** mean
  - Inbound `p95` latency: **`2.334 ms`** mean (`2.125–2.450 ms`)

## 3. Experiment 005 vs. Experiment 006 Comparison

| Metric | Experiment 005 (`12` buckets) | Experiment 006 (`19` buckets) | Change |
|---|---|---|---|
| Estimated outage `p95` | `2.950000 s` | `2.095000 s` | `-0.855000 s` (estimation) |
| Mean outage request duration | `2.001118 s` | `1.990924 s` | Actual timeout unchanged (`~2s`) |
| `p95 - mean` discrepancy | `+0.948882 s` (`+47.42%`) | `+0.104076 s` (`+5.23%`) | **`-0.844806 s` (`-89.03%`)** |

*Note:* Application latency did **not** improve (both experiments timed out at `CHAOSPILOT_PAYMENT_TIMEOUT=2s`); only histogram quantile estimation accuracy improved.

## 4. Limitations

- Closed-loop single-concurrency workload generator; not a capacity benchmark.
- Manual service stop/start; no autonomous detection/recovery (`MTTD`/`MTTI`/`MTTR` not claimed).
- The `1 ms` (`0.001 s`) minimum bucket improves fast-request resolution (`2.334 ms` vs `4.750 ms` p95) but cannot distinguish individual sub-millisecond durations.
