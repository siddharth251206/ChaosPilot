# Phase 7.4.2 — Monitoring Persistence Integration Evidence

## Provenance

- [go-regression-and-race.txt](go-regression-and-race.txt) — Regression run of `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` across all `10` tested `services/api` packages (post-implementation, prior to committing Phase 7.4.2).
- The earlier isolated live restart-reconciliation run (`TestLiveMonitoringPersistenceAndRestartReconciliation`, `0.06s` on throwaway `chaospilot_it_phase742`, dropped afterward) is summarized in `EV-026` in [ENGINEERING_EVIDENCE.md](../../ENGINEERING_EVIDENCE.md); raw stdout from that ephemeral run was not originally saved to a file.
- Full live Compose persistence verification against the main database is captured separately in [evidence/experiment-013/](../experiment-013/README.md).
