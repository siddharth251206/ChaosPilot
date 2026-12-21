package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

type fakeIncidentReader struct {
	incidents map[string]incident.Incident
	anomalies map[string][]postgres.AnomalyEpisode
	events    map[string][]postgres.AuditEvent
	err       error
}

func newFakeReader() *fakeIncidentReader {
	return &fakeIncidentReader{
		incidents: make(map[string]incident.Incident),
		anomalies: make(map[string][]postgres.AnomalyEpisode),
		events:    make(map[string][]postgres.AuditEvent),
	}
}

func (f *fakeIncidentReader) ListIncidents(ctx context.Context, filter postgres.ListIncidentsFilter) (postgres.ListIncidentsPage, error) {
	if err := ctx.Err(); err != nil {
		return postgres.ListIncidentsPage{}, err
	}
	if f.err != nil {
		return postgres.ListIncidentsPage{}, f.err
	}
	limit, err := postgres.NormalizePageLimit(filter.Limit)
	if err != nil {
		return postgres.ListIncidentsPage{}, err
	}
	var cur postgres.Cursor
	hasCur := filter.Cursor != ""
	if hasCur {
		cur, err = postgres.DecodeCursor(filter.Cursor)
		if err != nil {
			return postgres.ListIncidentsPage{}, err
		}
	}

	var all []postgres.IncidentSummary
	for _, inc := range f.incidents {
		if filter.Service != "" && inc.Service != filter.Service {
			continue
		}
		if filter.Status != "" && inc.Status != filter.Status {
			continue
		}
		if hasCur {
			if inc.OpenedAt.After(cur.Timestamp) || (inc.OpenedAt.Equal(cur.Timestamp) && inc.IncidentID >= cur.ID) {
				continue
			}
		}
		eps := f.anomalies[inc.IncidentID]
		active := 0
		for _, ep := range eps {
			if ep.ClearedAt == nil {
				active++
			}
		}
		all = append(all, postgres.IncidentSummary{
			SchemaVersion:      inc.SchemaVersion,
			IncidentID:         inc.IncidentID,
			Service:            inc.Service,
			Status:             inc.Status,
			OpenedAt:           inc.OpenedAt,
			UpdatedAt:          inc.UpdatedAt,
			ResolvedAt:         inc.ResolvedAt,
			EscalatedAt:        inc.EscalatedAt,
			EscalationReason:   inc.EscalationReason,
			Version:            inc.Version,
			ActiveAnomalyCount: active,
			TotalAnomalyCount:  len(eps),
		})
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].OpenedAt.Equal(all[j].OpenedAt) {
			return all[i].OpenedAt.After(all[j].OpenedAt)
		}
		return all[i].IncidentID > all[j].IncidentID
	})

	var next string
	if len(all) > limit {
		all = all[:limit]
		last := all[len(all)-1]
		next = postgres.EncodeCursor(last.OpenedAt, last.IncidentID)
	}
	if all == nil {
		all = []postgres.IncidentSummary{}
	}
	return postgres.ListIncidentsPage{Items: all, Limit: limit, NextCursor: next}, nil
}

func (f *fakeIncidentReader) GetIncident(ctx context.Context, incidentID string) (incident.Incident, error) {
	if err := ctx.Err(); err != nil {
		return incident.Incident{}, err
	}
	if f.err != nil {
		return incident.Incident{}, f.err
	}
	inc, ok := f.incidents[incidentID]
	if !ok {
		return incident.Incident{}, postgres.ErrNotFound
	}
	return inc.Clone(), nil
}

func (f *fakeIncidentReader) ListIncidentAnomalies(ctx context.Context, incidentID string, limit int, cursor string) (postgres.ListAnomaliesPage, error) {
	if err := ctx.Err(); err != nil {
		return postgres.ListAnomaliesPage{}, err
	}
	if f.err != nil {
		return postgres.ListAnomaliesPage{}, f.err
	}
	if _, ok := f.incidents[incidentID]; !ok {
		return postgres.ListAnomaliesPage{}, postgres.ErrNotFound
	}
	limit, err := postgres.NormalizePageLimit(limit)
	if err != nil {
		return postgres.ListAnomaliesPage{}, err
	}
	var cur postgres.Cursor
	hasCur := cursor != ""
	if hasCur {
		cur, err = postgres.DecodeCursor(cursor)
		if err != nil {
			return postgres.ListAnomaliesPage{}, err
		}
	}
	var rows []postgres.AnomalyEpisode
	for _, ep := range f.anomalies[incidentID] {
		if hasCur && (ep.OpenedAt.Before(cur.Timestamp) || (ep.OpenedAt.Equal(cur.Timestamp) && ep.OpeningEventID <= cur.ID)) {
			continue
		}
		rows = append(rows, ep)
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].OpenedAt.Equal(rows[j].OpenedAt) {
			return rows[i].OpenedAt.Before(rows[j].OpenedAt)
		}
		return rows[i].OpeningEventID < rows[j].OpeningEventID
	})
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = postgres.EncodeCursor(last.OpenedAt, last.OpeningEventID)
	}
	if rows == nil {
		rows = []postgres.AnomalyEpisode{}
	}
	return postgres.ListAnomaliesPage{Items: rows, Limit: limit, NextCursor: next}, nil
}

