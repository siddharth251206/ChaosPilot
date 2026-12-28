# ChaosPilot

**ChaosPilot** is a reliability engineering platform and interactive SRE laboratory for distributed services. It combines a deterministic Go control plane, PostgreSQL-backed incident management, Prometheus telemetry, Toxiproxy fault injection, a bounded Python/LangGraph root-cause investigator, policy-gated recovery verification, and a Next.js learning & operations console.

> **Safety Default:** Automated investigation dispatch, recovery execution, and the Toxiproxy actuator all ship **disabled (`false`) by default**. ChaosPilot v1.0 does **not** expose browser-triggered shell/mutation endpoints or claim unattended production-scale autonomous remediation.

---

## Screenshots

Captured from the real **Public Demo Mode** at desktop and mobile viewports (see [evidence/phase11-ux/](evidence/phase11-ux/) and [evidence/phase11-learning/](evidence/phase11-learning/)):

| Overview (Desktop 1440 px) | Experiment 019 Replay (Desktop) | Fault Sandbox (Mobile 390 px) |
| :---: | :---: | :---: |
| ![Operations overview](evidence/phase11-ux/after1440.png) | ![Exp 019 replay](evidence/phase11-ux/after1440experiments-experiment-019.png) | ![Fault sandbox mobile](evidence/phase11-learning/sandbox390.png) |

---

## Architecture

```mermaid
flowchart LR
    Runner["Experiment Runner<br/>scripts/experiment_runner.py"] -->|Synthetic traffic| Order["Order Service<br/>Go :8081"]
    Runner -->|Inject / cleanup| Toxi["Toxiproxy<br/>:8666 / :8474"]
    Order -->|POST /payments 2s timeout| Toxi
    Toxi --> Payment["Payment Service<br/>Go :8082"]
    Prom["Prometheus<br/>:9090 (5s scrape)"] -->|Scrape /metrics| Order
    Prom -->|Scrape /metrics| Payment
    API["Go Control Plane<br/>services/api :8080"] -->|PromQL 60s| Prom
    API -->|Parameterized SQL| PG["PostgreSQL 17<br/>Migrations 0001-0007"]
    API -->|Frozen Evidence| AI["LangGraph Investigator<br/>Python :8090"]
    API -->|Proposal + Trusted State| Policy["Policy / Executor / Verifier<br/>(Disabled by default)"]
    Policy -.->|Opt-in DELETE| Toxi
    UI["Next.js Console<br/>frontend :3000"] -->|Loopback GET only| API
    UI -->|Allowlisted PromQL| Prom
```

### Core Separation of Concerns
- **Deterministic safety in Go (`services/api/`):** Owns telemetry collection, hysteresis anomaly detection (`3/3` consecutive breaches/recoveries), incident correlation, PostgreSQL persistence, policy allowlists/cooldowns/blast-radius guards, bounded recovery execution, and post-action verification.
- **Probabilistic AI in Python (`agents/`):** Receives **frozen, anti-hindsight evidence snapshots** verified by SHA-256 digest and proposes cited RCA hypotheses validated against Draft 2020-12 JSON Schema (`contracts/`). Zero DB access, zero actuator credentials.
- **Two strict frontend modes (`frontend/`):**
  - **`demo` (default, fail-closed):** Offline interactive lessons, fault simulator, curated historical replays, and architecture explorer. Zero backend calls, zero API keys, zero credentials.
  - **`lab` (explicit opt-in `CHAOSPILOT_MODE=lab`):** Read-only loopback monitoring against the local Go API, allowlisted Prometheus queries (zero arbitrary client PromQL), and symlink-safe local `experiment_runner.py` manifest feed.

---

## Key Features

- **Experimental Distributed Workload (`workloads/`):** Order & Payment Go HTTP services with distroless non-root images, `crypto/rand` 128-bit IDs, `X-Request-ID` propagation, `2000 ms` outbound timeout (zero retries), and **19-bucket Prometheus latency histograms**.
- **Deterministic Anomaly Detection & Correlation:** Evaluates `http_p95_latency` (`>0.5 s` / `≤0.3 s`) and `http_error_ratio_5xx` (`>0.10` / `≤0.05`) over `60 s` windows, correlates multi-rule breaches into one unresolved incident per service, and reconciles active episodes across restarts without duplicating event IDs.
- **Durable Incident & Investigation Lifecycle:** PostgreSQL 17 schema (`0001`–`0007`) with least-privilege app role, append-only `incident_events`, frozen investigation revisions, dispatch outbox/budget accounting, lease fencing, and episode-scoped reliability reports (`GET /api/v1/incidents/{id}/reliability`).
- **Policy-Gated Recovery & Verification:** Pure fail-closed Go policy engine (`ALLOW`/`DENY`/`REQUIRE_APPROVAL`), single-flight execution fencing, opt-in Toxiproxy toxic removal, and post-window rolling verification ignoring stale pre-action samples.
- **Reproducible Experiment Runner (`scripts/experiment_runner.py`):** Stdlib Python CLI with dry-run default, local `flock`, 3 allowlisted scenarios (`latency_1000ms`, `timeout_3000ms`, `disconnect`), inspect-first targeted cleanup, atomic manifests, and provenance-labeled traffic parsing.
- **Interactive Reliability Lab & Academy (`frontend/`):** Next.js `15.5.31` / React `19.1.10` console featuring Operations Center, Incident Explorer, Chaos Playground, browser fault simulator, Experiment Library with timeline replays, 4-run comparison, 9-module interactive Academy, and 10-node Architecture Explorer.

