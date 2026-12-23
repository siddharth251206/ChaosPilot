// Package verifier implements ChaosPilot's pure, deterministic post-action
// recovery verification evaluator reusing telemetry.Snapshot and detection thresholds.
//
// Safety invariants (ADR-036):
//   - Pre-action rolling-window samples (eval_time < action_completed_at + lookback)
//     are explicitly classified PRE_WINDOW_IGNORED and can NEVER certify recovery.
//   - Missing, stale, non-finite, duplicate, or insufficient-traffic samples NEVER
//     count as qualifying healthy observations.
//   - Any conflicting/unrelated active anomaly immediately blocks resolution.
package verifier

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

const (
	SchemaVersionV1 = "1.0"

	DefaultLookbackWindow       = 60 * time.Second
	DefaultVerificationTimeout  = 5 * time.Minute
	DefaultConsecutiveHealthy   = 3
	DefaultMaxUnhealthy         = 3
	DefaultMaxLatencyP95Seconds = 0.3
	DefaultMaxErrorRatio5xx     = 0.05
	DefaultMinRequestCount      = 10.0
	DefaultMaxSampleAge         = 15 * time.Second
)

// Status is the durable lifecycle state of a post-action recovery verification.
type Status string

const (
	StatusPending              Status = "PENDING"
	StatusInProgress           Status = "IN_PROGRESS"
	StatusVerifiedRecovered    Status = "VERIFIED_RECOVERED"
	StatusVerificationFailed   Status = "VERIFICATION_FAILED"
	StatusInsufficientEvidence Status = "INSUFFICIENT_EVIDENCE"
	StatusUncertain            Status = "UNCERTAIN"
)

// IsTerminal reports whether verification can no longer accept observations.
func (s Status) IsTerminal() bool {
	switch s {
	case StatusVerifiedRecovered, StatusVerificationFailed, StatusInsufficientEvidence, StatusUncertain:
		return true
	default:
		return false
	}
}

// ObservationClass classifies one evaluated post-action telemetry snapshot.
type ObservationClass string

const (
	ObsQualifyingHealthy   ObservationClass = "QUALIFYING_HEALTHY"
	ObsBreached            ObservationClass = "BREACHED"
	ObsInsufficientTraffic ObservationClass = "INSUFFICIENT_TRAFFIC"
	ObsMissingOrStale      ObservationClass = "MISSING_OR_STALE"
	ObsPreWindowIgnored    ObservationClass = "PRE_WINDOW_IGNORED"
	ObsDuplicateSample     ObservationClass = "DUPLICATE_SAMPLE"
	ObsConflictingAnomaly  ObservationClass = "CONFLICTING_ANOMALY"
)

// Config defines bounded post-action verification thresholds and windows.
type Config struct {
	LookbackWindow             time.Duration
	VerificationTimeout        time.Duration
	RequiredConsecutiveHealthy int
	MaxUnhealthyBeforeFail     int
	MaxLatencyP95Seconds       float64
	MaxErrorRatio5xx           float64
	MinRequestCount            float64
	MaxSampleAge               time.Duration
	CheckPaymentDependency     bool
}

// DefaultConfig returns verification settings aligned with detection recovery thresholds.
func DefaultConfig() Config {
	return Config{
		LookbackWindow:             DefaultLookbackWindow,
		VerificationTimeout:        DefaultVerificationTimeout,
		RequiredConsecutiveHealthy: DefaultConsecutiveHealthy,
		MaxUnhealthyBeforeFail:     DefaultMaxUnhealthy,
		MaxLatencyP95Seconds:       DefaultMaxLatencyP95Seconds,
		MaxErrorRatio5xx:           DefaultMaxErrorRatio5xx,
		MinRequestCount:            DefaultMinRequestCount,
		MaxSampleAge:               DefaultMaxSampleAge,
		CheckPaymentDependency:     true,
	}
}

