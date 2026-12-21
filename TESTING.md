# TESTING.md — Testing Philosophy, Strategy & Verification Criteria

ChaosPilot is a reliability engineering platform: if its detectors flap, its state machine corrupts incident history, or its policy gate fails open, the platform itself becomes an outage multiplier. Testing is therefore treated as a first-class design requirement from Milestone 1 onward.

---

## 1. Core Testing Principles

1. **Evidence over assumption:** No change is considered complete until the relevant tests and checks pass *after* the final edit and their actual output is observed.
2. **Test deterministic logic exhaustively; bound and evaluate probabilistic logic:**
   * Go control-plane logic (anomaly detection, deduplication, incident transitions, policy enforcement) must be 100% deterministic and verified with table-driven unit tests.
   * Python AI agent logic must separate deterministic plumbing (tool adapters, schema validation, budget enforcement, graph routing) from LLM inference, testing plumbing deterministically and evaluating reasoning via offline incident replay fixtures.
3. **Fail closed on safety boundaries:** Every policy rule must have negative tests proving unsafe, unknown, low-confidence, or cooldown-violating proposals are rejected.
4. **Reproduce real failure modes:** MVP validation is incomplete until real fault-injection tests via Toxiproxy exercise the full loop in Docker Compose.

---

## 2. Verification Hierarchy

Prefer stronger, closer-to-reality checks as changes move from local logic to cross-service behavior:

1. **Static Checks & Linters:** `gofmt`, `go vet`, Python type checks / linter (`ruff` / `mypy` when adopted).
2. **Unit Tests (Fast, Offline):**
   * Go `go test ./...` for anomaly rules, state machines, policy engine, and HTTP handlers.
   * Python `pytest` for diagnostic tool wrappers, prompt/output schema validators, and graph state routing using mocked tool responses.
3. **Contract & Schema Tests:** Validate Go producers/consumers and Python Pydantic models against shared schemas in `contracts/`.
4. **Integration Tests (Real Dependencies):** Run against containerized PostgreSQL and sample workload containers via Docker Compose (no mocked SQL drivers for repository/migration tests).
5. **Offline Agent Replay Evals:** Replay recorded incident snapshots (metrics + logs from real Toxiproxy fault runs) through the Python agent to verify RCA accuracy, evidence citation, and schema compliance without drifting silently across prompt/model changes.
6. **End-to-End Closed-Loop Chaos Tests:** Inject controlled faults into `workloads/` via Toxiproxy and assert the full Observe → Detect → Incident → Investigate → Policy Gate → Recover → Verify cycle.

---

## 3. Layer-by-Layer Testing Strategy

### 3.1 Sample Workload (`workloads/`)
* Unit tests for request handling, fault-toggle behavior (if any), and metric emission.
* Health/readiness contract checks (`/healthz`, `/readyz`, `/metrics`).
* Outbound dependency client tests using `httptest` servers, controlled `http.RoundTripper` transports, and context cancellation to verify bounded outcome classification, histogram observation counts, in-flight gauge cleanup, and registry isolation.

### 3.2 Go Control Plane (`services/`)
* **Anomaly Detector:** Table-driven tests covering baseline traffic (no false positives), single-spike hysteresis (no flapping), sustained error/latency breaches, and recovery/clearing edges.
* **Incident Manager:** State-machine transition matrix tests (valid transitions succeed, invalid transitions return explicit errors), deduplication tests (repeated anomalies attach to existing open incident instead of opening duplicates), and PostgreSQL migration/query integration tests.
* **Policy Engine (Critical):**
  * Allowlisted action + valid target + met confidence + clear cooldown → **ALLOW**.
  * Disallowed action type (e.g., arbitrary shell or unlisted action) → **DENY**.
  * Unknown target service → **DENY**.
  * Active cooldown window or exceeded max actions per window → **DENY**.
  * Below-threshold confidence or missing evidence → **DENY / ESCALATE**.
  * `dry-run` mode → evaluates policy and logs `WOULD_EXECUTE`, performs zero mutations.