---

## Quick Start

### Option A — Public Demo Mode (No Docker, No Backend, No API Keys)

Requires native Linux Node.js `22.14+` (`<23`).

```bash
cd frontend
cp .env.demo.example .env.local   # sets CHAOSPILOT_MODE=demo
npm ci
npm run build
npm run start                     # http://127.0.0.1:3000
```

Demo mode is **fail-closed**: omitting or mistyping `CHAOSPILOT_MODE` keeps the app in `demo` mode so hosting environments never attempt local infrastructure reads.

### Option B — Local Laboratory Mode (Full Stack + Live Read-Only Console)

Requires Docker Desktop (with WSL2 integration enabled on Windows), Docker Compose, and Node.js `22.14+`.

```bash
# 1. Configure local untracked environment (keep all execution flags false)
cp deploy/.env.example deploy/.env
grep -E "^CHAOSPILOT_(AUTO_DISPATCH|RECOVERY|TOXIPROXY_ACTUATOR)_ENABLED=" deploy/.env

# 2. Start the 7-service stack (optional investigator profile included)
docker compose -f deploy/compose.yaml --profile investigator up -d --wait

# 3. Verify readiness & clean Toxiproxy state
curl -sS http://127.0.0.1:8080/readyz
curl -sS http://127.0.0.1:8474/proxies/payment-service

# 4. Run frontend explicitly in Lab mode (read-only loopback)
cd frontend
CHAOSPILOT_MODE=lab npm run build
CHAOSPILOT_MODE=lab npm run start # http://127.0.0.1:3000
```

To run controlled local experiments manually, see [scripts/README.md](scripts/README.md) and the pending v1.0 instructions in [RELEASE_CHECKLIST_V1.md](RELEASE_CHECKLIST_V1.md).

---

## Verified Historical Experiment Highlights

Every metric below is sourced directly from archived JSON records under [`evidence/`](evidence/) (single trials `n=1`, **not** statistical `MTTD`/`MTTR` claims):

| Experiment | Scenario | Key Verified Result | Evidence |
| :--- | :--- | :--- | :--- |
| **Exp 006** | Payment stop (19-bucket check) | Interpolated p95 `2.950 s` → `2.095 s` vs mean `1.991 s` (`89.03%` discrepancy reduction) | [`evidence/experiment-006/`](evidence/experiment-006/) |
| **Exp 010** | `latency_1000ms` (auto detect) | First autonomous detection: TTD `22.80 s`, cleared `67.01 s` post-removal, `0` 5xx | [`evidence/experiment-010/`](evidence/experiment-010/) |
| **Exp 011** | `timeout_3000ms` (multi-rule) | Both latency (`32.68 s`) & 5xx (`37.68 s`) opened independently; `41` HTTP `504` | [`evidence/experiment-011/`](evidence/experiment-011/) |
| **Exp 012** | `disconnect` (`enabled=false`) | Fast-fail `502` avg `3.37 ms`; Payment counter frozen; `partial` raw traffic log | [`evidence/experiment-012/`](evidence/experiment-012/) |
| **Exp 013** | `timeout_3000ms` (persistent) | First durable incident (`inc-ceecf6d7...`), 2 correlated episodes, 4 audit events | [`evidence/experiment-013/`](evidence/experiment-013/) |
| **Exp 014** | `latency_1000ms` + restart | Graceful restart restored `active_episodes_restored=1`, zero duplicate opening IDs | [`evidence/experiment-014/`](evidence/experiment-014/) |
| **Exp 015** | `latency_1000ms` + Gemini `503` | Auto-dispatch failed closed (`UNCERTAIN`), `0` blind retries, `0` recovery actions | [`evidence/experiment-015/`](evidence/experiment-015/) |
| **Exp 019** | `latency_1000ms` (closed loop) | **Operator-approved** recovery (`19.847 ms` actuator, `12 PRE + 3 HEALTHY` over `70.275 s`, `155.29 s` inject→`RESOLVED`) | [`evidence/experiment-019/`](evidence/experiment-019/) |
| **Exp 020** | `latency_1000ms` (auto-dispatch) | First successful auto-dispatch (`5.964 s`, `23,391` tokens, budget `6/0/4 → 6/0/5`; caveat: partial conflation of dep vs internal p95) | [`evidence/experiment-020/`](evidence/experiment-020/) |
| **Exp 022** | `latency_1000ms` (runner `v1.0`) | `COMPLETED`, `script_summary` complete (`275/275` `201`), TTD `23.259 s`, cleanup verified | [`evidence/experiment-022/`](evidence/experiment-022/) |
| **Exp 023** | `timeout_3000ms` (runner `v2.0`) | `COMPLETED`, both rules correlated (`28.388 s` / `33.390 s`, `5.001 s` stagger), `13` HTTP `504` (`0` transport errors); prior `exp-023-timeout-01` `BASELINE_FAILED` preserved | [`evidence/experiment-023/`](evidence/experiment-023/) |
| **Exp 024** | `disconnect` (runner `v2.0`) | `COMPLETED`, fast-fail `502` (`48` total, avg `2.51 ms`), TTD `21.726 s`, clean-only restore verified | [`evidence/experiment-024/`](evidence/experiment-024/) |

