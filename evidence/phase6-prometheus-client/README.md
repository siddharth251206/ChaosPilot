# Phase 6.1 — Prometheus Query Client Live Verification Evidence

- **File:** [live-test-output.txt](live-test-output.txt)
- **Provenance:** Developer-executed live run of `TestLivePrometheusQueries` against the running local Prometheus instance (`http://127.0.0.1:9090`).
- **Command:** `cd services/api && CHAOSPILOT_RUN_LIVE_PROMETHEUS_TESTS=1 go test -v ./internal/prometheus -run TestLivePrometheusQueries`
- **Results:** Both `up{job="order-service"}` and `up{job="payment-service"}` returned finite `1`; nonexistent metric returned an empty vector (`0` samples).
- **Note:** Package test execution time (`0.008s` / `0.01s`) is **not** an individual query latency measurement or performance benchmark.
