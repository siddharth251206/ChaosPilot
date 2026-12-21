package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

const maxTriggerBodyBytes = 16 * 1024

var (
	openingEventIDPathPattern  = regexp.MustCompile(`^anom-[0-9a-f]{64}$`)
	investigationIDPathPattern = regexp.MustCompile(`^inv-[0-9a-f]{32,64}$`)
)

// InvestigationService defines the orchestrator contract consumed by durable investigation HTTP handlers.
type InvestigationService interface {
	Trigger(ctx context.Context, req investigator.TriggerRequest) (investigator.TriggerOutcome, error)
	GetInvestigation(ctx context.Context, incidentID, investigationID string) (investigation.Record, error)
	ListInvestigations(ctx context.Context, filter postgres.ListInvestigationsFilter) (postgres.ListInvestigationsPage, error)
}

// investigationDTO intentionally strips owner_token and lease_expires_at before returning to callers.
type investigationDTO struct {
	SchemaVersion           string                  `json:"schema_version"`
	InvestigationID         string                  `json:"investigation_id"`
	IncidentID              string                  `json:"incident_id"`
	OpeningEventID          string                  `json:"opening_event_id"`
	LogicalScopeKey         string                  `json:"logical_scope_key"`
	Revision                int                     `json:"revision"`
	PreviousInvestigationID string                  `json:"previous_investigation_id,omitempty"`
	AttemptNumber           int                     `json:"attempt_number"`
	AuthorizationReason     string                  `json:"authorization_reason,omitempty"`
	Status                  investigation.Status    `json:"status"`
	SnapshotID              string                  `json:"snapshot_id"`
	EvidenceContentDigest   string                  `json:"evidence_content_digest"`
	FrozenContextDigest     string                  `json:"frozen_context_digest"`
	PreparationCompletedAt  time.Time               `json:"preparation_completed_at"`
	PromptVersion           string                  `json:"prompt_version"`
	ProviderName            string                  `json:"provider_name"`
	ConfiguredModel         string                  `json:"configured_model"`
	ExecutionConfigDigest   string                  `json:"execution_config_digest"`
	ModelVersion            string                  `json:"model_version,omitempty"`
	FinishReason            string                  `json:"finish_reason,omitempty"`
	Telemetry               investigation.Telemetry `json:"telemetry"`
	FailureReason           string                  `json:"failure_reason,omitempty"`
	ErrorDetail             string                  `json:"error_detail,omitempty"`
	ProposalPayload         json.RawMessage         `json:"proposal_payload,omitempty"`
	UncertaintyNotes        []string                `json:"uncertainty_notes"`
	RequestedAt             time.Time               `json:"requested_at"`
	StartedAt               *time.Time              `json:"started_at,omitempty"`
	CompletedAt             *time.Time              `json:"completed_at,omitempty"`
	UpdatedAt               time.Time               `json:"updated_at"`
	Version                 int                     `json:"version"`
}

func toInvestigationDTO(r investigation.Record) investigationDTO {
	notes := r.UncertaintyNotes
	if notes == nil {
		notes = []string{}
	}
	return investigationDTO{
		SchemaVersion:           r.SchemaVersion,
		InvestigationID:         r.InvestigationID,
		IncidentID:              r.IncidentID,
		OpeningEventID:          r.OpeningEventID,
		LogicalScopeKey:         r.LogicalScopeKey,
		Revision:                r.Revision,
		PreviousInvestigationID: r.PreviousInvestigationID,
		AttemptNumber:           r.AttemptNumber,
		AuthorizationReason:     r.AuthorizationReason,
		Status:                  r.Status,
		SnapshotID:              r.SnapshotID,
		EvidenceContentDigest:   r.EvidenceContentDigest,
		FrozenContextDigest:     r.FrozenContextDigest,
		PreparationCompletedAt:  r.PreparationCompletedAt,
		PromptVersion:           r.PromptVersion,
		ProviderName:            r.ProviderName,
		ConfiguredModel:         r.ConfiguredModel,
		ExecutionConfigDigest:   r.ExecutionConfigDigest,
		ModelVersion:            r.ModelVersion,
		FinishReason:            r.FinishReason,
		Telemetry:               r.Telemetry,
		FailureReason:           r.FailureReason,
		ErrorDetail:             r.ErrorDetail,
		ProposalPayload:         r.ProposalPayload,
		UncertaintyNotes:        notes,
		RequestedAt:             r.RequestedAt,
		StartedAt:               r.StartedAt,
		CompletedAt:             r.CompletedAt,
		UpdatedAt:               r.UpdatedAt,
		Version:                 r.Version,
	}
}