### 3.3 Python Investigation Agents (`agents/`)
* **Tool Adapters:** Unit tests with mocked HTTP responses (including 500s, timeouts, malformed JSON, empty logs) to verify graceful degradation.
* **Output & Budget Guards:** Tests verifying malformed LLM outputs are rejected by schema validation and infinite tool loops terminate at the configured step/token/time budget.
* **Replay Evaluations:** Versioned JSON fixtures of real incident evidence asserting expected `affected_component` and valid `recommended_action` classification.

---

## 4. Reliability & Recovery Metrics

Every closed-loop chaos test and incident run should measure and record:

| Metric | Definition | Why It Matters |
| :--- | :--- | :--- |
| **TTD (Time to Detect)** | `incident.opened_at - fault_injected_at` | Measures detector responsiveness vs. hysteresis noise filtering. |
| **TTI (Time to Investigate)** | `rca_completed_at - investigation_started_at` | Measures AI diagnostic latency and tool-call efficiency. |
| **TTR / MTTR (Time to Recover)** | `incident.resolved_at - fault_injected_at` | Measures end-to-end autonomous recovery effectiveness. |
| **False Positive Rate** | Incidents opened during healthy baseline runs | Ensures detector thresholds don't cause alert fatigue. |
| **Policy Rejection Accuracy** | Rate of unsafe/disallowed proposals caught by Go policy gate | Verifies deterministic safety boundary holds under bad AI suggestions. |
| **Post-Recovery Stability** | Absence of re-triggered incident within cooldown/verification window | Confirms mitigation actually fixed symptoms rather than masking them briefly. |

---

## 5. Rules for Running & Reporting Tests

* Run targeted unit tests during development and full affected suites before marking any task complete.
* Never report "tests passed" without running them after the final edit and citing the exact command and observed pass/fail/skip counts.
* If integration or Docker-based chaos tests cannot run (e.g., Docker daemon offline), explicitly mark them as **not executed** rather than inferring success from unit tests.

---

## 6. Recorded Live Verification Observations

The following live Docker Compose verification results were recorded from prior manual runs against `deploy/compose.yaml`:

* **Experiment 003 — Payment Service (Live Compose Run):**
  * *Observed results:* 100 `/payments` requests recorded (80 HTTP `200`, 15 HTTP `402`, 5 HTTP `400`), 100 `http_request_duration_seconds` histogram observations, and `0` remaining `http_requests_in_flight`.
* **Experiment 004 — Dependency Failure and Recovery (Live Compose Run):**
  * *Observed results:* 50 inbound `/orders` requests (30 HTTP `201`, 5 HTTP `400`, 5 HTTP `402`, 10 HTTP `504`), 45 outbound `create_payment` dependency operations (30 `success`, 5 `declined`, 10 `timeout`), `0` remaining inbound/outbound in-flight requests, and all 10 post-recovery requests succeeded.
  * *Observed aggregate latencies:* `20.062917591s` total order duration and `20.050921198s` total dependency duration; Payment Service counters reset after its process restarted.
* **Phase 4 — Prometheus Deployment & Live Scrape Verification (`prom/prometheus:v3.17.0`):**
  * *Validated configs:* `docker compose -f deploy/compose.yaml config -q` passed; `promtool check config /etc/prometheus/prometheus.yml` passed (`SUCCESS`).
  * *Observed live Compose state:* `chaospilot-prometheus-1` reached `/-/ready`, both targets (`order-service:8081` and `payment-service:8082`) reported `health="up"` (`up == 1`), and all 12 PromQL queries in [deploy/README.md](deploy/README.md) evaluated cleanly against live scraped samples (including `0.5` business decline rate and `0` `5xx`/technical failure/timeout rates during mixed `201`/`402` traffic).
