# Experiment 015 — Live Automatic Investigation Dispatch (Upstream Gemini `HTTP 503`)

## Overview

First live end-to-end verification of Phase 8.6.1 durable automatic investigation dispatch on the 7-container Docker Compose stack (`2026-12-21` UTC). Automatic anomaly detection, transactional outbox enqueue, worker claim, budget reservation, frozen-context preparation, and fail-closed failure settlement **all succeeded automatically** with zero manual `POST .../investigations` calls.

The live Gemini call encountered a real upstream **`HTTP 503 Service Unavailable`** at `2026-12-21T14:30:02.119Z`, producing a textbook verification of cost-safety and fail-closed handling: **`UNCERTAIN`**, **zero automatic retries**, tokens honestly **`NULL`**, and conservative full budget settlement (`consumed_calls=2/2`, `reserved_calls=0` → exhausted by design).

- **Successful RCA:** **No** (upstream `HTTP 503`).
- **Autonomous remediation:** **No** (manual `./scripts/fault-clear.sh`).
- **Measured monetary cost:** **None claimed**.
- **Automatic retries:** **`0`**.

## Measured Timeline (UTC, `2026-12-21`)

| Event | Timestamp (UTC) | ID / Detail |
|---|---|---|
| API start (`auto_dispatch_enabled=true`) | `14:26:48.161Z` | `workers=1`, `max_model_calls=2`, `max_model_attempts=2`, `cooldown=5m0s`; `0` historical backfills |
| Traffic start | `14:27:54Z` | `generate-traffic.sh --duration 360 --interval 0.5` |
| Fault injection start / complete | `14:29:38.742Z` / `14:29:38.834Z` | `1000 ms` downstream latency (Toxiproxy `payment-service`, `jitter=0`, `toxicity=1.0`) |
| Anomaly confirmed (`anomaly_opened`) | `14:29:58.760268Z` | `anom-8edd411c...` (`http_p95_latency`, attached to `inc-ceecf6d7...` `v7`) |
| Job enqueued (`PENDING`) | `14:29:58.813860Z` | `job-59332ba51589c7bbc280451911f422a7` |
| Worker claimed (`DISPATCHING`) | `14:29:59.745763Z` | `reserved_model_attempts=2`, `cooldown_until=14:34:59.745763Z` |
| Read-only `/prepare` completed | `14:29:59.972Z` | `HTTP 200 OK` (`evidence` `15 ms`, `sha256:86b87c45...`) |
| Investigation created / started | `14:30:00.013528Z` / `14:30:00.025462Z` | `inv-e5f3421a320453b4729ba4dabcef0ed9` (`QUEUED → RUNNING`) |
| Gemini upstream response | `14:30:02.119Z` | **`HTTP 503 Service Unavailable`** (`gemini upstream error (HTTP 503)`) |
| Investigation finalized | `14:30:02.128267Z` | `UNCERTAIN` (`provider_error`, `duration_ms=2092.194`, `1` init / `0` resp, tokens `NULL`) |
| Dispatch job finalized | `14:30:02.133182Z` | `UNCERTAIN` (`consumed_model_attempts=NULL`), budget settled `max=2, reserved=0, consumed=2` |
| Fault manually removed | `14:31:48.334572Z` | `./scripts/fault-clear.sh` |
| Anomaly cleared | `14:32:49.294858Z` | `anom-611a269c...` (incident `OPEN`, `v8`) |
| Traffic completed | `14:33:53Z` | `509/509` HTTP `201`, `0` `5xx`, `min=1.57 ms`, `avg=167.75 ms`, `max=1015.83 ms`, `1.416 rps` |

## Derived Single-Run Timings (NOT Statistical `MTTD`/`MTTI`/`MTTR`)

- **Detection time** (`inject_complete → anomaly_confirm`): **`19.927 s`** (`20.018 s` from `inject_start`)
- **Enqueue overhead** (`anomaly_confirm → job_enqueued`): **`53.592 ms`**
- **Queue wait time** (`job_enqueued → job_claimed`): **`931.903 ms`** (within `1s` poll interval)
- **Prepare duration** (`job_claimed → inv_requested`): **`267.765 ms`**
- **Reported AI execution duration:** **`2092.194 ms`** (wall-clock `started → completed`: **`2102.805 ms`**)
- **Dispatch-to-UNCERTAIN completion:** **`3319.322 ms`**
- **Fault-to-UNCERTAIN outcome:** **`23.300 s`**
- **Manual removal to clearance:** **`60.960 s`**
- **Fault duration:** **`129.501 s`**
- **Prometheus peak estimated p95:** `order-service` `1.475 s`, `dependency` `1.475 s`, `payment-service` `0.002425 s` (`0` HTTP `5xx` series)

## Artifacts

- [summary.json](summary.json), [db-exp015.txt](db-exp015.txt), [traffic-summary.txt](traffic-summary.txt), [fault-status-after.txt](fault-status-after.txt)
- [01-migration-status.txt](01-migration-status.txt), [02-role-audit.txt](02-role-audit.txt), [04-post-start-db.txt](04-post-start-db.txt), [06-timestamps.txt](06-timestamps.txt)
- [07-api-events.log](07-api-events.log), [10-investigator-logs.txt](10-investigator-logs.txt), [api-logs-sanitized.txt](api-logs-sanitized.txt)
- `prometheus/*.json` (`up_order`, `up_payment`, `order_p95_latency`, `payment_p95_latency`, `dep_p95_latency`, `order_rps`, `order_5xx_ratio`)
