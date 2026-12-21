package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/evidence"
)

type fakeEvidenceProvider struct {
	snap evidence.Snapshot
	err  error
}

func (f *fakeEvidenceProvider) Collect(_ context.Context, incID, openingID string) (evidence.Snapshot, error) {
	if f.err != nil {
		return evidence.Snapshot{}, f.err
	}
	s := f.snap
	s.IncidentID = incID
	s.OpeningEventID = openingID
	return s, nil
}

func TestGetIncidentEvidenceEndpoint(t *testing.T) {
	incID := "inc-ceecf6d702b7435874fe2769cdadbaa2"
	openID := "anom-" + strings.Repeat("a", 64)
	baseSnap := evidence.Snapshot{
		SchemaVersion:  "1.0",
		SnapshotID:     "evid-" + strings.Repeat("b", 64),
		CollectedAt:    time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
		CoverageStatus: evidence.CoverageComplete,
		CoverageNote:   "all queries executed",
	}

	testLogger := func() *slog.Logger {
		return slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	srv, err := New(Options{
		ListenAddr:       "127.0.0.1:0",
		Logger:           testLogger(),
		EvidenceProvider: &fakeEvidenceProvider{snap: baseSnap},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// GET 200.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+incID+"/evidence?opening_event_id="+openID, nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var got evidence.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.IncidentID != incID || got.OpeningEventID != openID || got.CoverageStatus != evidence.CoverageComplete {
		t.Fatalf("unexpected snapshot: %+v", got)
	}

	// HEAD 200 empty body.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodHead, "/api/v1/incidents/"+incID+"/evidence?opening_event_id="+openID, nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD status=%d bodyLen=%d, want 200/0", rec.Code, rec.Body.Len())
	}

	// POST 405 with Allow header.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+incID+"/evidence?opening_event_id="+openID, nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST status=%d allow=%q, want 405/'GET, HEAD'", rec.Code, rec.Header().Get("Allow"))
	}

	// Validation rejections (400).
	badURLs := []string{
		"/api/v1/incidents/" + incID + "/evidence",
		"/api/v1/incidents/" + incID + "/evidence?opening_event_id=invalid",
		"/api/v1/incidents/" + incID + "/evidence?opening_event_id=" + openID + "&promql=up",
		"/api/v1/incidents/" + incID + "/evidence?opening_event_id=" + openID + "&start=2026-01-01T00:00:00Z",
		"/api/v1/incidents/" + incID + "/evidence?opening_event_id=" + openID + "&opening_event_id=" + openID,
		"/api/v1/incidents/bad-inc/evidence?opening_event_id=" + openID,
	}
	for _, u := range badURLs {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, u, nil)
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("url %s status=%d, want 400", u, rec.Code)
		}
	}

	// Error mappings.
	errCases := []struct {
		err        error
		wantStatus int
		wantLeak   string
	}{
		{evidence.ErrNotFound, http.StatusNotFound, ""},
		{evidence.ErrInvalidInput, http.StatusBadRequest, ""},
		{evidence.ErrStorageUnavailable, http.StatusServiceUnavailable, ""},
		{errors.New("secret postgres://user:pass@host/db"), http.StatusInternalServerError, "postgres://"},
	}
	for _, ec := range errCases {
		sErr, _ := New(Options{
			ListenAddr:       "127.0.0.1:0",
			Logger:           testLogger(),
			EvidenceProvider: &fakeEvidenceProvider{err: ec.err},
		})
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+incID+"/evidence?opening_event_id="+openID, nil)
		sErr.Handler().ServeHTTP(rec, req)
		if rec.Code != ec.wantStatus {
			t.Fatalf("err=%v status=%d, want %d", ec.err, rec.Code, ec.wantStatus)
		}
		if ec.wantLeak != "" && strings.Contains(rec.Body.String(), ec.wantLeak) {
			t.Fatalf("response leaked internal error detail: %s", rec.Body.String())
		}
	}

	// Nil provider -> 503.
	sNil, _ := New(Options{ListenAddr: "127.0.0.1:0", Logger: testLogger()})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+incID+"/evidence?opening_event_id="+openID, nil)
	sNil.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil provider status=%d, want 503", rec.Code)
	}
}
