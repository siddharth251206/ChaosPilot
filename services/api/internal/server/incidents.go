package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

const apiSchemaVersion = "1.0"

var (
	incidentIDPathPattern = regexp.MustCompile(`^inc-[0-9a-zA-Z_-]{8,128}$`)
	serviceFilterPattern  = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
)

// IncidentReader defines the read-only storage contract consumed by incident HTTP handlers.
// Injected through server.Options so HTTP tests can substitute deterministic fakes.
type IncidentReader interface {
	ListIncidents(ctx context.Context, filter postgres.ListIncidentsFilter) (postgres.ListIncidentsPage, error)
	GetIncident(ctx context.Context, incidentID string) (incident.Incident, error)
	ListIncidentAnomalies(ctx context.Context, incidentID string, limit int, cursor string) (postgres.ListAnomaliesPage, error)
	ListIncidentEvents(ctx context.Context, incidentID string, limit int, cursor string) (postgres.ListEventsPage, error)
}

type incidentsListResponse struct {
	SchemaVersion string                     `json:"schema_version"`
	Items         []postgres.IncidentSummary `json:"items"`
	Limit         int                        `json:"limit"`
	NextCursor    string                     `json:"next_cursor,omitempty"`
}

type incidentDetailResponse struct {
	SchemaVersion string            `json:"schema_version"`
	Incident      incident.Incident `json:"incident"`
}

type incidentAnomaliesResponse struct {
	SchemaVersion string                    `json:"schema_version"`
	IncidentID    string                    `json:"incident_id"`
	Items         []postgres.AnomalyEpisode `json:"items"`
	Limit         int                       `json:"limit"`
	NextCursor    string                    `json:"next_cursor,omitempty"`
}

type incidentEventsResponse struct {
	SchemaVersion string                `json:"schema_version"`
	IncidentID    string                `json:"incident_id"`
	Items         []postgres.AuditEvent `json:"items"`
	Limit         int                   `json:"limit"`
	NextCursor    string                `json:"next_cursor,omitempty"`
}

// Allowed audit payload field sets (defense-in-depth sanitization on read).
var (
	allowedAnomalyPayloadFields = map[string]bool{
		"schema_version":    true,
		"event_id":          true,
		"type":              true,
		"service":           true,
		"rule_id":           true,
		"first_observed_at": true,
		"confirmed_at":      true,
		"observed":          true,
		"threshold":         true,
		"unit":              true,
		"consecutive_count": true,
		"reason":            true,
		"message":           true,
	}
	allowedTransitionPayloadFields = map[string]bool{
		"incident_id": true,
		"from_status": true,
		"to_status":   true,
		"occurred_at": true,
		"reason":      true,
		"version":     true,
	}
	allowedInvestigationPayloadFields = map[string]bool{
		"investigation_id":        true,
		"incident_id":             true,
		"opening_event_id":        true,
		"logical_scope_key":       true,
		"revision":                true,
		"attempt_number":          true,
		"status":                  true,
		"failure_reason":          true,
		"snapshot_id":             true,
		"evidence_content_digest": true,
		"prompt_version":          true,
		"provider_name":           true,
		"configured_model":        true,
		"model_version":           true,
		"occurred_at":             true,
		"version":                 true,
		"authorization_reason":    true,
	}
	allowedDispatchPayloadFields = map[string]bool{
		"job_id":                  true,
		"incident_id":             true,
		"opening_event_id":        true,
		"service":                 true,
		"rule_id":                 true,
		"status":                  true,
		"reason":                  true,
		"investigation_id":        true,
		"reserved_model_attempts": true,
		"consumed_model_attempts": true,
		"occurred_at":             true,
		"version":                 true,
	}
	allowedRecoveryPayloadFields = map[string]bool{
		"action_id":           true,
		"decision_id":         true,
		"incident_id":         true,
		"opening_event_id":    true,
		"investigation_id":    true,
		"incident_version":    true,
		"action_type":         true,
		"target_component":    true,
		"outcome":             true,
		"reason_codes":        true,
		"approval_id":         true,
		"status":              true,
		"execution_outcome":   true,
		"verification_status": true,
		"blast_radius":        true,
		"authorization_ttl_s": true,
		"occurred_at":         true,
		"version":             true,
	}
)

