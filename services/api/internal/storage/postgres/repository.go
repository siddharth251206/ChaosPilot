package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
)

// AuditEvent represents one persisted row from incident_events.
type AuditEvent struct {
	EventID              string          `json:"event_id"`
	IncidentID           string          `json:"incident_id"`
	EventType            string          `json:"event_type"`
	SourceAnomalyEventID *string         `json:"source_anomaly_event_id,omitempty"`
	RecordedAt           time.Time       `json:"recorded_at"`
	Payload              json.RawMessage `json:"payload"`
}

// EventLookup captures the persisted association and original payload of a previously processed anomaly event.
type EventLookup struct {
	IncidentID           string          `json:"incident_id"`
	EventID              string          `json:"event_id"`
	EventType            string          `json:"event_type"`
	SourceAnomalyEventID string          `json:"source_anomaly_event_id"`
	Payload              json.RawMessage `json:"payload"`
}

// ActiveEpisode represents one persisted uncleared anomaly episode on an unresolved incident
// (including ESCALATED), used for future startup reconciliation.
type ActiveEpisode struct {
	IncidentID     string           `json:"incident_id"`
	Service        string           `json:"service"`
	Status         incident.Status  `json:"status"`
	RuleID         detection.RuleID `json:"rule_id"`
	OpeningEventID string           `json:"opening_event_id"`
	OpenedAt       time.Time        `json:"opened_at"`
}

// IncidentRepository defines the narrow transactional persistence contract for ChaosPilot incidents.
// Anomaly correlation policy and monitoring loop wiring are intentionally outside this interface.
type IncidentRepository interface {
	CreateIncident(ctx context.Context, incidentID string, trigger incident.AnomalyEvent) (incident.Incident, bool, error)
	GetIncident(ctx context.Context, incidentID string) (incident.Incident, error)
	FindUnresolvedByService(ctx context.Context, service string) (incident.Incident, error)
	LookupAnomalyEvent(ctx context.Context, eventID string) (EventLookup, bool, error)
	ListActiveEpisodes(ctx context.Context) ([]ActiveEpisode, error)
	AttachAnomaly(ctx context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error)
	ClearAnomaly(ctx context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error)
	TransitionIncident(ctx context.Context, incidentID string, expectedVersion int, to incident.Status, at time.Time, reason string) (incident.Incident, incident.TransitionRecord, error)
	GetAuditHistory(ctx context.Context, incidentID string) ([]AuditEvent, error)
}

// Repository implements IncidentRepository backed by PostgreSQL via pgxpool.
type Repository struct {
	db          *DB
	dispatchCfg AutoDispatchEnqueueConfig
}

// NewRepository constructs a Repository using an initialized DB pool.
func NewRepository(db *DB) (*Repository, error) {
	if db == nil || db.pool == nil {
		return nil, fmt.Errorf("%w: postgres DB must not be nil", ErrInvalidInput)
	}
	return &Repository{db: db}, nil
}

