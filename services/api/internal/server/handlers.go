package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

type statusResponse struct {
	Status string `json:"status"`
}

type infoResponse struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Status  string `json:"status"`
}

type errorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusOK, statusResponse{Status: "alive"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if !s.IsReady() {
		s.writeJSON(w, r, http.StatusServiceUnavailable, statusResponse{Status: "not_ready"})
		return
	}
	s.writeJSON(w, r, http.StatusOK, statusResponse{Status: "ready"})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusOK, infoResponse{
		Service: s.serviceName,
		Version: s.version,
		Status:  "ok",
	})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusNotFound, errorResponse{
		Error:   "not_found",
		Message: fmt.Sprintf("route %s was not found", r.URL.Path),
	})
}

func (s *Server) allowGETOrHEAD(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			s.writeJSON(w, r, http.StatusMethodNotAllowed, errorResponse{
				Error:   "method_not_allowed",
				Message: fmt.Sprintf("method %s is not allowed on %s", r.Method, r.URL.Path),
			})
			return
		}
		next(w, r)
	}
}

func (s *Server) writeJSON(w http.ResponseWriter, r *http.Request, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		s.logger.Error("failed to encode json response", "error", err)
		fallback := []byte(`{"error":"internal_error","message":"failed to encode response"}` + "\n")
		s.writePreparedJSON(w, r, http.StatusInternalServerError, fallback)
		return
	}

	body = append(body, '\n')
	s.writePreparedJSON(w, r, status, body)
}

func (s *Server) writePreparedJSON(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r != nil && r.Method == http.MethodHead {
		return
	}
	if _, err := w.Write(body); err != nil {
		s.logger.Error("failed to write http response", "error", err)
	}
}
