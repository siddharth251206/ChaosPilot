# Experiment 007 — Controlled Downstream Network Latency Injection (`1000 ms`)

This directory preserves raw Prometheus `/api/v1/query_range` exports, proxy state, and analysis for **Experiment 007** (`2026-12-18T18:17:45Z`–`18:23:00Z` UTC).

## 1. Fault Configuration (Developer-Reported)

- **Proxy:** `payment-service` (`order-service -> toxiproxy:8666 -> payment-service:8082`)
- **Toxic:** `latency-1000ms` (`type: latency`, `stream: downstream`, `toxicity: 1.0`, `latency: 1000 ms`, `jitter: 0 ms`)
- **Dependency Timeout:** `CHAOSPILOT_PAYMENT_TIMEOUT=2s` (`1000 ms < 2000 ms`, so requests succeed without timing out)
- **Post-Experiment Proxy State:** Verified clean (`toxics: []` in [toxiproxy-proxies.json](toxiproxy-proxies.json)).

## 2. Measured & Derived Results (`UTC`)

| Metric (`[1m]` PromQL) | Baseline (`18:18:10Z–18:18:15Z`) | Sustained Fault (`18:19:15Z–18:21:30Z`) | Recovered (`18:22:30Z–18:22:45Z`) |
|---|---|---|---|
| Order Service throughput (`req/s`) | `0.5430` | `0.6546` | `0.3755` (ramp-down) |
| Order Service `avg` latency | `2.181 ms` | **`1.002642 s`** (`459.7x`) | `1.631 ms` |
| Order Service `p95` latency | `4.531 ms` | **`1.475000 s`** (`(1.0, 1.5]` interp.) | `3.984 ms` |
| Dependency `avg` / `p95` latency | `1.962 ms` / `—` | **`1.002446 s` / `1.475000 s`** | `1.460 ms` / `—` |
| Payment Service `avg` / `p95` latency | `0.227 ms` / `0.980 ms` | **`0.185 ms` / `0.961 ms`** | `0.143 ms` / `—` |
| Order HTTP `5xx` / timeout (%) | `0.0%` / `0.0%` | **`0.0%` / `0.0%`** | `0.0%` / `0.0%` |

- **Order minus Payment `avg` latency (sustained fault):** `1.002642 s - 0.000185 s =` **`1.002457 s`** (`~1002.5 ms`), isolating the `1000 ms` downstream Toxiproxy delay while `payment-service` remained reachable (`up == 1`) and unaffected internally.

## 3. Limitations

- `459.7x` latency amplification is a **derived comparison** from the observed experiment windows, with only **two baseline query samples** (`18:18:10Z`–`18:18:15Z`).
- Prometheus `[1m]` `query_range` samples are rolling-window rate evaluations, **not independent request samples**.
- The `1.475 s` p95 is a **histogram linear-interpolation estimate** inside `(1.0, 1.5]`, not an exact measured request percentile.
- Recovery was **manually initiated** by removing the toxic, not autonomous remediation (`MTTD`/`MTTI`/`MTTR` not claimed).
- Closed-loop single-concurrency workload; not a capacity or maximum-throughput benchmark.
