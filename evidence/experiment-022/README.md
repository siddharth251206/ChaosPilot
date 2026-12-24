# Experiment 022 — Live Graceful Traffic Summary & Committed Runner Verification

Archived verbatim from `$HOME/chaospilot-evidence/runner-runs/exp-022-latency-01/` on `2026-12-24` (`ADR-039`, `EV-051`).

## Source Provenance

* **Git commit:** `fb7edfa43763f3c0777b16bd1e4f67ca818c3f00` (`HEAD` at time of execution; clean committed checkpoint — verified via `git log -1`).
* **Runner version:** `1.0`.
* **Traffic generator shutdown:** `rc=0`, `forced_kill=false`, `provenance="script_summary"`, `completeness="complete"` — **confirms live end-to-end verification of the `SIGTERM` graceful summary-footer fix.**
* **Evidence completeness:** `status="complete"`, `notes=[]`.

## Identifiers & Run Outcome

* **Status / exit code:** `COMPLETED` / `0` (`cleanup_verified: true`, `operator_intervention_required: false`, `ambiguous_injection_outcome: false`).
* **Scenario:** `latency_1000ms` (`payment-service`, `chaospilot-latency`, `1000 ms`, `jitter=0`, `toxicity=1.0`, `downstream`).
* **Incident:** `inc-1c47777e2157a96e820af25331f040dc` (`OPEN`, `v8` — historical open incident reused).
* **Opening anomaly:** `anom-d38f040cb9af8e9eeff1990667295d9b9144100338f1907563b9961b2f270253` (`order-service`, `http_p95_latency`).
* **Clearing anomaly:** `anom-74d00ced8e0c6dbe6b932ffc5980aa60e5e96c4b6f45c078b4b6d33c12d3b9c4`.
* **Safety invariants verified read-only:** dispatch budget `6 | 0 | 5`, `incidents=2`, `anomalies=13` (`+1`), `active_anomalies=0`, `investigations=11`, `dispatch_jobs=4`, `recovery_actions=1`, `recovery_verifications=1`, `proxy-final.json` `enabled: true` with `toxics: []`.

## Verified Timings (Single Trial `n=1`, Exact Nanosecond Match)

Single trial (`n=1`) — **not** statistical `MTTD`/`MTTR`, **not** autonomous recovery, and **not** verified incident resolution.

| Metric | Value (`ms`) | Verification |
|---|---:|---|
| `ttd_from_inject_end_ms` | `23259.177867` | Exact ns match |
| `ttd_from_inject_begin_ms` | `23323.466867` | Exact ns match |
| `first_observed_to_confirmation_ms` | `10000.255804` | Exact match with `reliability-report.json` |
| `fault_duration_ms` | `25035.097` | Exact ns match |
| `fault_removal_to_clearance_ms` | `67987.913` | Manual/runner removal to clearance — NOT `MTTR` |
| `active_anomaly_duration_ms` | `69763.832133` | Exact match with `reliability-report.json` |
| `baseline_anomaly_count` | `0` | `129` healthy baseline requests, `0` errors |

## Traffic Verification ([traffic.log](traffic.log))

* `provenance="script_summary"`, `completeness="complete"`, `elapsed_s=165.135`, `effective_rps=1.665`.
* `275/275` HTTP `201` (`275` unique `req_id`s, `0` duplicates, `0` malformed, `0` `5xx`, `0` transport errors).
* Latency (`ms`): `min=1.68`, `avg=62.52`, `max=1019.18`.
* Fault-window requests (`>= 100 ms`): `17` inside `17:50:10Z–17:50:35Z`.

## Prometheus Cross-Check ([prometheus-exports.json](prometheus-exports.json))

* `order_up` & `payment_up`: `1.0` (`40/40` samples).
* `order_p95_latency_seconds`: `0.002444–1.389063 s` (`36` samples).
* `dependency_p95_latency_seconds`: `0.002443–1.389063 s` (`36` samples).
* `payment_p95_latency_seconds`: `0.000950–0.001750 s` (`36` samples) — confirms delay originated on the proxy hop, not inside `payment-service`.
* `order_5xx_ratio`: empty (absent Prometheus series alone does **not** prove zero `5xx`; raw [traffic.log](traffic.log) independently establishes `275/275` HTTP `201` and `0` observed `5xx` responses).