* **Experiment 005 — Historical Outage & Manual Recovery Range Analysis (`2026-12-17T18:53:00Z`–`19:10:00Z` UTC):**
  * *Recovered phases (`UTC`):* Healthy Burst 1 (`18:53:35Z`–`18:55:00Z`, `+169` orders), idle gap (`18:55:05Z`–`19:01:50Z`), Healthy Main Run (`19:01:55Z`–`19:05:30Z`, `+424` orders; steady `[1m]` mean `1.9339 req/s`, `1.139 ms` avg, `0%` `5xx`), `payment-service` outage (`21` down scrapes `19:05:30Z`–`19:07:10Z`; steady `[1m]` `19:06:30Z`–`19:07:15Z`: `0.3995 req/s` [`-79.34%`], `100%` `504`/`timeout`, `2.0011 s` avg, `2.950 s` interpolated p95 inside `(2.0, 3.0]`), and manual recovery at `19:07:15Z` (`payment-service` reset `816 -> 3` in `[5m]`; `[1m]` error rate cleared by `19:08:10Z`; recovered mean `1.9315 req/s`, `1.093 ms` avg, `+229` orders).
  * *Workload limitation:* Closed-loop single-concurrency generator (`in_flight == 1` during outage) throttled throughput under `2s` timeouts (`~0.40 req/s`); not a capacity benchmark or autonomous recovery test. Archived in [evidence/experiment-005/](evidence/experiment-005/README.md).
* **Histogram Bucket Refinement & Experiment 006 (`ADR-012`, unit/race + live Compose verified):**
  * *Verified via synthetic tests:* Updated workload histogram buckets (`0.001`..`10s`) passed `gofmt`, `go vet`, `go test -count=1`, and `go test -race -count=1` in both workload modules (`2.094875 s` vs `2.94875 s` synthetic `40@2.001s + 1@1.2ms` interpolation).
  * *Verified live (`2026-12-18T17:24:00Z`–`17:31:00Z` UTC):* Rebuilt containers exposed `19` finite buckets (`+Inf`) on all `3` histograms; sustained outage `p95` dropped from `2.950 s` (Exp 005) to `2.095 s` (`-89.03%` p95-to-mean discrepancy reduction; actual `~2s` timeout latency unchanged). Archived in [evidence/experiment-006/](evidence/experiment-006/README.md).
* **Phase 5.1 — Toxiproxy Integration (`ghcr.io/shopify/toxiproxy:2.12.0`, live healthy-path verified):**
  * *Verified live (`2026-12-18T18:16:50Z`):* All 5 Compose containers running/healthy; `order-service` configured with `CHAOSPILOT_PAYMENT_BASE_URL=http://toxiproxy:8666`; `payment-service` proxy active (`[::]:8666 -> payment-service:8082`, `toxics: []`). Normal order (`2500` cents) returned `201 Created`, declined order (`2500000` cents) returned `402 Payment Required`, `X-Request-ID` correlated across both services, inbound/outbound counters incremented by `+1` each, and both Prometheus targets remained `up`. The `/toxiproxy-cli list` healthcheck verifies management API responsiveness, not end-to-end payment availability. Archived in [evidence/phase5-toxiproxy-integration/](evidence/phase5-toxiproxy-integration/README.md).
* **Experiment 007 — Controlled `1000 ms` Downstream Latency Injection (`2026-12-18T18:17:45Z`–`18:23:00Z` UTC):**
  * *Verified live:* Injecting `latency-1000ms` (`downstream`, `toxicity=1.0`) increased Order Service `avg` latency from `2.181 ms` (`n=2` baseline Prometheus samples) to `1.002642 s` (`459.7x` derived amplification; `1.475 s` histogram-interpolated p95 in `(1.0, 1.5]`, not an exact request percentile; Prometheus samples are rolling `[1m]` evaluations, not independent request samples) while `payment-service` remained reachable (`up == 1`) with `avg = 0.185 ms` (`+1.002457 s` delta) and `0.0%` `5xx`/timeouts (`1000 ms < 2s` timeout). Recovery was manually initiated by removing the toxic. Archived in [evidence/experiment-007/](evidence/experiment-007/README.md).
