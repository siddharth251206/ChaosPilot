# AGENTS.md — Engineering Rules for AI Coding Agents

This document defines mandatory engineering, verification, security, and workflow rules for any AI coding agent operating in **ChaosPilot**. Treat this repository as a production-grade engineering project.

---

## 1. Grounding & Verification Discipline

1. **Read before modifying:** Inspect target files, callers, contracts, and existing tests before editing. Never assume file contents or symbol names.
2. **Evidence over claims:** Never state that tests pass, builds succeed, or behavior works unless you executed the exact command *after* your final edit and observed the passing output.
3. **Explicit uncertainty:** If something could not be verified (e.g., Docker daemon stopped, missing toolchain, unrun integration test), state what was not checked and why.
4. **No silent shortcuts:** Never relax assertions, skip failing tests, mock away the code under test to force a pass, or suppress errors without an explicit, justified comment.

---

## 2. Progressive Scope & Incremental Implementation

1. **MVP-first discipline:** Implement only what the active milestone in [TASKS.md](TASKS.md) requires.
2. **Do not introduce deferred infrastructure prematurely:** Do **not** add Kafka, Temporal, Kubernetes, Redis, Loki, Tempo, or Grafana unless the current milestone explicitly calls for them and the concrete requirement is documented in [DESIGN_DECISIONS.md](DESIGN_DECISIONS.md).
3. **No unnecessary empty directories:** Create directories in the monorepo structure only when placing real files inside them.
4. **Small, reviewable increments:** Deliver vertical, testable slices (e.g., one service endpoint + unit tests + contract) rather than large speculative scaffolds.
5. **Approval gates:**
   * Do not install system software or global packages without explicit owner approval.
   * Do not execute destructive commands (`rm -rf`, `git reset --hard`, database drops, force-pushes) without explicit owner approval.
   * Do not move or relocate the repository directory without explicit owner approval.

---

## 3. Architectural Boundaries & Design Rules

1. **Deterministic safety vs. probabilistic AI:**
   * Python AI agents (`agents/`) may **read** telemetry/incidents and **propose** root causes and candidate recovery actions.
   * Go control-plane services (`services/`) own **incident state transitions**, **policy evaluation**, and **recovery execution**.
   * AI agents must **never** hold direct actuator credentials or execute unvalidated infrastructure/recovery commands.
2. **Explicit cross-language contracts:** Any payload exchanged between Go services and Python agents (incident context, diagnostic tool results, RCA proposals, recovery requests) must have an explicit, versioned schema in `contracts/`.
3. **Simplicity over premature abstraction:**
   * Do not create `pkg/` or shared helper libraries until at least two real consumers share non-trivial logic.
   * Keep control flow explicit and readable; avoid deep inheritance hierarchies, hidden magic, or over-engineered DI frameworks.
4. **Observability & testability by default:** Every service and agent module must expose structured logs, explicit health/readiness checks, deterministic configuration injection, and clear interfaces for testing without external SaaS dependencies.

---

## 4. Language & Maintainability Standards

### Go (`services/`, `pkg/`, Go `workloads/`)
* Write idiomatic Go (`gofmt` clean, `go vet` clean).
* Propagate `context.Context` through all I/O, HTTP, database, and cancellation boundaries; enforce explicit timeouts on outbound HTTP/DB calls.
* Wrap errors with context (`fmt.Errorf("...: %w", err)`); handle every error explicitly—never silently discard errors.
* Keep functions focused with shallow nesting and early returns.
* Prefer standard library (`net/http`, `log/slog`, `encoding/json`) over heavy third-party frameworks unless a clear need is documented.

### Python (`agents/`, Python `workloads/`)
* Target Python 3.12+ / 3.13 compatibility with strict type annotations on public functions and data models (e.g., `pydantic` or `dataclasses` at boundaries).
* Isolate dependencies in a dedicated virtual environment (`.venv`, never committed to Git).
* Enforce bounded execution on AI agent runs (max steps, tool-call budgets, explicit timeouts, structured output parsing with fallback/error handling).
* Keep prompt templates, tool definitions, and graph/orchestration logic separated so tools and parsers can be unit-tested deterministically without LLM calls.

