package detection

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

// Evaluator applies pure, stateless detection rules to a telemetry.Snapshot.
type Evaluator struct {
	services             []string
	maxLatencyP95Seconds float64
	maxErrorRatio5xx     float64
	minRequestCount      float64
}

// New constructs a validated pure rule Evaluator.
func New(cfg Config) (*Evaluator, error) {
	services := slices.Clone(cfg.Services)
	if len(services) == 0 {
		services = []string{telemetry.OrderService, telemetry.PaymentService}
	}
	seen := make(map[string]bool, len(services))
	for i, svc := range services {
		trimmed := strings.TrimSpace(svc)
		if trimmed == "" {
			return nil, fmt.Errorf("service name must not be empty")
		}
		if seen[trimmed] {
			return nil, fmt.Errorf("duplicate service name %q", trimmed)
		}
		seen[trimmed] = true
		services[i] = trimmed
	}
	slices.Sort(services)

	maxLat := cfg.MaxLatencyP95Seconds
	if maxLat == 0 {
		maxLat = DefaultMaxLatencyP95Seconds
	}
	if !isFinite(maxLat) || maxLat <= 0 {
		return nil, fmt.Errorf("max latency p95 threshold must be finite and positive, got %v", maxLat)
	}

	maxErr := cfg.MaxErrorRatio5xx
	if maxErr == 0 {
		maxErr = DefaultMaxErrorRatio5xx
	}
	if !isFinite(maxErr) || maxErr < 0 || maxErr > 1 {
		return nil, fmt.Errorf("max error ratio threshold must be finite and in [0, 1], got %v", maxErr)
	}

	minReq := cfg.MinRequestCount
	if minReq == 0 {
		minReq = DefaultMinRequestCount
	}
	if !isFinite(minReq) || minReq <= 0 {
		return nil, fmt.Errorf("min request count must be finite and positive, got %v", minReq)
	}

	return &Evaluator{
		services:             services,
		maxLatencyP95Seconds: maxLat,
		maxErrorRatio5xx:     maxErr,
		minRequestCount:      minReq,
	}, nil
}

// Evaluate computes deterministic per-service rule evaluations without mutating snap.
func (e *Evaluator) Evaluate(snap telemetry.Snapshot) Evaluation {
	eval := Evaluation{
		EvaluationTime: snap.EvaluationTime,
		Window:         snap.Window,
		SnapshotStatus: snap.Status,
		Services:       make([]ServiceResult, 0, len(e.services)),
	}

	for _, svc := range e.services {
		eval.Services = append(eval.Services, e.evaluateService(snap, svc))
	}
	return eval
}

