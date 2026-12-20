package coordinator

import (
	"context"
	"errors"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

const (
	// DefaultMaxRetries bounds retries on transient uniqueness/version races during correlation.
	DefaultMaxRetries = 3
)

// Outcome classifies the deterministic coordination result for one processed anomaly event.
type Outcome string

const (
	OutcomeCreated          Outcome = "created"
	OutcomeAttached         Outcome = "attached"
	OutcomeCleared          Outcome = "cleared"
	OutcomeReplayed         Outcome = "replayed"
	OutcomeBlockedEscalated Outcome = "blocked_escalated"
	OutcomeRejected         Outcome = "rejected"
)

// Result describes the outcome of coordinating one versioned anomaly event.
type Result struct {
	Outcome    Outcome            `json:"outcome"`
	EventID    string             `json:"event_id"`
	IncidentID string             `json:"incident_id,omitempty"`
	Service    string             `json:"service,omitempty"`
	RuleID     detection.RuleID   `json:"rule_id,omitempty"`
	Incident   *incident.Incident `json:"incident,omitempty"`
	Replayed   bool               `json:"replayed"`
	Reason     string             `json:"reason,omitempty"`
}

// Repository defines the minimal storage operations required by Coordinator.
// Kept intentionally narrow so deterministic unit tests use simple fakes without SQL.
type Repository interface {
	CreateIncident(ctx context.Context, incidentID string, trigger incident.AnomalyEvent) (incident.Incident, bool, error)
	GetIncident(ctx context.Context, incidentID string) (incident.Incident, error)
	FindUnresolvedByService(ctx context.Context, service string) (incident.Incident, error)
	LookupAnomalyEvent(ctx context.Context, eventID string) (postgres.EventLookup, bool, error)
	AttachAnomaly(ctx context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error)
	ClearAnomaly(ctx context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error)
}

// Config configures a Coordinator.
type Config struct {
	MaxRetries          int
	IncidentIDGenerator func() (string, error)
}

var (
	// ErrRejected indicates permanent rejection (invalid contract, orphan/stale clear, payload conflict, or duplicate active episode).
	ErrRejected = errors.New("anomaly event rejected")
	// ErrEscalatedBlocked indicates the service has an unresolved ESCALATED incident blocking automated mutation.
	ErrEscalatedBlocked = errors.New("blocked by unresolved ESCALATED incident")
)
