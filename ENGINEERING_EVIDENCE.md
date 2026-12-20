# ChaosPilot — Engineering Evidence & Benchmark Registry

> [!IMPORTANT]
> **Evidence Discipline:** Every claim in this document carries an explicit verification status. **Never** interpret a `TARGET`, `ESTIMATED`, or `PENDING` item as an implemented or measured achievement. Developer-supplied historical measurements executed prior to automated artifact capture are explicitly labeled as **developer-observed historical evidence**.

---

## Verification Status Legend

| Status | Meaning |
|---|---|
| `MEASURED` | Directly observed through executed commands, tests, or live system measurements with stated scope. |
| `DERIVED` | Mathematically calculated from documented `MEASURED` inputs using explicitly stated formulas. |
| `ESTIMATED` | Approximate engineering figure with explicit assumptions; not directly measured end-to-end. |
| `TARGET` | Planned future acceptance criterion or benchmark goal; **not yet achieved**. |
| `PENDING` | Benchmark or verification not yet implemented or executed. |

---

## 1. Engineering History & Architecture Reconstruction

ChaosPilot is being built incrementally in bounded milestones ([TASKS.md](TASKS.md)) separating deterministic Go control/workload systems from future probabilistic Python AI investigation ([ARCHITECTURE.md](ARCHITECTURE.md), `ADR-002`).

| Phase / Commit | Milestone Focus | Key Artifacts & Decisions |
|---|---|---|
| `ea2c567`, `8c6227b` | Repository & engineering foundation | [AGENTS.md](AGENTS.md), [ARCHITECTURE.md](ARCHITECTURE.md), [DESIGN_DECISIONS.md](DESIGN_DECISIONS.md), [TASKS.md](TASKS.md), [TESTING.md](TESTING.md) (`ADR-001`–`ADR-006`) |
| `5e38b0e` | Milestone 1: Control-plane API skeleton | `services/api/` — standard-library HTTP server, `log/slog`, `GET`/`HEAD` `/healthz`, `/readyz`, `/`, JSON `404`/`405`, graceful shutdown ([services/api/README.md](services/api/README.md)) |
| `67fffea` | Milestone 2 (Part 1): Simulated Payment Service | `workloads/payment-service/` — `POST /payments`, integer `amount_cents`, strict JSON decoding, 128-bit `crypto/rand` IDs, `X-Request-ID` propagation ([workloads/payment-service/README.md](workloads/payment-service/README.md)) |
| `c8419db` | Milestone 2 (Part 2): Simulated Order Service | `workloads/order-service/` — `POST /orders`, reusable `http.Client`/`http.Transport` to Payment Service (`2s` timeout), 64 KiB body guards, strict upstream response validation, no blind retries ([workloads/order-service/README.md](workloads/order-service/README.md)) |
| `0f63549`, `ab0627c` | Containerization & local Compose stack | Multi-stage Dockerfiles across services (`ADR-007`), non-root Alpine execution (`65534:65534`), [deploy/compose.yaml](deploy/compose.yaml) |
| `403d71d` + Phase 4 (`a574605`, `6f1c3b8`) | Observability & Prometheus deployment | Per-server Prometheus registries (`ADR-008`), outbound `PaymentClient` instrumentation (`ADR-009`), cancellation `499` & panic instrumentation (`ADR-010`), Prometheus `v3.17.0` (`ADR-011`), `19`-bucket histogram refinement (`ADR-012`) |
| Uncommitted (Phase 5.1) | Toxiproxy integration & repo hygiene | `.gitignore`, `.editorconfig`, `ghcr.io/shopify/toxiproxy:2.12.0` (`8474` loopback API, `:8666 -> payment-service:8082`, declarative `-config`) (`ADR-013`) |

### Key Engineering Capabilities Established

1. **Architectural Boundaries (`ADR-001`–`ADR-004`):** Monorepo layout keeping Go control-plane (`services/api/`), Go simulated workloads (`workloads/`), deployment manifests (`deploy/`), and future Python AI agents (`agents/`, deferred) cleanly separated. Deferred infrastructure (Kafka, Temporal, Kubernetes, Redis, Loki, Grafana, Toxiproxy) has not been introduced prematurely.
2. **Standard-Library Reliability Baseline:** Explicit server timeouts (`ReadTimeout`, `WriteTimeout`, `IdleTimeout`), signal-driven graceful shutdown (`SIGINT`/`SIGTERM`), immediate readiness flip (`/readyz` returns `503` during shutdown), active request draining, and `CloseIdleConnections()` cleanup on outbound pools.
3. **Fail-Closed Upstream Client Design:** `Order Service` enforces a 64 KiB inbound and outbound body cap (rejecting oversized responses rather than silently truncating), disallows unknown JSON fields and trailing tokens, validates `payment_id`, `order_id`, `amount_cents`, `currency`, and status consistency, classifies caller disconnects separately from dependency timeouts, and reports `504` (`payment_outcome_unknown`) on payment timeout without retrying.
4. **Traceability & Structured Telemetry:** 128-bit `crypto/rand` hex IDs (`payment_id`, `order_id`, generated `X-Request-ID`), validated request-ID propagation between services, and structured JSON `log/slog` access logs.
5. **Cardinality-Safe Prometheus Instrumentation (`ADR-008`–`ADR-011`):**
   - Per-server `prometheus.Registry` instances prevent duplicate global collector panics across parallel tests.
   - Only bounded business routes (`/payments`, `/orders`) are recorded in HTTP business metrics; monitoring/admin paths (`/healthz`, `/readyz`, `/metrics`, `/`) and unmatched routes (`404`) are excluded.
   - Inbound telemetry accurately classifies unacknowledged caller disconnects as synthetic code `499` without writing an artificial HTTP body, and uses a `defer` observer + `http_request_panics_total` (`method`, `route`, `code`, `committed`) so panicking requests are observed once and never double-counted with HTTP `5xx` metrics.
   - Outbound `PaymentClient` telemetry records exactly one terminal outcome (`success`, `declined`, `timeout`, `transport_error`, `upstream_error`, `invalid_response`, `canceled`) per completed logical call, reliably decrementing in-flight gauges via `defer`.

---

## 2. Quantitative Evidence Registry

