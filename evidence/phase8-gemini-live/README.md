# Phase 8.4 — Live Gemini RCA Investigation Verification

## Overview

First two real end-to-end bounded LangGraph investigations executed manually by the developer against the live Go control plane (`chaospilot-api`) and Google Gemini (`gemini-3.5-flash-lite`) on `2026-12-21` UTC.

- **Exp 013 live result (`3000 ms` downstream delay vs `2000 ms` timeout):** [rca-exp013.json](rca-exp013.json)
- **Exp 014 live result (`1000 ms` downstream delay, zero errors/timeouts):** [rca-exp014.json](rca-exp014.json)
- **Independent verification & derived summary:** [evaluation.json](evaluation.json)

## Actual Measured Results

| Metric | Exp 013 | Exp 014 |
|---|---:|---:|
| Model (`configured` / `modelVersion`) | `gemini-3.5-flash-lite` | `gemini-3.5-flash-lite` |
| HTTP status | `200` | `200` |
| Investigation status | `completed` | `completed` |
| Reported duration (`ms`) | `6833.233` | `4338.180` |
| Input tokens (`prompt_tokens`) | `25658` | `22644` |
| Output tokens (`output_tokens`) | `1217` | `1242` |
| Total tokens (`total_tokens`) | `26875` | `23886` |
| Evidence fetches | `1` | `1` |
| Model attempts | `1` | `1` |
| Validation retries | `0` | `0` |
| Evidence citations | `3` | `3` |

### Derived Combined Measurements (`n = 2`)

- `2/2` investigations completed and passed full Draft 2020-12 JSON Schema, Pydantic v2, canonical digest, citation ID, value, and exact nanosecond timestamp validation.
- Mean reported duration: **`5585.7065 ms`**
- Total input tokens: **`48302`** (`mean = 24151.0` per investigation)
- Total output tokens: **`2459`**
- Total tokens: **`50761`**
- *Token-optimization baseline note:* High input token counts (~`24.2k` tokens/run) reflect full raw `bounded_samples` arrays serialized inside the prepared context; reducing input tokens is tracked as a separate future optimization while preserving these numbers as the baseline.

## Semantic Evaluation (Beyond Schema Validity)

| Case | Known Ground Truth | Model Localization & Action | Semantic Assessment |
|---|---|---|---|
| **Exp 013** | `3000 ms` downstream Toxiproxy delay vs `2s` client timeout | `order-service->payment-service`; cites `dependency_p95_latency` (`2.080 s`), `error_ratio_5xx` (`0.2549`), `timeout` (`0.237 ops/s`) at `19:12:28.366Z`; `investigate_dependency -> payment-service` | **Accurate dependency failure localization & symptom attribution.** Appropriately stopped short of claiming an injected proxy fault; flagged deferred workload logs. |
| **Exp 014** | `1000 ms` downstream Toxiproxy delay (`0` errors/timeouts) | `order-service` (`dependency_path: [order-service, payment-service]`); cites `order-service` `p95` (`1.352 s`), `dependency_p95_latency` (`1.352 s`), and `payment-service` internal `p95` (`0.95 ms`) at `11:03:39.629Z`; `investigate_dependency -> payment-service` | **Strong contrast isolation.** Correctly omitted timeout/5xx claims and contrasted healthy internal `payment-service` latency against degraded dependency call latency. Minor nuance: set `affected_component` to `order-service` rather than `order-service->payment-service` (though `dependency_path` and `target_component` correctly implicate the dependency call). |

> [!IMPORTANT]
> **Explicit Non-Claims (`n = 2`):**
> - Do **not** claim 100% RCA accuracy, calibrated confidence (`0.85` appeared identically on both runs despite differing symptom severity), statistically established `MTTI`, or measured monetary cost.
> - Dependency failure localization from metrics is **distinct** from definitively identifying the injected Toxiproxy fault itself.

## Reproducible Verification Methodology

1. Validate both JSON files against `contracts/investigation-result.v1.schema.json` and `contracts/rca-proposal.v1.schema.json` using `Draft202012Validator` + `FormatChecker`.
2. Recompute canonical `evidence_content_digest` from the corresponding prepared contexts (`prepared-exp013.json`, `prepared-exp014.json`) and confirm verbatim match.
3. Run `validator.validate_rca_proposal()` against the corresponding snapshots (`exp013-evidence.json`, `live-go-exp014-post-rebuild.json`).
4. Scan raw outputs for credential leakage (`AIza...`, `x-goog-api-key`, `?key=`).
