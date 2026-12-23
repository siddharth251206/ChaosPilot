package dispatcher_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/dispatcher"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func openLiveDispatchDB(t *testing.T) (*postgres.DB, *postgres.Repository) {
	t.Helper()
	if os.Getenv("CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS") != "1" {
		t.Skip("skipping live PostgreSQL dispatch test; set CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS=1")
	}
	dbName := strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGDATABASE"))
	if dbName == "" || dbName == "chaospilot" {
		t.Fatalf("refusing to run dispatch test against database %q", dbName)
	}
	dsn := postgres.BuildDSN(
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGHOST")),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGPORT")),
		dbName,
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGUSER")),
		os.Getenv("CHAOSPILOT_TEST_PGPASSWORD"),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGSSLMODE")),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := postgres.Open(ctx, postgres.Config{DSN: dsn, MaxConns: 5})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	repo, err := postgres.NewRepository(db)
	if err != nil {
		db.Close()
		t.Fatalf("new repo: %v", err)
	}
	return db, repo
}

func makeAnomaly(t *testing.T, evType detection.EventType, svc string, rule detection.RuleID, first, conf time.Time, val float64) incident.AnomalyEvent {
	t.Helper()
	unit := telemetry.UnitSeconds
	thr := 0.5
	if rule == detection.RuleHighErrorRatio5xx {
		unit = telemetry.UnitRatio01
		thr = 0.10
	} else if rule == detection.RuleAvailability {
		unit = telemetry.UnitBool01
		thr = 1.0
	}
	ev, err := incident.FromTransitionEvent(detection.TransitionEvent{
		Type: evType, Service: svc, RuleID: rule,
		FirstObservedAt: first, ConfirmedAt: conf,
		Observed: &val, Threshold: thr, Unit: unit, ConsecutiveCount: 3, Reason: "test_rule",
	})
	if err != nil {
		t.Fatalf("FromTransitionEvent: %v", err)
	}
	return ev
}

type mockRunner struct {
	calls atomic.Int32
	fn    func(ctx context.Context, req investigator.TriggerRequest) (investigator.TriggerOutcome, error)
}

func (m *mockRunner) Trigger(ctx context.Context, req investigator.TriggerRequest) (investigator.TriggerOutcome, error) {
	m.calls.Add(1)
	if m.fn != nil {
		return m.fn(ctx, req)
	}
	one := 1
	return investigator.TriggerOutcome{
		Record: investigation.Record{
			InvestigationID: "", Status: investigation.StatusCompleted,
			Telemetry: investigation.Telemetry{ModelRequestsInitiated: &one},
		},
	}, nil
}

