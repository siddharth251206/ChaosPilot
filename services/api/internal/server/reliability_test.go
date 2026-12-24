package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/reliability"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

type fakeReliabilityReader struct {
	report reliability.Report
	err    error
	called bool
}

func (f *fakeReliabilityReader) GetEpisodeReliabilityReport(_ context.Context, _, _ string) (reliability.Report, error) {
	f.called = true
	return f.report, f.err
}

func TestReliabilityEndpointContractAndErrors(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	openID := "anom-" + strings.Repeat("a", 64)
	validURL := "/api/v1/incidents/inc-test-0001/reliability?opening_event_id=" + openID

	// 1. Disabled reader -> 503.
	srvDisabled, err := New(Options{ListenAddr: ":0", Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	rw := httptest.NewRecorder()
	srvDisabled.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, validURL, nil))
	if rw.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled: got %d, want 503", rw.Code)
	}

	// 2. Method enforcement: POST -> 405 with Allow: GET, HEAD.
	reason := "unavailable_in_unit_fixture"
	tsReason := "external_ground_truth_not_persisted"
	reader := &fakeReliabilityReader{
		report: reliability.Report{
			SchemaVersion:     reliability.SchemaVersionV1,
			GeneratedAt:       time.Date(2026, 12, 24, 17, 15, 0, 0, time.UTC),
			SnapshotIsolation: reliability.SnapshotIsolation,
			Incident: reliability.IncidentSection{
				IncidentID: "inc-test-0001", Service: "order-service", Status: "OPEN",
				OpenedAt:  time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC),
				UpdatedAt: time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC), Version: 1,
			},
			Anomaly: reliability.AnomalySection{
				OpeningEventID: openID, RuleID: "http_p95_latency",
				ConfirmedAt:          time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC),
				BreachConfirmationMS: reliability.DurationMS{UnavailableReason: &reason},
				ActiveDurationMS:     reliability.DurationMS{UnavailableReason: &reason},
			},
			Investigations:              []reliability.InvestigationEntry{},
			UnlinkedDispatchJobs:        []reliability.DispatchEntry{},
			UnmatchedLinkedDispatchJobs: []reliability.DispatchEntry{},
			Recoveries:                  []reliability.RecoveryEntry{},
			ExternalGroundTruth: reliability.ExternalGroundTruth{
				FaultInjectedAt: reliability.TimestampRFC3339{UnavailableReason: &tsReason},
				TTDMS:           reliability.DurationMS{UnavailableReason: &reason},
				TTRMS:           reliability.DurationMS{UnavailableReason: &reason},
				MTTDMS:          reliability.DurationMS{UnavailableReason: &reason},
				MTTRMS:          reliability.DurationMS{UnavailableReason: &reason},
			},
			Disclaimers: []string{"synthetic test"},
		},
	}
	srv, err := New(Options{ListenAddr: ":0", Logger: logger, ReliabilityReader: reader})
	if err != nil {
		t.Fatal(err)
	}

	rw = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodPost, validURL, nil))
	if rw.Code != http.StatusMethodNotAllowed || rw.Header().Get("Allow") != "GET, HEAD" || reader.called {
		t.Fatalf("POST: got code=%d Allow=%q called=%v", rw.Code, rw.Header().Get("Allow"), reader.called)
	}

	// 3. Invalid / missing / unknown query params -> 400.
	for _, badURL := range []string{
		"/api/v1/incidents/inc-test-0001/reliability",
		"/api/v1/incidents/inc-test-0001/reliability?opening_event_id=not-an-event",
		validURL + "&extra=1",
	} {
		rw = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, badURL, nil))
		if rw.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d, want 400", badURL, rw.Code)
		}
	}

	// 4. Valid GET -> 200 JSON; HEAD -> 200 empty body.
	rw = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, validURL, nil))
	if rw.Code != http.StatusOK {
		t.Fatalf("GET: got %d (%s)", rw.Code, rw.Body.String())
	}
	var got reliability.Report
	if err := json.Unmarshal(rw.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if got.SchemaVersion != "1.0" || got.SnapshotIsolation != "repeatable_read_only" {
		t.Fatalf("unexpected envelope: %+v", got)
	}

	rw = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodHead, validURL, nil))
	if rw.Code != http.StatusOK || rw.Body.Len() != 0 {
		t.Fatalf("HEAD: got code=%d body_len=%d", rw.Code, rw.Body.Len())
	}

	// 5. Not found -> 404; storage unavailable -> 503.
	srv404, _ := New(Options{ListenAddr: ":0", Logger: logger, ReliabilityReader: &fakeReliabilityReader{err: postgres.ErrNotFound}})
	rw = httptest.NewRecorder()
	srv404.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, validURL, nil))
	if rw.Code != http.StatusNotFound {
		t.Fatalf("not found: got %d, want 404", rw.Code)
	}

	srv503, _ := New(Options{ListenAddr: ":0", Logger: logger, ReliabilityReader: &fakeReliabilityReader{err: postgres.ErrStorageUnavailable}})
	rw = httptest.NewRecorder()
	srv503.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, validURL, nil))
	if rw.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable: got %d, want 503", rw.Code)
	}
}
