package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type fakeEpisode struct {
	incidentID string
	ruleID     detection.RuleID
	openID     string
	clearID    string
	openedAt   time.Time
	clearedAt  *time.Time
}

type fakeRepo struct {
	mu           sync.Mutex
	incidents    map[string]incident.Incident
	episodes     []fakeEpisode
	events       map[string]postgres.EventLookup
	audit        []postgres.AuditEvent
	forceErrOnce error
	failAllErr   error
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		incidents: make(map[string]incident.Incident),
		events:    make(map[string]postgres.EventLookup),
	}
}

func (f *fakeRepo) popErr() error {
	if f.failAllErr != nil {
		return f.failAllErr
	}
	if f.forceErrOnce != nil {
		e := f.forceErrOnce
		f.forceErrOnce = nil
		return e
	}
	return nil
}

func (f *fakeRepo) LookupAnomalyEvent(_ context.Context, eventID string) (postgres.EventLookup, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAllErr != nil {
		return postgres.EventLookup{}, false, f.failAllErr
	}
	rec, ok := f.events[eventID]
	return rec, ok, nil
}

func (f *fakeRepo) GetIncident(_ context.Context, incidentID string) (incident.Incident, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAllErr != nil {
		return incident.Incident{}, f.failAllErr
	}
	inc, ok := f.incidents[incidentID]
	if !ok {
		return incident.Incident{}, postgres.ErrNotFound
	}
	return inc.Clone(), nil
}

func (f *fakeRepo) FindUnresolvedByService(_ context.Context, service string) (incident.Incident, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAllErr != nil {
		return incident.Incident{}, f.failAllErr
	}
	for _, inc := range f.incidents {
		if inc.Service == service && inc.Status != incident.StatusResolved {
			return inc.Clone(), nil
		}
	}
	return incident.Incident{}, postgres.ErrNotFound
}

func (f *fakeRepo) CreateIncident(_ context.Context, incidentID string, trigger incident.AnomalyEvent) (incident.Incident, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.popErr(); err != nil {
		return incident.Incident{}, false, err
	}
	if rec, ok := f.events[trigger.EventID]; ok {
		if !postgres.AnomalyPayloadsEqual(rec.Payload, trigger) {
			return incident.Incident{}, false, postgres.ErrEventPayloadConflict
		}
		return f.incidents[rec.IncidentID].Clone(), true, nil
	}
	for _, inc := range f.incidents {
		if inc.Service == trigger.Service && inc.Status != incident.StatusResolved {
			return incident.Incident{}, false, postgres.ErrConflict
		}
	}
	inc, err := incident.NewIncident(incidentID, trigger, trigger.ConfirmedAt)
	if err != nil {
		return incident.Incident{}, false, err
	}
	raw, err := json.Marshal(trigger)
	if err != nil {
		return incident.Incident{}, false, err
	}
	f.incidents[incidentID] = inc.Clone()
	f.episodes = append(f.episodes, fakeEpisode{
		incidentID: incidentID,
		ruleID:     trigger.RuleID,
		openID:     trigger.EventID,
		openedAt:   trigger.ConfirmedAt,
	})
	f.events[trigger.EventID] = postgres.EventLookup{
		IncidentID:           incidentID,
		EventID:              trigger.EventID,
		EventType:            string(trigger.Type),
		SourceAnomalyEventID: trigger.EventID,
		Payload:              raw,
	}
	f.audit = append(f.audit, postgres.AuditEvent{
		EventID:    trigger.EventID,
		IncidentID: incidentID,
		EventType:  string(trigger.Type),
		RecordedAt: trigger.ConfirmedAt,
		Payload:    raw,
	})
	return inc.Clone(), false, nil
}

