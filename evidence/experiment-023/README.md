# Experiment 023 — Live Runner v2.0 `timeout_3000ms` Multi-Rule Verification

* **Executed run:** `exp-023-timeout-02` (from clean committed `d6e9ecb`, `schema_version: "2.0"`)
* **Preserved prior failure:** `~/chaospilot-evidence/runner-runs/exp-023-timeout-01/` (`BASELINE_FAILED`, exit `12`, zero fault injected) remains preserved untouched outside this directory.
* **Status:** `COMPLETED`, `exit_code: 0`, `cleanup_verified: true`, `operator_intervention_required: false`, `evidence_completeness: "complete"`
* **Fault:** `chaospilot-latency` (`type=latency`, `stream=downstream`, `latency=3000ms`, `jitter=0`, `toxicity=1.0`) exceeding the `2000ms` Order Service dependency timeout.
* **Proxy verification:** Initial `enabled=true, toxics=0` → during `enabled=true, toxics=1 (3000ms)` → final `enabled=true, toxics=0`.
* **Incident correlation:** Both rules opened and correlated into existing unresolved `inc-1c47777e2157a96e820af25331f040dc` (`correlated_into_single_incident: true`, `0` missing/unexpected/duplicate anomalies).

| Rule | Opening Event ID | TTD (inject end) | Breach Confirm | Removal → Clear | Active Duration |
|---|---|---:|---:|---:|---:|
| `http_p95_latency` | `anom-a4f215ecc5027f32087d88e4a18162c225a058a40e4e94fb70a69f6c8d4319c1` | `28388.157 ms` | `11025.371 ms` | `58733.725 ms` | `66549.375 ms` |
| `http_error_ratio_5xx` | `anom-6e6ff086d6f8b2b8b89c6ff6478c11acb40cbd8729c47e8a2371a1072a8df644` | `33389.655 ms` | `10000.237 ms` | `58733.725 ms` | `61547.877 ms` |

* **Opening stagger:** `5001.498 ms` (`http_error_ratio_5xx` minus `http_p95_latency`).
* **Fault duration:** `36203.807 ms`.
* **Traffic (`provenance: "script_summary"`, cross-checked against raw `traffic.log`):** `255` total (`242` HTTP `201`, `13` HTTP `504`, `0` transport errors, `avg 114.64 ms`, `max 2122.32 ms`).
  * `baseline`: `129/129` HTTP `201`
  * `fault`: `13/13` HTTP `504` (expected fault responses)
  * `post_fault`: `111/111` HTTP `201`
  * `ambiguous_boundary`: `2/2` HTTP `201`
* **Schema validation:** Both archived reliability reports pass `contracts/reliability-report.v1.schema.json` (Draft 2020-12).
* **Safety invariants:** Zero Gemini calls (`budget|6|0|5`), `recovery_actions=1`, `recovery_verifications=1`, all 3 runtime flags `false`.
* **Qualifications:** Single trial (`n=1`), NOT statistical `MTTD`/`MTTR`. Toxiproxy lacks atomic CAS.
