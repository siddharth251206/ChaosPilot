// Package reliability builds deterministic, read-only per-episode reliability
// reports strictly from persisted control-plane records (Phase 10.3.1).
//
// Semantic invariants:
//   - Breach confirmation duration (first_observed -> confirmed) is NOT fault TTD.
//   - Anomaly clearance is NOT incident resolution.
//   - Actuator execution completion is NOT verified recovery.
//   - Model/workflow duration is NOT total dispatch duration.
//   - Single-episode durations are NOT statistical MTTD or MTTR.
//   - Unavailable measurements are explicit nulls with documented reasons.
package reliability

import "time"

const (
	SchemaVersionV1   = "1.0"
	SnapshotIsolation = "repeatable_read_only"
	MaxReportItems    = 100
)

// DurationMS represents an explicitly nullable duration in milliseconds.
type DurationMS struct {
	ValueMS           *float64 `json:"value_ms"`
	UnavailableReason *string  `json:"unavailable_reason,omitempty"`
}

// TimestampRFC3339 represents an explicitly nullable absolute timestamp.
type TimestampRFC3339 struct {
	Value             *time.Time `json:"value"`
	UnavailableReason *string    `json:"unavailable_reason,omitempty"`
}

// TruncationFlags records per-collection bounded-slice truncation explicitly.
type TruncationFlags struct {
	Investigations bool `json:"investigations"`
	DispatchJobs   bool `json:"dispatch_jobs"`
	Recoveries     bool `json:"recoveries"`
}

// Report is the top-level versioned envelope returned for one anomaly episode.
type Report struct {
	SchemaVersion               string               `json:"schema_version"`
	GeneratedAt                 time.Time            `json:"generated_at"`
	SnapshotIsolation           string               `json:"snapshot_isolation"`
	Incident                    IncidentSection      `json:"incident"`
	Anomaly                     AnomalySection       `json:"anomaly"`
	Investigations              []InvestigationEntry `json:"investigations"`
	UnlinkedDispatchJobs        []DispatchEntry      `json:"unlinked_dispatch_jobs"`
	UnmatchedLinkedDispatchJobs []DispatchEntry      `json:"unmatched_linked_dispatch_jobs"`
	Recoveries                  []RecoveryEntry      `json:"recoveries"`
	ExternalGroundTruth         ExternalGroundTruth  `json:"external_ground_truth"`
	Truncated                   bool                 `json:"truncated"`
	Truncation                  TruncationFlags      `json:"truncation"`
	Disclaimers                 []string             `json:"disclaimers"`
}

