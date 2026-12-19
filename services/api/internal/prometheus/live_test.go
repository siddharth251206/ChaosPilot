package prometheus

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLivePrometheusQueries is an opt-in verification test against a running Prometheus instance.
// Run manually with:
//
//	CHAOSPILOT_RUN_LIVE_PROMETHEUS_TESTS=1 go test -v ./internal/prometheus -run TestLivePrometheusQueries
func TestLivePrometheusQueries(t *testing.T) {
	if os.Getenv("CHAOSPILOT_RUN_LIVE_PROMETHEUS_TESTS") != "1" {
		t.Skip("set CHAOSPILOT_RUN_LIVE_PROMETHEUS_TESTS=1 to run live Prometheus verification")
	}

	baseURL := os.Getenv("CHAOSPILOT_PROMETHEUS_BASE_URL")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:9090"
	}

	c, err := New(baseURL, DefaultTimeout)
	if err != nil {
		t.Fatalf("New(%q): %v", baseURL, err)
	}
	defer c.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, job := range []string{"order-service", "payment-service"} {
		res, err := c.Query(ctx, `up{job="`+job+`"}`, time.Time{})
		if err != nil {
			t.Fatalf("query up{%s}: %v", job, err)
		}
		if len(res.Samples) != 1 || !res.Samples[0].IsFinite() {
			t.Fatalf("unexpected up{%s} samples: %+v", job, res.Samples)
		}
		t.Logf("up{job=%q} = %s (finite=%v, ts=%.3f)", job, res.Samples[0].RawValue, res.Samples[0].IsFinite(), res.Samples[0].Timestamp)
	}

	emptyRes, err := c.Query(ctx, "chaospilot_intentionally_nonexistent_metric", time.Time{})
	if err != nil {
		t.Fatalf("query nonexistent metric: %v", err)
	}
	if len(emptyRes.Samples) != 0 {
		t.Fatalf("expected empty vector for nonexistent metric, got %+v", emptyRes.Samples)
	}
	t.Logf("nonexistent metric returned empty vector (0 samples)")
}
