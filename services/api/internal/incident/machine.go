package incident

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
)

var incidentIDPattern = regexp.MustCompile(`^inc-[0-9a-zA-Z_-]{8,128}$`)

// allowedTransitions defines the complete deterministic lifecycle graph.
// Direct OPEN -> RESOLVED is forbidden; resolution requires VERIFYING after recovery.
// ESCALATED halts automation and does not imply resolution.
var allowedTransitions = map[Status][]Status{
	StatusOpen:            {StatusInvestigating, StatusEscalated},
	StatusInvestigating:   {StatusRecoveryPending, StatusEscalated},
	StatusRecoveryPending: {StatusRecovering, StatusEscalated},
	StatusRecovering:      {StatusVerifying, StatusEscalated},
	StatusVerifying:       {StatusResolved, StatusEscalated},
	StatusResolved:        {},
	StatusEscalated:       {},
}

// IsKnownStatus reports whether s is a defined incident lifecycle status.
func IsKnownStatus(s Status) bool {
	_, ok := allowedTransitions[s]
	return ok
}

// AllowedTransitions returns a copy of the legal next states from s.
func AllowedTransitions(s Status) []Status {
	return slices.Clone(allowedTransitions[s])
}

// CanTransition reports whether from -> to is permitted by the lifecycle state machine.
func CanTransition(from, to Status) bool {
	return slices.Contains(allowedTransitions[from], to)
}

// Clone returns a deep copy of inc so callers cannot alias slices or timestamp pointers.
func (inc Incident) Clone() Incident {
	out := inc
	out.TriggerEventIDs = slices.Clone(inc.TriggerEventIDs)
	if inc.ResolvedAt != nil {
		t := inc.ResolvedAt.UTC()
		out.ResolvedAt = &t
	}
	if inc.EscalatedAt != nil {
		t := inc.EscalatedAt.UTC()
		out.EscalatedAt = &t
	}
	return out
}

// NewIncident constructs a validated OPEN incident from a confirmed anomaly_opened event.
// An anomaly_cleared event cannot open an incident.
func NewIncident(incidentID string, trigger AnomalyEvent, openedAt time.Time) (Incident, error) {
	if !incidentIDPattern.MatchString(incidentID) {
		return Incident{}, fmt.Errorf("%w: invalid incident_id %q", ErrInvalidContract, incidentID)
	}
	if err := trigger.Validate(); err != nil {
		return Incident{}, fmt.Errorf("invalid trigger event: %w", err)
	}
	if trigger.Type != detection.EventAnomalyOpened {
		return Incident{}, fmt.Errorf("%w: only %q can open an incident, got %q", ErrInvalidContract, detection.EventAnomalyOpened, trigger.Type)
	}
	if openedAt.IsZero() {
		return Incident{}, fmt.Errorf("%w: opened_at must not be zero", ErrInvalidTimestamp)
	}
	openedUTC := openedAt.UTC()
	inc := Incident{
		SchemaVersion:   SchemaVersionV1,
		IncidentID:      incidentID,
		Service:         trigger.Service,
		Status:          StatusOpen,
		OpenedAt:        openedUTC,
		UpdatedAt:       openedUTC,
		TriggerEventIDs: []string{trigger.EventID},
		Version:         1,
	}
	if err := inc.Validate(); err != nil {
		return Incident{}, err
	}
	return inc, nil
}

// Transition validates and applies a legal lifecycle transition, returning a new Incident
// and an immutable TransitionRecord. The input inc is never mutated, even on success or error.
func Transition(inc Incident, to Status, at time.Time, reason string) (Incident, TransitionRecord, error) {
	if err := inc.Validate(); err != nil {
		return Incident{}, TransitionRecord{}, err
	}
	if !IsKnownStatus(to) {
		return Incident{}, TransitionRecord{}, fmt.Errorf("%w: %q", ErrUnknownStatus, to)
	}
	if inc.Status.IsTerminal() {
		return Incident{}, TransitionRecord{}, fmt.Errorf("%w: cannot transition %s -> %s", ErrAlreadyTerminal, inc.Status, to)
	}
	if !CanTransition(inc.Status, to) {
		return Incident{}, TransitionRecord{}, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, inc.Status, to)
	}
	if at.IsZero() {
		return Incident{}, TransitionRecord{}, fmt.Errorf("%w: transition timestamp must not be zero", ErrInvalidTimestamp)
	}
	atUTC := at.UTC()
	if atUTC.Before(inc.UpdatedAt.UTC()) {
		return Incident{}, TransitionRecord{}, fmt.Errorf("%w: transition time %s precedes updated_at %s",
			ErrInvalidTimestamp, atUTC.Format(time.RFC3339Nano), inc.UpdatedAt.UTC().Format(time.RFC3339Nano))
	}

	trimmedReason := strings.TrimSpace(reason)
	if len(trimmedReason) > maxEscalateLen {
		return Incident{}, TransitionRecord{}, fmt.Errorf("%w: reason length %d exceeds max %d", ErrInvalidContract, len(trimmedReason), maxEscalateLen)
	}
	if to == StatusEscalated && trimmedReason == "" {
		return Incident{}, TransitionRecord{}, ErrEscalationReasonRequired
	}

	next := inc.Clone()
	next.Status = to
	next.UpdatedAt = atUTC
	next.Version = inc.Version + 1
	switch to {
	case StatusResolved:
		t := atUTC
		next.ResolvedAt = &t
	case StatusEscalated:
		t := atUTC
		next.EscalatedAt = &t
		next.EscalationReason = trimmedReason
	}

	if err := next.Validate(); err != nil {
		return Incident{}, TransitionRecord{}, err
	}
	rec := TransitionRecord{
		IncidentID: next.IncidentID,
		FromStatus: inc.Status,
		ToStatus:   to,
		OccurredAt: atUTC,
		Reason:     trimmedReason,
		Version:    next.Version,
	}
	return next, rec, nil
}