* **Experiment 008 — Controlled `3000 ms` Downstream Delay / `2000 ms` Timeout (`2026-12-18T18:38:00Z`–`18:50:00Z` UTC):**
  * *Time-window reconciliation:* `18:27:35Z`–`18:31:10Z` UTC was healthy warm-up (`0` `504`s); actual fault episodes occurred at `18:39:05Z`–`18:43:00Z` (Ep1) and `18:46:45Z`–`18:48:15Z` (Ep2), with steady manual recovery `18:44:05Z`–`18:46:15Z` (exact recovery latency unmeasured).
  * *Verified live:* During Ep1 (`n=35` rolling `[1m]` samples, not independent requests) and Ep2 (`n=12`), both targets remained `up == 1` (scrape availability does not establish business health) while Order returned `100.0%` HTTP `504` / `outcome="timeout"` (`avg ≈ 2.0016–2.0019 s`, interpolated `p95 = 2.095 s`, closed-loop single-concurrency throughput `-79.40%` / `-81.04%`, not max capacity). Aggregate `payment-service` HTTP `200` counters (`~0.149–0.160 ms` avg; `+554` total `200`s vs `+425` `201`s / `+129` `504`s / `+1` live synthetic `499` at `18:48:15Z`) support ambiguous-outcome behavior without establishing per-request correlation; zero automatic retries were performed, and absence of duplicate payments has not been independently established. Archived in [evidence/experiment-008/](evidence/experiment-008/README.md).
* **Phase 5.4 — Repeatable Fault & Traffic Scripts (`scripts/test-scripts.sh`, mock-server verified):**
  * *Verified offline:* All `5` scripts passed `bash -n`, `--help` checks, `11` argument-validation failures (`rc=2`), read-only `fault-status.sh`, `latency`→`timeout` idempotent update, incompatible stacking rejection, unrelated toxic preservation, default-safe `fault-clear.sh` (never enabling a disabled proxy without `--enable-proxy`/`--only-enable`), `--only-enable` preserving toxics, `--only-toxics` preserving enabled state, post-mutation state verification, partial failure reporting (`DELETE` `500` while enable succeeds -> `rc=1`), API `500` propagation, mixed HTTP outcomes + unique `X-Request-ID`s, and `curl` transport error classification. (`shellcheck` not installed on host.)
* **Experiment 009 — Live Scripted Connection Interruption & Recovery (`2026-12-18T19:10:00Z`–`19:13:00Z` UTC):**
  * *Verified live (historical pre-safety-correction `fault-clear.sh` interface):* Executed via `scripts/fault-inject.sh disconnect`, `scripts/generate-traffic.sh`, and historical `scripts/fault-clear.sh` (which auto-enabled disabled proxies; revised interface now requires explicit `--enable-proxy`, verified offline above). Full run (`89.742s`): `164` orders (`64` `201` + `100` `502`, client `transport_errors=0`, `avg=3.65 ms`, `1.827 req/s`). Prometheus `[1m]` peak technical failure reached `98.92%` (`19:11:35Z`, Order `avg=1.78 ms`, `payment-service` received `0` requests during pure disconnect `19:10:40Z–19:11:30Z`), clearing to `0.0%` at `19:12:30Z`. Client saw `transport_errors=0` because `order-service` remained reachable and returned valid HTTP `502` responses while failing internally on `order-service -> toxiproxy:8666`. Archived in [evidence/experiment-009/](evidence/experiment-009/README.md).
