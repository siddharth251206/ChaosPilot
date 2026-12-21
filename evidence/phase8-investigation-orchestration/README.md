# Phase 8.5.2 — Two-Stage Frozen-Context Orchestration & Compose Deployment Verification

## Overview

End-to-end offline, container-build, and isolated live PostgreSQL verification of Phase 8.5.2: strict two-stage frozen-context preparation/execution (`prepare` → canonical UTF-8 byte digest check → PostgreSQL reserve/claim → out-of-tx `execute-frozen` → Go untrusted result validation → trusted DB-clock owner+version+lease fenced finalize), non-root `chaospilot/investigator:v1` Docker packaging, optional Compose networking, and `--grants-only` role updates without password rotation.

- **Date (UTC):** `2026-12-21`
- **No live Gemini calls executed:** Main `chaospilot` database was not migrated or modified; no existing containers were restarted; no real credentials were rotated or exposed.
- **Artifacts:**
  - [live-orchestration-tests.txt](live-orchestration-tests.txt) — refreshed isolated DB runs (`chaospilot_it_pg852r` and `chaospilot_it_orch852r`, both dropped on exit along with temporary role `chaospilot_app_it852r`; earlier pre-hardening run recorded `0.12s` / `0.13s` / `0.15s` / `0.76s`):
    - `TestLivePostgresIncidentRepositorySuite` (`0.23s`)
    - `TestLivePostgresInvestigationsSuite` (`0.36s`, incl. DB `clock_timestamp()` lease expiry rejecting backdated caller `CompletedAt`)
    - `TestLivePostgresPaginationQueries` (`0.21s`)
    - `TestLiveOrchestrationEndToEnd` (`0.82s`)
  - [role-audit-grants-only.txt](role-audit-grants-only.txt) — effective privilege audit after `provision-app-role.sh --grants-only` (password unchanged; `incident_investigations` `SEL/INS/UPD`, `incident_events` append-only `SEL/INS`, `schema_migrations` denied, `0` `PUBLIC` grants).
  - [main-db-check.txt](main-db-check.txt) — confirms main `chaospilot` DB remains untouched (`0001/0002`, `inc-ceecf6d702b7435874fe2769cdadbaa2|OPEN|6`).

## Safe Deployment & Live Verification Procedure

See `DESIGN_DECISIONS.md` (`ADR-031`) and the Phase 8.5.2 review report for exact developer-run migration, `--grants-only`, Docker Compose, and `curl`/`jq` Exp 013/014 commands (with live Gemini quota steps clearly labeled).
