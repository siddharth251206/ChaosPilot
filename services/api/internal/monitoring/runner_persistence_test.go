package monitoring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/coordinator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type stubCollector struct {
	calls int
	snap  telemetry.Snapshot
}

func (s *stubCollector) Collect(_ context.Context) (telemetry.Snapshot, error) {
	s.calls++
	return s.snap, nil
}

type stubEvaluator struct{}

func (stubEvaluator) Evaluate(snap telemetry.Snapshot) detection.Evaluation {
	return detection.Evaluation{
		EvaluationTime: snap.EvaluationTime,
		Window:         snap.Window,
		SnapshotStatus: snap.Status,
	}
}

type stubDetector struct {
	calls  int
	events []detection.TransitionEvent
}

func (s *stubDetector) Process(_ detection.Evaluation) ([]detection.TransitionEvent, error) {
	s.calls++
	out := s.events
	s.events = nil
	return out, nil
}

type stubLister struct {
	eps []postgres.ActiveEpisode
	err error
}

func (s *stubLister) ListActiveEpisodes(_ context.Context) ([]postgres.ActiveEpisode, error) {
	return s.eps, s.err
}

type stubRestorer struct {
	restored []detection.ActiveEpisodeRestore
	err      error
}

func (s *stubRestorer) RestoreActiveEpisodes(eps []detection.ActiveEpisodeRestore) error {
	if s.err != nil {
		return s.err
	}
	s.restored = append([]detection.ActiveEpisodeRestore(nil), eps...)
	return nil
}

type stubProcessor struct {
	fn    func(ev incident.AnomalyEvent) (coordinator.Result, error)
	calls []string
}

func (s *stubProcessor) ProcessAnomaly(_ context.Context, ev incident.AnomalyEvent) (coordinator.Result, error) {
	s.calls = append(s.calls, ev.EventID)
	return s.fn(ev)
}

func makeTransition(t *testing.T, evType detection.EventType, rule detection.RuleID, t1, t2 time.Time, obs, thresh float64) detection.TransitionEvent {
	t.Helper()
	unit := telemetry.UnitSeconds
	reason := detection.ReasonLatencyThresholdExceeded
	if rule == detection.RuleHighErrorRatio5xx {
		unit = telemetry.UnitRatio01
		reason = detection.ReasonErrorRatioThresholdExceeded
	}
	if evType == detection.EventAnomalyCleared {
		reason = detection.ReasonOK
	}
	return detection.TransitionEvent{
		Type: evType, Service: telemetry.OrderService, RuleID: rule,
		FirstObservedAt: t1, ConfirmedAt: t2, Observed: &obs,
		Threshold: thresh, Unit: unit, ConsecutiveCount: 3, Reason: reason,
	}
}

func newTestLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewJSONHandler(&buf, nil)), &buf
}

func TestPersistenceReconciliationFailureAndRetry(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC)
	col := &stubCollector{snap: telemetry.Snapshot{EvaluationTime: t0, Window: "60s", Status: telemetry.SnapshotComplete}}
	det := &stubDetector{}
	lister := &stubLister{err: postgres.ErrStorageUnavailable}
	restorer := &stubRestorer{}
	proc := &stubProcessor{fn: func(ev incident.AnomalyEvent) (coordinator.Result, error) {
		return coordinator.Result{Outcome: coordinator.OutcomeCreated, EventID: ev.EventID, IncidentID: "inc-1"}, nil
	}}
	logger, logs := newTestLogger()

	runner, err := New(col, stubEvaluator{}, det, Config{
		Logger:        logger,
		Processor:     proc,
		EpisodeLister: lister,
		StateRestorer: restorer,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Cycle 1: reconciliation fails -> detector must NOT advance with empty state.
	if _, err := runner.RunOnce(context.Background()); err == nil {
		t.Fatalf("expected reconciliation error")
	}
	if det.calls != 0 || col.calls != 0 {
		t.Fatalf("detector/collector advanced despite failed reconciliation: det=%d col=%d", det.calls, col.calls)
	}

	// Cycle 2: DB recovers with 1 active episode -> reconciles without opening event, then runs detector.
	lister.err = nil
	lister.eps = []postgres.ActiveEpisode{{
		IncidentID: "inc-restored-1", Service: telemetry.OrderService, Status: incident.StatusOpen,
		RuleID: detection.RuleHighLatencyP95, OpeningEventID: "anom-" + strings.Repeat("a", 64), OpenedAt: t0,
	}}
	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("cycle 2 failed: %v", err)
	}
	if len(restorer.restored) != 1 || det.calls != 1 {
		t.Fatalf("expected 1 restored episode and 1 detector call, got restored=%d det=%d", len(restorer.restored), det.calls)
	}
	if !strings.Contains(logs.String(), "startup reconciliation completed") {
		t.Fatalf("expected reconciliation log, got %s", logs.String())
	}
}

