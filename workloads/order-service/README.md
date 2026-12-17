# Order Service

`workloads/order-service` is an independent Go HTTP service for **ChaosPilot** workload testing. It accepts order creation requests, validates payloads, invokes `workloads/payment-service` over HTTP/JSON without automatic retries, and maps downstream outcomes to explicit HTTP statuses.

---

## Endpoints

All responses use `Content-Type: application/json; charset=utf-8` and echo a valid single `X-Request-ID` header (or generate a fresh 128-bit `req-...` ID when absent, invalid, or duplicated), forwarding the same `X-Request-ID` to Payment Service.

| Method | Path | Status Codes | Description |
| :--- | :--- | :--- | :--- |
| `GET`, `HEAD` | `/healthz` | `200 OK` | Liveness check (`{"status":"alive"}`). |
| `GET`, `HEAD` | `/readyz` | `200 OK`, `503 Service Unavailable` | Readiness check (`{"status":"ready"}` or `{"status":"not_ready"}`). |
| `GET`, `HEAD` | `/` | `200 OK` | Service info (`service`, `version`, `status`). |
| `GET` | `/metrics` | `200 OK` | Prometheus exposition of inbound HTTP and outbound dependency metrics. |
| `POST` | `/orders` | `201`, `400`, `402`, `413`, `502`, `504` | Validates order payload, creates 128-bit `ord-...` ID, calls Payment Service, and returns order outcome. |

* Unknown paths return `404 Not Found` (`{"error":"not_found","message":"..."}`).
* Unsupported methods return `405 Method Not Allowed` with an `Allow` header and JSON error body.

---

## Prometheus Metrics

`GET /metrics` exposes a per-server Prometheus registry combining inbound `/orders` HTTP metrics and outbound `PaymentClient` dependency metrics:

### Inbound HTTP Metrics (`/orders` only)

| Metric | Type | Labels | Description |
| :--- | :--- | :--- | :--- |
| `http_requests_total` | `CounterVec` | `method`, `route`, `code` | Total `/orders` requests by sanitized lowercase HTTP method (`unknown` for non-standard methods), fixed `route="/orders"`, and HTTP status code. |
| `http_request_duration_seconds` | `HistogramVec` | `method`, `route` | `/orders` latency in seconds (`0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 10`). |
| `http_requests_in_flight` | `Gauge` | *(none)* | Active `/orders` requests currently being processed. |

### Outbound Dependency Metrics

| Metric | Type | Labels | Description |
| :--- | :--- | :--- | :--- |
| `dependency_requests_total` | `CounterVec` | `dependency`, `operation`, `outcome` | Terminal outcomes for `dependency="payment-service"`, `operation="create_payment"`. |
| `dependency_request_duration_seconds` | `HistogramVec` | `dependency`, `operation` | Full logical operation duration (request marshaling, HTTP round-trip, body read, JSON decode, contract validation) using the same buckets as inbound metrics. |
| `dependency_requests_in_flight` | `GaugeVec` | `dependency`, `operation` | Active outbound `create_payment` operations currently in flight. |

### Outcome Classification & Precedence

Each completed `ProcessPayment` call records **exactly one** terminal outcome in strict precedence order:

1. `canceled` — Incoming caller context canceled (`r.Context().Err() == context.Canceled`) before or during the dependency call.
2. `timeout` — Outbound payment deadline or `net.Error` timeout (`DeadlineExceeded`) expired while caller remained connected.
3. `transport_error` — Dial/DNS/TLS failure, connection refused, or stream read I/O failure prior to receiving a complete response.
4. `invalid_response` — Response exceeded 64 KiB (`maxUpstreamBodyBytes`) or failed JSON decode / contract validation (on `200`/`402`).
5. `upstream_error` — Unexpected HTTP status code from upstream (anything other than `200` or `402`).
6. `declined` — Validated HTTP `402` response with `"status":"declined"`.
7. `success` — Validated HTTP `200` response with `"status":"approved"`.

