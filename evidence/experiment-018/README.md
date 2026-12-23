# Experiment 018 — `gemini-3.1-flash-lite` Investigation Timeout (`15028.63 ms`)

- **Date:** `2026-12-23` (UTC)
- **Incident / Episode:** `inc-ceecf6d702b7435874fe2769cdadbaa2` / `anom-11d7e573f9cdcc4face6b5d6c9c18e4b21baee0af85bc7b1b2a9eb278afd4566`
- **Fault:** `chaospilot-latency` (`1000 ms`, `jitter=0`, `toxicity=1.0`, downstream on `payment-service`), injected `2026-12-23T17:32:04.554966937Z`
- **Investigation:** `inv-1a4b7a6258a496634a3dab7aa1f1c109` (revision `1`, model `gemini-3.1-flash-lite`)
  - HTTP status from Go API: `504` (`TIMED_OUT`, `failure_reason: "timeout"`, `error_detail: "gemini request timed out"`)
  - Investigator log: `POST /api/v1/investigations/execute-frozen HTTP/1.1" 503 Service Unavailable`; **no upstream Gemini HTTP status line was recorded** (client-side `asyncio.wait_for` / `httpx.Timeout` fired at `15.0s`)
  - Telemetry: `evidence_fetches=0`, `model_requests_initiated=1`, `model_responses_completed=0`, `validation_retries=0`, `duration_ms=15028.63`, tokens `NULL`
  - Frozen evidence digest: `sha256:908e3a21327895ea8200bcdd748417882037f587a2dd6e8575a251ac9beb4e27` (`snapshot_id: evid-180671e6fbf47f758b106b3cbaa2176377cf9ee71fb44d5c5f9d341b4f594093`)
- **Recovery actions executed:** **`0`** (stopped safely per runbook; anomaly cleared `2026-12-23T17:35:30.888647Z` after manual fault removal)
- **Prometheus peaks (`prometheus-summary.json`, `17:31Z–17:36:30Z`):** `order_p95_peak_s=1.475`, `dep_p95_peak_s=1.475`, `payment_p95_peak_s=0.0009711`
- **Missing artifacts:** `chaospilot-api.log` was not saved in `~/chaospilot-evidence/experiment-018/`; `traffic.log` contains `615` lines (`17:30:22Z`–`17:37:30Z`, including `73` requests `>= 1000 ms`, `max_ms=1017.79`) without a summary footer; exact manual fault-removal timestamp was not recorded in `timeline.txt`.
- **Root cause:** `CHAOSPILOT_GEMINI_TIMEOUT_S=15.0` fired before `gemini-3.1-flash-lite` returned a response. Addressed by Phase 9.5 configurable timeout budget hardening (`ADR-037`).
- **Subsequent validation:** Authorized revision `2` (`inv-067e7321e44081fa3827ba78db3bed40`, archived at [../provider-validation-gemini-31/exp018-revision2.json](../provider-validation-gemini-31/exp018-revision2.json)) completed in `3215.527 ms` reusing the identical frozen evidence digest (`sha256:908e3a21...`). Because `3215.527 ms` is below the prior `15s` limit, the longer `45s` timeout did **not** cause that success.
