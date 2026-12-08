# ChaosPilot

ChaosPilot is an autonomous reliability engineering platform for distributed applications. Its goal is to observe distributed workloads, detect abnormal behavior, investigate incidents using AI agents, execute safe policy-controlled recovery actions, and measure recovery performance.

> **Current Phase:** Milestone 0 — Engineering Foundation & Documentation
>
> No application services, runtime dependencies, or infrastructure containers have been created yet.

---

## Vision & Closed-Loop Reliability Model

ChaosPilot models autonomous incident response as a deterministic, auditable closed loop:

1. **Observe** — Collect metrics, logs, health signals, and traces from distributed target workloads.
2. **Detect** — Identify SLO violations, error spikes, latency regressions, and dependency failures via deterministic rules.
3. **Track** — Open and manage structured incidents with state transitions, evidence timelines, and audit logs.
4. **Investigate** — Dispatch AI agents with bounded read-only diagnostic tools to form evidence-backed root-cause hypotheses.
5. **Recover (Policy-Gated)** — Validate proposed mitigations through deterministic policy rules (allowlists, cooldowns, blast-radius limits) before executing bounded recovery actions.
6. **Measure** — Track detection time (TTD), diagnosis quality, recovery time (TTR/MTTR), and post-recovery stability.

---

## MVP Scope vs. Future Extensions

ChaosPilot adopts technologies **progressively** based on concrete requirements rather than deploying a full enterprise stack on day one.

| Capability | Initial MVP Scope | Future Extensions (Deferred) |
| :--- | :--- | :--- |
| **Target Workload** | Small multi-service sample app (`workloads/`) | Real multi-cluster / production workloads |
| **Fault Injection** | Toxiproxy / controlled fault toggles | Automated continuous chaos scheduling |
| **Telemetry & Observability** | Prometheus metrics, structured JSON logs, health checks | Full OpenTelemetry traces, Loki, Tempo, Grafana dashboards |
| **Control Plane & Policy** | Go services + HTTP/JSON APIs | Multi-instance HA control plane, gRPC |
| **Persistence & Coordination** | PostgreSQL | Redis (distributed locks/caching), Kafka (event streaming) |
| **Workflow Orchestration** | Synchronous / DB-backed state machine in Go | Temporal for long-running durable workflows |
| **AI Investigation** | Python agent (LangGraph) with read-only tools & structured output | Multi-agent specialization, automated eval pipelines |
| **Runtime & Deployment** | Docker & Docker Compose | Kubernetes orchestration & K8s-native actuators |

---

## Proposed Repository Layout

Directories below will be created **only when real files are added to them** (no empty placeholder directories):

```text
ChaosPilot/
├── services/          # Go backend services (telemetry collector, anomaly detector, incident & policy engine)
├── agents/            # Python AI investigation agents, diagnostic tool adapters, offline evals
├── workloads/         # Sample distributed applications monitored and fault-injected by ChaosPilot
├── deploy/            # Docker Compose stacks, Toxiproxy & observability configs, later K8s manifests
├── contracts/         # Shared API/event schemas (OpenAPI, JSON Schema, Protobuf) across Go & Python
├── pkg/               # Shared Go internal packages (added only when 2+ services share code)
├── scripts/           # Repeatable local workflow, fault-injection, and verification scripts
├── docs/              # Supplementary runbooks, diagrams, and split ADRs when root docs outgrow one file
├── README.md          # Project overview, vision, and navigation
├── AGENTS.md          # Engineering rules and guardrails for AI coding agents
├── ARCHITECTURE.md    # System architecture (MVP vs. future extensions) and trade-offs
├── DESIGN_DECISIONS.md# Architecture Decision Records (ADRs) and rationale
├── TASKS.md           # Phased milestones and objective acceptance criteria
└── TESTING.md         # Testing strategy, verification hierarchy, and reliability metrics
```

---

## Development Environment & Workflow Note

* **Current Repository Location:** Cloned inside Windows (`OneDrive\Desktop\...`).
* **Planned Development Environment:** Hybrid **Windows + WSL2 Ubuntu**.
* **Pre-Implementation Action:** Before writing application code, installing toolchains, or running Docker Compose stacks, the working clone will be relocated to the **WSL2 Ubuntu native Linux filesystem** (e.g., `~/projects/ChaosPilot`) to avoid OneDrive file-sync interference and cross-filesystem Docker bind-mount I/O overhead.

---

## Documentation Map

* [AGENTS.md](AGENTS.md) — Rules for AI coding agents (incrementalism, TDD/verification, security, decision transparency).
* [ARCHITECTURE.md](ARCHITECTURE.md) — MVP components, control/data flows, safety boundaries, and deferred extensions.
* [DESIGN_DECISIONS.md](DESIGN_DECISIONS.md) — Key architectural decisions, alternatives considered, and trade-offs.
* [TASKS.md](TASKS.md) — Milestone roadmap and acceptance criteria.
* [TESTING.md](TESTING.md) — Testing pyramid, chaos verification strategy, and recovery metrics.
