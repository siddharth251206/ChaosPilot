package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
)

const (
	// DefaultPageLimit is the provisional default page size for read-only incident APIs.
	DefaultPageLimit = 20
	// MaxPageLimit is the hard upper bound on items returned per page.
	MaxPageLimit = 100

	maxCursorRawLen = 512
	maxIDLen        = 128
	maxServiceLen   = 128
)

var (
	incidentIDQueryPattern = regexp.MustCompile(`^inc-[0-9a-zA-Z_-]{8,128}$`)
	eventIDQueryPattern    = regexp.MustCompile(`^anom-[0-9a-f]{64}$`)
)

// IncidentSummary is the bounded list-endpoint projection of one incident.
// Uses episode counts rather than an unbounded trigger_event_ids array.
type IncidentSummary struct {
	SchemaVersion      string          `json:"schema_version"`
	IncidentID         string          `json:"incident_id"`
	Service            string          `json:"service"`
	Status             incident.Status `json:"status"`
	OpenedAt           time.Time       `json:"opened_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
	ResolvedAt         *time.Time      `json:"resolved_at,omitempty"`
	EscalatedAt        *time.Time      `json:"escalated_at,omitempty"`
	EscalationReason   string          `json:"escalation_reason,omitempty"`
	Version            int             `json:"version"`
	ActiveAnomalyCount int             `json:"active_anomaly_count"`
	TotalAnomalyCount  int             `json:"total_anomaly_count"`
}

// AnomalyEpisode represents one persisted row from incident_anomalies.
type AnomalyEpisode struct {
	IncidentID      string           `json:"incident_id"`
	RuleID          detection.RuleID `json:"rule_id"`
	OpeningEventID  string           `json:"opening_event_id"`
	ClearingEventID *string          `json:"clearing_event_id,omitempty"`
	OpenedAt        time.Time        `json:"opened_at"`
	ClearedAt       *time.Time       `json:"cleared_at,omitempty"`
}

// Cursor holds the decoded keyset pagination tuple (UTC timestamp + unique tie-breaker ID).
// For audit events, tie-breaker ordering ensures deterministic pagination only and does NOT
// prove database transaction commit order.
type Cursor struct {
	Timestamp time.Time `json:"t"`
	ID        string    `json:"id"`
}

// ListIncidentsFilter specifies optional validated filters and pagination for ListIncidents.
type ListIncidentsFilter struct {
	Service string
	Status  incident.Status
	Limit   int
	Cursor  string
}

// ListIncidentsPage is one bounded page of IncidentSummary items.
type ListIncidentsPage struct {
	Items      []IncidentSummary `json:"items"`
	Limit      int               `json:"limit"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

// ListAnomaliesPage is one bounded page of AnomalyEpisode items.
type ListAnomaliesPage struct {
	Items      []AnomalyEpisode `json:"items"`
	Limit      int              `json:"limit"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// ListEventsPage is one bounded page of AuditEvent items.
type ListEventsPage struct {
	Items      []AuditEvent `json:"items"`
	Limit      int          `json:"limit"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

type encodedCursor struct {
	T  string `json:"t"`
	ID string `json:"id"`
}

// EncodeCursor encodes a (timestamp, unique ID) keyset tuple into an opaque base64url cursor.
func EncodeCursor(ts time.Time, id string) string {
	raw, _ := json.Marshal(encodedCursor{
		T:  ts.UTC().Format(time.RFC3339Nano),
		ID: id,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCursor strictly decodes an opaque base64url keyset cursor.
func DecodeCursor(raw string) (Cursor, error) {
	if raw == "" {
		return Cursor{}, fmt.Errorf("%w: cursor must not be empty", ErrInvalidInput)
	}
	if len(raw) > maxCursorRawLen {
		return Cursor{}, fmt.Errorf("%w: cursor exceeds maximum length", ErrInvalidInput)
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, fmt.Errorf("%w: invalid cursor encoding", ErrInvalidInput)
	}

	var ec encodedCursor
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ec); err != nil {
		return Cursor{}, fmt.Errorf("%w: invalid cursor payload", ErrInvalidInput)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Cursor{}, fmt.Errorf("%w: trailing data in cursor payload", ErrInvalidInput)
	}

	if ec.T == "" {
		return Cursor{}, fmt.Errorf("%w: cursor timestamp missing", ErrInvalidInput)
	}
	ts, err := time.Parse(time.RFC3339Nano, ec.T)
	if err != nil || ts.IsZero() {
		return Cursor{}, fmt.Errorf("%w: invalid cursor timestamp", ErrInvalidInput)
	}
	if ec.ID == "" || utf8.RuneCountInString(ec.ID) > maxIDLen || strings.TrimSpace(ec.ID) != ec.ID {
		return Cursor{}, fmt.Errorf("%w: invalid cursor id", ErrInvalidInput)
	}
	return Cursor{Timestamp: ts.UTC(), ID: ec.ID}, nil
}

// NormalizePageLimit validates and applies default/maximum bounds to a requested page size.
func NormalizePageLimit(limit int) (int, error) {
	if limit == 0 {
		return DefaultPageLimit, nil
	}
	if limit < 1 || limit > MaxPageLimit {
		return 0, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidInput, MaxPageLimit)
	}
	return limit, nil
}

// ListIncidents returns one bounded, deterministically ordered page of incident summaries
// (newest first: ORDER BY opened_at DESC, incident_id DESC) with optional service/status filters.
func (r *Repository) ListIncidents(ctx context.Context, filter ListIncidentsFilter) (ListIncidentsPage, error) {
	limit, err := NormalizePageLimit(filter.Limit)
	if err != nil {
		return ListIncidentsPage{}, err
	}

	var (
		hasCursor bool
		cur       Cursor
	)
	if filter.Cursor != "" {
		cur, err = DecodeCursor(filter.Cursor)
		if err != nil {
			return ListIncidentsPage{}, err
		}
		if !incidentIDQueryPattern.MatchString(cur.ID) {
			return ListIncidentsPage{}, fmt.Errorf("%w: invalid incident cursor id", ErrInvalidInput)
		}
		hasCursor = true
	}

	service := strings.TrimSpace(filter.Service)
	if filter.Service != "" && (service == "" || utf8.RuneCountInString(service) > maxServiceLen) {
		return ListIncidentsPage{}, fmt.Errorf("%w: invalid service filter", ErrInvalidInput)
	}
	if filter.Status != "" && !incident.IsKnownStatus(filter.Status) {
		return ListIncidentsPage{}, fmt.Errorf("%w: invalid status filter %q", ErrInvalidInput, filter.Status)
	}

	var (
		clauses []string
		args    []any
	)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if service != "" {
		clauses = append(clauses, "i.service = "+addArg(service))
	}
	if filter.Status != "" {
		clauses = append(clauses, "i.status = "+addArg(string(filter.Status)))
	}
	if hasCursor {
		pT := addArg(cur.Timestamp)
		pID := addArg(cur.ID)
		clauses = append(clauses, fmt.Sprintf("(i.opened_at, i.incident_id) < (%s, %s)", pT, pID))
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}
	limitPlaceholder := addArg(limit + 1)

	query := fmt.Sprintf(`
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
		       (SELECT count(*)::int FROM incident_anomalies a WHERE a.incident_id = i.incident_id AND a.cleared_at IS NULL) AS active_anomaly_count,
		       (SELECT count(*)::int FROM incident_anomalies a WHERE a.incident_id = i.incident_id) AS total_anomaly_count
		  FROM incidents i
		  %s
		 ORDER BY i.opened_at DESC, i.incident_id DESC
		 LIMIT %s`, whereSQL, limitPlaceholder)

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	rows, err := r.db.pool.Query(opCtx, query, args...)
	if err != nil {
		return ListIncidentsPage{}, classifyError("list incidents", err)
	}
	defer rows.Close()

	items := make([]IncidentSummary, 0, limit)
	for rows.Next() {
		var s IncidentSummary
		var status string
		var escReason *string
		if err := rows.Scan(
			&s.SchemaVersion,
			&s.IncidentID,
			&s.Service,
			&status,
			&s.OpenedAt,
			&s.UpdatedAt,
			&s.ResolvedAt,
			&s.EscalatedAt,
			&escReason,
			&s.Version,
			&s.ActiveAnomalyCount,
			&s.TotalAnomalyCount,
		); err != nil {
			return ListIncidentsPage{}, classifyError("scan incident summary", err)
		}
		s.Status = incident.Status(status)
		s.OpenedAt = s.OpenedAt.UTC()
		s.UpdatedAt = s.UpdatedAt.UTC()
		if s.ResolvedAt != nil {
			t := s.ResolvedAt.UTC()
			s.ResolvedAt = &t
		}
		if s.EscalatedAt != nil {
			t := s.EscalatedAt.UTC()
			s.EscalatedAt = &t
		}
		if escReason != nil {
			s.EscalationReason = *escReason
		}
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
		return ListIncidentsPage{}, classifyError("iterate incidents", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor = EncodeCursor(last.OpenedAt, last.IncidentID)
	}
	return ListIncidentsPage{Items: items, Limit: limit, NextCursor: nextCursor}, nil
}

// ListIncidentAnomalies returns one bounded page of anomaly episodes for incidentID
// ordered deterministically by (opened_at ASC, opening_event_id ASC).
// Returns ErrNotFound if incidentID does not exist.
func (r *Repository) ListIncidentAnomalies(ctx context.Context, incidentID string, limit int, cursor string) (ListAnomaliesPage, error) {
	if !incidentIDQueryPattern.MatchString(incidentID) {
		return ListAnomaliesPage{}, fmt.Errorf("%w: invalid incident_id format", ErrInvalidInput)
	}
	limit, err := NormalizePageLimit(limit)
	if err != nil {
		return ListAnomaliesPage{}, err
	}
	var (
		hasCursor bool
		cur       Cursor
	)
	if cursor != "" {
		cur, err = DecodeCursor(cursor)
		if err != nil {
			return ListAnomaliesPage{}, err
		}
		if !eventIDQueryPattern.MatchString(cur.ID) {
			return ListAnomaliesPage{}, fmt.Errorf("%w: invalid anomaly cursor id", ErrInvalidInput)
		}
		hasCursor = true
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	// Read-only REPEATABLE READ transaction prevents race between existence check and page scan.
	tx, err := r.db.pool.BeginTx(opCtx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return ListAnomaliesPage{}, classifyError("begin list anomalies", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var exists int
	if err := tx.QueryRow(opCtx, `SELECT 1 FROM incidents WHERE incident_id = $1`, incidentID).Scan(&exists); err != nil {
		return ListAnomaliesPage{}, classifyError("check incident exists", err)
	}

	var rows pgx.Rows
	if hasCursor {
		rows, err = tx.Query(opCtx, `
			SELECT incident_id, rule_id, opening_event_id, clearing_event_id, opened_at, cleared_at
			  FROM incident_anomalies
			 WHERE incident_id = $1
			   AND (opened_at, opening_event_id) > ($2, $3)
			 ORDER BY opened_at ASC, opening_event_id ASC
			 LIMIT $4
		`, incidentID, cur.Timestamp, cur.ID, limit+1)
	} else {
		rows, err = tx.Query(opCtx, `
			SELECT incident_id, rule_id, opening_event_id, clearing_event_id, opened_at, cleared_at
			  FROM incident_anomalies
			 WHERE incident_id = $1
			 ORDER BY opened_at ASC, opening_event_id ASC
			 LIMIT $2
		`, incidentID, limit+1)
	}
	if err != nil {
		return ListAnomaliesPage{}, classifyError("list incident anomalies", err)
	}
	defer rows.Close()

	items := make([]AnomalyEpisode, 0, limit)
	for rows.Next() {
		var ep AnomalyEpisode
		var rule string
		if err := rows.Scan(&ep.IncidentID, &rule, &ep.OpeningEventID, &ep.ClearingEventID, &ep.OpenedAt, &ep.ClearedAt); err != nil {
			return ListAnomaliesPage{}, classifyError("scan anomaly episode", err)
		}
		ep.RuleID = detection.RuleID(rule)
		ep.OpenedAt = ep.OpenedAt.UTC()
		if ep.ClearedAt != nil {
			t := ep.ClearedAt.UTC()
			ep.ClearedAt = &t
		}
		items = append(items, ep)
	}
	if err := rows.Err(); err != nil {
		return ListAnomaliesPage{}, classifyError("iterate anomaly episodes", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor = EncodeCursor(last.OpenedAt, last.OpeningEventID)
	}
	return ListAnomaliesPage{Items: items, Limit: limit, NextCursor: nextCursor}, nil
}

// ListIncidentEvents returns one bounded page of audit events for incidentID ordered
// deterministically by (recorded_at ASC, event_id ASC).
// Note: event_id tie-breaking guarantees deterministic pagination when timestamps match;
// it does NOT establish actual database transaction commit ordering.
// Returns ErrNotFound if incidentID does not exist.
func (r *Repository) ListIncidentEvents(ctx context.Context, incidentID string, limit int, cursor string) (ListEventsPage, error) {
	if !incidentIDQueryPattern.MatchString(incidentID) {
		return ListEventsPage{}, fmt.Errorf("%w: invalid incident_id format", ErrInvalidInput)
	}
	limit, err := NormalizePageLimit(limit)
	if err != nil {
		return ListEventsPage{}, err
	}
	var (
		hasCursor bool
		cur       Cursor
	)
	if cursor != "" {
		cur, err = DecodeCursor(cursor)
		if err != nil {
			return ListEventsPage{}, err
		}
		hasCursor = true
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.BeginTx(opCtx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return ListEventsPage{}, classifyError("begin list events", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var exists int
	if err := tx.QueryRow(opCtx, `SELECT 1 FROM incidents WHERE incident_id = $1`, incidentID).Scan(&exists); err != nil {
		return ListEventsPage{}, classifyError("check incident exists", err)
	}

	var rows pgx.Rows
	if hasCursor {
		rows, err = tx.Query(opCtx, `
			SELECT event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
			  FROM incident_events
			 WHERE incident_id = $1
			   AND (recorded_at, event_id) > ($2, $3)
			 ORDER BY recorded_at ASC, event_id ASC
			 LIMIT $4
		`, incidentID, cur.Timestamp, cur.ID, limit+1)
	} else {
		rows, err = tx.Query(opCtx, `
			SELECT event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
			  FROM incident_events
			 WHERE incident_id = $1
			 ORDER BY recorded_at ASC, event_id ASC
			 LIMIT $2
		`, incidentID, limit+1)
	}
	if err != nil {
		return ListEventsPage{}, classifyError("list incident events", err)
	}
	defer rows.Close()

	items := make([]AuditEvent, 0, limit)
	for rows.Next() {
		var a AuditEvent
		if err := rows.Scan(&a.EventID, &a.IncidentID, &a.EventType, &a.SourceAnomalyEventID, &a.RecordedAt, &a.Payload); err != nil {
			return ListEventsPage{}, classifyError("scan audit event", err)
		}
		a.RecordedAt = a.RecordedAt.UTC()
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return ListEventsPage{}, classifyError("iterate audit events", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor = EncodeCursor(last.RecordedAt, last.EventID)
	}
	return ListEventsPage{Items: items, Limit: limit, NextCursor: nextCursor}, nil
}