---

## 5. Test-Driven Verification Rules

1. **Every behavior change requires tests:**
   * New domain logic (anomaly detection rules, incident state machine, policy allowlist/cooldown/blast-radius checks) must be accompanied by deterministic unit tests written before or alongside the implementation.
   * Bug fixes must include a regression test that reproduces the failure before the fix and passes after.
2. **AI agent testing separation:**
   * Test tool adapters, schema validators, and graph routing deterministically with mocked tool responses and recorded fixtures.
   * Validate LLM-backed flows via offline replay evaluations against saved incident fixtures—never rely solely on ad-hoc manual prompts.
3. **Verification order:** Run formatting/linting, unit tests, integration tests (when applicable), and check `git diff` / `git status` before reporting completion. Report exact commands run and actual results.

---

## 6. Security & Reliability Hygiene

1. **Zero hardcoded secrets:** Never commit API keys, database passwords, tokens, or private keys. Load configuration from environment variables or untracked local `.env` files (provide `.env.example` with safe placeholders).
2. **Parameterized database access:** Always use parameterized SQL queries; never interpolate untrusted input or LLM output into SQL, shell commands, or URLs.
3. **Treat AI outputs as untrusted input:** Validate every LLM-generated RCA and action proposal against strict schemas and deterministic Go policy allowlists before storing or acting on it.
4. **Fail closed on recovery:** If a policy rule is ambiguous, a target is unknown, a cooldown is active, or verification fails, deny/escalate the recovery action—never fail open.
5. **Protect sensitive runtime boundaries:** Never bypass authentication, policy checks, or sandbox limits during testing or automation.

---

## 7. Explaining Engineering Decisions

Whenever making or proposing a non-trivial technical choice (data model, API boundary, dependency addition, concurrency model, recovery policy rule, or trade-off):
1. State **what** decision is being made and **why** it fits the current milestone.
2. Note **alternatives considered** and why they were deferred or rejected.
3. Record lasting architectural choices as a new ADR entry in [DESIGN_DECISIONS.md](DESIGN_DECISIONS.md).
4. Explain technical rationale clearly so the project owner can review, challenge, and maintain every layer of the system.

---

## 8. Environment & Repository Hygiene

* **Windows + WSL2 Ubuntu transition:** The repository currently resides in a Windows OneDrive folder during documentation setup. Before application development begins, the project owner will relocate the working clone into the WSL2 Ubuntu filesystem. Agents must not hardcode Windows-specific paths or OneDrive paths into scripts, Compose files, or configs.
* **Git hygiene:** Keep commits focused, never commit `.env`, `.venv/`, build binaries, or IDE-local scratch files. Preserve existing comments and documentation unrelated to the current change.

---

## 9. Engineering Evidence Maintenance Mandate

1. **Mandatory incremental updates:** Whenever an implementation task introduces a significant architectural/engineering decision, resolves a notable technical problem, executes a benchmark, verifies a failure scenario, or produces measurable results, the agent must update [ENGINEERING_EVIDENCE.md](ENGINEERING_EVIDENCE.md) with the corresponding evidence, exact reproduction commands, and explicit verification status (`MEASURED`, `DERIVED`, `TARGET`, `ESTIMATED`, or `PENDING`).
2. **Preserve historical measurements:** Never silently overwrite historical measurements or prior benchmark rows. Keep earlier observations intact and explicitly document why subsequent measurements differ (e.g., added dependencies, altered scrape window, or changed hardware/configuration).
3. **Artifact preservation:** When raw, non-sensitive benchmark outputs, Prometheus query results, test reports, or fault-injection traces are captured, store them under `evidence/<experiment-id>/` without fabricating historical terminal outputs or committing secrets, credentials, `.env` values, or excessive container logs.
4. **Required report section:** Every future implementation report must include an **Engineering Evidence Updates** section summarizing:
   * New measurements (`MEASURED` / `DERIVED`).
   * New engineering decisions recorded.
   * Resolved technical problems and remaining limitations.
   * Newly verified resume claims (and qualifications).
   * Remaining unverified (`TARGET` / `PENDING`) claims.
