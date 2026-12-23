# Alternative Model Validation — `gemini-3.1-flash-lite` & Frozen Revision Authorization

- **Date:** `2026-12-23` (UTC)
- **Context:** After Experiment 017 (`inv-468cdee366888cc608e369ea41e09428`) hit Gemini `3.5 Flash-Lite` upstream `HTTP 503`, both Go and Python configured model identifiers were switched to `gemini-3.1-flash-lite`.
- **Unauthorized revision attempt (`full-rca.json`):** Rejected with **`HTTP 409`** (`authorization_required: "explicit operator authorization is required for a new investigation revision"`).
- **Explicitly authorized revision 2 (`full-rca-revision2.json`):**
  - Investigation ID: `inv-28efba7d53bb2e1ee89dd91a3ea551d5` (`revision=2`, `previous_investigation_id=inv-468cdee366888cc608e369ea41e09428`)
  - Authorization reason: `"Validate alternative Gemini 3.1 Flash-Lite model after previous provider HTTP 503 failure"`
  - Outcome: **`HTTP 201` `COMPLETED`** (`finish_reason=STOP`, `model_version=gemini-3.1-flash-lite`)
  - Telemetry: `evidence_fetches=0`, `model_requests_initiated=1`, `model_responses_completed=1`, `validation_retries=0`, `prompt_tokens=22305`, `output_tokens=1100`, `total_tokens=23405`, `duration_ms=5982.647`
  - **Frozen evidence reuse verified:** `snapshot_id` (`evid-01da0b72...`) and `evidence_content_digest` / `frozen_context_digest` (`sha256:cf05eda1...`) match revision 1 (`inv-468cdee3...`) byte-for-byte in PostgreSQL (`postgres-investigations.json`).
  - **Semantic check:** Localized latency spike to `order-service->payment-service` with `2` verified citations (`1.318s` vs baseline `~0.002s`) and diagnostic-only recommendation `investigate_dependency` (never auto-promoted to recovery).
- **Missing artifacts:** Raw output from the earlier developer-reported synthetic structured-output probe (`HTTP 200`, `1.527s`, `65` total tokens) was not stored under `~/chaospilot-evidence/provider-validation/`; recorded as developer-reported rather than independently re-run.
- **No live recovery executed:** `recovery_actions` count = `0`, `recovery_verifications` count = `0`.

## Experiment 018 Authorized Revision 2 (`exp018-revision2.json`)

- **Context:** Post-Phase 9.5 deployment validation reusing Experiment 018's historical episode (`anom-11d7e573f9cdcc4face6b5d6c9c18e4b21baee0af85bc7b1b2a9eb278afd4566`) after the original revision `1` (`inv-1a4b7a6258a496634a3dab7aa1f1c109`) timed out at `15028.63 ms`.
- **Outcome:** **`HTTP 201` `COMPLETED`** (`replayed=false`, `revision=2`, `previous_investigation_id=inv-1a4b7a6258a496634a3dab7aa1f1c109`, `investigation_id=inv-067e7321e44081fa3827ba78db3bed40`, `model_version=gemini-3.1-flash-lite`, `finish_reason=STOP`).
- **Telemetry:** `evidence_fetches=0`, `model_requests_initiated=1`, `model_responses_completed=1`, `validation_retries=0`, `prompt_tokens=22211`, `output_tokens=1176`, `total_tokens=23387`, `duration_ms=3215.527`.
- **Frozen evidence reuse verified:** `snapshot_id` (`evid-180671e6...`) and `evidence_content_digest` / `frozen_context_digest` (`sha256:908e3a21...`) match revision `1` byte-for-byte, while `execution_config_digest` changed (`sha256:e4998f1e...` → `sha256:f7f8d49f...`).
- **Semantic check:** Localized spike to `order-service->payment-service` with `2` verified citations (`1.351923076923077 s` at `2026-12-23T17:32:25.301000118Z`) and diagnostic-only recommendation `investigate_dependency`.
- **Important qualification:** Because `3215.527 ms` is well below the old `15.0s` client timeout, **do not claim that the longer `45s` timeout caused this success**. It confirms the hardened Phase 9.5 configuration deployed cleanly and executed a valid historical revision without error or premature termination.
