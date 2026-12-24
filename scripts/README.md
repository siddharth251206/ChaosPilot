# ChaosPilot Fault-Injection & Traffic Scripts

Developer-controlled Bash testing utilities for the local Docker Compose + Toxiproxy stack (`deploy/compose.yaml`). These are **not** production remediation mechanisms.

## Requirements

- `bash`, `curl`, `jq` (all standard in the WSL2 Ubuntu environment).
- Defaults to local loopback endpoints (`http://127.0.0.1:8474` for Toxiproxy, `http://127.0.0.1:8081/orders` for Order Service).

## Scripts

| Script | Purpose | Mutates State? |
|---|---|---|
| `fault-status.sh` | Inspect proxy state (`enabled`, `listen`, `upstream`) and active toxics (`managed` vs `unrelated`) | **No** (read-only) |
| `fault-inject.sh` | Inject `latency`, `timeout`, or `disconnect` fault on `payment-service` proxy | Yes |
| `fault-clear.sh` | Idempotently remove `chaospilot-*` toxics by default; requires explicit `--enable-proxy` or `--only-enable` to enable a disabled proxy (preserves unrelated toxics) | Yes |
| `generate-traffic.sh` | Finite, single-concurrency closed-loop traffic generator with unique `X-Request-ID`s | Sends `POST /orders` |

## Fault Modes & Expected Behavior

1. **`latency`** (`--latency-ms N`, default `1000`, bounds `1..30000`, toxic `chaospilot-latency`, stream `downstream`):
   - Adds controlled downstream delay below Order Service's `2000 ms` timeout → HTTP `201`, elevated latency, `0%` errors.
2. **`timeout`** (`--latency-ms N`, default `3000`, same `chaospilot-latency` toxic):
   - Delay exceeds Order Service's `2000 ms` timeout → HTTP `504` (`payment_outcome_unknown`), `dependency_requests_total{outcome="timeout"}`.
3. **`disconnect`** (disables proxy via `POST /proxies/payment-service {"enabled": false}`):
   - Closes Toxiproxy's listening socket cleanly → immediate TCP connection refusal on `toxiproxy:8666` → Order Service returns HTTP `502 Bad Gateway` (`dependency_requests_total{outcome="transport_error"}`).
   - Prometheus continues scraping `payment-service:8082` directly (`up == 1`).
   - Restore explicitly with `./scripts/fault-clear.sh --enable-proxy` (or `--only-enable`). Default `./scripts/fault-clear.sh` removes `chaospilot-*` toxics only and leaves disabled proxies disabled, printing the explicit re-enable command.

## Safety Guarantees

- Deterministic `chaospilot-` prefix separates script-managed toxics from unrelated toxics; `fault-clear.sh` never deletes unrelated toxics.
- Incompatible faults cannot stack (e.g., `disconnect` refuses to run while `chaospilot-latency` is active, and vice versa).
- Repeated `latency`/`timeout` calls update `chaospilot-latency` in place; repeated `fault-clear.sh` and `disconnect` calls are idempotent.
- Default `fault-clear.sh` never enables a disabled proxy whose ownership cannot be proven; `--enable-proxy` and `--only-enable` are explicit opt-ins, mutually exclusive with each other and `--only-toxics`, and post-mutation state is verified via `GET /proxies/{proxy}` with partial-failure reporting.
- `--help` and `fault-status.sh` never mutate Toxiproxy state.
- `generate-traffic.sh` defaults to finite `--count 20`, never retries failed payments, and distinguishes HTTP status codes from `curl` transport failures.

## Workload Limitation

`generate-traffic.sh` is a **sequential single-concurrency closed-loop client**. When downstream latency rises, effective throughput automatically falls (`pacing ≈ interval + response_time`). Do **not** treat its output as maximum system capacity.

## Automated Tests

```bash
./scripts/test-scripts.sh
python3 -m unittest discover -s scripts/tests -p 'test_*.py' -v
```

---

## Reproducible Experiment Runner (`experiment_runner.py`, `v2.0`, Phase 10.4.1)

