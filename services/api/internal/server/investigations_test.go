package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

type fakeInvService struct {
	triggerFn func(ctx context.Context, req investigator.TriggerRequest) (investigator.TriggerOutcome, error)
	getFn     func(ctx context.Context, incID, invID string) (investigation.Record, error)
	listFn    func(ctx context.Context, filter postgres.ListInvestigationsFilter) (postgres.ListInvestigationsPage, error)
}

func (f *fakeInvService) Trigger(ctx context.Context, req investigator.TriggerRequest) (investigator.TriggerOutcome, error) {
	return f.triggerFn(ctx, req)
}
func (f *fakeInvService) GetInvestigation(ctx context.Context, incID, invID string) (investigation.Record, error) {
	return f.getFn(ctx, incID, invID)
}
func (f *fakeInvService) ListInvestigations(ctx context.Context, filter postgres.ListInvestigationsFilter) (postgres.ListInvestigationsPage, error) {
	return f.listFn(ctx, filter)
}

func sampleRecord(status investigation.Status) investigation.Record {
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	le := t0.Add(30 * time.Second)
	return investigation.Record{
		SchemaVersion:          "1.0",
		InvestigationID:        "inv-" + strings.Repeat("a", 32),
		IncidentID:             "inc-test-0001",
		OpeningEventID:         "anom-" + strings.Repeat("b", 64),
		LogicalScopeKey:        "lsk-" + strings.Repeat("c", 64),
		Revision:               1,
		AttemptNumber:          1,
		Status:                 status,
		SnapshotID:             "evid-" + strings.Repeat("d", 64),
		EvidenceContentDigest:  "sha256:" + strings.Repeat("e", 64),
		FrozenContextDigest:    "sha256:" + strings.Repeat("e", 64),
		PreparationCompletedAt: t0,
		PromptVersion:          "rca-v1.0",
		ProviderName:           "gemini",
		ConfiguredModel:        "gemini-test",
		ExecutionConfigDigest:  "sha256:" + strings.Repeat("f", 64),
		OwnerToken:             "own-SECRET-SHOULD-NEVER-LEAK-0000",
		LeaseExpiresAt:         &le,
		UncertaintyNotes:       []string{},
		RequestedAt:            t0,
		UpdatedAt:              t0,
		Version:                2,
	}
}

func TestInvestigationHTTPEndpoints(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	incID := "inc-test-0001"
	openID := "anom-" + strings.Repeat("b", 64)
	invID := "inv-" + strings.Repeat("a", 32)

	// 1. Disabled mode returns 503.
	disabledSrv, _ := New(Options{ListenAddr: ":0", Logger: logger})
	rr := httptest.NewRecorder()
	disabledSrv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+incID+"/investigations", strings.NewReader(`{"opening_event_id":"`+openID+`"}`)))
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled POST: got %d, want 503", rr.Code)
	}

	// 2. Enabled mode tests.
	svc := &fakeInvService{
		triggerFn: func(_ context.Context, req investigator.TriggerRequest) (investigator.TriggerOutcome, error) {
			if req.AuthorizationReason == "replayed" {
				return investigator.TriggerOutcome{Record: sampleRecord(investigation.StatusCompleted), Replayed: true}, nil
			}
			if req.AuthorizationReason == "uncertain" {
				return investigator.TriggerOutcome{Record: sampleRecord(investigation.StatusUncertain), Replayed: false}, nil
			}
			if req.AuthorizationReason == "active" {
				return investigator.TriggerOutcome{}, postgres.ErrConflict
			}
			if req.AuthorizationReason == "unauth" {
				return investigator.TriggerOutcome{}, investigation.ErrAuthorizationRequired
			}
			return investigator.TriggerOutcome{Record: sampleRecord(investigation.StatusCompleted), Replayed: false}, nil
		},
		getFn: func(_ context.Context, _, id string) (investigation.Record, error) {
			if id == invID {
				return sampleRecord(investigation.StatusCompleted), nil
			}
			return investigation.Record{}, postgres.ErrNotFound
		},
		listFn: func(_ context.Context, filter postgres.ListInvestigationsFilter) (postgres.ListInvestigationsPage, error) {
			return postgres.ListInvestigationsPage{Items: []investigation.Record{sampleRecord(investigation.StatusCompleted)}, Limit: filter.Limit}, nil
		},
	}
	srv, err := New(Options{ListenAddr: ":0", Logger: logger, InvestigationSvc: svc, TriggerTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	// POST 201 + NEVER leaks owner_token or lease_expires_at.
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+incID+"/investigations", strings.NewReader(`{"opening_event_id":"`+openID+`"}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST 201: got %d body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "owner_token") || strings.Contains(rr.Body.String(), "lease_expires_at") || strings.Contains(rr.Body.String(), "SECRET-SHOULD-NEVER-LEAK") {
		t.Fatalf("response leaked internal fencing fields: %s", rr.Body.String())
	}

	// POST replay -> 200.
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+incID+"/investigations", strings.NewReader(`{"opening_event_id":"`+openID+`","authorize_new_revision":true,"authorization_reason":"replayed"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("replay POST: got %d, want 200", rr.Code)
	}

	// POST uncertain -> 502 with sanitized persisted record.
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+incID+"/investigations", strings.NewReader(`{"opening_event_id":"`+openID+`","authorize_new_revision":true,"authorization_reason":"uncertain"}`)))
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("uncertain POST: got %d, want 502", rr.Code)
	}

	// POST conflict & auth required -> 409.
	for _, reason := range []string{"active", "unauth"} {
		rr = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+incID+"/investigations", strings.NewReader(`{"opening_event_id":"`+openID+`","authorize_new_revision":true,"authorization_reason":"`+reason+`"}`)))
		if rr.Code != http.StatusConflict {
			t.Fatalf("%s POST: got %d, want 409", reason, rr.Code)
		}
	}

	// POST unknown field & trailing JSON -> 400.
	for _, bad := range []string{
		`{"opening_event_id":"` + openID + `","extra":1}`,
		`{"opening_event_id":"` + openID + `"}{}`,
		`{"opening_event_id":"bad"}`,
	} {
		rr = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+incID+"/investigations", strings.NewReader(bad)))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("bad body %s: got %d, want 400", bad, rr.Code)
		}
	}

	// DELETE collection -> 405 Allow GET, HEAD, POST.
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/v1/incidents/"+incID+"/investigations", nil))
	if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != "GET, HEAD, POST" {
		t.Fatalf("DELETE collection: code=%d allow=%q", rr.Code, rr.Header().Get("Allow"))
	}

	// GET list + HEAD item.
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+incID+"/investigations?limit=1", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET list: %d %s", rr.Code, rr.Body.String())
	}
	var listResp investigationsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &listResp); err != nil || len(listResp.Items) != 1 {
		t.Fatalf("decode list: %v %+v", err, listResp)
	}
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodHead, "/api/v1/incidents/"+incID+"/investigations/"+invID, nil))
	if rr.Code != http.StatusOK || rr.Body.Len() != 0 {
		t.Fatalf("HEAD item: code=%d body_len=%d", rr.Code, rr.Body.Len())
	}
}