| ID | Objective | Baseline | Improved / Observed | Delta / % Change | Status | Evidence / Artifact |
|---|---|---|---|---|---|---|
| `EV-001` | Reduce `payment-service` container image footprint | Single-stage `v1`: `1.44 GB` disk, `347 MB` content | Historical stdlib `v2`: `22.7 MB` disk, `6.78 MB` content; Current instrumented `v2`: `26.3 MB` disk | `-1.417 GB` (`~98.42%` disk), `-340.22 MB` (`~98.05%` content) vs historical `v2` | `MEASURED` (Developer-observed historical) / `DERIVED` + `MEASURED` (`v2` current) | `ADR-007`, commit `0f63549`, [docker-images.txt](evidence/phase4-prometheus/docker-images.txt) |
| `EV-002` | Verify Payment Service Prometheus counter/histogram accuracy under mixed responses | Uninstrumented workload (0 metrics) | Exp 003 (`100` reqs): `80` `200`, `15` `402`, `5` `400`; `100` histogram obs; `0.015220766 s` total (`~0.1522 ms` avg); `0` in-flight; `0` `5xx` | `100/100` request/observation agreement (`100%`) | `MEASURED` (Developer-observed historical) / `DERIVED` | [TESTING.md](TESTING.md) §6 (Exp 003) |
| `EV-003` | Verify Order Service inbound/outbound dependency & timeout instrumentation across outage/recovery | Uninstrumented dependency path | Exp 004 (`50` inbound / `45` outbound): `30` `201`, `5` `400`, `5` `402`, `10` `504`; `30` success, `5` declined, `10` timeout; `~99.94%` of inbound duration in dependency ops; `10/10` post-recovery success | Accurate fault attribution (`20%` HTTP `5xx`, `22.22%` dep timeout, `0` leaked in-flight) | `MEASURED` (Developer-observed historical) / `DERIVED` | [TESTING.md](TESTING.md) §6 (Exp 004) |
| `EV-004` | Verify concurrency safety & determinism across all 3 Go modules | No baseline comparison | All 12 Go test packages across `services/api`, `payment-service`, `order-service` PASS under `go test -race -count=1 ./...` | `0` data races, `0` test failures | `MEASURED` | [go-test-api.txt](evidence/phase4-prometheus/go-test-api.txt), [go-test-payment-service.txt](evidence/phase4-prometheus/go-test-payment-service.txt), [go-test-order-service.txt](evidence/phase4-prometheus/go-test-order-service.txt) |
| `EV-005` | Verify Prometheus Compose deployment & scrape discovery | Metrics exposed per-service only on `/metrics` | `prom/prometheus:v3.17.0` (`promtool` `SUCCESS`), both `order-service:8081` & `payment-service:8082` `health="up"` (`up == 1`), 12 PromQL contracts defined | `2/2` targets scraped (`5s` interval) | `MEASURED` | [promtool-check.txt](evidence/phase4-prometheus/promtool-check.txt), [prometheus-targets.json](evidence/phase4-prometheus/prometheus-targets.json), [promql-up.json](evidence/phase4-prometheus/promql-up.json) |
| `EV-006` | Quantify continuous outage & recovery dynamics via Prometheus range API (Exp 005) | Healthy steady (`19:02:55Z–19:05:25Z`): `1.9339 req/s`, `1.139 ms` avg, `0%` `5xx` | Degraded (`19:06:30Z–19:07:15Z`): `0.3995 req/s`, `2.0011 s` avg, `100%` `504`/`timeout`; Recovered (`19:08:15Z–19:09:15Z`): `1.9315 req/s`, `1.093 ms` avg, `0%` `5xx` | `-79.34%` throughput drop (`1756.9x` avg latency increase); full return to baseline after `[1m]` lag | `MEASURED` / `DERIVED` | [evidence/experiment-005/](evidence/experiment-005/README.md), [summary.json](evidence/experiment-005/summary.json) |
| `EV-007` | Explain `2.95s` p95 latency artifact under `2s` dependency timeout | Classic buckets `0.005`..`10s` (`(2.0, 3.0]` width `1.0s`) | `41/41` steady timeouts at `avg = 2.0009s–2.0011s` yielded `histogram_quantile(0.95) = 2.9500s` | `+0.949 s` (`+47.4%`) upper-bound linear interpolation bias | `MEASURED` / `DERIVED` | [summary.json](evidence/experiment-005/summary.json), `workloads/*/internal/metrics/metrics.go` |
| `EV-008` | Verify live `19`-bucket histogram refinement under dependency outage (Exp 006) | Exp 005 (`12` buckets): `p95 = 2.950 s`, `avg = 2.0011 s`, discrepancy `+0.9489 s` | Exp 006 (`19` buckets): `p95 = 2.095 s`, `avg = 1.9909 s`, discrepancy `+0.1041 s` | **`-0.8448 s` (`-89.03%`)** p95-to-mean discrepancy reduction | `MEASURED` / `DERIVED` | [evidence/experiment-006/](evidence/experiment-006/README.md), [summary.json](evidence/experiment-006/summary.json) |
| `EV-009` | Verify Phase 5.1 Toxiproxy healthy-path pass-through (`order -> toxiproxy -> payment`) | Direct `order -> payment` | `5/5` containers up, `toxics: []`, `2500`c -> `201`, `2500000`c -> `402`, `X-Request-ID` correlated, `+1` counter deltas, `2/2` targets `up` | Zero behavioral regression on healthy/decline paths | `MEASURED` | [evidence/phase5-toxiproxy-integration/](evidence/phase5-toxiproxy-integration/README.md) |
| `EV-010` | Verify controlled `1000 ms` downstream latency injection via Toxiproxy (Exp 007) | Baseline (`18:18:10Z–18:18:15Z`, `n=2` Prometheus samples): Order `avg = 2.181 ms`, Payment `avg = 0.227 ms`, `5xx = 0%` | Sustained fault (`18:19:15Z–18:21:30Z`, `n=28`): Order `avg = 1.002642 s`, interpolated `p95 = 1.475 s`, Payment `avg = 0.185 ms`, `5xx = 0%`; Manual recovery: `1.631 ms` | `459.7x` derived latency amplification (`n=2` baseline); `+1.002457 s` Order-minus-Payment delta | `MEASURED` / `DERIVED` | [evidence/experiment-007/](evidence/experiment-007/README.md), [summary.json](evidence/experiment-007/summary.json) |
| `EV-011` | Verify `3000 ms` downstream delay triggering `2000 ms` client timeout while Payment stays `up` & approves (Exp 008) | Healthy ref (`18:28:30Z–18:30:15Z`, `n=22` rolling samples): `1.9218 req/s`, `avg = 1.736 ms`, `0%` `5xx` | Ep1 (`18:40:05Z–18:42:55Z`, `n=35`): `up=1/1` (not business health), `0.3959 req/s`, `100%` `504`/`timeout`, Order `avg=2.0016 s`, `p95=2.095 s`, Payment `0.3946 req/s` (`200`, `0.149 ms`); Rec1 (`n=27`, manual, exact recovery latency unmeasured): `1.9238 req/s`, `0%` `5xx`; Ep2 (`n=12`): `100%` `504` + `1` live `499`/`canceled` | Closed-loop throughput `-79.40%` (Ep1) / `-81.04%` (Ep2) (not max capacity); `+129` `504` + `1` `499` vs `+554` aggregate Payment `200`s (supports ambiguous outcome, not per-request correlation; zero retries, duplicate absence not independently verified) | `MEASURED` / `DERIVED` | [evidence/experiment-008/](evidence/experiment-008/README.md), [summary.json](evidence/experiment-008/summary.json) |
| `EV-012` | Verify repeatable fault-injection & traffic scripts offline (Phase 5.4 + explicit `--enable-proxy` safety fix) | Manual `curl` commands; prior auto-enable `fault-clear.sh` | `scripts/test-scripts.sh` PASS (`bash -n`, `--help`, `11` validation rejections, default-safe `fault-clear.sh`, `--enable-proxy`, `--only-enable`, `--only-toxics`, partial-failure reporting, post-mutation verification, unrelated toxic preservation) | Deterministic offline test coverage (`shellcheck` unavailable) | `MEASURED` | [scripts/test-scripts.sh](scripts/test-scripts.sh), [scripts/README.md](scripts/README.md), `ADR-014` |
| `EV-013` | Verify live Toxiproxy `disconnect` fault via `scripts/` (Exp 009, historical `fault-clear.sh` auto-enable interface) | Baseline (`19:10:15Z–19:10:40Z`): `+46` `201`, `0` `502` | Full run (`164` reqs: `64` `201`, `100` `502`, client `transport_errors=0`, `avg=3.65 ms`, `1.827 req/s`); peak `[1m]` `5xx`/`dep transport_error`: `98.92%` (`19:11:35Z`, Order `avg=1.78 ms`, Payment `+0` reqs during disconnect); `[1m]` cleared `19:12:30Z` | Fail-fast `502` signature distinct from `2s` timeout hang (`EV-011`) and `1s` slow `201` (`EV-010`) | `MEASURED` / `DERIVED` | [evidence/experiment-009/](evidence/experiment-009/README.md), [summary.json](evidence/experiment-009/summary.json) |
| `EV-014` | Verify stdlib-only read-only Prometheus instant-query client (Phase 6.1) | No control-plane Prometheus client | Unit/`-race` tests PASS (zero external deps; embedded credentials & negative timestamps rejected; `NaN`/`+Inf`/`-Inf` preserved; empty vector distinct from `0`); developer live `TestLivePrometheusQueries` PASS (`up=1` for both jobs, nonexistent metric -> `0` samples) | Deterministic offline + live functional verification (test runtime `0.008s` is not query latency) | `MEASURED` | `services/api/internal/prometheus/`, [evidence/phase6-prometheus-client/](evidence/phase6-prometheus-client/README.md), `ADR-015` |
| `EV-015` | Verify deterministic telemetry collector (Phase 6.2) | Raw Prometheus instant queries only | Fake-client unit/`-race` tests PASS (`7` grouped queries, shared `evalTime`, bounded concurrency `<= 3`, explicit validity states); developer live `TestLiveTelemetrySnapshot` PASS (active `2026-12-20T16:24:25Z` & idle `2026-12-20T16:26:22Z`, both `complete`, idle correctly reports `missing` error ratio & `non_finite` `NaN` p95) | Offline + live functional verification (test runtimes `0.023s`/`0.012s` are not performance benchmarks) | `MEASURED` | `services/api/internal/telemetry/`, [evidence/phase6-telemetry-collector/](evidence/phase6-telemetry-collector/README.md), `ADR-016` |
| `EV-016` | Verify pure deterministic detection rule evaluator (Phase 6.3) | No rule evaluator | `services/api/internal/detection` unit/`-race` tests PASS (all boundary cases, missing/non-finite/invalid-domain/unit-mismatch, partial/unavailable snapshots, stable ordering, Exp 007–009 evidence-derived fixtures, Phase 6.2 active/idle observations) | Deterministic offline verification; thresholds are provisional design choices, not optimal measured values or MTTD benchmarks | `MEASURED` | `services/api/internal/detection/`, `ADR-017` |
| `EV-017` | Verify stateful anomaly detector with hysteresis & gap handling (Phase 6.4) | Stateless single-snapshot evaluation | `StatefulDetector` unit/`-race` tests PASS (transient suppression, `3`-breach open, no duplicate open, `3`-recovery clear, deadband/insufficient-traffic/unknown preservation, duplicate/out-of-order rejection, `>15s` gap resets pending only, independent availability, Exp 007–009 synthetic replays, concurrent safety) | Offline deterministic verification only; no live polling, durable dedup, MTTD, or false-positive rate claimed | `MEASURED` | `services/api/internal/detection/stateful.go`, `ADR-018` |
| `EV-018` | Verify periodic monitoring loop & raw-source freshness validation (Phase 6.5) | Manual single-shot tests only | `monitoring` + `config` + `telemetry` + `detection` unit/`-race` tests PASS (`10` grouped queries including raw `timestamp(...)`, duplicate-source skip, stale/future/missing suppression, independent per-service progression, outage preserves active anomaly, non-overlapping cycle, graceful cancel, structured transition logs) | Offline deterministic verification; live Compose pipeline verification `PENDING` Phase 6.6 (no MTTD/false-positive rate claimed) | `MEASURED` | `services/api/internal/monitoring/`, `ADR-019` |
| `EV-019` | Verify live automatic latency anomaly detection & clearance (Exp 010) | Offline Phase 6.5 tests (`EV-018`) | `1000 ms` downstream Toxiproxy delay (`17:10:49Z–17:13:09Z`, `±1 s`): `243` log lines, **`1` `anomaly_opened`** (`17:11:11.803Z`, `order-service`, `http_p95_latency`, `1.318 s`, `3` breaches) & **`1` `anomaly_cleared`** (`17:14:16.011Z`, `0.00245 s`, `3` recoveries); `0` duplicates/unrelated anomalies; `498/498` HTTP `2xx` (`100%`, `0` `5xx`); `payment-service` flat (`p95 ≈ 0.95 ms`) | Single-run TTD `~22.80 s` (breach confirm `9.85 s`); removal-to-clearance `~67.01 s` (manual removal; **not** autonomous `MTTR`/remediation) | `MEASURED` / `DERIVED` | [evidence/experiment-010/](evidence/experiment-010/README.md), [summary.json](evidence/experiment-010/summary.json) |
| `EV-020` | Verify live multi-rule automatic detection & clearance (Exp 011) | Single-rule latency detection (`EV-019`) | `3000 ms` downstream delay vs `2s` timeout (`17:26:15Z–17:28:00Z`, `±1 s`): **`2` `anomaly_opened`** (`http_p95_latency` `17:26:47.682Z` at `2.0695 s`; `http_error_ratio_5xx` `17:26:52.684Z` at `0.2299`) & **`2` `anomaly_cleared`** (`17:29:02.157Z`, `0.00245 s` / `0`); `0` duplicates; `513` reqs (`472` `201`, `41` `504`, `0` gen transport errs); `payment-service` `+513` `200`s (`p95 < 1 ms`) | Single-run TTD `~32.68 s` (latency) / `~37.68 s` (error ratio, `+5.00 s` stagger); removal-to-clearance `~62.16 s` (manual removal; **not** `MTTR` or incident grouping) | `MEASURED` / `DERIVED` | [evidence/experiment-011/](evidence/experiment-011/README.md), [summary.json](evidence/experiment-011/summary.json), [traffic.log](evidence/experiment-011/traffic.log) |
| `EV-021` | Verify live disconnect detection, deadband hold & `--enable-proxy` recovery (Exp 012) | Offline disconnect tests & prior Exp 009 auto-enable (`EV-013`) | Proxy disabled (`17:40:40Z–17:42:32Z`, `±1 s`): **`1` `anomaly_opened`** (`http_error_ratio_5xx`, `17:41:03.969Z`, `0.6253`, `3` breaches) & **`1` `anomaly_cleared`** (`17:43:43.355Z`, `0`, `3` recoveries); `0` latency anomalies/duplicates; `473` reqs (`267` `201`, `206` `502`, `502` avg `3.37 ms`, `0` gen transport errs); `payment-service` `up=1` / `+0` reqs during disconnect (`unknown`); `--enable-proxy` restored `enabled=true` | Single-run TTD `~23.97 s` (`9.85 s` confirm); restoration-to-clearance `~71.36 s` (`(0.05, 0.10]` deadband hold verified live; manual restore, **not** `MTTR`) | `MEASURED` / `DERIVED` | [evidence/experiment-012/](evidence/experiment-012/README.md), [summary.json](evidence/experiment-012/summary.json), [traffic.log](evidence/experiment-012/traffic.log) |
| `EV-022` | Verify versioned v1.0 anomaly/incident contracts & deterministic lifecycle state machine (Phase 7.1) | No `contracts/` or incident domain package | `contracts/{anomaly-event,incident}.v1.schema.json` (valid JSON Schema Draft 2020-12); `services/api/internal/incident` (`gofmt`, `go vet`, `go test -count=1 ./...` [`0.015s`], `go test -race -count=1 ./...` [`1.044s`] — all 8 `services/api` tested pkgs PASS): deterministic SHA-256 `event_id`, timezone normalization, reconstructed Exp 010/011 fixtures, strict JSON rejection, full `7×7` transition matrix, `ESCALATED` halt semantics, no mutation on rejection | Offline deterministic domain verification only; no PostgreSQL, HTTP endpoints, evidence-snapshot schema, or incident grouping yet | `MEASURED` | [contracts/](contracts/README.md), `services/api/internal/incident/`, `ADR-020` |
| `EV-023` | Verify PostgreSQL Compose service, versioned SQL schema & atomic migration runner (Phase 7.2) | No database infrastructure or migrations | `postgres:17.12-alpine3.24` healthy (internal `5432/tcp` only); `0001` applied (`18:23:05.724874+00`, `4` tables, `0` leaked rows); idempotent `SKIP 0001`; all `9` negative assertions (`23514`/`23505`/`23503`) + `ROLLBACK` PASS; failed `0002` rolled back cleanly (`EXIT_CODE=3`); tampered checksum rejected (`EXIT_CODE=3`); `2` concurrent runners serialized via `pg_advisory_lock(72401001)` (`RC1=0`, `RC2=0`, `2` registry rows) | Verified live on isolated test DBs (temp DBs dropped; `chaospilot` & `chaospilot_verify` preserved). Bootstrap role is superuser — Go app must use a restricted role in Phase 7.3; `recovery_actions` deferred | `MEASURED` | [evidence/phase7-postgresql/](evidence/phase7-postgresql/README.md), [deploy/postgres/](deploy/postgres/README.md), `ADR-021` |
| `EV-024` | Verify least-privilege app role, `pgx/v5` pool & transactional incident repository (Phase 7.3) | Superuser bootstrap role only; no Go DB layer | `github.com/jackc/pgx/v5 v5.13.0`; `gofmt`/`go vet`/all `9` Go pkgs PASS (unit + `-race`) + `go build`; live isolated test DBs (`chaospilot_it_phase73` rotation + newly repeated `chaospilot_it_phase73r` w/ special-char password & `--env-file`, dropped after): `--audit` (`0` `PUBLIC` grants, `incident_events` append-only, `schema_migrations` denied), `TestLivePostgresIncidentRepositorySuite` PASS (`0.21s`, single-statement MVCC read, post-`RESOLVED` conflict/replay, `4`-way concurrent create/attach replay, `5/5` `42501` denials) | Verified on throwaway DB inside `chaospilot_default` (no published port); `chaospilot` & `chaospilot_verify` untouched. Monitoring loop & correlation policy deferred to Phase 7.4; `MaxConns=5` is provisional | `MEASURED` | [evidence/phase7-postgresql-repository/](evidence/phase7-postgresql-repository/README.md), [deploy/postgres/provision-app-role.sh](deploy/postgres/provision-app-role.sh), `ADR-022` |
| `EV-025` | Verify deterministic incident coordinator & same-service correlation (Phase 7.4.1) | Repository primitives only (no coordinator) | `services/api/internal/coordinator` + repo `LookupAnomalyEvent`/`ListActiveEpisodes`: `gofmt`/`go vet`/all `10` Go pkgs PASS (unit + `-race`), incl. reconstructed Exp 011 replay (`2` opens + `2` clears -> `1` `OPEN` incident, `2` episodes, `4` audit rows); live isolated DBs (`chaospilot_it_phase741` `0.07s` + post-review `chaospilot_it_phase741r` `0.06s`, dropped after): concurrent distinct-rule convergence to `1` incident, `ListActiveEpisodes`, `LookupAnomalyEvent`, ordered `4`-event history | Monitoring loop wiring, pending-transition batch & startup reconciliation remain deferred to Phase 7.4.2; correlation ≠ common root cause | `MEASURED` | [evidence/phase7-coordinator/](evidence/phase7-coordinator/README.md), `services/api/internal/coordinator/`, `ADR-023` |
| `EV-026` | Verify live monitoring persistence wiring, bounded pending batch & startup reconciliation (Phase 7.4.2) | Unwired monitoring loop (`Processor == nil`) | `config` + `detection.RestoreActiveEpisodes` + `monitoring.Runner` pending FIFO batch + `cmd/api` wiring: `go mod tidy`/`gofmt`/`go vet`/all `10` Go pkgs PASS (unit + `-race`) + `go build`; live isolated DB (`chaospilot_it_phase742`, dropped after): `TestLiveMonitoringPersistenceAndRestartReconciliation` PASS (`0.06s`: `2` rule openings -> `1` `OPEN` incident w/ `2` episodes, simulated restart reconciled, stayed active under insufficient traffic, cleared after `3` fresh recoveries leaving status `OPEN`, `4` audit rows) | Disabled by default (`CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED=false`) until developer provisions `chaospilot_app` on main DB; persistent deduplication ≠ guaranteed exactly-once delivery (crash window before DB commit remains) | `MEASURED` | [evidence/phase7-monitoring-persistence/](evidence/phase7-monitoring-persistence/README.md), `services/api/internal/monitoring/`, `ADR-024` |