func TestPersistencePartialBatchRetryAndReplayAckLoss(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC)
	ev1 := makeTransition(t, detection.EventAnomalyOpened, detection.RuleHighLatencyP95, t0, t0.Add(10*time.Second), 1.5, 0.5)
	ev2 := makeTransition(t, detection.EventAnomalyOpened, detection.RuleHighErrorRatio5xx, t0.Add(5*time.Second), t0.Add(15*time.Second), 0.3, 0.1)

	col := &stubCollector{snap: telemetry.Snapshot{EvaluationTime: t0.Add(15 * time.Second), Window: "60s", Status: telemetry.SnapshotComplete}}
	det := &stubDetector{events: []detection.TransitionEvent{ev1, ev2}}
	lister := &stubLister{}
	restorer := &stubRestorer{}

	attempts := 0
	proc := &stubProcessor{fn: func(ev incident.AnomalyEvent) (coordinator.Result, error) {
		attempts++
		// Event 1 succeeds immediately; Event 2 fails transiently once (simulating ack loss), then replays cleanly.
		if attempts == 1 {
			return coordinator.Result{Outcome: coordinator.OutcomeCreated, EventID: ev.EventID, IncidentID: "inc-batch-1"}, nil
		}
		if attempts == 2 {
			return coordinator.Result{}, postgres.ErrStorageUnavailable
		}
		return coordinator.Result{Outcome: coordinator.OutcomeReplayed, EventID: ev.EventID, IncidentID: "inc-batch-1", Replayed: true}, nil
	}}
	logger, logs := newTestLogger()

	runner, err := New(col, stubEvaluator{}, det, Config{
		Logger:          logger,
		MaxPendingBatch: 4,
		Processor:       proc,
		EpisodeLister:   lister,
		StateRestorer:   restorer,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Cycle 1: ev1 commits & pops; ev2 retained as pending (PendingCount == 1).
	if _, err := runner.RunOnce(context.Background()); !errors.Is(err, postgres.ErrStorageUnavailable) {
		t.Fatalf("cycle 1 expected transient storage error, got %v", err)
	}
	if runner.PendingCount() != 1 || det.calls != 1 {
		t.Fatalf("expected pending=1 det=1, got pending=%d det=%d", runner.PendingCount(), det.calls)
	}

	// Cycle 2: flushes retained ev2 with original EventID (recognized as replay), logs resume, then advances detector.
	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("cycle 2 failed: %v", err)
	}
	if runner.PendingCount() != 0 || det.calls != 2 {
		t.Fatalf("expected pending=0 det=2, got pending=%d det=%d", runner.PendingCount(), det.calls)
	}
	if proc.calls[1] != proc.calls[2] {
		t.Fatalf("retry changed event ID: %s != %s", proc.calls[1], proc.calls[2])
	}
	if !strings.Contains(logs.String(), "persistence resumed") || !strings.Contains(logs.String(), `"replayed":true`) {
		t.Fatalf("missing expected resume/replay logs: %s", logs.String())
	}
}

func TestPersistencePermanentRejectionAndEscalatedExclusion(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC)
	evEsc := makeTransition(t, detection.EventAnomalyOpened, detection.RuleHighLatencyP95, t0, t0.Add(10*time.Second), 1.5, 0.5)
	evBad := makeTransition(t, detection.EventAnomalyOpened, detection.RuleHighErrorRatio5xx, t0.Add(10*time.Second), t0.Add(20*time.Second), 0.3, 0.1)

	col := &stubCollector{snap: telemetry.Snapshot{EvaluationTime: t0.Add(20 * time.Second), Window: "60s", Status: telemetry.SnapshotComplete}}
	det := &stubDetector{events: []detection.TransitionEvent{evEsc, evBad}}
	proc := &stubProcessor{fn: func(ev incident.AnomalyEvent) (coordinator.Result, error) {
		if ev.RuleID == detection.RuleHighLatencyP95 {
			return coordinator.Result{Outcome: coordinator.OutcomeBlockedEscalated, EventID: ev.EventID, IncidentID: "inc-esc", Reason: "incident_escalated"},
				fmt.Errorf("%w: escalated", coordinator.ErrEscalatedBlocked)
		}
		return coordinator.Result{Outcome: coordinator.OutcomeRejected, EventID: ev.EventID, Reason: "payload_conflict"},
			fmt.Errorf("%w: %w", coordinator.ErrRejected, postgres.ErrEventPayloadConflict)
	}}
	logger, logs := newTestLogger()

	runner, err := New(col, stubEvaluator{}, det, Config{
		Logger:        logger,
		Processor:     proc,
		EpisodeLister: &stubLister{},
		StateRestorer: &stubRestorer{},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// evEsc logs persisted=false and pops; evBad triggers permanent fail-closed without discarding evBad.
	if _, err := runner.RunOnce(context.Background()); !errors.Is(err, coordinator.ErrRejected) {
		t.Fatalf("expected ErrRejected, got %v", err)
	}
	if !runner.IsPermanentlyFailed() || runner.PendingCount() != 1 {
		t.Fatalf("expected permanentlyFailed=true pending=1, got failed=%v pending=%d", runner.IsPermanentlyFailed(), runner.PendingCount())
	}
	if !strings.Contains(logs.String(), `"persisted":false`) || !strings.Contains(logs.String(), "anomaly permanently rejected") {
		t.Fatalf("expected escalated/permanent logs, got %s", logs.String())
	}

	// Subsequent cycle refuses to advance detector while permanently failed.
	if _, err := runner.RunOnce(context.Background()); err == nil {
		t.Fatalf("expected subsequent cycle to stay failed closed")
	}
	if det.calls != 1 {
		t.Fatalf("detector advanced after permanent fail-closed: calls=%d", det.calls)
	}
}
