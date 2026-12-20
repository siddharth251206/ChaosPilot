# Experiment 013 — Live Persistent Incident Creation & Multi-Rule Correlation

## Overview

Experiment 013 is the first live end-to-end run against the main Docker Compose stack with Phase 7.4.2 incident persistence enabled (`CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED=true`, connecting as the restricted least-privilege role `chaospilot_app`). A `3000 ms` downstream Toxiproxy delay triggered both `http_p95_latency` and `http_error_ratio_5xx` on `order-service`, which were correlated into **one persistent PostgreSQL incident**, **two anomaly episodes**, and **four immutable audit events** with verified SHA-256 deterministic identities and full Go nanosecond payload timestamps.

- **Date (UTC):** `2026-12-20`
- **Fault:** Toxiproxy `latency` toxic (`3000 ms`, jitter `0 ms`, toxicity `1.0`, stream `downstream`) against `2000 ms` Order Service timeout.
- **Incident ID:** `inc-ceecf6d702b7435874fe2769cdadbaa2` (`order-service`, final `status=OPEN`, final `version=4`).
- **Role used by `chaospilot-api`:** `chaospilot_app` (logged at startup; no credentials printed).

> [!IMPORTANT]
> **Explicit Limitations:**
> - Automatic anomaly clearance after manual fault removal (`19:13:58Z`) is **not** autonomous remediation or `MTTR`.
> - The incident intentionally remains **`OPEN`** (clearing symptoms never resolves an incident without verification).
> - **Actual container-restart reconciliation on the live stack remains unverified** (distinct from Phase 7.4.2's isolated simulated restart test `EV-026`).
> - Single-run confirmation-to-log timings are **not** throughput or DB transaction latency benchmarks.
> - **Persistent deduplication ≠ guaranteed exactly-once delivery** (crash window before DB commit remains).

---

## Independent Verification Summary

### Control-Plane Log Audit ([chaospilot-api.log](chaospilot-api.log))

- `141` total container log lines; zero credential leakage.
- Startup confirmed `incident_persistence_enabled: true`, `db_user: "chaospilot_app"`, `db_max_conns: 5`, `max_pending_batch: 64`, and `startup reconciliation completed` (`active_episodes_restored: 0`).
- Exactly **`4`** `anomaly persisted` entries — all `replayed: false`, zero duplicates, zero unrelated transitions:
  1. `19:12:18.419796791Z` — `outcome: "created"`, `http_p95_latency` (`anom-a71f053f...2535a`)
  2. `19:12:28.396890987Z` — `outcome: "attached"`, `http_error_ratio_5xx` (`anom-c75ed54e...3bec6`)
  3. `19:14:57.95379032Z` — `outcome: "cleared"`, `http_error_ratio_5xx` (`anom-b050edb8...e929c`)
  4. `19:14:57.960881946Z` — `outcome: "cleared"`, `http_p95_latency` (`anom-19f32c39...5c29`)

### PostgreSQL Records & Hash Integrity ([postgres-records.json](postgres-records.json))

- `incidents`: **`1` row** (`status="OPEN"`, `version=4`, `resolved_at=null`, `escalated_at=null`).
- `incident_anomalies`: **`2` cleared rows** (`id=1` `http_p95_latency`, `id=2` `http_error_ratio_5xx`).
- `incident_events`: **`4` rows**; all `4` `event_id` values independently recomputed against `ADR-020`'s length-prefixed SHA-256 canonical formula and matched **`4/4` (`hash_match=True`)**.
- **Version progression (`1 → 2 → 3 → 4`):** `incidents.version` stores only the current version (`4`). Intermediate versions `1` (`created`), `2` (`attached`), and `3` (`cleared` error-ratio) are **inferred** from the 4 persisted anomaly events and `ADR-022`'s version-increment contract (not stored as version snapshots on `incident_events`).
- **Timestamp precision:** `incident_events.payload` JSONB preserves full Go nanosecond `RFC3339Nano` (`19:12:18.365982643Z`), while PostgreSQL `TIMESTAMPTZ` columns store microsecond precision (`19:12:18.365982+00:00`).

### Traffic & Prometheus Cross-Check ([traffic.log](traffic.log), [queries/](queries/))

- Raw `traffic.log` (`477` requests, `elapsed_s=359.557`, `effective_rps=1.327`, `477/477` unique `X-Request-ID`s):
  - `427` HTTP `201` (**`89.5178%`**), `50` contiguous HTTP `504` (**`10.4822%`**, `seq=164..213`, `19:11:50Z–19:13:54Z`), `0` `402`/`4xx`/`502`/generator transport errors.
  - Client latency: `min=1.48 ms`, `avg=215.05 ms`, `max=2024.33 ms`.
- Prometheus deltas match exactly: `order-service` `201` `+427`, `504` `+50`, `502` `+0`; `dependency` `success` `+427`, `timeout` `+50`, `transport_error` `+0`; `payment-service` `200` `+477` (`1278 → 1755`).
- Final state: [toxiproxy-proxies.json](toxiproxy-proxies.json) `enabled: true`, `toxics: []`; [prometheus-targets.json](prometheus-targets.json) both targets `up`.

---

## Derived Durations

Manual injection (`19:11:49Z`) and removal (`19:13:58Z`) have **second-level precision (`±1 s`)**.

| Interval | Value | Notes |
|---|---|---|
| Approximate fault duration | **`129.0 s`** | `19:11:49Z → 19:13:58Z` (±1–2 s) |
| Latency detection time | **`29.366 s`** | `19:11:49Z → 19:12:18.365982643Z` |
| Error-rate detection time | **`39.366 s`** | `19:11:49Z → 19:12:28.366253171Z` (`+10.000 s` stagger) |
| Manual removal to both clearances | **`59.929 s`** | `19:13:58Z → 19:14:57.929390308Z` |
| Confirmation → log `created` | **`53.814 ms`** | Full end-to-end (adapter + coord + DB tx + log write) |
| Confirmation → log `attached` | **`30.637 ms`** | Full end-to-end |
| Confirmation → log `error-rate cleared` | **`24.400 ms`** | Full end-to-end (processed first per fixed rule order) |
| Confirmation → log `latency cleared` | **`31.491 ms`** | Full end-to-end (queued behind error-rate clear in FIFO batch) |

## Artifact Inventory & Reproduction

- [chaospilot-api.log](chaospilot-api.log), [traffic.log](traffic.log), [postgres-records.json](postgres-records.json)
- [environment.json](environment.json), [query_definitions.json](query_definitions.json), `queries/01_*.json`–`10_*.json`
- [prometheus-targets.json](prometheus-targets.json), [toxiproxy-proxies.json](toxiproxy-proxies.json), [summary.json](summary.json)

```bash
./scripts/generate-traffic.sh --duration 360 --interval 0.5 | tee /tmp/chaospilot-experiment-013-traffic.log
./scripts/fault-inject.sh timeout --latency-ms 3000
./scripts/fault-clear.sh
```
