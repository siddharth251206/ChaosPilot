package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/reliability"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

// ReliabilityReader provides read-only access to per-episode reliability reports.
type ReliabilityReader interface {
	GetEpisodeReliabilityReport(ctx context.Context, incidentID, openingEventID string) (reliability.Report, error)
}

func (s *Server) handleGetIncidentReliability(w http.ResponseWriter, r *http.Request) {
	if s.reliabilityReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "reliability_unavailable", "incident reliability reporting is disabled")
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

	rep, err := s.reliabilityReader.GetEpisodeReliabilityReport(r.Context(), incID, openingEventID)
	if err != nil {
		s.writeReliabilityError(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, rep)
}

func (s *Server) writeReliabilityError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, postgres.ErrNotFound):
		s.writeError(w, r, http.StatusNotFound, "not_found", "incident or anomaly opening event was not found")
	case errors.Is(err, postgres.ErrInvalidInput):
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid reliability report parameter")
	case errors.Is(err, postgres.ErrStorageUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Warn("reliability report storage unavailable", "error", err.Error())
		s.writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", "incident storage is temporarily unavailable")
	default:
		s.logger.Error("unexpected reliability report error", "error", err.Error())
		s.writeError(w, r, http.StatusInternalServerError, "internal_error", "an internal error occurred")
	}
}
