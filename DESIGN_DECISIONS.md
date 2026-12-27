# DESIGN_DECISIONS.md — Architecture Decision Records (ADRs)

This file captures the foundational architectural decisions for **ChaosPilot**, their rationale, alternatives considered, and the concrete conditions under which they should be revisited.

---

## ADR-001: Single Monorepo with Progressive Directory Creation

* **Status:** Accepted
* **Date:** 2026-12-08
* **Context:** ChaosPilot spans Go backend services, Python AI agents, a sample distributed workload, Docker Compose / observability configurations, and shared data contracts.
* **Decision:** Use a single Git monorepo (`services/`, `agents/`, `workloads/`, `deploy/`, `contracts/`, `pkg/`, `scripts/`, `docs/`), creating directories **only when actual files are placed in them**.
* **Alternatives Considered:**
  * *Separate repositories per service/agent:* Adds cross-repo versioning friction and slows down synchronized schema + end-to-end fault-injection changes during early development.
  * *Pre-scaffolding all empty directories upfront:* Violates simplicity and creates dead noise in the tree before real code exists.
* **Trade-offs & Consequences:** Requires clear directory boundaries and discipline (`AGENTS.md`) so Go and Python toolchains remain cleanly isolated inside their respective subtrees.
* **Revisit Trigger:** If independent release cadences or team ownership boundaries require separate deployment repositories post-MVP.

---

## ADR-002: Polyglot Split — Go Control Plane vs. Python AI Agents

* **Status:** Accepted
* **Date:** 2026-12-08
* **Context:** ChaosPilot combines deterministic distributed-systems engineering (telemetry scraping, anomaly detection, incident state machines, policy enforcement, container/workload actions) with LLM-driven root-cause investigation (LangGraph, prompt/eval tooling).
* **Decision:** Build the control plane, telemetry collector, incident manager, and policy/recovery engine in **Go** (`services/`), and build AI investigation workflows in **Python** (`agents/`), communicating over versioned HTTP/JSON contracts (`contracts/`).
* **Alternatives Considered:**
  * *All-Python stack:* Simpler single language, but weaker compile-time safety and higher runtime overhead for concurrent network collectors and deterministic control-plane services.
  * *All-Go stack:* Avoids cross-language serialization, but loses mature LangGraph and Python AI evaluation ecosystems.
* **Trade-offs & Consequences:** Introduces a formal HTTP/JSON contract boundary and dual build/test pipelines, which is healthy because it enforces strict separation between reasoning and execution.
* **Revisit Trigger:** Unlikely to change for core planes; individual sample workloads in `workloads/` may use Go or Python as needed to simulate realistic polyglot dependencies.

---

## ADR-003: Deterministic Policy Gate Separates AI Diagnosis from Recovery Execution

* **Status:** Accepted
* **Date:** 2026-12-08
* **Context:** Autonomous recovery systems carry high blast-radius risk: an LLM can misinterpret noisy logs, hallucinate a target service, or repeatedly trigger restarts that worsen an outage.
* **Decision:** Python AI agents are strictly **read-only** observers that emit structured RCA reports and candidate action proposals. Only the **Go Policy Gate & Recovery Executor** may evaluate safety rules (allowlists, cooldown windows, blast-radius limits, confidence thresholds, dry-run/approval modes) and execute bounded recovery actions.
* **Alternatives Considered:**
  * *Give the AI agent direct shell/Docker/Kubernetes tool access:* Faster to prototype, but unacceptable safety risk and impossible to verify deterministically.
* **Trade-offs & Consequences:** Every new recovery capability requires both an explicit action schema in `contracts/` and a corresponding deterministic Go policy + actuator implementation.
* **Revisit Trigger:** Never remove the deterministic policy gate; future iterations may add richer policy rules (e.g., OPA/Rego or time-of-day maintenance windows).

---

## ADR-004: Progressive Infrastructure — Start with Direct HTTP/JSON and PostgreSQL

* **Status:** Accepted
* **Date:** 2026-12-08
* **Context:** The long-term vision includes Kafka, Temporal, Kubernetes, Redis, and the full LGTM observability stack (OpenTelemetry, Prometheus, Loki, Tempo, Grafana). Installing and wiring all of them before any working slice exists would create massive operational drag.
* **Decision:** For the MVP (Milestones 1–4), use **Docker Compose**, **PostgreSQL**, **Prometheus metrics + structured JSON logs**, **direct HTTP/JSON** between Go and Python, and **Toxiproxy** for fault injection. Defer **Kafka, Temporal, Kubernetes, Redis, Loki, and Tempo** until concrete MVP limitations justify each addition.
* **Alternatives Considered:**
  * *Full infrastructure stack on day one:* High RAM/CPU overhead on local dev machines, brittle local startup, and long feedback loops before proving core incident detection and recovery logic.
* **Trade-offs & Consequences:** Go services must keep clean internal interfaces (e.g., event publisher, workflow coordinator, actuator interfaces) so swapping HTTP/DB polling for Kafka or Temporal later does not require rewriting domain logic.
* **Revisit Trigger:**
  * Add **Redis** when replicated control-plane instances need shared locks/cooldowns.
  * Add **Kafka** when multiple independent consumers or high-throughput replayable telemetry streams are required.
  * Add **Temporal** when recovery workflows require durable multi-step timers or long-running human-in-the-loop pauses.
  * Add **Kubernetes** when moving from local Docker Compose targets to cluster-level scheduling/pod actuators.

---

## ADR-005: Dedicated Sample Distributed Workload and Toxiproxy for Validation

* **Status:** Accepted
* **Date:** 2026-12-08
* **Context:** Autonomous detection, RCA, and recovery cannot be tested credibly against static mocks alone; real network timeouts, error cascades, and recovery side effects must be observed.
* **Decision:** Build a small, instrumented multi-service sample application (`workloads/`) paired with **Toxiproxy** inside Docker Compose (`deploy/`) as the first implementation milestone.
* **Alternatives Considered:**
  * *Wait to test against external third-party microservices:* External targets are harder to reproduce deterministically in CI and risk unintended side effects.
* **Trade-offs & Consequences:** Adds a small amount of sample application maintenance, which pays off directly as a repeatable chaos benchmark suite.
* **Revisit Trigger:** Once MVP closed-loop recovery is proven, additional failure modes or external workload adapters can be added alongside `workloads/`.

---

## ADR-006: Hybrid Windows + WSL2 Ubuntu Workflow (Relocate Clone Before Implementation)

* **Status:** Accepted
* **Date:** 2026-12-08
* **Context:** During Milestone 0 (repository inspection and documentation), the repo clone sits inside a Windows `OneDrive\Desktop` directory, Go is not yet installed on Windows, and Docker Desktop is installed on Windows. Building Go/Python/Docker Compose workloads inside a OneDrive-synced Windows path risks file-locking, slow cross-OS bind mounts, and tooling mismatches.
* **Decision:** Complete documentation setup in the current repository, then relocate the working Git clone into the **WSL2 Ubuntu native Linux filesystem** (with Go, Python, and Docker CLI integration inside WSL2) before starting Milestone 1 implementation.
* **Alternatives Considered:**
  * *Develop directly inside `OneDrive\Desktop` on Windows:* High risk of OneDrive syncing `.venv`, build caches, or container volumes and degrading WSL2/Docker I/O performance.
* **Trade-offs & Consequences:** Requires a one-time clean clone/relocation into WSL2 Ubuntu before Milestone 1; all scripts and configs written in this repo must remain OS-portable (LF line endings for shell scripts, no hardcoded Windows/OneDrive paths).
* **Revisit Trigger:** Complete once Milestone 1 environment verification passes inside WSL2 Ubuntu.

## ADR-007: Multi-stage Docker Builds for Go Services

- Status: Accepted
- Date: 2026-12-16
- Decision: Build Go services in a dedicated compilation stage
  and package their executables in an Alpine runtime image
  with non-root execution.
- Rationale: Reduce deployment size, runtime dependencies
  and attack surface.
- Alternative: Scratch images are smaller but provide fewer
  runtime debugging utilities.
- Measured result: Payment Service image disk usage reduced
  from 1.44 GB to 22.7 MB (98.42% reduction).
- Verification: Health, readiness, payment approval,
  payment decline and non-root execution verified.

---

## ADR-008: Per-Server Prometheus Instrumentation with Bounded Route Labels

* **Status:** Accepted
* **Date:** 2026-12-17
* **Context:** ChaosPilot's telemetry collector and anomaly detector (Milestone 2) require `/metrics` endpoints exposing request rates, status codes, latency histograms, and in-flight saturation from workload services (`ARCHITECTURE.md`, `TASKS.md`). Instrumenting HTTP handlers naively with raw URL paths or the global Prometheus `DefaultRegisterer` risks unbounded metric cardinality and duplicate-registration panics in parallel unit tests.
* **Decision:**
  * Implement an `internal/metrics` package per instrumented Go service backed by an isolated `prometheus.NewRegistry()` per `Server` instance.
  * Use official `promhttp` middleware (`InstrumentHandlerInFlight`, `InstrumentHandlerDuration`, `InstrumentHandlerCounter`) wrapped around business routes (`/payments`) with fixed, curried `route` labels and `promhttp`'s method sanitization (`unknown` for non-standard methods).
  * Expose `http_requests_total` (`method`, `route`, `code`), `http_request_duration_seconds` (`method`, `route`, buckets `0.005` through `10` seconds), and `http_requests_in_flight` on `GET /metrics`, excluding `/healthz`, `/readyz`, `/metrics`, `/`, and unmatched `404` paths from business metrics.
  * Distinguish business declines (`402`) from client/server errors via the `code` label rather than adding redundant error counters.
* **Alternatives Considered:**
  * *Global `prometheus.DefaultRegisterer` + `promauto`:* Simpler wiring, but causes registration collisions across parallel `t.Parallel()` tests and mixes default Go runtime/process collectors with isolated business-metric tests.
  * *Global router middleware recording `r.URL.Path`:* Captures all endpoints automatically, but exposes raw paths/404 scans to unbounded label cardinality and pollutes business SLIs with health-probe traffic.
  * *Custom `http.ResponseWriter` metric wrapper:* Reimplements status/timing capture already tested in `promhttp` (including `Unwrap()` support for `http.ResponseController`).
* **Trade-offs & Consequences:** Each new business route must explicitly wrap its handler with `metrics.Instrument(route, ...)` using a constant route template; non-business probes remain uninstrumented by design, and Go process/runtime collectors are omitted until needed.
* **Revisit Trigger:** If ChaosPilot adds Go runtime resource anomaly rules (goroutine/heap saturation) or adopts OpenTelemetry metrics export across services.

---

## ADR-009: Outbound Dependency Instrumentation at the Payment Client Boundary

* **Status:** Accepted
* **Date:** 2026-12-17
* **Context:** Order Service sits upstream of Payment Service across the fault-injection boundary (Toxiproxy in Milestone 1). Inbound `/orders` HTTP metrics alone cannot separate local validation errors (`400`/`413`) from downstream dependency failures, or distinguish upstream timeouts (`504`), transport errors, unexpected upstream HTTP statuses, contract mismatches, and explicit caller cancellations (`context.Canceled`).
* **Decision:**
  * Instrument `order-service/internal/client.PaymentClient.ProcessPayment` at the logical dependency-operation boundary (`dependency="payment-service"`, `operation="create_payment"`), sharing the same per-server `prometheus.NewRegistry()` as inbound HTTP metrics.
  * Expose `dependency_requests_total` (`dependency`, `operation`, `outcome`), `dependency_request_duration_seconds` (`dependency`, `operation`, matching inbound histogram buckets), and `dependency_requests_in_flight` (`dependency`, `operation`).
  * Map every completed operation to exactly one bounded `outcome` (`success`, `declined`, `timeout`, `transport_error`, `upstream_error`, `invalid_response`, `canceled`) using a `sync.Once` completion callback inside `defer` so in-flight gauges decrement even on panic and exactly one outcome + duration is recorded per normal return.
  * Enforce strict precedence (`canceled` → `timeout` → `transport_error` → `invalid_response` [size/decode/validation] → `upstream_error` → `declined` / `success`) without altering external `ErrPaymentTimeout` / `ErrCallerCanceled` / `ErrPaymentUnavailable` error contracts or introducing retries.
* **Alternatives Considered:**
  * *Wrap `http.RoundTripper` via `promhttp.InstrumentRoundTripper*`:* Captures raw HTTP status codes and wire round-trips, but misses logical operation duration through bounded body reads and strict JSON/contract validation, and cannot classify semantic `invalid_response` failures or business `declined` vs. `success` outcomes cleanly.
  * *Record dependency metrics inside HTTP handlers (`server/handlers.go`):* Cannot distinguish `transport_error`, `upstream_error`, and `invalid_response` without leaking internal HTTP failure taxonomy into `server` error contracts, and couples instrumentation to handler code rather than the client boundary.
* **Trade-offs & Consequences:** Keeps `server` error handling (`502` vs. `504`) unchanged while giving Prometheus fine-grained failure taxonomy; requires passing the server's `*metrics.Metrics` instance to `NewPaymentClientWithMetrics` at startup. Callers invoking `NewPaymentClient` without metrics remain safe (nil-safe no-op tracking).
* **Revisit Trigger:** If Order Service adds multiple downstream dependencies or adopts OpenTelemetry client tracing spans alongside Prometheus metrics.

---

## ADR-010: Defer-Based Inbound Panic and Synthetic Cancellation Telemetry

* **Status:** Accepted
* **Date:** 2026-12-17
* **Context:** Official `promhttp.InstrumentHandlerCounter` and `promhttp.InstrumentHandlerDuration` record metrics after `next.ServeHTTP` returns normally (without `defer`) and default `code="200"` whenever `WriteHeader` was not called. This caused two telemetry inaccuracies: (1) Order Service's no-write caller cancellations (`status: 499` in structured logs) were emitted as `http_requests_total{code="200"}`, and (2) panicking handlers decremented `http_requests_in_flight` but emitted zero counter or duration observations.
* **Decision:**
  * Keep `promhttp.InstrumentHandlerInFlight` for in-flight gauge tracking (`defer g.Dec()`), and replace `InstrumentHandlerCounter` + `InstrumentHandlerDuration` inside `internal/metrics.Instrument` with a minimal `defer`-based observer using a `responseTracker` wrapper (`1xx` pass-through, `Flush`/`FlushError` commitment tracking, and `Unwrap()` preserved) and `panicked := true` sentinel (never calling `recover()`).
  * Classify uncommitted caller cancellations (`!wroteHeader && errors.Is(r.Context().Err(), context.Canceled)`) as synthetic telemetry `code="499"` while preserving actual status codes once headers are committed.
  * Emit `http_request_panics_total{method, route, code, committed}` (`code` matching `http_requests_total`, `committed` as `"true"`/`"false"`) alongside `http_requests_total` (synthetic `code="500"` when `committed="false"`, or preserved committed `code` when `committed="true"`) and a single `http_request_duration_seconds` observation.
  * Keep outbound `PaymentClient.ProcessPayment` panic unwinding (`outcome == ""`) so `dependency_requests_in_flight` returns to zero without emitting a false `success` outcome.
* **Alternatives Considered:**
  * *Emit an HTTP `408` or `499` wire response on caller cancellation:* Avoids `promhttp`'s `200` default, but writes a misleading response to an already-disconnected socket and triggers broken-pipe write errors.
  * *Use `recover()` middleware to convert panics into HTTP `500` responses:* Enables `promhttp` normal-return recording, but alters standard `net/http.Server` panic isolation/stack traces and risks swallowing panics unexpectedly.
  * *Omit `code` from `http_request_panics_total` and add `committed="true"` panics to `5xx`:* Double-counts requests that commit HTTP `500` and subsequently panic.
* **Trade-offs & Consequences:** Duplicates a small `responseTracker` + `sanitizeMethod` helper inside both services' `internal/metrics` packages rather than introducing a premature shared Go module. Anomaly detectors must aggregate technical failures as `sum(http_requests_total{code=~"5.."}) + sum(http_request_panics_total{code!~"5.."})` so neither uncommitted panics nor post-`500` panics are double-counted.
* **Revisit Trigger:** If ChaosPilot introduces a shared Go observability package (`pkg/`) across 3+ Go services or moves to OpenTelemetry HTTP middleware.

---

## ADR-011: Local Prometheus Deployment, Scrape Strategy, and Retention

* **Status:** Accepted
* **Date:** 2026-12-17
* **Context:** ChaosPilot's local Docker Compose stack (`deploy/compose.yaml`) exposes Prometheus `/metrics` endpoints on `order-service:8081` and `payment-service:8082`, and needs a central time-series scraper so Milestone 2 telemetry collection, PromQL queries, and fault-injection experiments can be verified end-to-end.
* **Decision:**
  * Add a `prometheus` service in `deploy/compose.yaml` using the explicitly pinned official image `prom/prometheus:v3.17.0`, bound to `127.0.0.1:9090:9090` on the existing Compose network (`chaospilot`).
  * Mount `deploy/prometheus/prometheus.yml` read-only (`:ro`) and persist TSDB data in a named Docker volume (`prometheus-data`).
  * Configure `scrape_interval: 5s` and `scrape_timeout: 3s` targeting `order-service:8081` and `payment-service:8082` on `/metrics` (excluding `chaospilot-api`, which is not instrumented yet).
  * Configure local TSDB retention as `7d` (`--storage.tsdb.retention.time=7d`) and `1GB` (`--storage.tsdb.retention.size=1GB`), leaving `--web.enable-lifecycle` and `--web.enable-admin-api` disabled.
  * Omit `depends_on` between `prometheus` and workload healthchecks so monitoring stays up while monitored workloads fail or restart.
* **Alternatives Considered:**
  * *Pin `prom/prometheus:latest`:* Simpler initially, but introduces non-reproducible upgrades across runs.
  * *Wait for full LGTM stack (Grafana, Loki, Tempo, Alertmanager):* Premature for Milestone 1/2 verification and explicitly deferred by `ADR-004`.
  * *Use `15s`–`30s` production scrape interval:* Lowers local storage churn, but slows interactive chaos-test feedback when observing short fault windows with `[1m]` rate queries.
* **Trade-offs & Consequences:** The `5s` scrape interval and `7d`/`1GB` retention limits are **local MVP choices for short-lived chaos experiments, not production sizing recommendations** (production sizing depends on active series cardinality, scrape load, and retention SLOs).
* **Revisit Trigger:** When adding `chaospilot-api` `/metrics` scraping, adding Go runtime collectors, or moving to multi-node/production deployments.

