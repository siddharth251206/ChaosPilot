package monitoring

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/coordinator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

const (
	// DefaultInterval is the provisional polling interval matching Prometheus's 5s scrape interval.
	DefaultInterval = 5 * time.Second
	// DefaultMaxSampleAge is the provisional max allowed age for raw scrape timestamps.
	DefaultMaxSampleAge = 15 * time.Second
	// DefaultMaxPendingBatch bounds in-memory uncommitted anomaly transitions retained across transient DB outages.
	DefaultMaxPendingBatch = 64
)

// SnapshotCollector collects one point-in-time telemetry snapshot.
type SnapshotCollector interface {
	Collect(ctx context.Context) (telemetry.Snapshot, error)
}

// RuleEvaluator evaluates pure deterministic rules over a snapshot.
type RuleEvaluator interface {
	Evaluate(snap telemetry.Snapshot) detection.Evaluation
}

// AnomalyDetector processes sequential evaluations and emits transition events.
type AnomalyDetector interface {
	Process(eval detection.Evaluation) ([]detection.TransitionEvent, error)
}

// TransitionProcessor persists one versioned anomaly event through the incident coordinator.
type TransitionProcessor interface {
	ProcessAnomaly(ctx context.Context, ev incident.AnomalyEvent) (coordinator.Result, error)
}

// EpisodeLister lists persisted uncleared anomaly episodes for startup reconciliation.
type EpisodeLister interface {
	ListActiveEpisodes(ctx context.Context) ([]postgres.ActiveEpisode, error)
}

// StateRestorer restores persisted active episodes into the stateful detector without emitting opening events.
type StateRestorer interface {
	RestoreActiveEpisodes(episodes []detection.ActiveEpisodeRestore) error
}

// TickerFactory constructs a tick channel and stop function (injectable for deterministic tests).
type TickerFactory func(interval time.Duration) (<-chan time.Time, func())

// Config configures a monitoring Runner.
// When Processor is nil, Runner runs in existing log-only mode without requiring persistence dependencies.
type Config struct {
	Interval        time.Duration
	MaxSampleAge    time.Duration
	MaxPendingBatch int
	Logger          *slog.Logger
	TickerFactory   TickerFactory
	Processor       TransitionProcessor
	EpisodeLister   EpisodeLister
	StateRestorer   StateRestorer
}

// Runner executes non-overlapping, context-controlled monitoring cycles.
// At most one cycle runs at a time; missed ticks are skipped rather than queued.
// In persistence-enabled mode, uncommitted events are retained in a bounded FIFO batch and
// detector evaluation pauses until pending events commit (or fails closed on permanent rejection).
type Runner struct {
	collector       SnapshotCollector
	evaluator       RuleEvaluator
	detector        AnomalyDetector
	interval        time.Duration
	maxSampleAge    time.Duration
	maxPendingBatch int
	logger          *slog.Logger
	tickerFactory   TickerFactory
	processor       TransitionProcessor
	episodeLister   EpisodeLister
	stateRestorer   StateRestorer

	mu                 sync.Mutex
	hasSnapStatus      bool
	lastSnapStatus     telemetry.SnapshotStatus
	lastAssessments    map[string]detection.ServiceAssessment
	lastSourceTSByRule map[string]map[detection.RuleID]float64
	reconciled         bool
	persistenceDown    bool
	permanentlyFailed  bool
	permanentReason    string
	pending            []incident.AnomalyEvent
}

