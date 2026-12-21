# Phase 8.5.2 — Live Durable Investigation Orchestration Evidence

## Overview

End-to-end live Docker Compose verification of ChaosPilot's two-stage frozen-context Go→Python→Gemini durable investigation pipeline against historical incident `inc-ceecf6d702b7435874fe2769cdadbaa2` (Experiments 013 & 014) on `2026-12-21` UTC.

- **Main stack:** All 7 Compose containers healthy (`chaospilot-investigator` internal `8090/tcp` only, no published host port).
- **Migrations:** `0001`, `0002`, and `0003` applied (`0003` applied `2026-12-21 13:15:38.581646+00`, [migration-status.txt](migration-status.txt)).
- **Least-privilege role:** `chaospilot_app` verified via `--audit` ([role-audit.txt](role-audit.txt): `incident_investigations` `SEL/INS/UPD`, `incident_events` append-only `SEL/INS`, `schema_migrations` denied, `0` `PUBLIC` grants).

## Reconstructed Live Execution Timeline (UTC)

| Time (UTC) | Episode | Investigation ID | Rev | Result | Key Evidence |
|---|---|---|---:|---|---|
| `13:40:46.111Z`–`13:40:52.701Z` | Exp 013 (`http_error_ratio_5xx`) | `inv-0bf83e85f33f4977328de91dba5b963b` | `1` | `COMPLETED` (`HTTP 201`) | `gemini-3.5-flash-lite`, `6493.333 ms`, `25658` in / `1407` out / `27065` total, `0` evidence fetches, `1` initiated / `1` completed / `0` retries, `4/4` valid citations (`sha256:42446f7a...`). |
| `13:41:05.476Z` | Exp 013 replay | `inv-0bf83e85f33f4977328de91dba5b963b` | `1` | `COMPLETED` (`HTTP 200`, `replayed=true`) | Called read-only `/prepare` only; **0** `/execute-frozen` or Gemini calls; byte-identical `investigation` object. |
| `13:43:05.383Z`–`13:43:07.903Z` | Exp 014 (`http_p95_latency`) | `inv-eab2852a7d464d546a54d97be998b7c6` | `1` | `UNCERTAIN` (`provider_error`) | Real Gemini upstream **`HTTP 503 Service Unavailable`** (`gemini upstream error (HTTP 503)`, `2178.828 ms`, `1` initiated / `0` completed, tokens honestly `NULL`). Zero automatic retries. |
| `13:50:58.628Z` | Exp 014 unauthorized retry | — | — | `HTTP 409 authorization_required` | Called read-only `/prepare` only; **0** `/execute-frozen` or Gemini calls; blocked by fail-closed authorization guard. |
| `13:52:16.750Z`–`13:52:24.132Z` | Exp 014 authorized retry | `inv-feac692a2a072b158608f8843d0d53ba` | `2` | `COMPLETED` (`HTTP 201`) | Linked to `previous_investigation_id=inv-eab2852a7d464d546a54d97be998b7c6` (`attempt_number=2`, `authorization_reason="Operator-authorized retry after Gemini upstream HTTP 503"`); `7297 ms`, `22644` in / `1390` out / `24034` total, `0` fetches, `1`/`1`/`0`, `4/4` valid citations (`sha256:3e460140...`). Rev 1 preserved intact. |
| `13:55:04Z`–`13:55:26Z` | Restart durability | Both completed IDs | `1`/`2` | Identical | Both containers restarted gracefully (`pending_events=0`); `before == after` JSON byte-for-byte for both investigations, incident (`OPEN`, `v6`), and all `3` cleared anomaly episodes. |

## Artifacts

- Responses: `p852-exp013-create.json`, `p852-exp013-replay.json`, `p852-exp014-create.json`, `p852-exp014-revision2.json`, `p852-list.json`
- Restart checks: `inv-0bf83e85f33f4977328de91dba5b963b-{before,after}-restart.json`, `inv-feac692a2a072b158608f8843d0d53ba-{before,after}-restart.json`, `p852-{incident,anomalies}-{before,after}.json`
- Logs & DB: [investigator-logs.txt](investigator-logs.txt), [api-logs-tail.txt](api-logs-tail.txt), [db-investigations.txt](db-investigations.txt), [migration-status.txt](migration-status.txt), [role-audit.txt](role-audit.txt)
- **Important nuance:** Replay and unauthorized-retry requests still call read-only `/prepare` (zero LLM calls) to compute `evidence_content_digest` before checking PostgreSQL `CreateInvestigation`; neither called `/execute-frozen` or Gemini. Not exactly-once LLM execution.