func TestLiveAutoDispatchFoundationSuite(t *testing.T) {
	db, repo := openLiveDispatchDB(t)
	defer db.Close()
	ctx := context.Background()
	t0 := time.Now().UTC().Truncate(time.Second)

	// 0. Verify dispatch schema check passes on migrated 0004 DB.
	if err := repo.VerifyDispatchSchema(ctx); err != nil {
		t.Fatalf("VerifyDispatchSchema: %v", err)
	}

	// 1. Disabled by default: historical episode created BEFORE enabling must NEVER be auto-enqueued!
	histEv := makeAnomaly(t, detection.EventAnomalyOpened, "legacy-svc", detection.RuleHighLatencyP95, t0, t0.Add(1*time.Second), 1.2)
	histInc, _, err := repo.CreateIncident(ctx, "inc-hist-0001", histEv)
	if err != nil {
		t.Fatalf("CreateIncident historical: %v", err)
	}
	if jobs, err := repo.ListDispatchJobs(ctx, histInc.IncidentID); err != nil || len(jobs) != 0 {
		t.Fatalf("disabled policy must enqueue 0 jobs, got %d err=%v", len(jobs), err)
	}

	// Enable auto-dispatch with tight queue & correlation bounds.
	if err := repo.SetAutoDispatchPolicy(postgres.AutoDispatchEnqueueConfig{
		Enabled:           true,
		MaxQueueDepth:     2,
		CorrelationWindow: 60 * time.Second,
	}); err != nil {
		t.Fatalf("SetAutoDispatchPolicy: %v", err)
	}

	// 2. Concurrent duplicate anomaly replay -> exactly 1 job enqueued atomically!
	ev1 := makeAnomaly(t, detection.EventAnomalyOpened, "order-service", detection.RuleHighLatencyP95, t0, t0.Add(2*time.Second), 1.3)
	var wg sync.WaitGroup
	var inc1 incident.Incident
	var mu sync.Mutex
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			inc, _, err := repo.CreateIncident(ctx, "inc-disp-0001", ev1)
			if err != nil {
				t.Errorf("concurrent CreateIncident: %v", err)
				return
			}
			mu.Lock()
			inc1 = inc
			mu.Unlock()
		}()
	}
	wg.Wait()

	// 3. Transaction rollback test: AttachAnomaly with stale version fails & leaves NO extra job.
	evStale := makeAnomaly(t, detection.EventAnomalyOpened, "order-service", detection.RuleHighErrorRatio5xx, t0, t0.Add(5*time.Second), 0.3)
	if _, _, err := repo.AttachAnomaly(ctx, inc1.IncidentID, 999, evStale); !errors.Is(err, postgres.ErrStaleVersion) {
		t.Fatalf("expected ErrStaleVersion, got %v", err)
	}
	jobs, err := repo.ListDispatchJobs(ctx, inc1.IncidentID)
	if err != nil || len(jobs) != 1 || jobs[0].Status != postgres.DispatchPending {
		t.Fatalf("after rollback want 1 PENDING job, got %+v err=%v", jobs, err)
	}

	// 4. Correlated rule within 60s -> SUPPRESSED (correlated_recent_job) preserving traceability!
	if _, _, err := repo.AttachAnomaly(ctx, inc1.IncidentID, inc1.Version, evStale); err != nil {
		t.Fatalf("AttachAnomaly correlated: %v", err)
	}
	jobs, err = repo.ListDispatchJobs(ctx, inc1.IncidentID)
	if err != nil || len(jobs) != 2 || jobs[1].Status != postgres.DispatchSuppressed || jobs[1].Reason != "correlated_recent_job" {
		t.Fatalf("correlated suppression: got %+v err=%v", jobs, err)
	}

	// 5. Queue saturation backpressure (MaxQueueDepth=2): inc2 PENDING, inc3 SUPPRESSED queue_capacity_exceeded.
	ev2 := makeAnomaly(t, detection.EventAnomalyOpened, "payment-service", detection.RuleHighLatencyP95, t0, t0.Add(3*time.Second), 1.4)
	inc2, _, err := repo.CreateIncident(ctx, "inc-disp-0002", ev2)
	if err != nil {
		t.Fatalf("CreateIncident inc2: %v", err)
	}
	ev3 := makeAnomaly(t, detection.EventAnomalyOpened, "billing-service", detection.RuleHighLatencyP95, t0, t0.Add(4*time.Second), 1.5)
	inc3, _, err := repo.CreateIncident(ctx, "inc-disp-0003", ev3)
	if err != nil {
		t.Fatalf("CreateIncident inc3: %v", err)
	}
	j3, _ := repo.ListDispatchJobs(ctx, inc3.IncidentID)
	if len(j3) != 1 || j3[0].Status != postgres.DispatchSuppressed || j3[0].Reason != "queue_capacity_exceeded" {
		t.Fatalf("queue saturation: got %+v", j3)
	}

	// 6. Cleared anomaly before dispatch -> SUPPRESSED (anomaly_already_cleared), 0 runner calls!
	clr2 := makeAnomaly(t, detection.EventAnomalyCleared, "payment-service", detection.RuleHighLatencyP95, t0.Add(4*time.Second), t0.Add(10*time.Second), 0.01)
	if _, _, err := repo.ClearAnomaly(ctx, inc2.IncidentID, inc2.Version, clr2); err != nil {
		t.Fatalf("ClearAnomaly inc2: %v", err)
	}

	// 7. Claim & execute inc1 via Dispatcher (MaxModelCalls=3, MaxModelAttempts=2): consumes 1, leaves 2!
	//    Wait: first verify unclaimed PENDING jobs survive simulated restart by constructing fresh Dispatcher.
	runner := &mockRunner{}
	disp, err := dispatcher.New(repo, runner, dispatcher.Config{
		Workers: 1, PollInterval: 20 * time.Millisecond,
		BudgetKey: postgres.GlobalBudgetKey, MaxModelCalls: 3, MaxModelAttempts: 2,
		ServiceCooldown: 10 * time.Second, ExecutionTimeout: 2 * time.Second, LeaseDuration: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disp.ProcessOne(ctx); err != nil {
		t.Fatalf("ProcessOne inc1: %v", err)
	}
	// Process inc2 -> must be SUPPRESSED (anomaly_already_cleared), runner calls still 1!
	if _, err := disp.ProcessOne(ctx); err != nil {
		t.Fatalf("ProcessOne inc2: %v", err)
	}
	if runner.calls.Load() != 1 {
		t.Fatalf("expected 1 runner call (inc2 cleared), got %d", runner.calls.Load())
	}
	budget, err := repo.GetDispatchBudget(ctx, postgres.GlobalBudgetKey)
	if err != nil || budget.ConsumedCalls != 1 || budget.ReservedCalls != 0 {
		t.Fatalf("budget after inc1: %+v err=%v", budget, err)
	}

	// 8. Cooldown enforcement: new incident on order-service within 10s cooldown -> SUPPRESSED (service_cooldown)!
	if err := repo.SetAutoDispatchPolicy(postgres.AutoDispatchEnqueueConfig{Enabled: true, MaxQueueDepth: 5, CorrelationWindow: 0}); err != nil {
		t.Fatal(err)
	}
	// Resolve inc1 so we can open a fresh order-service incident (or attach a new episode on order-service).
	inc1Now, _ := repo.GetIncident(ctx, inc1.IncidentID)
	ev4 := makeAnomaly(t, detection.EventAnomalyOpened, "order-service", detection.RuleAvailability, t0, t0.Add(15*time.Second), 0)
	if _, _, err := repo.AttachAnomaly(ctx, inc1Now.IncidentID, inc1Now.Version, ev4); err != nil {
		t.Fatalf("AttachAnomaly cooldown test: %v", err)
	}
	if _, err := disp.ProcessOne(ctx); err != nil {
		t.Fatalf("ProcessOne cooldown: %v", err)
	}
	j1After, _ := repo.ListDispatchJobs(ctx, inc1.IncidentID)
	foundCooldown := false
	for _, j := range j1After {
		if j.OpeningEventID == ev4.EventID && j.Status == postgres.DispatchSuppressed && j.Reason == "service_cooldown" {
			foundCooldown = true
		}
	}
	if !foundCooldown {
		t.Fatalf("expected service_cooldown suppression for ev4, got %+v", j1After)
	}

	// 9. Expired dispatch lease reconciliation -> UNCERTAIN, conservatively charging full reserved_model_attempts (2)!
	ev5 := makeAnomaly(t, detection.EventAnomalyOpened, "search-service", detection.RuleHighLatencyP95, t0, t0.Add(20*time.Second), 1.8)
	inc5, _, err := repo.CreateIncident(ctx, "inc-disp-0005", ev5)
	if err != nil {
		t.Fatalf("CreateIncident inc5: %v", err)
	}
	claimed5, err := repo.ClaimNextDispatchJob(ctx, postgres.ClaimDispatchRequest{
		BudgetKey: postgres.GlobalBudgetKey, MaxModelCalls: 3, MaxModelAttempts: 2,
		ServiceCooldown: 0, LeaseDuration: 80 * time.Millisecond,
	})
	if err != nil || claimed5.Job == nil || claimed5.Job.Status != postgres.DispatchDispatching {
		t.Fatalf("claim inc5: %+v err=%v", claimed5, err)
	}
	time.Sleep(130 * time.Millisecond)
	reconciled, err := repo.ReconcileExpiredDispatchLeases(ctx, postgres.GlobalBudgetKey, 10)
	if err != nil || len(reconciled) != 1 || reconciled[0].Status != postgres.DispatchUncertain || reconciled[0].ConsumedModelAttempts != nil {
		t.Fatalf("reconcile expired dispatch lease: %+v err=%v", reconciled, err)
	}
	// Late owner finalize rejected!
	if _, err := repo.FinalizeDispatchJob(ctx, postgres.FinalizeDispatchRequest{
		JobID: claimed5.Job.JobID, ExpectedVersion: claimed5.Job.Version, OwnerToken: claimed5.Job.OwnerToken,
		BudgetKey: postgres.GlobalBudgetKey, Status: postgres.DispatchDispatched,
	}); !errors.Is(err, postgres.ErrDispatchLeaseExpired) {
		t.Fatalf("late dispatch owner must fail with ErrDispatchLeaseExpired, got %v", err)
	}
	// Budget now = 1 (inc1) + 2 (conservative inc5 UNCERTAIN) = 3 / 3 -> exhausted!
	budgetAfter, _ := repo.GetDispatchBudget(ctx, postgres.GlobalBudgetKey)
	if budgetAfter.ConsumedCalls != 3 || budgetAfter.ReservedCalls != 0 {
		t.Fatalf("budget after UNCERTAIN reconcile want 3/0, got %+v", budgetAfter)
	}

	// 10. Next incident on a fresh service -> SUPPRESSED (budget_exhausted)!
	ev6 := makeAnomaly(t, detection.EventAnomalyOpened, "cart-service", detection.RuleHighLatencyP95, t0, t0.Add(25*time.Second), 2.1)
	inc6, _, err := repo.CreateIncident(ctx, "inc-disp-0006", ev6)
	if err != nil {
		t.Fatalf("CreateIncident inc6: %v", err)
	}
	if _, err := disp.ProcessOne(ctx); err != nil {
		t.Fatalf("ProcessOne budget exhausted: %v", err)
	}
	j6, _ := repo.ListDispatchJobs(ctx, inc6.IncidentID)
	if len(j6) != 1 || j6[0].Status != postgres.DispatchSuppressed || j6[0].Reason != "budget_exhausted" {
		t.Fatalf("expected budget_exhausted suppression, got %+v", j6)
	}

	// 11. Audit trail completeness check across inc1 and inc5.
	evHist, err := repo.GetAuditHistory(ctx, inc1.IncidentID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, ae := range evHist {
		seen[ae.EventType] = true
	}
	for _, want := range []string{"dispatch_enqueued", "dispatch_claimed", "dispatch_dispatched", "dispatch_suppressed"} {
		if !seen[want] {
			t.Fatalf("missing audit event %q in inc1 history: %v", want, seen)
		}
	}
	evHist5, _ := repo.GetAuditHistory(ctx, inc5.IncidentID)
	seen5 := map[string]bool{}
	for _, ae := range evHist5 {
		seen5[ae.EventType] = true
	}
	if !seen5["dispatch_uncertain"] {
		t.Fatalf("missing dispatch_uncertain audit event in inc5: %v", seen5)
	}

	// Historical episode STILL has 0 jobs!
	if hJobs, _ := repo.ListDispatchJobs(ctx, histInc.IncidentID); len(hJobs) != 0 {
		t.Fatalf("historical incident must remain un-enqueued, got %+v", hJobs)
	}
}