// New constructs a validated monitoring Runner.
func New(col SnapshotCollector, ev RuleEvaluator, det AnomalyDetector, cfg Config) (*Runner, error) {
	if col == nil {
		return nil, fmt.Errorf("snapshot collector must not be nil")
	}
	if ev == nil {
		return nil, fmt.Errorf("rule evaluator must not be nil")
	}
	if det == nil {
		return nil, fmt.Errorf("anomaly detector must not be nil")
	}

	interval := cfg.Interval
	if interval == 0 {
		interval = DefaultInterval
	}
	if interval <= 0 {
		return nil, fmt.Errorf("monitoring interval must be positive, got %s", interval)
	}

	maxAge := cfg.MaxSampleAge
	if maxAge == 0 {
		maxAge = DefaultMaxSampleAge
	}
	if maxAge <= 0 {
		return nil, fmt.Errorf("max sample age must be positive, got %s", maxAge)
	}

	maxBatch := cfg.MaxPendingBatch
	if maxBatch == 0 {
		maxBatch = DefaultMaxPendingBatch
	}
	if maxBatch < 1 {
		return nil, fmt.Errorf("max pending batch must be >= 1, got %d", maxBatch)
	}

	if cfg.Processor != nil {
		if cfg.EpisodeLister == nil {
			return nil, fmt.Errorf("episode lister must not be nil when persistence processor is configured")
		}
		if cfg.StateRestorer == nil {
			return nil, fmt.Errorf("state restorer must not be nil when persistence processor is configured")
		}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	tf := cfg.TickerFactory
	if tf == nil {
		tf = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}

	return &Runner{
		collector:          col,
		evaluator:          ev,
		detector:           det,
		interval:           interval,
		maxSampleAge:       maxAge,
		maxPendingBatch:    maxBatch,
		logger:             logger,
		tickerFactory:      tf,
		processor:          cfg.Processor,
		episodeLister:      cfg.EpisodeLister,
		stateRestorer:      cfg.StateRestorer,
		reconciled:         cfg.Processor == nil,
		lastAssessments:    make(map[string]detection.ServiceAssessment),
		lastSourceTSByRule: make(map[string]map[detection.RuleID]float64),
	}, nil
}

// PendingCount returns the current number of uncommitted anomaly events retained for retry.
func (r *Runner) PendingCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

// IsPermanentlyFailed reports whether persistence failed closed due to a permanent rejection or overflow.
func (r *Runner) IsPermanentlyFailed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.permanentlyFailed
}

// Run executes an immediate initial cycle and then runs one cycle per tick until ctx is canceled.
func (r *Runner) Run(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("monitoring context must not be nil")
	}

	r.logger.Info("monitoring loop started",
		"interval", r.interval.String(),
		"max_sample_age", r.maxSampleAge.String(),
		"persistence_enabled", r.processor != nil,
		"max_pending_batch", r.maxPendingBatch,
	)

	if ctx.Err() == nil {
		_, _ = r.RunOnce(ctx)
	}

	ticks, stop := r.tickerFactory(r.interval)
	defer stop()

	for {
		select {
		case <-ctx.Done():
			r.logger.Info("monitoring loop stopped", "reason", ctx.Err().Error(), "pending_events", r.PendingCount())
			return nil
		case <-ticks:
			if ctx.Err() != nil {
				r.logger.Info("monitoring loop stopped", "reason", ctx.Err().Error(), "pending_events", r.PendingCount())
				return nil
			}
			_, _ = r.RunOnce(ctx)
		}
	}
}

// RunOnce executes one reconciliation/flush/collection/evaluation/detection/persistence cycle.
func (r *Runner) RunOnce(ctx context.Context) ([]detection.TransitionEvent, error) {
	if ctx == nil {
		return nil, fmt.Errorf("monitoring cycle context must not be nil")
	}

	if r.processor != nil {
		if r.IsPermanentlyFailed() {
			r.mu.Lock()
			reason := r.permanentReason
			r.mu.Unlock()
			return nil, fmt.Errorf("persistence failed closed: %s", reason)
		}
		if !r.isReconciled() {
			if err := r.reconcile(ctx); err != nil {
				return nil, err
			}
		}
		if r.PendingCount() > 0 {
			if err := r.flushPending(ctx); err != nil {
				return nil, err
			}
		}
	}

	snap, err := r.collector.Collect(ctx)
	if err != nil {
		r.logger.Warn("telemetry collection error", "error", err.Error())
		return nil, fmt.Errorf("collect telemetry snapshot: %w", err)
	}

	r.logSnapshotStatusChange(snap)

	eval := r.evaluator.Evaluate(snap)
	filtered := r.applyFreshnessAndDedupe(snap, eval)
	r.logAssessmentChanges(filtered)

	events, err := r.detector.Process(filtered)
	if err != nil {
		r.logger.Warn("anomaly detector rejected evaluation", "error", err.Error(), "evaluation_time", snap.EvaluationTime.UTC().Format(time.RFC3339Nano))
		return nil, fmt.Errorf("process evaluation: %w", err)
	}

	if r.processor == nil {
		// Preserved log-only behavior when persistence is disabled.
		r.logRawTransitions(events)
		return events, nil
	}

	if len(events) == 0 {
		return nil, nil
	}

	adapted := make([]incident.AnomalyEvent, 0, len(events))
	for _, ev := range events {
		aev, err := incident.FromTransitionEvent(ev)
		if err != nil {
			r.failClosed("invalid_transition_adapter", err)
			return nil, fmt.Errorf("adapt transition event: %w", err)
		}
		adapted = append(adapted, aev)
	}

	r.mu.Lock()
	if len(r.pending)+len(adapted) > r.maxPendingBatch {
		r.mu.Unlock()
		err := fmt.Errorf("pending batch capacity %d exceeded (have %d, new %d)", r.maxPendingBatch, len(r.pending), len(adapted))
		r.failClosed("pending_batch_overflow", err)
		return nil, err
	}
	r.pending = append(r.pending, adapted...)
	r.mu.Unlock()

	if err := r.flushPending(ctx); err != nil {
		return events, err
	}
	return events, nil
}