* **Phase 6.1 — Prometheus Instant-Query Client (`services/api/internal/prometheus`, offline + live verified):**
  * *Verified offline:* Passed `gofmt`, `go vet`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` covering URL encoding, explicit timestamps, multi-sample labels, warnings/infos, empty vectors, valid zeros, preserved `NaN`/`+Inf`/`-Inf`, malformed/oversized/unsupported responses, negative timestamps, HTTP `4xx`/`5xx`, API errors, redirects blocked, transport/timeout/cancellation errors, and config validation (including embedded-credential rejection).
  * *Verified live (developer-executed):* `TestLivePrometheusQueries` passed against `http://127.0.0.1:9090` (`up{job="order-service"}=1`, `up{job="payment-service"}=1`, nonexistent metric returned `0` samples). Package runtime (`0.008s`) is not an individual query latency benchmark. Archived in [evidence/phase6-prometheus-client/](evidence/phase6-prometheus-client/README.md).
* **Phase 6.2 — Telemetry Collector (`services/api/internal/telemetry`, offline + live verified):**
  * *Verified offline:* Passed `gofmt`, `go vet`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` using deterministic fake `Querier` covering healthy snapshots, high-latency zero-error, timeout dependency outcome, duplicate/ambiguous labels, `NaN`/`+Inf`, invalid negative/ratio/availability domain values, partial/complete query failures, canceled context, shared `evalTime`, bounded concurrency, and PromQL contract assertions.
  * *Verified live (transcribed developer observations, `2026-12-20`):* `TestLiveTelemetrySnapshot` passed on both active (`16:24:25Z`: Order `1.588 req/s`, `0` `5xx`, `2.825 ms` p95; Payment `1.698 req/s`, `0` `5xx`, `0.95 ms` p95) and idle (`16:26:22Z`: `0` rate/count, `missing` `5xx` ratio, `non_finite` `NaN` p95) snapshots. Execution completeness (`complete`) is distinct from measurement validity; runtimes (`0.023s`/`0.012s`) are not performance benchmarks. Archived in [evidence/phase6-telemetry-collector/](evidence/phase6-telemetry-collector/README.md).
* **Phase 6.3 — Pure Detection Rule Evaluator (`services/api/internal/detection`, offline verified):**
  * *Verified offline:* Passed `gofmt`, `go vet`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` across table-driven boundary/safety cases (`availability`, `http_error_ratio_5xx`, `http_p95_latency`, minimum traffic `10`, missing/non-finite/invalid-domain/unit-mismatch, partial/unavailable snapshots, missing service, deterministic ordering), Phase 6.2 active/idle observations, and synthetic/evidence-derived fixtures for Experiments 007–009. Thresholds are provisional configurable defaults, not calibrated optimal values or MTTD benchmarks.
* **Phase 6.4 — Stateful Anomaly Detector (`services/api/internal/detection/stateful.go`, offline verified):**
  * *Verified offline:* Passed `gofmt`, `go vet`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` covering transient suppression, `3`-breach opening, duplicate-open prevention, `3`-recovery clearance, hysteresis deadbands (`0.3–0.5s`, `0.05–0.10`), unknown/insufficient-traffic preservation, duplicate/out-of-order rejection, `>15s` observation gap handling, independent availability, validation errors, second-fault re-open, concurrent `-race` access, and synthetic Exp 007–009 replay sequences. No live polling, durable deduplication, MTTD, or autonomous recovery claimed.
* **Phase 6.5 — Periodic Monitoring Loop & Freshness Validation (`services/api/internal/monitoring`, offline verified):**
  * *Verified offline:* Passed `gofmt`, `go vet`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` covering full `Collector`→`Evaluator`→`StatefulDetector` composition, raw `timestamp(...)` freshness validation, duplicate-source suppression, per-service independence, stale/future/outage active-anomaly preservation, non-overlapping cycle execution, graceful cancellation, structured transition logs, and unified config validation. Live Compose fault verification was subsequently executed in Experiment 010 below.
