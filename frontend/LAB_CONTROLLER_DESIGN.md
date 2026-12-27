# ChaosPilot Local Lab Controller — Proposed Design (For Review)

> **Status:** Design Proposal Only — **Not Implemented**. No browser-triggered mutation endpoints, shell-execution routes, or autonomous fault-injection handlers exist in `frontend/`.

## 1. Purpose & Non-Goals

Provide a bounded, authenticated local control boundary so an operator using ChaosPilot in **Local Laboratory Mode** can start allowlisted experiments via the existing [`scripts/experiment_runner.py`](../scripts/experiment_runner.py) CLI without exposing arbitrary shell execution or modifying core Go control-plane recovery policies.

**Explicit Non-Goals:**
- No arbitrary shell commands, custom Toxiproxy toxic JSON, custom target hosts, or client-provided PromQL.
- No automatic enabling of `CHAOSPILOT_AUTO_DISPATCH_ENABLED`, `CHAOSPILOT_RECOVERY_ENABLED`, or `CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED`.
- No public/multi-tenant live experiment execution (deferred until container isolation, identity auth, rate quotas, and resource limits exist).

## 2. Proposed Process Boundary

```text
Browser (127.0.0.1:3000)
  └── Next.js Server Component / Route Handler (BFF, server-only)
        └── Bearer token + CSRF header + strict JSON schema
              └── Dedicated Local Lab Controller (127.0.0.1:8095, separate process)
                    ├── Single-flight POSIX flock (matches runner lock)
                    ├── Precondition verifier (safety flags == false, clean proxy, 0 active anomalies)
                    ├── Allowlisted subprocess exec (argv array, NO shell=True)
                    │     └── python3 scripts/experiment_runner.py --scenario <enum> --experiment-id <validated> --execute
                    └── Read-only status/log streamer reading manifest.json atomically
```

## 3. Mandatory Security Controls

| Control | Requirement |
|---|---|
| **Transport & bind** | Listen strictly on `127.0.0.1` (configurable loopback port, default `8095`). Reject `0.0.0.0` binding unless explicitly overridden outside MVP. |
| **Authentication** | Separate short-lived or env-loaded `CHAOSPILOT_LAB_CONTROLLER_TOKEN` (never reused from `CHAOSPILOT_OPERATOR_TOKEN`, never exposed via `NEXT_PUBLIC_*`). Constant-time comparison. |
| **CSRF / Origin check** | Require `Origin: http://127.0.0.1:3000` (exact allowlist), custom header `X-ChaosPilot-Confirm: execute-lab-fault`, and `Content-Type: application/json`. |
| **Scenario allowlist** | Enum validated strictly to `latency_1000ms`, `timeout_3000ms`, `disconnect`. Reject extra fields. |
| **No shell execution** | Spawn `execFile` / `subprocess.Popen(argv, shell=False, env=minimal_env)` using exact allowlisted executable and paths. Validate `experiment_id` with `^[a-z0-9][a-z0-9-]{2,48}$` and reject existing directories (no overwrite). |
| **Single-flight & cancel** | At most 1 active job; `409 Conflict` if locked. `POST /jobs/{id}/cancel` sends `SIGTERM` to the runner's process group (never `SIGKILL` first) so targeted inspect-first cleanup executes. |
| **Fail-closed preconditions** | Refuse job start if Go `/readyz` fails, any safety flag != `"false"`, Toxiproxy is disabled or has any toxic, Prometheus targets are down, or any active anomaly exists. |
| **Append-only audit log** | Record timestamp, caller identity label, scenario, experiment ID, preconditions snapshot, exit code, and cleanup status to local JSONL (no secrets). |
| **Public mode separation** | When `CHAOSPILOT_MODE=demo`, the controller URL is unset and all start/cancel routes return `404` / `403` and UI hides execution controls entirely. |

## 4. Proposed API Surface (Separate Service)

- `GET /healthz` — Controller liveness only.
- `GET /v1/jobs` — List recent jobs and current lock state.
- `GET /v1/jobs/{job_id}` — Read job state + sanitized `manifest.json` snapshot.
- `POST /v1/jobs` — Start one allowlisted scenario (`{ "scenario": "latency_1000ms", "experiment_id": "exp-024-latency-01", "confirm_safe_lab": true }`).
- `POST /v1/jobs/{job_id}/cancel` — Graceful `SIGTERM` cancel of owned active job only.

## 5. Deferred Requirements for Public Live Execution

Before ever exposing live execution beyond a single operator's loopback machine:
1. Per-session isolated sandbox namespaces (ephemeral Compose/K8s workload pairs with network isolation).
2. OIDC/RBAC authentication with per-user session scoping.
3. Strict concurrency quotas, daily experiment budgets, and auto-reaper TTLs.
4. CPU/memory/egress resource limits and full centralized audit retention.

## 6. Review Checklist Before Implementation

- [ ] Owner approves separate loopback process vs. extending Go API.
- [ ] Token provisioning & rotation workflow approved (separate from `CHAOSPILOT_OPERATOR_TOKEN`).
- [ ] `POST /v1/jobs` payload schema added under `contracts/` with Draft 2020-12 tests.
- [ ] Live `timeout_3000ms` (`Exp 023`) and `disconnect` (`Exp 024`) runner baselines verified manually first.