### Detailed Registry Entries

#### `EV-001` — Docker Image Size Optimization (`payment-service`)
- **Engineering Objective:** Minimize container image footprint and remove build toolchains/shells/root privileges from runtime containers (`ADR-007`).
- **Baseline Measurement (`payment-service:v1`, single-stage):**
  - Reported Docker disk size: `1.44 GB` (`MEASURED`, developer-observed historical + confirmed present in local Docker image cache in [docker-images.txt](evidence/phase4-prometheus/docker-images.txt)).
  - Reported content size: `347 MB` (`MEASURED`, developer-observed historical).
- **Improved Measurement (`payment-service:v2`, historical multi-stage pre-Prometheus):**
  - Reported Docker disk size: `22.7 MB` (`MEASURED`, developer-observed historical).
  - Reported content size: `6.78 MB` (`MEASURED`, developer-observed historical).
- **Derived Improvement (historical `v1` vs `v2`):**
  - Approximately `98.42%` reduction in reported Docker disk size (`(1.44 GB - 22.7 MB) / 1.44 GB`, `DERIVED` from rounded inputs).
  - Approximately `98.05%` reduction in reported content size (`(347 MB - 6.78 MB) / 347 MB`, `DERIVED` from rounded inputs).
- **Subsequent Measurement (`payment-service:v2`, rebuilt with `prometheus/client_golang v1.25.0`):**
  - Reported Docker `SIZE`: `26.3 MB` (`MEASURED` in [docker-images.txt](evidence/phase4-prometheus/docker-images.txt)). Note: Adding `client_golang` increased the compiled static binary compared to the earlier stdlib-only `22.7 MB` build; historical `22.7 MB` / `6.78 MB` figures are preserved alongside current sizes for siblings `chaospilot/api:v1` (`22.6 MB`) and `chaospilot/order-service:v1` (`27.1 MB`).
- **Methodology & Environment:** Local Docker Desktop (`29.4.3`) on WSL2 Ubuntu (`linux/amd64`), comparing single-stage Go SDK image (`v1`) against multi-stage `golang` builder -> stripped static binary (`CGO_ENABLED=0`, `-ldflags="-s -w"`) on `alpine` runtime running as `65534:65534`.
- **Reproduction Commands:**
  - Inspect cached image sizes: `docker images --format "table {{.Repository}}\t{{.Tag}}\t{{.ID}}\t{{.Size}}"`
  - Rebuild multi-stage stack: `docker compose -f deploy/compose.yaml build`
- **Relevant Files & Commits:** `workloads/payment-service/Dockerfile`, `services/api/Dockerfile`, `workloads/order-service/Dockerfile`, `ADR-007`, commit `0f63549`.
- **Limitations & Assumptions:**
  - Do **not** conflate **Docker disk size** (local unpacked/snapshot storage accounting reported by `docker images`), **content size** (OCI image manifest/layer payload size), and **registry transfer size** (compressed network bytes pushed/pulled over TLS).
  - Input figures (`1.44 GB`, `347 MB`, `22.7 MB`, `6.78 MB`) reflect Docker's rounded CLI display precision.

#### `EV-002` — Experiment 003: Payment Service Metrics Accuracy
- **Engineering Objective:** Verify bounded Prometheus counter, histogram, and in-flight gauge accuracy on `workloads/payment-service` under controlled mixed outcomes.
- **Provenance:** **Developer-observed historical experiment** (not executed in the current agent session; recorded in [TESTING.md](TESTING.md) §6).
- **Baseline:** Pre-instrumentation `payment-service` (`0` exposed metrics).
- **Measured Results (`MEASURED`):**
  - Sample size: `100` inbound requests (`POST /payments`).
  - Status breakdown: `80` HTTP `200`, `15` HTTP `402` (business decline), `5` HTTP `400` (client validation error), `0` HTTP `5xx`.
  - `http_request_duration_seconds_count`: `100` observations (`100/100` agreement with request count).
  - Aggregate handler duration (`_sum`): `0.015220766 s`.
  - Histogram distribution: All `100` observations completed within the `le="0.005"` (`5 ms`) bucket.
  - Remaining `http_requests_in_flight`: `0`.
- **Derived Result (`DERIVED`):**
  - Derived average handler latency: `0.015220766 s / 100 ≈ 0.1522 ms`.
- **Methodology & Environment:** Controlled local Docker Compose execution with simulated in-process payment validation (no external payment gateway or database).
- **Relevant Files & Commits:** `workloads/payment-service/internal/metrics/metrics.go`, `workloads/payment-service/internal/server/`, `ADR-008`, commit `403d71d`.
- **Limitations:** Controlled local functional verification using simulated payment logic, **not** a production throughput or tail-latency benchmark.

#### `EV-003` — Experiment 004: Order Dependency Failure & Recovery
- **Engineering Objective:** Verify inbound HTTP and outbound `PaymentClient` telemetry accuracy across normal calls, invalid inputs, simulated declines, dependency timeouts, and manual restart recovery.
- **Provenance:** **Developer-observed historical experiment** (not executed in the current agent session; recorded in [TESTING.md](TESTING.md) §6).
- **Measured Results (`MEASURED`):**
  - Inbound Order Service (`50` total requests): `30` HTTP `201`, `5` HTTP `400`, `5` HTTP `402`, `10` HTTP `504`; `50` histogram observations; aggregate duration `20.062917591 s`.
  - Outbound `PaymentClient` (`45` total dependency operations): `30` `outcome="success"`, `5` `outcome="declined"`, `10` `outcome="timeout"`; `45` histogram observations; aggregate dependency duration `20.050921198 s`; `35` ops completed within `10 ms` (`le="0.01"`), `10` ops completed in the `(2, 3]` second bucket; `0` remaining in-flight operations (inbound & outbound).
  - Request filtering & restart behavior: `5` invalid orders (`400`) were rejected prior to invoking Payment Service (`50 - 45 = 5`). All `10` post-recovery orders succeeded (`201`). After Payment Service restarted, its process-local Prometheus counters reset to `0`, then recorded `10` successful requests with aggregate handler duration `0.002344816 s`.
- **Derived Results (`DERIVED`):**
  - Derived average inbound order latency: `20.062917591 s / 50 ≈ 401.26 ms`.
  - Observed Order Service HTTP `5xx` rate: `10 / 50 = 20%`.
  - Derived average outbound dependency latency: `20.050921198 s / 45 ≈ 445.58 ms`.
  - Derived dependency timeout rate: `10 / 45 ≈ 22.22%`.
  - Aggregate duration share in dependency calls: `20.050921198 / 20.062917591 ≈ 99.94%`.
- **Configuration & Files:** `CHAOSPILOT_PAYMENT_TIMEOUT=2s`, `workloads/order-service/internal/client/payment.go`, `workloads/order-service/internal/metrics/metrics.go`, `ADR-009`.
- **Limitations & Qualifications:**
  - The exact network-level cause of the observed `10` timeouts was **not** independently captured at the packet/socket layer; only the `2s` dependency timeout outcome was observed.
  - Service restoration was performed **manually** (restarting the service process), **not** via autonomous remediation.

