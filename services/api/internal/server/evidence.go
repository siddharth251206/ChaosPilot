package server

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/evidence"
)

var openingEventIDQueryPattern = regexp.MustCompile(`^anom-[0-9a-f]{64}$`)

// EvidenceProvider builds deterministic, episode-scoped diagnostic evidence snapshots.
// Injected through server.Options so HTTP tests can use deterministic fakes.
type EvidenceProvider interface {
	Collect(ctx context.Context, incidentID, openingEventID string) (evidence.Snapshot, error)
}

func (s *Server) handleGetIncidentEvidence(w http.ResponseWriter, r *http.Request) {
	if s.evidenceProvider == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "evidence_unavailable", "diagnostic evidence collection is not enabled")
		return
	}

	incID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id format")
		return
	}

	q := r.URL.Query()
	if err := rejectUnknownParams(q, "opening_event_id"); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	openingEventID, err := singleParam(q, "opening_event_id")
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if !openingEventIDQueryPattern.MatchString(openingEventID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "opening_event_id must be a valid anom-<64 hex> identifier")
		return
	}

	snap, err := s.evidenceProvider.Collect(r.Context(), incID, openingEventID)
	if err != nil {
		s.writeEvidenceError(w, r, err)
		return
	}

	s.writeJSON(w, r, http.StatusOK, snap)
}

func (s *Server) writeEvidenceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, evidence.ErrNotFound):
		s.writeError(w, r, http.StatusNotFound, "not_found", "incident or anomaly opening event was not found")
	case errors.Is(err, evidence.ErrInvalidInput):
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid evidence request parameter")
	case errors.Is(err, evidence.ErrStorageUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Warn("diagnostic evidence storage unavailable", "error", err.Error())
		s.writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", "incident storage is temporarily unavailable")
	default:
		s.logger.Error("unexpected diagnostic evidence error", "error", err.Error())
		s.writeError(w, r, http.StatusInternalServerError, "internal_error", "an internal error occurred")
	}
}
