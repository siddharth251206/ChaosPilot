# Experiment 020 — First Successful Live Automatic Investigation Dispatch

- **Date:** `2026-12-24` (UTC)
- **Outcome:** **`DISPATCHED` / `COMPLETED`** — first successful live, purely automatic, evidence-grounded AI investigation dispatch with **zero manual `POST /investigations` calls** and **zero recovery actions executed**.
- **Authoritative Identifiers:**
  - Incident: `inc-1c47777e2157a96e820af25331f040dc` (`OPEN`, `v4`, preserved from post-Exp-019 run; prior episode `anom-f1509c18...` cleared naturally at `16:53:34.924882Z` before fault injection)
  - Opening event: `anom-cefd44f7040c0bc9f2720112fa623246c47a44fc1501859f608ac31cd6c8ca15` (`http_p95_latency`, opened `16:57:50.626037Z`, cleared `17:00:44.848828Z`)
  - Dispatch job: `job-c84f75a30293bb5df694d72aae75d09f` (`DISPATCHED`, `reason=completed`, `reserved_model_attempts=2`, `consumed_model_attempts=1`, `owner_token` cleared)
  - Investigation: `inv-14dbf0e0708e97d333ca368c97fada31` (`COMPLETED`, `gemini-3.1-flash-lite`, `revision=1`, `finish_reason=STOP`, `owner_token` cleared)
  - Snapshot / Digest: `evid-4085e1428523c31e3fed2e4e23695954d764d45a37b9fe0ffb7988f3135cf090` / `sha256:e576098b06651b0a7e701f5f9cb628fb9c54ce6d32fdeca594253d1c1c92fdbc` (recomputed byte-identically from [evidence-snapshot.json](evidence-snapshot.json))

## Exact Timing Breakdown (Nanosecond Arithmetic)

| Interval | Timestamp Span (UTC) | Duration |
|---|---|---:|
| Fault inject end → anomaly confirm (TTD) | `16:57:25.606485139Z` → `16:57:50.626037Z` | **`25.019552 s`** (`25.086085 s` from inject begin) |
| Anomaly confirm → dispatch enqueued | `16:57:50.626037Z` → `16:57:50.660482Z` | `34.445 ms` |
| **Queue wait** (enqueued → claimed) | `16:57:50.660482Z` → `16:57:51.597305Z` | **`936.823 ms`** |
| Claimed → investigation requested (`/prepare`) | `16:57:51.597305Z` → `16:57:51.791781Z` | `194.476 ms` |
| **Investigation model/workflow duration** | `telemetry.duration_ms` (`started_at→completed_at`: `5972.778 ms`) | **`5963.847 ms`** (`22199` in / `1192` out / `23391` tot, `0/1/1/0`) |
| Investigation complete → dispatch finalized | `16:57:57.776149Z` → `16:57:57.782014Z` | `5.865 ms` |
| Anomaly confirm → dispatch finalized | `16:57:50.626037Z` → `16:57:57.782014Z` | **`7.155977 s`** (total dispatch pipeline, NOT model inference latency) |
| Manual fault clear end → anomaly cleared | `16:59:41.578660924Z` → `17:00:44.848828Z` | **`63.270167 s`** (`63.352261 s` from clear begin) |

## Budget, Deduplication & Safety Verification

- **Budget progression:** `4/0/4` → guarded SQL `UPDATE` (`budget-adjust.txt`) → `6/0/4` → reserved `2` at claim (`16:57:51.597Z`) → settled **`6/0/5`** (`1` actual attempt charged; remaining `1` unit still conservatively blocks any subsequent `2`-attempt auto-dispatch).
- **Zero manual trigger:** `0` `POST /api/v1/incidents/.../investigations` entries in [chaospilot-api.log](chaospilot-api.log).
- **Zero duplicates / historical backfill:** `dispatch_jobs` increased `3 → 4` (only `anom-cefd44f7...`); `anom-f1509c18...` was not backfilled; `inc-ceecf6d7...` remained `RESOLVED`/`v23`.
- **Zero recovery execution:** `recovery_actions=1` and `recovery_verifications=1` unchanged.
- **Post-experiment safety flags verified:** `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false`, `CHAOSPILOT_RECOVERY_ENABLED=false`, `CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED=false` (both live container & `deploy/.env`); `toxiproxy-cli list`: `payment-service` enabled with `0` toxics.

## Structural & Semantic RCA Evaluation

- **Schema, digest & citation validation:** **PASS** — Draft 2020-12 `evidence-snapshot` + `rca-proposal`, exact bit-identical SHA-256 digest (`sha256:e576098b...`), `2/2` citations exact on ID, value (`1.3642857142857143`), status (`valid`), and timestamp (`2026-12-24T16:57:50.625999928Z`).
- **Semantic grade:** **`PARTIAL_DEPENDENCY_PATH_CORRECT`**
  - **What succeeded:** Correctly localized degradation to `order-service->payment-service` and emitted diagnostic-only `investigate_dependency`.
  - **Important qualification:** Ground truth was a **Toxiproxy downstream network latency toxic (`1000 ms`)**. Inside both the frozen context and Prometheus (`115` samples), `dependency_p95_latency` spiked to `1.364 s` (plateau **`1.475 s`**), whereas **`payment-service` internal `http_p95_latency` stayed flat at `0.000950 s` (`max=0.000969 s`)**. Gemini partially conflated dependency latency with `payment-service` internal processing latency (*"The payment-service latency rose from a baseline of ~0.00095s to 1.36s"*), dismissed network congestion in `alternative_hypotheses`, and did **not** identify Toxiproxy specifically.
  - **Confidence (`0.85`):** Explicitly uncalibrated (`is_calibrated_probability=false`).

## Missing Artifacts & Provenance

- `postgres-before.json` was not saved prior to Step 2 in `$HOME/chaospilot-evidence/experiment-020/` (pre-state confirmed via `budget-adjust.txt`, historical job rows, and `incident_events`).
- `postgres-after.json`, `prometheus-exports.json`, and `evidence-snapshot.json` were captured read-only from the live running stack during finalization.
- Single controlled trial (`n=1`) — does **not** establish statistical RCA accuracy, `MTTD`, `MTTI`, `MTTR`, or autonomous remediation.
