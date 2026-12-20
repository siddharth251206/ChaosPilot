package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
)

// TestLiveTelemetrySnapshot is an opt-in verification test against a running Prometheus instance.
// Generate healthy traffic first if needed, then run:
//
//	CHAOSPILOT_RUN_LIVE_TELEMETRY_TESTS=1 go test -v ./internal/telemetry -run TestLiveTelemetrySnapshot
func TestLiveTelemetrySnapshot(t *testing.T) {
	if os.Getenv("CHAOSPILOT_RUN_LIVE_TELEMETRY_TESTS") != "1" {
		t.Skip("set CHAOSPILOT_RUN_LIVE_TELEMETRY_TESTS=1 to run live telemetry verification")
	}

	baseURL := os.Getenv("CHAOSPILOT_PROMETHEUS_BASE_URL")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:9090"
	}

	client, err := prometheus.New(baseURL, prometheus.DefaultTimeout)
	if err != nil {
		t.Fatalf("prometheus.New: %v", err)
	}
	defer client.CloseIdleConnections()

	col, err := New(client, Config{Window: DefaultWindow})
	if err != nil {
		t.Fatalf("telemetry.New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), DefaultCollectionTimeout)
	defer cancel()

	snap, err := col.Collect(ctx)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	raw, _ := json.MarshalIndent(snap, "", "  ")
	t.Logf("snapshot:\n%s", string(raw))

	for _, svc := range []string{OrderService, PaymentService} {
		if _, ok := snap.Services[svc]; !ok {
			t.Fatalf("expected service %q in snapshot", svc)
		}
	}
}