func (f *fakeRepo) AttachAnomaly(_ context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.popErr(); err != nil {
		return incident.Incident{}, false, err
	}
	if rec, ok := f.events[ev.EventID]; ok {
		if !postgres.AnomalyPayloadsEqual(rec.Payload, ev) {
			return incident.Incident{}, false, postgres.ErrEventPayloadConflict
		}
		if rec.IncidentID != incidentID {
			return incident.Incident{}, false, postgres.ErrConflict
		}
		return f.incidents[rec.IncidentID].Clone(), true, nil
	}
	inc, ok := f.incidents[incidentID]
	if !ok {
		return incident.Incident{}, false, postgres.ErrNotFound
	}
	if inc.Status.IsTerminal() {
		return incident.Incident{}, false, postgres.ErrConflict
	}
	if inc.Version != expectedVersion {
		return incident.Incident{}, false, postgres.ErrStaleVersion
	}
	for _, ep := range f.episodes {
		if ep.incidentID == incidentID && ep.ruleID == ev.RuleID && ep.clearedAt == nil {
			return incident.Incident{}, false, postgres.ErrConflict
		}
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return incident.Incident{}, false, err
	}
	inc.Version++
	if ev.ConfirmedAt.After(inc.UpdatedAt) {
		inc.UpdatedAt = ev.ConfirmedAt
	}
	inc.TriggerEventIDs = append(slices.Clone(inc.TriggerEventIDs), ev.EventID)
	f.incidents[incidentID] = inc.Clone()
	f.episodes = append(f.episodes, fakeEpisode{
		incidentID: incidentID,
		ruleID:     ev.RuleID,
		openID:     ev.EventID,
		openedAt:   ev.ConfirmedAt,
	})
	f.events[ev.EventID] = postgres.EventLookup{
		IncidentID:           incidentID,
		EventID:              ev.EventID,
		EventType:            string(ev.Type),
		SourceAnomalyEventID: ev.EventID,
		Payload:              raw,
	}
	f.audit = append(f.audit, postgres.AuditEvent{
		EventID:    ev.EventID,
		IncidentID: incidentID,
		EventType:  string(ev.Type),
		RecordedAt: ev.ConfirmedAt,
		Payload:    raw,
	})
	return inc.Clone(), false, nil
}

func (f *fakeRepo) ClearAnomaly(_ context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.popErr(); err != nil {
		return incident.Incident{}, false, err
	}
	if rec, ok := f.events[ev.EventID]; ok {
		if !postgres.AnomalyPayloadsEqual(rec.Payload, ev) {
			return incident.Incident{}, false, postgres.ErrEventPayloadConflict
		}
		return f.incidents[rec.IncidentID].Clone(), true, nil
	}
	inc, ok := f.incidents[incidentID]
	if !ok {
		return incident.Incident{}, false, postgres.ErrNotFound
	}
	if inc.Status.IsTerminal() {
		return incident.Incident{}, false, postgres.ErrConflict
	}
	if inc.Version != expectedVersion {
		return incident.Incident{}, false, postgres.ErrStaleVersion
	}
	idx := -1
	for i, ep := range f.episodes {
		if ep.incidentID == incidentID && ep.ruleID == ev.RuleID && ep.clearedAt == nil {
			idx = i
			break
		}
	}
	if idx == -1 {
		return incident.Incident{}, false, postgres.ErrNotFound
	}
	if ev.ConfirmedAt.Before(f.episodes[idx].openedAt) {
		return incident.Incident{}, false, postgres.ErrInvalidInput
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return incident.Incident{}, false, err
	}
	t := ev.ConfirmedAt
	f.episodes[idx].clearID = ev.EventID
	f.episodes[idx].clearedAt = &t
	inc.Version++
	if ev.ConfirmedAt.After(inc.UpdatedAt) {
		inc.UpdatedAt = ev.ConfirmedAt
	}
	f.incidents[incidentID] = inc.Clone()
	f.events[ev.EventID] = postgres.EventLookup{
		IncidentID:           incidentID,
		EventID:              ev.EventID,
		EventType:            string(ev.Type),
		SourceAnomalyEventID: ev.EventID,
		Payload:              raw,
	}
	f.audit = append(f.audit, postgres.AuditEvent{
		EventID:    ev.EventID,
		IncidentID: incidentID,
		EventType:  string(ev.Type),
		RecordedAt: ev.ConfirmedAt,
		Payload:    raw,
	})
	return inc.Clone(), false, nil
}

func (f *fakeRepo) forceTransition(t *testing.T, incidentID string, to incident.Status, at time.Time, reason string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	inc := f.incidents[incidentID]
	next, _, err := incident.Transition(inc, to, at, reason)
	if err != nil {
		t.Fatalf("forceTransition %s -> %s: %v", inc.Status, to, err)
	}
	f.incidents[incidentID] = next
}

func newSeqCoordinator(t *testing.T, repo *fakeRepo) *Coordinator {
	t.Helper()
	var mu sync.Mutex
	seq := 0
	c, err := New(repo, Config{
		MaxRetries: 3,
		IncidentIDGenerator: func() (string, error) {
			mu.Lock()
			defer mu.Unlock()
			seq++
			return fmt.Sprintf("inc-coord-%04d", seq), nil
		},
	})
	if err != nil {
		t.Fatalf("New coordinator: %v", err)
	}
	return c
}