type triggerInvestigationBody struct {
	OpeningEventID       string `json:"opening_event_id"`
	AuthorizeNewRevision bool   `json:"authorize_new_revision"`
	AuthorizationReason  string `json:"authorization_reason"`
}

type investigationTriggerResponse struct {
	SchemaVersion string           `json:"schema_version"`
	Replayed      bool             `json:"replayed"`
	Investigation investigationDTO `json:"investigation"`
}

type investigationDetailResponse struct {
	SchemaVersion string           `json:"schema_version"`
	Investigation investigationDTO `json:"investigation"`
}

type investigationsListResponse struct {
	SchemaVersion string             `json:"schema_version"`
	IncidentID    string             `json:"incident_id"`
	Items         []investigationDTO `json:"items"`
	Limit         int                `json:"limit"`
	NextCursor    string             `json:"next_cursor,omitempty"`
}

func (s *Server) handleInvestigationsCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.handleListInvestigations(w, r)
	case http.MethodPost:
		s.handleTriggerInvestigation(w, r)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		s.writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

func (s *Server) handleTriggerInvestigation(w http.ResponseWriter, r *http.Request) {
	if s.investigationSvc == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "investigator_disabled", "durable investigation orchestration is not enabled")
		return
	}
	if s.triggerTimeout > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.triggerTimeout))
	}
	incidentID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incidentID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTriggerBodyBytes)
	var body triggerInvestigationBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
		return
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "trailing JSON data is not allowed")
		return
	}
	body.OpeningEventID = strings.TrimSpace(body.OpeningEventID)
	body.AuthorizationReason = strings.TrimSpace(body.AuthorizationReason)
	if !openingEventIDPathPattern.MatchString(body.OpeningEventID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid opening_event_id")
		return
	}
	if body.AuthorizeNewRevision && (body.AuthorizationReason == "" || len(body.AuthorizationReason) > 256) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "authorization_reason (1..256 bytes) is required when authorize_new_revision is true")
		return
	}

	outcome, err := s.investigationSvc.Trigger(r.Context(), investigator.TriggerRequest{
		IncidentID:           incidentID,
		OpeningEventID:       body.OpeningEventID,
		AuthorizeNewRevision: body.AuthorizeNewRevision,
		AuthorizationReason:  body.AuthorizationReason,
	})
	if err != nil {
		s.writeInvestigationError(w, r, err)
		return
	}

	resp := investigationTriggerResponse{
		SchemaVersion: apiSchemaVersion,
		Replayed:      outcome.Replayed,
		Investigation: toInvestigationDTO(outcome.Record),
	}
	if outcome.Replayed {
		s.writeJSON(w, r, http.StatusOK, resp)
		return
	}
	switch outcome.Record.Status {
	case investigation.StatusCompleted, investigation.StatusInsufficientEvidence:
		s.writeJSON(w, r, http.StatusCreated, resp)
	case investigation.StatusTimedOut:
		s.writeJSON(w, r, http.StatusGatewayTimeout, resp)
	case investigation.StatusUncertain, investigation.StatusFailed:
		s.writeJSON(w, r, http.StatusBadGateway, resp)
	default:
		s.writeJSON(w, r, http.StatusCreated, resp)
	}
}

