# Experiment 005 — Historical Observability & Dependency Failure Analysis

This directory preserves raw Prometheus `/api/v1/query_range` exports and structured analysis for **Experiment 005** (live Compose workload across healthy execution, manual `payment-service` shutdown, and manual restoration).

## 1. Environment, Timezone & Experiment Interval

- **Timezone:** `UTC` (`Etc/UTC`, `+0000`, verified via host `timedatectl`, Prometheus `serverTime`, and screenshot timestamps). The browser screenshots (`~18:53–19:09`) correspond directly to **`2026-12-17T18:53:00Z` – `2026-12-17T19:10:00Z`**.
- **Prometheus Version:** `prom/prometheus:v3.17.0` (`5s` scrape interval, `3s` scrape timeout; see [environment.json](environment.json)).
- **Exported Window:** `start=2026-12-17T18:53:00Z`, `end=2026-12-17T19:10:00Z`, `step=5s`.
- **Missing Sample Policy:** PromQL ratio/latency guards (`> 0` and `and on (job) (max by (job) (up) == 1)`) omit unavailable samples during `payment-service` downtime (`up == 0`) or idle periods rather than synthesizing `0`. Raw exports preserve omitted samples as absent.

### Observed Phase Timeline (UTC)

| Phase / Event | UTC Interval / Timestamp | Observation Basis |
|---|---|---|
| Pre-experiment baseline | `<= 18:53:30Z` | TSDB cumulative baseline: `234` orders (`230` `201`, `1` `400`, `3` `402`), `233` payments (`230` `200`, `3` `402`). |
| Healthy Burst 1 (active) | `18:53:35Z` – `18:55:00Z` | `+169` HTTP `201` orders (`234 -> 403`). |
| Idle gap | `18:55:05Z` – `19:01:50Z` | Zero new requests (`403` constant); ratio/latency PromQL queries return missing/empty series. |
| Healthy Main Run (active) | `19:01:55Z` – `19:05:30Z` | `+424` HTTP `201` orders (`403 -> 827`); steady `[1m]` PromQL baseline window `19:02:55Z` – `19:05:25Z`. |
| Fault onset (actual) | `(19:05:25Z, 19:05:35Z]` | `payment-service` last scraped `up == 1` at `19:05:25Z` (`200=816`); first `up == 0` at `19:05:30Z`; `1` HTTP `502` (`transport_error`) + `1` HTTP `504` (`timeout`) recorded by `19:05:35Z`. |
| Rolling `[1m]` transition | `19:05:35Z` – `19:06:25Z` | `order-service` `5xx` ramps `0% -> 90.9%` and p95 ramps `0.0049s -> 2.9429s` as pre-fault healthy samples age out. |
| Outage steady `[1m]` window | `19:06:30Z` – `19:07:15Z` | `up{job="payment-service"} == 0` (`19:05:30Z`–`19:07:10Z`, `21` down scrapes / `105s`); `100%` `504` / `timeout`, `~0.400 req/s`, `avg ~2.001s`, `p95 = 2.950s`. |
| Manual recovery (actual) | `19:07:15Z` | First `up == 1` post-restart scrape (`payment-service` counter reset `816 -> 3` HTTP `200`). `order-service` resumes `201` immediately (`+10` by `19:07:20Z`). |
| Rolling `[1m]` recovery lag | `19:07:20Z` – `19:08:15Z` | `5xx` / `timeout` decays `66.7%` (`19:07:20Z`) -> `0.0%` at `19:08:10Z` (`55s` post-recovery); throughput stabilizes (`~1.925 req/s`) at `19:08:15Z` (`60s` post-recovery). |
| Recovered steady window | `19:08:15Z` – `19:09:15Z` | `+229` total recovered orders (`871 -> 1100`, all `201`); workload stops in `(19:09:10Z, 19:09:15Z]`. |

---

## 2. Quantitative Comparison (Steady `[1m]` PromQL Windows)

All figures below come directly from [summary.json](summary.json):