// Record matches contracts/recovery-verification.v1.schema.json and recovery_verifications.
type Record struct {
	SchemaVersion              string     `json:"schema_version"`
	VerificationID             string     `json:"verification_id"`
	ActionID                   string     `json:"action_id"`
	IncidentID                 string     `json:"incident_id"`
	OpeningEventID             string     `json:"opening_event_id"`
	Service                    string     `json:"service"`
	Status                     Status     `json:"status"`
	ActionCompletedAt          time.Time  `json:"action_completed_at"`
	LookbackWindowSeconds      int        `json:"lookback_window_seconds"`
	MeasurementStartsAt        time.Time  `json:"measurement_starts_at"`
	StartedAt                  time.Time  `json:"started_at"`
	DeadlineAt                 time.Time  `json:"deadline_at"`
	CompletedAt                *time.Time `json:"completed_at,omitempty"`
	RequiredConsecutiveHealthy int        `json:"required_consecutive_healthy"`
	MaxLatencyP95Seconds       float64    `json:"max_latency_p95_seconds"`
	MaxErrorRatio5xx           float64    `json:"max_error_ratio_5xx"`
	MinRequestCount            float64    `json:"min_request_count"`
	MaxSampleAgeSeconds        int        `json:"max_sample_age_seconds"`
	ConsecutiveHealthy         int        `json:"consecutive_healthy"`
	ConsecutiveUnhealthy       int        `json:"consecutive_unhealthy"`
	TotalObservations          int        `json:"total_observations"`
	LastEvalTime               *time.Time `json:"last_eval_time,omitempty"`
	LastSampleTimestamp        *float64   `json:"last_sample_timestamp,omitempty"`
	OutcomeReason              *string    `json:"outcome_reason,omitempty"`
	UpdatedAt                  time.Time  `json:"updated_at"`
	Version                    int        `json:"version"`
}

// ObservationRecord matches an append-only row in recovery_verification_observations.
type ObservationRecord struct {
	ObservationID         string           `json:"observation_id"`
	VerificationID        string           `json:"verification_id"`
	EvalTime              time.Time        `json:"eval_time"`
	SourceSampleTimestamp *float64         `json:"source_sample_timestamp,omitempty"`
	Classification        ObservationClass `json:"classification"`
	ReasonCodes           []string         `json:"reason_codes"`
	MeasuredValues        map[string]any   `json:"measured_values"`
	RecordedAt            time.Time        `json:"recorded_at"`
}

// EvaluationResult holds the deterministic classification of one snapshot.
type EvaluationResult struct {
	Classification        ObservationClass
	ReasonCodes           []string
	SourceSampleTimestamp *float64
	MeasuredValues        map[string]any
}

// NewVerificationID generates `rver-<32 hex>`.
func NewVerificationID() (string, error) { return randID("rver-") }

// NewObservationID generates `rvob-<32 hex>`.
func NewObservationID() (string, error) { return randID("rvob-") }

func randID(prefix string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate %s id: %w", prefix, err)
	}
	return prefix + hex.EncodeToString(buf[:]), nil
}