// IncidentSection holds summary metadata for the parent incident.
type IncidentSection struct {
	IncidentID  string     `json:"incident_id"`
	Service     string     `json:"service"`
	Status      string     `json:"status"`
	OpenedAt    time.Time  `json:"opened_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ResolvedAt  *time.Time `json:"resolved_at"`
	EscalatedAt *time.Time `json:"escalated_at"`
	Version     int        `json:"version"`
}

// AnomalySection holds exact episode timestamps and breach/active durations.
type AnomalySection struct {
	OpeningEventID       string     `json:"opening_event_id"`
	RuleID               string     `json:"rule_id"`
	FirstObservedAt      *time.Time `json:"first_observed_at"`
	ConfirmedAt          time.Time  `json:"confirmed_at"`
	BreachConfirmationMS DurationMS `json:"breach_confirmation_ms"`
	ClearedAt            *time.Time `json:"cleared_at"`
	ClearingEventID      *string    `json:"clearing_event_id"`
	ActiveDurationMS     DurationMS `json:"active_duration_ms"`
}

// DispatchEntry holds persisted automatic dispatch timing and budget accounting.
type DispatchEntry struct {
	JobID                 string     `json:"job_id"`
	Status                string     `json:"status"`
	Reason                *string    `json:"reason,omitempty"`
	InvestigationID       *string    `json:"investigation_id,omitempty"`
	EnqueuedAt            time.Time  `json:"enqueued_at"`
	ClaimedAt             *time.Time `json:"claimed_at"`
	CompletedAt           *time.Time `json:"completed_at"`
	QueueWaitMS           DurationMS `json:"queue_wait_ms"`
	TotalDispatchMS       DurationMS `json:"total_dispatch_ms"`
	ReservedModelAttempts int        `json:"reserved_model_attempts"`
	ConsumedModelAttempts *int       `json:"consumed_model_attempts"`
}

// InvestigationEntry attributes metrics strictly to one persisted revision.
type InvestigationEntry struct {
	InvestigationID         string         `json:"investigation_id"`
	Revision                int            `json:"revision"`
	PreviousInvestigationID *string        `json:"previous_investigation_id,omitempty"`
	DispatchMode            string         `json:"dispatch_mode"`
	Status                  string         `json:"status"`
	FailureReason           *string        `json:"failure_reason,omitempty"`
	ConfiguredModel         string         `json:"configured_model"`
	ModelVersion            *string        `json:"model_version,omitempty"`
	RequestedAt             time.Time      `json:"requested_at"`
	StartedAt               *time.Time     `json:"started_at"`
	CompletedAt             *time.Time     `json:"completed_at"`
	ModelWorkflowDurationMS DurationMS     `json:"model_workflow_duration_ms"`
	WallClockDurationMS     DurationMS     `json:"wall_clock_duration_ms"`
	StartedToCompletedMS    DurationMS     `json:"started_to_completed_ms"`
	ModelRequestsInitiated  *int           `json:"model_requests_initiated"`
	ModelResponsesCompleted *int           `json:"model_responses_completed"`
	ValidationRetries       *int           `json:"validation_retries"`
	EvidenceFetches         *int           `json:"evidence_fetches"`
	PromptTokens            *int           `json:"prompt_tokens"`
	OutputTokens            *int           `json:"output_tokens"`
	TotalTokens             *int           `json:"total_tokens"`
	Dispatch                *DispatchEntry `json:"dispatch"`
}

// VerificationEntry holds post-action verification timing and causal resolution linkage.
type VerificationEntry struct {
	VerificationID           string     `json:"verification_id"`
	Status                   string     `json:"status"`
	StartedAt                time.Time  `json:"started_at"`
	MeasurementStartsAt      time.Time  `json:"measurement_starts_at"`
	CompletedAt              *time.Time `json:"completed_at"`
	DurationMS               DurationMS `json:"duration_ms"`
	TotalObservations        int        `json:"total_observations"`
	ConsecutiveHealthy       int        `json:"consecutive_healthy"`
	ConsecutiveUnhealthy     int        `json:"consecutive_unhealthy"`
	OutcomeReason            *string    `json:"outcome_reason,omitempty"`
	IncidentResolvedAt       *time.Time `json:"incident_resolved_at"`
	IncidentResolutionReason *string    `json:"incident_resolution_reason"`
}

// RecoveryEntry attributes policy, execution, and verification strictly to one action.
type RecoveryEntry struct {
	ActionID                   string             `json:"action_id"`
	InvestigationID            string             `json:"investigation_id"`
	PolicyDecisionID           string             `json:"policy_decision_id"`
	AuthorizationOutcome       string             `json:"authorization_outcome"`
	ActionType                 string             `json:"action_type"`
	TargetComponent            string             `json:"target_component"`
	Status                     string             `json:"status"`
	AuthorizedAt               time.Time          `json:"authorized_at"`
	ExecutionStartedAt         *time.Time         `json:"execution_started_at"`
	ExecutionCompletedAt       *time.Time         `json:"execution_completed_at"`
	ExecutionDurationMS        DurationMS         `json:"execution_duration_ms"`
	ExecutionOutcome           *string            `json:"execution_outcome,omitempty"`
	RecoveryVerificationStatus string             `json:"recovery_verification_status"`
	Verification               *VerificationEntry `json:"verification"`
}

// ExternalGroundTruth explicitly reports metrics requiring external fault timestamps
// or multi-trial samples that do not exist in domain storage.
type ExternalGroundTruth struct {
	FaultInjectedAt TimestampRFC3339 `json:"fault_injected_at"`
	TTDMS           DurationMS       `json:"ttd_ms"`
	TTRMS           DurationMS       `json:"ttr_ms"`
	MTTDMS          DurationMS       `json:"mttd_ms"`
	MTTRMS          DurationMS       `json:"mttr_ms"`
}

// InvestigationRecord is the persisted source record supplied to BuildReport.
type InvestigationRecord struct {
	InvestigationID         string
	Revision                int
	PreviousInvestigationID *string
	Status                  string
	FailureReason           *string
	ConfiguredModel         string
	ModelVersion            *string
	RequestedAt             time.Time
	StartedAt               *time.Time
	CompletedAt             *time.Time
	DurationMS              *float64
	ModelRequestsInitiated  *int
	ModelResponsesCompleted *int
	ValidationRetries       *int
	EvidenceFetches         *int
	PromptTokens            *int
	OutputTokens            *int
	TotalTokens             *int
	LinkedDispatch          *DispatchRecord
}

// DispatchRecord is the persisted automatic dispatch source record supplied to BuildReport.
type DispatchRecord struct {
	JobID                 string
	InvestigationID       *string
	Status                string
	Reason                *string
	EnqueuedAt            time.Time
	ClaimedAt             *time.Time
	CompletedAt           *time.Time
	ReservedModelAttempts int
	ConsumedModelAttempts *int
}

// VerificationRecord is the persisted verification source record supplied to BuildReport.
type VerificationRecord struct {
	VerificationID       string
	ActionID             string
	Status               string
	StartedAt            time.Time
	MeasurementStartsAt  time.Time
	CompletedAt          *time.Time
	TotalObservations    int
	ConsecutiveHealthy   int
	ConsecutiveUnhealthy int
	OutcomeReason        *string
}

// RecoveryRecord is the persisted recovery action source record supplied to BuildReport.
type RecoveryRecord struct {
	ActionID                   string
	OpeningEventID             string
	InvestigationID            string
	PolicyDecisionID           string
	AuthorizationOutcome       string
	ActionType                 string
	TargetComponent            string
	Status                     string
	AuthorizedAt               time.Time
	ExecutionStartedAt         *time.Time
	ExecutionCompletedAt       *time.Time
	ExecutionOutcome           *string
	RecoveryVerificationStatus string
	Verification               *VerificationRecord
}

// BuildInput holds all persisted records fetched inside a single repeatable-read snapshot.
type BuildInput struct {
	GeneratedAt             time.Time
	Incident                IncidentSection
	OpeningEventID          string
	RuleID                  string
	FirstObservedAt         *time.Time
	ConfirmedAt             time.Time
	ClearedAt               *time.Time
	ClearingEventID         *string
	Investigations          []InvestigationRecord
	DispatchJobs            []DispatchRecord
	Recoveries              []RecoveryRecord
	InvestigationsTruncated bool
	DispatchJobsTruncated   bool
	RecoveriesTruncated     bool
}