func (r *Runner) isReconciled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reconciled
}

func (r *Runner) reconcile(ctx context.Context) error {
	episodes, err := r.episodeLister.ListActiveEpisodes(ctx)
	if err != nil {
		r.markPersistenceDown("startup_reconciliation_failed", err)
		return fmt.Errorf("startup reconciliation failed: %w", err)
	}

	restores := make([]detection.ActiveEpisodeRestore, 0, len(episodes))
	escalatedCount := 0
	for _, ep := range episodes {
		restores = append(restores, detection.ActiveEpisodeRestore{
			Service:  ep.Service,
			RuleID:   ep.RuleID,
			OpenedAt: ep.OpenedAt,
		})
		if ep.Status == incident.StatusEscalated {
			escalatedCount++
		}
	}

	if err := r.stateRestorer.RestoreActiveEpisodes(restores); err != nil {
		r.failClosed("reconciliation_invalid_state", err)
		return fmt.Errorf("restore active episodes: %w", err)
	}

	r.mu.Lock()
	wasDown := r.persistenceDown
	r.persistenceDown = false
	r.reconciled = true
	r.mu.Unlock()

	r.logger.Info("startup reconciliation completed",
		"active_episodes_restored", len(restores),
		"escalated_episodes", escalatedCount,
		"recovered_from_unavailable", wasDown,
	)
	return nil
}

func (r *Runner) flushPending(ctx context.Context) error {
	for {
		r.mu.Lock()
		if len(r.pending) == 0 {
			wasDown := r.persistenceDown
			r.persistenceDown = false
			r.mu.Unlock()
			if wasDown {
				r.logger.Info("persistence resumed; pending batch drained")
			}
			return nil
		}
		ev := r.pending[0]
		r.mu.Unlock()

		res, err := r.processor.ProcessAnomaly(ctx, ev)
		if err != nil {
			if errors.Is(err, coordinator.ErrEscalatedBlocked) {
				// Intentional automation exclusion: log explicitly (persisted=false) and pop so monitoring continues.
				r.logger.Warn("anomaly blocked by escalated incident",
					"incident_id", res.IncidentID,
					"event_id", ev.EventID,
					"service", ev.Service,
					"rule_id", string(ev.RuleID),
					"persisted", false,
					"reason", res.Reason,
				)
				r.popHead()
				continue
			}
			if errors.Is(err, coordinator.ErrRejected) || errors.Is(err, postgres.ErrEventPayloadConflict) {
				// Permanent rejection: fail closed without discarding the offending event.
				r.failClosed(res.Reason, err)
				r.logger.Error("anomaly permanently rejected; detector paused",
					"incident_id", res.IncidentID,
					"event_id", ev.EventID,
					"service", ev.Service,
					"rule_id", string(ev.RuleID),
					"reason", res.Reason,
					"error", err.Error(),
				)
				return err
			}
			// Transient storage unavailability or context cancellation: retain event at head and pause detector.
			r.markPersistenceDown("transient_persistence_failure", err)
			return err
		}

		// Log distinct committed/replayed outcomes with incident and event IDs.
		r.logger.Info("anomaly persisted",
			"outcome", string(res.Outcome),
			"incident_id", res.IncidentID,
			"event_id", ev.EventID,
			"service", ev.Service,
			"rule_id", string(ev.RuleID),
			"replayed", res.Replayed,
		)
		r.popHead()
	}
}