func (f *fakeIncidentReader) ListIncidentEvents(ctx context.Context, incidentID string, limit int, cursor string) (postgres.ListEventsPage, error) {
	if err := ctx.Err(); err != nil {
		return postgres.ListEventsPage{}, err
	}
	if f.err != nil {
		return postgres.ListEventsPage{}, f.err
	}
	if _, ok := f.incidents[incidentID]; !ok {
		return postgres.ListEventsPage{}, postgres.ErrNotFound
	}
	limit, err := postgres.NormalizePageLimit(limit)
	if err != nil {
		return postgres.ListEventsPage{}, err
	}
	var cur postgres.Cursor
	hasCur := cursor != ""
	if hasCur {
		cur, err = postgres.DecodeCursor(cursor)
		if err != nil {
			return postgres.ListEventsPage{}, err
		}
	}
	var rows []postgres.AuditEvent
	for _, ev := range f.events[incidentID] {
		if hasCur && (ev.RecordedAt.Before(cur.Timestamp) || (ev.RecordedAt.Equal(cur.Timestamp) && ev.EventID <= cur.ID)) {
			continue
		}
		rows = append(rows, ev)
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].RecordedAt.Equal(rows[j].RecordedAt) {
			return rows[i].RecordedAt.Before(rows[j].RecordedAt)
		}
		return rows[i].EventID < rows[j].EventID
	})
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = postgres.EncodeCursor(last.RecordedAt, last.EventID)
	}
	if rows == nil {
		rows = []postgres.AuditEvent{}
	}
	return postgres.ListEventsPage{Items: rows, Limit: limit, NextCursor: next}, nil
}

