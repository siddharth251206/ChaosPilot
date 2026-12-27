# TASKS.md — Development Roadmap & Milestones

This document tracks ChaosPilot's progressive delivery plan. Each milestone must meet its **Acceptance Criteria** with verified command/test output before moving to the next phase.

---

## Milestone 0: Foundation & Engineering Setup (Complete)

**Objective:** Establish repository structure, engineering guardrails, architecture boundaries, and testing standards before writing application code.

* [x] Inspect local environment and empty repository state.
* [x] Define monorepo layout and progressive technology rules.
* [x] Author foundational documentation (`README.md`, `AGENTS.md`, `ARCHITECTURE.md`, `DESIGN_DECISIONS.md`, `TASKS.md`, `TESTING.md`).
* [x] Relocate working Git clone from Windows OneDrive path into WSL2 Ubuntu native Linux filesystem (owner action).
* [x] Verify prerequisite toolchains in target dev environment (`git`, `go`, `python3`, `docker`, `docker compose`).

**Acceptance Criteria:**
* All 6 root documentation files exist, are internally consistent, and clearly separate MVP scope from deferred infrastructure.
* No empty directories or unapproved application/infrastructure files exist.
* Target WSL2 Ubuntu dev environment reports working `go version`, `python3 --version`, and `docker info`.

---

## Milestone 1: Observable Sample Distributed Workload & Fault Gate (MVP Base — Complete)

**Objective:** Build a minimal, realistic distributed target application and local Compose harness so failures can be injected and observed deterministically.

* [x] Add repo hygiene files (`.gitignore`, `.editorconfig`).
* [x] Implement a 2-service sample workload in `workloads/` (e.g., `order-api` calling `payment-service` over HTTP).
* [x] Instrument both services with `/healthz`, `/readyz`, structured JSON logging, and Prometheus `/metrics` (request rate, error count, latency histogram).
* [x] Add `deploy/` Docker Compose definition running the sample workload, Toxiproxy on the inter-service path, and Prometheus scraping.
* [x] Add repeatable fault-injection script/helper in `scripts/` (e.g., inject latency/timeout or downstream failure via Toxiproxy and clear it).

**Acceptance Criteria:**
* `docker compose up` starts the sample workload, Toxiproxy, and Prometheus cleanly in WSL2.
* Sending traffic to `order-api` succeeds under normal conditions and exposes expected Prometheus metrics.
* Triggering a Toxiproxy fault produces measurable error-rate / latency degradation in `/metrics` and structured logs.

---

## Milestone 2: Telemetry Collection, Anomaly Detection & Incident Manager (MVP Control Plane)

**Objective:** Build the Go control-plane service that detects abnormal behavior and manages incident lifecycles in PostgreSQL.

* [x] Define initial contracts in `contracts/` for anomaly events, incidents, and evidence snapshots. *(Anomaly event, incident, and episode-scoped diagnostic evidence snapshot v1.0 schemas complete and live-verified [`ADR-020`, `ADR-026`, `EV-030`]; post-capture Go source fixes awaiting container rebuild.)*
* [ ] Add PostgreSQL to `deploy/` Compose stack with schema migrations for `incidents`, `incident_events`, and `recovery_actions`. *(PostgreSQL `17.12-alpine3.24`, `incidents`, `incident_anomalies`, `incident_events`, `migrate.sh`, restricted app role, `pgx/v5` pool & transactional repository live-verified on isolated DBs [`EV-023`, `EV-024`]; `recovery_actions` deferred.)*
* [x] Build Go telemetry collector & deterministic anomaly detector in `services/` (rolling-window error-rate / p95 latency / health-check rules with hysteresis). *(Phase 6 detection foundation live-verified across latency [Exp 010], timeout multi-rule [Exp 011], and disconnect [Exp 012]; `contracts/`, PostgreSQL persistence, and incident correlation subsequently verified in Phase 7 [`EV-022`–`EV-029`]; Milestone 2 remains incomplete pending evidence-snapshot contract, `recovery_actions`, and lifecycle mutation APIs.)*
* [ ] Build Go incident manager with explicit state machine (`OPEN` → `INVESTIGATING` → `RECOVERY_PENDING` → `RECOVERING` → `VERIFYING` → `RESOLVED` / `ESCALATED`) and HTTP API. *(Domain state machine [`ADR-020`], PostgreSQL repository [`ADR-022`], deterministic coordinator [`ADR-023`], live persistence/correlation [`ADR-024`, `EV-027`], read-only incident HTTP APIs [`ADR-025`, `EV-028`], and live graceful active-anomaly restart reconciliation [`EV-029`] complete; mutation APIs, evidence-snapshot integration, and lifecycle progression beyond `OPEN` pending.)*
* [ ] Write unit tests for anomaly rules, deduplication, and state-machine transitions, plus integration tests against PostgreSQL.

