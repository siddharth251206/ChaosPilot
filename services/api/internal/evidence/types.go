package evidence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

const (
	// SchemaVersionV1 identifies the v1.0 diagnostic evidence snapshot contract.
	SchemaVersionV1 = "1.0"

	// Provisional default collection window and safety bounds (ADR-026).
	DefaultWindow              = 120 * time.Second
	MaxWindow                  = 600 * time.Second
	DefaultStep                = 5 * time.Second
	DefaultRateWindow          = 60 * time.Second
	DefaultMaxConcurrency      = 3
	DefaultQueryTimeout        = prometheus.DefaultTimeout
	DefaultCollectionTimeout   = 10 * time.Second
	DefaultMaxSamplesPerSeries = 121 // covers MaxWindow (600s) / DefaultStep (5s) + 1
	DefaultMaxSeriesPerQuery   = 32
	DefaultMaxEventPages       = 5 // up to 500 audit events scanned at page limit 100

	// Configured dependency operation and verified workload outcome labels
	// (matching workloads/order-service/internal/client/payment.go).
	DependencyOperation = telemetry.PayOperation
)

// KnownDependencyOutcomes lists every bounded outcome label emitted by order-service's PaymentClient.
var KnownDependencyOutcomes = []string{
	"success",
	"declined",
	"timeout",
	"transport_error",
	"upstream_error",
	"invalid_response",
	"canceled",
}

var (
	// ErrInvalidInput indicates a malformed incident ID, opening event ID, or collector config.
	ErrInvalidInput = errors.New("invalid evidence request")
	// ErrNotFound indicates the requested incident or opening event does not exist or does not belong to the incident.
	ErrNotFound = errors.New("incident or episode not found")
	// ErrStorageUnavailable indicates the backing incident store could not be reached.
	ErrStorageUnavailable = errors.New("evidence storage unavailable")
)

// RangeQuerier abstracts read-only Prometheus matrix range queries for deterministic testing.
type RangeQuerier interface {
	QueryRange(ctx context.Context, promQL string, start, end time.Time, step time.Duration) (prometheus.RangeResult, error)
}

// IncidentSource defines the minimal read-only repository subset required by Collector.
type IncidentSource interface {
	GetIncident(ctx context.Context, incidentID string) (incident.Incident, error)
	LookupAnomalyEvent(ctx context.Context, eventID string) (postgres.EventLookup, bool, error)
	ListIncidentEvents(ctx context.Context, incidentID string, limit int, cursor string) (postgres.ListEventsPage, error)
}

// CoverageStatus summarizes query execution completeness across predefined diagnostic queries.
type CoverageStatus string

const (
	CoverageComplete    CoverageStatus = "complete"
	CoveragePartial     CoverageStatus = "partial"
	CoverageUnavailable CoverageStatus = "unavailable"
)

// EvidenceStatus classifies the data quality of one metric evidence entry.
type EvidenceStatus string

const (
	StatusValid         EvidenceStatus = "valid"
	StatusMissing       EvidenceStatus = "missing"
	StatusNonFinite     EvidenceStatus = "non_finite"
	StatusPartial       EvidenceStatus = "partial"
	StatusQueryError    EvidenceStatus = "query_error"
	StatusInvalidDomain EvidenceStatus = "invalid_domain"
	StatusAmbiguous     EvidenceStatus = "ambiguous"
	StatusDeferred      EvidenceStatus = "deferred"
)

// Provenance classifies whether a metric item is an observed fact or derived summary.
type Provenance string

const (
	ProvenanceObservedFact Provenance = "observed_fact"
	ProvenanceDerived      Provenance = "derived_metric_summary"
)

// Window describes the retrospective investigation interval anchored at opening_event.confirmed_at.
type Window struct {
	Start             time.Time `json:"start"`
	End               time.Time `json:"end"`
	StepSeconds       int64     `json:"step_seconds"`
	DurationSeconds   int64     `json:"duration_seconds"`
	RateWindowSeconds int64     `json:"rate_window_seconds"`
	AnchorSource      string    `json:"anchor_source"`
}

// HistoricalOpeningEvent captures immutable facts of the episode's opening anomaly event.
type HistoricalOpeningEvent struct {
	EventID          string           `json:"event_id"`
	Service          string           `json:"service"`
	RuleID           detection.RuleID `json:"rule_id"`
	FirstObservedAt  time.Time        `json:"first_observed_at"`
	ConfirmedAt      time.Time        `json:"confirmed_at"`
	Observed         *float64         `json:"observed,omitempty"`
	Threshold        float64          `json:"threshold"`
	Unit             string           `json:"unit"`
	ConsecutiveCount int              `json:"consecutive_count"`
	Reason           string           `json:"reason"`
	Message          string           `json:"message,omitempty"`
}

// CurrentIncidentMetadata clearly labels live incident fields that are NOT historical snapshots.
type CurrentIncidentMetadata struct {
	IsHistoricalSnapshot bool            `json:"is_historical_snapshot"`
	CurrentStatus        incident.Status `json:"current_status"`
	CurrentVersion       int             `json:"current_version"`
	CurrentUpdatedAt     time.Time       `json:"current_updated_at"`
	CurrentResolvedAt    *time.Time      `json:"current_resolved_at,omitempty"`
	CurrentEscalatedAt   *time.Time      `json:"current_escalated_at,omitempty"`
	Note                 string          `json:"note"`
}

// IncidentContext separates retrospective opening facts from current non-historical metadata.
type IncidentContext struct {
	HistoricalOpeningEvent HistoricalOpeningEvent  `json:"historical_opening_event"`
	CurrentMetadata        CurrentIncidentMetadata `json:"current_metadata"`
}