// CreateIncident atomically creates an OPEN incident, its opening anomaly episode, and its audit event.
// Replaying an identical opening event returns the original incident with replayed=true and no version bump.
// Replaying the same event_id with a conflicting payload returns ErrEventPayloadConflict.
func (r *Repository) CreateIncident(ctx context.Context, incidentID string, trigger incident.AnomalyEvent) (incident.Incident, bool, error) {
	inc, err := incident.NewIncident(incidentID, trigger, trigger.ConfirmedAt)
	if err != nil {
		return incident.Incident{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	payload, err := json.Marshal(trigger)
	if err != nil {
		return incident.Incident{}, false, fmt.Errorf("%w: marshal trigger event", ErrInvalidInput)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	// Fast-path replay check before starting a write transaction.
	if existingInc, found, err := r.lookupEventReplay(opCtx, trigger); err != nil {
		return incident.Incident{}, false, err
	} else if found {
		return existingInc, true, nil
	}

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return incident.Incident{}, false, classifyError("begin create incident", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	_, err = tx.Exec(opCtx, `
		INSERT INTO incidents (
			incident_id, schema_version, service, status, opened_at, updated_at, version
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, inc.IncidentID, inc.SchemaVersion, inc.Service, string(inc.Status), inc.OpenedAt.UTC(), inc.UpdatedAt.UTC(), inc.Version)
	if err != nil {
		// Concurrent replay race can hit incidents_one_unresolved_per_service_idx or incidents_pkey first.
		if pgConstraintName(err) != "" {
			_ = tx.Rollback(opCtx)
			if existingInc, found, replayErr := r.lookupEventReplay(opCtx, trigger); replayErr != nil {
				return incident.Incident{}, false, replayErr
			} else if found {
				return existingInc, true, nil
			}
		}
		return incident.Incident{}, false, classifyError("insert incident", err)
	}

	_, err = tx.Exec(opCtx, `
		INSERT INTO incident_anomalies (
			incident_id, rule_id, opening_event_id, opened_at
		) VALUES ($1, $2, $3, $4)
	`, inc.IncidentID, string(trigger.RuleID), trigger.EventID, trigger.ConfirmedAt.UTC())
	if err != nil {
		// Concurrent identical replay race: rollback and verify committed row payload.
		if isEventUniqueViolation(err) {
			_ = tx.Rollback(opCtx)
			if existingInc, found, replayErr := r.lookupEventReplay(opCtx, trigger); replayErr != nil {
				return incident.Incident{}, false, replayErr
			} else if found {
				return existingInc, true, nil
			}
		}
		return incident.Incident{}, false, classifyError("insert opening anomaly", err)
	}

	_, err = tx.Exec(opCtx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, $3, $4, $5, $6)
	`, trigger.EventID, inc.IncidentID, string(trigger.Type), trigger.EventID, trigger.ConfirmedAt.UTC(), payload)
	if err != nil {
		if isEventUniqueViolation(err) {
			_ = tx.Rollback(opCtx)
			if existingInc, found, replayErr := r.lookupEventReplay(opCtx, trigger); replayErr != nil {
				return incident.Incident{}, false, replayErr
			} else if found {
				return existingInc, true, nil
			}
		}
		return incident.Incident{}, false, classifyError("insert opening audit event", err)
	}

	if err := r.enqueueDispatchJobTx(opCtx, tx, inc.IncidentID, trigger); err != nil {
		return incident.Incident{}, false, err
	}

	if err := tx.Commit(opCtx); err != nil {
		return incident.Incident{}, false, classifyError("commit create incident", err)
	}
	return inc, false, nil
}

// GetIncident retrieves one incident and reconstructs TriggerEventIDs from persisted opening anomalies.
func (r *Repository) GetIncident(ctx context.Context, incidentID string) (incident.Incident, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	return r.loadIncident(opCtx, r.db.pool, incidentID, false)
}

// FindUnresolvedByService retrieves the single unresolved incident (status <> RESOLVED, including ESCALATED) for service.
func (r *Repository) FindUnresolvedByService(ctx context.Context, service string) (incident.Incident, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	var incID string
	err := r.db.pool.QueryRow(opCtx, `
		SELECT incident_id FROM incidents WHERE service = $1 AND status <> 'RESOLVED'
	`, service).Scan(&incID)
	if err != nil {
		return incident.Incident{}, classifyError("find unresolved incident", err)
	}
	return r.loadIncident(opCtx, r.db.pool, incID, false)
}

// AttachAnomaly atomically attaches an anomaly_opened episode to an existing unresolved incident.
// Increments version and advances updated_at monotonically (GREATEST). Does not run correlation policy.
func (r *Repository) AttachAnomaly(ctx context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error) {
	if err := ev.Validate(); err != nil {
		return incident.Incident{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if ev.Type != detection.EventAnomalyOpened {
		return incident.Incident{}, false, fmt.Errorf("%w: AttachAnomaly requires anomaly_opened, got %q", ErrInvalidInput, ev.Type)
	}
	if expectedVersion < 1 {
		return incident.Incident{}, false, fmt.Errorf("%w: expectedVersion must be >= 1, got %d", ErrInvalidInput, expectedVersion)
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return incident.Incident{}, false, fmt.Errorf("%w: marshal anomaly event", ErrInvalidInput)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	// Replay check first: identical event already attached to THIS incident returns cleanly without version bump.
	if existingInc, found, err := r.lookupEventReplayForIncident(opCtx, incidentID, ev); err != nil {
		return incident.Incident{}, false, err
	} else if found {
		return existingInc, true, nil
	}

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return incident.Incident{}, false, classifyError("begin attach anomaly", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	curr, err := r.loadIncident(opCtx, tx, incidentID, true)
	if err != nil {
		return incident.Incident{}, false, err
	}
	if curr.Service != ev.Service {
		return incident.Incident{}, false, fmt.Errorf("%w: event service %q does not match incident service %q", ErrInvalidInput, ev.Service, curr.Service)
	}
	if curr.Status.IsTerminal() {
		return incident.Incident{}, false, fmt.Errorf("%w: cannot attach anomaly to %s incident", ErrConflict, curr.Status)
	}
	if curr.Version != expectedVersion {
		_ = tx.Rollback(opCtx)
		if existingInc, found, replayErr := r.lookupEventReplayForIncident(opCtx, incidentID, ev); replayErr != nil {
			return incident.Incident{}, false, replayErr
		} else if found {
			return existingInc, true, nil
		}
		return incident.Incident{}, false, fmt.Errorf("%w: expected %d, actual %d", ErrStaleVersion, expectedVersion, curr.Version)
	}

	_, err = tx.Exec(opCtx, `
		INSERT INTO incident_anomalies (
			incident_id, rule_id, opening_event_id, opened_at
		) VALUES ($1, $2, $3, $4)
	`, incidentID, string(ev.RuleID), ev.EventID, ev.ConfirmedAt.UTC())
	if err != nil {
		if isEventUniqueViolation(err) {
			_ = tx.Rollback(opCtx)
			if existingInc, found, replayErr := r.lookupEventReplayForIncident(opCtx, incidentID, ev); replayErr != nil {
				return incident.Incident{}, false, replayErr
			} else if found {
				return existingInc, true, nil
			}
		}
		return incident.Incident{}, false, classifyError("insert attached anomaly", err)
	}

	_, err = tx.Exec(opCtx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, $3, $4, $5, $6)
	`, ev.EventID, incidentID, string(ev.Type), ev.EventID, ev.ConfirmedAt.UTC(), payload)
	if err != nil {
		if isEventUniqueViolation(err) {
			_ = tx.Rollback(opCtx)
			if existingInc, found, replayErr := r.lookupEventReplayForIncident(opCtx, incidentID, ev); replayErr != nil {
				return incident.Incident{}, false, replayErr
			} else if found {
				return existingInc, true, nil
			}
		}
		return incident.Incident{}, false, classifyError("insert attach audit event", err)
	}

	tag, err := tx.Exec(opCtx, `
		UPDATE incidents
		   SET version = version + 1,
		       updated_at = GREATEST(updated_at, $1)
		 WHERE incident_id = $2 AND version = $3
	`, ev.ConfirmedAt.UTC(), incidentID, expectedVersion)
	if err != nil {
		return incident.Incident{}, false, classifyError("update incident on attach", err)
	}
	if tag.RowsAffected() != 1 {
		return incident.Incident{}, false, ErrStaleVersion
	}

	if err := r.enqueueDispatchJobTx(opCtx, tx, incidentID, ev); err != nil {
		return incident.Incident{}, false, err
	}

	updated, err := r.loadIncident(opCtx, tx, incidentID, false)
	if err != nil {
		return incident.Incident{}, false, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return incident.Incident{}, false, classifyError("commit attach anomaly", err)
	}
	return updated, false, nil
}

// ClearAnomaly atomically clears the active episode matching (incidentID, ev.RuleID) and records the audit event.
// It increments version and advances updated_at monotonically, and NEVER transitions the incident to RESOLVED.
func (r *Repository) ClearAnomaly(ctx context.Context, incidentID string, expectedVersion int, ev incident.AnomalyEvent) (incident.Incident, bool, error) {
	if err := ev.Validate(); err != nil {
		return incident.Incident{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if ev.Type != detection.EventAnomalyCleared {
		return incident.Incident{}, false, fmt.Errorf("%w: ClearAnomaly requires anomaly_cleared, got %q", ErrInvalidInput, ev.Type)
	}
	if expectedVersion < 1 {
		return incident.Incident{}, false, fmt.Errorf("%w: expectedVersion must be >= 1, got %d", ErrInvalidInput, expectedVersion)
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return incident.Incident{}, false, fmt.Errorf("%w: marshal anomaly event", ErrInvalidInput)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	if existingInc, found, err := r.lookupEventReplayForIncident(opCtx, incidentID, ev); err != nil {
		return incident.Incident{}, false, err
	} else if found {
		return existingInc, true, nil
	}

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return incident.Incident{}, false, classifyError("begin clear anomaly", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	curr, err := r.loadIncident(opCtx, tx, incidentID, true)
	if err != nil {
		return incident.Incident{}, false, err
	}
	if curr.Service != ev.Service {
		return incident.Incident{}, false, fmt.Errorf("%w: event service %q does not match incident service %q", ErrInvalidInput, ev.Service, curr.Service)
	}
	if curr.Status.IsTerminal() {
		return incident.Incident{}, false, fmt.Errorf("%w: cannot clear anomaly on %s incident", ErrConflict, curr.Status)
	}
	if curr.Version != expectedVersion {
		_ = tx.Rollback(opCtx)
		if existingInc, found, replayErr := r.lookupEventReplayForIncident(opCtx, incidentID, ev); replayErr != nil {
			return incident.Incident{}, false, replayErr
		} else if found {
			return existingInc, true, nil
		}
		return incident.Incident{}, false, fmt.Errorf("%w: expected %d, actual %d", ErrStaleVersion, expectedVersion, curr.Version)
	}

	var rowID int64
	var openedAt time.Time
	err = tx.QueryRow(opCtx, `
		SELECT id, opened_at
		  FROM incident_anomalies
		 WHERE incident_id = $1 AND rule_id = $2 AND cleared_at IS NULL
		 FOR UPDATE
	`, incidentID, string(ev.RuleID)).Scan(&rowID, &openedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return incident.Incident{}, false, fmt.Errorf("%w: no active episode for rule %q on incident %q", ErrNotFound, ev.RuleID, incidentID)
		}
		return incident.Incident{}, false, classifyError("lock active anomaly episode", err)
	}
	if ev.ConfirmedAt.UTC().Before(openedAt.UTC()) {
		return incident.Incident{}, false, fmt.Errorf("%w: clearing timestamp precedes episode opened_at", ErrInvalidInput)
	}

	_, err = tx.Exec(opCtx, `
		UPDATE incident_anomalies
		   SET clearing_event_id = $1,
		       cleared_at = $2
		 WHERE id = $3 AND cleared_at IS NULL
	`, ev.EventID, ev.ConfirmedAt.UTC(), rowID)
	if err != nil {
		if isEventUniqueViolation(err) {
			_ = tx.Rollback(opCtx)
			if existingInc, found, replayErr := r.lookupEventReplayForIncident(opCtx, incidentID, ev); replayErr != nil {
				return incident.Incident{}, false, replayErr
			} else if found {
				return existingInc, true, nil
			}
		}
		return incident.Incident{}, false, classifyError("update anomaly episode cleared", err)
	}

	_, err = tx.Exec(opCtx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, $3, $4, $5, $6)
	`, ev.EventID, incidentID, string(ev.Type), ev.EventID, ev.ConfirmedAt.UTC(), payload)
	if err != nil {
		if isEventUniqueViolation(err) {
			_ = tx.Rollback(opCtx)
			if existingInc, found, replayErr := r.lookupEventReplayForIncident(opCtx, incidentID, ev); replayErr != nil {
				return incident.Incident{}, false, replayErr
			} else if found {
				return existingInc, true, nil
			}
		}
		return incident.Incident{}, false, classifyError("insert clear audit event", err)
	}

	tag, err := tx.Exec(opCtx, `
		UPDATE incidents
		   SET version = version + 1,
		       updated_at = GREATEST(updated_at, $1)
		 WHERE incident_id = $2 AND version = $3
	`, ev.ConfirmedAt.UTC(), incidentID, expectedVersion)
	if err != nil {
		return incident.Incident{}, false, classifyError("update incident on clear", err)
	}
	if tag.RowsAffected() != 1 {
		return incident.Incident{}, false, ErrStaleVersion
	}

	updated, err := r.loadIncident(opCtx, tx, incidentID, false)
	if err != nil {
		return incident.Incident{}, false, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return incident.Incident{}, false, classifyError("commit clear anomaly", err)
	}
	return updated, false, nil
}

// TransitionIncident atomically applies a legal lifecycle transition using the pure incident.Transition
// state machine and optimistic concurrency on expectedVersion.
func (r *Repository) TransitionIncident(ctx context.Context, incidentID string, expectedVersion int, to incident.Status, at time.Time, reason string) (incident.Incident, incident.TransitionRecord, error) {
	if expectedVersion < 1 {
		return incident.Incident{}, incident.TransitionRecord{}, fmt.Errorf("%w: expectedVersion must be >= 1, got %d", ErrInvalidInput, expectedVersion)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, classifyError("begin transition", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	curr, err := r.loadIncident(opCtx, tx, incidentID, true)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, err
	}
	if curr.Version != expectedVersion {
		return incident.Incident{}, incident.TransitionRecord{}, fmt.Errorf("%w: expected %d, actual %d", ErrStaleVersion, expectedVersion, curr.Version)
	}

	next, rec, err := incident.Transition(curr, to, at, reason)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, fmt.Errorf("%w: marshal transition record", ErrInvalidInput)
	}

	var escReason *string
	if next.EscalationReason != "" {
		s := next.EscalationReason
		escReason = &s
	}

	tag, err := tx.Exec(opCtx, `
		UPDATE incidents
		   SET status = $1,
		       updated_at = $2,
		       resolved_at = $3,
		       escalated_at = $4,
		       escalation_reason = $5,
		       version = $6
		 WHERE incident_id = $7 AND version = $8
	`, string(next.Status), next.UpdatedAt.UTC(), next.ResolvedAt, next.EscalatedAt, escReason, next.Version, incidentID, expectedVersion)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, classifyError("update incident status", err)
	}
	if tag.RowsAffected() != 1 {
		return incident.Incident{}, incident.TransitionRecord{}, ErrStaleVersion
	}

	trEventID := fmt.Sprintf("tr-%s-v%d", next.IncidentID, next.Version)
	_, err = tx.Exec(opCtx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, 'lifecycle_transition', NULL, $3, $4)
	`, trEventID, next.IncidentID, rec.OccurredAt.UTC(), payload)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, classifyError("insert lifecycle audit event", err)
	}

	if err := tx.Commit(opCtx); err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, classifyError("commit transition", err)
	}
	return next, rec, nil
}

// LookupAnomalyEvent globally looks up a previously processed anomaly event by its deterministic source event ID,
// regardless of whether the owning incident has subsequently advanced, escalated, or resolved.
func (r *Repository) LookupAnomalyEvent(ctx context.Context, eventID string) (EventLookup, bool, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	var rec EventLookup
	err := r.db.pool.QueryRow(opCtx, `
		SELECT incident_id, event_id, event_type, source_anomaly_event_id, payload
		  FROM incident_events
		 WHERE source_anomaly_event_id = $1
	`, eventID).Scan(&rec.IncidentID, &rec.EventID, &rec.EventType, &rec.SourceAnomalyEventID, &rec.Payload)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EventLookup{}, false, nil
		}
		return EventLookup{}, false, classifyError("lookup anomaly event", err)
	}
	return rec, true, nil
}

// ListActiveEpisodes returns all uncleared anomaly episodes belonging to unresolved incidents
// (including ESCALATED) in deterministic order for future startup reconciliation.
func (r *Repository) ListActiveEpisodes(ctx context.Context) ([]ActiveEpisode, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	rows, err := r.db.pool.Query(opCtx, `
		SELECT a.incident_id, i.service, i.status, a.rule_id, a.opening_event_id, a.opened_at
		  FROM incident_anomalies a
		  JOIN incidents i ON i.incident_id = a.incident_id
		 WHERE a.cleared_at IS NULL
		   AND i.status <> 'RESOLVED'
		 ORDER BY i.service ASC, a.incident_id ASC, a.rule_id ASC
	`)
	if err != nil {
		return nil, classifyError("list active episodes", err)
	}
	defer rows.Close()

	var out []ActiveEpisode
	for rows.Next() {
		var ep ActiveEpisode
		var status, rule string
		if err := rows.Scan(&ep.IncidentID, &ep.Service, &status, &rule, &ep.OpeningEventID, &ep.OpenedAt); err != nil {
			return nil, classifyError("scan active episode", err)
		}
		ep.Status = incident.Status(status)
		ep.RuleID = detection.RuleID(rule)
		ep.OpenedAt = ep.OpenedAt.UTC()
		out = append(out, ep)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyError("iterate active episodes", err)
	}
	return out, nil
}

// GetAuditHistory retrieves all audit events for incidentID in deterministic chronological order.
func (r *Repository) GetAuditHistory(ctx context.Context, incidentID string) ([]AuditEvent, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	var exists int
	if err := r.db.pool.QueryRow(opCtx, `SELECT 1 FROM incidents WHERE incident_id = $1`, incidentID).Scan(&exists); err != nil {
		return nil, classifyError("check incident exists", err)
	}

	rows, err := r.db.pool.Query(opCtx, `
		SELECT event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		  FROM incident_events
		 WHERE incident_id = $1
		 ORDER BY recorded_at ASC, event_id ASC
	`, incidentID)
	if err != nil {
		return nil, classifyError("query audit history", err)
	}
	defer rows.Close()

	var out []AuditEvent
	for rows.Next() {
		var a AuditEvent
		if err := rows.Scan(&a.EventID, &a.IncidentID, &a.EventType, &a.SourceAnomalyEventID, &a.RecordedAt, &a.Payload); err != nil {
			return nil, classifyError("scan audit event", err)
		}
		a.RecordedAt = a.RecordedAt.UTC()
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyError("iterate audit history", err)
	}
	return out, nil
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (r *Repository) loadIncident(ctx context.Context, q rowQuerier, incidentID string, forUpdate bool) (incident.Incident, error) {
	// Single-statement MVCC snapshot read prevents torn reads between incidents row, version, and trigger_event_ids.
	query := `
		SELECT i.schema_version,
		       i.incident_id,
		       i.service,
		       i.status,
		       i.opened_at,
		       i.updated_at,
		       i.resolved_at,
		       i.escalated_at,
		       i.escalation_reason,
		       i.version,
		       COALESCE(
		           ARRAY(
		               SELECT a.opening_event_id
		                 FROM incident_anomalies a
		                WHERE a.incident_id = i.incident_id
		                ORDER BY a.opened_at ASC, a.opening_event_id ASC
		           ),
		           ARRAY[]::text[]
		       ) AS trigger_event_ids
		  FROM incidents i
		 WHERE i.incident_id = $1`
	if forUpdate {
		query += ` FOR UPDATE OF i`
	}

	var inc incident.Incident
	var status string
	var escReason *string
	err := q.QueryRow(ctx, query, incidentID).Scan(
		&inc.SchemaVersion,
		&inc.IncidentID,
		&inc.Service,
		&status,
		&inc.OpenedAt,
		&inc.UpdatedAt,
		&inc.ResolvedAt,
		&inc.EscalatedAt,
		&escReason,
		&inc.Version,
		&inc.TriggerEventIDs,
	)
	if err != nil {
		return incident.Incident{}, classifyError("load incident", err)
	}
	inc.Status = incident.Status(status)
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
	if escReason != nil {
		inc.EscalationReason = *escReason
	}
	return inc, nil
}

func (r *Repository) lookupEventReplay(ctx context.Context, ev incident.AnomalyEvent) (incident.Incident, bool, error) {
	var existingIncidentID string
	var rawPayload []byte
	err := r.db.pool.QueryRow(ctx, `
		SELECT incident_id, payload
		  FROM incident_events
		 WHERE source_anomaly_event_id = $1
	`, ev.EventID).Scan(&existingIncidentID, &rawPayload)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return incident.Incident{}, false, nil
		}
		return incident.Incident{}, false, classifyError("lookup event replay", err)
	}
	if !AnomalyPayloadsEqual(rawPayload, ev) {
		return incident.Incident{}, false, fmt.Errorf("%w: event_id=%s", ErrEventPayloadConflict, ev.EventID)
	}
	inc, err := r.loadIncident(ctx, r.db.pool, existingIncidentID, false)
	if err != nil {
		return incident.Incident{}, false, err
	}
	return inc, true, nil
}

func (r *Repository) lookupEventReplayForIncident(ctx context.Context, targetIncidentID string, ev incident.AnomalyEvent) (incident.Incident, bool, error) {
	var existingIncidentID string
	var rawPayload []byte
	err := r.db.pool.QueryRow(ctx, `
		SELECT incident_id, payload
		  FROM incident_events
		 WHERE source_anomaly_event_id = $1
	`, ev.EventID).Scan(&existingIncidentID, &rawPayload)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return incident.Incident{}, false, nil
		}
		return incident.Incident{}, false, classifyError("lookup event replay", err)
	}
	if !AnomalyPayloadsEqual(rawPayload, ev) {
		return incident.Incident{}, false, fmt.Errorf("%w: event_id=%s", ErrEventPayloadConflict, ev.EventID)
	}
	if existingIncidentID != targetIncidentID {
		return incident.Incident{}, false, fmt.Errorf("%w: event_id %s already attached to incident %s (not %s)", ErrConflict, ev.EventID, existingIncidentID, targetIncidentID)
	}
	inc, err := r.loadIncident(ctx, r.db.pool, existingIncidentID, false)
	if err != nil {
		return incident.Incident{}, false, err
	}
	return inc, true, nil
}

// AnomalyPayloadsEqual compares decoded domain structs rather than raw JSON text so JSONB key
// reordering or whitespace differences never trigger false conflicts while preserving exact
// nanosecond RFC3339Nano timestamps and numeric values.
func AnomalyPayloadsEqual(existingJSON []byte, incoming incident.AnomalyEvent) bool {
	existing, err := incident.DecodeAnomalyEvent(existingJSON)
	if err != nil {
		return false
	}
	if existing.SchemaVersion != incoming.SchemaVersion ||
		existing.EventID != incoming.EventID ||
		existing.Type != incoming.Type ||
		existing.Service != incoming.Service ||
		existing.RuleID != incoming.RuleID ||
		!existing.FirstObservedAt.UTC().Equal(incoming.FirstObservedAt.UTC()) ||
		!existing.ConfirmedAt.UTC().Equal(incoming.ConfirmedAt.UTC()) ||
		existing.Threshold != incoming.Threshold ||
		existing.Unit != incoming.Unit ||
		existing.ConsecutiveCount != incoming.ConsecutiveCount ||
		existing.Reason != incoming.Reason ||
		existing.Message != incoming.Message {
		return false
	}
	if (existing.Observed == nil) != (incoming.Observed == nil) {
		return false
	}
	if existing.Observed != nil && *existing.Observed != *incoming.Observed {
		return false
	}
	return true
}

func isEventUniqueViolation(err error) bool {
	c := pgConstraintName(err)
	return c == "incident_events_pkey" ||
		c == "incident_events_source_anomaly_event_id_key" ||
		c == "incident_anomalies_opening_event_id_key" ||
		c == "incident_anomalies_clearing_event_id_key"
}
