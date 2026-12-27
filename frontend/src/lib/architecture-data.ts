export interface ArchNode {
  id: string;
  label: string;
  shortRole: string;
  layer: "workload" | "fault" | "observability" | "control" | "ai" | "lab" | "ui";
  x: number;
  y: number;
  port?: string;
  repoPath: string;
  protocol: string;
  securityBoundary: string;
  failureSemantics: string;
  description: string;
}

export interface ArchEdge {
  id: string;
  from: string;
  to: string;
  kind: "data" | "control" | "fault" | "telemetry";
  label: string;
}

export const ARCH_NODES: ArchNode[] = [
  {
    id: "order-service",
    label: "Order Service",
    shortRole: "Upstream Go HTTP API",
    layer: "workload",
    x: 95,
    y: 95,
    port: ":8081",
    repoPath: "workloads/order-service/",
    protocol: "HTTP/JSON + /metrics",
    securityBoundary: "Non-root distroless image; 2000 ms outbound Payment timeout; zero retries.",
    failureSemantics: "Returns 504 on timeout, 502 on transport_error, 499 on caller cancel.",
    description: "Accepts POST /orders, validates payloads, propagates X-Request-ID, calls Payment Service through Toxiproxy, and exposes 19-bucket Prometheus histograms.",
  },
  {
    id: "toxiproxy",
    label: "Toxiproxy",
    shortRole: "Controlled Fault Gate",
    layer: "fault",
    x: 340,
    y: 95,
    port: ":8666 / :8474",
    repoPath: "deploy/compose.yaml",
    protocol: "TCP Proxy + Admin REST",
    securityBoundary: "Admin API bound locally (:8474); lacks native CAS so mutations validate exact fields.",
    failureSemantics: "Injects downstream latency, timeout delays, or full proxy disablement.",
    description: "Sits transparently between Order Service and Payment Service so network faults are injected without modifying workload business logic.",
  },
  {
    id: "payment-service",
    label: "Payment Service",
    shortRole: "Downstream Go HTTP API",
    layer: "workload",
    x: 585,
    y: 95,
    port: ":8082",
    repoPath: "workloads/payment-service/",
    protocol: "HTTP/JSON + /metrics",
    securityBoundary: "Non-root distroless; strict integer cents validation; 128-bit crypto/rand IDs.",
    failureSemantics: "Simulates approval (200) or deterministic decline (402); counter freezes on disconnect.",
    description: "Authoritative downstream dependency simulating payment processing with structured logs and isolated Prometheus registry.",
  },
  {
    id: "prometheus",
    label: "Prometheus",
    shortRole: "Metrics & TSDB",
    layer: "observability",
    x: 340,
    y: 245,
    port: ":9090",
    repoPath: "deploy/prometheus.yml",
    protocol: "HTTP Scrape + PromQL",
    securityBoundary: "Read-only client queries from Go control plane and allowlisted frontend client.",
    failureSemantics: "Scrape availability ≠ business health; 60s rolling windows drain slowly post-clear.",
    description: "Scrapes both workload services directly every 5 s with persistent volume storage and 19-bucket latency histograms.",
  },
  {
    id: "go-api",
    label: "Go Control Plane",
    shortRole: "Detector & Incident API",
    layer: "control",
    x: 95,
    y: 390,
    port: ":8080",
    repoPath: "services/api/",
    protocol: "HTTP/JSON + SQL",
    securityBoundary: "Owns all state transitions, correlation, and recovery authority; never trusts AI output.",
    failureSemantics: "Graceful restart reconciles active episodes from PostgreSQL without duplicating IDs.",
    description: "Runs periodic telemetry collector, deterministic rule evaluator (0.5 s / 0.10), stateful hysteresis detector (3/3), incident coordinator, and read-only HTTP APIs.",
  },
  {
    id: "postgres",
    label: "PostgreSQL 17",
    shortRole: "Durable State Store",
    layer: "control",
    x: 340,
    y: 390,
    port: ":5432",
    repoPath: "services/api/migrations/",
    protocol: "TCP / Parameterized SQL",
    securityBoundary: "Least-privilege app role; append-only incident_events; composite FKs; advisory/row locks.",
    failureSemantics: "Migrations 0001–0007 enforce unique unresolved incident per service and immutable audit trail.",
    description: "Stores incidents, anomaly episodes, immutable events, frozen investigation revisions, dispatch outbox/budget, recovery actions, and verification observations.",
  },
  {
    id: "investigator",
    label: "LangGraph Investigator",
    shortRole: "Python AI RCA Service",
    layer: "ai",
    x: 585,
    y: 390,
    port: ":8090",
    repoPath: "agents/investigator/",
    protocol: "HTTP/JSON (Frozen Context)",
    securityBoundary: "Zero actuator credentials, zero DB access, bounded steps & Draft 2020-12 output validation.",
    failureSemantics: "HTTP 503/timeouts become UNCERTAIN with zero blind retries; confidence is uncalibrated.",
    description: "Runs a bounded LangGraph workflow against frozen anti-hindsight evidence snapshots using opt-in Gemini REST integration to propose cited RCA hypotheses.",
  },
  {
    id: "policy-engine",
    label: "Policy / Exec / Verifier",
    shortRole: "Deterministic Safety Loop",
    layer: "control",
    x: 95,
    y: 535,
    repoPath: "services/api/internal/policy/",
    protocol: "In-Process Go + Opt-In Toxiproxy",
    securityBoundary: "Disabled by default; fail-closed allowlist, cooldown, blast radius, operator token & lease fence.",
    failureSemantics: "UNCERTAIN executions retain blast radius; verifier ignores pre-window stale samples.",
    description: "Evaluates untrusted AI proposals deterministically, requires explicit approval, executes bounded Toxiproxy removals, and verifies sustained post-window recovery.",
  },
  {
    id: "experiment-runner",
    label: "Experiment Runner",
    shortRole: "Python CLI Harness",
    layer: "lab",
    x: 585,
    y: 535,
    repoPath: "scripts/experiment_runner.py",
    protocol: "Stdlib Python + Local flock",
    securityBoundary: "Dry-run default; 3 allowlisted scenarios; refuses unsafe flags; targeted inspect-first cleanup.",
    failureSemantics: "Records honest failures (e.g., Exp 023 BASELINE_FAILED); exit 20 on mismatched toxic.",
    description: "Orchestrates preflight checks, baseline traffic, fault injection, multi-rule detection polling, cleanup, clearance verification, and atomic manifest/summary exports.",
  },
  {
    id: "nextjs-ui",
    label: "Next.js Dashboard",
    shortRole: "Interactive Lab Console",
    layer: "ui",
    x: 340,
    y: 535,
    port: "127.0.0.1:3000",
    repoPath: "frontend/",
    protocol: "Server-Only Loopback GET",
    securityBoundary: "import 'server-only', redirect: 'error', zero browser tokens, zero mutation endpoints.",
    failureSemantics: "Explicit LAB vs DEMO mode; degrades cleanly on HTTP 503 or offline backend.",
    description: "Unifies live read-only monitoring, curated experiment timeline replays, explainable AI/recovery workflows, interactive Academy labs, and this architecture explorer.",
  },
];

