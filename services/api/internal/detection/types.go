package detection

import (
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

const (
	// DefaultMaxLatencyP95Seconds is a provisional experimental default (not a measured optimal value).
	DefaultMaxLatencyP95Seconds = 0.5
	// DefaultMaxErrorRatio5xx is a provisional experimental default (not a measured optimal value).
	DefaultMaxErrorRatio5xx = 0.10
	// DefaultMinRequestCount is the provisional minimum estimated request count over the snapshot window.
	DefaultMinRequestCount = 10.0
)

// RuleID identifies a deterministic evaluation rule.
type RuleID string

const (
	RuleAvailability      RuleID = "availability"
	RuleHighErrorRatio5xx RuleID = "http_error_ratio_5xx"
	RuleHighLatencyP95    RuleID = "http_p95_latency"
)

// RuleStatus classifies the evaluation outcome of one rule.
type RuleStatus string

const (
	RuleNormal          RuleStatus = "normal"
	RuleBreached        RuleStatus = "breached"
	RuleUnknown         RuleStatus = "unknown"
	RuleDuplicateSource RuleStatus = "duplicate_source"
)

// ServiceAssessment summarizes all rule evaluations for one service.
type ServiceAssessment string

const (
	AssessmentHealthy  ServiceAssessment = "healthy"
	AssessmentAbnormal ServiceAssessment = "abnormal"
	AssessmentUnknown  ServiceAssessment = "unknown"
)

// Machine-readable evaluation reasons.
const (
	ReasonOK                          = "ok"
	ReasonAvailabilityDown            = "availability_down"
	ReasonAvailabilityNotUp           = "availability_not_up"
	ReasonLatencyThresholdExceeded    = "latency_threshold_exceeded"
	ReasonErrorRatioThresholdExceeded = "error_ratio_threshold_exceeded"
	ReasonInsufficientTraffic         = "insufficient_traffic"
	ReasonSnapshotUnavailable         = "snapshot_unavailable"
	ReasonServiceMissing              = "service_missing"
	ReasonMeasurementMissing          = "measurement_missing"
	ReasonMeasurementNonFinite        = "measurement_non_finite"
	ReasonMeasurementQueryError       = "measurement_query_error"
	ReasonMeasurementAmbiguous        = "measurement_ambiguous"
	ReasonMeasurementInvalidDomain    = "measurement_invalid_domain"
	ReasonUnitMismatch                = "unit_mismatch"
	ReasonDuplicateSource             = "duplicate_source"
	ReasonSourceStale                 = "source_stale"
	ReasonSourceFuture                = "source_future"
	ReasonSourceMissing               = "source_missing"
)

// Config holds validated, immutable thresholds for the rule evaluator.
type Config struct {
	Services             []string
	MaxLatencyP95Seconds float64
	MaxErrorRatio5xx     float64
	MinRequestCount      float64
}

// RuleResult records the deterministic outcome of evaluating one rule on one service.
type RuleResult struct {
	RuleID         RuleID     `json:"rule_id"`
	Service        string     `json:"service"`
	EvaluationTime time.Time  `json:"evaluation_time"`
	Status         RuleStatus `json:"status"`
	Observed       *float64   `json:"observed,omitempty"`
	Threshold      float64    `json:"threshold"`
	Unit           string     `json:"unit"`
	Reason         string     `json:"reason"`
	Message        string     `json:"message"`
}

// ServiceResult aggregates all rule evaluations for one service.
type ServiceResult struct {
	Service    string            `json:"service"`
	Assessment ServiceAssessment `json:"assessment"`
	Rules      []RuleResult      `json:"rules"`
}

// Evaluation holds the deterministic evaluation output for an entire telemetry snapshot.
type Evaluation struct {
	EvaluationTime time.Time                `json:"evaluation_time"`
	Window         string                   `json:"window"`
	SnapshotStatus telemetry.SnapshotStatus `json:"snapshot_status"`
	Services       []ServiceResult          `json:"services"`
}