Standard-library-only Python 3.12+ CLI orchestrating three allowlisted controlled fault scenarios by reusing `fault-status.sh`, `fault-inject.sh`, `generate-traffic.sh`, and ChaosPilot's read-only HTTP APIs. It never starts containers, changes model budgets, enables recovery, calls broad `fault-clear.sh`, or duplicates detection/incident logic.

### Allowlisted Scenarios (`--scenario`)

| Scenario | Fault | Expected Rules (`order-service`) | Expected Fault HTTP Codes | Cleanup Strategy |
|---|---|---|---|---|
| `latency_1000ms` | `chaospilot-latency` (`1000 ms`, `jitter=0`, `toxicity=1.0`, `downstream`) | `http_p95_latency` | `201` | Inspect-first targeted `DELETE` |
| `timeout_3000ms` | `chaospilot-latency` (`3000 ms`, `jitter=0`, `toxicity=1.0`, `downstream`) | `http_p95_latency`, `http_error_ratio_5xx` | `201`, `504` | Keeps fault active until **both** rules open; inspect-first targeted `DELETE` |
| `disconnect` | Disable `payment-service` proxy (`enabled: false`) | `http_error_ratio_5xx` | `201`, `502` | Verifies unchanged `name`/`listen`/`upstream` **and zero toxics of any kind**; preserves any unexpected toxic & exits `20`; targeted `POST {"enabled": true}` |

### Safe Dry-Run (Default) & Operator-Executed Trials

```bash
# Dry-run previews (zero mutations, zero directories)
python3 scripts/experiment_runner.py --scenario latency_1000ms --experiment-id preview-lat
python3 scripts/experiment_runner.py --scenario timeout_3000ms --experiment-id preview-to
python3 scripts/experiment_runner.py --scenario disconnect --experiment-id preview-disc

# Controlled timeout trial (Experiment 023)
python3 scripts/experiment_runner.py --execute --scenario timeout_3000ms --experiment-id exp-023-timeout-01

# Controlled disconnect trial (Experiment 024)
python3 scripts/experiment_runner.py --execute --scenario disconnect --experiment-id exp-024-disconnect-01
```

### Default Scenario Timing Configuration

| Flag | Default | Purpose |
|---|---:|---|
| `--baseline-duration-s` | `70.0` | Healthy baseline duration before fault injection |
| `--baseline-min-requests` | `20` | Minimum baseline requests required |
| `--detection-timeout-s` | `90.0` | Bounded wait for new `(order-service, http_p95_latency)` opening |
| `--clearance-timeout-s` | `120.0` | Bounded wait for `cleared_at` after fault removal |
| `--poll-interval-s` | `5.0` | API polling cadence |
| `--traffic-interval-s` | `0.5` | Inter-request sleep passed to `generate-traffic.sh` |
| `--traffic-max-duration-s` | `600` | Finite upper bound on the owned traffic generator |

All four URLs (`--api-url`, `--prometheus-url`, `--toxiproxy-url`, `--order-url`) are restricted to loopback hosts (`127.0.0.1`, `localhost`, `::1`). Only `latency_1000ms` (`payment-service`, `1000 ms`, `jitter=0`, `toxicity=1.0`) is allowlisted.

### Evidence Artifacts (`$HOME/chaospilot-evidence/runner-runs/<experiment-id>/`)

Refuses to overwrite existing directories (`mkdir(exist_ok=False)`). Writes `manifest.json` atomically after every phase transition so interrupted or failed runs stay recorded:

