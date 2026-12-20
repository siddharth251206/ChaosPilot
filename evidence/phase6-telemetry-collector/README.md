# Phase 6.2 — Telemetry Collector Live Verification Observations

> **Provenance:** Transcribed developer observations from two executions of `TestLiveTelemetrySnapshot` on **20 December 2026** against the local Prometheus instance (`http://127.0.0.1:9090`). Verbatim terminal logs and omitted JSON fields are **not** fabricated here.

## 1. Active Traffic Snapshot (Transcribed)

- **Evaluation time:** `2026-12-20T16:24:25.159699529Z`
- **Window:** `60s`
- **Snapshot status:** `complete` (`queries_succeeded: 7`, `queries_failed: 0`)
- **Order Service:**
  - Availability: `1`
  - Request rate: `1.5884318343649013` `requests_per_second`
  - Estimated request count (`increase()`): `95.30591006189408` `requests_estimated`
  - HTTP `5xx` ratio: `0`
  - p95 latency: `0.002825000000000005` `seconds`
  - Payment dependency success rate: `1.5884318343649013` `ops_per_second`
  - Payment dependency p95 latency: `0.00249078947368421` `seconds`
- **Payment Service:**
  - Availability: `1`
  - Request rate: `1.69794785656905` `requests_per_second`
  - Estimated request count (`increase()`): `101.876871394143` `requests_estimated`
  - HTTP `5xx` ratio: `0`
  - p95 latency: `0.00095` `seconds`
- **Test result:** `PASS` (reported package runtime: `0.023s` — **not** collector performance latency)

## 2. Idle Traffic Snapshot (Transcribed)

- **Evaluation time:** `2026-12-20T16:26:22.59668522Z`
- **Window:** `60s`
- **Snapshot status:** `complete` (`queries_succeeded: 7`, `queries_failed: 0`)
- **Both services:**
  - Availability: `valid`, value `1`
  - Request rate: `valid`, value `0`
  - Estimated request count: `valid`, value `0`
  - HTTP `5xx` ratio: `missing`
  - p95 latency: `non_finite`, raw value `NaN`
- **Order-to-Payment dependency:**
  - Success rate: `valid`, value `0`
  - p95 latency: `non_finite`, raw value `NaN`
- **Test result:** `PASS` (reported package runtime: `0.012s` — **not** collector performance latency)

## 3. Semantic Clarifications

- **Execution completeness vs. measurement validity:** `status: "complete"` means all `7` PromQL queries executed cleanly—not that every service has valid active traffic measurements (as shown in the idle snapshot above).
- **Valid zero vs. missing vs. non-finite:** `0` is a valid zero rate/count; `missing` indicates absent series (e.g., guarded zero-traffic denominator); `non_finite` (`NaN`) indicates undefined histogram quantile with zero observations.
- **Estimated counts vs. exact counters:** Prometheus `increase()` produces extrapolated floating-point estimates across scrape boundaries, not exact integer request counts.
- **Evaluation timestamps vs. raw scrape freshness:** `evaluation_time` is the instant-query parameter passed to Prometheus, not the timestamp of the underlying raw scrape samples.
- **Test runtime vs. performance:** `0.023s` / `0.012s` reflect local Go test package execution time, not production collector throughput or latency benchmarks.
