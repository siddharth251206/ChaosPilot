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
| `http_requests_total` | `CounterVec` | `method`, `route`, `code` | Total `/payments` requests partitioned by sanitized lowercase HTTP method (`unknown` for non-standard methods), fixed `route="/payments"`, and status code (`200`, `400`, `402`, `405`, `413`, synthetic `499` on no-response caller cancellation, or synthetic `500` on uncommitted panic). |
| `http_request_duration_seconds` | `HistogramVec` | `method`, `route` | `/payments` request latency in seconds with buckets `0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10`. |
| `http_requests_in_flight` | `Gauge` | *(none)* | Current number of active `/payments` requests. |
| `http_request_panics_total` | `CounterVec` | `method`, `route`, `code`, `committed` | Total panicking `/payments` requests (`code` matches `http_requests_total`, `committed="true"` or `"false"`). |

* **Cardinality & Label Hygiene:** `/healthz`, `/readyz`, `/metrics`, `/`, and unmatched routes (`404`) are excluded from business metrics. Request IDs, payment IDs, order IDs, panic messages, and raw request paths are never used as labels.
* **Business vs. Technical Outcomes:** `402 Payment Required` is recorded directly in `http_requests_total{code="402"}` as a normal business decline rather than a separate technical error counter.
* **Cancellation, Panics & Incomplete Requests:**
  * `promhttp.InstrumentHandlerInFlight` wraps the handler and decrements `http_requests_in_flight` via `defer`, so the gauge always returns to zero.
  * A `defer`-based `responseTracker` (supporting `1xx` pass-through, implicit `200` on `Write` or `Flush`/`FlushError`, and `Unwrap`) records `http_requests_total` and `http_request_duration_seconds` exactly once per request without swallowing panics (`net/http.Server` panic semantics preserved).
  * If a handler panics **before** headers are written, `http_requests_total` records synthetic `code="500"` and `http_request_panics_total` increments with `code="500", committed="false"`. If a panic occurs **after** headers are written, `http_requests_total` preserves the committed status code and `http_request_panics_total` increments with that same `code` and `committed="true"`.
  * **Anomaly detection without double-counting:** Compute total technical failures as `sum(http_requests_total{code=~"5.."}) + sum(http_request_panics_total{code!~"5.."})` (so uncommitted panics and panics after HTTP `500` are counted once under `5xx`, while panics after non-`5xx` committed codes such as `200` are counted once via `http_request_panics_total{code!~"5.."}`).
  * If a handler returns normally without writing headers and `r.Context().Err()` is `context.Canceled`, `code="499"` is recorded as a synthetic telemetry classification (not a transmitted HTTP status); otherwise an uncommitted normal return defaults to `code="200"`.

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
