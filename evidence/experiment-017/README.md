# Experiment 017 — Controlled Live Recovery Attempt (Stopped Safely on Gemini `HTTP 503`)

- **Date:** `2026-12-23` (UTC)
- **Incident / Episode:** `inc-ceecf6d702b7435874fe2769cdadbaa2` / `anom-0b047595a70d3763aa832d86cfc291196ae571e69e984ccfd995efc69d424feb`
- **Fault:** `chaospilot-latency` (`1000 ms`, `jitter=0`, `toxicity=1.0`, downstream on `payment-service`), injected `2026-12-23T17:05:32.428422075Z`
- **Investigation:** `inv-468cdee366888cc608e369ea41e09428` (revision `1`, model `gemini-3.5-flash-lite`)
  - Outcome: **`UNCERTAIN`** (`failure_reason: "provider_error"`, `error_detail: "gemini upstream error (HTTP 503)"`)
  - Telemetry: `evidence_fetches=0`, `model_requests_initiated=1`, `model_responses_completed=0`, `validation_retries=0`, `duration_ms=3266.121`, tokens `NULL`
  - Frozen evidence digest: `sha256:cf05eda129ba3e6aeec4a1ffa7570565b7ba9dd68a38852ad3cd3a56a62b8008` (`snapshot_id: evid-01da0b72da3fff19e578d39e02ceaca179ea1d6ec2fb774e1ed72c01a6a20b3b`)
- **Recovery actions executed:** **`0`** (stopped safely per runbook; anomaly cleared `2026-12-23T17:10:59.333556Z` after manual fault removal)
- **Traffic-generator reconciliation ([traffic-reconciliation.json](traffic-reconciliation.json)):**
  - **`traffic.log` is a POST-FAULT recovery/baseline log, NOT the fault-period traffic log.** It spans `2026-12-23T17:10:37Z`–`17:22:36Z` (`5m 05s` after fault injection), recording `total=1325`, `http_2xx=1325`, `http_5xx=0`, `transport_errors=0`, `elapsed_s=719.754`, `effective_rps=1.841`, `latency_ms_min=1.54`, `avg=3.20`, `max=23.21` (`0` requests `>= 100 ms`). This matches Prometheus over `17:10:35Z`–`17:22:45Z` (`+1325` HTTP `201`, p95 max `0.0205 s` at `17:10:45Z`, steady max `0.0039 s` after `17:11:30Z`).
  - **Actual fault-period Prometheus window (`17:05:30Z`–`17:10:35Z`):** `+103` HTTP `201` requests (`319 -> 422`), with sustained `order_p95` and `dep_p95` plateau of **`1.475 s`** (`17:06:30Z`–`17:07:45Z`) and last request increase scraped between `17:07:50Z`–`17:07:55Z`. The counter step rose from `+3/5s` (`0.6 rps`) to `+9/5s` (`1.8 rps`) between `17:07:45Z`–`17:07:50Z` and post-aging p95 fell to `0.002425 s` at `17:08:45Z`, indicating fault removal occurred around `17:07:45Z` (inferred, not logged).
  - **The fault-period traffic-generator log covering those `103` requests is missing / not archived.** Never cite `latency_ms_max=23.21` as fault-period client latency.
- **Prometheus peaks (`prometheus-summary.json`, `17:04Z–17:12Z`):** `order_p95_peak_s=1.475`, `dep_p95_peak_s=1.475`, `payment_p95_peak_s=0.0009779`
- **Missing artifacts:** Fault-period traffic-generator log (`17:05:30Z`–`17:07:55Z`); exact manual fault-removal timestamp in `timeline.txt`; no recovery action/verification JSON exists because no recovery was executed.
- **Safety outcome:** Fail-closed safety held — zero automatic retries, zero recovery mutations, zero fabricated RCA results.
