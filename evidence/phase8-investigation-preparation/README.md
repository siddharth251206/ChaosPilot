# Phase 8.2 — Live Investigation Preparation Verification

## Overview

Raw live outputs captured after connecting the Phase 8.2 Python investigation service (`agents/`) to the rebuilt Go control plane (`chaospilot-api`, now running both Phase 8.1 post-capture fixes) on `2026-12-21` UTC.

- **Prepared Exp 013 context:** [prepared-exp013.json](prepared-exp013.json)
  - `evidence_content_digest`: `sha256:42446f7a0dbcf40a70256787ebd39b88204517d29f1042b751f132c110e6840c`
- **Prepared Exp 014 context:** [prepared-exp014.json](prepared-exp014.json)
  - `evidence_content_digest`: `sha256:3e46014033b216c559ffba576aede0a9edeae417e0e891db7f2ff309f72ad808`
- **Live Go Exp 014 post-rebuild capture:** [live-go-exp014-post-rebuild.json](live-go-exp014-post-rebuild.json)

## Independent Verification Summary

| Check | Result |
|---|---|
| Canonical `evidence_content_digest` recomputation (`exclude_none=True`, sorted compact JSON) | PASS (exact match on both Exp 013 & Exp 014) |
| Nested `snapshot_id`, `incident_id`, `opening_event_id` association | PASS (`evid-2be9...` / `evid-e74d...`) |
| `current_metadata` hindsight stripping | PASS (`current_metadata_present=False` in both) |
| Episode separation (`window_events`) | PASS (Exp 013: `2` in-window, `prior_background_omitted=False`; Exp 014: `1` in-window, `prior_background_omitted=True`) |
| Historical cutoff (`out_of_window_samples`) | PASS (`0` on both) |
| Live Go Phase 8.1 ms-truncation fix verified | PASS (`live-go-exp014-post-rebuild.json`: `n=24`, last sample `11:03:39.628999949Z` = **`1.351923076923077 s`**, matching `opening_event.observed`) |
| Live Go Phase 8.1 `prior_background_events` fix verified | PASS (`items=1`, `prior_background_events=4`) |
| Timeout vs latency-only separation | PASS (Exp 013 `timeout` `valid`, `max=0.237`; Exp 014 `timeout` `missing`) |
| Deferred raw logs & missing outcomes | PASS (`raw_logs` `deferred`; `4` missing outcomes in Exp 013, `6` in Exp 014) |
