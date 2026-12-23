package executor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/actuator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

type fakeStore struct {
	claimFn     func(context.Context, postgres.ClaimRecoveryExecutionRequest) (recovery.Action, error)
	finalizeFn  func(context.Context, postgres.FinalizeRecoveryExecutionRequest) (recovery.Action, error)
	reconcileFn func(context.Context, int) (int, error)
}

func (f fakeStore) ClaimRecoveryExecution(ctx context.Context, req postgres.ClaimRecoveryExecutionRequest) (recovery.Action, error) {
	return f.claimFn(ctx, req)
}
func (f fakeStore) FinalizeRecoveryExecution(ctx context.Context, req postgres.FinalizeRecoveryExecutionRequest) (recovery.Action, error) {
	return f.finalizeFn(ctx, req)
}
func (f fakeStore) ReconcileExpiredRecoveryLeases(ctx context.Context, limit int) (int, error) {
	return f.reconcileFn(ctx, limit)
}

type fakeLabHandler struct {
	supports bool
	calls    int
	result   actuator.ExecutionResult
}

func (f *fakeLabHandler) Supports(actionType, target string) bool {
	return f.supports && actionType == policy.ActionRemoveManagedLatencyToxic && target == "payment-service"
}
func (f *fakeLabHandler) RemoveManagedLatencyToxic(_ context.Context, _ string, _ policy.LabToxicSpec) actuator.ExecutionResult {
	f.calls++
	return f.result
}

func TestExecutorConfigValidation(t *testing.T) {
	if _, err := New(nil, nil, DefaultConfig()); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := New(fakeStore{}, nil, Config{LeaseDuration: 5 * time.Second, ExecutionTimeout: 5 * time.Second}); err == nil {
		t.Fatal("expected error when lease <= execution timeout")
	}
}

func TestExecutorNoBlindRetryOnUncertain(t *testing.T) {
	tok := "own-00000000000000000000000000000001"
	spec := policy.LabToxicSpec{
		Name: "chaospilot-latency", Type: "latency", Stream: "downstream",
		LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
	}
	handler := &fakeLabHandler{
		supports: true,
		result:   actuator.ExecutionResult{Outcome: recovery.OutcomeExecUncertain, Reason: "delete_transport_or_timeout_error"},
	}
	var finOutcome recovery.ExecutionOutcome
	store := fakeStore{
		claimFn: func(_ context.Context, _ postgres.ClaimRecoveryExecutionRequest) (recovery.Action, error) {
			return recovery.Action{
				ActionID: "ract-00000000000000000000000000000001", ActionType: policy.ActionRemoveManagedLatencyToxic,
				CandidateOrigin: policy.OriginLabOperatorCandidate, LabExpectedToxicSpec: &spec,
				TargetComponent: "payment-service", OwnerToken: &tok, Version: 2,
			}, nil
		},
		finalizeFn: func(_ context.Context, req postgres.FinalizeRecoveryExecutionRequest) (recovery.Action, error) {
			finOutcome = req.Outcome
			return recovery.Action{ActionID: req.ActionID, Status: recovery.StatusUncertain, ExecutionOutcome: &req.Outcome}, nil
		},
	}
	exec, err := New(store, handler, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	res, err := exec.ExecuteAuthorized(context.Background(), "ract-00000000000000000000000000000001", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if handler.calls != 1 || finOutcome != recovery.OutcomeExecUncertain || res.Status != recovery.StatusUncertain {
		t.Fatalf("expected single attempt + UNCERTAIN, got calls=%d outcome=%s status=%s", handler.calls, finOutcome, res.Status)
	}
}

func TestExecutorRejectsNonLabActionAtRuntime(t *testing.T) {
	handler := &fakeLabHandler{supports: true}
	store := fakeStore{
		claimFn: func(_ context.Context, _ postgres.ClaimRecoveryExecutionRequest) (recovery.Action, error) {
			return recovery.Action{}, recovery.ErrCapabilityUnavailable
		},
	}
	exec, _ := New(store, handler, DefaultConfig())
	if _, err := exec.ExecuteAuthorized(context.Background(), "ract-00000000000000000000000000000002", 1); !errors.Is(err, recovery.ErrCapabilityUnavailable) {
		t.Fatalf("expected ErrCapabilityUnavailable, got %v", err)
	}
	if handler.calls != 0 {
		t.Fatal("handler must never be called when claim fails")
	}
}