func (s *Server) handleListInvestigations(w http.ResponseWriter, r *http.Request) {
	if s.investigationSvc == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "investigator_disabled", "durable investigation orchestration is not enabled")
		return
	}
	incidentID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incidentID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id")
		return
	}

	q := r.URL.Query()
	if err := rejectUnknownParams(q, "opening_event_id", "status", "limit", "cursor"); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	openingID, err := singleParam(q, "opening_event_id")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if openingID != "" && !openingEventIDPathPattern.MatchString(openingID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid opening_event_id filter")
		return
	}
	statusRaw, err := singleParam(q, "status")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var st investigation.Status
	if statusRaw != "" {
		st = investigation.Status(statusRaw)
		if !investigation.IsKnownStatus(st) {
			s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid investigation status filter")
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
		if err != nil || !investigationIDPathPattern.MatchString(cur.ID) {
			s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid cursor parameter")
			return
		}
	}

	page, err := s.investigationSvc.ListInvestigations(r.Context(), postgres.ListInvestigationsFilter{
		IncidentID:     incidentID,
		OpeningEventID: openingID,
		Status:         st,
		Limit:          limit,
		Cursor:         cursor,
	})
	if err != nil {
		s.writeInvestigationError(w, r, err)
		return
	}
	items := make([]investigationDTO, 0, len(page.Items))
	for _, rec := range page.Items {
		items = append(items, toInvestigationDTO(rec))
	}
	s.writeJSON(w, r, http.StatusOK, investigationsListResponse{
		SchemaVersion: apiSchemaVersion,
		IncidentID:    incidentID,
		Items:         items,
		Limit:         page.Limit,
		NextCursor:    page.NextCursor,
	})
}

func (s *Server) handleGetInvestigation(w http.ResponseWriter, r *http.Request) {
	if s.investigationSvc == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "investigator_disabled", "durable investigation orchestration is not enabled")
		return
	}
	incidentID := r.PathValue("incident_id")
	investigationID := r.PathValue("investigation_id")
	if !incidentIDPathPattern.MatchString(incidentID) || !investigationIDPathPattern.MatchString(investigationID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id or investigation_id")
		return
	}
	rec, err := s.investigationSvc.GetInvestigation(r.Context(), incidentID, investigationID)
	if err != nil {
		s.writeInvestigationError(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, investigationDetailResponse{
		SchemaVersion: apiSchemaVersion,
		Investigation: toInvestigationDTO(rec),
	})
}

func (s *Server) writeInvestigationError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, investigation.ErrAuthorizationRequired):
		s.writeError(w, r, http.StatusConflict, "authorization_required", "explicit operator authorization is required for a new investigation revision")
	case errors.Is(err, postgres.ErrConflict):
		s.writeError(w, r, http.StatusConflict, "investigation_active", "an investigation is already active for this anomaly episode")
	case errors.Is(err, investigation.ErrLeaseExpired), errors.Is(err, investigation.ErrStaleOwner), errors.Is(err, postgres.ErrStaleVersion):
		s.writeError(w, r, http.StatusConflict, "lease_conflict", "investigation lease expired or ownership changed")
	case errors.Is(err, postgres.ErrNotFound), errors.Is(err, investigatorclient.ErrNotFound):
		s.writeError(w, r, http.StatusNotFound, "not_found", "incident, opening event, or investigation was not found")
	case errors.Is(err, postgres.ErrInvalidInput), errors.Is(err, investigation.ErrInvalid), errors.Is(err, investigatorclient.ErrBadRequest):
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid investigation request or evidence digest")
	case errors.Is(err, investigatorclient.ErrNotConfigured), errors.Is(err, investigatorclient.ErrUnavailable), errors.Is(err, postgres.ErrStorageUnavailable):
		s.writeError(w, r, http.StatusServiceUnavailable, "investigator_unavailable", "investigation service or storage is unavailable")
	default:
		s.logger.Error("investigation endpoint error", "path", r.URL.Path, "error", err.Error())
		s.writeError(w, r, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}
