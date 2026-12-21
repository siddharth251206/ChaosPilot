package investigation

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	// SchemaVersionV1 identifies the v1.0 durable investigation record contract.
	SchemaVersionV1 = "1.0"

	maxPromptVersionLen = 64
	maxProviderNameLen  = 64
	maxModelNameLen     = 128
	maxAuthReasonLen    = 256
	maxFailureReasonLen = 64
	maxErrorDetailLen   = 1024
)

// Status represents a deterministic durable investigation execution state.
// Distinct from incident.Status so investigation retries/failures never corrupt incident lifecycle.
type Status string

const (
	StatusQueued               Status = "QUEUED"
	StatusRunning              Status = "RUNNING"
	StatusCompleted            Status = "COMPLETED"
	StatusInsufficientEvidence Status = "INSUFFICIENT_EVIDENCE"
	StatusFailed               Status = "FAILED"
	StatusTimedOut             Status = "TIMED_OUT"
	// StatusUncertain indicates an interrupted or ambiguous execution (e.g., expired lease
	// or Go-to-Python transport timeout) where the remote LLM may already have been called.
	StatusUncertain Status = "UNCERTAIN"
)

// IsKnownStatus reports whether s is a valid v1.0 investigation status.
func IsKnownStatus(s Status) bool {
	switch s {
	case StatusQueued, StatusRunning, StatusCompleted, StatusInsufficientEvidence,
		StatusFailed, StatusTimedOut, StatusUncertain:
		return true
	default:
		return false
	}
}

// IsActive reports whether s occupies the episode's single-flight execution slot.
func (s Status) IsActive() bool {
	return s == StatusQueued || s == StatusRunning
}

// IsTerminal reports whether s is immutable for state transitions (fresh runs require a new revision).
func (s Status) IsTerminal() bool {
	return IsKnownStatus(s) && !s.IsActive()
}

// RequiresAuthorizationForRerun reports whether a new paid execution following s
// requires explicit operator authorization.
func (s Status) RequiresAuthorizationForRerun() bool {
	return s == StatusFailed || s == StatusTimedOut || s == StatusUncertain
}

// ExecutionConfig captures the bounded configuration inputs hashed into ExecutionConfigDigest.
type ExecutionConfig struct {
	MaxModelAttempts     int     `json:"max_model_attempts"`
	MaxValidationRetries int     `json:"max_validation_retries"`
	MaxOutputTokens      int     `json:"max_output_tokens"`
	Temperature          float64 `json:"temperature"`
	OverallTimeoutSec    float64 `json:"overall_timeout_seconds"`
	MaxSamplesPerSeries  int     `json:"max_samples_per_series"`
}

// ScopeInput identifies the logical investigation scope (distinct from individual execution attempts).
type ScopeInput struct {
	SchemaVersion         string
	IncidentID            string
	OpeningEventID        string
	EvidenceContentDigest string
	PromptVersion         string
	ProviderName          string
	ConfiguredModel       string
	ExecutionConfigDigest string
}

// Telemetry holds honest, nullable execution metrics and provider-reported usage counts.
// Nil means unknown/unreported and MUST NOT be coerced to zero.
type Telemetry struct {
	EvidenceFetches         *int     `json:"evidence_fetches,omitempty"`
	ModelRequestsInitiated  *int     `json:"model_requests_initiated,omitempty"`
	ModelResponsesCompleted *int     `json:"model_responses_completed,omitempty"`
	ValidationRetries       *int     `json:"validation_retries,omitempty"`
	PromptTokens            *int     `json:"prompt_tokens,omitempty"`
	OutputTokens            *int     `json:"output_tokens,omitempty"`
	ThoughtTokens           *int     `json:"thought_tokens,omitempty"`
	CachedTokens            *int     `json:"cached_tokens,omitempty"`
	TotalTokens             *int     `json:"total_tokens,omitempty"`
	DurationMS              *float64 `json:"duration_ms,omitempty"`
}

// Record represents one immutable-history revision of an episode-scoped investigation.
// Execution ownership fields (OwnerToken, LeaseExpiresAt) are control-plane fencing metadata.
type Record struct {
	SchemaVersion           string          `json:"schema_version"`
	InvestigationID         string          `json:"investigation_id"`
	IncidentID              string          `json:"incident_id"`
	OpeningEventID          string          `json:"opening_event_id"`
	LogicalScopeKey         string          `json:"logical_scope_key"`
	Revision                int             `json:"revision"`
	PreviousInvestigationID string          `json:"previous_investigation_id,omitempty"`
	AttemptNumber           int             `json:"attempt_number"`
	AuthorizationReason     string          `json:"authorization_reason,omitempty"`
	Status                  Status          `json:"status"`
	SnapshotID              string          `json:"snapshot_id"`
	EvidenceContentDigest   string          `json:"evidence_content_digest"`
	FrozenContextDigest     string          `json:"frozen_context_digest"`
	PreparationCompletedAt  time.Time       `json:"preparation_completed_at"`
	PromptVersion           string          `json:"prompt_version"`
	ProviderName            string          `json:"provider_name"`
	ConfiguredModel         string          `json:"configured_model"`
	ExecutionConfigDigest   string          `json:"execution_config_digest"`
	ModelVersion            string          `json:"model_version,omitempty"`
	FinishReason            string          `json:"finish_reason,omitempty"`
	OwnerToken              string          `json:"-"`
	LeaseExpiresAt          *time.Time      `json:"-"`
	Telemetry               Telemetry       `json:"telemetry"`
	FailureReason           string          `json:"failure_reason,omitempty"`
	ErrorDetail             string          `json:"error_detail,omitempty"`
	ProposalPayload         json.RawMessage `json:"proposal_payload,omitempty"`
	UncertaintyNotes        []string        `json:"uncertainty_notes"`
	RequestedAt             time.Time       `json:"requested_at"`
	StartedAt               *time.Time      `json:"started_at,omitempty"`
	CompletedAt             *time.Time      `json:"completed_at,omitempty"`
	UpdatedAt               time.Time       `json:"updated_at"`
	Version                 int             `json:"version"`
}

var (
	// ErrInvalid indicates a contract, digest, timestamp, or telemetry validation error.
	ErrInvalid = errors.New("invalid investigation record")
	// ErrInvalidTransition indicates a forbidden investigation status transition.
	ErrInvalidTransition = errors.New("invalid investigation transition")
	// ErrAlreadyTerminal indicates an attempted transition out of a terminal status.
	ErrAlreadyTerminal = errors.New("investigation is already terminal")
	// ErrAuthorizationRequired indicates a new execution after FAILED/TIMED_OUT/UNCERTAIN lacks explicit authorization.
	ErrAuthorizationRequired = errors.New("explicit operator authorization required for retry")
	// ErrStaleOwner indicates a fencing token mismatch on a RUNNING execution.
	ErrStaleOwner = errors.New("stale execution owner token")
	// ErrLeaseExpired indicates a RUNNING execution's lease has already expired prior to finalization.
	ErrLeaseExpired = errors.New("execution lease expired")
)