| Metric | Healthy Main Run (`19:02:55Z–19:05:25Z`) | Degraded Outage (`19:06:30Z–19:07:15Z`) | Recovered Steady (`19:08:15Z–19:09:15Z`) |
|---|---|---|---|
| Order Service throughput (`req/s`) | `1.9339` (`1.9257–1.9455`) | `0.3995` (`0.3975–0.3999`, **`-79.34%`**) | `1.9315` (`1.8886–1.9452`) |
| Payment Service throughput (`req/s`) | `1.9344` (`1.9257–1.9449`) | *Absent (`up == 0`)* | `1.9245` (`1.8160–1.9452`) |
| Order Service HTTP `5xx` (%) | `0.0%` | `100.0%` (`504` steady; peak `1` `502` + `41` `504` across outage) | `0.0%` |
| Order Service technical failure (%) | `0.0%` | `100.0%` (`0` panics recorded) | `0.0%` |
| Order Service avg latency | `1.139 ms` (`0.980–1.261 ms`) | `2.0011 s` (`2.0010–2.0013 s`, **`1756.9x`**) | `1.093 ms` (`0.940–1.224 ms`) |
| Order Service estimated p95 | `4.767 ms` (`4.750–4.795 ms`) | `2.9500 s` (`618.8x`) | `4.750 ms` |
| Dependency throughput (`ops/s`) | `1.9339` | `0.3995` | `1.9315` |
| Dependency timeout / tech failure (%) | `0.0%` / `0.0%` | `100.0%` / `100.0%` | `0.0%` / `0.0%` |
| Dependency avg / p95 latency | `0.977 ms` / `4.767 ms` | `2.0009 s` / `2.9500 s` | `0.934 ms` / `4.750 ms` |

- **Raw Experiment Totals (`18:53:30Z -> 19:09:15Z`):** `866` inbound orders (`824` `201`, `1` `502`, `41` `504`; `0` `400`/`402`/`499`/panics) matching `866` outbound dependency calls (`824` `success`, `1` `transport_error`, `41` `timeout`).
- **Counter Reset Observation:** `resets(http_requests_total[1m])` reported `0` because the `110s` outage (`19:05:25Z` to `19:07:15Z`) exceeded `[1m]`; `resets(http_requests_total[5m])` recorded `1` reset (`816 -> 3`) on `payment-service` HTTP `200` starting at `19:07:15Z` (`queries/13b_counter_resets_5m.json`).

---

## 3. Histogram Resolution Analysis (`2.95s` p95 Artifact)

- Configured classic buckets in both services: `0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 10` seconds (`+Inf`).
- During steady outage, `41/41` `504` timeouts (`CHAOSPILOT_PAYMENT_TIMEOUT=2s`) completed around `~2.0008–2.0013 s`, landing in `(2.0, 3.0]` (`le="2"` unchanged, `le="3"` captures `+41`).
- Prometheus `histogram_quantile(0.95, ...)` linearly interpolates inside `(2.0, 3.0]`: `2.0 + (3.0 - 2.0) * 0.95 = 2.950 s`, inflating actual `~2.001 s` timeout latency by `+0.949 s` (`~47.4%`). Similarly, healthy sub-millisecond requests (`~0.15 ms` on Payment Service, `~1.1 ms` on Order Service) interpolate to `4.75 ms` inside `(0, 0.005]`.
- **Recommendation (pending approval, not implemented yet):** Refine buckets around sub-5ms and `1s–3s` timeout boundaries (e.g., `0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10`, trading `+7` `_bucket` series per histogram for sub-100ms timeout quantile accuracy).

---

## 4. Limitations & Reproduction

1. **Closed-loop single-concurrency workload generator:** Active in-flight reached `1` during outage (`queries/14_in_flight_inbound.json`, `queries/15_in_flight_dependency.json`), showing a sequential client waiting on `2s` timeouts (`~0.5s` pacing + `2s` timeout ≈ `0.4 req/s`). This tests functional observability, **not** open-loop concurrency capacity or tail queueing.
2. **Manual fault & recovery:** No autonomous anomaly detector, MTTD, MTTI, or MTTR is claimed; service stop/start was manual.
3. **Packet-level cause not captured:** Telemetry proves `1` `transport_error` + `41` `timeout` responses at `order-service` alongside `payment-service` `up == 0`, not packet-level root cause.

### Reproduction Command Example

```bash
curl -fsS --get "http://127.0.0.1:9090/api/v1/query_range" \
  --data-urlencode 'query=sum by (job, route) (rate(http_requests_total[1m]))' \
  --data-urlencode 'start=2026-12-17T18:53:00Z' \
  --data-urlencode 'end=2026-12-17T19:10:00Z' \
  --data-urlencode 'step=5s'
```

All 19 exported PromQL results are indexed in [query_definitions.json](query_definitions.json) and stored under `queries/`.