**Acceptance Criteria:**
* Normal traffic produces zero false-positive incidents over a sustained baseline window.
* Injecting a Toxiproxy fault opens exactly one deduplicated incident in PostgreSQL within the configured detection window (TTD measured).
* Clearing the fault or transitioning state records complete timestamped audit entries in `incident_events`.

---

## Milestone 3: AI-Assisted Root-Cause Investigation (MVP Reasoning Plane)

**Objective:** Build the Python AI investigation service that inspects incident evidence via read-only tools and returns structured, schema-validated RCA proposals.

* [x] Define strict JSON/OpenAPI contract in `contracts/` for investigation requests, read-only diagnostic tool responses, and RCA proposals. *(v1.0 Draft 2020-12 schemas for `evidence-snapshot`, `investigation-request`, and `rca-proposal` complete in Phases 8.1–8.2 [`ADR-026`, `ADR-027`, `EV-030`, `EV-031`].)*
* [ ] Implement Python investigation agent in `agents/` (LangGraph workflow with bounded step/timeout budget and read-only tools querying Go control-plane metrics/logs/topology APIs). *(FastAPI foundation, async Go client, anti-hindsight context [`EV-031`], bounded `langgraph==1.3.5` `StateGraph` [`EV-032`], and opt-in Gemini REST adapter [`EV-033`, `EV-034`, `ADR-029`, `2/2` live runs verified] complete; durable Go persistence, async dispatch, and broader offline replay evals pending Phase 8.5+.)*
* [x] Enforce strict output schema validation (`affected_component`, `root_cause_summary`, `evidence_citations`, `confidence`, `recommended_action`). *(Deterministic Pydantic + Draft 2020-12 + citation/value/digest validator implemented and tested in `agents/investigator/validator.py` [`EV-031`].)*
* [ ] Build deterministic unit tests (mocked tool outputs) and an offline replay eval suite using saved incident fixtures.
* [x] Connect Go incident manager to dispatch `OPEN` incidents to the Python investigation endpoint and store RCA results in PostgreSQL. *(Durable investigation schema `0003` [`b3881f6`, `EV-035`], manual frozen-context orchestration [`e46712a`, `EV-036`, `EV-037`], and durable auto-dispatch outbox/worker `0004` [`ADR-032`, `EV-038`] verified live in Exp 015/016 [`EV-039`/`EV-040`, upstream `503` fail-closed] and **Exp 020** [`EV-047`: `job-c84f75a3...` `DISPATCHED`, `inv-14dbf0e0...` `COMPLETED`, `5963.847 ms`, budget `6/0/4→6/0/5`, `0` manual POSTs, `0` recovery actions; `PARTIAL_DEPENDENCY_PATH_CORRECT` semantic caveat]. Auto-dispatch returned to `false`.)*

**Acceptance Criteria:**
* All deterministic Python unit tests and offline replay evals pass without calling unmocked external recovery actuators.
* Given a Toxiproxy latency/outage incident on `payment-service`, the agent identifies the degraded dependency with cited metric/log evidence and outputs a valid schema response.
* Malformed or out-of-budget LLM responses fail safely without crashing the incident pipeline (incident transitions cleanly to `ESCALATED` or retries within bounds).

---

## Milestone 4: Policy-Controlled Recovery & Closed-Loop Chaos Validation (MVP Complete)

**Objective:** Close the autonomous loop safely with deterministic Go policy enforcement, bounded recovery execution, post-action verification, and reliability reporting.

* [ ] Implement deterministic Go Policy Engine (`services/`):
  * Action allowlist & target validation *(Phase 9.1 committed `f7d170a`, `ADR-033`; Phase 9.2 committed `2203c0d`, `ADR-034`; disabled by default.)*
  * Per-service cooldown & rate limiting *(Phase 9.2 durable `recovery_service_guards` & `recovery_global_guard` verified in isolated PostgreSQL `EV-042`; main DB untouched.)*
  * Blast-radius guard *(Phase 9.2 transactional reservation & expiration release verified in isolated PostgreSQL `EV-042`; Phase 9.3 retains capacity on `UNCERTAIN` outcomes.)*
  * Confidence threshold & `dry-run` vs. `auto-execute` modes *(Explicitly refuses LLM `confidence.score` as sufficient authorization; uses `ALLOW`/`DENY`/`REQUIRE_APPROVAL` with `is_execution_authorization: false`.)*