func (r *Runner) popHead() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) > 0 {
		r.pending = r.pending[1:]
	}
}

func (r *Runner) markPersistenceDown(reason string, err error) {
	r.mu.Lock()
	alreadyDown := r.persistenceDown
	r.persistenceDown = true
	pending := len(r.pending)
	r.mu.Unlock()

	// Avoid spamming identical failure logs on every retry cycle while degraded.
	if !alreadyDown {
		r.logger.Warn("persistence degraded; retaining pending transitions for retry",
			"reason", reason,
			"pending_events", pending,
			"error", err.Error(),
		)
	}
}

func (r *Runner) failClosed(reason string, err error) {
	r.mu.Lock()
	r.permanentlyFailed = true
	r.permanentReason = reason
	r.mu.Unlock()

	r.logger.Error("persistence failed closed; manual intervention required",
		"reason", reason,
		"error", err.Error(),
	)
}

func (r *Runner) logRawTransitions(events []detection.TransitionEvent) {
	for _, ev := range events {
		args := []any{
			"event", string(ev.Type),
			"service", ev.Service,
			"rule_id", string(ev.RuleID),
			"first_observed_at", ev.FirstObservedAt.UTC().Format(time.RFC3339Nano),
			"confirmed_at", ev.ConfirmedAt.UTC().Format(time.RFC3339Nano),
			"threshold", ev.Threshold,
			"unit", ev.Unit,
			"consecutive_count", ev.ConsecutiveCount,
			"reason", ev.Reason,
		}
		if ev.Observed != nil {
			args = append(args, "observed", *ev.Observed)
		}
		if ev.Type == detection.EventAnomalyOpened {
			r.logger.Warn("anomaly transition", args...)
		} else {
			r.logger.Info("anomaly transition", args...)
		}
	}
}

