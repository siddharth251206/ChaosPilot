# Phase 7.3 — PostgreSQL Connection Pool & Transactional Incident Repository Evidence

## Overview

Verification artifacts captured during the Phase 7.3 pre-commit review and re-verification run against a dedicated throwaway database (`chaospilot_it_phase73r`) and restricted role (`chaospilot_app_it73r`), both dropped after execution. Existing `chaospilot` and `chaospilot_verify` databases were not modified.

> **Provenance note:** An earlier Phase 7.3 live run (recorded in `EV-024` summary) verified password rotation (`PW1` rejected after rotating to `PW2`). The artifacts below capture the **newly repeated** post-review run after hardening `loadIncident` into a single-statement MVCC snapshot query, adding post-`RESOLVED` conflict/replay checks, adding `postgres.BuildDSN` (tested live with URI-special password characters `@:/?#%&+`), and switching the integration test command to an untracked mode-`0600` `--env-file`.

## Artifacts

- [go-unit-and-race.txt](go-unit-and-race.txt) — `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, and static Linux test binary build (`CGO_ENABLED=0`).
- [role-audit.txt](role-audit.txt) — Output of `./deploy/postgres/provision-app-role.sh --database chaospilot_it_phase73r --app-user chaospilot_app_it73r --audit`.
- [live-integration-test.txt](live-integration-test.txt) — `TestLivePostgresIncidentRepositorySuite` executed inside `chaospilot_default` (no published DB port) using `--env-file` and a special-character ephemeral password (never printed or committed).
