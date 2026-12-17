# Payment Service

`workloads/payment-service` is a standalone simulated payment HTTP service built for **ChaosPilot** workload testing using only the Go standard library.

---

## Endpoints

All responses use `Content-Type: application/json; charset=utf-8` and echo a valid single `X-Request-ID` header (or generate a fresh 128-bit `req-...` ID when absent, invalid, or duplicated). Payment IDs (`pay-...`) are likewise generated with 128-bit `crypto/rand` entropy.

| Method | Path | Status Codes | Description |
| :--- | :--- | :--- | :--- |
| `GET`, `HEAD` | `/healthz` | `200 OK` | Liveness check (`{"status":"alive"}`). |
| `GET`, `HEAD` | `/readyz` | `200 OK`, `503 Service Unavailable` | Readiness check (`{"status":"ready"}` or `{"status":"not_ready"}`). |
| `GET`, `HEAD` | `/` | `200 OK` | Service info (`service`, `version`, `status`). |
| `GET` | `/metrics` | `200 OK` | Prometheus text exposition of business request metrics. |
| `POST` | `/payments` | `200 OK`, `400`, `402`, `413` | Validates payment payload and returns simulated `approved` or `declined` decision. |

* Unknown paths return `404 Not Found` (`{"error":"not_found","message":"..."}`).
* Unsupported methods return `405 Method Not Allowed` with an `Allow` header and JSON error body.

---

## Prometheus Metrics

`GET /metrics` exposes a per-server Prometheus registry instrumenting only the `/payments` business route:

| Metric | Type | Labels | Description |
| :--- | :--- | :--- | :--- |
| `http_requests_total` | `CounterVec` | `method`, `route`, `code` | Total `/payments` requests partitioned by sanitized lowercase HTTP method (`unknown` for non-standard methods), fixed `route="/payments"`, and HTTP status code (`200`, `400`, `402`, `405`, `413`). |
| `http_request_duration_seconds` | `HistogramVec` | `method`, `route` | `/payments` request latency in seconds with buckets `0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 10`. |
| `http_requests_in_flight` | `Gauge` | *(none)* | Current number of active `/payments` requests. |

* **Cardinality & Label Hygiene:** `/healthz`, `/readyz`, `/metrics`, `/`, and unmatched routes (`404`) are excluded from business metrics. Request IDs, payment IDs, order IDs, and raw request paths are never used as labels.
* **Business vs. Technical Outcomes:** `402 Payment Required` is recorded directly in `http_requests_total{code="402"}` as a normal business decline rather than a separate technical error counter.
* **Panics & Incomplete Requests:** `promhttp.InstrumentHandlerInFlight` decrements `http_requests_in_flight` inside `defer`, so a panic still returns the gauge to zero. `InstrumentHandlerCounter` and `InstrumentHandlerDuration` record after `next.ServeHTTP` returns normally, so panicking handlers do not record misleading counts or latencies. If a handler exits without calling `WriteHeader`, `promhttp`'s response delegator defaults `code` to `200` (all Payment Service handlers explicitly write status codes).

---

## Configuration

| Variable | Default | Valid Values | Description |
| :--- | :--- | :--- | :--- |
| `CHAOSPILOT_LISTEN_ADDR` | `:8082` | Non-empty host:port | TCP listen address. |
| `CHAOSPILOT_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` | Minimum `log/slog` JSON log level. |
| `CHAOSPILOT_SHUTDOWN_TIMEOUT` | `10s` | Positive Go duration | Graceful shutdown deadline. |
| `CHAOSPILOT_MAX_PAYMENT_CENTS` | `1000000` | Positive integer (`int64`) | Amounts above this limit return `402 Payment Required` (`declined`). |

---

## Running Locally & Testing

From `workloads/payment-service/`:

```bash
go run ./cmd/payment-service
```

Verification:

```bash
gofmt -l .
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

---

## Example `curl` Requests

```bash
# Approved payment
curl -i -X POST http://localhost:8082/payments \
  -H "Content-Type: application/json" \
  -H "X-Request-ID: demo-req-001" \
  -d '{"order_id":"ord-100","amount_cents":2500,"currency":"USD"}'

# Declined payment (exceeds default 1000000 cents limit)
curl -i -X POST http://localhost:8082/payments \
  -H "Content-Type: application/json" \
  -d '{"order_id":"ord-101","amount_cents":2500000,"currency":"USD"}'

# Health check
curl -i http://localhost:8082/healthz

# Prometheus metrics
curl -i http://localhost:8082/metrics
```
