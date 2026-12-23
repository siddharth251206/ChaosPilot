package dispatcher

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/monitoring"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func TestClassifyDispatchResult(t *testing.T) {
	job := postgres.DispatchJob{JobID: "job-1", Version: 2, OwnerToken: "own-tok", ReservedModelAttempts: 2}

	// Replay consumes 0 calls.
	rep := classifyDispatchResult(job, "global", investigator.TriggerOutcome{
		Record: investigation.Record{InvestigationID: "inv-1", Status: investigation.StatusCompleted}, Replayed: true,
	}, nil)
	if rep.Status != postgres.DispatchDispatched || rep.ConsumedModelAttempts == nil || *rep.ConsumedModelAttempts != 0 {
		t.Fatalf("replay unexpected: %+v", rep)
	}

	// Completed with reported 1 call settles 1.
	one := 1
	comp := classifyDispatchResult(job, "global", investigator.TriggerOutcome{
		Record: investigation.Record{
			InvestigationID: "inv-2", Status: investigation.StatusCompleted,
			Telemetry: investigation.Telemetry{ModelRequestsInitiated: &one},
		},
	}, nil)
	if comp.Status != postgres.DispatchDispatched || comp.ConsumedModelAttempts == nil || *comp.ConsumedModelAttempts != 1 {
		t.Fatalf("completed unexpected: %+v", comp)
	}

	// Ambiguous error -> UNCERTAIN with nil consumed (retains full reserved).
	amb := classifyDispatchResult(job, "global", investigator.TriggerOutcome{}, errors.New("boom"))
	if amb.Status != postgres.DispatchUncertain || amb.ConsumedModelAttempts != nil {
		t.Fatalf("ambiguous unexpected: %+v", amb)
	}

	// ErrAuthorizationRequired -> SUPPRESSED with 0 consumed.
	auth := classifyDispatchResult(job, "global", investigator.TriggerOutcome{}, investigation.ErrAuthorizationRequired)
	if auth.Status != postgres.DispatchSuppressed || auth.Reason != "authorization_required" || *auth.ConsumedModelAttempts != 0 {
		t.Fatalf("auth required unexpected: %+v", auth)
	}

	// Pre-execution failure -> FAILED with 0 consumed.
	pre := classifyDispatchResult(job, "global", investigator.TriggerOutcome{}, investigatorclient.ErrNotConfigured)
	if pre.Status != postgres.DispatchFailed || *pre.ConsumedModelAttempts != 0 {
		t.Fatalf("pre-exec failure unexpected: %+v", pre)
	}
}

type fakeJobStore struct {
	claimed    atomic.Bool
	fin        atomic.Int32
	reconciles atomic.Int32
}

func (f *fakeJobStore) EnsureDispatchBudget(_ context.Context, k string, m int) (postgres.DispatchBudget, error) {
	return postgres.DispatchBudget{BudgetKey: k, MaxModelCalls: m}, nil
}
func (f *fakeJobStore) ReconcileExpiredDispatchLeases(_ context.Context, _ string, _ int) ([]postgres.DispatchJob, error) {
	f.reconciles.Add(1)
	return nil, nil
}
func (f *fakeJobStore) ClaimNextDispatchJob(_ context.Context, _ postgres.ClaimDispatchRequest) (postgres.ClaimDispatchOutcome, error) {
	if !f.claimed.CompareAndSwap(false, true) {
		return postgres.ClaimDispatchOutcome{}, nil
	}
	return postgres.ClaimDispatchOutcome{Job: &postgres.DispatchJob{
		JobID: "job-slow", IncidentID: "inc-1", OpeningEventID: "anom-1",
		Status: postgres.DispatchDispatching, Version: 2, OwnerToken: "own-1", ReservedModelAttempts: 2,
	}}, nil
}
func (f *fakeJobStore) FinalizeDispatchJob(_ context.Context, req postgres.FinalizeDispatchRequest) (postgres.DispatchJob, error) {
	f.fin.Add(1)
	return postgres.DispatchJob{JobID: req.JobID, Status: req.Status}, nil
}

type slowRunner struct {
	started chan struct{}
	release chan struct{}
}

func (s *slowRunner) Trigger(_ context.Context, _ investigator.TriggerRequest) (investigator.TriggerOutcome, error) {
	close(s.started)
	<-s.release
	one := 1
	return investigator.TriggerOutcome{Record: investigation.Record{
		InvestigationID: "inv-slow", Status: investigation.StatusCompleted,
		Telemetry: investigation.Telemetry{ModelRequestsInitiated: &one},
	}}, nil
}

type tickCollector struct{ n atomic.Int32 }

func (c *tickCollector) Collect(_ context.Context) (telemetry.Snapshot, error) {
	c.n.Add(1)
	return telemetry.Snapshot{EvaluationTime: time.Now().UTC(), Status: telemetry.SnapshotComplete}, nil
}

type dummyEval struct{}

func (dummyEval) Evaluate(s telemetry.Snapshot) detection.Evaluation {
	return detection.Evaluation{EvaluationTime: s.EvaluationTime, SnapshotStatus: s.Status}
}

type dummyDet struct{}

func (dummyDet) Process(_ detection.Evaluation) ([]detection.TransitionEvent, error) {
	return nil, nil
}

func TestMonitoringContinuesAndGracefulShutdown(t *testing.T) {
	col := &tickCollector{}
	monCtx, cancelMon := context.WithCancel(context.Background())
	mon, err := monitoring.New(col, dummyEval{}, dummyDet{}, monitoring.Config{Interval: 15 * time.Millisecond, MaxSampleAge: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	monDone := make(chan struct{})
	go func() { defer close(monDone); _ = mon.Run(monCtx) }()

	store := &fakeJobStore{}
	runner := &slowRunner{started: make(chan struct{}), release: make(chan struct{})}
	disp, err := New(store, runner, Config{
		Workers: 1, PollInterval: 10 * time.Millisecond, ReconcileInterval: 20 * time.Millisecond,
		BudgetKey: "global", MaxModelCalls: 10, MaxModelAttempts: 2,
		ServiceCooldown: 0, ExecutionTimeout: 500 * time.Millisecond, LeaseDuration: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	dispCtx, cancelDisp := context.WithCancel(context.Background())
	dispDone := make(chan struct{})
	go func() { defer close(dispDone); _ = disp.Run(dispCtx) }()

	<-runner.started
	before := col.n.Load()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && (col.n.Load()-before < 3 || store.reconciles.Load() < 2) {
		time.Sleep(10 * time.Millisecond)
	}
	cycles := col.n.Load() - before

	// Cancel dispatcher while job is still running, then release: worker must finalize cleanly!
	cancelDisp()
	close(runner.release)
	<-dispDone

	cancelMon()
	<-monDone

	if cycles < 3 {
		t.Fatalf("expected >= 3 monitoring cycles while dispatcher blocked, got %d", cycles)
	}
	if store.fin.Load() != 1 {
		t.Fatalf("expected graceful shutdown to finalize in-flight job once, got %d", store.fin.Load())
	}
	if store.reconciles.Load() < 2 {
		t.Fatalf("expected startup + periodic lease reconciliation (>= 2), got %d", store.reconciles.Load())
	}
}