func (s *Server) handleListIncidents(w http.ResponseWriter, r *http.Request) {
	if s.incidentReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "persistence_disabled", "incident persistence is not enabled")
		return
	}

	q := r.URL.Query()
	if err := rejectUnknownParams(q, "service", "status", "limit", "cursor"); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	service, err := singleParam(q, "service")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if service != "" {
		if utf8.RuneCountInString(service) > 128 || !serviceFilterPattern.MatchString(service) {
			s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid service filter")
			return
		}
	}

	statusRaw, err := singleParam(q, "status")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var status incident.Status
	if statusRaw != "" {
		status = incident.Status(statusRaw)
		if !incident.IsKnownStatus(status) {
			s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid status filter")
			return
		}
	}

	limit, err := parseLimitParam(q)
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	cursor, err := singleParam(q, "cursor")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if cursor != "" {
		cur, err := postgres.DecodeCursor(cursor)
		if err != nil || !incidentIDPathPattern.MatchString(cur.ID) {
			s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid cursor parameter")
			return
		}
	}

	page, err := s.incidentReader.ListIncidents(r.Context(), postgres.ListIncidentsFilter{
		Service: service,
		Status:  status,
		Limit:   limit,
		Cursor:  cursor,
	})
	if err != nil {
		s.writeStorageError(w, r, "list incidents", err)
		return
	}
	items := page.Items
	if items == nil {
		items = []postgres.IncidentSummary{}
	}
	s.writeJSON(w, r, http.StatusOK, incidentsListResponse{
		SchemaVersion: apiSchemaVersion,
		Items:         items,
		Limit:         page.Limit,
		NextCursor:    page.NextCursor,
	})
}

func (s *Server) handleGetIncident(w http.ResponseWriter, r *http.Request) {
	if s.incidentReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "persistence_disabled", "incident persistence is not enabled")
		return
	}
	if err := rejectUnknownParams(r.URL.Query()); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	incID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id format")
		return
	}

	inc, err := s.incidentReader.GetIncident(r.Context(), incID)
	if err != nil {
		s.writeStorageError(w, r, "get incident", err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, incidentDetailResponse{
		SchemaVersion: apiSchemaVersion,
		Incident:      inc,
	})
}

func (s *Server) handleListIncidentAnomalies(w http.ResponseWriter, r *http.Request) {
	if s.incidentReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "persistence_disabled", "incident persistence is not enabled")
		return
	}
	q := r.URL.Query()
	if err := rejectUnknownParams(q, "limit", "cursor"); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	incID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id format")
		return
	}
	limit, err := parseLimitParam(q)
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	cursor, err := singleParam(q, "cursor")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if cursor != "" {
		cur, err := postgres.DecodeCursor(cursor)
		if err != nil || !strings.HasPrefix(cur.ID, "anom-") || len(cur.ID) != 69 {
			s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid cursor parameter")
			return
		}
	}

	page, err := s.incidentReader.ListIncidentAnomalies(r.Context(), incID, limit, cursor)
	if err != nil {
		s.writeStorageError(w, r, "list incident anomalies", err)
		return
	}
	items := page.Items
	if items == nil {
		items = []postgres.AnomalyEpisode{}
	}
	s.writeJSON(w, r, http.StatusOK, incidentAnomaliesResponse{
		SchemaVersion: apiSchemaVersion,
		IncidentID:    incID,
		Items:         items,
		Limit:         page.Limit,
		NextCursor:    page.NextCursor,
	})
}

