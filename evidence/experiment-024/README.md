# Experiment 024 — Live Runner v2.0 `disconnect` Verification

* **Executed run:** `exp-024-disconnect-01` (from clean committed `d6e9ecb`, `schema_version: "2.0"`)
* **Status:** `COMPLETED`, `exit_code: 0`, `cleanup_verified: true`, `operator_intervention_required: false`, `evidence_completeness: "complete"`
* **Fault:** `payment-service` proxy disabled (`enabled=false, toxics=0`), clean-only restore verified unchanged identity and zero toxics before `POST enabled=true`.
* **Proxy verification:** Initial `enabled=true, toxics=0` → during `enabled=false, toxics=0` → final `enabled=true, toxics=0`.
* **Episode (`inc-1c47777e2157a96e820af25331f040dc`):**
  * Rule: `http_error_ratio_5xx`
  * Opening Event ID: `anom-28785f4dd367923b2f1eefb0f2d4ad3666d7096a7163a46917a1a1cbebba50f6`
  * Clearing Event ID: `anom-3b7cb2ac39810a586f577d315d76b01d207c6ffd8962e3be577d572dddf50e32`
  * TTD (inject end): **`21725.949 ms`** (`21761.525 ms` from begin)
  * Breach confirmation: `10000.647 ms`
  * Fault duration: `25922.260 ms`
  * Removal → clearance: `67617.899 ms`
  * Active anomaly duration: `71814.210 ms`
* **Traffic (`provenance: "script_summary"`, cross-checked against raw `traffic.log`):** `312` total (`264` HTTP `201`, `48` HTTP `502`, `0` transport errors, `min 1.51 ms`, `avg 2.51 ms`, `max 8.47 ms` — fast-fail behavior).
  * `baseline`: `130/130` HTTP `201`
  * `fault`: `46/46` HTTP `502` (expected fault responses)
  * `post_fault`: `132/132` HTTP `201`
  * `ambiguous_boundary`: `4` (`2` HTTP `201`, `2` HTTP `502`)
* **Schema validation:** Both archived reliability reports pass `contracts/reliability-report.v1.schema.json` (Draft 2020-12).
* **Safety invariants:** Zero Gemini calls (`budget|6|0|5`), `recovery_actions=1`, `recovery_verifications=1`, all 3 runtime flags `false`.
* **Qualifications:** Single trial (`n=1`), NOT statistical `MTTD`/`MTTR`. Toxiproxy lacks atomic CAS.
