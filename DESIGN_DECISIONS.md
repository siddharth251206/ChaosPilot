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