func (s *Server) handleListIncidentEvents(w http.ResponseWriter, r *http.Request) {
	if s.incidentReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "persistence_disabled", "incident persistence is not enabled")
		return
	}
	q := r.URL.Query()
	if err := rejectUnknownParams(q, "limit", "cursor"); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	incID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id format")
		return
	}
	limit, err := parseLimitParam(q)
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	cursor, err := singleParam(q, "cursor")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if cursor != "" {
		if _, err := postgres.DecodeCursor(cursor); err != nil {
			s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid cursor parameter")
			return
		}
	}

	page, err := s.incidentReader.ListIncidentEvents(r.Context(), incID, limit, cursor)
	if err != nil {
		s.writeStorageError(w, r, "list incident events", err)
		return
	}
	items := make([]postgres.AuditEvent, 0, len(page.Items))
	for _, ev := range page.Items {
		ev.Payload = sanitizeAuditPayload(ev.EventType, ev.Payload)
		items = append(items, ev)
	}
	s.writeJSON(w, r, http.StatusOK, incidentEventsResponse{
		SchemaVersion: apiSchemaVersion,
		IncidentID:    incID,
		Items:         items,
		Limit:         page.Limit,
		NextCursor:    page.NextCursor,
	})
}

func sanitizeAuditPayload(eventType string, raw json.RawMessage) json.RawMessage {
	var allowed map[string]bool
	switch eventType {
	case "anomaly_opened", "anomaly_cleared":
		allowed = allowedAnomalyPayloadFields
	case "lifecycle_transition":
		allowed = allowedTransitionPayloadFields
	case "investigation_created", "investigation_claimed", "investigation_completed",
		"investigation_insufficient_evidence", "investigation_failed",
		"investigation_timed_out", "investigation_uncertain":
		allowed = allowedInvestigationPayloadFields
	case "dispatch_enqueued", "dispatch_suppressed", "dispatch_claimed",
		"dispatch_dispatched", "dispatch_failed", "dispatch_uncertain":
		allowed = allowedDispatchPayloadFields
	case "recovery_authorized", "recovery_denied", "recovery_approval_required",
		"recovery_capability_unavailable", "recovery_authorization_expired",
		"recovery_execution_claimed", "recovery_execution_completed",
		"recovery_execution_failed", "recovery_execution_uncertain",
		"recovery_verification_started", "recovery_verification_completed",
		"recovery_verification_failed":
		allowed = allowedRecoveryPayloadFields
	default:
		return json.RawMessage(`{}`)
	}

	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return json.RawMessage(`{}`)
	}
	filtered := make(map[string]any, len(decoded))
	for k, v := range decoded {
		if allowed[k] {
			filtered[k] = v
		}
	}
	out, err := json.Marshal(filtered)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	s.writeJSON(w, r, status, errorResponse{Error: code, Message: msg})
}

func (s *Server) writeStorageError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, postgres.ErrNotFound):
		s.writeError(w, r, http.StatusNotFound, "not_found", "incident was not found")
	case errors.Is(err, postgres.ErrInvalidInput):
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid query parameter")
	case errors.Is(err, postgres.ErrStorageUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Warn("incident read storage unavailable", "op", op, "error", err.Error())
		s.writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", "incident storage is temporarily unavailable")
	default:
		// Never expose SQL errors, DSNs, or internal details to HTTP clients.
		s.logger.Error("unexpected incident read error", "op", op, "error", err.Error())
		s.writeError(w, r, http.StatusInternalServerError, "internal_error", "an internal error occurred")
	}
}

func rejectUnknownParams(q url.Values, allowed ...string) error {
	allowSet := make(map[string]bool, len(allowed))
	for _, k := range allowed {
		allowSet[k] = true
	}
	for k := range q {
		if !allowSet[k] {
			return fmt.Errorf("unknown query parameter %q", k)
		}
	}
	return nil
}

func singleParam(q url.Values, key string) (string, error) {
	vals, ok := q[key]
	if !ok {
		return "", nil
	}
	if len(vals) != 1 {
		return "", fmt.Errorf("duplicate query parameter %q", key)
	}
	return strings.TrimSpace(vals[0]), nil
}

func parseLimitParam(q url.Values) (int, error) {
	raw, err := singleParam(q, "limit")
	if err != nil {
		return 0, err
	}
	if raw == "" {
		return postgres.DefaultPageLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > postgres.MaxPageLimit {
		return 0, fmt.Errorf("limit must be an integer between 1 and %d", postgres.MaxPageLimit)
	}
	return n, nil
}
