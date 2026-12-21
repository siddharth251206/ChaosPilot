# Experiment 014 — Live Active-Anomaly Restart Reconciliation

## Overview

Experiment 014 verifies live **active-anomaly restart reconciliation** on the main Docker Compose stack (`chaospilot-api` connected via least-privilege role `chaospilot_app`). A `1000 ms` downstream Toxiproxy delay attached a third latency anomaly episode to existing incident `inc-ceecf6d702b7435874fe2769cdadbaa2` (from Experiment 013). While that episode was actively breaching, `chaospilot-api` was gracefully restarted via Docker Compose. Startup reconciliation restored the single active episode from PostgreSQL without creating duplicate opening events, additional incidents, or premature clearances, and later cleared the episode normally after manual fault removal.

- **Date (UTC):** `2026-12-21`
- **Fault:** Toxiproxy `latency` toxic (`1000 ms`, jitter `0 ms`, toxicity `1.0`, stream `downstream`).
- **Incident ID:** `inc-ceecf6d702b7435874fe2769cdadbaa2` (`order-service`, `OPEN`, version `4 → 5 → 6`).
- **Starting checkpoint:** `2fec47e` (`feat(api): expose paginated read-only incident APIs`).

> [!IMPORTANT]
> **Explicit Limitations:**
> - **Graceful restart ≠ hard-crash tolerance:** Container logs confirm graceful `SIGTERM` shutdown with `pending_events: 0`. This experiment does **not** prove arbitrary `SIGKILL`/hard-crash recovery for uncommitted in-memory transitions.
> - **No exact client-perceived downtime claimed:** Second-level restart command timestamps (`11:04:33Z → 11:04:34Z`) and the Go stop-to-listen log span (`763.371 ms`) do **not** establish exact HTTP endpoint downtime.
> - **Not autonomous remediation / `MTTR`:** Fault removal (`11:06:09Z`) was manual; the incident intentionally remains `OPEN`.
> - **Not exactly-once delivery or capacity benchmark:** Persistent deduplication prevents duplicate DB state mutation across retries/restarts, not loss before commit; `1.406 req/s` is a single-concurrency closed-loop workload, not production throughput.

---

## Independent Verification Summary

### Control-Plane Restart & Reconciliation Log Audit ([chaospilot-api.log](chaospilot-api.log))

- Exported `213` container log lines spanning `--since 2026-12-21T10:58:00Z` (zero secrets).
- Opening persisted prior to restart (`replayed: false`, `outcome: "attached"`):
  - `11:03:39.69814678Z` — `event_id: anom-5b1daa16cc40427e342ee95525e620edac264a5df1475ac34d084637e4d80e83` (`http_p95_latency`, `observed=1.351923076923077 s`).
- Graceful shutdown & startup reconciliation sequence:
  - `11:04:33.75872724Z` — `starting graceful shutdown` (`timeout: "10s"`)
  - `11:04:33.758802959Z` — `monitoring loop stopped` (`reason: "context canceled"`, `pending_events: 0`)
  - `11:04:33.759134378Z` — `incident persistence pool closed`
  - `11:04:33.759153329Z` — `service stopped cleanly`
  - `11:04:34.489979613Z` — `starting service` (`incident_persistence_enabled: true`)
  - `11:04:34.507068399Z` — `incident persistence connected` (`db_user: "chaospilot_app"`, `db_max_conns: 5`)
  - `11:04:34.50746371Z` — `monitoring loop started` (`max_pending_batch: 64`)
  - **`11:04:34.518617716Z` — `startup reconciliation completed` (`active_episodes_restored: 1`, `escalated_episodes: 0`, `recovered_from_unavailable: false`)**
  - `11:04:34.522524128Z` — `http server listening` (`addr: "[::]:8080"`)
  - `11:04:34.52873524Z` — `service assessment changed` (`order-service`, `"" → "abnormal"`), **zero duplicate `anomaly persisted` events**.
- Clearance persisted post-removal (`replayed: false`, `outcome: "cleared"`):
  - `11:07:14.665308716Z` — `event_id: anom-41f17c81b32986c77c0d5c054bc1ceef88e7de377763b8d3a69648429494a877` (`http_p95_latency`, `observed=0.002482303370786517 s`).
- Total `anomaly persisted` entries in the Experiment 014 window: **`2`** (`1` `attached`, `1` `cleared`), **`0` duplicate openings**, **`0` additional incidents**, **no premature clearance**.