### Instrumentation Boundaries & Known Limitations

* `/healthz`, `/readyz`, `/metrics`, `/`, and unmatched `404` routes are excluded from business metrics.
* Invalid incoming order requests rejected before calling `PaymentClient` (`400` / `413` / `405`) increment inbound HTTP metrics only and do **not** increment outbound dependency metrics.
* Raw URLs, error strings, request IDs, order IDs, customer IDs, and payment IDs are never used as labels.
* **No-write caller cancellation on inbound `promhttp`:** When a caller disconnects mid-request, `order-service` stops without writing a response body (`status: 499` in structured logs) and records outbound `outcome="canceled"`; however, `promhttp.InstrumentHandlerCounter` defaults `code="200"` if an inner handler returns without calling `WriteHeader`.
* **Mid-body connection drops:** If Payment Service sends HTTP `200` headers and resets the TCP stream mid-body, `io.ReadAll` returns an I/O error before JSON decoding and is classified as `transport_error` rather than `invalid_response`.
* **No runtime/process collectors:** Custom per-server registries exclude default `go_*` and `process_*` collectors.

---

## Downstream Failure & Timeout Semantics

* **Payment approved (`200`):** Returns `201 Created` (`"status":"confirmed"`).
* **Payment declined (`402`):** Returns `402 Payment Required` (`"status":"payment_declined"`).
* **Payment Service unavailable / `5xx` / invalid response:** Returns `502 Bad Gateway` (`"error":"payment_unavailable"`).
* **Payment timeout (`504`):** Returns `504 Gateway Timeout` with `"error":"payment_outcome_unknown"` and the generated `"order_id"`. A timeout does **not** imply the payment failed or was reversed, and Order Service does **not** automatically retry.
* **Caller cancellation:** If the incoming caller disconnects (`context.Canceled`), Order Service stops processing and logs the cancellation without writing a misleading response or reporting a Payment Service outage.

> **Limitation — No Persistent Idempotency or Reconciliation:** Because this MVP workload has no database, `order-service` does not persist order records, deduplicate client retries with idempotency keys, or reconcile uncertain `payment_outcome_unknown` (`504`) transactions out-of-band.

---

## Configuration

| Variable | Default | Valid Values | Description |
| :--- | :--- | :--- | :--- |
| `CHAOSPILOT_LISTEN_ADDR` | `:8081` | Non-empty host:port | TCP listen address. |
| `CHAOSPILOT_PAYMENT_BASE_URL` | `http://127.0.0.1:8082` | `http`/`https` URL with host | Base URL for Payment Service. |
| `CHAOSPILOT_PAYMENT_TIMEOUT` | `2s` | Positive Go duration | Outbound Payment Service call timeout (`WriteTimeout` scales above this). |
| `CHAOSPILOT_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` | Minimum `log/slog` JSON log level. |
| `CHAOSPILOT_SHUTDOWN_TIMEOUT` | `10s` | Positive Go duration | Graceful shutdown deadline. |

---

## Running Locally & Testing

Start Payment Service first (in `workloads/payment-service/`):

```bash
go run ./cmd/payment-service
```

Then start Order Service (in `workloads/order-service/`):

```bash
go run ./cmd/order-service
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
# Confirmed order
curl -i -X POST http://localhost:8081/orders \
  -H "Content-Type: application/json" \
  -H "X-Request-ID: demo-order-001" \
  -d '{"customer_id":"cust-123","item_id":"sku-keyboard","quantity":2,"amount_cents":2500,"currency":"USD"}'

# Declined payment (exceeds Payment Service default 1000000 cents limit)
curl -i -X POST http://localhost:8081/orders \
  -H "Content-Type: application/json" \
  -d '{"customer_id":"cust-123","item_id":"sku-server","quantity":1,"amount_cents":2500000,"currency":"USD"}'

# Health check
curl -i http://localhost:8081/healthz

# Prometheus metrics
curl -i http://localhost:8081/metrics
```
