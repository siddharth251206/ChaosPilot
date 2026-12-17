# Phase 4 Prometheus Deployment Verification Evidence

This directory stores raw, non-sensitive verification artifacts captured during local Phase 4 validation against the running Docker Compose stack (`deploy/compose.yaml`).

## Environment

- Captured: `2026-12-17T18:40:26Z` (see [environment.txt](environment.txt))
- Kernel: `Linux 6.6.87.2-microsoft-standard-WSL2 x86_64`
- Go toolchain: `go version go1.27.4 linux/amd64`
- Docker: `Docker version 29.4.3, build 055a478` / `Docker Compose version v5.1.4`
- Prometheus image: `prom/prometheus:v3.17.0` (`a6f2ddb4d32d`)

## Artifacts

| File | Description | Reproduction Command |
|---|---|---|
| `environment.txt` | Host kernel, Go, and Docker versions at capture time | `date -u +"%Y-%m-%dT%H:%M:%SZ" && uname -srm && go version && docker --version && docker compose version` |
| `go-test-api.txt` | `services/api` race-detector test output | `cd services/api && go test -race -count=1 ./...` |
| `go-test-payment-service.txt` | `workloads/payment-service` race-detector test output | `cd workloads/payment-service && go test -race -count=1 ./...` |
| `go-test-order-service.txt` | `workloads/order-service` race-detector test output | `cd workloads/order-service && go test -race -count=1 ./...` |
| `docker-images.txt` | Local `docker images` table showing `payment-service:v1` (`1.44GB`) vs multi-stage images | `docker images --format "table {{.Repository}}\t{{.Tag}}\t{{.ID}}\t{{.Size}}"` |
| `promtool-check.txt` | Official `promtool` validation of `deploy/prometheus/prometheus.yml` | `docker run --rm -v "$(pwd)/deploy/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro" --entrypoint promtool prom/prometheus:v3.17.0 check config /etc/prometheus/prometheus.yml` |
| `prometheus-targets.json` | Live `/api/v1/targets` response showing both workload targets `up` | `curl -fsS http://127.0.0.1:9090/api/v1/targets` |
| `promql-up.json` | Live `/api/v1/query?query=up` response from Prometheus | `curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=up'` |