// EvaluateObservation deterministically evaluates one telemetry.Snapshot against the
// verification record's clean post-action window, freshness, traffic, and recovery thresholds.
func EvaluateObservation(
	rec Record,
	snap telemetry.Snapshot,
	hasConflictingActiveAnomaly bool,
	checkPaymentDependency bool,
) EvaluationResult {
	values := map[string]any{}
	evalUTC := snap.EvaluationTime.UTC()

	// 1. Conflicting/new active anomaly always blocks recovery certification.
	if hasConflictingActiveAnomaly {
		return EvaluationResult{
			Classification: ObsConflictingAnomaly,
			ReasonCodes:    []string{"conflicting_active_anomaly"},
			MeasuredValues: values,
		}
	}

	// 2. Clean post-action measurement window check (excludes pre-action rolling lookback).
	if evalUTC.IsZero() || evalUTC.Before(rec.MeasurementStartsAt.UTC()) {
		return EvaluationResult{
			Classification: ObsPreWindowIgnored,
			ReasonCodes:    []string{"rolling_window_overlaps_pre_action"},
			MeasuredValues: values,
		}
	}

	// 3. Reject duplicate/out-of-order evaluation times.
	if rec.LastEvalTime != nil && !evalUTC.After(rec.LastEvalTime.UTC()) {
		return EvaluationResult{
			Classification: ObsDuplicateSample,
			ReasonCodes:    []string{"duplicate_or_out_of_order_eval_time"},
			MeasuredValues: values,
		}
	}

	// 4. Snapshot query completeness.
	if snap.Status != telemetry.SnapshotComplete {
		return EvaluationResult{
			Classification: ObsMissingOrStale,
			ReasonCodes:    []string{"snapshot_" + string(snap.Status)},
			MeasuredValues: values,
		}
	}

	svc, ok := snap.Services[rec.Service]
	if !ok {
		return EvaluationResult{
			Classification: ObsMissingOrStale,
			ReasonCodes:    []string{"service_metrics_missing"},
			MeasuredValues: values,
		}
	}

	// 5. Required measurements must all be valid & finite.
	if !isFiniteValid(svc.Availability) || !isFiniteValid(svc.RequestCountEst) ||
		!isFiniteValid(svc.P95Latency) || !isFiniteValid(svc.ErrorRatio5xx) {
		return EvaluationResult{
			Classification: ObsMissingOrStale,
			ReasonCodes:    []string{"required_metric_missing_or_non_finite"},
			MeasuredValues: values,
		}
	}

	// 6. Underlying raw scrape timestamp freshness & duplicate detection.
	availTS, okA := validFiniteTimestamp(svc.SourceTimestamps.Availability)
	reqTS, okR := validFiniteTimestamp(svc.SourceTimestamps.HTTPRequests)
	latTS, okL := validFiniteTimestamp(svc.SourceTimestamps.HTTPLatency)
	if !okA || !okR || !okL {
		return EvaluationResult{
			Classification: ObsMissingOrStale,
			ReasonCodes:    []string{"source_scrape_timestamp_missing"},
			MeasuredValues: values,
		}
	}
	oldestTS := math.Min(availTS, math.Min(reqTS, latTS))
	newestTS := math.Max(availTS, math.Max(reqTS, latTS))
	evalUnix := float64(evalUTC.UnixNano()) / 1e9
	maxAge := float64(rec.MaxSampleAgeSeconds)
	if maxAge <= 0 {
		maxAge = DefaultMaxSampleAge.Seconds()
	}
	if newestTS > evalUnix+1.0 || (evalUnix-oldestTS) > maxAge {
		return EvaluationResult{
			Classification:        ObsMissingOrStale,
			ReasonCodes:           []string{"source_scrape_timestamp_stale_or_future"},
			SourceSampleTimestamp: &oldestTS,
			MeasuredValues:        values,
		}
	}
	// Belt-and-suspenders: raw scrape timestamps must also be strictly after action completion.
	actionCompletedUnix := float64(rec.ActionCompletedAt.UTC().UnixNano()) / 1e9
	if oldestTS < actionCompletedUnix {
		return EvaluationResult{
			Classification:        ObsPreWindowIgnored,
			ReasonCodes:           []string{"source_scrape_precedes_action_completion"},
			SourceSampleTimestamp: &oldestTS,
			MeasuredValues:        values,
		}
	}
	// Require strictly newer scrape timestamp than the prior observation to avoid counting one scrape multiple times.
	if rec.LastSampleTimestamp != nil && oldestTS <= *rec.LastSampleTimestamp {
		return EvaluationResult{
			Classification:        ObsDuplicateSample,
			ReasonCodes:           []string{"duplicate_source_scrape_timestamp"},
			SourceSampleTimestamp: &oldestTS,
			MeasuredValues:        values,
		}
	}

	values["availability"] = *svc.Availability.Value
	values["request_count_estimated"] = *svc.RequestCountEst.Value
	values["http_p95_latency_seconds"] = *svc.P95Latency.Value
	values["http_error_ratio_5xx"] = *svc.ErrorRatio5xx.Value
	values["source_sample_timestamp"] = oldestTS

	// 7. Sufficient real traffic check.
	if *svc.RequestCountEst.Value < rec.MinRequestCount {
		return EvaluationResult{
			Classification:        ObsInsufficientTraffic,
			ReasonCodes:           []string{"insufficient_real_traffic"},
			SourceSampleTimestamp: &oldestTS,
			MeasuredValues:        values,
		}
	}

	// 8. Recovery threshold checks.
	var breachReasons []string
	if *svc.Availability.Value != 1.0 {
		breachReasons = append(breachReasons, "service_unavailable")
	}
	if *svc.P95Latency.Value > rec.MaxLatencyP95Seconds {
		breachReasons = append(breachReasons, "http_p95_latency_above_recovery_threshold")
	}
	if *svc.ErrorRatio5xx.Value > rec.MaxErrorRatio5xx {
		breachReasons = append(breachReasons, "http_error_ratio_above_recovery_threshold")
	}

	// 9. Relevant dependency health check (order-service -> payment-service).
	if checkPaymentDependency && rec.Service == telemetry.OrderService {
		dep, hasDep := svc.Dependencies[telemetry.PayDependency]
		if !hasDep || !isFiniteValid(dep.P95Latency) {
			return EvaluationResult{
				Classification:        ObsMissingOrStale,
				ReasonCodes:           []string{"payment_dependency_metrics_missing"},
				SourceSampleTimestamp: &oldestTS,
				MeasuredValues:        values,
			}
		}
		values["payment_dependency_p95_seconds"] = *dep.P95Latency.Value
		if *dep.P95Latency.Value > rec.MaxLatencyP95Seconds {
			breachReasons = append(breachReasons, "payment_dependency_p95_above_recovery_threshold")
		}
		// Compute technical failure ratio excluding normal business declines.
		var totalOps, failOps float64
		for outcome, m := range dep.OutcomeRates {
			if !isFiniteValid(m) {
				continue
			}
			totalOps += *m.Value
			if outcome != "success" && outcome != "declined" {
				failOps += *m.Value
			}
		}
		if totalOps <= 0 {
			return EvaluationResult{
				Classification:        ObsInsufficientTraffic,
				ReasonCodes:           []string{"payment_dependency_operations_missing"},
				SourceSampleTimestamp: &oldestTS,
				MeasuredValues:        values,
			}
		}
		depFailRatio := failOps / totalOps
		values["payment_dependency_failure_ratio"] = depFailRatio
		if depFailRatio > rec.MaxErrorRatio5xx {
			breachReasons = append(breachReasons, "payment_dependency_failure_ratio_above_threshold")
		}
	}

	if len(breachReasons) > 0 {
		return EvaluationResult{
			Classification:        ObsBreached,
			ReasonCodes:           breachReasons,
			SourceSampleTimestamp: &oldestTS,
			MeasuredValues:        values,
		}
	}

	return EvaluationResult{
		Classification:        ObsQualifyingHealthy,
		ReasonCodes:           []string{"all_post_action_recovery_thresholds_met"},
		SourceSampleTimestamp: &oldestTS,
		MeasuredValues:        values,
	}
}

func isFiniteValid(m telemetry.Measurement) bool {
	return m.IsValid() && !math.IsNaN(*m.Value) && !math.IsInf(*m.Value, 0)
}

func validFiniteTimestamp(m telemetry.Measurement) (float64, bool) {
	if !isFiniteValid(m) || *m.Value <= 0 {
		return 0, false
	}
	return *m.Value, true
}