* **Experiment 010 — Live Automatic Latency Anomaly Detection (`2026-12-20T17:08:00Z`–`17:16:00Z` UTC, Phase 6.6.1):**
  * *Verified live:* Complete `chaospilot-api` log audit (`243` lines, `16` non-probe lines) confirmed **`1` `anomaly_opened`** (`17:11:11.802515294Z`, `order-service`, `http_p95_latency`, `observed=1.318 s`, `3` breaches) and **`1` `anomaly_cleared`** (`17:14:16.010513382Z`, `observed=0.00245 s`, `3` recoveries) with zero duplicates or unrelated anomalies; a pre-experiment `17:01:04Z–17:01:14Z` `unknown -> abnormal -> unknown` flip was suppressed by hysteresis. `498/498` HTTP `2xx` (`100%`, `0` `5xx`); `payment-service` remained flat (`p95 ≈ 0.95 ms`).
  * *Derived timings (`±1 s` precision on manual injection `17:10:49Z` and removal `17:13:09Z`):* Fault duration `~140.0 s`, single-run TTD `~22.803 s` (breach confirm `9.846 s`), manual-removal-to-clearance `~67.011 s` (rolling `[60s]` aging `57.160 s` + recovery confirm `9.850 s`). **Automatic anomaly clearance after manual fault removal is not autonomous remediation or `MTTR`**, and `n=1` does not establish statistical `MTTD`. Archived in [evidence/experiment-010/](evidence/experiment-010/README.md).
* **Experiment 011 — Live Multi-Rule Automatic Anomaly Detection (`2026-12-20T17:23:30Z`–`17:32:00Z` UTC, Phase 6.6.2):**
  * *Verified live (`3000 ms` downstream delay vs `2000 ms` timeout):* Container log audit (`423` lines; `>= 17:20:00Z`) confirmed **`2` `anomaly_opened`** (`http_p95_latency` `17:26:47.682Z` at `2.0695 s`; `http_error_ratio_5xx` `17:26:52.684Z` at `0.2299`) and **`2` `anomaly_cleared`** (both `17:29:02.157Z`, `0.00245 s` / `0`), with zero duplicates or unrelated anomalies. Raw `traffic.log` (`513` reqs: `472` `201` [`92.01%`], `41` contiguous `504` [`7.99%`], `0` generator transport errors) matched Prometheus counter deltas (`order-service` `+472`/`41`, `dependency` `+472`/`41`, `payment-service` `+513` `200`s at `p95 < 1 ms`).
  * *Derived timings (`±1 s` precision on manual injection `17:26:15Z` and removal `17:28:00Z`):* Fault duration `~105.0 s`, latency TTD `~32.682 s` (`10.001 s` confirm), error-rate TTD `~37.684 s` (`10.002 s` confirm, `+5.002 s` stagger), manual-removal-to-clearance `~62.157 s` for both rules (`52.154 s` window aging + `10.003 s` confirm). Independent rule firing motivates future Milestone 2 incident grouping; **not** autonomous remediation/`MTTR` or statistical `MTTD`. Archived in [evidence/experiment-011/](evidence/experiment-011/README.md).
* **Experiment 012 — Live Disconnect Detection & Phase 6 Checkpoint (`2026-12-20T17:40:00Z`–`17:44:50Z` UTC, Phase 6.6.3):**
  * *Verified live (proxy disabled `enabled=false`, restored via explicit `./scripts/fault-clear.sh --enable-proxy`):* Container log audit (`555` lines; `>= 17:35:00Z`) confirmed **`1` `anomaly_opened`** (`http_error_ratio_5xx`, `17:41:03.969Z`, `0.6253`, `3` breaches) and **`1` `anomaly_cleared`** (`17:43:43.355Z`, `0`, `3` recoveries) with zero latency anomalies or duplicates. Raw `traffic.log` (`473` lines, no summary footer: `267` `201` [`56.45%`], `206` contiguous `502` [`43.55%`, `avg=3.37 ms`], `0` generator transport errors) matched Prometheus deltas (`order-service` `+267`/`206`, `dependency` `+267`/`206` `transport_error`, `payment-service` `+267` `200` / frozen at `1033` during disconnect, `up=1`, `unknown`). Live `(0.05, 0.10]` hysteresis deadband hold observed at `17:43:28.478Z`.
  * *Derived timings (`±1 s` manual timestamps):* Fault duration `~112.0 s`, single-run TTD `~23.969 s` (`9.852 s` confirm), manual-restoration-to-clearance `~71.355 s` (`61.355 s` aging + deadband + `10.000 s` confirm). Detection foundation (`EV-014`–`EV-021`) is verified across latency, timeout, and disconnect signatures; Milestone 2 remains incomplete pending `contracts/`, PostgreSQL, and incident management. Archived in [evidence/experiment-012/](evidence/experiment-012/README.md).
