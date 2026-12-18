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
```