#### `EV-004` — Automated Go Race-Detector Verification
- **Engineering Objective:** Verify correctness and data-race freedom across HTTP routing, validation, cancellation, panic instrumentation, and concurrent load tests.
- **Measured Results (`MEASURED`):**
  - `services/api` (`internal/config`, `internal/logging`, `internal/server`): all tests PASS with `-race -count=1`.
  - `workloads/payment-service` (`internal/config`, `internal/logging`, `internal/metrics`, `internal/server`): all tests PASS with `-race -count=1`.
  - `workloads/order-service` (`internal/client`, `internal/config`, `internal/logging`, `internal/metrics`, `internal/server`): all tests PASS with `-race -count=1`.
- **Reproduction Commands:**
  - `cd services/api && go vet ./... && go test -race -count=1 ./...`
  - `cd workloads/payment-service && go vet ./... && go test -race -count=1 ./...`
  - `cd workloads/order-service && go vet ./... && go test -race -count=1 ./...`
- **Artifacts:** [go-test-api.txt](evidence/phase4-prometheus/go-test-api.txt), [go-test-payment-service.txt](evidence/phase4-prometheus/go-test-payment-service.txt), [go-test-order-service.txt](evidence/phase4-prometheus/go-test-order-service.txt).
- **Limitations:** Unit/HTTP tests run in-process using `httptest` and synchronized test doubles rather than multi-container chaos fault injection.

#### `EV-005` — Phase 4 Prometheus Deployment & Scrape Verification
- **Engineering Objective:** Deploy pinned Prometheus (`prom/prometheus:v3.17.0`), validate YAML config, and verify live target scraping for both workloads (`ADR-011`).
- **Measured Results (`MEASURED`):**
  - `promtool check config /etc/prometheus/prometheus.yml` returned `SUCCESS`.
  - `docker compose -f deploy/compose.yaml config -q` exited `0`.
  - Live `/api/v1/targets` shows both `order-service:8081` (`lastScrapeDuration: ~1.69 ms`) and `payment-service:8082` (`lastScrapeDuration: ~1.32 ms`) with `health: "up"`, `5s` scrape interval, `3s` timeout.
  - Live `/api/v1/query?query=up` returned value `"1"` for both jobs.
- **Artifacts:** [promtool-check.txt](evidence/phase4-prometheus/promtool-check.txt), [prometheus-targets.json](evidence/phase4-prometheus/prometheus-targets.json), [promql-up.json](evidence/phase4-prometheus/promql-up.json).
- **Limitations:** Local Compose MVP choice (`5s` scrape interval, `7d` / `1GB` retention); `chaospilot-api` is intentionally unscraped until Milestone 3 instrumentation.

#### `EV-019` — Experiment 010: Live Automatic Latency Anomaly Detection
- **Engineering Objective:** Verify the Phase 6.5 monitoring loop (`Collector` → `Evaluator` → `StatefulDetector` → `monitoring.Runner`) end-to-end against a live `1000 ms` downstream Toxiproxy latency fault and subsequent manual fault removal.
- **Measured Results (`MEASURED`):**
  - Complete `chaospilot-api` container log audit (`243` lines, `16` non-`/healthz`/`/readyz` lines): `1` `anomaly_opened` (`2026-12-20T17:11:11.802515294Z`, `order-service`, `http_p95_latency`, `first_observed_at=17:11:01.956550010Z`, `observed=1.318181818181818 s`, `threshold=0.5 s`, `consecutive_count=3`) and `1` `anomaly_cleared` (`17:14:16.010513382Z`, `first_observed_at=17:14:06.160441748Z`, `observed=0.0024543478260869566 s`, `threshold=0.3 s`, `consecutive_count=3`). Zero duplicate transitions, zero unrelated anomalies, `payment-service` never breached (`p95 ≈ 0.95 ms`).
  - Pre-experiment transient flip (`17:01:04.815Z` → `17:01:14.677Z`, `unknown → abnormal → unknown`) was suppressed by hysteresis without opening an anomaly.
  - Developer-reported traffic summary (`498` total, `498` HTTP `2xx`, `0` `402`/`4xx`/`5xx`/transport errors, `359.596 s`, `1.385 req/s`, `min=1.53 ms`, `avg=185.17 ms`, `max=1023.09 ms`) matches raw Prometheus counter totals (`498` on `order-service` `201`, `payment-service` `200`, and `dependency_requests_total` `success`).
  - Final state verified: `payment-service` proxy `enabled: true`, `toxics: []`, both Prometheus targets `health: "up"`.
- **Derived Durations (`DERIVED`, `±1 s` precision on manual injection `17:10:49Z` and removal `17:13:09Z`):**
  - Fault duration: `~140.0 s`; single-run TTD: `~22.803 s` (onset `12.957 s` + breach confirmation `9.846 s`); removal-to-clearance: `~67.011 s` (`[60s]` window aging `57.160 s` + recovery confirmation `9.850 s`); active anomaly duration: `184.208 s`; HTTP success rate: `100.0%`.
- **Artifacts & Reproduction:** [evidence/experiment-010/README.md](evidence/experiment-010/README.md), [summary.json](evidence/experiment-010/summary.json), [chaospilot-api.log](evidence/experiment-010/chaospilot-api.log), `evidence/experiment-010/queries/*.json`.
- **Limitations & Qualifications:** Automatic anomaly clearance followed **manual** fault removal and is **not** autonomous remediation or `MTTR`. One run (`n=1`) does not establish a statistical `MTTD` or false-positive rate. Classic `19`-bucket linear interpolation inside `(1.0, 1.5]` produced `1.318 s` (opening) and `1.475 s` (plateau) while client max latency was `1023.09 ms`. Traffic-generator stdout was not saved raw; `17:01Z` pre-experiment metric window was not exported.

#### `EV-020` — Experiment 011: Live Multi-Rule Automatic Anomaly Detection
- **Engineering Objective:** Verify independent concurrent tracking and clearance of **both** `http_p95_latency` and `http_error_ratio_5xx` under a `3000 ms` downstream delay exceeding Order Service's `2000 ms` dependency timeout.
- **Measured Results (`MEASURED`):**
  - Container log audit (`423` total lines; `>= 17:20:00Z` window): exactly **`2` `anomaly_opened`** (`http_p95_latency` confirmed `17:26:47.681619436Z`, `observed=2.0695 s`; `http_error_ratio_5xx` confirmed `17:26:52.683511726Z`, `observed=0.22994578348237515`) and **`2` `anomaly_cleared`** (both confirmed `17:29:02.156892377Z`, `observed=0.0024452941176470585 s` and `0`); zero duplicates or unrelated anomalies.
  - Raw [traffic.log](evidence/experiment-011/traffic.log) (`513` reqs, `359.964 s`, `1.425 req/s`, `min=1.56 ms`, `avg=163.73 ms`, `max=2030.37 ms`): `472` HTTP `201` (`92.0078%`), `41` contiguous HTTP `504` (`7.9922%`, `seq=216..256`), `0` `402`/`4xx`/generator transport errors. Generator saw `transport_errors=0` because `order-service` remained reachable and returned valid HTTP `504`s while timing out internally on `order-service → toxiproxy:8666`.
  - Exact Prometheus counter agreement: `order-service` `201` (`+472`), `504` (`41`), `dependency_requests_total` `success` (`+472`) / `timeout` (`41`), `payment-service` `200` (`+513`, `p95 = 0.950–0.970 ms`, `err_ratio = 0`).
  - Final state: `payment-service` proxy `enabled: true`, `toxics: []`, both Prometheus targets `health: "up"`.
- **Derived Durations (`DERIVED`, `±1 s` precision on manual injection `17:26:15Z` and removal `17:28:00Z`):**
  - Fault duration `~105.0 s`; latency TTD `~32.682 s` (`10.001 s` confirm); error-rate TTD `~37.684 s` (`10.002 s` confirm, `+5.002 s` stagger because `p95` crossed `0.5 s` one poll cycle before `err_ratio` crossed `0.10`); manual removal to clearance `~62.157 s` for both rules (`52.154 s` window aging + `10.003 s` confirm); active durations `134.475 s` (latency) / `129.473 s` (error ratio).
- **Comparison vs. Experiment 010 (`EV-019`):** `1000 ms` delay (`EV-019`) triggered `http_p95_latency` only (`498/498` `2xx`, TTD `~22.80 s`), whereas `3000 ms` delay (`EV-020`) exceeded the `2s` timeout and triggered both rules (`472` `201` / `41` `504`, latency TTD `~32.68 s` due to slower closed-loop arrival rate during `~2 s` stalls).
- **Architectural Implication (Independent Rules vs. Incidents):** One downstream fault produced two independent rule anomaly records `5.0 s` apart. Future Milestone 2 **incident grouping** (not implemented yet) is required to deduplicate correlated rule breaches into a single incident for investigation and recovery.
- **Artifacts & Reproduction:** [evidence/experiment-011/README.md](evidence/experiment-011/README.md), [summary.json](evidence/experiment-011/summary.json), [traffic.log](evidence/experiment-011/traffic.log), [chaospilot-api.log](evidence/experiment-011/chaospilot-api.log), `evidence/experiment-011/queries/*.json`.
- **Limitations & Qualifications:** Manual fault removal (**not** autonomous remediation/`MTTR`); single run (`n=1`, no aggregate `MTTD`/false-positive claim); no per-request cross-service `X-Request-ID` pairing across service logs; plateau `p95 = 2.095 s` is `(2.0, 2.1]` histogram interpolation vs `2030.37 ms` client max.

#### `EV-021` — Experiment 012: Live Disconnect Detection & Phase 6 Checkpoint
- **Engineering Objective:** Verify fail-fast disconnect detection (`http_error_ratio_5xx` only, no latency anomaly, `payment-service` zero traffic yet `up=1`), live hysteresis deadband holding, and the first live restoration using explicit `./scripts/fault-clear.sh --enable-proxy` (`ADR-014`).
- **Measured Results (`MEASURED`):**
  - Log audit (`555` container lines; `>= 17:35:00Z` window): **`1` `anomaly_opened`** (`http_error_ratio_5xx`, `first_observed_at=17:40:54.117087454Z`, `confirmed_at=17:41:03.969420629Z`, `observed=0.625301577841162`, `consecutive_count=3`) and **`1` `anomaly_cleared`** (`first_observed_at=17:43:33.354598445Z`, `confirmed_at=17:43:43.354896457Z`, `observed=0`, `consecutive_count=3`); zero duplicates, zero latency anomalies.
  - Hysteresis deadband verified live: `order-service` flipped `abnormal → healthy` at `17:43:28.478Z` (Prometheus `17:43:25Z` `err_ratio=0.0594`, inside `(0.05, 0.10]`), while the stateful detector held the anomaly active until `err_ratio <= 0.05` (`0` at `17:43:30Z`).
  - `traffic.log` (`473` lines, no summary footer present; `17:40:29Z → 17:44:44Z`, `~255 s` span, `~1.855 req/s` derived): `267` `201` (`56.45%`), `206` contiguous `502` (`43.55%`, `seq=23..228`, `avg=3.37 ms`, `max=11.58 ms`), `0` `402`/`4xx`/`504`/generator transport errors.
  - Exact Prometheus agreement: `order-service` `201` (`+267`), `502` (`206`), `504` (`+0`); `dependency_requests_total` `success` (`+267`), `timeout` (`+0`), `transport_error` (`206`); `payment-service` `200` (`+267`, frozen at `1033` across `17:40:45Z–17:42:35Z`, `up=1`, transitioned `healthy → unknown` at `17:41:33.839Z`).
  - Explicit `--enable-proxy` restored proxy (`enabled=true`, `toxics: []`), both Prometheus targets `health: "up"`.