### PostgreSQL & HTTP API Cross-Check ([postgres-records.json](postgres-records.json), [http-captures.json](http-captures.json))

- **`1` incident** (`inc-ceecf6d702b7435874fe2769cdadbaa2`, `status="OPEN"`, `version=6`, `trigger_event_ids` = `3` opening event IDs).
- **`3` cleared anomaly episodes** (`active_anomaly_count=0`, `total_anomaly_count=3`).
- **`6` immutable audit events**; all `6/6` `event_id` values independently recomputed against `ADR-020`'s length-prefixed SHA-256 canonical formula and matched **`6/6`**.
- Live read-only HTTP APIs (`/api/v1/incidents`, detail, `/anomalies`, `/events`) match PostgreSQL identically (`http_matches_postgres: true`), including exact Go nanosecond `confirmed_at` timestamps inside `payload` JSONB.

### Traffic & Prometheus Cross-Check ([traffic.log](traffic.log), [queries/](queries/))

- Raw `traffic.log` (`674` requests, `674/674` unique `X-Request-ID`s, `elapsed_s=479.357`, `effective_rps=1.406`):
  - **`674` HTTP `201` (`100%`)**, `0` `402`, `0` other `4xx`, `0` `5xx`, `0` transport errors.
  - Client latency: `min=1.55 ms`, `avg=169.89 ms`, `max=1024.79 ms` (`112` requests `>100 ms`, `seq=186..297`, `11:03:15Z–11:06:07Z`).
  - During the restart window (`11:04:30Z–11:04:38Z`), `6` consecutive requests (`seq=234..239`) all returned HTTP `201` (`988.36–1008.95 ms`).
- Prometheus verification:
  - At `11:01:30Z` (before traffic began at `11:01:34Z`), both `http_requests_total` and `dependency_requests_total` had `0` series.
  - Final counters match exactly: `order-service` `201` = **`674`**, `payment-service` `200` = **`674`**, `dependency` `success` = **`674`**.
  - Both targets stayed `up == 1` across all `109` range samples (`11:01:00Z–11:10:00Z`), including all `7` samples in `11:04:20Z–11:04:50Z` (`5xx = 0.0`).
  - Interpolated `p95` peak: `order-service` & dependency `1.475 s` (`11:04:15Z`), `payment-service` `0.977 ms`.
- Final state: [container-status.txt](container-status.txt) `6/6` containers up/healthy (`postgres` internal `5432/tcp` only); [toxiproxy-proxies.json](toxiproxy-proxies.json) `enabled: true`, `toxics: []`; [prometheus-targets.json](prometheus-targets.json) both targets `up`.

---

## Derived Durations

Manual injection (`11:03:15Z`) and removal (`11:06:09Z`) have **second-level precision (`±1 s`)**.

| Interval | Value | Notes |
|---|---|---|
| Approximate fault duration | **`174.0 s`** | `11:03:15Z → 11:06:09Z` (±1–2 s) |
| Time to detection (TTD) | **`24.630 s`** | `11:03:15Z → 11:03:39.629735974Z` (`14.630 s` onset + `10.000 s` confirm) |
| Manual removal to clearance | **`65.625 s`** | `11:06:09Z → 11:07:14.624838091Z` (`55.626 s` aging + `9.999 s` confirm) |
| Active anomaly duration | **`214.995 s`** | `11:03:39.629735974Z → 11:07:14.624838091Z` |
| Confirm → log (`attached` / `cleared`) | **`68.411 ms` / `40.471 ms`** | Full end-to-end (not isolated DB latency benchmark) |
| Process stop-to-listen log span | **`763.371 ms`** | Log boundary only — **not** exact HTTP endpoint downtime |

## Artifact Inventory & Reproduction

- [chaospilot-api.log](chaospilot-api.log), [traffic.log](traffic.log), [postgres-records.json](postgres-records.json), [http-captures.json](http-captures.json)
- [container-status.txt](container-status.txt), [environment.json](environment.json), [query_definitions.json](query_definitions.json), `queries/01_*.json`–`10_*.json`
- [prometheus-targets.json](prometheus-targets.json), [toxiproxy-proxies.json](toxiproxy-proxies.json), [summary.json](summary.json)

```bash
./scripts/generate-traffic.sh --duration 480 --interval 0.5 | tee /tmp/chaospilot-experiment-014-traffic.log
./scripts/fault-inject.sh latency --latency-ms 1000
docker compose -f deploy/compose.yaml restart chaospilot-api
./scripts/fault-clear.sh
```