func (e *Evaluator) evaluateService(snap telemetry.Snapshot, svc string) ServiceResult {
	rules := make([]RuleResult, 0, 3)

	if snap.Status == telemetry.SnapshotUnavailable {
		rules = append(rules,
			unknownRule(RuleAvailability, svc, snap.EvaluationTime, 0, telemetry.UnitBool01, ReasonSnapshotUnavailable, "telemetry snapshot unavailable"),
			unknownRule(RuleHighErrorRatio5xx, svc, snap.EvaluationTime, e.maxErrorRatio5xx, telemetry.UnitRatio01, ReasonSnapshotUnavailable, "telemetry snapshot unavailable"),
			unknownRule(RuleHighLatencyP95, svc, snap.EvaluationTime, e.maxLatencyP95Seconds, telemetry.UnitSeconds, ReasonSnapshotUnavailable, "telemetry snapshot unavailable"),
		)
		return ServiceResult{Service: svc, Assessment: AssessmentUnknown, Rules: rules}
	}

	sm, ok := snap.Services[svc]
	if !ok {
		rules = append(rules,
			unknownRule(RuleAvailability, svc, snap.EvaluationTime, 0, telemetry.UnitBool01, ReasonServiceMissing, fmt.Sprintf("service %q missing from snapshot", svc)),
			unknownRule(RuleHighErrorRatio5xx, svc, snap.EvaluationTime, e.maxErrorRatio5xx, telemetry.UnitRatio01, ReasonServiceMissing, fmt.Sprintf("service %q missing from snapshot", svc)),
			unknownRule(RuleHighLatencyP95, svc, snap.EvaluationTime, e.maxLatencyP95Seconds, telemetry.UnitSeconds, ReasonServiceMissing, fmt.Sprintf("service %q missing from snapshot", svc)),
		)
		return ServiceResult{Service: svc, Assessment: AssessmentUnknown, Rules: rules}
	}

	availRes := evalAvailability(svc, snap, sm.Availability)
	rules = append(rules, availRes)

	// When availability is down or unknown, do not trust potentially stale traffic metrics.
	if availRes.Status != RuleNormal {
		reason := ReasonAvailabilityNotUp
		msg := fmt.Sprintf("service %q availability is %s (%s); skipping traffic-dependent evaluation", svc, availRes.Status, availRes.Reason)
		rules = append(rules,
			unknownRule(RuleHighErrorRatio5xx, svc, snap.EvaluationTime, e.maxErrorRatio5xx, telemetry.UnitRatio01, reason, msg),
			unknownRule(RuleHighLatencyP95, svc, snap.EvaluationTime, e.maxLatencyP95Seconds, telemetry.UnitSeconds, reason, msg),
		)
		return ServiceResult{Service: svc, Assessment: aggregateAssessment(rules), Rules: rules}
	}

	// Minimum traffic evidence gate for traffic-dependent rules.
	if reason, msg, ok := e.checkTrafficEvidence(sm.RequestCountEst); !ok {
		rules = append(rules,
			unknownRule(RuleHighErrorRatio5xx, svc, snap.EvaluationTime, e.maxErrorRatio5xx, telemetry.UnitRatio01, reason, msg),
			unknownRule(RuleHighLatencyP95, svc, snap.EvaluationTime, e.maxLatencyP95Seconds, telemetry.UnitSeconds, reason, msg),
		)
		return ServiceResult{Service: svc, Assessment: aggregateAssessment(rules), Rules: rules}
	}

	rules = append(rules,
		evalUpperBound(RuleHighErrorRatio5xx, svc, snap, sm.ErrorRatio5xx, e.maxErrorRatio5xx, telemetry.UnitRatio01, validateRatio, ReasonErrorRatioThresholdExceeded, "HTTP 5xx error ratio"),
		evalUpperBound(RuleHighLatencyP95, svc, snap, sm.P95Latency, e.maxLatencyP95Seconds, telemetry.UnitSeconds, validateNonNegative, ReasonLatencyThresholdExceeded, "HTTP p95 latency"),
	)
	return ServiceResult{Service: svc, Assessment: aggregateAssessment(rules), Rules: rules}
}

func (e *Evaluator) checkTrafficEvidence(m telemetry.Measurement) (string, string, bool) {
	if reason, msg, ok := validateMeasurement(m, telemetry.UnitReqEst, validateNonNegative); !ok {
		return reason, fmt.Sprintf("request count evidence unavailable: %s", msg), false
	}
	if *m.Value < e.minRequestCount {
		return ReasonInsufficientTraffic, fmt.Sprintf("estimated request count %.2f is below minimum %.2f", *m.Value, e.minRequestCount), false
	}
	return "", "", true
}

func evalAvailability(svc string, snap telemetry.Snapshot, m telemetry.Measurement) RuleResult {
	if reason, msg, ok := validateMeasurement(m, telemetry.UnitBool01, validateBool01); !ok {
		return unknownRule(RuleAvailability, svc, snap.EvaluationTime, 0, telemetry.UnitBool01, reason, msg)
	}
	v := *m.Value
	if v == 0 {
		return RuleResult{
			RuleID:         RuleAvailability,
			Service:        svc,
			EvaluationTime: snap.EvaluationTime,
			Status:         RuleBreached,
			Observed:       &v,
			Threshold:      0,
			Unit:           telemetry.UnitBool01,
			Reason:         ReasonAvailabilityDown,
			Message:        fmt.Sprintf("service %q scrape availability is down (up=0)", svc),
		}
	}
	return RuleResult{
		RuleID:         RuleAvailability,
		Service:        svc,
		EvaluationTime: snap.EvaluationTime,
		Status:         RuleNormal,
		Observed:       &v,
		Threshold:      0,
		Unit:           telemetry.UnitBool01,
		Reason:         ReasonOK,
		Message:        fmt.Sprintf("service %q scrape availability is up (up=1)", svc),
	}
}

