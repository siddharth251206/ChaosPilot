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
| `POST` | `/orders` | `201`, `400`, `402`, `413`, `502`, `504` | Validates order payload, creates 128-bit `ord-...` ID, calls Payment Service, and returns order outcome. |

* Unknown paths return `404 Not Found` (`{"error":"not_found","message":"..."}`).
* Unsupported methods return `405 Method Not Allowed` with an `Allow` header and JSON error body.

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
```