---

## ADR-012: Refined Classic Histogram Boundaries for Timeout and Sub-Millisecond Accuracy

* **Status:** Accepted
* **Date:** 2026-12-18
* **Context:** Experiment 005 (`EV-006`, `EV-007`) demonstrated that coarse classic histogram boundaries (`0.005`..`10s`) caused `histogram_quantile(0.95, ...)` to report `2.950 s` during `2.001 s` dependency timeouts (`+47.4%` interpolation bias inside `(2.0, 3.0]`) and `4.75 ms` for healthy sub-millisecond requests inside `(0, 0.005]`.
* **Decision:**
  * Update `http_request_duration_seconds` and `dependency_request_duration_seconds` in both workload services to `0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10` seconds (`19` finite buckets + `+Inf`).
  * Keep the existing metric names, labels, and per-service `internal/metrics` definitions without introducing a shared Go module solely for bucket constants.
* **Alternatives Considered:**
  * *Prometheus native histograms:* Eliminates manual bucket tuning via exponential bucketing in Prometheus `v3`, but requires enabling native-histogram scrape/client configuration and changes classic `_bucket` PromQL contracts.
  * *Keep `1s`–`3s` coarse buckets:* Avoids adding series, but leaves ~`1s` quantization error right at `CHAOSPILOT_PAYMENT_TIMEOUT=2s`.
* **Trade-offs & Consequences:**
  * **Storage cost:** Adds `7` `_bucket` time series per active histogram label combination (`+21` series assuming one active label combination for each of the three histograms across `payment-service` inbound, `order-service` inbound, and `order-service` outbound)—negligible with bounded route/dependency labels.
  * **Schema mixing warning:** Historical (`12`-bucket) and revised (`19`-bucket) `_bucket` series **must not be mixed** in a single `histogram_quantile()` range query across the schema transition; Experiment 005 (`2b84bb9`) remains the preserved baseline for the original schema.
  * **Remaining limits:** Linear interpolation still applies within `(2.0, 2.1]` (for `40` synthetic `2.001 s` timeouts + `1` `1.2 ms` request, interpolated p95 is `2.094875 s` vs `2.94875 s` previously; live Experiment 006 measured `2.095 s` p95), the `1 ms` minimum boundary cannot distinguish individual sub-millisecond durations, and values above `10 s` remain capped at `10 s`.
* **Revisit Trigger:** If ChaosPilot adopts Prometheus native histograms or OpenTelemetry exponential histograms across services.

---

## ADR-013: Toxiproxy Fault-Injection Proxy Integration and Declarative Initialization

* **Status:** Accepted
* **Date:** 2026-12-18
* **Context:** ChaosPilot requires deterministic network fault injection (latency, timeouts, resets, bandwidth limits) between `order-service` and `payment-service` without embedding fault-injection toggles in workload application code (`ADR-005`).
* **Decision:**
  * Deploy `ghcr.io/shopify/toxiproxy:2.12.0` in [deploy/compose.yaml](deploy/compose.yaml) on the existing `chaospilot` network, routing `order-service` (`CHAOSPILOT_PAYMENT_BASE_URL=http://toxiproxy:8666`) → `toxiproxy:8666` → `payment-service:8082`.
  * Keep Prometheus scraping `order-service:8081` and `payment-service:8082` directly so `/metrics` collection is never distorted by injected proxy faults.
  * Bind the Toxiproxy management API (`8474`) strictly to host loopback (`127.0.0.1:8474:8474`), leave the proxy data listener (`8666`) internal-only, mount no Docker socket, and run without `privileged` mode.
  * Use Toxiproxy's native declarative `-config /etc/toxiproxy/toxiproxy.json` ([deploy/toxiproxy/toxiproxy.json](deploy/toxiproxy/toxiproxy.json), mounted `:ro`) with `enabled: true` and zero toxics on startup, paired with a `/toxiproxy-cli list` healthcheck so `order-service` (`depends_on: toxiproxy: condition: service_healthy`) starts only after the proxy is ready.
* **Alternatives Considered:**
  * *One-shot init container / `curl` script calling `POST /proxies`:* Adds an extra container/script lifecycle and risks race conditions or duplicate-create errors on restart compared to `-config`.
  * *In-process fault toggles inside `payment-service`:* Pollutes workload business logic and cannot simulate TCP-level resets or socket stalls cleanly.
* **Trade-offs & Consequences:** Native `-config` makes container startup deterministic and idempotent with zero duplicate proxies; however, because toxics are held in Toxiproxy's in-memory state, recreating the `toxiproxy` container resets any runtime toxics back to the clean `-config` baseline, while unrelated restarts of `order-service` or `prometheus` leave `toxiproxy` runtime toxics untouched. Additionally, the `/toxiproxy-cli list` healthcheck establishes Toxiproxy management API responsiveness, not end-to-end payment availability.
* **Revisit Trigger:** When moving from single-host Docker Compose to Kubernetes/service-mesh fault injection (`ADR-004`).

---

## ADR-014: Repeatable Bash Fault-Injection and Closed-Loop Traffic Tooling

* **Status:** Accepted
* **Date:** 2026-12-18
* **Context:** Experiments 007 and 008 required manual `curl` commands against Toxiproxy (`127.0.0.1:8474`) and ad-hoc load loops, creating risk of inconsistent toxic names, accidental stacking of incompatible faults, silent cleanup failures, or deleting unrelated toxics.
* **Decision:**
  * Implement lightweight, zero-extra-dependency Bash scripts under `scripts/` (`fault-status.sh`, `fault-inject.sh`, `fault-clear.sh`, `generate-traffic.sh`) using only `bash`, `curl`, and `jq` (all preinstalled in WSL2 Ubuntu).
  * Scope script mutations strictly to a deterministic `chaospilot-` toxic name prefix (`chaospilot-latency` for both `latency` and `timeout` modes), refusing to stack `disconnect` with active `chaospilot-*` toxics and never deleting unrelated toxics.
  * Implement `disconnect` by disabling the `payment-service` proxy (`enabled: false`) rather than `reset_peer` so `order-service` reliably encounters immediate TCP `connection refused` (`502` / `transport_error`) while `payment-service` stays directly scrapable (`up == 1`); `fault-clear.sh` defaults to removing `chaospilot-*` toxics **only** (never re-enabling a disabled proxy whose ownership cannot be proven) and requires explicit `--enable-proxy` (remove managed toxics + enable) or `--only-enable` (enable only), verifying final proxy state via `GET /proxies/{proxy}` and reporting partial failures explicitly.
  * Keep `generate-traffic.sh` finite by default (`--count 20`), single-concurrency closed-loop, retry-free, with unique `X-Request-ID`s and clear separation of HTTP errors vs. `curl` transport errors.
* **Alternatives Considered:**
  * *Go CLI or Python tool:* Stronger typing, but introduces a build step or venv dependency for 4 small local developer test scripts.
  * *`reset_peer` toxic for connection interruption:* Simulates mid-connection RST packets; deferred as an optional future mode while proxy disable gives clean, deterministic connection refusal.
  * *Local ownership marker file for disabled proxies:* Tracks whether `fault-inject.sh disconnect` disabled the proxy, but adds fragile out-of-band state that goes stale if a container is recreated or toggled directly via Toxiproxy API; explicit `--enable-proxy` avoids extra state completely.
  * *`toxiproxy-cli` wrapper:* Requires invoking Docker exec or installing the CLI on the host, whereas `curl` + `jq` directly calls the loopback API already bound in `deploy/compose.yaml`.
* **Trade-offs & Consequences:** These scripts are **developer-controlled local test harnesses, not production remediation mechanisms**. `generate-traffic.sh` is single-concurrency closed-loop (not a capacity generator), and `shellcheck` is currently unavailable locally (verified via `bash -n` and mock-server integration suite `scripts/test-scripts.sh`).
* **Revisit Trigger:** When adding automated multi-concurrency load testing or CI-driven fault orchestration across more than one dependency proxy.

---

## ADR-015: Standard-Library Read-Only Prometheus Instant-Query Client