func mustEv(t *testing.T, evType detection.EventType, svc string, rule detection.RuleID, first, confirmed string, obs, thresh float64, reason string) incident.AnomalyEvent {
	t.Helper()
	t1, err := time.Parse(time.RFC3339Nano, first)
	if err != nil {
		t.Fatalf("parse first: %v", err)
	}
	t2, err := time.Parse(time.RFC3339Nano, confirmed)
	if err != nil {
		t.Fatalf("parse confirmed: %v", err)
	}
	unit := telemetry.UnitSeconds
	if rule == detection.RuleHighErrorRatio5xx {
		unit = telemetry.UnitRatio01
	} else if rule == detection.RuleAvailability {
		unit = telemetry.UnitBool01
	}
	ev, err := incident.FromTransitionEvent(detection.TransitionEvent{
		Type:             evType,
		Service:          svc,
		RuleID:           rule,
		FirstObservedAt:  t1,
		ConfirmedAt:      t2,
		Observed:         &obs,
		Threshold:        thresh,
		Unit:             unit,
		ConsecutiveCount: 3,
		Reason:           reason,
		Message:          "unit test fixture",
	})
	if err != nil {
		t.Fatalf("FromTransitionEvent: %v", err)
	}
	return ev
}

// Reconstructed historical Experiment 011 replay test (EV-020, 2026-12-20 UTC).
// Two openings + two clearances on order-service must produce 1 incident, 2 anomaly episodes,
// 4 audit events, and leave the incident OPEN (never auto-RESOLVED).
func TestReconstructedExperiment011Replay(t *testing.T) {
	repo := newFakeRepo()
	coord := newSeqCoordinator(t, repo)
	ctx := context.Background()

	openLat := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
		"2026-12-20T17:26:37.680935796Z", "2026-12-20T17:26:47.681619436Z", 2.0695, 0.5, detection.ReasonLatencyThresholdExceeded)
	openErr := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighErrorRatio5xx,
		"2026-12-20T17:26:42.68179189Z", "2026-12-20T17:26:52.683511726Z", 0.22994578348237515, 0.10, detection.ReasonErrorRatioThresholdExceeded)
	clearErr := mustEv(t, detection.EventAnomalyCleared, telemetry.OrderService, detection.RuleHighErrorRatio5xx,
		"2026-12-20T17:28:52.153636444Z", "2026-12-20T17:29:02.156892377Z", 0, 0.05, detection.ReasonOK)
	clearLat := mustEv(t, detection.EventAnomalyCleared, telemetry.OrderService, detection.RuleHighLatencyP95,
		"2026-12-20T17:28:52.153636444Z", "2026-12-20T17:29:02.156892377Z", 0.0024452941176470585, 0.3, detection.ReasonOK)

	r1, err := coord.ProcessAnomaly(ctx, openLat)
	if err != nil || r1.Outcome != OutcomeCreated {
		t.Fatalf("openLat: res=%+v err=%v", r1, err)
	}
	r2, err := coord.ProcessAnomaly(ctx, openErr)
	if err != nil || r2.Outcome != OutcomeAttached || r2.IncidentID != r1.IncidentID {
		t.Fatalf("openErr: res=%+v err=%v", r2, err)
	}
	r3, err := coord.ProcessAnomaly(ctx, clearErr)
	if err != nil || r3.Outcome != OutcomeCleared || r3.IncidentID != r1.IncidentID {
		t.Fatalf("clearErr: res=%+v err=%v", r3, err)
	}
	r4, err := coord.ProcessAnomaly(ctx, clearLat)
	if err != nil || r4.Outcome != OutcomeCleared || r4.IncidentID != r1.IncidentID {
		t.Fatalf("clearLat: res=%+v err=%v", r4, err)
	}

	if len(repo.incidents) != 1 || len(repo.episodes) != 2 || len(repo.audit) != 4 {
		t.Fatalf("unexpected counts: incidents=%d episodes=%d audit=%d", len(repo.incidents), len(repo.episodes), len(repo.audit))
	}
	inc := repo.incidents[r1.IncidentID]
	if inc.Status != incident.StatusOpen {
		t.Fatalf("clearing all symptoms must NOT resolve incident, got %s", inc.Status)
	}
	// Replay of openLat after everything cleared retains original incident without new records.
	rep, err := coord.ProcessAnomaly(ctx, openLat)
	if err != nil || rep.Outcome != OutcomeReplayed || rep.IncidentID != r1.IncidentID || len(repo.audit) != 4 {
		t.Fatalf("replay: res=%+v err=%v audit=%d", rep, err, len(repo.audit))
	}
}

func TestCoordinatorPoliciesAndEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("independent incidents for different services", func(t *testing.T) {
		repo := newFakeRepo()
		coord := newSeqCoordinator(t, repo)
		eOrder := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 1.2, 0.5, detection.ReasonLatencyThresholdExceeded)
		ePay := mustEv(t, detection.EventAnomalyOpened, telemetry.PaymentService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 1.2, 0.5, detection.ReasonLatencyThresholdExceeded)
		r1, err := coord.ProcessAnomaly(ctx, eOrder)
		if err != nil {
			t.Fatalf("order: %v", err)
		}
		r2, err := coord.ProcessAnomaly(ctx, ePay)
		if err != nil {
			t.Fatalf("payment: %v", err)
		}
		if r1.IncidentID == r2.IncidentID {
			t.Fatalf("expected distinct incidents for different services")
		}
	})

	t.Run("concurrent distinct openings converge to one incident", func(t *testing.T) {
		repo := newFakeRepo()
		coord := newSeqCoordinator(t, repo)
		e1 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 1.2, 0.5, detection.ReasonLatencyThresholdExceeded)
		e2 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighErrorRatio5xx,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 0.3, 0.1, detection.ReasonErrorRatioThresholdExceeded)
		start := make(chan struct{})
		var wg sync.WaitGroup
		res := make([]Result, 2)
		errs := make([]error, 2)
		for i, ev := range []incident.AnomalyEvent{e1, e2} {
			wg.Add(1)
			go func(idx int, e incident.AnomalyEvent) {
				defer wg.Done()
				<-start
				res[idx], errs[idx] = coord.ProcessAnomaly(ctx, e)
			}(i, ev)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("goroutine %d failed: %v", i, err)
			}
		}
		if res[0].IncidentID != res[1].IncidentID || len(repo.incidents) != 1 || len(repo.episodes) != 2 {
			t.Fatalf("expected 1 converged incident with 2 episodes, got res=%+v incidents=%d episodes=%d", res, len(repo.incidents), len(repo.episodes))
		}
	})

	t.Run("orphan and stale clear rejected without creating incident", func(t *testing.T) {
		repo := newFakeRepo()
		coord := newSeqCoordinator(t, repo)
		orphan := mustEv(t, detection.EventAnomalyCleared, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 0.1, 0.3, detection.ReasonOK)
		r, err := coord.ProcessAnomaly(ctx, orphan)
		if !errors.Is(err, ErrRejected) || r.Outcome != OutcomeRejected || len(repo.incidents) != 0 {
			t.Fatalf("orphan clear: res=%+v err=%v", r, err)
		}

		// Open -> clear -> reopen -> stale earlier clear rejected.
		o1 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 1.0, 0.5, detection.ReasonLatencyThresholdExceeded)
		c1 := mustEv(t, detection.EventAnomalyCleared, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:01:00Z", "2026-12-20T18:01:10Z", 0.1, 0.3, detection.ReasonOK)
		o2 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:02:00Z", "2026-12-20T18:02:10Z", 1.5, 0.5, detection.ReasonLatencyThresholdExceeded)
		stale := mustEv(t, detection.EventAnomalyCleared, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:01:20Z", "2026-12-20T18:01:30Z", 0.1, 0.3, detection.ReasonOK)
		for _, ev := range []incident.AnomalyEvent{o1, c1, o2} {
			if _, err := coord.ProcessAnomaly(ctx, ev); err != nil {
				t.Fatalf("setup %s: %v", ev.EventID, err)
			}
		}
		rs, err := coord.ProcessAnomaly(ctx, stale)
		if !errors.Is(err, ErrRejected) || rs.Outcome != OutcomeRejected {
			t.Fatalf("stale clear: res=%+v err=%v", rs, err)
		}
	})

	t.Run("replay after resolution retains original incident and conflicting payload rejected", func(t *testing.T) {
		repo := newFakeRepo()
		coord := newSeqCoordinator(t, repo)
		o1 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 1.0, 0.5, detection.ReasonLatencyThresholdExceeded)
		r1, err := coord.ProcessAnomaly(ctx, o1)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		t0 := o1.ConfirmedAt
		for i, st := range []incident.Status{incident.StatusInvestigating, incident.StatusRecoveryPending, incident.StatusRecovering, incident.StatusVerifying, incident.StatusResolved} {
			repo.forceTransition(t, r1.IncidentID, st, t0.Add(time.Duration(i+1)*time.Second), "step")
		}
		rep, err := coord.ProcessAnomaly(ctx, o1)
		if err != nil || rep.Outcome != OutcomeReplayed || rep.IncidentID != r1.IncidentID || rep.Incident.Status != incident.StatusResolved {
			t.Fatalf("replay after resolved: res=%+v err=%v", rep, err)
		}
		conflict := o1
		bad := 99.0
		conflict.Observed = &bad
		rc, err := coord.ProcessAnomaly(ctx, conflict)
		if !errors.Is(err, postgres.ErrEventPayloadConflict) || rc.Outcome != OutcomeRejected {
			t.Fatalf("conflict after resolved: res=%+v err=%v", rc, err)
		}
	})

	t.Run("ESCALATED blocks subsequent open and clear", func(t *testing.T) {
		repo := newFakeRepo()
		coord := newSeqCoordinator(t, repo)
		o1 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 1.0, 0.5, detection.ReasonLatencyThresholdExceeded)
		r1, err := coord.ProcessAnomaly(ctx, o1)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		repo.forceTransition(t, r1.IncidentID, incident.StatusEscalated, o1.ConfirmedAt.Add(time.Second), "policy denied")

		o2 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighErrorRatio5xx,
			"2026-12-20T18:01:00Z", "2026-12-20T18:01:10Z", 0.5, 0.1, detection.ReasonErrorRatioThresholdExceeded)
		r2, err := coord.ProcessAnomaly(ctx, o2)
		if !errors.Is(err, ErrEscalatedBlocked) || r2.Outcome != OutcomeBlockedEscalated || len(repo.incidents) != 1 {
			t.Fatalf("escalated open: res=%+v err=%v", r2, err)
		}

		c1 := mustEv(t, detection.EventAnomalyCleared, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:02:00Z", "2026-12-20T18:02:10Z", 0.1, 0.3, detection.ReasonOK)
		r3, err := coord.ProcessAnomaly(ctx, c1)
		if !errors.Is(err, ErrEscalatedBlocked) || r3.Outcome != OutcomeBlockedEscalated {
			t.Fatalf("escalated clear: res=%+v err=%v", r3, err)
		}
	})

	t.Run("bounded retry on stale version, context cancellation, unavailable storage", func(t *testing.T) {
		repo := newFakeRepo()
		coord := newSeqCoordinator(t, repo)
		o1 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighLatencyP95,
			"2026-12-20T18:00:00Z", "2026-12-20T18:00:10Z", 1.0, 0.5, detection.ReasonLatencyThresholdExceeded)
		if _, err := coord.ProcessAnomaly(ctx, o1); err != nil {
			t.Fatalf("open: %v", err)
		}
		// One transient stale version retries and succeeds.
		repo.forceErrOnce = postgres.ErrStaleVersion
		o2 := mustEv(t, detection.EventAnomalyOpened, telemetry.OrderService, detection.RuleHighErrorRatio5xx,
			"2026-12-20T18:00:20Z", "2026-12-20T18:00:30Z", 0.3, 0.1, detection.ReasonErrorRatioThresholdExceeded)
		r2, err := coord.ProcessAnomaly(ctx, o2)
		if err != nil || r2.Outcome != OutcomeAttached {
			t.Fatalf("expected retry success, got res=%+v err=%v", r2, err)
		}

		// Unavailable storage is NOT retried as ErrRejected.
		repo.failAllErr = postgres.ErrStorageUnavailable
		if _, err := coord.ProcessAnomaly(ctx, o2); !errors.Is(err, postgres.ErrStorageUnavailable) {
			t.Fatalf("expected ErrStorageUnavailable, got %v", err)
		}
		repo.failAllErr = nil

		// Canceled context preserved.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := coord.ProcessAnomaly(cctx, o2); !errors.Is(err, postgres.ErrStorageUnavailable) {
			t.Fatalf("expected canceled ErrStorageUnavailable, got %v", err)
		}
	})
}
