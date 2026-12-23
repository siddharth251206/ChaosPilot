# Experiment 019 — First Live Operator-Approved AI-Assisted Closed-Loop Recovery

- **Date:** `2026-12-23` (UTC)
- **Outcome:** **`RESOLVED`** — first live, operator-approved, AI-assisted closed-loop recovery verified end-to-end across all 7 containers (`OPEN` → `INVESTIGATING` → `RECOVERY_PENDING` → `RECOVERING` → `VERIFYING` → `RESOLVED`).
- **Authoritative Identifiers:**
  - Incident: `inc-ceecf6d702b7435874fe2769cdadbaa2` (final status `RESOLVED`, `version=23`, `resolved_at=2026-12-23T17:59:29.187252Z`)
  - Opening event: `anom-9bd837d2899ccb6ac1ec8cd98e069a9c9f74c9c51304ea151b1da357eb52ee9a` (`http_p95_latency`, cleared `2026-12-23T17:59:24.202785Z`)
  - Investigation: `inv-fe97af43ce7ba3e858f1ec4648685667` (`COMPLETED`, `gemini-3.1-flash-lite`, `revision=1`)
  - Policy decision: `pdec-5b96389967738805c6ae1aa24b252567d34c0ee207f48592d680a5f82a05bf97` (`ALLOW`, `is_execution_authorization=false`, `policy-v1.0`)
  - Operator approval: `appr-6bfb79e2e917b95b36d4bb4cf1ce7f0d` (`approved_by=operator-owner`, consumed atomically by `ract-40ce2c23...`)
  - Recovery action: `ract-40ce2c230d32f8385b477c068d3acb36` (`remove_managed_latency_toxic`, `target=payment-service`, `blast_radius=1`, `COMPLETED`, `confirmed_removed`, `owner_token` cleared, `lease_expires_at=NULL`)
  - Verification: `rver-861322637dcf22ad1ecc94f218a8d0e7` (`VERIFIED_RECOVERED`, `15` observations: `12` `PRE_WINDOW_IGNORED` + `3` `QUALIFYING_HEALTHY`)

## Verified End-to-End Timeline & Derived Durations (UTC)

| Event | Timestamp (UTC) | Delta |
|---|---|---|
| Fault inject begin | `17:56:53.897257135Z` | — |
| Fault inject end | `17:56:53.974496240Z` | `0.077 s` |
| Anomaly confirmed (`http_p95_latency`) | `17:57:18.772448Z` | **`24.798 s`** TTD (from inject end) |
| Operator triggered investigation | `17:57:47.632627349Z` | `28.860 s` operator wait |
| Investigation completed (`gemini-3.1-flash-lite`) | `17:57:51.435395Z` | **`3639.925 ms`** model run (`23285` tokens, `0/1/1/0`) |
| Operator triggered approved recovery | `17:58:18.798668935Z` | `27.363 s` operator wait |
| Execution claimed (`RECOVERING`) | `17:58:18.892567Z` | `0.094 s` auth + claim |
| Actuator completed (`confirmed_removed`, `VERIFYING`) | `17:58:18.912414Z` | **`19.847 ms`** execution; `84.938 s` inject-end → toxic removed |
| Clean measurement window starts (`+60s`) | `17:59:18.912414Z` | `12` `PRE_WINDOW_IGNORED` observations |
| Anomaly cleared (`ok`) | `17:59:24.202785Z` | `125.430 s` from anomaly confirm (did **not** resolve incident) |
| Verified recovered & **`RESOLVED` (`v23`)** | `17:59:29.187252Z` | **`70.275 s`** verification; **`70.389 s`** recovery trigger → resolved; **`130.415 s`** anomaly confirm → resolved; **`155.290 s`** inject begin → resolved (`155.213 s` inject end → resolved) |

Final qualifying observation (`17:59:29.175442Z`): `http_p95_latency_seconds=0.0024803125`, `http_error_ratio_5xx=0`, `payment_dependency_failure_ratio=0`, `request_count_estimated=109.75477234034848`, `availability=1`.

## Evidence Preservation & Accidental Post-Exp-019 Run Qualification

After Experiment 019 resolved at `17:59:29.187252Z`, an accidental second traffic run (`18:08:29Z`–`18:12:02Z`) and fault (`18:11:13Z`, which opened a separate incident `inc-1c47777e2157a96e820af25331f040dc` at `18:11:36.907674Z`) overwrote four files in `~/chaospilot-evidence/experiment-019/`. Those overwritten files are **excluded** from this directory and **never** attributed to Experiment 019:
- `traffic.log` (`18:08:29Z`–`18:12:02Z`, excluded)
- `fault-injection.txt` (`18:11:13Z`, excluded)
- `proxy-during-fault.json` (`18:11Z`, excluded)
- `proxy-final.json` (`18:12Z`, excluded)

Original Experiment 019 telemetry was independently recovered from:
- Untouched raw artifacts: `action-final.json`, `anomalies-during-fault.json`, `incident-final.json`, `investigation.json`, `recovery-request.json`, `recovery.json`, `verification-final.json`.
- Timestamp-bounded extracts: [timeline-exp019.txt](timeline-exp019.txt), [chaospilot-api-exp019.log](chaospilot-api-exp019.log) (`113` lines), [investigator-exp019.log](investigator-exp019.log) (`4` non-healthz lines confirming `HTTP 200` on `/evidence`, `/prepare`, Gemini `generateContent`, and `/execute-frozen`).
- Read-only PostgreSQL snapshot: [postgres-audit.json](postgres-audit.json) (`owner_token` excluded; verified `false`/cleared).
- `chaospilot-order-service-1` & `chaospilot-payment-service-1` Docker logs (`17:54:50Z`–`18:02:00Z`, prefix `cp-20261223T175452Z-2997`, `685/685` HTTP `201`/`200`): pre-fault `224` reqs (`avg=1.11 ms`), during-fault `55` reqs (`54` `≥ 1000 ms`, `avg=997.55 ms`, `max=1005 ms`, ending `17:58:18.910Z` at `759 ms` just `2 ms` before toxic deletion completed), post-action-to-resolved `129` reqs (`0` `≥ 100 ms`, `avg=1.09 ms`, `max=6 ms`); `payment-service` stayed `avg=0.010 ms`, `max=2 ms`.
- Prometheus `query_range` (`17:56:00Z`–`18:00:30Z`): peak `order_p95=1.475 s`, `dep_p95=1.475 s`, `payment_p95=0.0009779 s`, `0` HTTP `5xx`.

## Runtime Safety State Verified Post-Experiment

- `CHAOSPILOT_RECOVERY_ENABLED=false` (live container and `deploy/.env`)
- `CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED=false` (live container and `deploy/.env`)
- `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false` (live container and `deploy/.env`)
- `toxiproxy-cli list`: `payment-service [::]:8666 payment-service:8082 enabled 0` (zero active toxics)
- `recovery_global_guard.active_blast_radius=0`; `investigation_dispatch_budget`: unchanged `4/0/4`.

## Qualifications & Limitations

- **Operator-approved, NOT fully autonomous:** Operator explicitly triggered both investigation and recovery with scope-bound approval (`appr-6bfb79e2...`, `28.860 s` and `27.363 s` human waits).
- **Single lab run (`n=1`):** Does **not** establish statistical `MTTD`/`MTTI`/`MTTR` improvement or production-scale throughput.
- **No direct raw client-generator `traffic.log` or Toxiproxy fault snapshot** survives for Experiment 019 due to the post-experiment overwrite; recovered Docker service logs and Prometheus history fill the telemetry gap transparently.
