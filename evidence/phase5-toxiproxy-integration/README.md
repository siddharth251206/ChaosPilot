# Phase 5.1 — Toxiproxy Integration Verification Evidence

Captured non-destructively against the running 5-container Compose stack (`2026-12-18T18:16:50Z`).

## Artifacts

| File | Description |
|---|---|
| `compose-ps.txt` | `docker compose ps` confirming all 5 containers (`chaospilot-api`, `order-service`, `payment-service`, `prometheus`, `toxiproxy`) are running/healthy |
| `order-env.txt` | `CHAOSPILOT_PAYMENT_BASE_URL=http://toxiproxy:8666` inside `chaospilot-order-service-1` |
| `toxiproxy-proxies.json` | `GET http://127.0.0.1:8474/proxies` confirming `payment-service` (`[::]:8666 -> payment-service:8082`, `enabled: true`, `toxics: []`) |
| `order-201.http` | `POST /orders` (`2500` cents) returning `201 Created` with `X-Request-Id: req-phase51-verify-201` |
| `order-402.http` | `POST /orders` (`2500000` cents) returning `402 Payment Required` with `X-Request-Id: req-phase51-verify-402` |
| `payment-request-id-logs.txt` | `chaospilot-payment-service-1` logs showing both `request_id`s propagated through Toxiproxy |
| `order-metrics-before.txt` / `order-metrics-after.txt` | `order-service` `/metrics` showing `+1` each on `201`/`success` and `402`/`declined` |
| `prometheus-targets.json` | `GET http://127.0.0.1:9090/api/v1/targets` confirming `order-service` and `payment-service` remain `up` |