* [ ] Implement bounded recovery actuators for the sample workload (e.g., enable circuit breaker/fallback mode, restart unhealthy container/process, reset fault toggle in controlled test scenarios). *(Phase 9.3 committed `7d71182`, `ADR-035`, `EV-043`; disabled by default. `restart_service` and `enable_circuit_breaker` remain unavailable.)*
* [x] Implement post-recovery SLO verification window (`VERIFYING` → `RESOLVED` vs. `ESCALATED`). *(Phase 9.4 durable verifier, `0007`, Compose/`.env.example` wiring, gated runtime endpoints [`ADR-036`, `EV-044`], and Phase 9.5 timeout hardening [`ADR-037`, `EV-045`] verified live via operator-approved **Experiment 019** [`EV-046`: `inc-ceecf6d7...` `RESOLVED` `v23`, `12` `PRE_WINDOW_IGNORED` + `3` `QUALIFYING_HEALTHY`, `19.847 ms` actuator, `70.275 s` verification, `155.290 s` inject-to-resolved]. Runtime recovery & auto-dispatch returned to `false`.)*
* [x] Implement reliability summary endpoint/report (TTD, time to diagnose, TTR/MTTR, policy accept/reject counts). *(Phase 10.3.1 read-only per-episode endpoint `GET`/`HEAD /api/v1/incidents/{incident_id}/reliability?opening_event_id=anom-...` live-verified and checkpointed at `9256be8` [`ADR-038`, `EV-049`]; zero migrations, `REPEATABLE READ, READ ONLY` snapshot. External `fault_injected_at`/`TTD`/`TTR`/`MTTD`/`MTTR` explicitly `null`; causal resolution linkage not persisted in schema `1.0`; cross-incident aggregate/policy-count reporting deferred.)*
* [x] Implement reproducible experiment runner CLI (`scripts/experiment_runner.py`). *(Phase 10.3.2 checkpointed `fb7edfa` and live-verified in **Exp 022** [`evidence/experiment-022/`, `provenance="script_summary"`, `evidence_completeness="complete"`]. Phase 10.4.1 `v2.0` multi-scenario extension [`latency_1000ms`, `timeout_3000ms`, `disconnect`] hardened & checkpointed [`ADR-039`, `EV-052`]; live `timeout_3000ms` and `disconnect` verification pending.)*
* [ ] Implement read-only operational dashboard (`frontend/`). *(Phase 11 expanded into interactive Reliability Engineering Lab & Educational Platform [`ADR-041`, `EV-054`]: Operations Center w/ allowlisted Prometheus client, Chaos Playground w/ local runner manifests, Experiment Library w/ interactive timeline replay, incident WorkflowStepper, 9-module interactive Academy, 10-node Architecture Explorer, `lab`/`demo` modes, and `LAB_CONTROLLER_DESIGN.md`. `typecheck`/`lint`/`21/21` tests/`build`/`10/10` SSR checks PASS. **Left uncommitted for review** — live Prometheus re-check pending Docker WSL2 restoration; browser screenshots pending `chrome_devtools` MCP.)*
  * Phase 11 update — first redesign checkpointed locally at `d29dddf` (EV-055). Learn, Experiment, Monitor and Investigate updates are uncommitted for review (ADR-042). Connected Go and Prometheus verification remains open. See [browser exercises](TESTING.md#phase-11-learning-journeys-adr-042).
* [ ] Run end-to-end closed-loop chaos scenarios proving both **safe recovery** and **safe rejection** of disallowed/cooldown-violating proposals. *(Live safe recovery verified in Exp 019 [`EV-046`, operator-approved `n=1`]; **systematic fail-closed rejection suite verified offline + isolated PG** in Phase 10.2 [`EV-048`, `32/32` isolated PG checks, zero production changes, uncommitted pending review]; live main-stack rejection/escalation scenarios still pending.)*

**Acceptance Criteria:**
* End-to-end chaos tests demonstrate automated detection, AI RCA, policy approval, bounded recovery, and verified return to SLO within target TTR.
* Adversarial/unit policy tests confirm unsafe actions, unknown targets, low-confidence proposals, and cooldown violations are deterministically rejected (`fail closed`).
* Reliability metrics (TTD, diagnosis duration, TTR) are persisted and queryable per incident.

---

## Milestone 5: Post-MVP Extensions (Deferred — Trigger-Gated Only)

Each item below remains **unscheduled** until its architectural trigger in [ARCHITECTURE.md](ARCHITECTURE.md) is met and approved via a new ADR in [DESIGN_DECISIONS.md](DESIGN_DECISIONS.md):

* [ ] **Observability Expansion:** OpenTelemetry distributed tracing, Loki log aggregation, Tempo trace backend, and Grafana dashboards.
* [ ] **Coordination Cache:** Redis for distributed locks/cooldowns when running multiple control-plane replicas.
* [ ] **Event Streaming:** Kafka for high-volume telemetry decoupling and multi-consumer event replay.
* [ ] **Durable Workflows:** Temporal for long-running, multi-step escalation and human-approval workflows.
* [ ] **Cluster Orchestration:** Kubernetes deployment manifests and K8s-native recovery actuators (pod restart, rollout undo, HPA adjustment).
