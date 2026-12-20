# Phase 7.4.1 — Deterministic Incident Coordinator Verification Evidence

## Overview

Post-review verification artifacts captured against a dedicated throwaway database (`chaospilot_it_phase741r`) and restricted role (`chaospilot_app_it741r`), both dropped after execution. Existing `chaospilot` and `chaospilot_verify` databases were untouched.

> **Provenance note:** Distinguishes the **newly repeated** post-review live run below (after hardening `handleOpened`/`handleCleared` race-replay rechecks) from the earlier `EV-025` run (`chaospilot_it_phase741`) and from the **reconstructed Experiment 011 replay fixture** inside `coordinator_test.go`.

## Artifacts

- [go-unit-and-race.txt](go-unit-and-race.txt) — `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, and static Linux test binary build.
- [live-coordinator-test.txt](live-coordinator-test.txt) — `TestLivePostgresCoordinatorIntegration` run inside `chaospilot_default` (no published DB port) using mode-`0600` `--env-file` and ephemeral special-character password (never printed or committed).