- `manifest.json` — scenario config, git commit, UTC phase timestamps, preflight checks (only the 3 boolean safety flags, never secrets), cleanup status, failure classification, and limitations.
- `summary.json` — strict per-trial metrics (`ttd_from_inject_end_ms`, `ttd_from_inject_begin_ms`, `first_observed_to_confirmation_ms`, `fault_duration_ms`, `fault_removal_to_clearance_ms`, `active_anomaly_duration_ms`, `baseline_anomaly_count`, nanosecond-precision `duration_ms`), `traffic` with explicit `provenance` (`"script_summary"` | `"derived_from_records"` | `"unavailable"`) and `completeness` (`elapsed_s`/`effective_rps` remain `null` when derived; coarse timestamp-span rate labeled separately), and `evidence_completeness` (separating run success from partial evidence), with `incident_resolution_claimed: false` and `is_statistical_average: false`.
- `traffic.log`, `fault-inject.txt`, `fault-clear.txt`, `timeline.jsonl`
- `proxy-initial.json`, `proxy-during-fault.json`, `proxy-final.json`
- `reliability-at-detection.json`, `reliability-report.json`
- `prometheus-exports.json`, `api.log` (time-bounded `docker logs --since ... --until ...`)

### Exit Codes & Failure Classifications

| Exit Code | Classification | Meaning |
|---:|---|---|
| `0` | `COMPLETED` | Baseline OK, expected anomaly detected, fault removed & verified, anomaly cleared |
| `2` | `INVALID_ARGS` | Invalid CLI flag, non-local endpoint, or non-allowlisted scenario |
| `10` | `LOCKED` | Another runner instance holds `$HOME/chaospilot-evidence/.experiment-runner.lock` |
| `11` | `PREFLIGHT_FAILED` | API/Prometheus unready, Toxiproxy disabled/dirty, unsafe flags, active anomalies, or dir collision |
| `12` | `BASELINE_FAILED` | Premature traffic exit, non-2xx baseline requests, insufficient traffic, or baseline anomaly |
| `13` | `INJECTION_FAILED` / `INJECTION_AMBIGUOUS` | `fault-inject.sh` exited non-zero or timed out (outcome may be ambiguous) |
| `14` | `DETECTION_TIMEOUT` | Expected anomaly did not open within `--detection-timeout-s` |
| `15` | `UNEXPECTED_ANOMALY` | Wrong service/rule or multiple/duplicate anomaly episodes opened |
| `16` | `CLEARANCE_TIMEOUT` | Managed fault removed & verified, but anomaly did not clear within deadline |
| `17` | `CLEANUP_FAILED` | Targeted `DELETE` or final Toxiproxy verification failed (do **not** assume clean!) |
| `18` | `INTERRUPTED` | Caught `SIGINT` or `SIGTERM`; best-effort targeted cleanup executed |
| `19` | `INTERNAL_ERROR` | Unexpected exception; best-effort targeted cleanup executed |
| `20` | `OPERATOR_INTERVENTION_REQUIRED` | Pre-cleanup inspection failed, proxy was disabled, or observed `chaospilot-latency` config mismatched expected trial spec — runner refused blind mutation |

### Cleanup Procedure & Limitations

- The runner **never** invokes broad `fault-clear.sh` (which deletes all `chaospilot-*` toxics) or `--enable-proxy`. It always inspects `fault-status.sh --json` first, validates `name=chaospilot-latency`, `type=latency`, `stream=downstream`, `latency=1000`, `jitter=0`, and `toxicity=1.0`, refuses mutation on mismatch/disabled/unreachable state, and otherwise issues one targeted `DELETE /proxies/payment-service/toxics/chaospilot-latency` while preserving all other toxics (including other `chaospilot-*` toxics).
- Owned traffic runs in its own POSIX process group (`start_new_session=True`), so `SIGTERM`/`SIGKILL` terminates the parent script and child `curl`/`sleep` tree cleanly.
- Manual recovery if a run exits `13` (`INJECTION_AMBIGUOUS`), `17` (`CLEANUP_FAILED`), `20` (`OPERATOR_INTERVENTION_REQUIRED`), or after `SIGKILL`:
  ```bash
  ./scripts/fault-status.sh
  ./scripts/fault-clear.sh --proxy payment-service
  ```
- **Limitations:** Matching toxic configuration alone cannot prove ownership against concurrent out-of-band modifications. Best-effort cleanup cannot execute after `SIGKILL`, OOM kill, or host power loss. Local `flock` serializes runner instances only and cannot prevent out-of-band Toxiproxy modifications. Ground-truth fault timestamps live exclusively in `manifest.json`/`summary.json`, never fabricated in the reliability API.