- **Derived Durations (`DERIVED`, `±1 s` manual timestamps):** Fault duration `~112.0 s`; single-run TTD `~23.969 s` (`9.852 s` breach confirm); restoration-to-clearance `~71.355 s` (`61.355 s` aging + deadband + `10.000 s` confirm); active duration `159.385 s`.
- **Consolidated Detection Comparison (Experiments 010 / 011 / 012):**
  - `Exp 010` (`EV-019`, `1000 ms` delay): `498` `201`, `http_p95_latency` only (`1.318 s`), TTD `~22.80 s`, clearance `~67.01 s`, Payment `+498` `200`.
  - `Exp 011` (`EV-020`, `3000 ms` delay vs `2s` timeout): `472` `201` / `41` `504`, `http_p95_latency` (`2.0695 s`, TTD `~32.68 s`) + `http_error_ratio_5xx` (`0.2299`, TTD `~37.68 s`), clearance `~62.16 s`, Payment `+513` `200`.
  - `Exp 012` (`EV-021`, `disconnect`): `267` `201` / `206` `502`, `http_error_ratio_5xx` only (`0.6253`), TTD `~23.97 s`, clearance `~71.36 s`, Payment `+0` during disconnect (`unknown`, `up=1`).
- **Artifacts & Reproduction:** [evidence/experiment-012/README.md](evidence/experiment-012/README.md), [summary.json](evidence/experiment-012/summary.json), [traffic.log](evidence/experiment-012/traffic.log), [chaospilot-api.log](evidence/experiment-012/chaospilot-api.log), `evidence/experiment-012/queries/*.json`.
- **Limitations & Qualifications:** Missing `generate-traffic.sh` summary footer (span/RPS derived from line timestamps); manual restoration (**not** autonomous remediation/`MTTR`); single run (`n=1`, no statistical `MTTD`/false-positive claim); in-memory detector state only, no `contracts/`/PostgreSQL/incident manager yet, single-target-per-service assumption, provisional thresholds, `[60s]` rolling-window lag.

#### `EV-022` — Phase 7.1: Versioned Incident Contracts & Deterministic Domain Model
- **Engineering Objective:** Establish strict cross-language v1.0 JSON Schemas (`contracts/`) and a pure, deterministic Go incident lifecycle state machine before adding PostgreSQL persistence (`ADR-020`).
- **Measured Results (`MEASURED`):**
  - `contracts/anomaly-event.v1.schema.json` (11 required fields, Draft 2020-12, `rule_id`↔`unit` coupling) and `contracts/incident.v1.schema.json` (8 required fields, Draft 2020-12, conditional `RESOLVED`/`ESCALATED` invariants): **JSON syntax verified** via Python `json.load` (full JSON Schema validator not embedded).
  - `cd services/api && gofmt -l . && go vet ./... && go test -count=1 ./... && go test -race -count=1 ./...`: `gofmt` clean, `go vet` exit `0`, all 8 tested packages PASS including `internal/incident` (`0.015 s` normal, `1.044 s` `-race`).
  - Verified deterministic SHA-256 `event_id` (`anom-<64 hex>`) stability across replays, timezone offsets (`IST` vs `UTC`), and prose/float edits; distinct IDs across rules, event types, and episodes; strict JSON rejection (`DisallowUnknownFields`, trailing tokens, bad `schema_version`, tampered `event_id`); exhaustive `7×7` transition matrix; direct `OPEN → RESOLVED` and `anomaly_cleared` open/resolve rejection; `ESCALATED` halt semantics (`resolved_at` forbidden, non-empty reason required); and zero input mutation on every rejected call.
- **Alternatives Considered & Trade-offs:** Chose content-derived SHA-256 `event_id` over random UUIDs (enables idempotent ingestion), excluded `observed`/`message` to prevent drift, separated pure Go validation from embedding a third-party JSON Schema validator library, and deferred PostgreSQL/HTTP/evidence-snapshot schemas/correlation execution to Phase 7.2+.
- **Unresolved Decisions / Interview Notes:** Whether `ESCALATED` incidents support explicit human-initiated reopen transitions (outside automation) will be decided during PostgreSQL/API design. Same-service correlation means related symptoms, **not** confirmed common root cause (Exp 011 motivating example).
- **Resume / Qualification Guidance:** Do **not** claim persistent incident deduplication, PostgreSQL-backed incident management, or autonomous recovery until Phase 7.2+ / Milestone 4 are implemented and verified.

#### `EV-023` — Phase 7.2: PostgreSQL Infrastructure & Versioned Migrations
- **Engineering Objective:** Add pinned PostgreSQL (`postgres:17.12-alpine3.24`), versioned incident schema migrations (`incidents`, `incident_anomalies`, `incident_events`; `recovery_actions` deferred), and an advisory-locked atomic `psql` migration runner (`ADR-021`).
- **Live & Static Verification (`MEASURED`):**
  - Static: `docker compose -f deploy/compose.yaml --env-file deploy/.env.example config -q`, `bash -n deploy/postgres/migrate.sh`, `migrate.sh --help`, `git diff --check`, and Docker Hub digest check (`sha256:b1a82bbd00d3a590fa07ae000cf6043af30b41589fe4d1bfc758239d5ea610d7`).
  - Live container & main DB: `chaospilot-postgres-1` healthy (`5432/tcp` internal only); `PostgreSQL 17.12`; `0001` applied `2026-12-20 18:23:05.724874+00` (`40154032...`); `0` fixture rows in both `chaospilot` and `chaospilot_verify`; `--status` & rerun confirmed `SKIP 0001`.
  - Isolated schema assertions (`verify-isolated.sql` on `chaospilot_verify`): all `9` negative assertions passed with exact SQLSTATEs (`23514`, `23505`, `23503`) and rolled back cleanly.
  - Migration safety (dedicated temp DBs dropped after run): failed `0002` (`CREATE TABLE` + `1/0`) exited `3` with zero partial table or registry row; tampered copy of `0001` exited `3` leaving stored checksum intact; `2` concurrent runners serialized cleanly via `pg_advisory_lock(72401001)` (`RC1=0`, `RC2=0`, `SKIP 0001`/`0002`, `2` registry rows).
- **Role Audit & Limitations:** Bootstrap role `chaospilot` is a PostgreSQL superuser (`Superuser, Create role, Create DB, Replication, Bypass RLS`) and must be reserved for administration/migrations only — Phase 7.3 must introduce a restricted least-privilege Go app role. `ESCALATED` blocks new automated incidents for the same service until manual resolution; no Go DB driver/persistence yet; `recovery_actions` deferred.
- **Artifacts:** [evidence/phase7-postgresql/](evidence/phase7-postgresql/README.md) (`10` raw evidence files + `README.md`).

#### `EV-024` — Phase 7.3: Least-Privilege Role, `pgx/v5` Pool & Transactional Repository
- **Engineering Objective:** Add a restricted DML-only PostgreSQL application role (`incident_events` append-only, zero `schema_migrations` access) and implement the bounded `pgx/v5` (`v5.13.0`) connection pool and transactional `IncidentRepository` (`ADR-022`).
- **Measured Results (`MEASURED`):**
  - Offline: `go mod tidy`, `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...` (all `9` tested packages PASS), `go build ./cmd/api`, `bash -n deploy/postgres/provision-app-role.sh`.
  - Live isolated DB (`chaospilot_it_phase73` + role `chaospilot_app_it73`, both dropped post-test; `chaospilot` & `chaospilot_verify` untouched):
    - `provision-app-role.sh` idempotent create + rotate (`PW1` rejected after rotating to `PW2`).
    - `--audit`: `rolsuper=f`, `rolcreatedb=f`, `rolcreaterole=f`, `rolreplication=f`, `rolbypassrls=f`, `incidents`/`incident_anomalies` (`SEL/INS/UPD`), `incident_events` (`SEL/INS` only), `schema_migrations` (all `false`), `incident_anomalies_id_seq` (`USAGE/SELECT`), `PUBLIC` table grants `0`.
    - `TestLivePostgresIncidentRepositorySuite` (`0.14 s` inside `chaospilot_default`, no published DB port): PASS covering atomic create, duplicate unresolved conflict, sequential & `4`-way concurrent `CreateIncident`/`AttachAnomaly` replay, `ErrEventPayloadConflict`, multi-rule & sequential repeated episodes, stale clear rejection, `ESCALATED` mutation blocks, `ErrStaleVersion`, ordered `9`-event audit history, JSONB nanosecond timestamp preservation, fresh-pool reload, and `5/5` `42501` privilege denials.
- **Bug Caught During Live Testing:** Initial `provision-app-role.sh` nested single quotes inside `sh -c '...' <<'"'"'SQL'"'"'` broke `format('ALTER ROLE %I ...')` parsing; replaced with a clean outer bash heredoc piped into `exec psql`.
- **Limitations & Deferred Work:** Monitoring loop wiring, correlation policy, HTTP incident endpoints, AI investigation, and `recovery_actions` remain deferred. `MaxConns=5` and `5s` timeouts are provisional defaults, not load-test benchmarks.

#### `EV-025` — Phase 7.4.1: Deterministic Incident Coordinator & Correlation Policy
- **Engineering Objective:** Implement an application-layer `Coordinator` encapsulating same-service symptom correlation, global replay detection, bounded race retries, explicit `ESCALATED` blocking, and read-only reconciliation primitives (`LookupAnomalyEvent`, `ListActiveEpisodes`) before wiring the monitoring loop (`ADR-023`).
- **Measured Results (`MEASURED`):**
  - Offline: `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` PASS across all `10` tested packages (`internal/coordinator`: `0.006s` / `1.027s`). Verified reconstructed Exp 011 replay (`2` opens + `2` clears → `1` `OPEN` incident, `2` episodes, `4` audit rows), independent services, concurrent distinct-rule convergence, orphan/stale clear rejection, post-`RESOLVED` replay retention + conflict rejection, `ESCALATED` blocking, bounded retry, context cancellation, and unavailable storage separation.
  - Live isolated DB (`chaospilot_it_phase741` + `chaospilot_app_it741`, dropped after; `chaospilot` & `chaospilot_verify` untouched): `TestLivePostgresIncidentRepositorySuite` PASS (`0.17s`) and `TestLivePostgresCoordinatorIntegration` PASS (`0.07s`: concurrent distinct-rule convergence to `1` incident on PostgreSQL, `ListActiveEpisodes=2`, both clears leaving incident `OPEN`, `LookupAnomalyEvent`, `4`-event ordered history).
- **Limitations & Deferred Work:** Monitoring integration (pending-transition batch, backpressure, startup reconciliation, crash window acknowledgment) is designed in `ADR-023` but not yet implemented (Phase 7.4.2). Same-service correlation means related symptoms, **not** confirmed common root cause.