* **Phase 7.1 — Versioned Incident Contracts & Deterministic Domain Model (`contracts/`, `services/api/internal/incident`, offline verified):**
  * *Verified offline:* Both v1.0 JSON Schemas passed JSON syntax checks (`json.load`; full JSON Schema validator not embedded); `services/api` passed `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, and `go test -race -count=1 ./...` covering unambiguous length-prefixed SHA-256 `event_id` mapping (using reconstructed Exp 010/011 fixtures), timezone normalization, episode separation, UTF-8 rune bounds, strict JSON decoding (`AnomalyEvent` and `Incident`), invalid inputs, exhaustive `7×7` transition matrix, `OPEN → RESOLVED` & `anomaly_cleared` rejections, `ESCALATED` semantics, and zero input mutation. No PostgreSQL, HTTP endpoints, or live integration tested yet.
* **Phase 7.2 — PostgreSQL Infrastructure & Versioned Migrations (`deploy/compose.yaml`, `deploy/postgres/`, live verified):**
  * *Verified statically & live (`PostgreSQL 17.12`, `postgres:17.12-alpine3.24`, healthy, internal `5432/tcp` only):* `0001` applied `2026-12-20 18:23:05.724874+00` (`0` rows left in domain tables on both `chaospilot` and `chaospilot_verify`); idempotent rerun printed `SKIP 0001`; all `9` negative assertions in `verify-isolated.sql` passed (`23514`/`23505`/`23503`) and rolled back; failed `0002` rolled back cleanly (`EXIT_CODE=3`); tampered `0001` checksum rejected (`EXIT_CODE=3`); `2` concurrent runners serialized cleanly via `pg_advisory_lock(72401001)` (`RC1=0`, `RC2=0`, `2` registry rows). Temp test DBs dropped; `chaospilot` & `chaospilot_verify` preserved. Archived in [evidence/phase7-postgresql/](evidence/phase7-postgresql/README.md).
* **Phase 7.3 — Least-Privilege App Role, `pgx/v5` Pool & Transactional Incident Repository (`services/api/internal/storage/postgres`, `deploy/postgres/provision-app-role.sh`, offline + isolated live verified):**
  * *Verified offline:* `go mod tidy`, `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...` (all `9` tested pkgs PASS), `go build ./cmd/api`, `bash -n provision-app-role.sh`.
  * *Verified live (throwaway `chaospilot_it_phase73` & `chaospilot_app_it73`, dropped after; `chaospilot` & `chaospilot_verify` untouched):* Role provisioning + password rotation (`PW1` rejected), `--audit` (`0` `PUBLIC` grants, `incident_events` append-only, `schema_migrations` denied), and `TestLivePostgresIncidentRepositorySuite` (`0.14s`) run via static test binary attached to `chaospilot_default` (no published port). Monitoring loop integration remains deferred to Phase 7.4.
* **Phase 7.4.1 — Deterministic Incident Coordinator & Correlation (`services/api/internal/coordinator`, offline + isolated live verified):**
  * *Verified offline & live (`chaospilot_it_phase741`, dropped after):* `gofmt`, `go vet`, all `10` Go pkgs PASS (unit + `-race`), including reconstructed Exp 011 replay (`1` `OPEN` incident, `2` episodes, `4` audit events), concurrent distinct-rule convergence, orphan/stale clear rejection, post-`RESOLVED` replay & conflict, `ESCALATED` blocking, bounded retry, context cancellation, `TestLivePostgresIncidentRepositorySuite` (`0.17s`), and `TestLivePostgresCoordinatorIntegration` (`0.07s`). Monitoring loop wiring remains deferred to Phase 7.4.2.
* **Phase 7.4.2 — Live Monitoring Integration & Startup Reconciliation (`services/api/internal/monitoring`, `cmd/api`, offline + isolated live verified):**
  * *Verified offline & live (`chaospilot_it_phase742`, dropped after):* `go mod tidy`, `gofmt`, `go vet`, all `10` Go pkgs PASS (unit + `-race`), `go build ./cmd/api`, and `TestLiveMonitoringPersistenceAndRestartReconciliation` (`0.06s`: multi-rule open → simulated restart reconcile → insufficient traffic hold → `3` fresh recoveries clear both episodes leaving incident `OPEN`, `4` audit events). Live main-stack persistence enablement remains manual pending `chaospilot_app` provisioning.
* **Experiment 013 — Live Persistent Incident Creation & Multi-Rule Correlation (`2026-12-20T19:09:30Z`–`19:16:40Z` UTC):**
  * *Verified live on main Compose stack (`chaospilot_app`, `3000 ms` downstream delay vs `2s` timeout):* **`1` incident** (`inc-ceecf6d702b7435874fe2769cdadbaa2`, `order-service`, `OPEN`, `version=4`), **`2` cleared episodes** (`http_p95_latency`, `http_error_ratio_5xx`), and **`4` immutable audit events** (`4/4` SHA-256 `event_id`s matched, all `replayed=false`, full ns timestamps preserved in JSONB). Raw `traffic.log` (`477` reqs: `427` `201` [`89.52%`], `50` `504` [`10.48%`], `0` gen transport errs) matched Prometheus deltas (`order-service` `+427`/`+50`, `payment-service` `+477` `200`).
  * *Derived timings (`±1 s` manual timestamps):* Fault `~129.0 s`, latency detect `~29.366 s`, error-rate detect `~39.366 s`, removal-to-clear `~59.929 s`; end-to-end confirm→log deltas `53.814 ms` (`created`), `30.637 ms` (`attached`), `24.400 ms` (`err cleared`), `31.491 ms` (`lat cleared`). Incident stays `OPEN` by design; live container-restart reconciliation remains unverified; **not** autonomous remediation/`MTTR` or exactly-once delivery. Archived in [evidence/experiment-013/](evidence/experiment-013/README.md).
* **Phase 7.5 — Read-Only Incident HTTP APIs (`services/api/internal/server/incidents.go`, `internal/storage/postgres/queries.go`, offline + live verified):**
  * *Verified offline & live (`PostgreSQL 17.12`, migration `0002` applied `06:52:56.660521+00`, SHA-256 `f07ba865...`, `19` indexes):* All `10` Go pkgs PASS (unit + `-race`), `go build`, `compose config -q`, `22` live HTTP captures against `inc-ceecf6d702b7435874fe2769cdadbaa2` (filters, `limit=1` anomaly/event pagination incl. equal-timestamp tie-break, `400`/`404`/`405` w/ `Allow: GET, HEAD`, SQLi `400`, `HEAD` parity, exact Exp 013 cross-check incl. ns timestamps, zero DB mutations), and isolated `TestLivePostgresPaginationQueries` (`0.09s`, temp DB/role dropped after). Historical records survived restart intact; **live active-anomaly restart reconciliation remains pending**. Archived in [evidence/phase7-incident-api/](evidence/phase7-incident-api/README.md).

*(Note: The `http_request_panics_total{code,committed}` panic regression cases and synthetic `code="499"` no-response caller cancellation paths are verified by deterministic Go unit and `-race` integration tests; they were not injected as live Compose faults.)*
