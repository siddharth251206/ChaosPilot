package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

// JobStore defines the durable queue, budget, and cooldown repository boundary.
type JobStore interface {
	EnsureDispatchBudget(ctx context.Context, budgetKey string, maxModelCalls int) (postgres.DispatchBudget, error)
	ClaimNextDispatchJob(ctx context.Context, req postgres.ClaimDispatchRequest) (postgres.ClaimDispatchOutcome, error)
	FinalizeDispatchJob(ctx context.Context, req postgres.FinalizeDispatchRequest) (postgres.DispatchJob, error)
	ReconcileExpiredDispatchLeases(ctx context.Context, budgetKey string, limit int) ([]postgres.DispatchJob, error)
}

// Runner executes investigations using the existing frozen-context orchestrator.
type Runner interface {
	Trigger(ctx context.Context, req investigator.TriggerRequest) (investigator.TriggerOutcome, error)
}

// Config configures the decoupled asynchronous investigation dispatcher.
type Config struct {
	Workers           int
	PollInterval      time.Duration
	BudgetKey         string
	MaxModelCalls     int
	MaxModelAttempts  int
	ServiceCooldown   time.Duration
	ExecutionTimeout  time.Duration
	LeaseDuration     time.Duration
	ReconcileInterval time.Duration
	OnReconcile       func(ctx context.Context)
	Logger            *slog.Logger
}

// Dispatcher polls durable PENDING dispatch jobs in a bounded worker pool completely
// decoupled from monitoring.Runner. Never retries ambiguous/UNCERTAIN executions.
type Dispatcher struct {
	store  JobStore
	runner Runner
	cfg    Config
}

// New constructs a validated Dispatcher. LeaseDuration must strictly exceed ExecutionTimeout.
func New(store JobStore, runner Runner, cfg Config) (*Dispatcher, error) {
	if store == nil {
		return nil, fmt.Errorf("dispatcher store must not be nil")
	}
	if runner == nil {
		return nil, fmt.Errorf("dispatcher runner must not be nil")
	}
	if cfg.Workers < 1 || cfg.Workers > 4 {
		return nil, fmt.Errorf("dispatcher workers must be 1..4, got %d", cfg.Workers)
	}
	if cfg.PollInterval <= 0 {
		return nil, fmt.Errorf("dispatcher poll interval must be positive")
	}
	if cfg.BudgetKey == "" {
		cfg.BudgetKey = postgres.GlobalBudgetKey
	}
	if cfg.MaxModelCalls < 0 {
		return nil, fmt.Errorf("dispatcher max model calls must be >= 0")
	}
	if cfg.MaxModelAttempts < 1 {
		return nil, fmt.Errorf("dispatcher max model attempts must be >= 1")
	}
	if cfg.ServiceCooldown < 0 {
		return nil, fmt.Errorf("dispatcher service cooldown must not be negative")
	}
	if cfg.ExecutionTimeout <= 0 || cfg.LeaseDuration <= cfg.ExecutionTimeout {
		return nil, fmt.Errorf("dispatcher lease duration (%s) must strictly exceed execution timeout (%s)", cfg.LeaseDuration, cfg.ExecutionTimeout)
	}
	if cfg.ReconcileInterval <= 0 {
		half := cfg.LeaseDuration / 2
		if half > 15*time.Second {
			half = 15 * time.Second
		}
		if half <= 0 {
			half = 5 * time.Second
		}
		cfg.ReconcileInterval = half
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Dispatcher{store: store, runner: runner, cfg: cfg}, nil
}

// Run reconciles expired DISPATCHING leases on startup AND periodically while running
// (moving them to UNCERTAIN, never PENDING) and runs bounded worker goroutines until ctx is canceled.
func (d *Dispatcher) Run(ctx context.Context) error {
	budget, err := d.store.EnsureDispatchBudget(ctx, d.cfg.BudgetKey, d.cfg.MaxModelCalls)
	if err != nil {
		d.cfg.Logger.Warn("dispatch budget initialization failed", "error", err.Error())
	} else if budget.MaxModelCalls != d.cfg.MaxModelCalls {
		d.cfg.Logger.Warn("persisted dispatch budget differs from configured value (DB value preserved)",
			"budget_key", d.cfg.BudgetKey,
			"persisted_max_model_calls", budget.MaxModelCalls,
			"configured_max_model_calls", d.cfg.MaxModelCalls,
			"consumed_calls", budget.ConsumedCalls,
			"reserved_calls", budget.ReservedCalls,
		)
	}
	d.reconcileOnce(ctx, "startup")

	d.cfg.Logger.Info("automatic investigation dispatcher started",
		"workers", d.cfg.Workers,
		"poll_interval", d.cfg.PollInterval.String(),
		"reconcile_interval", d.cfg.ReconcileInterval.String(),
		"max_model_calls", d.cfg.MaxModelCalls,
		"max_model_attempts", d.cfg.MaxModelAttempts,
		"service_cooldown", d.cfg.ServiceCooldown.String(),
	)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.reconcileLoop(ctx)
	}()
	for i := 0; i < d.cfg.Workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			d.workerLoop(ctx, workerID)
		}(i + 1)
	}
	wg.Wait()
	d.cfg.Logger.Info("automatic investigation dispatcher stopped")
	return nil
}