// Validate enforces all v1.0 schema and lifecycle consistency invariants on inc.
func (inc Incident) Validate() error {
	if inc.SchemaVersion != SchemaVersionV1 {
		return fmt.Errorf("%w: unsupported schema_version %q", ErrInvalidContract, inc.SchemaVersion)
	}
	if !incidentIDPattern.MatchString(inc.IncidentID) {
		return fmt.Errorf("%w: invalid incident_id %q", ErrInvalidContract, inc.IncidentID)
	}
	if !isBoundedTrimmed(inc.Service, maxServiceLen) {
		return fmt.Errorf("%w: invalid service %q", ErrInvalidContract, inc.Service)
	}
	if !IsKnownStatus(inc.Status) {
		return fmt.Errorf("%w: %q", ErrUnknownStatus, inc.Status)
	}
	if inc.OpenedAt.IsZero() || inc.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: opened_at and updated_at must not be zero", ErrInvalidTimestamp)
	}
	if inc.UpdatedAt.UTC().Before(inc.OpenedAt.UTC()) {
		return fmt.Errorf("%w: updated_at precedes opened_at", ErrInvalidTimestamp)
	}
	if inc.Version < 1 {
		return fmt.Errorf("%w: version must be >= 1, got %d", ErrInvalidContract, inc.Version)
	}
	if len(inc.TriggerEventIDs) == 0 {
		return fmt.Errorf("%w: trigger_event_ids must not be empty", ErrInvalidContract)
	}
	seen := make(map[string]bool, len(inc.TriggerEventIDs))
	for _, eid := range inc.TriggerEventIDs {
		if !eventIDPattern.MatchString(eid) {
			return fmt.Errorf("%w: invalid trigger event_id %q", ErrInvalidContract, eid)
		}
		if seen[eid] {
			return fmt.Errorf("%w: duplicate trigger event_id %q", ErrInvalidContract, eid)
		}
		seen[eid] = true
	}

	switch inc.Status {
	case StatusResolved:
		if inc.ResolvedAt == nil || inc.ResolvedAt.IsZero() {
			return fmt.Errorf("%w: resolved_at is required when status is RESOLVED", ErrInvalidContract)
		}
		if inc.ResolvedAt.UTC().Before(inc.OpenedAt.UTC()) {
			return fmt.Errorf("%w: resolved_at precedes opened_at", ErrInvalidTimestamp)
		}
		if inc.ResolvedAt.UTC().After(inc.UpdatedAt.UTC()) {
			return fmt.Errorf("%w: resolved_at exceeds updated_at", ErrInvalidTimestamp)
		}
		if inc.EscalatedAt != nil || inc.EscalationReason != "" {
			return fmt.Errorf("%w: escalation fields must be empty when status is RESOLVED", ErrInvalidContract)
		}
	case StatusEscalated:
		if inc.EscalatedAt == nil || inc.EscalatedAt.IsZero() {
			return fmt.Errorf("%w: escalated_at is required when status is ESCALATED", ErrInvalidContract)
		}
		if inc.EscalatedAt.UTC().Before(inc.OpenedAt.UTC()) {
			return fmt.Errorf("%w: escalated_at precedes opened_at", ErrInvalidTimestamp)
		}
		if inc.EscalatedAt.UTC().After(inc.UpdatedAt.UTC()) {
			return fmt.Errorf("%w: escalated_at exceeds updated_at", ErrInvalidTimestamp)
		}
		if !isBoundedTrimmed(inc.EscalationReason, maxEscalateLen) {
			return fmt.Errorf("%w: valid escalation_reason is required when status is ESCALATED", ErrInvalidContract)
		}
		if inc.ResolvedAt != nil {
			return fmt.Errorf("%w: resolved_at must be empty when status is ESCALATED", ErrInvalidContract)
		}
	default:
		if inc.ResolvedAt != nil || inc.EscalatedAt != nil || inc.EscalationReason != "" {
			return fmt.Errorf("%w: terminal fields must be empty when status is %s", ErrInvalidContract, inc.Status)
		}
	}
	return nil
}

// DecodeIncident strictly decodes and validates one JSON-encoded Incident.
func DecodeIncident(data []byte) (Incident, error) {
	var inc Incident
	if err := decodeStrictJSON(data, &inc); err != nil {
		return Incident{}, err
	}
	inc.OpenedAt = inc.OpenedAt.UTC()
	inc.UpdatedAt = inc.UpdatedAt.UTC()
	if inc.ResolvedAt != nil {
		t := inc.ResolvedAt.UTC()
		inc.ResolvedAt = &t
	}
	if inc.EscalatedAt != nil {
		t := inc.EscalatedAt.UTC()
		inc.EscalatedAt = &t
	}
	if err := inc.Validate(); err != nil {
		return Incident{}, err
	}
	return inc, nil
}