---

## Technology Rationale

| Choice | Why Chosen for v1.0 | Deferred Alternatives |
| :--- | :--- | :--- |
| **Go (stdlib HTTP + `slog`)** | Predictable concurrency, tiny distroless binaries, strict deterministic safety boundary | Heavy frameworks, gRPC |
| **PostgreSQL 17** | Strong relational constraints (partial unique index, composite FKs, append-only grants) | Redis, Kafka, Temporal |
| **Prometheus + 19 buckets** | Standard pull metrics, exact `histogram_quantile` tuning around the `2.0 s` timeout | OpenTelemetry, Loki, Tempo, Grafana |
| **Toxiproxy** | Transparent TCP fault injection without altering workload business code | Service mesh / K8s chaos operators |
| **Python + LangGraph** | Mature AI ecosystem cleanly isolated behind HTTP/JSON contracts and Draft 2020-12 schemas | Embedded LLM calls inside Go control plane |
| **Next.js 15.5 + TypeScript** | Server-only loopback API boundary, strict TS, interactive client learning labs | Client-side CORS proxy to backend |

---

## Known Limitations & Deferred Scope

- **No unattended autonomous recovery:** Exp 019 required explicit operator approval; `n=1` trials do **not** establish statistical MTTR improvement.
- **No production-scale benchmarking:** Experiments target a local single-host Docker Compose workload pair with single-concurrency synthetic traffic.
- **Automated browser visual check on live Lab stack:** Live Lab SSR routes (`10/10` HTTP `200`) and Demo Chrome screenshots (`evidence/phase11-ux/`, `evidence/phase11-learning/`) are verified; live-stack screenshot capture remains manual.
- **Deferred beyond v1.0:** Local Lab Controller implementation ([frontend/LAB_CONTROLLER_DESIGN.md](frontend/LAB_CONTROLLER_DESIGN.md)), public multi-tenant execution, OIDC/RBAC/quotas, OpenTelemetry/Loki/Tempo/Grafana, Redis, Kafka, Temporal, and Kubernetes.
- **External ground-truth timings & causal resolution links:** `TTD`/`TTR`/`MTTD`/`MTTR` are not stored in the Go DB (shown as `Unavailable`), and `verification.incident_resolved_at` is not persisted in schema `1.0`.

---

## Documentation Map

- [RELEASE_CHECKLIST_V1.md](RELEASE_CHECKLIST_V1.md) — v1.0 release-readiness status, pending owner checks, and copy-paste experiment instructions.
- [ARCHITECTURE.md](ARCHITECTURE.md) — System boundaries, flows, and deferred triggers.
- [DESIGN_DECISIONS.md](DESIGN_DECISIONS.md) — ADRs (`ADR-001` through `ADR-042`).
- [ENGINEERING_EVIDENCE.md](ENGINEERING_EVIDENCE.md) — Auditable evidence registry (`EV-001` through latest).
- [TESTING.md](TESTING.md) — Verification pyramid and exact historical test runs.
- [TASKS.md](TASKS.md) — Milestone tracker.
- [AGENTS.md](AGENTS.md) — Engineering and evidence-maintenance rules.
- [frontend/README.md](frontend/README.md) · [frontend/LAB_CONTROLLER_DESIGN.md](frontend/LAB_CONTROLLER_DESIGN.md) · [scripts/README.md](scripts/README.md)
