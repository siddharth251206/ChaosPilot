# Experiment 016 — Second Automatic Dispatch Attempt, Cooldown Suppression & Restart Durability

## Overview

Reconstructed post-restart (`2026-12-23` UTC) from live PostgreSQL state, surviving `chaospilot-investigator` logs, post-restart `chaospilot-api` logs, and historical Prometheus `query_range` exports covering `2026-12-21T15:00:00Z`–`15:06:00Z`.

- **Successful automatic AI diagnosis:** **No.** Both observed automatic investigations (Exp 015 and Exp 016) ended **`UNCERTAIN`** due to real upstream Gemini **`HTTP 503 Service Unavailable`** responses.
- **Autonomous remediation:** **No.**
- **Automatic retries:** **`0`.**
- **Missing raw artifacts (explicit limitation):** `/tmp/exp016/` is no longer present after host/WSL restart between Dec 21 and Dec 23. Exact manual fault injection/removal timestamps, raw traffic generator logs, and the operator budget-adjustment terminal transcript are **unavailable** and are not fabricated here.

## Verified Chronology (`2026-12-21`–`2026-12-23` UTC)

| Timestamp (UTC) | Event | ID / Verified Detail |
|---|---|---|
| `2026-12-21T15:02:47.647340Z` | `anomaly_opened` | `anom-10a34f99...` (`http_p95_latency`, attached to `inc-ceecf6d7...`) |
| `2026-12-21T15:02:47.697298Z` | `dispatch_enqueued` | `job-9f8cb879dfbc195faae78af9e1ac83f6` (`+49.958 ms`, `PENDING`) |
| `2026-12-21T15:02:48.627226Z` | `dispatch_claimed` | `+929.928 ms`, `reserved=2`, `cooldown_until=15:07:48.627226Z` |
| `2026-12-21T15:02:48.726Z` | `/prepare` `200 OK` | `sha256:d2a77f76...` (`partial` metric status noted in `uncertainty_notes`) |
| `2026-12-21T15:02:48.763690Z` / `.774847Z` | Investigation created / started | `inv-48e0cefbba4152155be5f701f5f91086` (`QUEUED → RUNNING`) |
| `2026-12-21T15:02:52.073Z` | Gemini upstream error | **`HTTP 503 Service Unavailable`** (`gemini upstream error (HTTP 503)`) |
| `2026-12-21T15:02:52.086192Z` | Investigation finalized | `UNCERTAIN` (`provider_error`, `duration_ms=3299.27`, wall `3311.345 ms`, `1` init / `0` resp, tokens `NULL`) |
| `2026-12-21T15:02:52.099966Z` | Dispatch job finalized | `UNCERTAIN` (`provider_error`, `consumed_model_attempts=NULL`), budget settled **`max=4, reserved=0, consumed=4`** |
| `2026-12-21T15:03:42.863046Z` | `anomaly_cleared` | `anom-0bd5f7a9...` (`http_p95_latency`) |
| `2026-12-21T15:04:28.085327Z` | `anomaly_opened` | `anom-55cccab0...` (`http_p95_latency`, `99.458 s` after Exp 016 claim — **inside `5m` cooldown**; remains uncleared) |
| `2026-12-21T15:04:28.115153Z` | `dispatch_enqueued` | `job-0d1cad5135d88c220d154537627512b6` (`PENDING`) |
| `2026-12-21T15:04:29.064384Z` | `dispatch_suppressed` | **`SUPPRESSED`**, reason **`service_cooldown`** (`0` reserved, `0` Gemini calls) |
| `2026-12-23T15:16:40.657832Z` | Post-restart reconciliation | `chaospilot-api` started with `auto_dispatch_enabled=false`; `active_episodes_restored=1` (`anom-55cccab0...`), all `5` investigations (`2` `COMPLETED`, `3` `UNCERTAIN`), `3` dispatch jobs, and budget `4/0/4` intact |

## Prometheus History (`2026-12-21T15:00:00Z`–`15:06:00Z`, `5s` step)

- `up{job="order-service"}` / `up{job="payment-service"}`: `1.0` (`73` finite samples each).
- Peak finite estimated p95: `order-service` `1.475 s`, `dependency` `1.475 s`, `payment-service` `0.00095 s` (`47` finite samples each).
- `order_5xx_ratio`: `0` series.
- Post-restart Toxiproxy check (`2026-12-23T15:31:10Z`): `enabled=true`, `toxics=0`.

## Artifacts

- [summary.json](summary.json), [db-state.txt](db-state.txt), [investigator-logs.txt](investigator-logs.txt), [api-logs-post-restart.txt](api-logs-post-restart.txt), [fault-status-dec23.txt](fault-status-dec23.txt), `prometheus/*.json`.
