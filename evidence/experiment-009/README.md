# Experiment 009 — Controlled Connection Interruption & Recovery (`disconnect`)

This directory preserves raw Prometheus `/api/v1/query_range` exports, proxy/target state, and quantitative analysis for **Experiment 009** (`2026-12-18T19:10:00Z`–`19:13:00Z` UTC), executed using the Phase 5.4 scripts (`scripts/fault-inject.sh disconnect`, `scripts/generate-traffic.sh`, `scripts/fault-clear.sh`).

## 1. Timeline Reconciliation (`UTC`, `5s` Scrape Step)

| Phase | Observed Counter Interval (UTC) | Exact Counter Deltas |
|---|---|---|
| Baseline | `19:10:15Z` – `19:10:40Z` | `order-service`: `+46` HTTP `201` (`952 -> 998`), `0` `502` |
| Disconnect fault (`enabled: false`) | `19:10:40Z` – `19:11:35Z` | `order-service`: **`+100` HTTP `502`** (`0 -> 100`), `+100` `dependency outcome="transport_error"`, `payment-service`: **`+0`** HTTP `200` during pure disconnect (`19:10:40Z–19:11:30Z`, flat at `1282`) |
| Recovery (`enabled: true`) | `19:11:35Z` – `19:11:45Z` | `order-service`: `+18` HTTP `201` (`998 -> 1016`, starting with `1` at `19:11:35Z` alongside final `8` `502`s); `payment-service`: `+18` HTTP `200` (`1282 -> 1300`) |
| **Total run (`19:10:15Z–19:11:45Z`)** | `~90s` (`89.742s` client elapsed) | **`164` orders (`64` `201` + `100` `502`)** — exact match with developer terminal summary (`total=164 http_2xx=64 http_5xx=100`) |

- **Post-experiment state (verified non-destructively):** Toxiproxy `payment-service` reports `enabled: true, toxics: []` ([toxiproxy-proxies.json](toxiproxy-proxies.json)); both Prometheus targets report `up` ([prometheus-targets.json](prometheus-targets.json)).

## 2. Measured Metrics (`[1m]` PromQL)

- **Peak technical failure %:** **`98.92%`** at **`19:11:35Z`** (`1.658` `transport_error`/s vs `0.018` `success`/s), because the `~55s` disconnect was slightly shorter than the `[1m]` rolling window.
- **Rolling `[1m]` error clearance:** `5xx` and `transport_error` decayed back to **`0.0%`** at **`19:12:30Z`** (`55s` after recovery scrape `19:11:35Z`).
- **Fail-fast latency signature:** At peak (`19:11:35Z`), Order Service `avg` latency remained **`1.78 ms`** (`p95 = 4.15 ms`, developer client summary: `min=1.53 ms`, `avg=3.65 ms`, `max=15.73 ms`, `effective_rps=1.827`), sharply contrasting with the `2001 ms` hang in Experiment 008.

## 3. Why `transport_errors=0` Coexisted with `dependency outcome="transport_error"=100`

- `generate-traffic.sh` communicates with **`order-service:8081`**, which stayed completely healthy and returned valid HTTP `502 Bad Gateway` JSON responses (`curl` succeeded with exit `0`, so client `transport_errors=0`).
- The actual TCP `connection refused` error happened **behind `order-service`** on the internal hop `order-service -> toxiproxy:8666`, so `order-service` recorded `dependency_requests_total{outcome="transport_error"} = 100`.

## 4. Fault Comparison Summary (Exp 007 vs. Exp 008 vs. Exp 009)

| Fault Mode | Exp | Order HTTP | Dependency Outcome | Order `avg` Latency | Payment `avg` / Traffic |
|---|---|---|---|---|---|
| `latency-1000ms` (`< 2s` timeout) | Exp 007 | `201` (`0%` `5xx`) | `success` | `1.0026 s` | `0.185 ms` (normal) |
| `latency-3000ms` (`> 2s` timeout) | Exp 008 | `504` (`100%` `5xx`) | `timeout` | `2.0016–2.0019 s` | `0.149–0.160 ms` (approving) |
| `disconnect` (`enabled: false`) | Exp 009 | `502` (`98.92%` peak `[1m]`) | `transport_error` | `1.78 ms` (fail-fast) | **`0` requests** received |

## 5. Limitations

- Developer terminal summary spans the full baseline + fault + recovery run (`89.742s`), not an isolated fault window.
- Exact injection/removal wall-clock timestamps were not captured independently; boundaries are inferred from `5s` scrapes.
- Closed-loop single-concurrency generator; not a capacity benchmark or autonomous recovery test.
