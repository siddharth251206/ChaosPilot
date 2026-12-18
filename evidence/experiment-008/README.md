# Experiment 008 — Controlled Dependency Timeout Injection (`3000 ms` Delay vs. `2000 ms` Timeout)

This directory preserves raw Prometheus `/api/v1/query_range` exports, proxy/target snapshots, and quantitative analysis for **Experiment 008** (`2026-12-18T18:38:00Z`–`18:50:00Z` UTC, plus healthy reference `18:28:30Z`–`18:30:15Z` UTC).

## 1. Experiment Context & Time Window Reconciliation

- **Developer-reported fault configuration:** Downstream Toxiproxy `latency` toxic of `3000 ms` (`jitter: 0 ms`, `toxicity: 1.0`) on proxy `payment-service`, with `CHAOSPILOT_PAYMENT_TIMEOUT=2s` (`2000 ms`) on `order-service`.
- **Why `18:27 UTC` showed no timeout errors:** Historical scan confirmed `18:27:35Z`–`18:31:10Z` UTC was healthy warm-up traffic (`0` HTTP `504` responses). The actual timeout fault episodes occurred at **`18:39:05Z`–`18:43:00Z`** (Episode 1) and **`18:46:45Z`–`18:48:15Z`** (Episode 2), separated by a clean recovery window (`18:43:05Z`–`18:46:20Z`).
- **Post-experiment state (verified non-destructively):** Toxiproxy reports `toxics: []` ([toxiproxy-proxies.json](toxiproxy-proxies.json)); both `order-service` and `payment-service` report `up` ([prometheus-targets.json](prometheus-targets.json)).
- **Exact injection/removal timestamps:** Not independently logged; phase boundaries below are inferred from `5s` Prometheus scrape transitions.

## 2. Quantitative Summary (`[1m]` PromQL, `19`-Bucket Schema, UTC)

All figures come from [summary.json](summary.json):

| Metric | Healthy Reference (`18:28:30Z–18:30:15Z`, `n=22`) | Episode 1 Fault (`18:40:05Z–18:42:55Z`, `n=35`) | Recovery 1 Steady (`18:44:05Z–18:46:15Z`, `n=27`) | Episode 2 Fault (`18:47:15Z–18:48:10Z`, `n=12`) |
|---|---|---|---|---|
| Scrape `up` (Order / Payment) | `1` / `1` | **`1` / `1`** | `1` / `1` | **`1` / `1`** |
| Order throughput (`req/s`) | `1.9218` | `0.3959` (`-79.40%`) | `1.9238` | `0.3647` (`-81.04%`) |
| Order `201` / `504` (`req/s`) | `1.9218` / *absent* | `0.0000` / `0.3959` | `1.9238` / `0.0000` | `0.0000` / `0.3647` |
| Payment `200` (`req/s`) | `~1.92` | **`0.3946`** | `1.9237` | **`0.3646`** |
| Order `5xx` & tech failure (%) | `0.0%` | **`100.0%`** | `0.0%` | **`100.0%`** |
| Dependency `timeout` (%) | `0.0%` | **`100.0%`** | `0.0%` | **`100.0%`** |
| Order `avg` / interp. `p95` | `1.736 ms` / `3.278 ms` | **`2.0016 s` / `2.0950 s`** | `1.597 ms` / `3.141 ms` | **`2.0019 s` / `2.0950 s`** |
| Dependency `avg` / interp. `p95` | `1.547 ms` / `2.814 ms` | **`2.0013 s` / `2.0950 s`** | `1.429 ms` / `2.431 ms` | **`2.0016 s` / `2.0950 s`** |
| Payment `avg` / interp. `p95` | `0.179 ms` / `0.955 ms` | **`0.149 ms` / `0.950 ms`** | `0.160 ms` / `0.958 ms` | **`0.160 ms` / `0.950 ms`** |

- **Raw Counter Deltas (`18:38:40Z -> 18:48:15Z`, `MEASURED`):**
  - `order-service`: `+425` HTTP `201`, **`+129` HTTP `504`**, **`+1` synthetic HTTP `499`** (at `18:48:15Z`, matched by `dependency outcome="canceled": +1`), total **`+555`**.
  - `payment-service`: **`+554` HTTP `200`** approvals during the same span (processing internally in `~0.15–0.16 ms`), confirming directly that `payment-service` processed and approved requests while `order-service` timed out awaiting the `3000 ms`-delayed downstream response.
- **Missing data vs. zero traffic vs. zero errors:** `order_201_rps` and `dep_success_rps` are explicitly `0.0` during sustained faults (series exist, counters unchanged); `order_499_rps` and `dep_canceled_rps` are absent until `18:48:15Z`; idle periods after `18:49:10Z` omit ratio/latency values rather than reporting a false healthy `0%`.

## 3. Engineering Lessons Demonstrated

1. **Scrape availability does not establish business health:** Both `order-service` and `payment-service` reported `up == 1` throughout both outages while `100%` of business requests failed with HTTP `504`.
2. **Downstream delay triggers client timeout:** A `3000 ms` downstream Toxiproxy delay consistently tripped `order-service`'s `2000 ms` dependency timeout (`avg ≈ 2.0016–2.0019 s`).
3. **Aggregate approval counters support ambiguous-outcome behavior (`MEASURED`):** `payment-service` recorded HTTP `200` approvals at `~0.3946 req/s` / `~0.3646 req/s` (`~0.15–0.16 ms` processing time) while `order-service` returned `0` HTTP `201` responses and `100%` `504` timeouts. Aggregate counters do **not** establish individual request-by-request correlation.
4. **Timeout does not prove payment failure:** `order-service` correctly fails closed with `504` (`payment_outcome_unknown`).
5. **Blind retries risk duplicate payments (expected behavior):** Zero automatic retries were performed in this experiment; however, absence of duplicate payments has **not** been independently established against a payment ledger. Blindly retrying timed-out non-idempotent charges without idempotency keys risks double billing.
6. **Wrong time windows mislead diagnosis:** Inspecting `18:27 UTC` (healthy warm-up) instead of `18:39–18:48 UTC` obscured the `100%` timeout failure rate.

## 4. Limitations

- Throughput reduction (`-79.40%` / `-81.04%`) applies strictly to the **closed-loop single-concurrency workload**, not maximum system capacity.
- Prometheus `[1m]` rolling query samples are **not independent request observations**.
- Recovery was **manually initiated** and observed, but exact recovery latency (and injection/removal timestamps) was not measured; no autonomous detection, RCA, or recovery (`MTTD`/`MTTI`/`MTTR`) is claimed.
- Aggregate `payment-service` HTTP `200` counters support ambiguous-outcome behavior but do not prove per-request correlation; zero automatic retries were configured, and absence of duplicate payments has not been independently established.
- The `2.095 s` p95 is a classic histogram linear-interpolation estimate inside `(2.0, 2.1]`, not an exact measured request percentile.
- One-off synthetic `499` / `canceled` occurred at `18:48:15Z` on manual client stop (confirms `ADR-010` live telemetry).
