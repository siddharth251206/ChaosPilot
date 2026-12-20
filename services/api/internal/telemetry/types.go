package telemetry

import (
	"context"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
)

const (
	// DefaultWindow is the default rolling lookback window used for rate, increase, and quantile queries.
	DefaultWindow = 60 * time.Second
	// DefaultCollectionTimeout bounds the total wall-clock time for a single snapshot collection.
	DefaultCollectionTimeout = 10 * time.Second
	// DefaultMaxConcurrency caps simultaneous outbound queries to Prometheus per snapshot.
	DefaultMaxConcurrency = 3

	UnitBool01      = "bool_0_1"
	UnitReqPerSec   = "requests_per_second"
	UnitReqEst      = "requests_estimated"
	UnitRatio01     = "ratio_0_1"
	UnitSeconds     = "seconds"
	UnitOpsPerSec   = "ops_per_second"
	UnitUnixSeconds = "unix_seconds"
	OrderService    = "order-service"
	PaymentService  = "payment-service"
	PayDependency   = "payment-service"
	PayOperation    = "create_payment"
)

// Querier abstracts read-only Prometheus instant queries for deterministic testing.
type Querier interface {
	Query(ctx context.Context, promQL string, evalTime time.Time) (prometheus.QueryResult, error)
}

// MeasurementStatus explicitly classifies the validity of one collected measurement.
type MeasurementStatus string

const (
	StatusValid         MeasurementStatus = "valid"
	StatusMissing       MeasurementStatus = "missing"
	StatusNonFinite     MeasurementStatus = "non_finite"
	StatusQueryError    MeasurementStatus = "query_error"
	StatusAmbiguous     MeasurementStatus = "ambiguous"
	StatusInvalidDomain MeasurementStatus = "invalid_domain"
)

// Measurement holds a single typed telemetry observation with explicit validity and unit metadata.
type Measurement struct {
	Status          MeasurementStatus `json:"status"`
	Value           *float64          `json:"value,omitempty"`
	RawValue        string            `json:"raw_value,omitempty"`
	Unit            string            `json:"unit"`
	SampleTimestamp float64           `json:"sample_timestamp,omitempty"`
	Error           string            `json:"error,omitempty"`
}

// IsValid reports whether the measurement contains a finite, domain-valid numeric value.
func (m Measurement) IsValid() bool {
	return m.Status == StatusValid && m.Value != nil
}

// IsZero reports whether the measurement is a valid numeric zero.
func (m Measurement) IsZero() bool {
	return m.IsValid() && *m.Value == 0
}

// DependencyMetrics holds outbound dependency telemetry from one service to a named dependency.
type DependencyMetrics struct {
	Dependency   string                 `json:"dependency"`
	Operation    string                 `json:"operation"`
	OutcomeRates map[string]Measurement `json:"outcome_rates"`
	P95Latency   Measurement            `json:"p95_latency"`
}

// SourceTimestamps records the latest underlying raw scrape timestamps per source metric.
// Assumes a single scrape target per monitored service (max by (job)).
type SourceTimestamps struct {
	Availability Measurement `json:"availability"`
	HTTPRequests Measurement `json:"http_requests"`
	HTTPLatency  Measurement `json:"http_latency"`
}

// ServiceMetrics holds inbound and (when applicable) outbound dependency telemetry for one service.
type ServiceMetrics struct {
	Service          string                       `json:"service"`
	Availability     Measurement                  `json:"availability"`
	RequestRate      Measurement                  `json:"request_rate"`
	RequestCountEst  Measurement                  `json:"request_count_estimated"`
	ErrorRatio5xx    Measurement                  `json:"error_ratio_5xx"`
	P95Latency       Measurement                  `json:"p95_latency"`
	SourceTimestamps SourceTimestamps             `json:"source_timestamps"`
	Dependencies     map[string]DependencyMetrics `json:"dependencies,omitempty"`
	UnexpectedLabels []string                     `json:"unexpected_labels,omitempty"`
}

// SnapshotStatus summarizes overall query execution completeness for a Snapshot.
type SnapshotStatus string

const (
	SnapshotComplete    SnapshotStatus = "complete"
	SnapshotPartial     SnapshotStatus = "partial"
	SnapshotUnavailable SnapshotStatus = "unavailable"
)

// Snapshot is an immutable point-in-time evaluation across all monitored services.
// EvaluationTime is the explicit query timestamp passed to Prometheus; it does not
// guarantee freshness of the underlying raw scrape timestamps inside each Measurement.
type Snapshot struct {
	EvaluationTime   time.Time                 `json:"evaluation_time"`
	Window           string                    `json:"window"`
	Status           SnapshotStatus            `json:"status"`
	QueriesSucceeded int                       `json:"queries_succeeded"`
	QueriesFailed    int                       `json:"queries_failed"`
	Services         map[string]ServiceMetrics `json:"services"`
	Warnings         []string                  `json:"warnings,omitempty"`
	Infos            []string                  `json:"infos,omitempty"`
	QueryErrors      map[string]string         `json:"query_errors,omitempty"`
}

// Config configures a telemetry Collector.
type Config struct {
	Services          []string
	Window            time.Duration
	CollectionTimeout time.Duration
	MaxConcurrency    int
	Now               func() time.Time
}
