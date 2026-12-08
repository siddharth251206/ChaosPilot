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
| `POST` | `/payments` | `200 OK`, `400`, `402`, `413` | Validates payment payload and returns simulated `approved` or `declined` decision. |

* Unknown paths return `404 Not Found` (`{"error":"not_found","message":"..."}`).
* Unsupported methods return `405 Method Not Allowed` with an `Allow` header and JSON error body.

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
```
