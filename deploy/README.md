# ChaosPilot Local Deployment & Prometheus Query Contracts

`deploy/` contains the local Docker Compose stack and Prometheus scrape configuration for **ChaosPilot** MVP development.

---

## Compose Services (`deploy/compose.yaml`)

* `payment-service` (`127.0.0.1:8082`) — Simulated payment workload exposing `/healthz`, `/readyz`, `/metrics`, and `POST /payments`.
* `toxiproxy` (`127.0.0.1:8474` management API, internal proxy `:8666`) — Pinned `ghcr.io/shopify/toxiproxy:2.12.0` initialized declaratively via [toxiproxy.json](file:///home/shset/projects/ChaosPilot/deploy/toxiproxy/toxiproxy.json) (`payment-service` proxy `0.0.0.0:8666 -> payment-service:8082`, zero active toxics on startup).
* `order-service` (`127.0.0.1:8081`) — Simulated order workload calling `http://toxiproxy:8666` (`CHAOSPILOT_PAYMENT_TIMEOUT=2s`), exposing `/healthz`, `/readyz`, `/metrics`, and `POST /orders`.
* `chaospilot-api` (`127.0.0.1:8080`) — Control-plane API foundation (not instrumented with `/metrics` yet; excluded from Prometheus scrape targets).
* `prometheus` (`127.0.0.1:9090`, image `prom/prometheus:v3.17.0`) — Scrapes `order-service:8081` and `payment-service:8082` on `/metrics` every `5s` (`scrape_timeout: 3s`) with read-only [prometheus.yml](file:///home/shset/projects/ChaosPilot/deploy/prometheus/prometheus.yml), named TSDB volume `prometheus-data`, retention `7d` / `1GB`, and admin/lifecycle APIs disabled. Prometheus does **not** depend on workload health so monitoring remains available during service failures.
* `postgres` (internal network only — no published host port, image `postgres:17.12-alpine3.24`) — Persistent incident database (`postgres-data:/var/lib/postgresql/data`), credentials via gitignored `deploy/.env` (copy from `deploy/.env.example`), `pg_isready` healthcheck. `chaospilot-api` does **not** depend on PostgreSQL yet. Migrations and isolated verification live in [deploy/postgres/](postgres/README.md).

> **Compose Env Note:** Running `docker compose -f deploy/compose.yaml config -q` without `deploy/.env` requires `--env-file deploy/.env.example` (or setting `POSTGRES_PASSWORD` in the environment) because `POSTGRES_PASSWORD` intentionally fails closed with no committed default. Existing non-DB containers can be started explicitly via `docker compose -f deploy/compose.yaml up -d payment-service toxiproxy order-service prometheus chaospilot-api`.

> **MVP Sizing Note:** The `5s` scrape interval, `3s` scrape timeout, `7d` time retention, and `1GB` size retention are local MVP settings for interactive chaos experiments—not production sizing recommendations.

---

## PromQL Query Contracts (1-Minute Rate Window)

All ratio queries preserve `job` identity, guard denominators with `> 0` and `and on (job) (max by (job) (up) == 1)`, and use `or (0 * ...)` on numerators so absent error series evaluate to `0` **only** when the target is UP and traffic exists. Zero traffic, missing telemetry, or `up == 0` yields an empty result rather than a false healthy `0`.

### 1. Scrape target availability
```promql
up{job=~"order-service|payment-service"}
```

### 2. Request throughput (requests/sec)
```promql
sum by (job, route) (rate(http_requests_total[1m]))
```

### 3. HTTP 5xx error rate
```promql
(
  sum by (job) (rate(http_requests_total{code=~"5.."}[1m]))
  or
  (0 * (sum by (job) (rate(http_requests_total[1m])) > 0))
)
/
((sum by (job) (rate(http_requests_total[1m])) > 0) and on (job) (max by (job) (up) == 1))
```

### 4. Technical failure rate (5xx + non-5xx panics, no double-counting)
Counts every HTTP `5xx` (including uncommitted `500` panics and post-`500` panics) plus panics whose committed code was not `5xx` (e.g., `200`/`201`):
```promql
(
  (
    sum by (job) (rate(http_requests_total{code=~"5.."}[1m]))
    or
    (0 * (sum by (job) (rate(http_requests_total[1m])) > 0))
  )
  +
  (
    sum by (job) (rate(http_request_panics_total{code!~"5.."}[1m]))
    or
    (0 * (sum by (job) (rate(http_requests_total[1m])) > 0))
  )
)
/
((sum by (job) (rate(http_requests_total[1m])) > 0) and on (job) (max by (job) (up) == 1))
```

### 5. Business decline rate (`code="402"`)
```promql
(
  sum by (job) (rate(http_requests_total{code="402"}[1m]))
  or
  (0 * (sum by (job) (rate(http_requests_total[1m])) > 0))
)
/
((sum by (job) (rate(http_requests_total[1m])) > 0) and on (job) (max by (job) (up) == 1))
```

### 6. Average request duration (seconds)
```promql
sum by (job, route) (rate(http_request_duration_seconds_sum[1m]))
/
(sum by (job, route) (rate(http_request_duration_seconds_count[1m])) > 0)
```

### 7. Estimated p95 request duration (seconds)
```promql
histogram_quantile(
  0.95,
  sum by (job, route, le) (rate(http_request_duration_seconds_bucket[1m]))
)
```

### 8. Payment dependency throughput (ops/sec)
```promql
sum by (job, dependency, operation) (rate(dependency_requests_total[1m]))
```

### 9. Payment dependency timeout rate
```promql
(
  sum by (job, dependency, operation) (rate(dependency_requests_total{outcome="timeout"}[1m]))
  or
  (0 * (sum by (job, dependency, operation) (rate(dependency_requests_total[1m])) > 0))
)
/
((sum by (job, dependency, operation) (rate(dependency_requests_total[1m])) > 0) and on (job) (max by (job) (up) == 1))
```

### 10. Payment dependency technical failure rate
Includes `timeout`, `transport_error`, `upstream_error`, and `invalid_response` (excludes `success`, business `declined`, and caller `canceled`):
```promql
(
  sum by (job, dependency, operation) (rate(dependency_requests_total{outcome=~"timeout|transport_error|upstream_error|invalid_response"}[1m]))
  or
  (0 * (sum by (job, dependency, operation) (rate(dependency_requests_total[1m])) > 0))
)
/
((sum by (job, dependency, operation) (rate(dependency_requests_total[1m])) > 0) and on (job) (max by (job) (up) == 1))
```

### 11. Payment dependency p95 latency (seconds)
```promql
histogram_quantile(
  0.95,
  sum by (job, dependency, operation, le) (rate(dependency_request_duration_seconds_bucket[1m]))
)
```

### 12. Active inbound and outbound requests
```promql
# Inbound active requests
sum by (job) (http_requests_in_flight)

# Outbound active dependency requests
sum by (job, dependency, operation) (dependency_requests_in_flight)
```

### Counter Resets & Histogram Quantile Notes

* **Counter resets:** Process restarts reset in-memory Prometheus counters to `0`. `rate()` detects counter decreases between consecutive scrapes and compensates automatically, provided at least two samples exist in the `[1m]` window (`5s` scrape interval provides ~12 samples/minute). Short windows immediately after a restart can briefly under-sample until two post-restart scrapes complete.
* **Histogram quantile limits:** `histogram_quantile(0.95, ...)` assumes linear interpolation within the matching `[le]` bucket (`0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10`s). Accuracies are bounded by bucket widths (for example, `0.1s` around the `2s` timeout boundary, or capped at `10s` for `+Inf` tail requests), and low sample counts in `[1m]` can yield noisy quantile estimates.

---

## Verification Commands

```bash
# Validate Compose and Prometheus config
docker compose -f deploy/compose.yaml config -q
docker run --rm --entrypoint promtool \
  -v "$(pwd)/deploy/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro" \
  prom/prometheus:v3.17.0 check config /etc/prometheus/prometheus.yml

# Rebuild/start stack and check targets
docker compose -f deploy/compose.yaml up -d --build
curl -s http://127.0.0.1:9090/-/ready
curl -s http://127.0.0.1:9090/api/v1/targets
```