// TopologyEdge describes one static configured dependency relationship.
type TopologyEdge struct {
	FromService  string `json:"from_service"`
	ToService    string `json:"to_service"`
	Dependency   string `json:"dependency"`
	Operation    string `json:"operation"`
	Protocol     string `json:"protocol"`
	RelationType string `json:"relation_type"`
}

// Topology captures the trusted static workload architecture (no Toxiproxy or fault shortcuts).
type Topology struct {
	Source   string         `json:"source"`
	Services []string       `json:"services"`
	Edges    []TopologyEdge `json:"edges"`
}

// EventItem holds one sanitized audit event strictly at or before the cutoff timestamp.
type EventItem struct {
	EventID              string          `json:"event_id"`
	EventType            string          `json:"event_type"`
	SourceAnomalyEventID *string         `json:"source_anomaly_event_id,omitempty"`
	RecordedAt           time.Time       `json:"recorded_at"`
	Payload              json.RawMessage `json:"payload"`
}

// EventsSection wraps the cutoff-filtered incident audit timeline.
// Items contains only events within [window.start, window.end]; earlier events are separated into PriorBackgroundEvents.
type EventsSection struct {
	CutoffAt              time.Time   `json:"cutoff_at"`
	InclusionRule         string      `json:"inclusion_rule"`
	Truncated             bool        `json:"truncated"`
	PriorBackgroundEvents []EventItem `json:"prior_background_events,omitempty"`
	Items                 []EventItem `json:"items"`
}

// SamplePoint represents one validated timestamped point in a metric time series.
type SamplePoint struct {
	Timestamp time.Time `json:"timestamp"`
	Value     *float64  `json:"value,omitempty"`
	RawValue  string    `json:"raw_value"`
	Quality   string    `json:"quality"`
}

// SeriesSummary holds derived summary statistics over valid finite samples only.
type SeriesSummary struct {
	SampleCount        int       `json:"sample_count"`
	ValidCount         int       `json:"valid_count"`
	NonFiniteCount     int       `json:"non_finite_count"`
	InvalidDomainCount int       `json:"invalid_domain_count"`
	Min                float64   `json:"min"`
	Max                float64   `json:"max"`
	Mean               float64   `json:"mean"`
	FirstValue         float64   `json:"first_value"`
	LastValue          float64   `json:"last_value"`
	FirstTimestamp     time.Time `json:"first_timestamp"`
	LastTimestamp      time.Time `json:"last_timestamp"`
}

// MetricEvidence represents one bounded, citable metric series or explicit missing placeholder.
type MetricEvidence struct {
	CitationID string            `json:"citation_id"`
	QueryID    string            `json:"query_id"`
	PromQL     string            `json:"promql"`
	Category   string            `json:"category"`
	Service    string            `json:"service"`
	Dependency string            `json:"dependency,omitempty"`
	Operation  string            `json:"operation,omitempty"`
	Outcome    string            `json:"outcome,omitempty"`
	Labels     map[string]string `json:"labels"`
	Unit       string            `json:"unit"`
	Status     EvidenceStatus    `json:"status"`
	Provenance Provenance        `json:"provenance"`
	Summary    *SeriesSummary    `json:"summary,omitempty"`
	Samples    []SamplePoint     `json:"samples"`
	Error      string            `json:"error,omitempty"`
}

// MissingEvidenceItem explicitly records missing, invalid, unavailable, or deferred evidence.
type MissingEvidenceItem struct {
	Category string         `json:"category"`
	Target   string         `json:"target"`
	Status   EvidenceStatus `json:"status"`
	Detail   string         `json:"detail"`
}

// Limits records the safety bounds applied when collecting this snapshot.
type Limits struct {
	MaxConcurrency           int     `json:"max_concurrency"`
	MaxSamplesPerSeries      int     `json:"max_samples_per_series"`
	MaxSeriesPerQuery        int     `json:"max_series_per_query"`
	QueryTimeoutSeconds      float64 `json:"query_timeout_seconds"`
	CollectionTimeoutSeconds float64 `json:"collection_timeout_seconds"`
	MaxWindowSeconds         int64   `json:"max_window_seconds"`
}

// Snapshot is the versioned v1.0 diagnostic evidence snapshot returned to callers.
type Snapshot struct {
	SchemaVersion      string                `json:"schema_version"`
	SnapshotID         string                `json:"snapshot_id"`
	IncidentID         string                `json:"incident_id"`
	OpeningEventID     string                `json:"opening_event_id"`
	CollectedAt        time.Time             `json:"collected_at"`
	CoverageStatus     CoverageStatus        `json:"coverage_status"`
	CoverageNote       string                `json:"coverage_note"`
	Window             Window                `json:"window"`
	IncidentContext    IncidentContext       `json:"incident_context"`
	ConfiguredTopology Topology              `json:"configured_topology"`
	Events             EventsSection         `json:"events"`
	MetricEvidence     []MetricEvidence      `json:"metric_evidence"`
	MissingEvidence    []MissingEvidenceItem `json:"missing_evidence"`
	Warnings           []string              `json:"warnings,omitempty"`
	QueryErrors        map[string]string     `json:"query_errors,omitempty"`
	Limits             Limits                `json:"limits"`
	Disclaimers        []string              `json:"disclaimers"`
}

// Config configures the deterministic diagnostic evidence collector.
type Config struct {
	Services            []string
	Window              time.Duration
	Step                time.Duration
	RateWindow          time.Duration
	MaxConcurrency      int
	CollectionTimeout   time.Duration
	QueryTimeout        time.Duration
	MaxSamplesPerSeries int
	MaxSeriesPerQuery   int
	MaxEventPages       int
	Now                 func() time.Time
}