func newTestServerWithReader(t *testing.T, reader IncidentReader) *Server {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv, err := New(Options{
		ListenAddr:      "127.0.0.1:0",
		ServiceName:     "chaospilot-api",
		Version:         "0.1.0-test",
		ShutdownTimeout: 2 * time.Second,
		Logger:          logger,
		IncidentReader:  reader,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return srv
}

func seedExp013Fixture(f *fakeIncidentReader) (string, string, string) {
	t1 := time.Date(2026, 12, 20, 19, 12, 18, 365982000, time.UTC)
	t2 := time.Date(2026, 12, 20, 19, 12, 28, 366253000, time.UTC)
	tClr := time.Date(2026, 12, 20, 19, 14, 57, 929390000, time.UTC)
	incID := "inc-ceecf6d702b7435874fe2769cdadbaa2"
	eLat := "anom-a71f053f901efad03de2c884854caa63ba014310e2adadbad84bd411e242535a"
	eErr := "anom-c75ed54ecbdec1c887252da0d199705413dbbd8fdc06e4d618d4e7184283bec6"
	cLat := "anom-19f32c398f4eb74e1ba1dec0df46ffb9ce5b4e176a0efa5f71e7f3eec02b5c29"
	cErr := "anom-b050edb83cf1be99c2dd58c823c201b84da7eaf31868c572296450642b4e929c"

	f.incidents[incID] = incident.Incident{
		SchemaVersion:   "1.0",
		IncidentID:      incID,
		Service:         "order-service",
		Status:          incident.StatusOpen,
		OpenedAt:        t1,
		UpdatedAt:       tClr,
		TriggerEventIDs: []string{eLat, eErr},
		Version:         4,
	}
	f.anomalies[incID] = []postgres.AnomalyEpisode{
		{IncidentID: incID, RuleID: detection.RuleHighLatencyP95, OpeningEventID: eLat, ClearingEventID: &cLat, OpenedAt: t1, ClearedAt: &tClr},
		{IncidentID: incID, RuleID: detection.RuleHighErrorRatio5xx, OpeningEventID: eErr, ClearingEventID: &cErr, OpenedAt: t2, ClearedAt: &tClr},
	}
	// Include an unexpected key in payload to test sanitization on read.
	f.events[incID] = []postgres.AuditEvent{
		{EventID: eLat, IncidentID: incID, EventType: "anomaly_opened", SourceAnomalyEventID: &eLat, RecordedAt: t1, Payload: json.RawMessage(`{"schema_version":"1.0","rule_id":"http_p95_latency","service":"order-service","unexpected_internal_field":"should-be-stripped"}`)},
		{EventID: eErr, IncidentID: incID, EventType: "anomaly_opened", SourceAnomalyEventID: &eErr, RecordedAt: t2, Payload: json.RawMessage(`{"schema_version":"1.0","rule_id":"http_error_ratio_5xx","service":"order-service"}`)},
		// Deliberate equal timestamp to verify deterministic event_id tie-breaker pagination.
		{EventID: cLat, IncidentID: incID, EventType: "anomaly_cleared", SourceAnomalyEventID: &cLat, RecordedAt: tClr, Payload: json.RawMessage(`{"schema_version":"1.0","rule_id":"http_p95_latency","reason":"ok"}`)},
		{EventID: cErr, IncidentID: incID, EventType: "anomaly_cleared", SourceAnomalyEventID: &cErr, RecordedAt: tClr, Payload: json.RawMessage(`{"schema_version":"1.0","rule_id":"http_error_ratio_5xx","reason":"ok"}`)},
	}
	return incID, eLat, eErr
}

func TestIncidentEndpointsEmptyAndPopulatedAndPagination(t *testing.T) {
	t.Parallel()

	// Empty list returns 200 with [] (never null or error).
	emptySrv := newTestServerWithReader(t, newFakeReader())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil)
	rec := httptest.NewRecorder()
	emptySrv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty list status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertJSONContentType(t, rec.Header())
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("expected non-null empty items array, got %s", rec.Body.String())
	}

	reader := newFakeReader()
	incID, _, _ := seedExp013Fixture(reader)
	// Add two more incidents with tied timestamps for multi-page list verification.
	tied := time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC)
	reader.incidents["inc-tied-00000001"] = incident.Incident{SchemaVersion: "1.0", IncidentID: "inc-tied-00000001", Service: "payment-service", Status: incident.StatusResolved, OpenedAt: tied, UpdatedAt: tied, ResolvedAt: &tied, Version: 6, TriggerEventIDs: []string{"anom-" + strings.Repeat("1", 64)}}
	reader.incidents["inc-tied-00000002"] = incident.Incident{SchemaVersion: "1.0", IncidentID: "inc-tied-00000002", Service: "payment-service", Status: incident.StatusResolved, OpenedAt: tied, UpdatedAt: tied, ResolvedAt: &tied, Version: 6, TriggerEventIDs: []string{"anom-" + strings.Repeat("2", 64)}}

	srv := newTestServerWithReader(t, reader)

	// Paginate all 3 incidents with limit=2 across 2 pages.
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/v1/incidents?limit=2", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("list p1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var p1 incidentsListResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &p1); err != nil {
		t.Fatalf("decode p1: %v", err)
	}
	if len(p1.Items) != 2 || p1.NextCursor == "" || p1.Items[0].IncidentID != incID {
		t.Fatalf("unexpected p1: %+v", p1)
	}

	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/incidents?limit=2&cursor="+url.QueryEscape(p1.NextCursor), nil))
	var p2 incidentsListResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &p2); err != nil {
		t.Fatalf("decode p2: %v", err)
	}
	if len(p2.Items) != 1 || p2.NextCursor != "" || p2.Items[0].IncidentID != "inc-tied-00000001" {
		t.Fatalf("unexpected p2: %+v", p2)
	}

	// Service & status filter.
	recF := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recF, httptest.NewRequest(http.MethodGet, "/api/v1/incidents?service=payment-service&status=RESOLVED", nil))
	var pf incidentsListResponse
	if err := json.Unmarshal(recF.Body.Bytes(), &pf); err != nil || len(pf.Items) != 2 {
		t.Fatalf("filtered list: %+v err=%v", pf, err)
	}

	// Detail endpoint + HEAD parity.
	recD := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recD, httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+incID, nil))
	if recD.Code != http.StatusOK || !strings.Contains(recD.Body.String(), incID) {
		t.Fatalf("detail: code=%d body=%s", recD.Code, recD.Body.String())
	}
	recH := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recH, httptest.NewRequest(http.MethodHead, "/api/v1/incidents/"+incID, nil))
	if recH.Code != http.StatusOK || recH.Body.Len() != 0 {
		t.Fatalf("HEAD detail: code=%d len=%d", recH.Code, recH.Body.Len())
	}

	// Anomalies pagination.
	recA := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recA, httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+incID+"/anomalies?limit=1", nil))
	var pa incidentAnomaliesResponse
	if err := json.Unmarshal(recA.Body.Bytes(), &pa); err != nil || len(pa.Items) != 1 || pa.NextCursor == "" {
		t.Fatalf("anomalies p1: %+v err=%v", pa, err)
	}

	// Events pagination + payload sanitization (unexpected_internal_field stripped) + tied timestamp order.
	recE := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recE, httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+incID+"/events?limit=10", nil))
	if recE.Code != http.StatusOK {
		t.Fatalf("events code=%d body=%s", recE.Code, recE.Body.String())
	}
	if strings.Contains(recE.Body.String(), "unexpected_internal_field") {
		t.Fatalf("unexpected payload key leaked in response: %s", recE.Body.String())
	}
	var pe incidentEventsResponse
	if err := json.Unmarshal(recE.Body.Bytes(), &pe); err != nil || len(pe.Items) != 4 {
		t.Fatalf("events decode: len=%d err=%v", len(pe.Items), err)
	}
	if pe.Items[2].EventID >= pe.Items[3].EventID {
		t.Fatalf("tied timestamp events not ordered by event_id: %s >= %s", pe.Items[2].EventID, pe.Items[3].EventID)
	}
}