func (d *Dispatcher) reconcileOnce(ctx context.Context, trigger string) {
	if reconciled, err := d.store.ReconcileExpiredDispatchLeases(ctx, d.cfg.BudgetKey, 50); err != nil && ctx.Err() == nil {
		d.cfg.Logger.Warn("dispatch lease reconciliation failed", "trigger", trigger, "error", err.Error())
	} else if len(reconciled) > 0 {
		d.cfg.Logger.Warn("reconciled expired dispatch leases to UNCERTAIN", "trigger", trigger, "count", len(reconciled))
	}
	if d.cfg.OnReconcile != nil && ctx.Err() == nil {
		d.cfg.OnReconcile(ctx)
	}
}

func (d *Dispatcher) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(d.cfg.ReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.reconcileOnce(ctx, "periodic")
		}
	}
}

func (d *Dispatcher) workerLoop(ctx context.Context, workerID int) {
	ticker := time.NewTicker(d.cfg.PollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}
		didWork, err := d.ProcessOne(ctx)
		if err != nil && ctx.Err() == nil {
			d.cfg.Logger.Warn("dispatch worker cycle error", "worker_id", workerID, "error", err.Error())
		}
		if didWork && ctx.Err() == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessOne attempts to claim and execute at most one PENDING job.
// Returns didWork=true if a job was claimed (DISPATCHING) or deterministically SUPPRESSED.
func (d *Dispatcher) ProcessOne(ctx context.Context) (bool, error) {
	outcome, err := d.store.ClaimNextDispatchJob(ctx, postgres.ClaimDispatchRequest{
		BudgetKey:        d.cfg.BudgetKey,
		MaxModelCalls:    d.cfg.MaxModelCalls,
		MaxModelAttempts: d.cfg.MaxModelAttempts,
		ServiceCooldown:  d.cfg.ServiceCooldown,
		LeaseDuration:    d.cfg.LeaseDuration,
	})
	if err != nil {
		return false, err
	}
	if outcome.Job == nil {
		return false, nil
	}
	job := *outcome.Job
	if job.Status == postgres.DispatchSuppressed {
		d.cfg.Logger.Info("dispatch job suppressed",
			"job_id", job.JobID,
			"incident_id", job.IncidentID,
			"opening_event_id", job.OpeningEventID,
			"reason", job.Reason,
		)
		return true, nil
	}

	// Execute outside any PostgreSQL transaction via the existing frozen-context orchestrator.
	execCtx, cancelExec := context.WithTimeout(ctx, d.cfg.ExecutionTimeout)
	trigOut, trigErr := d.runner.Trigger(execCtx, investigator.TriggerRequest{
		IncidentID:     job.IncidentID,
		OpeningEventID: job.OpeningEventID,
	})
	cancelExec()

	finReq := classifyDispatchResult(job, d.cfg.BudgetKey, trigOut, trigErr)

	// Brief detached finalization context so shutdown/cancellation still settles the job & budget.
	finCtx, cancelFin := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFin()
	finalized, finErr := d.store.FinalizeDispatchJob(finCtx, finReq)
	if finErr != nil {
		d.cfg.Logger.Error("failed to finalize dispatch job",
			"job_id", job.JobID,
			"attempted_status", string(finReq.Status),
			"error", finErr.Error(),
		)
		return true, finErr
	}
	d.cfg.Logger.Info("dispatch job finalized",
		"job_id", finalized.JobID,
		"incident_id", finalized.IncidentID,
		"opening_event_id", finalized.OpeningEventID,
		"status", string(finalized.Status),
		"reason", finalized.Reason,
		"investigation_id", finalized.InvestigationID,
	)
	return true, nil
}

func classifyDispatchResult(job postgres.DispatchJob, budgetKey string, out investigator.TriggerOutcome, err error) postgres.FinalizeDispatchRequest {
	base := postgres.FinalizeDispatchRequest{
		JobID:           job.JobID,
		ExpectedVersion: job.Version,
		OwnerToken:      job.OwnerToken,
		BudgetKey:       budgetKey,
	}
	if err != nil {
		switch {
		case errors.Is(err, investigation.ErrAuthorizationRequired):
			zero := 0
			base.Status = postgres.DispatchSuppressed
			base.Reason = "authorization_required"
			base.ConsumedModelAttempts = &zero
			return base
		case errors.Is(err, investigatorclient.ErrNotConfigured),
			errors.Is(err, investigatorclient.ErrNotFound),
			errors.Is(err, investigatorclient.ErrBadRequest),
			errors.Is(err, investigatorclient.ErrUnavailable),
			errors.Is(err, investigation.ErrInvalid):
			// Pre-execution failure before paid model call.
			zero := 0
			base.Status = postgres.DispatchFailed
			base.Reason = "pre_execution_failed"
			base.ConsumedModelAttempts = &zero
			return base
		default:
			// Ambiguous failure or cancellation post-claim: keep ConsumedModelAttempts=nil
			// so budget settlement conservatively retains full reserved_model_attempts.
			base.Status = postgres.DispatchUncertain
			base.Reason = "ambiguous_execution_error"
			return base
		}
	}

	rec := out.Record
	base.InvestigationID = rec.InvestigationID
	if out.Replayed {
		zero := 0
		base.Status = postgres.DispatchDispatched
		base.Reason = "replayed_completed"
		base.ConsumedModelAttempts = &zero
		return base
	}
	switch rec.Status {
	case investigation.StatusCompleted, investigation.StatusInsufficientEvidence:
		base.Status = postgres.DispatchDispatched
		base.Reason = stringsLower(string(rec.Status))
		if rec.Telemetry.ModelRequestsInitiated != nil {
			v := *rec.Telemetry.ModelRequestsInitiated
			base.ConsumedModelAttempts = &v
		} else {
			v := job.ReservedModelAttempts
			base.ConsumedModelAttempts = &v
		}
		return base
	case investigation.StatusFailed:
		base.Status = postgres.DispatchFailed
		base.Reason = rec.FailureReason
		if rec.Telemetry.ModelRequestsInitiated != nil {
			v := *rec.Telemetry.ModelRequestsInitiated
			base.ConsumedModelAttempts = &v
		}
		return base
	default:
		// TIMED_OUT or UNCERTAIN: never auto-retry, retain conservative budget charge.
		base.Status = postgres.DispatchUncertain
		base.Reason = rec.FailureReason
		if base.Reason == "" {
			base.Reason = stringsLower(string(rec.Status))
		}
		return base
	}
}

func stringsLower(s string) string {
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}
