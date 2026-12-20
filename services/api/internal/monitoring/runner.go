package monitoring

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

const (
	// DefaultInterval is the provisional polling interval matching Prometheus's 5s scrape interval.
	DefaultInterval = 5 * time.Second
	// DefaultMaxSampleAge is the provisional max allowed age for raw scrape timestamps.
	DefaultMaxSampleAge = 15 * time.Second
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

// TickerFactory constructs a tick channel and stop function (injectable for deterministic tests).
type TickerFactory func(interval time.Duration) (<-chan time.Time, func())

// Config configures a monitoring Runner.
type Config struct {
	Interval      time.Duration
	MaxSampleAge  time.Duration
	Logger        *slog.Logger
	TickerFactory TickerFactory
}

// Runner executes non-overlapping, context-controlled monitoring cycles.
// At most one cycle runs at a time; missed ticks are skipped rather than queued.
type Runner struct {
	collector     SnapshotCollector
	evaluator     RuleEvaluator
	detector      AnomalyDetector
	interval      time.Duration
	maxSampleAge  time.Duration
	logger        *slog.Logger
	tickerFactory TickerFactory

	mu                 sync.Mutex
	hasSnapStatus      bool
	lastSnapStatus     telemetry.SnapshotStatus
	lastAssessments    map[string]detection.ServiceAssessment
	lastSourceTSByRule map[string]map[detection.RuleID]float64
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
		logger:             logger,
		tickerFactory:      tf,
		lastAssessments:    make(map[string]detection.ServiceAssessment),
		lastSourceTSByRule: make(map[string]map[detection.RuleID]float64),
	}, nil
}

// Run executes an immediate initial cycle and then runs one cycle per tick until ctx is canceled.
func (r *Runner) Run(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("monitoring context must not be nil")
	}

	r.logger.Info("monitoring loop started",
		"interval", r.interval.String(),
		"max_sample_age", r.maxSampleAge.String(),
	)

	// Immediate initial cycle without waiting a full interval.
	if ctx.Err() == nil {
		_, _ = r.RunOnce(ctx)
	}

	ticks, stop := r.tickerFactory(r.interval)
	defer stop()

	for {
		select {
		case <-ctx.Done():
			r.logger.Info("monitoring loop stopped", "reason", ctx.Err().Error())
			return nil
		case <-ticks:
			if ctx.Err() != nil {
				r.logger.Info("monitoring loop stopped", "reason", ctx.Err().Error())
				return nil
			}
			_, _ = r.RunOnce(ctx)
		}
	}
}

// RunOnce executes exactly one collection, freshness-validation, evaluation, and detection cycle.
func (r *Runner) RunOnce(ctx context.Context) ([]detection.TransitionEvent, error) {
	if ctx == nil {
		return nil, fmt.Errorf("monitoring cycle context must not be nil")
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
	return events, nil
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
	// If already unknown (e.g., missing/insufficient traffic/query_error), keep unknown as-is.
	if rr.Status == detection.RuleUnknown {
		return rr
	}

	// Availability source timestamp gates every rule for this service.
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

	// Duplicate underlying scrape check (independent per service and rule).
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
