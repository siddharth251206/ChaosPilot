package verifier

import (
	"context"
	"log/slog"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

// SnapshotCollector abstracts telemetry.Collector for deterministic poller testing.
type SnapshotCollector interface {
	Collect(ctx context.Context) (telemetry.Snapshot, error)
}

// PollerStore abstracts the PostgreSQL verification polling operations.
type PollerStore interface {
	ListActiveVerifications(ctx context.Context, limit int) ([]Record, error)
	ReconcileExpiredRecoveryLeases(ctx context.Context, limit int) (int, error)
}

// Runner periodically polls active recovery_verifications (surviving restarts)
// and reconciles expired EXECUTING recovery leases without blocking monitoring.
type Runner struct {
	store     PollerStore
	collector SnapshotCollector
	onObserve func(ctx context.Context, rec Record, snap telemetry.Snapshot) error
	interval  time.Duration
	logger    *slog.Logger
}

// NewRunner constructs a bounded verification polling Runner.
func NewRunner(
	store PollerStore,
	collector SnapshotCollector,
	interval time.Duration,
	logger *slog.Logger,
	onObserve func(ctx context.Context, rec Record, snap telemetry.Snapshot) error,
) *Runner {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &Runner{
		store:     store,
		collector: collector,
		onObserve: onObserve,
		interval:  interval,
		logger:    logger,
	}
}

// Run ticks until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			r.Step(ctx)
		}
	}
}

// Step performs one bounded reconciliation and verification sweep.
func (r *Runner) Step(ctx context.Context) {
	if rec, err := r.store.ReconcileExpiredRecoveryLeases(ctx, 20); err != nil && ctx.Err() == nil && r.logger != nil {
		r.logger.Warn("recovery lease reconciliation failed", "error", err.Error())
	} else if rec > 0 && r.logger != nil {
		r.logger.Warn("reconciled expired recovery execution leases to UNCERTAIN", "count", rec)
	}

	active, err := r.store.ListActiveVerifications(ctx, 20)
	if err != nil || len(active) == 0 {
		return
	}
	snap, err := r.collector.Collect(ctx)
	if err != nil {
		if ctx.Err() == nil && r.logger != nil {
			r.logger.Warn("verification telemetry collection failed", "error", err.Error())
		}
		return
	}
	for _, rec := range active {
		if ctx.Err() != nil {
			return
		}
		if err := r.onObserve(ctx, rec, snap); err != nil && r.logger != nil {
			r.logger.Warn("verification observation failed",
				"verification_id", rec.VerificationID,
				"error", err.Error(),
			)
		}
	}
}
