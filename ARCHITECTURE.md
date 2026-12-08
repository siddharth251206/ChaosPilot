# ARCHITECTURE.md — ChaosPilot System Architecture

## 1. Architectural Overview

ChaosPilot is designed around a **closed-loop autonomous reliability architecture** split into two distinct planes:

1. **Deterministic Control & Recovery Plane (Go)** — Responsible for telemetry collection, deterministic anomaly detection, incident lifecycle persistence, policy validation, and bounded recovery execution.
2. **AI Investigation Plane (Python)** — Responsible for correlating evidence, querying read-only diagnostic tools, forming root-cause hypotheses, and proposing candidate mitigations.

Separating probabilistic reasoning (AI) from deterministic execution (Go) ensures that an AI hallucination or misdiagnosis cannot directly trigger unsafe infrastructure mutations.

---

## 2. Initial MVP Architecture (Phases 1–4)

The MVP proves the complete autonomous reliability loop end-to-end on a local Docker Compose environment using the minimal set of components needed for real, verifiable behavior.

### MVP Component Diagram

```text
+-------------------------------------------------------------------------+
|                        Sample Distributed Workload                      |
|   [Order API] ---> [Toxiproxy / Fault Gate] ---> [Payment / Inventory]  |
|        |                                                  |             |
|        +-------------- /metrics + JSON logs --------------+             |
+------------------------------------+------------------------------------+
                                     |
                                     v
+-------------------------------------------------------------------------+
|                    Go Control Plane (services/)                         |
|                                                                         |
|  [Telemetry Collector] ---> [Anomaly Detector] ---> [Incident Manager]  |
|                                                            |            |
|  [Recovery Executor] <--- [Deterministic Policy Gate] <----+            |
|        |                                                   |            |
|        | (bounded action via Docker/Workload API)          v            |
|        +-----> [Sample Workload]                   [PostgreSQL]         |
+------------------------------------------------------------^------------+
                                                             |
                                            HTTP/JSON        |
                                       (Read-only context &  |
                                        RCA proposal API)    |
                                                             v
+-------------------------------------------------------------------------+
|                 Python Investigation Plane (agents/)                    |
|                                                                         |
|   [Investigation Orchestrator (LangGraph)]                              |
|     - Fetches incident snapshot, recent metrics, & error logs           |
|     - Produces structured RCA + proposed action + confidence + evidence |
+-------------------------------------------------------------------------+
```

### MVP Components & Responsibilities

#### 2.1 Sample Distributed Workload (`workloads/`)
* **Purpose:** A realistic, observable multi-service application that ChaosPilot monitors and recovers.
* **Initial Shape:** Two small cooperating services (e.g., an upstream `gateway`/`order` service calling a downstream `dependency`/`payment` service over HTTP) with:
  * Configurable failure/latency behavior and Toxiproxy sitting on the service-to-service link.
  * Prometheus `/metrics` endpoints (request count, error rate, latency histograms) and structured JSON logs.
  * Explicit health/readiness endpoints (`/healthz`, `/readyz`).
* **Rationale:** You cannot meaningfully test anomaly detection, RCA, or recovery without a deterministic, reproducible distributed target where faults can be injected on demand.

#### 2.2 Fault Injection (`deploy/` + Toxiproxy)
* **Purpose:** Introduce controlled network and dependency faults (added latency, timeouts, connection resets, downstream 5xx bursts) between workload services without modifying workload business logic for every test.
* **Rationale:** Toxiproxy is lightweight, scriptable over HTTP, and simulates real distributed failure modes (cascading timeouts, retry storms, partial degradation).

#### 2.3 Telemetry Collection & Anomaly Detection (`services/`)
* **Purpose:** Periodically scrape/ingest workload metrics and health status, evaluate rolling-window SLO rules (e.g., error rate > threshold, p95 latency > threshold, consecutive failed health checks), and emit anomaly events.
* **MVP Approach:** Deterministic Go rules (sliding windows, threshold + duration hysteresis to prevent flapping) before any ML-based anomaly detection.

#### 2.4 Incident Management (`services/` + PostgreSQL)
* **Purpose:** Deduplicate related anomalies into a single incident and manage its lifecycle in PostgreSQL.
* **Core State Machine:**
  * `OPEN` → `INVESTIGATING` → `RECOVERY_PENDING` → `RECOVERING` → `VERIFYING` → `RESOLVED` (or `ESCALATED` / `FAILED` when policy denies action or verification fails).
* **Stored Artifacts:** Incident metadata, anomaly trigger snapshots, timeline events, AI RCA report, policy decision record (allowed/denied + reason), recovery action taken, and TTD/TTR timestamps.