export const ARCH_EDGES: ArchEdge[] = [
  { id: "e-ord-tox", from: "order-service", to: "toxiproxy", kind: "data", label: "POST /payments (2s timeout)" },
  { id: "e-tox-pay", from: "toxiproxy", to: "payment-service", kind: "data", label: "Proxied HTTP" },
  { id: "e-prom-ord", from: "prometheus", to: "order-service", kind: "telemetry", label: "Scrape 5s" },
  { id: "e-prom-pay", from: "prometheus", to: "payment-service", kind: "telemetry", label: "Scrape 5s" },
  { id: "e-api-prom", from: "go-api", to: "prometheus", kind: "telemetry", label: "PromQL (60s)" },
  { id: "e-api-pg", from: "go-api", to: "postgres", kind: "control", label: "Parameterized SQL" },
  { id: "e-api-inv", from: "go-api", to: "investigator", kind: "control", label: "Frozen Evidence" },
  { id: "e-api-pol", from: "go-api", to: "policy-engine", kind: "control", label: "Proposal + Trusted State" },
  { id: "e-pol-pg", from: "policy-engine", to: "postgres", kind: "control", label: "Guards & Verifications" },
  { id: "e-pol-tox", from: "policy-engine", to: "toxiproxy", kind: "fault", label: "Opt-In DELETE" },
  { id: "e-run-tox", from: "experiment-runner", to: "toxiproxy", kind: "fault", label: "Inject / Cleanup" },
  { id: "e-run-ord", from: "experiment-runner", to: "order-service", kind: "data", label: "Synthetic Traffic" },
  { id: "e-ui-api", from: "nextjs-ui", to: "go-api", kind: "control", label: "Loopback GET" },
  { id: "e-ui-prom", from: "nextjs-ui", to: "prometheus", kind: "telemetry", label: "Allowlisted PromQL" },
];
