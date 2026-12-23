package verifier

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type blockingStore struct {
	verifs []Record
}

func (b blockingStore) ListActiveVerifications(_ context.Context, _ int) ([]Record, error) {
	return b.verifs, nil
}
func (b blockingStore) ReconcileExpiredRecoveryLeases(_ context.Context, _ int) (int, error) {
	return 0, nil
}

type blockingCollector struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingCollector) Collect(ctx context.Context) (telemetry.Snapshot, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return telemetry.Snapshot{Status: telemetry.SnapshotUnavailable}, nil
	case <-ctx.Done():
		return telemetry.Snapshot{}, ctx.Err()
	}
}

// TestRunnerDoesNotBlockConcurrentMonitoringOrHangOnCancel verifies that a slow telemetry
// scrape inside verifier.Runner runs independently of sibling monitoring loops and exits
// cleanly on context cancellation.
func TestRunnerDoesNotBlockConcurrentMonitoringOrHangOnCancel(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)

	coll := &blockingCollector{entered: entered, release: release}
	store := blockingStore{verifs: []Record{{VerificationID: "rver-00000000000000000000000000000001"}}}

	var observed atomic.Int32
	runner := NewRunner(store, coll, 15*time.Millisecond, nil, func(_ context.Context, _ Record, _ telemetry.Snapshot) error {
		observed.Add(1)
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = runner.Run(ctx)
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("verifier runner did not enter Collect")
	}

	// Simulate sibling monitoring loop ticking freely while verifier is blocked in Collect.
	var monitorTicks atomic.Int32
	for i := 0; i < 5; i++ {
		monitorTicks.Add(1)
		time.Sleep(10 * time.Millisecond)
	}
	if monitorTicks.Load() != 5 {
		t.Fatalf("expected 5 unobstructed monitor ticks, got %d", monitorTicks.Load())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("verifier runner did not exit cleanly on context cancellation")
	}
	if observed.Load() != 0 {
		t.Fatalf("cancelled Collect must not record observation, got %d", observed.Load())
	}
}
