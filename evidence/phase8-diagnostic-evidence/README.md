# Phase 8.1 — Live Diagnostic Evidence API Verification

## Overview

Raw live captures and independent Draft 2020-12 JSON Schema verification of ChaosPilot's episode-scoped diagnostic evidence endpoint (`GET`/`HEAD /api/v1/incidents/{incident_id}/evidence?opening_event_id=...`) executed against the existing Compose stack on `2026-12-21` UTC.

- **Exp 013 live snapshot:** [exp013-evidence.json](exp013-evidence.json) (`anchor: 2026-12-20T19:12:28.366253171Z`, `window: 19:10:28Z–19:12:28Z`, `snapshot_id: evid-2be946f475d5e3294d825c7da63b334417004dc83b2417c09fd9b0a9b5bbfd35`).
- **Exp 014 live snapshot:** [exp014-evidence.json](exp014-evidence.json) (`anchor: 2026-12-21T11:03:39.629735974Z`, `window: 11:01:39Z–11:03:39Z`, `snapshot_id: evid-e74dc4bf0eff33d314c484f35f72c26d9a61d671dde5b9a5b2a7f4a7df361257`).

## Independent Verification Summary

| Check | Result |
|---|---|
| Draft 2020-12 JSON Schema (`jsonschema 4.10.3 Draft202012Validator` + `FormatChecker`) | PASS (`0` errors on both snapshots) |
| Canonical SHA-256 `snapshot_id` & `citation_id` recomputation | PASS (`2/2` snapshot IDs, `16/16` citations each) |
| Live repeat-collection scope ID stability (`collected_at` changed) | PASS (`snapshot_id` & all `16` citations identical) |
| Negative HTTP checks (`?promql=up`, clearing event ID, `POST`, `HEAD`) | PASS (`400`, `404`, `405` w/ `Allow: GET, HEAD`, `200` empty body) |
| Future-data exclusion (`samples > window.end`, later events) | PASS (`0` post-cutoff samples or events in either snapshot) |
| Exp 013 timeout signature (`error_ratio_5xx=0.2549`, `timeout=0.237`, `p95=2.08s`) | PASS (`25` samples; `4` absent outcomes `missing`; `raw_logs` `deferred`) |
| Exp 014 latency-only signature (`error_ratio_5xx=0`, `timeout` `missing`, `p95=1.292s`) | PASS (`23–24` samples; `6` absent outcomes `missing`; `raw_logs` `deferred`) |

## Two Concrete Defects Found & Fixed in Source (Pre-Rebuild)

These raw JSON captures preserve the exact output of the live running container **before** two follow-up fixes applied in Phase 8.1 source (with regression tests; container not restarted):

1. **Sub-millisecond upward rounding dropped Exp 014's exact anchor sample:** `opening_event.confirmed_at = ...39.629735974Z` caused Prometheus's millisecond-formatted JSON timestamp (`...39.630`) to exceed `window.end` by `+0.264 ms`, so `collector.go` dropped the final anchor sample (`11:03:39.630Z`, leaving `n=23` and last `11:03:34.630Z` at `1.2925 s` instead of `1.3519 s`). Fixed in `prometheus/client.go` by truncating `start`/`end` query parameters to `time.Millisecond`.
2. **Prior closed episode mixed into `events.items` on Exp 014:** `exp014-evidence.json` contains all `5` events `<= window.end` inside `events.items` (including the `4` closed Exp 013 events from 16 hours earlier). Fixed in `evidence/` and `contracts/evidence-snapshot.v1.schema.json` by adding optional `events.prior_background_events` for events `< window.start`, keeping `events.items` strictly within `[window.start, window.end]`.

*Note: `exp013-evidence.json` and `exp014-evidence.json` remain valid against the updated schema because `prior_background_events` is optional.*
