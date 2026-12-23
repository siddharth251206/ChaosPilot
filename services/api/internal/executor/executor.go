// Package executor implements ChaosPilot's bounded recovery execution coordinator.
//
// Architectural boundary (ADR-035):
//   - Accepts ONLY an already-persisted AUTHORIZED recovery_actions record.
//   - Acquires a short DB execution claim (owner_token, version, lease_expires_at),
//     executes the typed handler strictly OUTSIDE any database transaction, and
//     finalizes the outcome with DB-clock lease fencing.
//   - Zero blind retries on uncertain remote outcomes.
//   - Ownership fencing protects database writes; it does NOT provide mathematical
//     exactly-once semantics for remote HTTP side effects.
//   - Completing an execution NEVER marks the parent incident RESOLVED (Phase 9.4).
package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/actuator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/verifier"
)

// Store defines the narrow transactional persistence contract required by Executor.
type Store interface {
	ClaimRecoveryExecution(ctx context.Context, req postgres.ClaimRecoveryExecutionRequest) (recovery.Action, error)
	FinalizeRecoveryExecution(ctx context.Context, req postgres.FinalizeRecoveryExecutionRequest) (recovery.Action, error)
	ReconcileExpiredRecoveryLeases(ctx context.Context, limit int) (int, error)
}

// LabToxicHandler executes only the typed managed latency toxic removal operation.
type LabToxicHandler interface {
	recovery.CapabilityRegistry
	RemoveManagedLatencyToxic(ctx context.Context, proxyName string, expected policy.LabToxicSpec) actuator.ExecutionResult
}

// Config configures bounded execution leases and timeouts.
type Config struct {
	LeaseDuration        time.Duration
	ExecutionTimeout     time.Duration
	AdvanceIncidentState bool
	VerificationConfig   *verifier.Config
}

// DefaultConfig ensures lease duration exceeds execution timeout + finalization headroom.
func DefaultConfig() Config {
	return Config{
		LeaseDuration:    30 * time.Second,
		ExecutionTimeout: 10 * time.Second,
	}
}

// Executor coordinates safe single-attempt execution of persisted recovery authorizations.
type Executor struct {
	store   Store
	handler LabToxicHandler
	cfg     Config
}

// New constructs an Executor. When handler is nil, all capabilities fail closed.
func New(store Store, handler LabToxicHandler, cfg Config) (*Executor, error) {
	if store == nil {
		return nil, fmt.Errorf("executor store must not be nil")
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = DefaultConfig().LeaseDuration
	}
	if cfg.ExecutionTimeout <= 0 {
		cfg.ExecutionTimeout = DefaultConfig().ExecutionTimeout
	}
	if cfg.LeaseDuration <= cfg.ExecutionTimeout {
		return nil, fmt.Errorf("lease duration (%s) must exceed execution timeout (%s)", cfg.LeaseDuration, cfg.ExecutionTimeout)
	}
	return &Executor{store: store, handler: handler, cfg: cfg}, nil
}

// ExecuteAuthorized claims an existing AUTHORIZED action, runs its typed handler strictly
// outside any database transaction with zero blind retries, and finalizes the result with
// owner-token and lease fencing.
func (e *Executor) ExecuteAuthorized(ctx context.Context, actionID string, expectedVersion int) (recovery.Action, error) {
	var caps recovery.CapabilityRegistry = recovery.NoopCapabilityRegistry{}
	if e.handler != nil {
		caps = e.handler
	}

	// Step 1: Atomic DB claim (short transaction; commits before any external side effect).
	claimed, err := e.store.ClaimRecoveryExecution(ctx, postgres.ClaimRecoveryExecutionRequest{
		ActionID:             actionID,
		ExpectedVersion:      expectedVersion,
		LeaseDuration:        e.cfg.LeaseDuration,
		Capabilities:         caps,
		AdvanceIncidentState: e.cfg.AdvanceIncidentState,
	})
	if err != nil {
		return recovery.Action{}, err
	}

	// Step 2: Execute strictly outside any DB transaction, with bounded deadline and zero retries.
	execCtx, cancel := context.WithTimeout(ctx, e.cfg.ExecutionTimeout)
	defer cancel()

	var execRes actuator.ExecutionResult
	switch claimed.ActionType {
	case policy.ActionRemoveManagedLatencyToxic:
		if claimed.CandidateOrigin != policy.OriginLabOperatorCandidate || claimed.LabExpectedToxicSpec == nil {
			execRes = actuator.ExecutionResult{
				Outcome: recovery.OutcomeRejectedPrecheck,
				Reason:  "missing_lab_origin_or_toxic_spec",
				Proxy:   claimed.TargetComponent,
			}
		} else if e.handler == nil {
			execRes = actuator.ExecutionResult{
				Outcome: recovery.OutcomeRejectedPrecheck,
				Reason:  "lab_handler_unavailable",
				Proxy:   claimed.TargetComponent,
			}
		} else {
			execRes = e.handler.RemoveManagedLatencyToxic(execCtx, claimed.TargetComponent, *claimed.LabExpectedToxicSpec)
		}
	default:
		// restart_service and enable_circuit_breaker have no runtime implementation in Phase 9.3.
		execRes = actuator.ExecutionResult{
			Outcome: recovery.OutcomeRejectedPrecheck,
			Reason:  "unsupported_runtime_action",
			Proxy:   claimed.TargetComponent,
		}
	}

	detailJSON, _ := json.Marshal(execRes)

	// Step 3: Atomic fenced finalization (short transaction; checks owner_token, version, lease).
	finCtx, finCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finCancel()
	ownerToken := ""
	if claimed.OwnerToken != nil {
		ownerToken = *claimed.OwnerToken
	}
	return e.store.FinalizeRecoveryExecution(finCtx, postgres.FinalizeRecoveryExecutionRequest{
		ActionID:             claimed.ActionID,
		OwnerToken:           ownerToken,
		ExpectedVersion:      claimed.Version,
		Outcome:              execRes.Outcome,
		FailureReason:        execRes.Reason,
		Detail:               detailJSON,
		AdvanceIncidentState: e.cfg.AdvanceIncidentState,
		VerificationConfig:   e.cfg.VerificationConfig,
	})
}