#### 2.5 AI-Assisted Root-Cause Investigation (`agents/`)
* **Purpose:** Given an `OPEN` incident, gather read-only evidence (metric summaries, recent error logs, dependency health, recent fault/change events) and output a **schema-validated** diagnosis:
  * `root_cause_summary`
  * `affected_component`
  * `evidence_citations` (exact metric/log observations)
  * `confidence` (bounded score + uncertainty notes)
  * `recommended_action` (drawn from a closed set of known action types, e.g., `restart_service`, `enable_circuit_breaker`, `no_action_escalate`)
* **MVP Approach:** Single-agent or small bounded LangGraph workflow with strict step/token/timeout limits and deterministic schema validation at the boundary.

#### 2.6 Policy-Controlled Recovery (`services/`)
* **Purpose:** Enforce deterministic safety invariants before executing any recovery action proposed by the AI agent (or operator).
* **Policy Checks (Fail-Closed):**
  1. **Action Allowlist:** Only explicitly supported action types and target services are permitted.
  2. **Cooldown & Rate Limits:** Prevent restart/mitigation loops (e.g., max $N$ actions per service per window).
  3. **Blast-Radius Guard:** Prevent simultaneous disruptive actions across critical dependencies.
  4. **Confidence & Mode Gate:** Require minimum evidence/confidence threshold; support `dry-run` / `approval-required` vs. `auto-execute` modes.
* **Post-Action Verification:** After executing an approved action, the Go control plane observes the workload for a verification window to confirm metrics return within SLO before marking the incident `RESOLVED` (otherwise transitions to `ESCALATED`).

---

## 3. MVP vs. Future Extensions Boundary

To avoid premature complexity, the following technologies from the long-term vision are **explicitly excluded from the MVP** and gated behind concrete scaling/reliability triggers:

| Technology | Status in MVP | Concrete Trigger to Introduce Later |
| :--- | :--- | :--- |
| **Kafka** | Not used (direct HTTP + PostgreSQL outbox/polling) | Event fan-out across multiple independent consumers, high-volume telemetry ingestion, or replayable event streams across decoupled pipelines. |
| **Temporal** | Not used (Go DB-backed state machine + bounded goroutines) | Multi-step, long-running recovery/escalation workflows requiring crash-safe timers, human-in-the-loop signals across hours, and durable retries. |
| **Kubernetes** | Not used (Docker Compose) | Multi-node scheduling, Pod/Deployment/HPA/rollout actuators, and testing real cluster eviction/scheduling failures. |
| **Redis** | Not used (PostgreSQL handles MVP state & cooldowns) | Sub-millisecond coordination, distributed locks across replicated Go control-plane instances, or high-churn ephemeral caches. |
| **Loki / Tempo / Grafana** | Optional/deferred (MVP uses Prometheus + structured JSON logs) | Need for centralized log querying (Loki), distributed trace correlation across 3+ hops (Tempo), and visual operator dashboards (Grafana). |
| **OpenTelemetry Collector** | Deferred (workload exposes `/metrics` + JSON logs directly; OTel SDK added when traces are needed) | Multi-hop trace propagation needed for AI agents to isolate latency across 3+ services. |

---

## 4. Key Architectural Trade-Offs

1. **Go Control Plane + Python AI Agents (vs. All-Python or All-Go):**
   * *Trade-off:* Adds a cross-language boundary (`contracts/` + HTTP/JSON).
   * *Why worth it:* Go provides strong concurrency, predictable low-overhead networking, and strict typing for deterministic safety gates; Python provides native access to LangGraph and AI evaluation tooling.
2. **Pull/HTTP + PostgreSQL (vs. Kafka on Day 1):**
   * *Trade-off:* Slightly tighter coupling between collector, incident manager, and agent trigger during MVP.
   * *Why worth it:* Eliminates broker operations, topic management, and serialization boilerplate while the data model is still evolving; PostgreSQL provides ACID incident timelines from day one.
3. **Deterministic Policy Gate Separate from AI Agent (vs. Agent Calling Recovery Tools Directly):**
   * *Trade-off:* Requires translating AI recommendations into constrained action schemas and maintaining a separate Go policy engine.
   * *Why worth it:* Guarantees hard safety invariants (allowlists, cooldowns, blast-radius limits, fail-closed defaults) that cannot be bypassed by prompt injection or LLM reasoning errors.
4. **Build a Sample Workload First (vs. Monitoring External Apps Immediately):**
   * *Trade-off:* Initial time spent building a small synthetic distributed app.
   * *Why worth it:* Provides fast, deterministic, local reproduction of cascading failures and measurable recovery benchmarks.
