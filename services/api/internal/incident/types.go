package incident

import (
	"errors"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
)

const (
	// SchemaVersionV1 identifies the v1.0 anomaly event and incident contracts.
	SchemaVersionV1 = "1.0"

	maxServiceLen  = 128
	maxReasonLen   = 128
	maxMessageLen  = 512
	maxEscalateLen = 512
)

// Status represents a deterministic incident lifecycle state.
type Status string

const (
	StatusOpen            Status = "OPEN"
	StatusInvestigating   Status = "INVESTIGATING"
	StatusRecoveryPending Status = "RECOVERY_PENDING"
	StatusRecovering      Status = "RECOVERING"
	StatusVerifying       Status = "VERIFYING"
	StatusResolved        Status = "RESOLVED"
	// StatusEscalated halts automation for human intervention.
	// It does NOT imply that the incident has been resolved.
	StatusEscalated Status = "ESCALATED"
)

// IsTerminal reports whether automation cannot transition further out of this status.
// Note: ESCALATED is terminal for automated control-plane transitions, NOT proof of resolution.
func (s Status) IsTerminal() bool {
	return s == StatusResolved || s == StatusEscalated
}

// AnomalyEvent is the versioned v1.0 representation of detection.TransitionEvent.
type AnomalyEvent struct {
	SchemaVersion    string              `json:"schema_version"`
	EventID          string              `json:"event_id"`
	Type             detection.EventType `json:"type"`
	Service          string              `json:"service"`
	RuleID           detection.RuleID    `json:"rule_id"`
	FirstObservedAt  time.Time           `json:"first_observed_at"`
	ConfirmedAt      time.Time           `json:"confirmed_at"`
	Observed         *float64            `json:"observed,omitempty"`
	Threshold        float64             `json:"threshold"`
	Unit             string              `json:"unit"`
	ConsecutiveCount int                 `json:"consecutive_count"`
	Reason           string              `json:"reason"`
	Message          string              `json:"message,omitempty"`
}

// Incident is the versioned v1.0 domain model for an incident lifecycle.
// Root cause and confidence fields are intentionally excluded until investigation contracts exist.
type Incident struct {
	SchemaVersion    string     `json:"schema_version"`
	IncidentID       string     `json:"incident_id"`
	Service          string     `json:"service"`
	Status           Status     `json:"status"`
	OpenedAt         time.Time  `json:"opened_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	ResolvedAt       *time.Time `json:"resolved_at,omitempty"`
	EscalatedAt      *time.Time `json:"escalated_at,omitempty"`
	EscalationReason string     `json:"escalation_reason,omitempty"`
	TriggerEventIDs  []string   `json:"trigger_event_ids"`
	Version          int        `json:"version"`
}

// TransitionRecord captures an immutable audit entry for one legal lifecycle transition.
type TransitionRecord struct {
	IncidentID string    `json:"incident_id"`
	FromStatus Status    `json:"from_status"`
	ToStatus   Status    `json:"to_status"`
	OccurredAt time.Time `json:"occurred_at"`
	Reason     string    `json:"reason,omitempty"`
	Version    int       `json:"version"`
}

var (
	// ErrInvalidContract indicates a payload failed schema or domain validation.
	ErrInvalidContract = errors.New("invalid contract")
	// ErrInvalidTimestamp indicates a zero, non-monotonic, or invalid timestamp.
	ErrInvalidTimestamp = errors.New("invalid timestamp")
	// ErrUnknownStatus indicates an unrecognized incident lifecycle status.
	ErrUnknownStatus = errors.New("unknown incident status")
	// ErrInvalidTransition indicates a transition is not allowed by the state machine.
	ErrInvalidTransition = errors.New("invalid incident transition")
	// ErrAlreadyTerminal indicates an automated transition was attempted from RESOLVED or ESCALATED.
	ErrAlreadyTerminal = errors.New("incident is already in a terminal state for automation")
	// ErrEscalationReasonRequired indicates transitioning to ESCALATED omitted a non-empty reason.
	ErrEscalationReasonRequired = errors.New("escalation reason is required")
)