#### `EV-026` — Phase 7.4.2: Live Monitoring Persistence Integration & Startup Reconciliation
- **Engineering Objective:** Connect `monitoring.Runner` to `coordinator.Coordinator` and `postgres.Repository` with opt-in config (`false` default), bounded FIFO retry batching, fail-closed integrity handling, and startup reconciliation (`ADR-024`).
- **Measured Results (`MEASURED`):**
  - Offline: `go mod tidy`, `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...` (all `10` tested packages PASS), and `go build -o /dev/null ./cmd/api`. Covered superuser rejection, missing password/monitor rejection, restore validation without mutation, unknown/insufficient-traffic preservation, `3`-obs recovery hysteresis, reconciliation failure/retry, partial batch ack-loss replay, permanent fail-closed rejection, and `ESCALATED` exclusion (`persisted=false`).
  - Live isolated DB (`chaospilot_it_phase742` + `chaospilot_app_it742`, dropped after; `chaospilot` & `chaospilot_verify` untouched): `TestLiveMonitoringPersistenceAndRestartReconciliation` PASS (`0.06s`: `2` openings → `1` `OPEN` incident w/ `2` episodes, fresh detector/runner reconciled from PostgreSQL, held active under insufficient traffic, cleared both after `3` fresh recoveries leaving incident `OPEN`, `4` audit rows).
- **Limitations & Deferred Work:** Main Compose stack still defaults `CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED=false` pending manual `chaospilot_app` provisioning and `chaospilot-api` rebuild. **Persistent deduplication ≠ guaranteed exactly-once delivery** — transitions in memory that never committed before a hard crash cannot be recovered. HTTP incident endpoints, AI investigation, and `recovery_actions` remain deferred.

#### `EV-006` — Experiment 005: Historical Continuous Workload Outage & Recovery Analysis
- **Engineering Objective:** Recover exact historical Prometheus `/api/v1/query_range` telemetry across a live continuous workload run spanning healthy baseline, manual `payment-service` shutdown, and manual restoration, verifying PromQL contract behavior under real scrape gaps and rolling windows.
- **Timezone & Export Interval (`MEASURED`):** `UTC` (`Etc/UTC`, `+0000` confirmed against host and Prometheus `runtimeinfo`). Exported `2026-12-17T18:53:00Z` to `2026-12-17T19:10:00Z` at `5s` step matching Prometheus `scrape_interval`.
- **Phase Timeline (`MEASURED`):**
  - Pre-experiment cumulative TSDB state (`18:53:30Z`): `234` orders (`230` `201`, `1` `400`, `3` `402`), `233` payments (`230` `200`, `3` `402`).
  - Healthy Burst 1 (`18:53:35Z`–`18:55:00Z`): `+169` HTTP `201` (`234 -> 403`), followed by idle gap (`18:55:05Z`–`19:01:50Z`, `0` new requests; ratio/latency PromQL queries properly return missing/empty).
  - Healthy Main Run (`19:01:55Z`–`19:05:30Z`): `+424` HTTP `201` (`403 -> 827`); steady `[1m]` PromQL baseline (`19:02:55Z`–`19:05:25Z`, `31` samples): Order throughput mean `1.9339 req/s` (`1.9257–1.9455`), Payment throughput mean `1.9344 req/s`, Order `avg` latency `1.139 ms`, Order `p95` `4.767 ms`, Payment `avg` latency `0.149 ms`, Dependency `avg` latency `0.977 ms`, `0.0%` HTTP `5xx` and `0.0%` technical failure.
  - Fault onset & outage (`up{job="payment-service"} == 0` across `21` consecutive scrapes `19:05:30Z`–`19:07:10Z`, `105s`): `+44` total orders (`827 -> 871`: `2` `201`, `1` `502`/`transport_error`, `41` `504`/`timeout`). Once `[1m]` window cleared pre-outage samples (`19:06:30Z`–`19:07:15Z`, `10` samples): Order throughput mean `0.3995 req/s` (`0.3975–0.3999`), Payment series absent, HTTP `5xx` `100.0%`, technical failure `100.0%`, dependency timeout `100.0%`, Order `avg` latency `2.0011 s`, dependency `avg` latency `2.0009 s`, estimated `p95` `2.9500 s`.
  - Recovery (`up{job="payment-service"} == 1` at `19:07:15Z`): `payment-service` counter reset `816 -> 3` HTTP `200` (`resets(http_requests_total[5m]) = 1`; `resets(...[1m]) = 0` because the `110s` outage gap exceeded `1m`). `order-service` resumed `201` immediately (`+10` by `19:07:20Z`), `[1m]` error/timeout rates returned to `0.0%` at `19:08:10Z` (`55s` post-recovery), and Recovered steady window (`19:08:15Z`–`19:09:15Z`, `13` samples) matched baseline: Order throughput mean `1.9315 req/s`, Payment mean `1.9245 req/s`, Order `avg` latency `1.093 ms`, `p95` `4.750 ms`. Workload stopped in `(19:09:10Z, 19:09:15Z]` at `1100` total orders (`+866` experiment total: `824` `201`, `1` `502`, `41` `504`).
- **Derived Comparisons (`DERIVED`):**
  - Throughput change (Healthy Main Run -> Degraded Outage): `1.9339 -> 0.3995 req/s` (**`-79.34%`**; consistent with screenshot estimate `~79.7%` from `1.92 -> 0.39`).
  - Average inbound latency increase: `1.139 ms -> 2.0011 s` (**`1756.9x`**, `+2.0000 s`).
- **Artifacts & Reproduction:** [evidence/experiment-005/README.md](evidence/experiment-005/README.md), [summary.json](evidence/experiment-005/summary.json), [query_definitions.json](evidence/experiment-005/query_definitions.json), `evidence/experiment-005/queries/*.json`.
- **Limitations:** Single-concurrency closed-loop workload generator (`in_flight == 1` during outage -> sequential `~0.5s` pacing + `2s` timeout ≈ `0.40 req/s`), **not** a capacity benchmark; manual service stop/start (no autonomous detection/MTTD/MTTI/MTTR claimed); no packet-level outage trace.