func TestIncidentEndpointValidationErrorsAndSecurity(t *testing.T) {
	t.Parallel()

	reader := newFakeReader()
	incID, _, _ := seedExp013Fixture(reader)
	srv := newTestServerWithReader(t, reader)

	badRequests := []struct {
		name   string
		method string
		target string
		want   int
	}{
		{"POST list rejected 405", http.MethodPost, "/api/v1/incidents", http.StatusMethodNotAllowed},
		{"DELETE detail rejected 405", http.MethodDelete, "/api/v1/incidents/" + incID, http.StatusMethodNotAllowed},
		{"PATCH anomalies rejected 405", http.MethodPatch, "/api/v1/incidents/" + incID + "/anomalies", http.StatusMethodNotAllowed},
		{"PUT events rejected 405", http.MethodPut, "/api/v1/incidents/" + incID + "/events", http.StatusMethodNotAllowed},
		{"invalid limit zero", http.MethodGet, "/api/v1/incidents?limit=0", http.StatusBadRequest},
		{"invalid limit 101", http.MethodGet, "/api/v1/incidents?limit=101", http.StatusBadRequest},
		{"invalid limit alpha", http.MethodGet, "/api/v1/incidents?limit=abc", http.StatusBadRequest},
		{"invalid cursor", http.MethodGet, "/api/v1/incidents?cursor=not-a-cursor", http.StatusBadRequest},
		{"invalid status", http.MethodGet, "/api/v1/incidents?status=CLOSED", http.StatusBadRequest},
		{"sql injection in service", http.MethodGet, "/api/v1/incidents?service=" + url.QueryEscape("order-service' OR '1'='1"), http.StatusBadRequest},
		{"unknown query param", http.MethodGet, "/api/v1/incidents?sql=SELECT+1", http.StatusBadRequest},
		{"duplicate query param", http.MethodGet, "/api/v1/incidents?limit=5&limit=10", http.StatusBadRequest},
		{"invalid incident_id format", http.MethodGet, "/api/v1/incidents/bad-id", http.StatusBadRequest},
		{"unknown incident_id 404", http.MethodGet, "/api/v1/incidents/inc-missing-999999", http.StatusNotFound},
		{"unknown incident anomalies 404", http.MethodGet, "/api/v1/incidents/inc-missing-999999/anomalies", http.StatusNotFound},
		{"unknown incident events 404", http.MethodGet, "/api/v1/incidents/inc-missing-999999/events", http.StatusNotFound},
		{"detail rejects query param", http.MethodGet, "/api/v1/incidents/" + incID + "?extra=1", http.StatusBadRequest},
	}
	for _, tc := range badRequests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, httptest.NewRequest(tc.method, tc.target, nil))
			if rec.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
			assertJSONContentType(t, rec.Header())
		})
	}
}

func TestIncidentEndpointPersistenceDisabledUnavailableAndSanitized500(t *testing.T) {
	t.Parallel()

	// Persistence disabled -> 503.
	disabledSrv := newTestServerWithReader(t, nil)
	rec := httptest.NewRecorder()
	disabledSrv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"persistence_disabled"`) {
		t.Fatalf("disabled: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Storage unavailable -> 503.
	unavail := newFakeReader()
	unavail.err = postgres.ErrStorageUnavailable
	unavailSrv := newTestServerWithReader(t, unavail)
	rec = httptest.NewRecorder()
	unavailSrv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"storage_unavailable"`) {
		t.Fatalf("unavailable: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Request cancellation -> 503.
	cancelSrv := newTestServerWithReader(t, newFakeReader())
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	creq := httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil).WithContext(cctx)
	rec = httptest.NewRecorder()
	cancelSrv.Handler().ServeHTTP(rec, creq)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("canceled: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Unexpected error -> 500 with sanitized message (no SQL/credential leak).
	boom := newFakeReader()
	boom.err = errors.New("pq: password authentication failed for user secret_dsn")
	boomSrv := newTestServerWithReader(t, boom)
	rec = httptest.NewRecorder()
	boomSrv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("500: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret_dsn") || strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("internal error leaked details: %s", rec.Body.String())
	}
}
