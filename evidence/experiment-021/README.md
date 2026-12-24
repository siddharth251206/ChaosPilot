# Experiment 021 — First Automated Runner Controlled Latency Trial

Archived verbatim from `$HOME/chaospilot-evidence/runner-runs/exp-021-latency-01/` on `2026-12-24` (`ADR-039`, `EV-050`). Original `summary.json` is preserved byte-identical.

> [!IMPORTANT]
> **Uncommitted source limitation:** Experiment 021 was executed from an **uncommitted working tree** based on Git commit `9256be8ee2253e68c0c9d1888d9a4d403fc7263c` (`HEAD`). Do **not** treat `9256be8` as the exact executed source of `scripts/experiment_runner.py`. Exact pre-modification SHA-256 hashes of the executed scripts were captured before Phase 10.3.2 traffic-evidence hardening:
>
> * `scripts/experiment_runner.py`: `1d341e8553ae6480f5c853a77aa96713194a98482cae694daa494dffbfc8560f`
> * `scripts/generate-traffic.sh`: `6a971733a9059e63c4807ff02092b991b0ff2f992de45a37d65187ad87cd55fd`
> * `scripts/fault-inject.sh`: `58ce15644694caa2b42d41bdd4935743ffc39f0f43b34f2074df60b2517980d4`
> * `scripts/fault-clear.sh`: `d4830089ea4e8d3917cbd6a9afa39f0acecc670b7001cc58bb0168d54dad29df`
> * `scripts/fault-status.sh`: `15dd1cab32a0035c9818188fd69acc6d4f1ffe78ece55ed243510de7111524e6`

## Identifiers & Run Outcome

* **Status / exit code:** `COMPLETED` / `0` (`cleanup_verified: true`, `operator_intervention_required: false`, `ambiguous_injection_outcome: false`).
* **Scenario:** `latency_1000ms` (`payment-service`, `chaospilot-latency`, `1000 ms`, `jitter=0`, `toxicity=1.0`, `downstream`).
* **Incident:** `inc-1c47777e2157a96e820af25331f040dc` (`OPEN`, `v6` — historical open incident reused; no new incident created).
* **Opening anomaly:** `anom-1e1ce3726d36ce8f2217ff8a071de26db454b7cfa4054d2dbc9f5b8a1805ad23` (`order-service`, `http_p95_latency`).
* **Clearing anomaly:** `anom-240e38be7edbe247e67b09defb3fad110b84197b70d81ecd3979aba7b1cbd0fe`.
* **Safety invariants verified read-only:** dispatch budget `6 | 0 | 5`, `investigations=11`, `dispatch_jobs=4`, `recovery_actions=1`, `recovery_verifications=1`, `active_anomalies=0`, `proxy-final.json` `enabled: true` with `toxics: []`.

## Timing Verification (Original vs Nanosecond-Precision Recomputation)

Single trial (`n=1`) — **not** statistical `MTTD`/`MTTR`, **not** autonomous recovery, and **not** verified incident resolution.

| Metric | Original `summary.json` | Recomputed (ns precision) | Note |
|---|---:|---:|---|
| `ttd_from_inject_end_ms` | `25371.104` | `25371.104692` | `fault_inject_end_at` → Go `confirmed_at` (`17:40:09.997374692Z`) |
| `ttd_from_inject_begin_ms` | `25420.653` | `25420.653692` | `fault_inject_begin_at` → Go `confirmed_at` |
| `first_observed_to_confirmation_ms` | `9999.034633` | `9999.034633` | Matches `reliability-report.json` (`breach_confirmation_ms`) |
| `fault_duration_ms` | `30084.791` | `30084.791000` | `fault_inject_end_at` → `fault_clear_end_at` |
| `fault_removal_to_clearance_ms` | `65062.14` | `65062.140000` | `fault_clear_end_at` → PG `cleared_at` (`17:41:19.773201Z`); NOT `MTTR` |
| `active_anomaly_duration_ms` | `69775.827` | `69775.826308` | Python `datetime` truncated `.997374692` → `.997374` (`0.000692 ms` delta vs Go) |
| `baseline_anomaly_count` | `0` | `0` | `129` healthy baseline requests, `0` errors |

## Independent Traffic-Log Reconciliation (Separate from Original `summary.json`)

Original `summary.json` recorded `traffic: {"available": false, "unavailable_reason": "traffic_summary_not_found"}` because `generate-traffic.sh` lacked a `SIGTERM` handler and exited on `SIGTERM` (`rc=-15`, `Terminated`) before emitting its summary footer.

Reconciling the `270` complete per-request records in [traffic.log](traffic.log) independently:
* **Valid records:** `270` (`270` unique `req_id`s, `0` duplicates, `0` malformed lines, `1` `Terminated` shutdown line).
* **HTTP status distribution:** `270/270` HTTP `201`, `0` transport errors.
* **Recorded latency (`ms`):** `min=1.65`, `avg=74.55`, `max=1008.36`.
* **Fault-window latency (`>= 100 ms`):** `20` requests inside `17:39:45Z–17:40:14Z` (`min=324.44 ms`, `max=1008.36 ms`), matching `[17:39:44.626Z, 17:40:14.711Z]`.

## Prometheus Cross-Check ([prometheus-exports.json](prometheus-exports.json))

* `order_up` & `payment_up`: `1.0` across `40/40` samples.
* `order_p95_latency_seconds`: `0.002446–1.414474 s` (`36` samples).
* `dependency_p95_latency_seconds`: `0.002402–1.414474 s` (`36` samples).
* `payment_p95_latency_seconds`: flat `0.000950–0.000963 s` (`36` samples) — confirms delay originated on the proxy hop, not inside `payment-service`.
* `order_5xx_ratio`: empty (no `5xx` time series present — an absent Prometheus series alone does **not** prove zero `5xx` responses; the raw [traffic.log](traffic.log) independently establishes `270/270` HTTP `201` and `0` observed `5xx` responses).
* **Pending live verification:** The `SIGTERM` graceful summary-footer fix in `scripts/generate-traffic.sh` and `script_summary` provenance path in `scripts/experiment_runner.py` were verified against the local mock server (`test-scripts.sh` `4h`) and unit tests, **not** yet in a live Compose runner trial.