#### `EV-007` — Histogram Bucket Resolution Analysis (`2.95s` p95 Artifact)
- **Engineering Objective:** Verify why Experiment 005 estimated p95 reached `2.950 s` while average latency remained `2.001 s`, and evaluate future anomaly-detection bucket placement.
- **Measured Evidence (`MEASURED` & `DERIVED`):**
  - Both services configure `Buckets: {0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 10}` (`workloads/order-service/internal/metrics/metrics.go`, `workloads/payment-service/internal/metrics/metrics.go`).
  - Outage histogram delta (`19:05:30Z -> 19:07:15Z`): `order-service` `le="2.0"` increased by only `+3` (`2` `201` + `1` `502` under `25 ms`), while `le="3.0"` increased by `+44` (capturing all `41` `504` timeouts at `~2.001s` strictly in `(2.0, 3.0]`).
  - Inside `(2.0, 3.0]`, linear interpolation yields `2.0 + (3.0 - 2.0) * 0.95 = 2.950 s` (+`47.4%` above actual `2.001s` mean). Likewise, healthy `~0.15–1.1 ms` latencies inside `(0, 0.005]` interpolate to `4.75 ms` (`>30x` above Payment Service's `0.15 ms` mean).
- **Recommendation (pending approval, not implemented):** Expand finite buckets around sub-5ms and `1s–3s` timeout zones (e.g., `0.001, 0.0025, 0.005, ..., 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10`, trading `+7` `_bucket` series per histogram) or evaluate Prometheus native histograms in Milestone 2.
- **Revised Implementation (`ADR-012`, unit/race + live Experiment 006 verified):** Updated both workload services to `0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10` (`19` finite buckets; `+7` `_bucket` series per active histogram label combination). `TestHistogramBucketsAndSyntheticTimeoutResolution` (`40` synthetic `2.001 s` + `1` `1.2 ms` -> interpolated `2.094875 s` vs `2.94875 s` previously) and `TestHistogramBucketsAndCumulativeCounts` pass under `go test -race` (`MEASURED`). Live Experiment 006 (`EV-008`) measured `2.095 s` p95 (`-89.03%` p95-to-mean discrepancy reduction). The `1 ms` minimum boundary cannot distinguish individual sub-millisecond durations, and historical (`12`-bucket) vs revised (`19`-bucket) schemas must not be mixed.

---

## 3. Historical Measurement Context & Caveats

All historical measurements supplied prior to Phase 4 (`EV-001` baseline/`v2` pre-Prometheus, `EV-002` Experiment 003, `EV-003` Experiment 004) are recorded verbatim in Section 2 and [TESTING.md](TESTING.md) §6 so historical context is never lost:

1. **Docker Image Evolution (`EV-001`):** Historical `payment-service:v2` measured `22.7 MB` disk / `6.78 MB` content when built with Go stdlib only (`0f63549`). After adding `github.com/prometheus/client_golang v1.25.0`, the rebuilt local `payment-service:v2` image (`31ec90f96e23`) reports `26.3 MB` in `docker images`. Both numbers are preserved so the dependency footprint delta (`+3.6 MB` disk) remains transparent.
2. **Simulated Workloads (`EV-002`, `EV-003`):** Both experiments exercised controlled local Docker Compose stacks with simulated in-memory validation and no persistent database, making them functional telemetry correctness proofs rather than capacity benchmarks.

---

## 4. Engineering Problem-Solving Log

### Resolved Problems

| # | Problem | Symptoms & Root Cause | Chosen Solution & Trade-offs | Regression Evidence / Ref |
|---|---|---|---|---|
| **P-01** | **Docker image size bloat (`1.44 GB`)** | Single-stage image shipped full Go toolchain, source, and Debian base (`347 MB` content). | Multi-stage build compiling stripped static binary (`CGO_ENABLED=0`, `-ldflags="-s -w"`) onto minimal Alpine non-root (`65534:65534`) runtime (`ADR-007`). Trade-off: minimal runtime has no compiler/debug tools. | `EV-001`, commit `0f63549` |
| **P-02** | **Windows OneDrive vs WSL2 & Docker Desktop integration** | Slow cross-filesystem I/O and risk of Windows path leakage (`AGENTS.md` §8). | Relocated repo into native WSL2 ext4 (`/home/shset/projects/ChaosPilot`) using Docker Desktop WSL2 backend (`ADR-006`). No in-WSL Docker Engine duplicate installed. | `ADR-006`, [environment.txt](evidence/phase4-prometheus/environment.txt) |
| **P-03** | **Prometheus duplicate-registration panics** | Using `prometheus.DefaultRegisterer` causes `AlreadyRegisteredError` panics when tests construct multiple server instances in parallel. | Per-server `prometheus.NewRegistry()` injected into `Server` and `PaymentClient` (`ADR-008`). Isolated metrics per server; global process collectors must be registered explicitly if needed later. | `metrics_test.go` (isolated registry tests), `ADR-008` |
| **P-04** | **Health-check & 404 traffic distorting business metrics** | Polling `/healthz`, `/readyz`, `/metrics`, `/` or hitting arbitrary unknown paths pollutes business error/latency metrics or causes unbounded `route` label cardinality. | Explicit route allowlisting (`/payments`, `/orders` only); monitoring endpoints and unmatched routes are uninstrumented by business metrics (`ADR-008`). | `server_test.go` (monitoring exclusion tests) |
| **P-05** | **Distinguishing business declines from technical failures** | HTTP `402 Payment Required` is a valid business outcome, not an outage; naive `4xx/5xx` error buckets or separate error counters conflate or duplicate it. | Preserve exact HTTP `code` on `http_requests_total` and `declined` vs `timeout`/`upstream_error`/`transport_error` on `dependency_requests_total` (`ADR-008`, `ADR-009`). | `EV-002`, `EV-003` |
| **P-06** | **Caller cancellation counted as HTTP `200`** | When `Order Service` aborts cleanly on caller disconnect without writing an HTTP response (`ADR-010`), `promhttp.InstrumentHandlerCounter` defaults unset status to `"200"`. | Custom response tracker detects unacknowledged caller cancellation (`context.Canceled` before response commit) and records synthetic telemetry `code="499"` without sending an artificial response (`ADR-010`). Only post-commit vs pre-commit cancellations are distinguished; `499` is telemetry-only. | `workloads/order-service/internal/server/server_test.go` |
| **P-07** | **Panicking handlers omitted from metrics** | `promhttp` wrappers execute metric increment/observe after `next.ServeHTTP` returns; panics bypass recording, dropping errors and skewing in-flight/latency accounting. | `defer`-based observation wrapper records `http_requests_total` (`code="500"` if uncommitted, else committed code), `http_request_duration_seconds`, and `http_request_panics_total`, then re-panics (`ADR-010`). | Both workload `server_test.go` panic tests |
| **P-08** | **Double-counting HTTP `500` + panic & `Flush` commitment bugs** | Adding `http_requests_total{code=~"5.."}` + `http_request_panics_total{committed="true"}` double-counted requests that committed `500` then panicked; additionally `responseTracker` needed `Flush()` / `FlushError()` / `1xx` / implicit `200` handling. | Added `code` label to `http_request_panics_total` so PromQL queries sum `http_requests_total{code=~"5.."}` + `http_request_panics_total{code!~"5.."}`; fixed `responseTracker` `Flush`/`FlushError` commitment tracking and `Unwrap()`. | Phase 4 tests for `500` + panic & `200`/`201` + panic; `ADR-010` |
| **P-09** | **Counter resets on process restart** | Observed in Exp 004 (`EV-003`): restarting `payment-service` resets monotonic Prometheus counters to `0`, making raw `increase()` or absolute counter comparisons misleading. | Documented PromQL `rate(...[1m])` contract (which compensates for counter resets across >= 2 scrapes) and explicitly caveat single-scrape gaps ([deploy/README.md](deploy/README.md), `ADR-011`). | `EV-003`, [deploy/README.md](deploy/README.md) |
| **P-10** | **Early Go review defects (`HEAD`, `go vet`, test deadlock, strict JSON)** | Discovered across assignments 002, 005, 008: missing `HEAD` parity (`services/api`); `go vet` multi-value unpack issue in `payment-service/handlers.go`; 64-bit IDs -> 128-bit IDs; duplicate `X-Request-ID` acceptance; `order-service` test cleanup deadlock (`defer ts.Close()` running before `release` channel close); missing `DisallowUnknownFields`/`CheckRedirect` guards. | Fixed `HEAD` routing & `statusRecorder.Unwrap()`; upgraded IDs to 16 random bytes (`128` bits); rejected duplicate `X-Request-ID`; fixed LIFO cleanup order + channel sync; enforced `DisallowUnknownFields`, trailing-token check, 64 KiB+1 upstream size cap, and `CheckRedirect` rejection. | `EV-004` (`go vet` + `-race` pass across all modules) |
| **P-11** | **Histogram bucket quantile inflation (`2.95s` p95 at `2s` timeout) & `[1m]` reset/lag limits** | Coarse `(2.0, 3.0]` bucket inflated `2.001s` timeouts to `2.950s` (`+47.4%`) via linear interpolation; `[1m]` `rate()` lagged `55–60s` behind actual recovery (`19:07:15Z -> 19:08:10Z`), and `resets(...[1m])` missed resets across the `110s` scrape gap (`resets(...[5m]) = 1`). | Implemented `ADR-012` (`19` finite buckets `0.001`..`10s`) verified synthetically (`2.094875s` vs `2.94875s`) and live in Exp 006 (`2.095s` p95, `-89.03%` discrepancy reduction); `[5m]` reset queries documented for gaps `>60s`. | `EV-006`, `EV-007`, `EV-008`, `ADR-012`, [evidence/experiment-006/](evidence/experiment-006/README.md) |

### Outstanding Limitations (Unresolved / Deferred by Design)

1. **No Persistent Idempotency or Payment Reconciliation:** Timed-out `POST /orders` requests return `504` (`payment_outcome_unknown`); downstream payment state cannot yet be reconciled because persistence is deferred (`TASKS.md`).
2. **Ephemeral In-Process Counters:** Process restarts reset metrics to `0` (`EV-003`), causing brief blind spots in `rate()` until 2 post-restart scrapes (`>= 10s` at `5s` interval) arrive.
3. **Uninstrumented Control Plane:** `services/api` does not yet expose `/metrics` and is intentionally excluded from `deploy/prometheus/prometheus.yml` (`ADR-011`).
4. **No Automated Anomaly Detection or Fault Injection Proxy Yet:** Detection engine, Toxiproxy, and AI RCA agents belong to upcoming milestones ([TASKS.md](TASKS.md)).

---

## 5. Resume Claim Registry

> [!CAUTION]
> Only claims marked **Resume-Ready (`YES`)** may appear on a resume or portfolio, and **must include the stated qualifications**. Never inflate local simulated experiments into production or autonomous recovery claims.

| Claim ID | Candidate Resume Bullet | Supporting IDs | Source Files | Status | Resume-Ready? | Required Qualifications / Limits |
|---|---|---|---|---|---|---|
| `RC-001` | Reduced Go microservice Docker image footprint by ~98% (`1.44 GB` to `22.7 MB` disk size; `26.3 MB` after adding Prometheus client) using multi-stage builds, stripped static binaries, and non-root Alpine containers. | `EV-001` | `workloads/*/Dockerfile`, `services/api/Dockerfile` | `MEASURED` / `DERIVED` | **YES** | Reflects local `docker images` disk size comparison on WSL2 (`v1` vs `v2`), not compressed registry transfer size. |
| `RC-002` | Built two decoupled Go HTTP microservices (`Order` and `Payment`) communicating over context-aware JSON/HTTP with strict 64 KiB payload caps, 128-bit `X-Request-ID` correlation, graceful shutdown, and fail-closed timeout handling (`payment_outcome_unknown` without blind retries). | `EV-003`, `EV-004` | `workloads/payment-service/`, `workloads/order-service/` | `MEASURED` | **YES** | Simulated in-memory workload (no persistent database or distributed transaction reconciliation yet). |
| `RC-003` | Implemented cardinality-bounded Prometheus HTTP and outbound dependency instrumentation with per-server registries, synthetic `499` caller-cancellation classification, and `defer`-based panic accounting that avoids double-counting HTTP `5xx` responses. | `EV-002`, `EV-003`, `EV-004`, `EV-005`, `EV-006`, `EV-008`, `EV-010`, `EV-011`, `EV-013`, `EV-014`–`EV-021` | `workloads/*/internal/metrics/`, `services/api/internal/{prometheus,telemetry,detection,monitoring}/`, `deploy/prometheus/`, `scripts/` | `MEASURED` | **YES** | Verified via `-race` tests and live Toxiproxy fault experiments (`latency`, `timeout`, `disconnect`). Do **not** claim persistent incident deduplication, autonomous remediation/`MTTR`, or statistical `MTTD`. |
| `RC-004` | Built an autonomous anomaly-detection and policy-gated AI incident-remediation platform cutting MTTR across microservices. | — | — | `PENDING` | **NO** | **Do not claim.** Incident engine, Toxiproxy chaos pipeline, AI RCA agents, and recovery policy gate are unimplemented. |
| `RC-005` | Scaled distributed payment processing to high-QPS production workloads with sub-millisecond p99 guarantees. | `EV-002` | — | `PENDING` / `TARGET` | **NO** | **Do not claim.** Exp 003 was a 100-request local simulation; no high-concurrency load benchmark exists yet. |

---

## 6. Technical Interview Knowledge Base

### Component A: Control-Plane API Foundation (`services/api`)
- **Problem Solved:** Provides the future entry point for incident ingestion, workload tracking, and policy-gated recovery orchestration with production-safe HTTP lifecycle hygiene.
- **Internal Mechanics:** Standard-library `net/http` `ServeMux` with explicit `/healthz`, `/readyz`, `/`, method validation (`GET`/`HEAD` -> `405` JSON otherwise, unknown -> `404` JSON), `statusRecorder` middleware (preserving `http.Flusher`/status capture and structured `log/slog` access logs), atomic readiness flag, and signal-triggered `http.Server.Shutdown(ctx)`.
- **Why Chosen & Alternatives Considered:** Chose Go stdlib over Gin/Echo/Fiber to eliminate framework magic and third-party churn in a small control-plane MVP.
- **Failure Modes & Scalability Limits:** In-memory only (no DB persistence yet); `/readyz` checks process lifecycle state rather than external dependencies; uninstrumented for Prometheus until Milestone 3.
- **Testing & Evidence:** Deterministic `httptest` + lifecycle tests under `go test -race -count=1 ./...` (`EV-004`).
- **Production Changes:** Add PostgreSQL readiness/migrations, authentication/RBAC, OpenTelemetry/Prometheus metrics, and rate limiting.
- **Interview Q&A:** *Why separate `/healthz` from `/readyz`?* Liveness answers "should the orchestrator restart this process?" (stays `200` while alive); readiness flips to `503` immediately on `SIGTERM` so load balancers stop routing new traffic before in-flight requests drain.

### Component B: Simulated Distributed Workload & `PaymentClient` (`workloads/payment-service`, `workloads/order-service`)
- **Problem Solved:** Gives ChaosPilot a realistic two-hop HTTP failure domain where latency, upstream rejections, connection resets, and caller disconnects can be observed and later injected via chaos experiments.
- **Internal Mechanics:** `Order Service` validates JSON (`DisallowUnknownFields`, single object check, 64 KiB cap), generates a 16-byte `crypto/rand` `order_id` and `X-Request-ID`, and calls `PaymentClient.ProcessPayment` using a bounded `context.WithTimeout` (`2s` default) over a tuned `http.Transport`. Upstream responses are bounded at `64 KiB + 1` bytes and cross-checked (`order_id`, `amount_cents`, `currency`, `payment_id`, valid status) before returning `201`, `402`, `502`, or `504`.
- **Why Chosen & Alternatives Considered:** Chose synchronous HTTP/JSON without automatic retries (`ADR-005` / Assignment 007) because retrying non-idempotent payment mutations on timeout risks duplicate charges (`payment_outcome_unknown` fails closed to `504`).
- **Failure Modes & Scalability Limits:** Without an idempotency key store and reconciliation worker, timed-out requests leave upstream state unknown; caller disconnects stop processing cleanly without writing HTTP responses.
- **Testing & Evidence:** Synchronized `httptest` servers with channels/barriers testing timeouts, caller cancellations, oversized payloads, invalid JSON, and race safety (`EV-004`, `EV-003`).
- **Production Changes:** Durable idempotency keys in PostgreSQL, outbox/reconciliation polling, mTLS, and circuit breaking with explicit budget rules.
- **Interview Q&A:** *Why return `504` (`payment_outcome_unknown`) instead of `402` or retrying on timeout?* A client timeout only means the response did not arrive before the deadline—`Payment Service` may have already committed or declined the charge. Without idempotency keys, retrying risks double billing and claiming failure misleads callers.

### Component C: Prometheus Instrumentation & Telemetry Correctness (`internal/metrics`, `ADR-008`–`ADR-010`)
- **Problem Solved:** Emits accurate, low-cardinality RED-style metrics across both services despite real-world HTTP edge cases (monitoring polls, caller disconnects, handler panics).
- **Internal Mechanics:** Per-server `prometheus.NewRegistry()`. Inbound business routes wrap a `responseTracker` implementing `http.ResponseWriter`, `Unwrap()`, `Flush()`, and `FlushError()` to record the first committed status, plus a `defer` observer classifying uncommitted caller disconnects as `499` and panics via `http_request_panics_total{method,route,code,committed}` before re-panicking. Outbound calls wrap `PaymentClient` at the logical operation boundary to capture all 7 bounded outcomes (`success`, `declined`, `timeout`, `transport_error`, `upstream_error`, `invalid_response`, `canceled`).
- **Why Chosen & Alternatives Considered:** Pure `promhttp.InstrumentHandler*` wrappers were supplemented/replaced at the `defer` boundary after discovering they emit `code="200"` on unacknowledged disconnects and drop panicking requests (`ADR-010`). Keeping `code` on `http_request_panics_total` cleanly solved `500`+panic double-counting without inventing complex per-request flags.
- **Failure Modes & Scalability Limits:** Bounded histogram buckets (`0.005`..`10s`) induce quantile interpolation error; process restarts reset counters (`EV-003`).
- **Testing & Evidence:** Unit tests covering pre/post-commit panics, `500`+panic, pre/post-commit cancellation, monitoring exclusion, and concurrency (`EV-004`, `EV-002`, `EV-003`).
- **Production Changes:** Add Go runtime/process collectors selectively, SLO burn-rate recording rules, and OpenTelemetry trace exemplar links.
- **Interview Q&A:** *How do you compute technical failure rate without double-counting a handler that commits HTTP `500` and then panics?* Sum `http_requests_total{code=~"5.."}` with `http_request_panics_total{code!~"5.."}`: if the handler already committed `500`, it is counted in `http_requests_total{code="500"}` and excluded from the `code!~"5.."` panic term; if it committed `200`/`201` (or panicked before committing, classified `500` on `http_requests_total`), each failed request is counted once.

### Component D: Containerization & Local Prometheus Stack (`deploy/`)
- **Problem Solved:** Provides reproducible, isolated single-host deployment and `5s`-resolution metric collection without premature Kubernetes or Grafana complexity (`ADR-004`, `ADR-011`).
- **Internal Mechanics:** Multi-stage Alpine Dockerfiles (`65534:65534`), Compose project `chaospilot`, Prometheus `prom/prometheus:v3.17.0` bound to `127.0.0.1:9090`, read-only `prometheus.yml`, named volume `prometheus-data`, `7d`/`1GB` retention, and `depends_on` omitted for workload health so monitoring survives target crashes.
- **Testing & Evidence:** `docker compose config -q`, `promtool check config`, and live `/api/v1/targets` + PromQL validation (`EV-005`).
- **Production Changes:** Remote-write/HA Prometheus pairs, TLS/auth on metrics endpoints, alert routing, and external secret management.

---

## 7. Future Benchmark Registry

No figures below are populated yet because the corresponding infrastructure (load generation, Toxiproxy, anomaly engine, policy gate, Python AI agents) is deferred to upcoming milestones ([TASKS.md](TASKS.md)).

| Benchmark ID | Metric / Evaluation Area | Target Milestone | Status | Notes / Acceptance Gate |
|---|---|---|---|---|
| `BM-001` | Sustained Request Throughput (req/s) | Milestone 2/3 Load Baseline | `PENDING` | To be measured via reproducible HTTP load generator against Compose stack. |
| `BM-002` | Latency Percentiles (`p50`, `p95`, `p99`) | Milestone 2/3 Load Baseline | `PENDING` | Requires histogram bucket calibration verification vs client-side measurements. |
| `BM-003` | Container Resource Utilization (CPU / RSS Memory) | Milestone 2/3 Load Baseline | `PENDING` | Measured via `docker stats` / cgroup telemetry under steady & fault load. |
| `BM-004` | Concurrent Workload Capacity (max sustainable RPS before SLO breach) | Milestone 2/3 Load Baseline | `PENDING` | Target: bounded error/latency SLO under stepped concurrency. |
| `BM-005` | Fault Detection Latency & MTTD | Milestone 3 (Detection Engine) | `PENDING` | `TARGET` to be set per ADR once `5s` scrape vs detection window is finalized ([TESTING.md](TESTING.md)). |
| `BM-006` | Mean Time to Investigate (`MTTI`) | Milestone 4 (AI Investigation) | `PENDING` | End-to-end bounded agent execution duration on incident fixtures. |
| `BM-007` | Mean Time to Recover (`MTTR`) | Milestone 5 (Closed-Loop Recovery) | `PENDING` | Triggered only after autonomous recovery is implemented and verified. |
| `BM-008` | Root Cause Identification Accuracy | Milestone 4 (AI Replay Evals) | `PENDING` | Evaluated offline against saved deterministic fault fixtures ([AGENTS.md](AGENTS.md) §5). |
| `BM-009` | False-Positive & False-Negative Detection Rates | Milestone 3 (Detection Engine) | `PENDING` | Measured across baseline healthy runs + injected Toxiproxy faults. |
| `BM-010` | Incident Deduplication Effectiveness | Milestone 3 (Incident State Machine) | `PENDING` | Verify sustained faults map to single active incident rather than alert storms. |
| `BM-011` | Autonomous Recovery Success Rate | Milestone 5 (Closed-Loop Recovery) | `PENDING` | `TARGET`: post-recovery SLO verification passes across allowed fault scenarios. |
| `BM-012` | Policy Enforcement Correctness & Prohibited Remediation Rejection Rate | Milestone 5 (Policy Gate) | `PENDING` | `TARGET`: `100%` fail-closed rejection on disallowed/unsafe/cooldown-violating actions (`ADR-003`). |
| `BM-013` | AI Token Consumption & Investigation Cost | Milestone 4 (AI Investigation) | `PENDING` | Per-incident prompt/completion tokens & bounded tool-call step counts. |
| `BM-014` | Post-Recovery SLO Verification | Milestone 5 (Closed-Loop Recovery) | `PENDING` | Automated post-action PromQL health window verification. |

---

## 8. Evidence Preservation Index

Raw, reproducible verification artifacts are stored under `evidence/` organized by experiment or verification phase (zero secrets, credentials, `.env` files, or fabricated historical outputs):

- [evidence/phase4-prometheus/](evidence/phase4-prometheus/README.md) — Current Phase 4 verification outputs:
  - [environment.txt](evidence/phase4-prometheus/environment.txt)
  - [go-test-api.txt](evidence/phase4-prometheus/go-test-api.txt)
  - [go-test-payment-service.txt](evidence/phase4-prometheus/go-test-payment-service.txt)
  - [go-test-order-service.txt](evidence/phase4-prometheus/go-test-order-service.txt)
  - [docker-images.txt](evidence/phase4-prometheus/docker-images.txt)
  - [promtool-check.txt](evidence/phase4-prometheus/promtool-check.txt)
  - [prometheus-targets.json](evidence/phase4-prometheus/prometheus-targets.json)
  - [promql-up.json](evidence/phase4-prometheus/promql-up.json)
- [evidence/experiment-005/](evidence/experiment-005/README.md) — Experiment 005 historical `/api/v1/query_range` outage/recovery telemetry exports (`2026-12-17T18:53:00Z`–`19:10:00Z`):
  - [environment.json](evidence/experiment-005/environment.json)
  - [query_definitions.json](evidence/experiment-005/query_definitions.json)
  - [summary.json](evidence/experiment-005/summary.json)
  - `evidence/experiment-005/queries/*.json` (19 exported PromQL range datasets)
- [evidence/experiment-006/](evidence/experiment-006/README.md) — Experiment 006 live `19`-bucket histogram verification exports (`2026-12-18T17:24:00Z`–`17:31:00Z`).
- [evidence/phase5-toxiproxy-integration/](evidence/phase5-toxiproxy-integration/README.md) — Phase 5.1 live healthy-path Toxiproxy verification artifacts.
- [evidence/experiment-007/](evidence/experiment-007/README.md) — Experiment 007 controlled `1000 ms` downstream latency injection exports.
- [evidence/experiment-008/](evidence/experiment-008/README.md) — Experiment 008 controlled `3000 ms` downstream delay / `2000 ms` timeout exports (`2` episodes + recovery + live `499`/`canceled`).
- [evidence/experiment-009/](evidence/experiment-009/README.md) — Experiment 009 live scripted `disconnect` (`502` / `transport_error`) and recovery exports.
- [evidence/phase6-prometheus-client/](evidence/phase6-prometheus-client/README.md) — Phase 6.1 developer-executed live `TestLivePrometheusQueries` output.
- [evidence/phase6-telemetry-collector/](evidence/phase6-telemetry-collector/README.md) — Phase 6.2 transcribed developer live `TestLiveTelemetrySnapshot` observations (active & idle).
- [evidence/experiment-010/](evidence/experiment-010/README.md) — Experiment 010 live automatic latency anomaly detection & clearance (`2026-12-20T17:08:00Z`–`17:16:00Z`, full `chaospilot-api.log`, `10` PromQL range exports, `summary.json`, proxy/target snapshots).
- [evidence/experiment-011/](evidence/experiment-011/README.md) — Experiment 011 live multi-rule automatic detection & clearance (`2026-12-20T17:23:30Z`–`17:32:00Z`, full `chaospilot-api.log`, raw `traffic.log` [`513` requests], `10` PromQL range exports, `summary.json`, proxy/target snapshots).
- [evidence/experiment-012/](evidence/experiment-012/README.md) — Experiment 012 live disconnect detection, deadband hold & `--enable-proxy` verification (`2026-12-20T17:40:00Z`–`17:44:50Z`, full `chaospilot-api.log`, raw `traffic.log` [`473` requests, no summary footer], `10` PromQL range exports, `summary.json`, proxy/target snapshots).
- [evidence/phase7-postgresql/](evidence/phase7-postgresql/README.md) — Phase 7.2 live PostgreSQL `17.12` verification (`container-status.txt`, `schema-main.txt`, `roles-and-databases.txt`, `row-counts.txt`, `migrate-status.txt`, `migrate-idempotent-rerun.txt`, `verify-isolated-output.txt`, rollback/checksum/concurrency test outputs).
- [evidence/phase7-postgresql-repository/](evidence/phase7-postgresql-repository/README.md) — Phase 7.3 post-review Go unit/`-race`, least-privilege `--audit`, and live isolated `TestLivePostgresIncidentRepositorySuite` outputs (mode-`0600` `--env-file`, special-char password, zero credentials logged).
- [evidence/phase7-coordinator/](evidence/phase7-coordinator/README.md) — Phase 7.4.1 post-review Go unit/`-race` and live isolated `TestLivePostgresCoordinatorIntegration` outputs (distinct from reconstructed Exp 011 unit fixture).
- [evidence/phase7-monitoring-persistence/](evidence/phase7-monitoring-persistence/README.md) — Phase 7.4.2 post-implementation Go unit/`-race` regression output (noting raw stdout of the earlier ephemeral `chaospilot_it_phase742` run was not originally archived).