* **Status:** Accepted
* **Date:** 2026-12-18
* **Context:** Milestone 2 requires the Go control plane (`services/api`) to query Prometheus telemetry before building anomaly detection, polling loops, or incident management. Using a heavy client library or exposing an unrestricted PromQL endpoint adds unnecessary dependencies and security risk.
* **Decision:**
  * Add `services/api/internal/prometheus/` using **Go standard library only** (`net/http`, `net/url`, `encoding/json`, `context`, `strconv`, `math`).
  * Expose a minimal read-only interface: `New(baseURL, timeout)`, `Query(ctx, promQL, evalTime)`, and `CloseIdleConnections()`, querying only `GET /api/v1/query` with URL-encoded `query` and optional `time`, `1 MiB` response-body limit (`io.LimitReader` + `+1` overflow detection), no application-level retries (note Go's `net/http.Transport` may still transparently retry idempotent `GET` requests on stale reused keep-alive connections), and no arbitrary redirect following (`http.ErrUseLastResponse`).
  * Reject embedded credentials (`u.User != nil`) and negative sample timestamps in addition to strict missing-vs-empty `result` array and trailing-JSON checks.
  * Independently validate HTTP status and JSON envelope `status`, restrict `resultType` to `"vector"`, preserve all labeled samples, `Warnings`, and `Infos`, and preserve non-finite values (`NaN`, `+Inf`, `-Inf`) via `Sample.Value` + `Sample.RawValue` + `Sample.IsFinite()` (never coercing missing/invalid/non-finite values to `0`).
  * Extend `services/api/internal/config/` with `CHAOSPILOT_PROMETHEUS_BASE_URL` (default `http://127.0.0.1:9090`; Compose `http://prometheus:9090`) and `CHAOSPILOT_PROMETHEUS_TIMEOUT` (default `3s`) without making control-plane startup or `/readyz` depend on Prometheus availability.
* **Alternatives Considered:**
  * *`github.com/prometheus/client_golang/api/prometheus/v1`:* Pulls external API dependencies into `services/api` (currently stdlib-only) and exposes many write/admin/range endpoints unnecessary for Phase 6.1.
  * *Coerce `NaN`/`+Inf`/`-Inf` to `0` or return only the first sample:* Hides missing/broken PromQL divisions and silently drops labeled series.
  * *Expose a live `/query` HTTP endpoint for verification:* Adds attack surface; an opt-in Go test (`CHAOSPILOT_RUN_LIVE_PROMETHEUS_TESTS=1`) verifies live Prometheus cleanly.
* **Trade-offs & Consequences:** Supports only instant-vector queries (`resultType == "vector"`); range queries (`matrix`), scalar results, and periodic polling are deferred until the telemetry collector milestone requires them.
* **Revisit Trigger:** When Milestone 2 adds range queries for historical lookbacks or adopts a shared observability client across multiple Go control-plane services.

---

## ADR-016: Deterministic Read-Only Telemetry Collector with Explicit Validity Semantics

* **Status:** Accepted
* **Date:** 2026-12-19
* **Context:** Before implementing anomaly detection or incident persistence in Milestone 2, `services/api` needs a deterministic, read-only layer that transforms raw Prometheus instant-vector responses into typed per-service snapshots with explicit units and missing/invalid data semantics.
* **Decision:**
  * Implement `services/api/internal/telemetry/` behind a minimal `Querier` interface (`Query(ctx, promQL, evalTime)`).
  * Execute `7` grouped queries (`up`, `rate`, `increase`, `5xx`-only error ratio, `http` p95, `dependency` outcome rates, `dependency` p95) at one shared explicit `EvaluationTime` (default `60s` rolling window) with a bounded semaphore (`DefaultMaxConcurrency = 3`) and overall deadline (`DefaultCollectionTimeout = 10s`).
  * Model every observation with explicit `MeasurementStatus` (`valid`, `missing`, `non_finite`, `query_error`, `ambiguous`, `invalid_domain`), explicit units (`bool_0_1`, `requests_per_second`, `requests_estimated`, `ratio_0_1`, `seconds`, `ops_per_second`), and snapshot completeness (`complete`, `partial`, `unavailable`).
  * Escape configured service names via `regexp.QuoteMeta` before constructing PromQL matchers.
  * Never coerce missing, non-finite, ambiguous, or domain-invalid values to `0`; never equate `up=1` with business health; never fabricate dependency availability from workload `up`.
* **Alternatives Considered:**
  * *One query per service per metric:* Multiplies Prometheus round-trips and creates unbounded goroutine growth as services are added.
  * *Fail entire snapshot on one query error:* Drops usable healthy metrics during partial Prometheus issues; `SnapshotPartial` preserves valid observations alongside `query_error` entries.
  * *Drop `increase()` or round it to `int64`:* Hides estimated floating-point extrapolation produced by Prometheus `increase()` over counter resets and scrape edges.
* **Trade-offs & Consequences:** `EvaluationTime` aligns query evaluation instants across all `7` queries, **not** raw underlying scrape timestamps (freshness must be checked separately if needed). `increase()` produces extrapolated estimates, and classic histogram p95 remains bounded by bucket interpolation (`ADR-012`).
* **Revisit Trigger:** When Milestone 2 adds anomaly detection rules, periodic polling, or additional monitored services/dependencies.

---

## ADR-017: Pure Deterministic Anomaly Rule Evaluator

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** ChaosPilot requires predictable, explainable, and easily testable detection of availability, latency, and technical-error breaches before introducing stateful consecutive-breach hysteresis, polling loops, or incident creation in Milestone 2 (`ARCHITECTURE.md`, `ADR-002`).
* **Decision:**
  * Implement `services/api/internal/detection/` as a **pure, stateless evaluator** consuming `telemetry.Snapshot` directly (zero Prometheus/HTTP/DB/env I/O, zero goroutines/sleeps, zero input mutation, stable sorted ordering).
  * Use provisional experimental defaults (configurable design choices, **not** measured optimal values):
    * `availability`: breach when valid `up == 0` (`normal` when `up == 1`); evaluated even without traffic.
    * `http_error_ratio_5xx`: breach strictly `> 0.10` (`== 0.10` is `normal`), `5xx` only.
    * `http_p95_latency`: breach strictly `> 0.5` seconds (`== 0.5` is `normal`).
    * Minimum traffic evidence: `request_count_estimated >= 10` (`== 10` sufficient; `< 10` marks traffic-dependent rules `unknown` with `insufficient_traffic`).
  * When availability is down or unknown, mark traffic-dependent rules `unknown` (`availability_not_up`) to avoid trusting potentially stale traffic.
  * Aggregate per-service assessment as: `abnormal` if **any** rule is `breached`, `healthy` **only** if **every** rule is `normal`, and `unknown` otherwise.
* **Alternatives Considered:**
  * *AI/LLM-based anomaly detection:* Non-deterministic, costly, slower, and unsuitable for deterministic alerting boundaries.
  * *Couple rules directly to polling & incident creation:* Harder to unit-test boundary conditions and conflates single-snapshot evaluation with stateful hysteresis.
  * *Treat missing/insufficient traffic as `normal`:* Hides blind spots and falsely certifies idle/disconnected services as healthy.
* **Trade-offs & Consequences:** Single-snapshot evaluation alone cannot prevent flapping (deferred to future stateful hysteresis). Detection latency will depend on rolling windows (`60s`), scrape intervals (`5s`), collection deadlines (`10s`), and future consecutive-breach requirements; no sub-10s MTTD is claimed. Raw scrape freshness validation must be added before enabling periodic alerting.
* **Revisit Trigger:** When Milestone 2 adds stateful hysteresis, incident deduplication, or calibrated production SLO thresholds.

---

## ADR-018: In-Memory Stateful Anomaly Detector with Hysteresis and Transition Events

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** Single-snapshot rule evaluation (`ADR-017`) detects breaches immediately but would flap on transient spikes or hover near thresholds without consecutive-observation tracking and hysteresis.
* **Decision:**
  * Add `StatefulDetector` in `services/api/internal/detection/stateful.go` consuming `Evaluation` outputs directly with bounded in-memory per-`(service, rule)` state (`inactive`, `pending_breach`, `active`, `pending_recovery`).
  * Require `3` consecutive breaches to emit `anomaly_opened` and `3` consecutive qualifying recovery observations to emit `anomaly_cleared` (provisional defaults).
  * Apply hysteresis deadbands: latency opens `> 0.5s` and recovers `<= 0.3s`; HTTP `5xx` ratio opens `> 0.10` and recovers `<= 0.05`; availability opens on valid `up=0` and recovers on valid `up=1` (independent of traffic).
  * Use inherited `Evaluation.EvaluationTime` for ordering, rejecting duplicate/out-of-order timestamps without advancing state; reset pending streaks (without clearing active anomalies) when the gap exceeds `15s` (`DefaultMaxObservationGap`).
  * Never let `unknown`, missing, insufficient-traffic, or deadband observations clear an active anomaly.
  * Guard state with `sync.Mutex` for safe concurrent calls and emit events in deterministic sorted order.
* **Alternatives Considered:**
  * *Persist raw rule streaks in PostgreSQL on every scrape:* Premature write amplification before incident persistence and polling exist.
  * *Single threshold for open and clear:* Causes rapid alert flapping when metrics oscillate around the threshold.
* **Trade-offs & Consequences:**
  * Deduplication is **process-local and lifetime-bounded** (not durable or distributed).
  * Distinct `EvaluationTime` values do **not** prove underlying raw scrape freshness; freshness validation must be added before Phase 6.5 periodic alerting.
  * Related rule anomalies are tracked independently here; grouping into persistent incidents belongs to the future incident manager.
  * Detection latency trades off responsiveness against false positives (`3` evaluations × poll interval + rolling window); no measured MTTD or false-positive rate is claimed yet.
* **Revisit Trigger:** When Milestone 2 adds periodic polling, PostgreSQL incident grouping, or multi-replica control-plane deployment.

---

## ADR-019: Periodic Monitoring Loop, Raw-Source Freshness Validation, and Lifecycle Integration

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** Phases 6.1–6.4 built the Prometheus client, telemetry collector, pure evaluator, and stateful detector as independent packages. Running them continuously inside `services/api` requires non-overlapping scheduling, protection against advancing streaks on stale or repeated underlying scrapes, and graceful shutdown without coupling API `/readyz` to Prometheus health.
* **Decision:**
  * Extend `telemetry.Collector` with `max by (job) (timestamp(...))` queries for `up`, `http_requests_total`, and `http_request_duration_seconds_bucket` (documenting the single-target-per-service assumption).
  * Add `services/api/internal/monitoring.Runner` executing an immediate initial cycle followed by non-overlapping ticks (default `5s` interval, `15s` `MaxSampleAge`, missed ticks coalesced/dropped without backlog).
  * Validate raw scrape timestamps per `(service, rule)`: reject missing, stale (`> 15s`), or future-dated timestamps as `unknown` (interrupting pending streaks without clearing active anomalies); mark repeated underlying scrapes (`sourceTS <= prevSourceTS`) as `RuleDuplicateSource` so streaks are preserved without advancing.
  * Wire into `services/api/cmd/api/main.go` using a single validated `config.Config` source (opt-in `CHAOSPILOT_MONITOR_ENABLED=false` locally; `true` in `deploy/compose.yaml`), keeping `/healthz` and `/readyz` independent of Prometheus.
  * Emit bounded structured `slog` logs for startup, shutdown, collection status changes, assessment changes, and `anomaly_opened` / `anomaly_cleared` transitions.
* **Alternatives Considered:**
  * *Spawn a goroutine per tick:* Risks pile-ups and overlapping state mutations when Prometheus stalls.
  * *Treat `EvaluationTime` as freshness proof:* Allows polling the same stale scrape repeatedly to fabricate `3` consecutive breaches.
  * *Separate monitoring microservice:* Premature operational overhead before PostgreSQL or incident APIs exist.
* **Trade-offs & Consequences:** Freshness validation prevents duplicate-scrape streak inflation, though it does not guarantee statistically independent rolling `[60s]` windows. Current HTTP error rule monitors `5xx` only (does not cover panics after committed non-`5xx` responses). Live fault verification of the running loop is deferred to Phase 6.6.
* **Revisit Trigger:** When adding PostgreSQL incident persistence, multi-target-per-service aggregation, or Prometheus alert rules.

---

## ADR-020: Versioned Incident Contracts, Deterministic Lifecycle State Machine, and Idempotent Event Identity

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** Experiments 010–012 (`EV-019`–`EV-021`) proved that `services/api/internal/monitoring` detects latency, timeout, and disconnect faults live. Notably, Experiment 011 (`EV-020`) showed a single `3000 ms` downstream delay triggering two independent rule openings (`http_p95_latency` and `http_error_ratio_5xx`) `5.002 s` apart on `order-service`. Before adding PostgreSQL persistence, HTTP APIs, or Python AI investigation agents, ChaosPilot needs explicit cross-language contracts (`contracts/`), collision-resistant event identity for idempotent ingestion, and a pure deterministic lifecycle state machine.
* **Decision:**
  * Add JSON Schema Draft 2020-12 contracts under `contracts/`: [anomaly-event.v1.schema.json](contracts/anomaly-event.v1.schema.json) (mirroring `detection.TransitionEvent` with `schema_version: "1.0"` and `additionalProperties: false`) and [incident.v1.schema.json](contracts/incident.v1.schema.json) (excluding fabricated root-cause or confidence fields until Milestone 3).
  * Derive deterministic `event_id` using unambiguous length-prefixed framing (`"<byte_len>:<value>,"`) hashed with SHA-256 over `(schema_version, type, service, rule_id, first_observed_at_utc_rfc3339nano, confirmed_at_utc_rfc3339nano)`, excluding floating-point `observed` and prose `message` so reprocessing/timezone variations produce the same ID while distinct episodes produce distinct IDs. Future storage layers must detect and reject conflicting payloads sharing an `event_id`.
  * Implement `services/api/internal/incident` using the Go standard library only: immutable pure `Transition(inc, to, at, reason)` returning a new `Incident` + `TransitionRecord` (never mutating input on success or error), legal graph `OPEN → INVESTIGATING → RECOVERY_PENDING → RECOVERING → VERIFYING → RESOLVED`, and `ESCALATED` reachable from every non-terminal state with a mandatory non-empty reason.
  * Define `ESCALATED` explicitly as **automation halted for human intervention — NOT proven resolved** (`resolved_at` forbidden). Both `RESOLVED` and `ESCALATED` reject further automated transitions.
  * Keep telemetry rule transitions strictly separate from incident lifecycle transitions: `anomaly_cleared` cannot open an incident or transition an incident directly to `RESOLVED`.
  * **Provisional future correlation strategy (design only — not yet implemented):** In the single-target MVP, correlate contemporaneous `anomaly_opened` events affecting the same service into an existing unresolved incident (`OPEN`..`VERIFYING`). Correlation records **related symptoms, not confirmed common root cause** (confirming root cause belongs to investigation).
* **Alternatives Considered:**
  * *Random UUIDs for `event_id`:* Breaks idempotent replay/ingestion because reprocessing the same transition generates a duplicate record.
  * *Include `observed` / `message` in `event_id` hash:* Risks spurious ID drift from minor float formatting or prose rewording.
  * *Allow `anomaly_cleared` to close incidents directly:* Risks prematurely declaring incidents resolved during flaky or unverified recovery before post-action SLO verification.
  * *Add PostgreSQL, ORMs, or incident grouping in the same step:* Conflates domain invariants with persistence mechanics; pure unit-tested domain rules are simpler to verify first.
* **Trade-offs & Consequences:**
  * Legal lifecycle transitions enforce **ordering only** and do not by themselves prove post-action verification executed.
  * Go validation mirrors JSON Schema strictly via standard-library checks without embedding a third-party JSON Schema validator engine (`json.load` verifies JSON syntax only).
  * Same-service correlation can occasionally group two truly independent simultaneous faults on the same service into one incident (acceptable trade-off vs. duplicate alert storms in the single-target MVP; revisit when multi-hop tracing or topology correlation arrives).
  * No persistence, HTTP endpoints, evidence-snapshot schema, or correlation execution exists yet.
* **Revisit Trigger:** When Phase 7.2 introduces PostgreSQL schema migrations/persistence, when Milestone 3 adds RCA/evidence-snapshot contracts, or when multi-service topology correlation is needed.

---

## ADR-021: PostgreSQL Infrastructure, Incident Schema Constraints, and Atomic SQL Migration Runner

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** Phase 7.1 (`ADR-020`, `4080d85`) defined v1.0 JSON Schemas and the pure Go incident lifecycle state machine. Phase 7.2 introduces durable PostgreSQL infrastructure and versioned schema migrations before integrating any Go database driver or incident HTTP endpoints.
* **Decision:**
  * Add `postgres` to `deploy/compose.yaml` using the explicitly pinned official image **`postgres:17.12-alpine3.24`** (verified via Docker Hub API, `sha256:b1a82bbd00d3a590fa07ae000cf6043af30b41589fe4d1bfc758239d5ea610d7`, `linux/amd64` + `linux/arm64`), internal Compose network only (no published host port by default), named volume `postgres-data:/var/lib/postgresql/data` (PostgreSQL 17 `PGDATA` layout), `pg_isready` healthcheck, and fail-closed credentials via gitignored `deploy/.env` (`deploy/.env.example` tracked with safe placeholders; zero committed passwords).
  * Do **not** add `depends_on: postgres` to `chaospilot-api` yet so monitoring remains decoupled until persistence integration.
  * Implement [deploy/postgres/migrations/0001_initial_incident_schema.sql](deploy/postgres/migrations/0001_initial_incident_schema.sql) with:
    * `incidents` — lifecycle constraints mirroring `incident.v1.schema.json` / `internal/incident`, positive optimistic-concurrency `version`, and partial unique index `incidents_one_unresolved_per_service_idx ON incidents (service) WHERE status <> 'RESOLVED'`.
    * `incident_anomalies` — FK (`ON DELETE RESTRICT`), unique `opening_event_id`/`clearing_event_id`, and partial unique index `incident_anomalies_one_active_rule_per_incident_idx ON incident_anomalies (incident_id, rule_id) WHERE cleared_at IS NULL` (permits repeated sequential episodes of the same rule while blocking duplicate concurrently active episodes).
    * `incident_events` — immutable JSONB audit timeline (`jsonb_typeof(payload) = 'object'`), nullable unique `source_anomaly_event_id`, supporting both anomaly events and lifecycle transitions.
  * Defer `recovery_actions` until policy and recovery-action semantics are defined.
  * Implement [deploy/postgres/migrate.sh](deploy/postgres/migrate.sh) executing a **single** `psql -v ON_ERROR_STOP=1` session inside the Compose `postgres` container (no host `psql` or Go ORM/driver required), holding session-level `pg_advisory_lock(72401001)`, tracking `schema_migrations` with SHA-256 checksums, rejecting modified applied migrations, and wrapping each pending file + registry insert atomically in `BEGIN ... COMMIT`.
* **Alternatives Considered:**
  * *PostgreSQL 18 (`18.7-alpine3.24`):* Valid option, but changed default volume layout to `/var/lib/postgresql` (`PGDATA=/var/lib/postgresql/18/docker`); PG 17 (`17.12-alpine3.24`) keeps the mature `/var/lib/postgresql/data` convention with long upstream support.
  * *`/docker-entrypoint-initdb.d/` scripts only:* Runs only on empty volumes and cannot apply future schema migrations to existing persisted data.
  * *Go ORM / external migration binary (e.g., `golang-migrate`):* Unnecessary external dependency before Go DB persistence begins.
  * *Exclude `ESCALATED` from unresolved unique index:* Would allow automation to open a fresh incident while an escalated incident remains unresolved, bypassing the halt.
* **Trade-offs & Consequences:**
  * Keeping `ESCALATED` inside `WHERE status <> 'RESOLVED'` prevents duplicate automated incidents during an active halt, but requires a future manual operator workflow (resolve or reopen) before automation can open a new incident for that service.
  * Correlating multiple rules into one incident records related symptoms, **not** confirmed common root cause.
  * Live PostgreSQL startup, migration execution, rollback, checksum mismatch, advisory-lock concurrency, and isolated constraint verification passed (`EV-023`, [evidence/phase7-postgresql/](evidence/phase7-postgresql/README.md)).
  * The image bootstrap role (`chaospilot`) is a PostgreSQL superuser reserved for migrations/administration only; Phase 7.3 must create a dedicated least-privilege Go application role (`NOSUPERUSER`, DML-only, no `schema_migrations` writes).
* **Revisit Trigger:** When Phase 7.3 integrates Go PostgreSQL persistence (`pgx` or `database/sql`), defines `recovery_actions`, or introduces manual escalation resolution APIs.

---

## ADR-022: `pgx/v5` Connection Pool, Transactional Incident Repository, Persistent Idempotency, and Least-Privilege Role

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** Phase 7.2 (`ADR-021`, `c46786b`) delivered verified PostgreSQL `17.12` schema migrations and identified that the bootstrap `chaospilot` role holds superuser privileges. Phase 7.3 adds the Go persistence layer (`services/api/internal/storage/postgres/`) and least-privilege role provisioning before Phase 7.4 connects the monitoring loop and correlation policy.
* **Decision:**
  * Adopt **`github.com/jackc/pgx/v5 v5.13.0`** (`pgxpool`) for native PostgreSQL types (`JSONB`, `TIMESTAMPTZ`), explicit error codes (`pgconn.PgError`), and bounded connection pooling without introducing an ORM.
  * Configure provisional bounded pool defaults (`MaxConns=5`, `MinConns=0`, `ConnectTimeout=5s`, `QueryTimeout=5s`, `MaxConnLifetime=30m`, `MaxConnIdleTime=5m`); keep DSN credentials redacted in all helpers/errors and keep `cmd/api` and `/readyz` decoupled from PostgreSQL until Phase 7.4.
  * Provision a dedicated least-privilege application role via [deploy/postgres/provision-app-role.sh](deploy/postgres/provision-app-role.sh): `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS`, `REVOKE ALL ... FROM PUBLIC`, DML (`SELECT, INSERT, UPDATE`) on `incidents` and `incident_anomalies`, **append-only** (`SELECT, INSERT`) on `incident_events`, `USAGE, SELECT` on `incident_anomalies_id_seq`, and **zero** access to `schema_migrations`, `DELETE`, `TRUNCATE`, or DDL. Supports idempotent reruns, password rotation (via `ALTER ROLE`), and `--audit`.
  * Implement narrow transactional operations in `IncidentRepository` (`CreateIncident`, `GetIncident`, `FindUnresolvedByService`, `AttachAnomaly`, `ClearAnomaly`, `TransitionIncident`, `GetAuditHistory`) using parameterized SQL exclusively and reusing `incident.Transition` directly (zero duplicated state-machine logic).
  * **DB-level concurrent idempotency & conflict detection:** Store the full serialized `incident.AnomalyEvent` JSON inside `incident_events.payload` (`JSONB`) to preserve exact Go nanosecond timestamps (avoiding PostgreSQL microsecond truncation) and never recompute `event_id` from `TIMESTAMPTZ` columns. On replay (including concurrent `23505` races or version races on `AttachAnomaly`/`ClearAnomaly`), rollback and compare decoded domain structs: identical replay returns the original incident with `replayed=true` and **no** version bump; differing payload returns `ErrEventPayloadConflict`.
  * **Optimistic concurrency & version semantics:** `CreateIncident` sets `version=1`. Non-replay `AttachAnomaly`, `ClearAnomaly`, and `TransitionIncident` increment `version = version + 1` guarded by `FOR UPDATE` + `WHERE version = $expected`. `AttachAnomaly`/`ClearAnomaly` advance `updated_at = GREATEST(updated_at, $eventConfirmedAtUTC)` so independent valid rule events never move `updated_at` backwards.
* **Alternatives Considered:**
  * *`database/sql` + `lib/pq`:* Less actively developed and lacks native `pgxpool`/`pgconn.PgError` ergonomics.
  * *ORM (GORM/ent):* Obscures explicit SQL transaction boundaries, `FOR UPDATE` locks, partial unique index handling, and `GREATEST(...)` updates.
  * *Process-local mutex for idempotency:* Fails across restarts or multiple replicas; PostgreSQL unique indexes remain the single source of truth.
* **Trade-offs & Consequences:**
  * `MaxConns=5` and `5s` timeouts are provisional single-instance MVP defaults (not load-tested production tuning).
  * `ClearAnomaly` and `AttachAnomaly` reject mutations on `ESCALATED` incidents (`ErrConflict`), preserving the halt boundary until future manual escalation workflows exist.
  * Live integration tests run inside `chaospilot_default` using a compiled static Go test binary so PostgreSQL stays internal-only (no published host port).
* **Revisit Trigger:** When Phase 7.4 wires monitoring persistence and correlation policy, or when multi-replica scaling/load testing justifies tuning `MaxConns` and pool metrics.

---

## ADR-023: Deterministic Incident Coordinator, Same-Service Correlation, and Monitoring Integration Strategy

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** Phase 7.3 (`ADR-022`, `581a23a`) delivered the bounded `pgx/v5` pool and transactional `IncidentRepository`. Phase 7.4.1 introduces the application-layer `Coordinator` before wiring the live monitoring loop so correlation policy, global replay handling, race retries, and escalation boundaries are tested deterministically in isolation.
* **Decision:**
  * Implement `services/api/internal/coordinator` with explicit dependency injection (`coordinator.Repository` — zero SQL inside coordinator) generating `inc-<32-hex>` IDs via 16-byte `crypto/rand`.
  * Enforce the provisional single-target MVP correlation policy:
    * `anomaly_opened` with no unresolved incident for the service → `OutcomeCreated` (`OPEN`).
    * `anomaly_opened` with an eligible unresolved incident (`OPEN..VERIFYING`) → `OutcomeAttached` (new episode on the same incident). **Correlation represents related symptoms, NOT confirmed common root cause** (Exp 011 motivation).
    * Different services maintain independent incident identities.
    * `anomaly_cleared` clears only the matching active episode (`OutcomeCleared`) and **never** transitions the incident to `RESOLVED`.
  * Perform a **global replay check** (`LookupAnomalyEvent` by `source_anomaly_event_id`) **before** any correlation decision: identical replays retain their original incident association even after the incident has advanced or `RESOLVED` (`OutcomeReplayed`); conflicting payloads return `OutcomeRejected` (`ErrEventPayloadConflict`) with zero retries.
  * Bound retries (`DefaultMaxRetries=3`) strictly to transient uniqueness/version races (`ErrConflict`/`ErrStaleVersion`). Never retry invalid input, payload conflicts, or `ErrStorageUnavailable` (surface unavailable storage and canceled context distinctly).
  * Reject orphan clearances (`no_unresolved_incident`) and stale/mismatched clearances (`no_active_episode` / timestamp before `opened_at`) explicitly as `OutcomeRejected` without fabricating incidents or overwriting newer episodes.
  * Treat `ESCALATED` as unresolved and automation-blocked: return `OutcomeBlockedEscalated` (`ErrEscalatedBlocked`) for subsequent open/clear events rather than discarding them or opening a new incident.
  * Add minimal read-only repository capabilities `LookupAnomalyEvent` and `ListActiveEpisodes` (returns uncleared episodes on `status <> 'RESOLVED'` incidents in deterministic order).
  * **Proposed monitoring integration strategy (design only — Phase 7.4.2):**
    1. Keep a bounded, ordered **pending-transition batch** inside the monitoring runner preserving stable deterministic `event_id`s.
    2. Retry transient `ErrStorageUnavailable` failures on subsequent cycles without silently dropping transitions.
    3. Explicitly log/surface permanent rejections (`OutcomeRejected`) and persistence degradation (`OutcomeBlockedEscalated` / unavailable storage).
    4. Do **not** advance detector evaluation past an uncommitted pending batch (prevents out-of-order state drift and silent loss).
    5. On startup, call `ListActiveEpisodes()` to reconcile persisted active anomaly episodes into `StatefulDetector` tracking state.
    6. Require fresh underlying scrape observations and normal `3`-observation recovery hysteresis after restart before clearing reconciled episodes.
    7. Acknowledge the **remaining crash window**: transitions emitted in memory between confirmation and the first successful PostgreSQL commit can be lost on hard process crash (no WAL/outbox queue yet).
* **Alternatives Considered:**
  * *Embed correlation SQL inside `postgres.Repository`:* Couples business policy to storage mechanics and prevents fast fake-repo unit tests.
  * *Auto-resolve incidents when the last active episode clears:* Bypasses post-action verification and risks closing incidents during flapping recovery.
  * *Durable Kafka/outbox queue before Phase 7.4.2:* Premature operational complexity for single-instance MVP (`ARCHITECTURE.md` §3).
* **Trade-offs & Consequences:**
  * Same-service correlation can group two unrelated simultaneous faults on one service into one incident (acceptable trade-off vs. duplicate alert storms in the single-target MVP).
  * Holding the pending batch blocks subsequent detector advancement during prolonged PostgreSQL outages (intentional backpressure trade-off favoring durability/order over silent loss).
  * Monitoring loop integration, durable queues, HTTP APIs, AI investigation, and recovery actions remain unimplemented.
* **Revisit Trigger:** When Phase 7.4.2 wires the monitoring loop to `Coordinator`, or when multi-replica deployment / cross-service topology correlation is introduced.

---

## ADR-024: Live Monitoring Persistence Integration, Bounded Pending Batch, and Startup Reconciliation

* **Status:** Accepted
* **Date:** 2026-12-20
* **Context:** Phases 7.1–7.4.1 built the versioned contracts (`ADR-020`), PostgreSQL migrations (`ADR-021`), `pgx/v5` transactional repository (`ADR-022`), and deterministic coordinator (`ADR-023`). Phase 7.4.2 integrates them into `services/api/internal/monitoring` and `services/api/cmd/api` with opt-in activation so existing standalone log-only operation remains intact until the restricted application role is provisioned on the main database.
* **Decision:**
  * Add opt-in config (`CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED=false` default) requiring `CHAOSPILOT_MONITOR_ENABLED=true`, discrete `CHAOSPILOT_DB_*` variables, non-empty password, and explicitly **rejecting** bootstrap superuser `chaospilot`. When enabled, if PostgreSQL is unreachable at boot, `run()` **fails explicitly** rather than silently degrading into log-only mode.
  * Keep `/healthz` (process liveness) and `/readyz` (HTTP server accepting traffic) independent of PostgreSQL health; surface persistence availability separately through structured logs (`incident persistence connected`, `persistence degraded`, `persistence resumed`, `persistence failed closed`). Close the `pgxpool` **after** the monitoring loop stops during graceful shutdown.
  * Embed a bounded, ordered FIFO **pending-transition batch** (`DefaultMaxPendingBatch=64`) inside `monitoring.Runner` (no extra background goroutines or unbounded queues):
    * Commit and pop each event independently in strict order.
    * On transient `ErrStorageUnavailable` or context cancellation, retain the uncommitted head event with its original deterministic `event_id` and payload, **pause detector advancement**, and retry on subsequent monitoring ticks.
    * On ambiguous DB outcomes (e.g., lost commit acknowledgement), retry with the original `event_id`; the coordinator/repository recognizes it as `OutcomeReplayed` without duplicate records or fake opening logs.
    * On permanent rejections (`ErrRejected`, `ErrEventPayloadConflict`), invalid adapter data, or batch overflow, **fail closed** (pause detector, retain offending event, log actionable error) rather than discarding events or retrying forever.
    * On `OutcomeBlockedEscalated`, log explicitly with `persisted=false` and pop the event (intentional automation exclusion so monitoring continues).
  * **Startup reconciliation:** Before advancing the detector in persistence-enabled mode, call `ListActiveEpisodes()` and atomically invoke `StatefulDetector.RestoreActiveEpisodes(...)` (validates all inputs before mutating state, resets pending streaks, restores `StateActive` without emitting opening events). Uncleared episodes on `ESCALATED` incidents are restored as `StateActive` to prevent duplicate openings on restart; subsequent clears return `OutcomeBlockedEscalated` explicitly. Reconciliation failure pauses the detector and retries safely (never starting with empty state).
* **Alternatives Considered:**
  * *Silent fallback to log-only mode on DB outage:* Masks lost incidents during real outages.
  * *Unbounded in-memory retry queue or separate retry goroutine:* Risks OOM during prolonged outages and out-of-order transition commits.
  * *Durable local WAL/Kafka/Redis outbox:* Over-engineering for the single-instance MVP (`ARCHITECTURE.md` §3).
* **Trade-offs & Consequences:**
  * **Persistent deduplication ≠ guaranteed exactly-once delivery:** Deterministic `event_id`s + DB uniqueness guarantee at-most-once state mutation for events that reach PostgreSQL, even across retries and ack loss. However, a **remaining crash window** exists for transitions emitted in memory that have not yet committed to PostgreSQL before a hard process kill (or SIGKILL before shutdown completes); those events cannot be fabricated or recovered after restart.
  * After restart, restored active anomalies require fresh underlying scrape observations and `3` consecutive recovery observations before clearing.
  * `CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED` defaults to `false` in `deploy/compose.yaml` until the developer manually provisions `chaospilot_app` on the main database.
* **Revisit Trigger:** When HTTP incident APIs, manual escalation workflows, AI investigation, or multi-replica deployments require durable outbox queues or external health reporting.

---

## ADR-025: Read-Only Incident HTTP APIs, Keyset Pagination, and Local Security Boundaries

* **Status:** Accepted
* **Date:** 2026-12-21
* **Context:** Experiment 013 (`EV-027`, `a3b2426`) verified automatic persistent incident creation and multi-rule correlation in PostgreSQL. Future operators and Python AI investigation agents need bounded, read-only HTTP access to incident state, anomaly episodes, and audit history without direct database credentials.
* **Decision:**
  * Expose four strictly read-only endpoints (`GET`/`HEAD` only; other methods return `405` with `Allow: GET, HEAD`) via the existing stdlib `net/http` `ServeMux` and reused `postgres.Repository` (no extra DB pool or bootstrap superuser):
    * `GET /api/v1/incidents` (`service`, `status`, `limit`, `cursor`) — returns bounded `IncidentSummary` items with episode counts (`active_anomaly_count`, `total_anomaly_count`) rather than inline `trigger_event_ids`.
    * `GET /api/v1/incidents/{incident_id}` — returns full `incident.Incident`.
    * `GET /api/v1/incidents/{incident_id}/anomalies` (`limit`, `cursor`) — returns paginated `AnomalyEpisode` items ordered `ASC` by `(opened_at, opening_event_id)`.
    * `GET /api/v1/incidents/{incident_id}/events` (`limit`, `cursor`) — returns paginated `AuditEvent` items ordered `ASC` by `(recorded_at, event_id)` with allowlist field sanitization on `payload` (defense-in-depth).
  * Use opaque base64url JSON **keyset cursors** (`{t, id}`) with `limit+1` over-fetch, default limit `20`, and hard maximum `100`. Run episode/event pagination inside `READ ONLY REPEATABLE READ` transactions so existence checks (`404`) and page scans share one snapshot.
  * Add purely additive migration [deploy/postgres/migrations/0002_incident_read_pagination_indexes.sql](deploy/postgres/migrations/0002_incident_read_pagination_indexes.sql) with tie-breaker-aligned indexes (`(opened_at DESC, incident_id DESC)`, `(status, opened_at DESC, incident_id DESC)`, `(service, opened_at DESC, incident_id DESC)`, `(incident_id, opened_at ASC, opening_event_id ASC)`). `incident_events_incident_recorded_at_idx` from `0001` already matches.
  * Reject unknown/duplicate query params, malformed IDs/cursors/limits, and non-allowlisted `service` characters with `400`; return `503` when persistence is disabled or storage is unavailable; return sanitized `500` errors without leaking SQL/DSN details. Empty collections return `200` with `"items": []`.
  * Keep `chaospilot-api` bound to `127.0.0.1:8080` in `deploy/compose.yaml` and explicitly warn that unauthenticated local MVP endpoints are **not** suitable for public exposure.
* **Alternatives Considered:**
  * *`OFFSET`/`LIMIT` pagination:* Degrades linearly at depth and can skip or duplicate rows as new incidents arrive.
  * *Unbounded `/events` array:* Risks large memory/response spikes on long-lived incidents.
  * *Embedding auth/RBAC/OIDC in MVP:* Premature while bound exclusively to local loopback; required before any non-local deployment.
  * *Generic SQL or raw Prometheus proxy endpoints:* Violates least-privilege boundaries (`AGENTS.md` §3).
* **Trade-offs & Consequences:**
  * **Tie-breaker ordering ≠ commit ordering:** `(recorded_at, event_id)` guarantees deterministic pagination on equal timestamps, **not** PostgreSQL transaction commit order.
  * **Large-aggregate limitation:** `GetIncident` still returns all `trigger_event_ids` inline in one `ARRAY(...)` subquery; long-lived incidents with thousands of reopened episodes will require paging or omitting that array in a future v2 endpoint.
  * On tiny MVP tables, PostgreSQL may still prefer sequential scans over the `0002` indexes until row counts grow.
  * Live verification of migration `0002`, `TestLivePostgresPaginationQueries` (`0.09s`), all `22` live HTTP captures (including equal-timestamp audit tie-breaking), and Experiment 013 historical record durability passed (`EV-028`, [evidence/phase7-incident-api/](evidence/phase7-incident-api/README.md)). Live **active-anomaly restart reconciliation** was subsequently verified across a graceful `SIGTERM` container restart in Experiment 014 (`EV-029`, [evidence/experiment-014/](evidence/experiment-014/README.md): `active_episodes_restored=1`, zero duplicates, normal clearance `v4→v5→v6`).
* **Revisit Trigger:** Before any non-loopback deployment (add auth/TLS/rate limiting), when adding mutation APIs (manual escalation resolution), or when Milestone 3 connects the Python investigation agent.

---

## ADR-026: Episode-Scoped Diagnostic Evidence Snapshots and Bounded Read-Only Evidence API

* **Status:** Accepted
* **Date:** 2026-12-21
* **Context:** Experiment 013 (`EV-027`), Phase 7.5 (`EV-028`), and Experiment 014 (`EV-029`) verified durable multi-rule correlation, read-only incident APIs, and graceful restart reconciliation. Before building the Milestone 3 Python LangGraph investigator (`ARCHITECTURE.md`, `ADR-002`), the Go control plane must expose a deterministic, bounded, episode-scoped retrospective evidence contract that prevents future-data leakage, preserves missing/non-finite telemetry honestly, and withholds fault-injection shortcuts.
* **Decision:**
  * Add versioned Draft 2020-12 schema [contracts/evidence-snapshot.v1.schema.json](contracts/evidence-snapshot.v1.schema.json) (`schema_version: "1.0"`) with deterministic length-prefixed SHA-256 `snapshot_id` (`evid-<64 hex>`) and per-series `citation_id` (`cit-<64 hex>`) so repeated collections over the same episode window remain stably citable.
  * Extend `services/api/internal/prometheus` with bounded `QueryRange` (`GET /api/v1/query_range`, `DefaultMaxMatrixSeries=64`, `DefaultMaxSamplesPerSeries=256`, failing closed on excess series/samples while preserving existing instant-query behavior and `NaN`/`+Inf`/`-Inf`).
  * Implement `services/api/internal/evidence.Collector` anchored strictly at the selected `anomaly_opened` event's UTC `confirmed_at` timestamp (verified to belong to the requested `incident_id`):
    * **Provisional window:** `120s` lookback ending at `opening_event.confirmed_at`, `5s` step, `60s` rate window (`MaxWindow=600s`, `DefaultMaxConcurrency=3`, `DefaultQueryTimeout=3s`, `DefaultCollectionTimeout=10s`, `DefaultMaxSamplesPerSeries=121`).
    * **Six predefined read-only queries** matching actual workload metrics (`up`, `http_requests_total`, `http_error_ratio_5xx`, `http_request_duration_seconds_bucket`, `dependency_request_duration_seconds_bucket`, `dependency_requests_total` across all 7 verified `PaymentClient` outcomes: `success`, `declined`, `timeout`, `transport_error`, `upstream_error`, `invalid_response`, `canceled`). Unexpected future outcome labels are preserved rather than silently dropped.
    * **Future-data leakage prevention:** Exclude audit events with `recorded_at > window.end` (and anomaly JSONB payloads with `confirmed_at > window.end` to close the PG microsecond vs Go nanosecond boundary) and drop any Prometheus sample strictly after `window.end`. Do **not** expose counts of excluded future events. Current storage metadata (`status`, `version`, `updated_at`, `resolved_at`, `escalated_at`) is isolated under `incident_context.current_metadata` with `is_historical_snapshot: false`.
    * **Missing-evidence & reasoning boundaries:** Absent, empty, non-finite, or invalid-domain series are never coerced to `0` or healthy. `coverage_status` (`complete`/`partial`/`unavailable`) reflects query execution success only, with an explicit `coverage_note`. `configured_topology` exposes static architecture only (no Toxiproxy API, toxic state, fault commands, or ground-truth labels). Raw workload log retrieval is explicitly recorded as `status: "deferred"` (no Docker socket mount).
  * Expose `GET`/`HEAD /api/v1/incidents/{incident_id}/evidence?opening_event_id=anom-...` reusing the existing `chaospilot_app` repository pool and `prometheus.Client` connection pool (`POST` → `405`, invalid/unknown/duplicate params → `400`, unknown or mismatched incident/episode → `404`, disabled/storage-down → `503`, Prometheus outage → `200` with `coverage_status: "unavailable"`).
* **Alternatives Considered:**
  * *Arbitrary PromQL or unrestricted time-range endpoint:* Violates least-privilege safety and allows unbounded Prometheus load.
  * *Incident-wide evidence snapshot covering all episodes at once:* Blurs distinct faults inside one long-lived incident (e.g., Exp 013 timeout vs Exp 014 latency-only on `inc-ceecf6d702b7435874fe2769cdadbaa2`).
  * *Mounting `/var/run/docker.sock` for workload logs:* Unacceptable host-level privilege escalation for an API container.
* **Trade-offs & Consequences:**
  * Reusing existing `repo` and `promClient` adds zero new dependencies, containers, or DB connections.
  * `coverage_status: "complete"` means all 6 queries ran without error — consumers **must** inspect per-item `status` and `missing_evidence`.
  * Rolling `[60s]` rate/quantile windows inside a `120s` retrospective range can blend pre-fault baseline with fault onset; raw counters remain unexposed in v1.0.
  * `current_metadata` is still live storage state (clearly flagged `is_historical_snapshot: false`).
  * **Live verified (`EV-030`, [evidence/phase8-diagnostic-evidence/](evidence/phase8-diagnostic-evidence/README.md)):** Both Exp 013 & Exp 014 live snapshots passed Draft 2020-12 schema validation (`0` errors), SHA-256 ID checks (`16/16`), repeat-fetch stability, and negative checks (`400`/`404`/`405`/`HEAD`). Follow-up fixes added millisecond truncation on `QueryRange` `start`/`end` (fixing dropped Exp 014 anchor sample) and optional `events.prior_background_events` (separating events `< window.start`). Rebuilding the running container to serve those two fixes remains pending.
* **Revisit Trigger:** When Milestone 3 connects the Python LangGraph investigator (verify real historical snapshots against Experiments 013/014 and refine window/rate parameters if needed) or when a safe read-only log collector is introduced.

---

## ADR-027: Python Investigation Service Foundation, Anti-Hindsight Context, and RCA Citation Contracts

* **Status:** Accepted
* **Date:** 2026-12-21
* **Context:** Phase 8.1 (`a7f90ca`, `EV-030`) delivered and live-verified the episode-scoped Go diagnostic evidence endpoint (`GET /api/v1/incidents/{incident_id}/evidence?opening_event_id=...`). Phase 8.2 establishes the Python 3.12 investigation plane boundary (`agents/`), strict cross-language investigation/RCA contracts, and deterministic citation validation **before** introducing LangGraph or LLM inference.
* **Decision:**
  * Build `agents/investigator/` using Python `3.12.3` in an untracked virtual environment (`agents/.venv`) with pinned dependencies: `fastapi==0.168.3`, `uvicorn==0.58.0`, `pydantic==2.14.4`, `httpx==0.29.0`, `jsonschema==4.26.0`, plus dev dependencies `pytest==9.2.0`, `pytest-asyncio==1.5.0`, `ruff==0.17.8`.
  * Define strict Draft 2020-12 contracts [contracts/investigation-request.v1.schema.json](contracts/investigation-request.v1.schema.json) (`mode: "prepare_only"`) and [contracts/rca-proposal.v1.schema.json](contracts/rca-proposal.v1.schema.json) (`assessment_status`: `supported_hypothesis`/`inconclusive`/`insufficient_evidence`, bounded `confidence.score` with `is_calibrated_probability: false`, closed `recommended_action` enum without commands/args/URLs/credentials).
  * **Exact nanosecond timestamp preservation:** Keep all UTC timestamps as validated `str` values inside Pydantic models and compare them using integer epoch nanoseconds (`parse_rfc3339_ns`) so Python `datetime` microsecond truncation never silently alters identity or cutoffs.
  * **Validated async Go client (`EvidenceClient`):** Enforces configured base URL without embedded credentials/query, strict ID regex checks before network calls, per-request + overall `asyncio.wait_for` timeouts, streaming byte cap (`2 MiB`), Draft 2020-12 schema validation, Pydantic validation, identity echo cross-check, and sanitized errors (`400`/`404`/`503`/timeout/malformed).
  * **Anti-hindsight & anti-injection context (`build_investigation_context`):** Strips `incident_context.current_metadata` (and its disclaimer line) completely, strips prior closed-episode events strictly `< window.start` (whether from `events.items` or `prior_background_events`), wraps external strings in `UntrustedText(treat_as_instructions=False)`, separates `observed_facts` / `derived_metric_summaries` / `configured_topology` / `missing_evidence` / `uncertain_observations`, and computes canonical **`evidence_content_digest`** (`sha256:...`) distinct from `snapshot_id` (scope ID ≠ content equality).
  * **Deterministic citation validation (`validate_rca_proposal`):** Enforces schema, exact incident/episode/snapshot/`evidence_content_digest` match, real `citation_id` existence, matching `query_id`/`referenced_status`, finite numeric value agreement with summary or valid samples, closed configured target allowlist, and unsafe URL/shell-pattern rejection.
* **Alternatives Considered:**
  * *Adding LangGraph + LLM API calls immediately:* Couples probabilistic reasoning bugs with boundary/contract bugs and hinders deterministic offline verification.
  * *Using Python `datetime` fields:* Truncates Go `RFC3339Nano` timestamps to microseconds, risking subtle cutoff/identity mismatches.
  * *Relying on `snapshot_id` alone for reproducibility:* `snapshot_id` encodes scope/window only; two collections with differing retained samples would share `snapshot_id` without `evidence_content_digest`.
* **Trade-offs & Consequences:**
  * **Structural citation validity ≠ semantic proof:** Validating that a `citation_id` and number exist in the snapshot prevents fabricated citations, not faulty causal reasoning — semantic accuracy awaits offline replay evaluations.
  * Loopback-only unauthenticated MVP service; no LangGraph, LLM calls, Docker socket access, or recovery execution exist yet.
* **Revisit Trigger:** Next phase adding bounded LangGraph orchestration with pluggable/mocked LLM adapter and offline replay evaluations over Experiment 010–014 fixtures.

---

## ADR-028: Bounded LangGraph Investigation Workflow and Provider Boundary

* **Status:** Accepted
* **Date:** 2026-12-21
* **Context:** Phase 8.2 (`4320151`, `EV-031`) verified live Python→Go evidence preparation (`prepared-exp013.json`, `prepared-exp014.json`), confirmed deployment of both Phase 8.1 Go fixes (`live-go-exp014-post-rebuild.json`), and added deterministic citation validation. Phase 8.3 introduces real LangGraph orchestration (`langgraph==1.3.5`, `langchain-core==1.9.6`) behind a narrow asynchronous `ModelProvider` boundary **without** calling external LLMs yet (deferred to Phase 8.4).
* **Decision:**
  * Implement `agents/investigator/graph.py` using an actual compiled `langgraph.graph.StateGraph(InvestigationState)` with explicit nodes and conditional routing:
    `fetch_evidence → prepare_context → assess_evidence → generate_proposal → validate_proposal → (done | retry | finalize_failure)`.
  * Keep deterministic stages (`fetch_evidence`, `prepare_context`, `assess_evidence`, `validate_proposal`, `finalize_failure`) completely separate from the probabilistic `ModelProvider.generate_rca(ModelRequest) -> str` interface (`provider.py`).
  * Enforce provisional execution budgets via `GraphLimits`:
    * `max_evidence_fetches=1`, `max_model_attempts=2`, `max_validation_retries=1`
    * `overall_timeout_seconds=30.0` (covering evidence fetch + graph execution + model calls via `asyncio.wait_for`)
    * `recursion_limit=12` (passed in LangGraph `RunnableConfig`; `GraphRecursionError` maps to `budget_exhausted`)
    * `max_input_bytes=256 KiB`, `max_output_bytes=64 KiB`, `max_feedback_bytes=2048`
  * Add strict compatible Draft 2020-12 contracts [contracts/investigation-execution-request.v1.schema.json](contracts/investigation-execution-request.v1.schema.json) (`mode: "investigate"`) and [contracts/investigation-result.v1.schema.json](contracts/investigation-result.v1.schema.json) (`status`: `completed`/`insufficient_evidence`/`failed`, closed `failure_reason` enum, `proposal` present **iff** `status == "completed"`).
  * Expose `POST /api/v1/investigations` alongside preserved `POST /api/v1/investigations/prepare`. When no `ModelProvider` is configured, return explicit HTTP `503` `{"error": "investigator_not_configured"}` — **never** silently fabricate fake RCA results.
  * Require non-empty `uncertainty_notes` in validated proposals when `data_sufficiency == "partial"`; skip model invocation completely on `insufficient` evidence.
* **Alternatives Considered:**
  * *Custom Python `for`-loop instead of LangGraph:* Would diverge from the project architecture (`ARCHITECTURE.md`) and skip real `StateGraph` recursion/routing verification.
  * *Wiring a real LLM SDK directly inside Phase 8.3:* Conflates orchestration bugs with provider latency, rate limits, and prompt variance.
  * *Silent fallback to a canned RCA when unconfigured:* Dangerous misrepresentation of system capability.
* **Trade-offs & Consequences:**
  * Scripted provider tests verify **orchestration, budgets, routing, and fail-closed safety only** — not semantic RCA accuracy (deferred to Phase 8.4+ offline replay evaluations).
  * Adding `langgraph` brings transitive dependencies (`langchain-core`, `langsmith`, etc.) inside `agents/.venv`; pinned `langgraph==1.3.5` keeps installs reproducible.
  * No checkpoint persistence or streaming events yet (single bounded in-memory invocation per request).
* **Revisit Trigger:** Phase 8.4 when integrating a real LLM provider implementation and running offline replay evaluations across recorded Experiment 010–014 fixtures.

---

## ADR-029: Gemini REST Adapter, Grounded Prompting, and Token/Refusal Controls

* **Status:** Accepted
* **Date:** 2026-12-21
* **Context:** Phase 8.3 (`1dbcd97`, `EV-032`) verified the bounded LangGraph workflow (`langgraph==1.3.5`) with scripted providers. Phase 8.4 implements a real Google Gemini adapter behind `ModelProvider` **without** executing live LLM calls during development or incurring API charges.
* **Decision:**
  * **Official REST endpoint over `httpx` (no extra SDK dependency):** Call `POST https://generativelanguage.googleapis.com/v1beta/models/{model}:generateContent` using the already-pinned `httpx==0.29.0` and the `x-goog-api-key` HTTP header (never `?key=` in URLs). This guarantees **zero hidden SDK retries**, zero extra transitive dependencies, strict streaming byte caps (`256 KiB`), and `asyncio.wait_for` timeout/cancellation control (even on hung async handlers).
  * **Explicit opt-in & no silent fallback:** `CHAOSPILOT_GEMINI_ENABLED=false` default. When `true`, both `CHAOSPILOT_GEMINI_API_KEY` (untracked env only) and `CHAOSPILOT_GEMINI_MODEL` (strictly regex-validated) are mandatory — no hardcoded keys, no assumed model default, and no automatic fallback to a more expensive model. Zero network calls happen on module import or when disabled (`POST /api/v1/investigations` returns explicit `503 investigator_not_configured`).
  * **Versioned grounded prompt (`prompts.py`, `PROMPT_VERSION = "rca-v1.0"`):** Explicitly instructs the model to reason solely from supplied evidence, separate observations from hypotheses, cite exact IDs/values/timestamps, provide alternative hypotheses, flag uncertainty, treat `UntrustedText` fields strictly as data (delimited inside `<<<BEGIN_UNTRUSTED_OPERATIONAL_EVIDENCE_JSON>>>` markers), keep `is_calibrated_probability: false`, and emit only closed action enums.
  * **Provider-compatible schema subset + full local validation:** Send `responseMimeType: "application/json"` with `GEMINI_RCA_RESPONSE_SCHEMA` (omitting `$schema`, `$id`, `allOf`/`if`/`then` conditional keywords for decoder compatibility), then run **100% full local validation** (`contracts/rca-proposal.v1.schema.json` Draft 2020-12 + Pydantic v2 + `validator.py`).
  * **Explicit refusal, truncation & usage handling:** Map `promptFeedback.blockReason` and safety/policy `finishReason` values (`SAFETY`, `RECITATION`, `BLOCKLIST`, `PROHIBITED_CONTENT`, `SPII`, `IMAGE_SAFETY`) to `provider_refusal`; `MAX_TOKENS` to `output_truncated`; empty responses to `provider_error`. Capture provider-reported `usageMetadata` (`promptTokenCount`, `candidatesTokenCount`, `thoughtsTokenCount`, `cachedContentTokenCount`, `totalTokenCount`) and measured monotonic `duration_ms` in `InvestigationResult.telemetry` — leaving absent counts `None` (never fabricating token counts or cost estimates). Never log API keys, auth headers, or raw provider error bodies.
* **Alternatives Considered:**
  * *Adding `google-genai` SDK:* Adds extra transitive dependencies and risks opaque internal retry policies fighting our strict 2-attempt budget and `30s` deadline.
  * *Passing `?key=` query parameter:* Risks leaking credentials into HTTP access logs and exception URLs.
* **Trade-offs & Consequences:**
  * Directly tracking REST contract fields requires explicit parsing of `candidates`/`finishReason`/`usageMetadata`, which is concise (~220 lines) and fully tested with `httpx.MockTransport`.
  * **Live verification recorded (`EV-034`, [evidence/phase8-gemini-live/](evidence/phase8-gemini-live/README.md)):** Two manual live runs with `gemini-3.5-flash-lite` completed in `1` attempt / `0` retries / `3` exact citations each (`Exp 013`: `6833.233 ms`, `25658` in / `1217` out; `Exp 014`: `4338.180 ms`, `22644` in / `1242` out). Added async-safe per-run `_RunTracker` fixing zeroed attempt counters on interrupted executions (`model_requests_initiated` vs `model_responses_completed`). Sample size `n=2` does not establish statistical accuracy, calibrated confidence, `MTTI`, or monetary cost.
* **Revisit Trigger:** After manual live runs on Experiments 013 & 014 evaluate real Gemini output quality, token usage, latency, and `responseJsonSchema` compatibility across chosen model versions.

---

## ADR-030: Durable Investigation Revisions, Frozen Evidence Split, and Lease Fencing

* **Status:** Accepted
* **Date:** 2026-12-21
* **Context:** Phase 8.4 (`4089cae`, `EV-034`) verified live Gemini RCA generation (`2/2` runs on `gemini-3.5-flash-lite`, mean `5585.7065 ms`, mean `24151.0` input tokens). Before introducing Go-to-Python orchestration (Phase 8.5.2), Phase 8.5.1 establishes the durable PostgreSQL domain and repository under Go's authoritative ownership.
* **Decision:**
  * **Two-stage split (Preparation vs. Execution):** Preparation produces a bounded frozen evidence context and canonical `evidence_content_digest` (`sha256:<64 hex>`, `exclude_none=True`, sorted compact JSON). Execution (Phase 8.5.2) will send that **exact frozen context** to Python rather than allowing Python to independently re-fetch potentially different data after the digest was computed.
  * **Composite foreign key & additive migration `0003`:** [deploy/postgres/migrations/0003_incident_investigations.sql](deploy/postgres/migrations/0003_incident_investigations.sql) adds a unique constraint on `incident_anomalies(incident_id, opening_event_id)` and enforces `FOREIGN KEY (incident_id, opening_event_id) REFERENCES incident_anomalies` on `incident_investigations`, making cross-incident anomaly references impossible at the DB layer (`23503`). Existing migrations `0001`/`0002` and historical incident rows remain untouched.
  * **Logical scope key vs. execution attempt identity:**
    * `logical_scope_key` (`lsk-<64 hex>`) hashes `(schema_version, incident_id, opening_event_id, evidence_content_digest, prompt_version, provider_name, configured_model, execution_config_digest)`.
    * `investigation_id` (`inv-<32 hex>`) uniquely identifies one execution revision/attempt.
    * Completed historical records are immutable and never overwritten; fresh runs create linked revisions (`revision`, `previous_investigation_id`, `attempt_number`). A partial unique index enforces at most one active (`QUEUED`/`RUNNING`) execution per episode.
    * Re-requesting an already `COMPLETED` scope replays the stored record (`0` duplicate paid calls) unless `AuthorizeNewRevision=true` with explicit `authorization_reason`. Rerunning after `FAILED`/`TIMED_OUT`/`UNCERTAIN` **requires explicit operator authorization** (`ErrAuthorizationRequired`).
  * **Crash safety & fencing:** Claiming `QUEUED → RUNNING` issues a 128-bit `owner_token` and `lease_expires_at`. `FinalizeInvestigation` enforces `expected_version`, exact `owner_token`, **and** active lease validity (`completedAt < lease_expires_at` plus SQL `WHERE lease_expires_at > $18`) so expired workers are rejected (`ErrLeaseExpired`) even before `ReconcileExpiredLeases` sweeps the row. Expired `RUNNING` leases reconcile to **`UNCERTAIN`** (never auto-returning to `QUEUED`), rejecting late owners and preventing blind duplicate paid LLM calls. No PostgreSQL transaction is ever held open across external HTTP/LLM calls.
  * **Frozen context digest integrity:** The database CHECK enforces structural equality `frozen_context_digest = evidence_content_digest`; byte-level SHA-256 verification against exact UTF-8 canonical JSON payload bytes is enforced in Go by `investigation.VerifyFrozenContextDigest` (Phase 8.5.2 orchestration).
  * **Honest nullable telemetry & DB guards:** Attempt counters (`evidence_fetches`, `model_requests_initiated`, `model_responses_completed`, `validation_retries`) and provider usage counts (`prompt`/`output`/`thought`/`cached`/`total`) are nullable (`NULL` = unknown/unreported, never coerced to `0`). `duration_ms` rejects negative, `NaN`, `+Inf`, and `-Inf` values at the DB layer (`23514`). A Go-to-Python transport timeout does **not** prove Gemini was never called — this design is **not** exactly-once LLM execution.
  * **Least-privilege & audit compatibility:** `chaospilot_app` receives `SELECT, INSERT, UPDATE` on `incident_investigations` (no `DELETE`/`TRUNCATE`/`DDL`); `incident_events` remains append-only (`SELECT, INSERT`). Both `server/incidents.go` and `evidence/collector.go` allowlist safe `investigation_*` audit fields without exposing prompts, keys, headers, or raw errors.
* **Alternatives Considered:**
  * *One mutable investigation row per incident:* Loses distinct episode history (e.g., Exp 013 timeout vs Exp 014 latency-only inside the same incident).
  * *Automatically re-queueing expired `RUNNING` leases:* Risks duplicate paid LLM calls when the remote request actually succeeded after lease expiry.
  * *Holding a DB row lock during the `30s` LLM call:* Exhausts the bounded `pgxpool` (`MaxConns=5`).
* **Trade-offs & Consequences:**
  * Marking expired leases `UNCERTAIN` favors cost safety over automatic retry throughput.
  * Go-to-Python HTTP orchestration, frozen evidence transport, and public investigation HTTP endpoints are intentionally deferred to Phase 8.5.2. Main DB migration `0003` is **not** applied until developer approval.
* **Revisit Trigger:** Phase 8.5.2 when wiring frozen-context Go→Python orchestration, or when implementing Milestone 4 `recovery_actions` (separate table, never coupled directly to `proposal_payload`).

---

## ADR-031: Two-Stage Frozen-Context Orchestration, Untrusted Result Validation, and Durable Investigation APIs

* **Status:** Accepted (Implementation Uncommitted Pending Review)
* **Date:** 2026-12-21
* **Context:** Phase 8.5.1 (`b3881f6`, `ADR-030`, `EV-035`) established durable storage and lease fencing in PostgreSQL. Phase 8.5.2 connects the Go control plane to Python execution strictly via a two-stage **frozen-context** protocol while enforcing zero automatic incident-driven invocation, zero blind retries on paid calls, and fail-closed validation of AI outputs.
* **Decision:**
  * **Byte-exact canonical frozen context (`frozen_context_json`):** Python's `POST /api/v1/investigations/prepare` returns `frozen_context_json` (the exact UTF-8 JSON string produced by `json.dumps(..., sort_keys=True, separators=(",", ":"), ensure_ascii=False)` with `exclude_none=True`). Go verifies `evidence_content_digest` verbatim over those raw bytes via `investigation.VerifyFrozenContextDigest` — never re-serializing JSON floats across Go/Python runtimes. A shared fixture (`contracts/fixtures/canonical-context-v1.json`) verifies byte-identical digest agreement in both languages.
  * **Structurally unreachable re-fetch during execution:** Python exposes `POST /api/v1/investigations/execute-frozen` (`contracts/investigation-execute-frozen-request.v1.schema.json`), which verifies the SHA-256 digest and scope/config metadata before invoking the model and enters a dedicated compiled LangGraph (`_frozen_graph`) starting directly at `assess_evidence`. `fetch_evidence` is unreachable and `evidence_fetches` is always `0`.
  * **Cross-language defense-in-depth:** Go (`services/api/internal/investigation/validate_result.go`) treats every Python response as untrusted input — verifying schema fields, `evidence_fetches == 0`, attempt-count consistency (`model_responses_completed <= model_requests_initiated`), closed action/target enums, `is_calibrated_probability == false`, disallowed URL/shell patterns, and every citation's existence, status, numeric value (`1e-6` tol), and UTC timestamp against the frozen context.
  * **Narrow zero-retry client & honest `UNCERTAIN` classification:** `services/api/internal/investigatorclient` blocks HTTP redirects, enforces strict streaming response caps (`2 MiB` prepare / `256 KiB` execute-frozen), performs zero automatic retries on `execute-frozen`, and classifies ambiguous post-dispatch outcomes (timeouts, lost responses, malformed/truncated JSON, unexpected `5xx`) as `UNCERTAIN` with unknown telemetry left `NULL`. Explicit pre-model `503 investigator_not_configured` / `422` responses map to definitive `FAILED` with `0` model attempts.
  * **Latest-revision authorization precedence (defect fixed):** `postgres.Repository.CreateInvestigation` now inspects the **latest** historical revision before checking `COMPLETED` scope replay, ensuring an unresolved newer `FAILED`/`TIMED_OUT`/`UNCERTAIN` revision cannot be silently masked by an older `COMPLETED` revision with the same logical scope key.
  * **Trusted PostgreSQL clock for lease fencing (review hardening):** `ClaimInvestigation`, `FinalizeInvestigation`, and `ReconcileExpiredLeases` use PostgreSQL's authoritative `clock_timestamp()` inside transactions and SQL `WHERE` clauses (`lease_expires_at > clock_timestamp()`), ignoring caller-supplied `StartedAt`/`CompletedAt`/`now` so clock skew or backdated timestamps can never extend or finalize an expired lease.
  * **Tightened untrusted-result contract bounds:** `ValidateFrozenResult` enforces `rca-proposal.v1.schema.json` array/string limits (`dependency_path <= 4` & inside configured topology, `evidence_citations <= 32`, `alternative_hypotheses <= 8`, `uncertainty_notes <= 16`, rationale strings `1..512`).
  * **Grant-only role upgrade (`--grants-only`):** `deploy/postgres/provision-app-role.sh --grants-only` updates least-privilege grants including `incident_investigations` on an existing role without requiring or rotating `CHAOSPILOT_DB_APP_PASSWORD` (and rejects nonexistent roles).
  * **Internal Compose packaging (no host port exposure):** `agents/Dockerfile` builds `chaospilot/investigator:v1` (`python:3.12-slim`, pinned `requirements.txt`, `USER 65532:65532`, BuildKit `agents/Dockerfile.dockerignore` excluding `.venv`/`.env`/`tests`). `deploy/compose.yaml` adds optional `chaospilot-investigator` under `profiles: ["investigator"]` with internal DNS (`http://chaospilot-investigator:8090` ↔ `http://chaospilot-api:8080`), zero published ports, no Docker socket/privileged mode, no `depends_on` from `chaospilot-api`, and Gemini disabled by default.
  * **Durable manual HTTP APIs & non-blocking server:** `services/api/internal/server/investigations.go` exposes `POST`/`GET`/`HEAD /api/v1/incidents/{incident_id}/investigations` and `GET`/`HEAD /api/v1/incidents/{incident_id}/investigations/{investigation_id}`. Response DTOs explicitly strip `owner_token` and `lease_expires_at`. Only `handleTriggerInvestigation` extends the per-response write deadline via `http.NewResponseController.SetWriteDeadline` so `/healthz`, `/readyz`, and read routes retain the tight `15s` `WriteTimeout`. Startup calls `ReconcileExpiredLeases` when enabled.
  * **Audit isolation:** `evidence/collector.go` excludes `investigation_*` audit events so control-plane investigation activity never contaminates historical operational evidence snapshots or digests.
* **Alternatives Considered:**
  * *Passing only `incident_id` + `opening_event_id` to Python execution:* Allows mutable evidence drift between digest calculation and model invocation.
  * *Re-serializing `InvestigationContextPayload` in Go before hashing:* Risks cross-language float formatting differences causing false digest mismatches.
  * *Global `http.Server.WriteTimeout` bump:* Unnecessarily relaxes slow-client protection on fast probe and read endpoints.
* **Trade-offs & Consequences:**
  * Unauthenticated loopback MVP — authentication/RBAC and automatic incident-driven dispatch remain deferred.
  * Not exactly-once LLM execution: timeouts and expired leases fail closed to `UNCERTAIN` requiring explicit operator authorization (`authorize_new_revision: true`).
* **Revisit Trigger:** When enabling live manual durable runs against main DB (after developer applies migration `0003` and reviews Phase 8.5.2), or before introducing automatic incident-driven dispatch in Milestone 4.

---

## ADR-032: Durable Automatic Investigation Dispatch Outbox, Correlation Suppression, Cooldowns, and Model-Call Budget

* **Status:** Accepted (Implementation Uncommitted Pending Review; Disabled by Default)
* **Date:** 2026-12-21
* **Context:** Phase 8.5.2 (`e46712a`, `EV-037`) verified manual durable Go→Python→Gemini investigations live on the 7-container Compose stack, including real upstream `HTTP 503` → `UNCERTAIN` → `409 authorization_required` → authorized `rev=2` recovery. Phase 8.6.1 builds the durable asynchronous dispatch foundation **without** enabling automatic dispatch on the running stack or implementing recovery execution.
* **Decision:**
  * **Transactional outbox inside PostgreSQL (`0004_investigation_dispatch_jobs.sql`):**
    * Three additive tables: `investigation_dispatch_jobs` (`UNIQUE (opening_event_id)`, composite FK to `incident_anomalies`), `investigation_dispatch_budget` (durable global worst-case budget across restarts), and `investigation_service_cooldowns` (durable per-service cooldowns across restarts).
    * Enqueue runs **inside the exact same transaction** as `CreateIncident` / `AttachAnomaly` when `CHAOSPILOT_AUTO_DISPATCH_ENABLED=true` (zero extra queries when `false`, preserving backwards compatibility with pre-`0004` databases). Transaction rollback leaves zero job or audit rows.
    * **No historical backfill:** Existing `incident_anomalies` episodes are never automatically enqueued when the control plane restarts or auto-dispatch is enabled.
  * **Job state machine:** `PENDING` → `DISPATCHING` (fenced by 128-bit `owner_token` + PG `clock_timestamp()` lease) → `DISPATCHED` / `FAILED` (definitive pre-model only) / `UNCERTAIN` (ambiguous post-dispatch or expired lease, **never** auto-retried, **never** returned to `PENDING`). Deterministic guards transition directly to `SUPPRESSED` with explicit reason (`correlated_recent_job`, `queue_capacity_exceeded`, `incident_not_eligible`, `anomaly_already_cleared`, `service_cooldown`, `budget_exhausted`, `authorization_required`), preserving episode-level traceability.
  * **Conservative correlation & backpressure:** Serialized via `pg_advisory_xact_lock(72408601)` inside the enqueue transaction. Suppresses redundant episodes on the same incident while another job is `PENDING`, `DISPATCHING`, or `DISPATCHED` within `CHAOSPILOT_AUTO_DISPATCH_CORRELATION_WINDOW` (default `60s`, addressing Exp 011's `5.002 s` multi-rule stagger). When active queue depth reaches `MaxQueueDepth` (default `16`), excess jobs are recorded `SUPPRESSED` (`queue_capacity_exceeded`) without blocking anomaly persistence.
  * **Worst-case budget reservation (restart-safe, automatic-dispatch scope):** Claiming a `PENDING` job reserves `max_model_attempts` (default `2`, matching `GraphLimits.max_model_attempts = 2`), not `1`, from `investigation_dispatch_budget` atomically (`FOR UPDATE`). Completed/replayed jobs release unused reservations (`consumed = reported` or `0` on replay); `UNCERTAIN` and expired leases conservatively charge the **full reserved amount** into `consumed_calls` and leave job `consumed_model_attempts = NULL`. Changing `CHAOSPILOT_AUTO_DISPATCH_GLOBAL_MODEL_BUDGET` on restart never resets or overwrites an existing DB row (startup logs a drift warning). **Scope:** `investigation_dispatch_budget` gates **automatic dispatch jobs only** — manual `POST /api/v1/incidents/{incident_id}/investigations` calls require explicit operator intent / `authorize_new_revision` and are not deducted from this budget.
  * **Lease sizing & periodic reconciliation (review hardening):**
    * `CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION` must be `>= 2 * CHAOSPILOT_INVESTIGATOR_TIMEOUT + 10s` (`85s` default for `35s` timeout) to cover `Prepare` (`35s`) + `ExecuteFrozen` (`35s`) + `FinalizeInvestigation` (`5s`) + `FinalizeDispatchJob` (`5s`) without premature lease expiry.
    * `Dispatcher.Run` sweeps expired `DISPATCHING` leases (and triggers `orch.ReconcileExpiredLeases` via `OnReconcile`) **both on startup and periodically while running** (`reconcileLoop`).
    * Startup calls `repo.VerifyDispatchSchema(ctx)` synchronously before starting `monitoring.Runner`, failing closed if migration `0004` or `chaospilot_app` grants are missing instead of risking anomaly persistence stalls.
  * **Eligibility recheck & decoupled workers:** Workers run in `services/api/internal/dispatcher`, completely separated from `monitoring.Runner`, with bounded concurrency (`1..4`, default `1`) and graceful shutdown. Before claiming, workers recheck that the incident is still eligible (not `RESOLVED`/`ESCALATED`) and the anomaly has not already cleared (`cleared_at IS NULL`). Workers reuse `investigator.Orchestrator.Trigger(...)` verbatim — zero duplicated execution logic.
  * **Audit hygiene:** `dispatch_*` audit events are allowlisted in `server/incidents.go` and excluded from historical operational evidence in `evidence/collector.go`.
* **Alternatives Considered:**
  * *In-memory Go channel queue:* Loses unclaimed jobs on restart and cannot atomically couple anomaly commits with dispatch scheduling.
  * *Kafka / Redis / Temporal:* Premature deferred infrastructure (`AGENTS.md` §2.2); PostgreSQL transactional outbox with `FOR UPDATE SKIP LOCKED` already provides durable atomicity, single-flight fencing, and budget persistence.
  * *Auto-retrying expired `DISPATCHING` leases or `UNCERTAIN` outcomes:* Risks unbounded duplicate paid Gemini calls during upstream outages (`EV-037`).
* **Trade-offs & Consequences:**
  * Conservative worst-case charging (`reserved_model_attempts`) on `UNCERTAIN` outcomes favors cost safety over squeezing maximum call throughput out of a tight budget.
  * **Operator budget adjustment procedure:** No admin HTTP endpoint or CLI is introduced for MVP simplicity. When an exhausted budget requires a controlled ceiling increase (e.g., `2 → 4` after Exp 015's upstream `HTTP 503`), the operator executes an atomic conditional SQL update via the bootstrap role verifying `max_model_calls = <prev> AND reserved_calls = 0 AND consumed_calls = <expected>` — preserving `consumed_calls` and all historical records without deleting/resetting the row, and archiving before/after rows + authorization reason.
* **Revisit Trigger:** When developer approves applying migration `0004` and running a controlled live auto-dispatch experiment, or when introducing Milestone 4 policy-gated recovery execution.

---

## ADR-033: Pure, Fail-Closed Recovery Policy Engine & Trusted-Input Boundary (Phase 9.1)

* **Status:** Accepted (Phase 9.1 Checkpointed Locally; Recovery Disabled by Default)
* **Date:** 2026-12-23
* **Context:** Phase 8.6.1 (`e1ed458`, `EV-038`–`EV-040`) closed the durable investigation and automatic dispatch foundation. Before introducing persistent recovery authorization, execution leases, or bounded actuators (Milestone 4), Phase 9.1 implements the pure deterministic policy evaluator keeping probabilistic AI strictly separated from execution authority.
* **Decision:**
  * **Pure zero-I/O Go package (`services/api/internal/policy`):** No DB access, HTTP calls, Docker socket, shell execution, or actuator code. `DefaultPolicyConfig()` fails closed (`RecoveryEnabled: false`, empty `AllowedActions`/`AllowedTargets`, `RequireApprovalByDefault: true`).
  * **Versioned decision contract ([contracts/recovery-policy-decision.v1.schema.json](contracts/recovery-policy-decision.v1.schema.json)):** Emits `policy_version: "policy-v1.0"`, length-prefixed deterministic SHA-256 `decision_id` (`pdec-<64 hex>`), outcome (`ALLOW` / `DENY` / `REQUIRE_APPROVAL`), closed machine-readable `reasons[]`, `approval_present`, and **`is_execution_authorization: false`** (always `false` for standalone evaluation).
  * **Diagnostic vs. executable separation:** `investigate_dependency`, `observe_and_verify`, and `no_action_escalate` are classified `diagnostic_only` and denied with `diagnostic_action_not_executable` — they can **never** silently turn into a restart or network mutation. Only explicit allowlisted `executable_recovery` actions (`restart_service`, `enable_circuit_breaker`) pass action checks.
  * **Trusted application state vs. untrusted AI prose:**
    * *Trusted inputs (must come from Go control plane / PostgreSQL):* `EvaluatedAt`, `Incident` (`status`, `version`), `Anomaly` (`cleared_at`), `Investigation` (`status`, `snapshot_id`, `evidence_content_digest`, `completed_at`), `Evidence` (`coverage_status` strictly ∈ `{complete, partial}`, `valid_numeric_citation_count`, `verified_citation_ids`, **`telemetry_fresh`**, **`last_telemetry_at`**), `Recovery` (`last_action_at`, `recent_actions_in_window`, `active_actions_on_service`, `active_actions_global`, `proposed_target_blast_radius`), and scope-bound expiring `OperatorApproval` (`approval_id`, `approved_by`, `approved_at`, **`expires_at`**, matching action, target, investigation ID, and incident version).
    * *Untrusted inputs (AI output, never authoritative):* `ProposalJSON`, `root_cause_summary`, `confidence.score` (explicitly **not** treated as a calibrated probability or sufficient authorization), and `recommended_action.rationale` (scanned for unsafe URL/shell patterns).
  * **Exhaustive fail-closed evaluation:** Collects **all** failing deny reasons deterministically (`recovery_disabled`, `unsupported_action`, `diagnostic_action_not_executable`, `target_not_allowlisted`, `investigation_not_completed`, `malformed_proposal`, `missing_or_invalid_evidence`, `stale_investigation`, **`stale_telemetry`**, `stale_incident_state`, `anomaly_already_cleared`, `insufficient_trusted_evidence`, `cooldown_exceeded`, `rate_limit_exceeded`, `blast_radius_exceeded`, `conflicting_active_action`). Historical cleared anomalies and **restored active anomalies lacking fresh supporting telemetry** (`MaxTelemetryAge` default `30s`) can **never** authorize live recovery. Negative `MaxActionsPerWindow` also fails closed (`rate_limit_exceeded`).
  * **Standalone evaluation ≠ atomic execution authorization:** Future Phase 9.2 transactional authorization **must** execute inside a PostgreSQL transaction locking the incident/service row (`FOR UPDATE`), re-reading current incident/anomaly/investigation state, re-running `policy.Evaluate(...)`, reserving cooldown/rate/blast-radius capacity, inserting a single-flight `recovery_actions` lease, and checking `version` + `owner_token` before any actuator executes.
* **Alternatives Considered:**
  * *Trusting LLM `confidence.score >= 0.8` to gate restarts:* Unsafe — uncalibrated heuristic confidence can be high on wrong or unsupported hypotheses.
  * *Letting Python propose shell commands or Docker API payloads:* Violates `AGENTS.md` §3.1 and §6.3.
  * *Combining policy evaluation and actuator execution in Phase 9.1:* Premature; separating pure rules enables exhaustive deterministic verification before any mutating capability exists.
* **Trade-offs & Consequences:**
  * Conservative fail-closed defaults require explicit future configuration, operator approval binding, and persistent `recovery_actions` tables before any live recovery executes.
* **Revisit Trigger:** Phase 9.2 when adding persistent `recovery_actions`, transactional execution authorization, and bounded execution leases.

---

## ADR-034: Durable Transactional Recovery Authorization & Fail-Closed Capability Registry (Phase 9.2)

* **Status:** Accepted (Phase 9.2 Checkpointed Locally; Main DB Untouched; No Executor Implemented)
* **Date:** 2026-12-23
* **Context:** Phase 9.1 (`f7d170a`, `ADR-033`, `EV-041`) established the pure, zero-I/O deterministic policy engine where standalone `policy.Evaluate(...)` decisions always carry `is_execution_authorization: false`. Before any bounded actuator can ever execute, ChaosPilot requires atomic transactional authorization with durable cooldown, rate-limit, blast-radius, single-use approval, single-flight, and append-only policy history guarantees surviving process restarts.
* **Decision:**
  * **Additive migration `0005_recovery_authorizations.sql`:** Adds supporting composite unique constraint `incident_investigations_id_inc_open_uk` plus five tables without modifying `0001`–`0004`:
    * `recovery_policy_decisions` — **append-only** (`SELECT, INSERT` only for `chaospilot_app`), immutable history of every policy verdict (`ALLOW`, `DENY`, `REQUIRE_APPROVAL`), enforcing `is_execution_authorization = FALSE` at the DB layer (`CHECK`).
    * `recovery_approvals` — scope-bound, expiring, single-use operator approvals (`UNIQUE consumed_by_action_id` linked via FK to `recovery_actions.action_id`).
    * `recovery_actions` — durable authorization and future execution lifecycle (`AUTHORIZED` → `EXECUTING` → `COMPLETED`/`FAILED`/`UNCERTAIN`, or `AUTHORIZED` → `CANCELLED`/`EXPIRED`), `UNIQUE idempotency_key`, composite FKs to both `incident_anomalies` and `incident_investigations`, strict lifecycle CHECKs, `owner_token`/`lease_expires_at` fencing columns for future executors, and partial unique indexes enforcing **single-flight** active actions per `target_component` AND per `incident_id`.
    * `recovery_service_guards` — persistent per-target cooldown and rate-limit window counters.
    * `recovery_global_guard` — persistent global `active_blast_radius` reservation (`guard_key = 'global'`).
  * **Authoritative state integrity:** Inside `AuthorizeRecovery`, `incident_investigations.proposal_payload` is locked and loaded as the authoritative proposal — caller-supplied `ProposalJSON` can never spoof or override it. Idempotency replay compares `blast_radius` and `approval_id` in addition to scope fields. Cross-incident approval lookups do not leak consumed/replay status.
  * **Canonical deadlock-free lock ordering inside `AuthorizeRecovery`:**
    1. `recovery_global_guard` (`'global'`) `FOR UPDATE` (uses PostgreSQL `clock_timestamp()` as trusted clock)
    2. `incidents` (`incident_id`) `FOR UPDATE`
    3. `incident_anomalies` (`incident_id, opening_event_id`) `FOR UPDATE`
    4. `incident_investigations` (`investigation_id`) `FOR UPDATE`
    5. `recovery_service_guards` (`target_component`) `FOR UPDATE`
    6. `recovery_approvals` (`approval_id`) `FOR UPDATE` (when provided)
    All checks, `policy.Evaluate(...)`, capability check, approval consumption, cooldown/rate/blast-radius reservation, immutable `recovery_policy_decisions` insert, `recovery_actions` insert, and append-only `incident_events` audit insert commit inside **one** PostgreSQL transaction. No DB transaction is ever held across external infrastructure execution.
  * **Fail-closed `CapabilityRegistry` (`services/api/internal/recovery`):** `NoopCapabilityRegistry` is the default and returns `false` for all actions and targets. Schema/contract presence (`restart_service`, `enable_circuit_breaker`) **never** implies runtime capability. Deterministic fake registries exist solely inside isolated tests.
  * **Additive policy reason codes:** Added `approval_already_consumed` and `capability_unavailable` to `contracts/recovery-policy-decision.v1.schema.json` and `internal/policy` so non-executable rejections record exact machine-readable audit codes.
  * **Evidence & API isolation:** `evidence/collector.go` excludes `recovery_*` audit events from historical operational evidence snapshots; both `evidence/collector.go` and `server/incidents.go` allowlist only safe metadata fields for `recovery_*` audit payloads.
* **Alternatives Considered:**
  * *In-memory mutexes for cooldown/blast radius:* Lost on restart and unsafe across multiple control-plane processes.
  * *Updating `recovery_policy_decisions` in place:* Destroys auditability of prior denials and approval failures.
  * *Implicitly assuming schema actions are executable:* Violates fail-closed safety (`AGENTS.md` §6.4).
* **Trade-offs & Consequences:**
  * Serializing on `recovery_global_guard` `'global'` intentionally trades horizontal write throughput across recovery authorizations for zero deadlocks and strict global blast-radius correctness (appropriate for rare, high-stakes MVP control-plane mutations).
* **Revisit Trigger:** When implementing the first bounded, opt-in recovery actuator and post-action SLO verification window (`VERIFYING` → `RESOLVED` vs. `ESCALATED`).

---

## ADR-035: Bounded Recovery Executor & Opt-In Toxiproxy Lab Actuator (Phase 9.3)

* **Status:** Accepted (Phase 9.3 Checkpointed Locally; Disabled by Default; Main DB Untouched)
* **Date:** 2026-12-23
* **Context:** Phase 9.2 (`2203c0d`, `ADR-034`, `EV-042`) delivered durable transactional authorization and guard reservations. Because ChaosPilot's demonstrated network faults are injected via Toxiproxy (`payment-service` proxy, managed toxic `chaospilot-latency`), restarting a workload container does not necessarily clear a fault. Phase 9.3 adds a bounded executor and one strictly opt-in lab remediation actuator without weakening AI/authorization boundaries or prematurely marking incidents `RESOLVED`.
* **Decision:**
  * **Separate typed lab action & explicit provenance (`0006_recovery_execution_and_lab_action.sql`):** Added `remove_managed_latency_toxic` (`action_category: "lab_remediation"`) and `candidate_origin` (`ai_proposal` vs. `lab_operator_candidate`), plus `lab_expected_toxic_spec`, `execution_outcome` (`confirmed_removed`, `already_absent`, `failed`, `uncertain`, `rejected_precheck`), `execution_detail`, and `recovery_verification_status` (`NOT_APPLICABLE`, `PENDING_VERIFICATION`, `VERIFIED_RECOVERED`, `VERIFICATION_FAILED`).
  * **AI boundary strictly preserved:** AI proposals can **never** directly invoke `remove_managed_latency_toxic`, and diagnostic recommendations (e.g., `investigate_dependency`) are **never** rewritten or promoted into mutations. A lab candidate requires `candidate_origin = "lab_operator_candidate"`, fresh independent read-only observation matching the exact managed toxic (`lab_fault_state_mismatch` otherwise), mandatory scope-bound expiring operator approval (even if `RequireApprovalByDefault=false`), and all normal recovery guards.
  * **Bounded executor (`services/api/internal/executor` + `postgres/recovery_exec.go`):**
    1. Short DB tx `ClaimRecoveryExecution`: locks `recovery_global_guard` → `incidents` → `incident_anomalies` → `incident_investigations` → `recovery_actions`, rechecks expiry (`clock_timestamp()`), incident/anomaly eligibility, version, and runtime capability, writes `EXECUTING` + `owner_token` + `lease_expires_at` + audit.
    2. Runs typed handler strictly **outside** any DB transaction with bounded context deadline and **zero blind retries**.
    3. Short DB tx `FinalizeRecoveryExecution`: enforces `owner_token`, `expected_version`, and unexpired `lease_expires_at` against PG `clock_timestamp()`. Releases `active_blast_radius` on `COMPLETED`/`FAILED`; conservatively **retains** `active_blast_radius` on `UNCERTAIN`.
    4. `ReconcileExpiredRecoveryLeases` transitions expired `EXECUTING` rows → `UNCERTAIN` without automatically re-executing side effects.
  * **Controlled Toxiproxy lab actuator (`services/api/internal/actuator`):** Disabled by default (`Enabled: false`); fixed configured base URL (redirects refused); fixed allowlisted proxy (`payment-service`); read-only `InspectManagedLatencyToxic`; `RemoveManagedLatencyToxic` performs read-before-write (rejects disabled proxies and toxic config mismatches, preserves unrelated toxics), at most **one** bounded `DELETE`, and read-after-write verification. `restart_service` and `enable_circuit_breaker` remain unavailable.
  * **Execution ≠ recovery verification:** Completing `remove_managed_latency_toxic` sets `recovery_actions.status = 'COMPLETED'` and `recovery_verification_status = 'PENDING_VERIFICATION'` — it **never** marks the parent incident `RESOLVED` (deferred to Phase 9.4).
  * **Explicit limitations:**
    * DB ownership fencing prevents stale workers from overwriting database state; it does **not** guarantee mathematical exactly-once execution for remote HTTP side effects.
    * Toxiproxy's HTTP API exposes no ETags/CAS on `DELETE /proxies/{proxy}/toxics/{name}`; read-before-write and read-after-write reduce but cannot eliminate out-of-band concurrent modification races.
* **Alternatives Considered:**
  * *Executing Toxiproxy HTTP calls inside a PostgreSQL transaction:* Unsafe (holds locks across slow/hanging network I/O).
  * *Adding Docker socket access or `restart_service` for Toxiproxy faults:* Violates least privilege and fails to remove proxy-level faults.
  * *Auto-retrying timed-out `DELETE` calls:* Risks masking concurrent out-of-band mutations and violates zero-blind-retry semantics.
* **Revisit Trigger:** Phase 9.4 when implementing post-action telemetry verification windows (`VERIFYING` → `RESOLVED` vs. `ESCALATED`) and the controlled live end-to-end experiment.

---

## ADR-036: Durable Post-Action Recovery Verification & Controlled Runtime Integration (Phase 9.4)

* **Status:** Accepted (Phase 9.4 Implemented & Verified Live via Operator-Approved Experiment 019; Disabled by Default)
* **Date:** 2026-12-23
* **Context:** Phase 9.3 (`7d71182`, `ADR-035`, `EV-043`) established that completing an external actuator action (`confirmed_removed`) does **not** prove the incident recovered. Phase 9.4 adds a durable, restart-resilient post-action verification state machine, legitimate incident lifecycle progression, and minimal opt-in runtime endpoints so a developer-executed Experiment 017 can exercise the full recovery loop safely.
* **Decision:**
  * **Additive migration `0007_recovery_verifications.sql`:**
    * `recovery_verifications` — one row per `recovery_actions.action_id` (`PENDING` / `IN_PROGRESS` / `VERIFIED_RECOVERED` / `VERIFICATION_FAILED` / `INSUFFICIENT_EVIDENCE` / `UNCERTAIN`), persisting thresholds, `consecutive_healthy`, `consecutive_unhealthy`, `last_eval_time`, `last_sample_timestamp`, and an unresettable `deadline_at`. DB `CHECK` enforces **`measurement_starts_at >= action_completed_at + lookback_window_seconds`** (`60s` default) so rolling pre-action Prometheus samples can never certify recovery.
    * `recovery_verification_observations` — **append-only** (`SELECT, INSERT` only for `chaospilot_app`), storing every evaluated observation, underlying scrape timestamp, classification, reason codes, and measured values.
  * **Deterministic evaluator (`services/api/internal/verifier`):** Reuses `telemetry.Snapshot` and `detection` recovery thresholds (`p95 <= 0.3s`, `5xx <= 0.05`, `min_requests >= 10`, `max_sample_age = 15s`, `3` consecutive distinct fresh scrapes, plus `payment-service` dependency health checks for `order-service`). Pre-window, duplicate, missing, non-finite, stale, or low-traffic samples never increment `consecutive_healthy`.
  * **Legitimate incident lifecycle integration:** No past lifecycle events are fabricated and `incident.CanTransition` is never bypassed. In the integrated runtime flow (`AdvanceIncidentState: true`): `OPEN -> INVESTIGATING` (real completed investigation exists), `INVESTIGATING -> RECOVERY_PENDING` (on `AuthorizeRecovery`), `RECOVERY_PENDING -> RECOVERING` (on `ClaimRecoveryExecution`), `RECOVERING -> VERIFYING` (on `COMPLETED` execution + creates `recovery_verifications`), `VERIFYING -> RESOLVED` (only on `VERIFIED_RECOVERED` with zero conflicting/new active anomalies), or `VERIFYING -> ESCALATED` on failure/conflict/expiry. Anomaly clearance, actuator completion, and incident resolution remain strictly separate concepts.
  * **Minimal controlled runtime wiring (disabled by default):** `CHAOSPILOT_RECOVERY_ENABLED=false`, `CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED=false`; **zero automatic recovery invocation**. Mutating `POST /api/v1/incidents/{incident_id}/lab-recoveries` requires constant-time match of `X-ChaosPilot-Operator-Token` against `CHAOSPILOT_RECOVERY_OPERATOR_TOKEN` (min 24 chars, never logged), strict typed JSON (no arbitrary commands/URLs/actions), fresh live telemetry, current-episode `COMPLETED` investigation, independent read-only Toxiproxy match, and single-use approval. Read-only `GET`/`HEAD` endpoints expose recovery actions, verification state, and immutable observations (stripping `owner_token`/`lease_expires_at`).
  * **MVP auth limitation:** A single shared environment token protects the local `127.0.0.1`-bound MVP endpoint; production deployments require full RBAC/OIDC, TLS, per-operator identity auditing, and approval separation of duties.
* **Alternatives Considered:**
  * *Certifying recovery immediately after `DELETE` returns `204`:* Unsafe — does not prove the service recovered or that another fault isn't active.
  * *Skipping `measurement_starts_at` clean window:* Allows pre-action healthy/mixed rolling averages or a single lucky sample to falsely resolve incidents.
  * *Allowing unauthenticated `approved_by` fields:* Violates `AGENTS.md` §6.5; requires constant-time operator token verification.
* **Revisit Trigger:** Live Experiment 019 (`EV-046`) subsequently verified the full operator-approved flow (`OPEN → INVESTIGATING → RECOVERY_PENDING → RECOVERING → VERIFYING → RESOLVED`, `v23`, `12` `PRE_WINDOW_IGNORED` + `3` `QUALIFYING_HEALTHY`, `19.847 ms` actuator, `70.275 s` verification, `155.290 s` inject-to-resolved); runtime flags were returned to `false`. Revisit for RBAC/OIDC, additional workload actuators, and repeatable multi-run `MTTR`/rejection evaluations.

---

## ADR-037: Configurable Layered Investigation Timeout Budgets & Isolated Preparation Deadline (Phase 9.5)

* **Status:** Accepted (Phase 9.5 Finalized; Disabled-by-Default Recovery Preserved)
* **Date:** 2026-12-23
* **Context:** Experiment 017 (`inv-468cdee3...`, `gemini-3.5-flash-lite`) failed with upstream `HTTP 503` → `UNCERTAIN`. After switching both Go and Python to `gemini-3.1-flash-lite`, authorized revision `2` (`inv-28efba7d...`) succeeded in `5982.647 ms` reusing the frozen evidence digest, while Experiment 018 (`inv-1a4b7a62...`) timed out at `15028.63 ms` with zero upstream HTTP response logged because `CHAOSPILOT_GEMINI_TIMEOUT_S=15.0` fired client-side. Auditing the full timeout stack uncovered two latent hierarchy defects:
  1. `agents/investigator/app.py` left `GraphLimits.overall_timeout_seconds` hardcoded to `30.0s`, which would prematurely kill a `45s` Gemini provider call.
  2. `services/api/internal/investigator/orchestrator.go` reused `cfg.Timeout` for both `/prepare` (read-only evidence fetch) and `/execute-frozen` (paid LLM call), while `cmd/api/main.go` set HTTP `triggerTimeout = cfg.InvestigatorTimeout + 15s` — meaning a slow `/prepare` + `/execute-frozen` could hit the outer write deadline before finalization, and `config.go` previously enforced `AutoDispatchLeaseDuration >= 2*InvestigatorTimeout + 10s` rather than the true sum.
* **Decision:**
  * **Separate `/prepare` timeout from Gemini execution timeout:** Added `CHAOSPILOT_INVESTIGATOR_PREPARE_TIMEOUT` (`DefaultInvestigatorPrepareTimeout = 15s`, max `60s`) to `services/api/internal/config` and `investigator.Config.PrepareTimeout` (defaults to `Timeout` if unset in direct unit callers). `/execute-frozen` continues using `CHAOSPILOT_INVESTIGATOR_TIMEOUT` (max `120s`).
  * **Configurable Python workflow & retry budgets:** Added `CHAOSPILOT_INVESTIGATOR_WORKFLOW_TIMEOUT_S` (default `35.0`, max `120.0`), `CHAOSPILOT_INVESTIGATOR_MAX_MODEL_ATTEMPTS` (default `2`, range `1..4`), and `CHAOSPILOT_INVESTIGATOR_MAX_VALIDATION_RETRIES` (default `1`, strictly `< max_model_attempts`) in `agents/investigator/config.py`, and wired them into `GraphLimits` inside `app.py`. When `CHAOSPILOT_GEMINI_ENABLED=true`, config validation enforces `workflow_timeout_seconds >= gemini_timeout_seconds * max_model_attempts`, and `gemini_timeout_seconds` accepts `(0, 60]`.
  * **Fail-closed Go timeout/lease validation (`MinInvestigatorLeaseMargin = 10s`):**
    * `InvestigatorLeaseDuration >= InvestigatorTimeout + 10s`
    * `AutoDispatchLeaseDuration >= InvestigatorPrepareTimeout + InvestigatorTimeout + 10s` (exact non-multiplying bound matching the separated `/prepare` phase)
    * HTTP handler `triggerTimeout = InvestigatorPrepareTimeout + InvestigatorTimeout + 15s` (covers prepare + execute + DB finalization).
  * **Recommended `45s` `gemini-3.1-flash-lite` Compose profile (opt-in via untracked `deploy/.env`):**
    * `CHAOSPILOT_INVESTIGATOR_HTTP_TIMEOUT_S=5.0` → `CHAOSPILOT_INVESTIGATOR_OP_TIMEOUT_S=12.0` → `CHAOSPILOT_INVESTIGATOR_PREPARE_TIMEOUT=15s`
    * `CHAOSPILOT_GEMINI_TIMEOUT_S=45.0` (`max_model_attempts=2`, `max_validation_retries=1`) → `CHAOSPILOT_INVESTIGATOR_WORKFLOW_TIMEOUT_S=95.0` → `CHAOSPILOT_INVESTIGATOR_TIMEOUT=105s` → `CHAOSPILOT_INVESTIGATOR_LEASE_DURATION=120s` → HTTP write deadline `135s` → `CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION=145s`.
  * **Zero blind retries & unchanged safety gates:** `ProviderTimeoutError` and upstream `HTTP 5xx` errors still fail closed without automatic retries. Policy rules, approval gates, recovery defaults (`false`), and auto-dispatch budget (`4/0/4`) remain unchanged.
* **Alternatives Considered:**
  * *Adding automatic retries on Gemini timeouts:* Risks duplicate paid calls and masks slow/degraded upstream behavior.
  * *Raising only `CHAOSPILOT_GEMINI_TIMEOUT_S` to `45s`:* Would silently fail at the hardcoded `30s` `GraphLimits` ceiling and starve Go lease/write deadlines.
  * *Keeping `2*InvestigatorTimeout` for auto-dispatch lease:* Over-allocates lease duration (`220s` for `105s` timeout) when `/prepare` is bounded separately at `15s`.
* **Trade-offs & Consequences:**
  * Longer timeouts keep manual trigger HTTP connections open up to `135s` in the worst case (`prepare` + `2` slow model attempts), though monitoring cycles continue unaffected on separate goroutines and DB transactions are never held during network I/O.
  * Increasing `max_model_attempts=2` with a `45s` timeout covers one validation retry on malformed output; worst-case paid latency rises accordingly.
* **Revisit Trigger:** After live end-to-end controlled recovery verification (`Experiment 019`). Post-deployment historical validation (`inv-067e7321e44081fa3827ba78db3bed40`, Experiment 018 `rev=2`) returned `HTTP 201` `COMPLETED` in `3215.527 ms` reusing the frozen evidence digest (`sha256:908e3a21...`) with changed `execution_config_digest` (`sha256:e4998f1e...` → `sha256:f7f8d49f...`). Because `3215.527 ms` is below the prior `15s` limit, that run does **not** prove the longer `45s` timeout caused the success — only that the hardened timeout hierarchy executes cleanly end-to-end.

---

## ADR-038: Read-Only Per-Episode Reliability Reporting Without New Migrations (Phase 10.3.1)

* **Status:** Accepted (Phase 10.3.1 Live-Verified Checkpoint; Zero Migrations)
* **Date:** 2026-12-24
* **Context:** ChaosPilot persists complete anomaly episodes (`0001`), immutable audit events (`0001`), investigation revisions (`0003`), automatic dispatch jobs (`0004`), policy decisions & recovery actions (`0005`–`0006`), and post-action verifications (`0007`), but lacked a deterministic HTTP summary API exposing per-episode lifecycle timings without conflating distinct concepts or fabricating unavailable ground-truth metrics.
* **Decision:**
  * **Episode-scoped endpoint:** `GET`/`HEAD /api/v1/incidents/{incident_id}/reliability?opening_event_id=anom-...` (`contracts/reliability-report.v1.schema.json`, Draft 2020-12). Requires `opening_event_id` so long-lived incidents (e.g., `inc-ceecf6d7...` spanning 9 episodes) never silently aggregate unrelated episodes.
  * **Zero new migrations & single MVCC snapshot:** `postgres.GetEpisodeReliabilityReport` executes inside `pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}` across existing tables with `LIMIT 101` bounds (`MaxReportItems = 100`), explicit `truncated` boolean, and per-collection `truncation` flags (`investigations`, `dispatch_jobs`, `recoveries`). The investigations query `LEFT JOIN`s `investigation_dispatch_jobs` (guaranteed `UNIQUE` per `opening_event_id`, so zero row multiplication) so truncation never mislabels automatic investigations as `manual`.
  * **Pure builder & strict metric semantics (`services/api/internal/reliability`):**
    * `breach_confirmation_ms = confirmed_at - first_observed_at` (explicitly **not** fault onset → detection / TTD).
    * `active_duration_ms = cleared_at - confirmed_at` (anomaly clearance is **not** incident resolution).
    * Investigation revisions stay individually attributable; `model_workflow_duration_ms`, `wall_clock_duration_ms` (`requested_at -> completed_at`), `started_to_completed_ms`, and dispatch `queue_wait_ms` / `total_dispatch_ms` are kept strictly distinct. When `dispatch_jobs` is truncated and an investigation has no SQL-joined dispatch record, `dispatch_mode` reports `"unknown"` (never `"manual"`). Jobs with `investigation_id == null` stay in `unlinked_dispatch_jobs[]`, while linked jobs whose investigation is absent from the bounded slice stay deterministically in `unmatched_linked_dispatch_jobs[]`.
    * `verification.incident_resolved_at` is **always `null`** in schema `1.0` because neither `incidents` nor `lifecycle_transition(RESOLVED)` audit events persist an explicit `action_id` or `verification_id` (and `recovery_verification_completed` omits `verification_id`). Timestamp proximity alone is never treated as proof of causal resolution attribution (`incident_resolution_reason: "causal_resolution_linkage_not_persisted"` when both incident is `RESOLVED` and verification is `VERIFIED_RECOVERED`); top-level `incident.resolved_at` remains exposed separately as current incident metadata.
    * `external_ground_truth` (`fault_injected_at` as a nullable RFC 3339 timestamp — **not** a duration — plus `ttd_ms`, `ttr_ms`, `mttd_ms`, `mttr_ms`) is **always** explicitly `null` with documented `unavailable_reason` values because fault-injection timestamps are external ground truth and single-episode reports are never statistical averages.
    * Invalid timestamp ordering (negative durations) or non-finite/negative persisted durations yield `value_ms: null` with explicit `unavailable_reason` (`"invalid_timestamp_ordering"` / `"invalid_persisted_duration"`) rather than hiding valid persisted rows or returning fabricated zeros or negative numbers.
* **Alternatives Considered:**
  * *Adding a materialized `incident_reliability_metrics` table (migration `0008`):* Deferred — all source fields already exist in normalized tables with immutable audit rows; deriving on read avoids dual-write drift and unnecessary schema churn.
  * *Aggregating at the `incident_id` level only:* Rejected — mixes unrelated episodes and recovery attempts across long-lived incidents.
  * *Accepting caller-supplied `fault_injected_at` query params:* Deferred — prevents unverified external inputs from masquerading as persisted system ground truth.
* **Trade-offs & Consequences:**
  * Read-only API requires one `REPEATABLE READ` transaction touching up to 6 indexed tables; appropriate for low-volume diagnostic reads (`100`-item cap per collection).
  * Does not expose multi-episode/cross-incident statistical aggregates (`MTTD`/`MTTR`), which remain deferred until a dedicated benchmark harness exists.
* **Revisit Trigger:** When rebuilding `chaospilot-api` for live verification against Experiment 019 & 020 records, or if cross-incident statistical reporting is explicitly scheduled.

---

## ADR-039: Standard-Library Reproducible Experiment Runner With Strict Per-Trial Semantics (Phase 10.3.2)

* **Status:** Accepted (Phase 10.3.2 Checkpointed `fb7edfa` & Live-Verified in `EV-051`; Phase 10.4.1 v2.0 Checkpointed; Live `timeout_3000ms`/`disconnect` Verification Pending)
* **Date:** 2026-12-24
* **Context:** Controlled fault-injection experiments (Exp 019–020) previously required manual sequencing of Bash utilities, ad-hoc timestamp recording, and manual evidence collection — causing occasional evidence overwrites and manual reconciliation effort.
* **Decision:**
  * **Single stdlib Python CLI (`scripts/experiment_runner.py`):** Zero new runtime dependencies. Reuses existing `fault-status.sh`, `fault-inject.sh`, `fault-clear.sh`, `generate-traffic.sh`, and read-only HTTP APIs (`/readyz`, `/api/v1/targets`, `/api/v1/incidents`, `/anomalies`, `/reliability`, `/api/v1/query_range`) without duplicating detection or incident correlation logic.
  * **Fail-closed safety defaults:** Dry-run by default (zero mutations/directories); explicit `--execute` required; loopback-only URL allowlist (`127.0.0.1`, `localhost`, `::1`); single allowlisted scenario (`latency_1000ms`); local POSIX `flock` prevents concurrent runs; refuses to overwrite existing evidence directories; refuses execution if any safety flag (`CHAOSPILOT_AUTO_DISPATCH_ENABLED`, `CHAOSPILOT_RECOVERY_ENABLED`, `CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED`) is not `"false"`, if Toxiproxy is disabled or has existing toxics, or if any active unresolved anomaly episode exists (historical `OPEN` incidents with `0` active episodes are allowed).
  * **Incremental manifest & targeted inspect-first cleanup:** Writes `manifest.json` atomically after every phase transition so interrupted/failed runs are retained and classified rather than silently excluded or retried. Because `fault-clear.sh` removes all `chaospilot-*` toxics broadly, automated cleanup never calls `fault-clear.sh` or `--enable-proxy`: it inspects `fault-status.sh --json` first, validates exact `name=chaospilot-latency`, `type=latency`, `stream=downstream`, `latency=1000`, `jitter=0`, and `toxicity=1.0`, refuses mutation with exit `20` (`OPERATOR_INTERVENTION_REQUIRED`) on mismatch/disabled/unreachable state, and otherwise issues one targeted `DELETE /proxies/payment-service/toxics/chaospilot-latency` while preserving all other toxics (including unrelated `chaospilot-*` toxics). Matching configuration alone cannot prove ownership against concurrent out-of-band modifications. Traffic runs in its own POSIX process group (`start_new_session=True`) so cleanup terminates the entire owned subprocess tree. `experiment_id` rejects `..`, `/`, `\`, trailing `.`, NUL, symlinks, and any resolved path escaping `evidence_root`.
  * **Strict per-trial metric semantics:** Separates `fault_inject_begin_at` and `fault_inject_end_at`; reports `ttd_from_inject_end_ms`, `ttd_from_inject_begin_ms`, `first_observed_to_confirmation_ms`, `fault_duration_ms`, `fault_removal_to_clearance_ms`, and `active_anomaly_duration_ms` with `incident_resolution_claimed: false` and `is_statistical_average: false`. Ground-truth timestamps stay in `manifest.json`/`summary.json`, never fabricated in the reliability API.
  * **Traffic-evidence provenance & graceful shutdown (`generate-traffic.sh`, `experiment_runner.py`):** Experiment 021 revealed that `SIGTERM` terminated `generate-traffic.sh` (`rc=-15`) before emitting its summary footer. `generate-traffic.sh` now traps `TERM`/`INT` with an interruptible sleep and skips logging killed in-flight `curl` calls as fake transport errors, emitting its complete summary footer on graceful stop (bounded `5s` escalation to `SIGKILL` remains intact). `parse_traffic_summary()` distinguishes `"script_summary"`, `"derived_from_records"` (`elapsed_s`/`effective_rps` remain `null` — never fabricated; coarse timestamp-span rate labeled separately), and `"unavailable"`, tracks duplicates/malformed lines/`Terminated` markers, and separates execution outcome (`status: "COMPLETED"`) from `evidence_completeness` (`"complete"` / `"partial"`). `duration_ms()` uses integer nanosecond parsing (`parse_utc_ns`) to eliminate microsecond truncation drift against Go/PostgreSQL timestamps.
* **Alternatives Considered:**
  * *Extending Bash scripts into an orchestrator:* Rejected — structured state tracking, atomic JSON manifests, signal-safe cleanup state machines, paginated API polling, and deterministic mocked unit testing are substantially clearer and safer in stdlib Python.
  * *Automatically enabling recovery/budgets or starting Compose:* Rejected — violates explicit operator approval gates and could trigger unintended paid LLM calls or infrastructure mutations.
* **Trade-offs & Consequences:**
  * Best-effort cleanup cannot run after `SIGKILL`, OOM kill, or host power loss; local `flock` cannot prevent out-of-band Toxiproxy modifications.
  * Initial scope supports `latency_1000ms` only; `timeout` and `disconnect` scenarios remain deferred until the first live runner execution is verified.
* **Revisit Trigger:** After operator-executed live `timeout_3000ms` and `disconnect` runner trials (`Experiment 023` / `024`), or if multi-trial statistical harness aggregation is explicitly scheduled.
* **Phase 10.4.1 Extension (Runner `v2.0`, Summary Schema `2.0`, Checkpointed; Live Timeout/Disconnect Verification Pending):**
  * Exactly three allowlisted scenarios: `latency_1000ms` (`http_p95_latency`), `timeout_3000ms` (`http_p95_latency`, `http_error_ratio_5xx`), and `disconnect` (`http_error_ratio_5xx`). Arbitrary proxy targets, toxic names, shell commands, and tampered scenario configs are rejected.
  * Multi-rule detection keeps the fault active until **all** expected rules open or `detection_timeout_s` expires, records per-episode correlation & `opening_stagger_ms`, preserves partial/unexpected/duplicate outcomes, and tracks clearance independently per episode. Archived `v1.0` summaries (`evidence/experiment-021/`, `evidence/experiment-022/`) are never rewritten.
  * Safe `disconnect` cleanup inspects the proxy before re-enabling, requires unchanged `name`/`listen`/`upstream` identity **and zero toxics of any kind** (matching the clean preflight snapshot). If **any** unexpected toxic (managed or unrelated) has appeared, it is preserved untouched and restoration is refused with exit `20` (`OPERATOR_INTERVENTION_REQUIRED`). Explicitly documents that Toxiproxy lacks atomic compare-and-swap (CAS) semantics.
  * Phase-segmented traffic evaluation (`baseline`, `fault`, `post_fault`, `ambiguous_boundary`) models each record's execution interval `[ts_floor, ts_floor+999.999999ms+latency_ms]` (matching `generate-traffic.sh`'s whole-second request-initiation timestamp semantics) so requests crossing injection/removal boundaries are classified as `ambiguous_boundary` rather than misassigned; expected fault-period `504`/`502` responses are not misclassified as infrastructure failures while baseline traffic must remain healthy.

---

## ADR-040: Read-Only Next.js Operational Dashboard With Server-Side Loopback Boundary (Phase 11)

* **Status:** Accepted (Patched `15.5.31` / `19.1.10` & Security-Hardened; Live-SSR-Verified; Uncommitted for Visual Review)
* **Date:** 2026-12-26
* **Context:** ChaosPilot's Go control plane exposes read-only incident, anomaly episode, audit event, investigation, evidence snapshot, and reliability report APIs, plus gated recovery endpoints (`HTTP 503` when `CHAOSPILOT_RECOVERY_ENABLED=false`). Operators needed a professional, dark-themed SRE console to inspect real persisted incidents without introducing mock data, browser-exposed credentials, mutation surfaces, or backend redesign.
* **Decision:**
  * **Stack (`frontend/`):** Next.js `15.5.31` (latest 15.x Maintenance LTS security release, upgraded from initial `15.3.2`; App Router, `force-dynamic` Server Components), React `19.1.10` (upgraded from `19.1.0` to patch `CVE-2025-55182`), `eslint-config-next` `15.5.31`, strict TypeScript `5.8.3`, Tailwind CSS `3.4.17`, `postcss` `8.5.35` (upgraded from `8.5.3`), Recharts `2.15.3`, `lucide-react` `0.511.0`, and Vitest `3.1.4` + Testing Library, with pinned local dependencies (`package-lock.json`) running on per-user `nvm` Node.js `v22.24.0` inside WSL2.
  * **Strict read-only, server-side loopback boundary:** All control-plane HTTP calls live exclusively in `frontend/src/lib/chaospilot-api.ts` guarded by `import "server-only"`. `CHAOSPILOT_API_URL` is validated at runtime to allow `http:`/`https:` loopback origins only (`127.0.0.1`, `localhost`, `::1`), rejecting embedded credentials, non-root paths, query strings, fragments, and external hosts without echoing raw invalid URLs into error messages. Request paths are validated against leading `//`, backslashes, control characters, and cross-origin resolution. `fetch()` enforces `method: "GET"`, `cache: "no-store"`, **`redirect: "error"`** (rejecting unexpected 3xx redirects), and an `8s` timeout. `next.config.ts` sets `poweredByHeader: false` and `images: { unoptimized: true }`. Both `dev` and `start` bind strictly to `-H 127.0.0.1 -p 3000`. Zero `NEXT_PUBLIC_*` tokens, zero `CHAOSPILOT_OPERATOR_TOKEN`, zero DB credentials, and zero mutation buttons exist in the frontend.
  * **Honest representation & graceful degradation:**
    * Control-plane `/readyz` is explicitly labeled API readiness only — **not** workload health.
    * Topology renders the static configured path (`order-service → toxiproxy → payment-service`) with persisted active-anomaly counts and explicitly states live workload/proxy telemetry is unavailable via the current Go API.
    * Missing/null durations and external `TTD`/`TTR`/`MTTD`/`MTTR` render as `Unavailable` (never `0`).
    * AI RCA proposals explicitly display uncalibrated confidence (`is_calibrated_probability=false`) and state supported hypotheses are **not** confirmed root causes; recommended actions are labeled advisory only.
    * Four recovery milestones (`Anomaly Cleared`, `Actuator Completed`, `Verified Recovery`, `Incident Resolved`) are rendered separately; unpersisted causal resolution linkage renders as `Null (not persisted)`.
    * `RecoveryReliabilityView` uses `/reliability` as its primary source and degrades cleanly when `/recovery-actions` returns `HTTP 503` while recovery persistence is disabled.
* **Alternatives Considered:**
  * *Client-side browser fetches directly to Go API:* Rejected — would require CORS expansion and risk exposing backend topology/future auth tokens in browser code.
  * *Adding a backend proxy/BFF or expanding Go API for live Prometheus/Toxiproxy status:* Deferred — violates Phase 11 minimal-scope discipline; static topology with honest unavailability notices keeps the Go control plane untouched.
  * *Running `npm audit fix --force` to jump to Next.js 16.x:* Rejected — breaking major-version upgrade outside the requested 15.x maintenance line.
* **Trade-offs & Consequences:**
  * Live workload health, Prometheus scrape status, and live Toxiproxy proxy state are not displayed on `/`.
  * **Resolved advisories:** Upgrading `next` (`15.3.2` → `15.5.31`) and `react`/`react-dom` (`19.1.0` → `19.1.10`) eliminated all direct Next.js critical/high CVEs (including `CVE-2025-66478` / `CVE-2025-55182` and subsequent 2026 15.x patches). Direct devDependency `postcss` (`8.5.3` → `8.5.35`) is patched.
  * **Remaining `npm audit --omit=dev` (3: 1 moderate, 2 high, 0 critical):** `node_modules/next/node_modules/postcss` (`high`, bundled inside `next@15.5.31`, fixable only via breaking `next@16.5.3`; processes static build-time repo CSS only), `next@15.5.31` (`moderate`, transitive from bundled `postcss`), and `sharp` (`high`, optional image-optimization dep; `images.unoptimized: true` disables Next.js Image Optimization API). **Remaining dev-only (5):** `vitest@3.1.4`/`tinypool`/`@vitest/mocker` and `jsdom@26.1.0`/`parse5` (test-time only, never executed in production).
  * Visual browser inspection/screenshots remain pending because `chrome_devtools` MCP tools were unavailable in the current session.
* **Revisit Trigger:** Before any non-loopback deployment (evaluate Next.js 16.x LTS migration, `sharp` patch, and auth), or when a milestone explicitly adds live workload/proxy telemetry or operator mutation workflows.

---

## ADR-041: Interactive Reliability Engineering Lab, Dual Operating Modes & Allowlisted Prometheus Boundary (Phase 11 Expansion)

* **Status:** Accepted (Implemented & Offline/SSR-Verified; Live Prometheus Integration Pending Docker WSL2 Restoration; Lab Controller Design Submitted for Review Only)
* **Date:** 2026-12-27
* **Context:** Expanding the Phase 11 read-only incident console into an interactive reliability engineering laboratory and educational platform (Operations Center, Chaos Playground, Experiment Library with timeline replays, explainable AI/recovery workflow stepper, 9-module Reliability Academy, and 10-node Architecture Explorer) without sacrificing strict security boundaries, factual honesty, or existing working backend/frontend code.
* **Decision:**
  * **Dual explicit operating modes (`frontend/src/lib/mode.ts`):** `CHAOSPILOT_MODE=demo` runs purely offline against curated archived evidence with zero backend requests; `CHAOSPILOT_MODE=lab` (default) queries loopback read-only Go API, Prometheus, and local runner manifests, degrading honestly to `Unavailable` when offline. Replayed evidence is always watermarked `HISTORICAL REPLAY` and never presented as live.
  * **Bounded allowlisted read-only Prometheus client (`frontend/src/lib/prometheus-client.ts`):** `import "server-only"`, loopback-only origin validation (`127.0.0.1`, `localhost`, `::1`), rejects embedded credentials/paths/queries/fragments, `redirect: "error"`, `method: "GET"`, `cache: "no-store"`, `5s` timeout, fixed 15-minute / 30s-step range window, and **11 strictly fixed PromQL queries** keyed by ID. Zero arbitrary client-provided PromQL.
  * **Read-only local runner manifest reader (`frontend/src/lib/runner-manifests.ts`):** Scans `CHAOSPILOT_RUNNER_DIR` (default `~/chaospilot-evidence/runner-runs`) with regex directory allowlisting, symlink rejection, realpath containment, and `512 KiB` per-file cap. No shell execution.
  * **Curated historical archive (`frontend/src/lib/curated-experiments.ts`):** 13 verified records sourced verbatim from `evidence/` JSON files (`Exp 006`–`022`) plus honestly labeled `exp-023-timeout-01` (`BASELINE_FAILED`, zero fault injected). No fabricated numbers.
  * **No browser mutation endpoints:** Proposed separate authenticated local lab controller documented in `frontend/LAB_CONTROLLER_DESIGN.md` for owner review before implementing any execution boundary. Public live execution remains deferred pending isolation, auth, quotas, and resource limits.
* **Alternatives Considered:**
  * *Exposing arbitrary PromQL passthrough via Next.js route handler:* Rejected — unnecessary query-injection/DoS surface; fixed allowlisted catalog covers Operations Center monitoring.
  * *Embedding subprocess shell execution in Next.js API routes:* Rejected — violates strict separation of UI and actuator control plane.
* **Trade-offs & Consequences:**
  * Live Prometheus charts and Go API panels cannot be live-verified in this session because `docker` is unavailable in WSL2 following the server restart (manual Windows Docker Desktop / WSL integration required).
  * Automated browser screenshots remain pending (`chrome_devtools` MCP unavailable).
* **Revisit Trigger:** After Docker Desktop WSL integration is re-enabled (live-verify `/` Prometheus charts against running Compose stack) and after owner review of `frontend/LAB_CONTROLLER_DESIGN.md`.

---

## ADR-042 — Separate browser simulations, recorded trials and operational snapshots

**Status** Proposed for review, implemented in the uncommitted frontend.

**Decision** Keep the new time-stepped teaching model pure and local to Playground. Use the existing curated archive for comparisons and case studies. Reload the Operations page to repeat the same bounded server-side reads. Auto-refresh is opt-in, stored per tab and skips hidden tabs. The original router refresh returned data but left the page in a pending transition in Chrome. A document reload replaces the whole snapshot at the cost of resetting keyboard focus.

**Reason** Students can vary thresholds without changing the actual detector or consuming an investigation budget. Sharing the operational refresh path preserves URL validation, PromQL restrictions and the existing read-only API contract.

**Alternatives** A second browser API would widen the trust boundary. Running the CLI in response to UI controls would change real infrastructure. Reusing simulated samples as an offline chart fallback would obscure provenance. All three were excluded.

**Trade-offs** The teaching model deliberately simplifies distributions and sampling. Comparisons cover four runs with compatible detection clocks and retain their individual limitations. Each visible auto-refresh repeats the bounded Operations queries. Revisit the interval if query load increases.