func (r *Runner) applyFreshnessAndDedupe(snap telemetry.Snapshot, eval detection.Evaluation) detection.Evaluation {
	if snap.Status == telemetry.SnapshotUnavailable {
		return eval
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	evalSec := float64(snap.EvaluationTime.UnixNano()) / 1e9
	maxAgeSec := r.maxSampleAge.Seconds()

	out := detection.Evaluation{
		EvaluationTime: eval.EvaluationTime,
		Window:         eval.Window,
		SnapshotStatus: eval.SnapshotStatus,
		Services:       make([]detection.ServiceResult, 0, len(eval.Services)),
	}

	for _, sr := range eval.Services {
		sm, hasSvc := snap.Services[sr.Service]
		if !hasSvc {
			out.Services = append(out.Services, sr)
			continue
		}
		if _, ok := r.lastSourceTSByRule[sr.Service]; !ok {
			r.lastSourceTSByRule[sr.Service] = make(map[detection.RuleID]float64)
		}

		newRules := make([]detection.RuleResult, 0, len(sr.Rules))
		for _, rr := range sr.Rules {
			updated := r.gateRuleFreshness(evalSec, maxAgeSec, sm, rr)
			newRules = append(newRules, updated)
		}
		out.Services = append(out.Services, detection.ServiceResult{
			Service:    sr.Service,
			Assessment: recomputeAssessment(newRules),
			Rules:      newRules,
		})
	}
	return out
}

func (r *Runner) gateRuleFreshness(evalSec, maxAgeSec float64, sm telemetry.ServiceMetrics, rr detection.RuleResult) detection.RuleResult {
	if rr.Status == detection.RuleUnknown {
		return rr
	}

	availTS, ok, reason, msg := validateSourceTS(evalSec, maxAgeSec, sm.SourceTimestamps.Availability, "availability")
	if !ok {
		return unknownCopy(rr, reason, msg)
	}

	var ruleSourceTS float64
	switch rr.RuleID {
	case detection.RuleAvailability:
		ruleSourceTS = availTS
	case detection.RuleHighErrorRatio5xx:
		reqTS, ok, reason, msg := validateSourceTS(evalSec, maxAgeSec, sm.SourceTimestamps.HTTPRequests, "http_requests")
		if !ok {
			return unknownCopy(rr, reason, msg)
		}
		ruleSourceTS = reqTS
	case detection.RuleHighLatencyP95:
		if _, ok, reason, msg := validateSourceTS(evalSec, maxAgeSec, sm.SourceTimestamps.HTTPRequests, "http_requests"); !ok {
			return unknownCopy(rr, reason, msg)
		}
		latTS, ok, reason, msg := validateSourceTS(evalSec, maxAgeSec, sm.SourceTimestamps.HTTPLatency, "http_latency")
		if !ok {
			return unknownCopy(rr, reason, msg)
		}
		ruleSourceTS = latTS
	default:
		return rr
	}

	if prevTS, seen := r.lastSourceTSByRule[rr.Service][rr.RuleID]; seen && ruleSourceTS <= prevTS {
		dup := rr
		dup.Status = detection.RuleDuplicateSource
		dup.Reason = detection.ReasonDuplicateSource
		dup.Message = fmt.Sprintf("duplicate underlying scrape timestamp %.3f (prev %.3f)", ruleSourceTS, prevTS)
		return dup
	}

	r.lastSourceTSByRule[rr.Service][rr.RuleID] = ruleSourceTS
	return rr
}

func validateSourceTS(evalSec, maxAgeSec float64, m telemetry.Measurement, label string) (float64, bool, string, string) {
	if m.Status != telemetry.StatusValid || m.Value == nil || math.IsNaN(*m.Value) || math.IsInf(*m.Value, 0) {
		return 0, false, detection.ReasonSourceMissing, fmt.Sprintf("%s raw source timestamp unavailable (%s)", label, m.Status)
	}
	ts := *m.Value
	if ts > evalSec {
		return 0, false, detection.ReasonSourceFuture, fmt.Sprintf("%s raw source timestamp %.3f is ahead of evaluation time %.3f", label, ts, evalSec)
	}
	age := evalSec - ts
	if age > maxAgeSec {
		return 0, false, detection.ReasonSourceStale, fmt.Sprintf("%s raw source timestamp age %.3fs exceeds max %.3fs", label, age, maxAgeSec)
	}
	return ts, true, "", ""
}

func unknownCopy(rr detection.RuleResult, reason, msg string) detection.RuleResult {
	rr.Status = detection.RuleUnknown
	rr.Observed = nil
	rr.Reason = reason
	rr.Message = msg
	return rr
}

func recomputeAssessment(rules []detection.RuleResult) detection.ServiceAssessment {
	allNormal := true
	for _, rr := range rules {
		if rr.Status == detection.RuleBreached {
			return detection.AssessmentAbnormal
		}
		if rr.Status != detection.RuleNormal {
			allNormal = false
		}
	}
	if allNormal {
		return detection.AssessmentHealthy
	}
	return detection.AssessmentUnknown
}

func (r *Runner) logSnapshotStatusChange(snap telemetry.Snapshot) {
	r.mu.Lock()
	changed := !r.hasSnapStatus || r.lastSnapStatus != snap.Status
	r.hasSnapStatus = true
	r.lastSnapStatus = snap.Status
	r.mu.Unlock()

	if snap.Status == telemetry.SnapshotUnavailable {
		r.logger.Warn("telemetry snapshot unavailable",
			"queries_failed", snap.QueriesFailed,
			"queries_succeeded", snap.QueriesSucceeded,
		)
	} else if changed {
		r.logger.Info("telemetry snapshot status changed",
			"status", string(snap.Status),
			"queries_succeeded", snap.QueriesSucceeded,
			"queries_failed", snap.QueriesFailed,
		)
	}
}

func (r *Runner) logAssessmentChanges(eval detection.Evaluation) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, sr := range eval.Services {
		prev, seen := r.lastAssessments[sr.Service]
		if !seen || prev != sr.Assessment {
			r.lastAssessments[sr.Service] = sr.Assessment
			r.logger.Info("service assessment changed",
				"service", sr.Service,
				"previous", string(prev),
				"current", string(sr.Assessment),
			)
		}
	}
}