func evalUpperBound(
	id RuleID,
	svc string,
	snap telemetry.Snapshot,
	m telemetry.Measurement,
	threshold float64,
	unit string,
	domainCheck func(float64) error,
	breachReason string,
	label string,
) RuleResult {
	if reason, msg, ok := validateMeasurement(m, unit, domainCheck); !ok {
		return unknownRule(id, svc, snap.EvaluationTime, threshold, unit, reason, msg)
	}
	v := *m.Value
	if v > threshold {
		return RuleResult{
			RuleID:         id,
			Service:        svc,
			EvaluationTime: snap.EvaluationTime,
			Status:         RuleBreached,
			Observed:       &v,
			Threshold:      threshold,
			Unit:           unit,
			Reason:         breachReason,
			Message:        fmt.Sprintf("%s %.6f %s exceeds threshold %.6f %s", label, v, unit, threshold, unit),
		}
	}
	return RuleResult{
		RuleID:         id,
		Service:        svc,
		EvaluationTime: snap.EvaluationTime,
		Status:         RuleNormal,
		Observed:       &v,
		Threshold:      threshold,
		Unit:           unit,
		Reason:         ReasonOK,
		Message:        fmt.Sprintf("%s %.6f %s is within threshold %.6f %s", label, v, unit, threshold, unit),
	}
}

func validateMeasurement(m telemetry.Measurement, wantUnit string, domainCheck func(float64) error) (string, string, bool) {
	if m.Unit != wantUnit {
		return ReasonUnitMismatch, fmt.Sprintf("expected unit %q, got %q", wantUnit, m.Unit), false
	}
	switch m.Status {
	case telemetry.StatusValid:
		if m.Value == nil || !isFinite(*m.Value) {
			return ReasonMeasurementNonFinite, "valid status with nil or non-finite value", false
		}
		if err := domainCheck(*m.Value); err != nil {
			return ReasonMeasurementInvalidDomain, err.Error(), false
		}
		return "", "", true
	case telemetry.StatusMissing:
		return ReasonMeasurementMissing, "measurement series is missing", false
	case telemetry.StatusNonFinite:
		return ReasonMeasurementNonFinite, fmt.Sprintf("measurement value is non-finite (%s)", m.RawValue), false
	case telemetry.StatusQueryError:
		return ReasonMeasurementQueryError, fmt.Sprintf("measurement query failed: %s", m.Error), false
	case telemetry.StatusAmbiguous:
		return ReasonMeasurementAmbiguous, fmt.Sprintf("measurement is ambiguous: %s", m.Error), false
	case telemetry.StatusInvalidDomain:
		return ReasonMeasurementInvalidDomain, fmt.Sprintf("measurement failed domain validation: %s", m.Error), false
	default:
		return ReasonMeasurementInvalidDomain, fmt.Sprintf("unsupported measurement status %q", m.Status), false
	}
}

func aggregateAssessment(rules []RuleResult) ServiceAssessment {
	allNormal := true
	for _, r := range rules {
		if r.Status == RuleBreached {
			return AssessmentAbnormal
		}
		if r.Status != RuleNormal {
			allNormal = false
		}
	}
	if allNormal {
		return AssessmentHealthy
	}
	return AssessmentUnknown
}

func unknownRule(id RuleID, svc string, ts time.Time, threshold float64, unit, reason, msg string) RuleResult {
	return RuleResult{
		RuleID:         id,
		Service:        svc,
		EvaluationTime: ts,
		Status:         RuleUnknown,
		Threshold:      threshold,
		Unit:           unit,
		Reason:         reason,
		Message:        msg,
	}
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func validateBool01(v float64) error {
	if v != 0 && v != 1 {
		return fmt.Errorf("availability must be 0 or 1, got %v", v)
	}
	return nil
}

func validateNonNegative(v float64) error {
	if v < 0 {
		return fmt.Errorf("value must be non-negative, got %v", v)
	}
	return nil
}

func validateRatio(v float64) error {
	if v < 0 || v > 1 {
		return fmt.Errorf("ratio must be in [0, 1], got %v", v)
	}
	return nil
}
