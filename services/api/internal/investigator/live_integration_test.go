package investigator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/server"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func openLiveOrchDB(t *testing.T) (*postgres.DB, *postgres.Repository) {
	t.Helper()
	if os.Getenv("CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS") != "1" {
		t.Skip("skipping live PostgreSQL orchestration test; set CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS=1")
	}
	dbName := strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGDATABASE"))
	if dbName == "" || dbName == "chaospilot" {
		t.Fatalf("refusing to run integration test against database %q", dbName)
	}
	dsn := postgres.BuildDSN(
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGHOST")),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGPORT")),
		dbName,
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGUSER")),
		os.Getenv("CHAOSPILOT_TEST_PGPASSWORD"),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGSSLMODE")),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := postgres.Open(ctx, postgres.Config{DSN: dsn, MaxConns: 5})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	repo, err := postgres.NewRepository(db)
	if err != nil {
		db.Close()
		t.Fatalf("new repo: %v", err)
	}
	return db, repo
}

func TestLiveOrchestrationEndToEnd(t *testing.T) {
	db, repo := openLiveOrchDB(t)
	defer db.Close()

	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)

	obs := 1.351923076923077
	ev, err := incident.FromTransitionEvent(detection.TransitionEvent{
		Type:             detection.EventAnomalyOpened,
		Service:          "order-service",
		RuleID:           detection.RuleHighLatencyP95,
		FirstObservedAt:  t0,
		ConfirmedAt:      t0.Add(10 * time.Second),
		Observed:         &obs,
		Threshold:        0.5,
		Unit:             telemetry.UnitSeconds,
		ConsecutiveCount: 3,
		Reason:           "latency_threshold_exceeded",
	})
	if err != nil {
		t.Fatalf("NewAnomalyEvent: %v", err)
	}
	inc, _, err := repo.CreateIncident(ctx, "inc-liveorch-0001", ev)
	if err != nil {
		t.Fatalf("CreateIncident: %v", err)
	}

	snapID := "evid-" + strings.Repeat("b", 64)
	citID := "cit-" + strings.Repeat("c", 64)
	canonical := `{"configured_topology":{"services":["order-service","payment-service"]},"derived_metric_summaries":[{"bounded_samples":[{"quality":"valid","timestamp":"2026-12-21T14:00:10Z","value":1.351923076923077}],"citation_id":"` + citID + `","query_id":"http_p95_latency","status":"valid","summary":{"first_timestamp":"2026-12-21T14:00:10Z","first_value":1.351923076923077,"last_timestamp":"2026-12-21T14:00:10Z","last_value":1.351923076923077,"max":1.351923076923077,"mean":1.351923076923077,"min":1.351923076923077}}],"incident_id":"` + inc.IncidentID + `","observed_facts":[],"opening_event_id":"` + ev.EventID + `","schema_version":"1.0","snapshot_id":"` + snapID + `"}`
	digestBytes, _ := json.Marshal(struct {
		S string
	}{})
	_ = digestBytes
	// Compute SHA-256 via stdlib helper inside investigation package indirectly or directly:
	sum := sha256Hex(canonical)
	digest := "sha256:" + sum

	var mode atomic.Value
	mode.Store("slow_ok")
	var execCalls atomic.Int32
	inExec := make(chan struct{}, 4)

	pySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/investigations/prepare":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version":          "1.0",
				"mode":                    "prepare_only",
				"evidence_content_digest": digest,
				"frozen_context_json":     canonical,
			})
		case "/api/v1/investigations/execute-frozen":
			execCalls.Add(1)
			select {
			case inExec <- struct{}{}:
			default:
			}
			cur := mode.Load().(string)
			if cur == "slow_ok" {
				time.Sleep(150 * time.Millisecond)
			}
			if cur == "timeout" {
				time.Sleep(500 * time.Millisecond)
				return
			}
			if cur == "bad_proposal" {
				_ = json.NewEncoder(w).Encode(validResult(inc.IncidentID, ev.EventID, snapID, "cit-"+strings.Repeat("9", 64), digest))
				return
			}
			_ = json.NewEncoder(w).Encode(validResult(inc.IncidentID, ev.EventID, snapID, citID, digest))
		}
	}))
	defer pySrv.Close()

	cli, err := investigatorclient.New(pySrv.URL, 250*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	orch, err := investigator.New(repo, cli, investigator.Config{
		PromptVersion:   "rca-v1.0",
		ProviderName:    "gemini",
		ConfiguredModel: "gemini-test",
		Timeout:         250 * time.Millisecond,
		LeaseDuration:   2 * time.Second,
		ExecutionConfig: investigation.ExecutionConfig{
			MaxModelAttempts: 2, MaxValidationRetries: 1, MaxOutputTokens: 2048,
			Temperature: 0, OverallTimeoutSec: 30, MaxSamplesPerSeries: 25,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	srv, err := server.New(server.Options{
		ListenAddr:       ":0",
		Logger:           logger,
		IncidentReader:   repo,
		InvestigationSvc: orch,
		TriggerTimeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Concurrent single-flight (3 callers) + verify /healthz & /readyz stay responsive during execution!
	var wg sync.WaitGroup
	var ok201, conflict409, replay200 int
	var mu sync.Mutex
	body := `{"opening_event_id":"` + ev.EventID + `"}`

	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		<-inExec
		for _, p := range []string{"/healthz", "/readyz"} {
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, p, nil))
			if rr.Code != http.StatusOK {
				t.Errorf("%s during slow investigation: got %d", p, rr.Code)
			}
		}
	}()

	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+inc.IncidentID+"/investigations", strings.NewReader(body)))
			mu.Lock()
			defer mu.Unlock()
			switch rr.Code {
			case http.StatusCreated:
				ok201++
			case http.StatusOK:
				replay200++
			case http.StatusConflict:
				conflict409++
			default:
				t.Errorf("unexpected concurrent HTTP code %d body=%s", rr.Code, rr.Body.String())
			}
		}()
	}
	wg.Wait()
	<-probeDone

	if ok201 != 1 || conflict409 != 2 || execCalls.Load() != 1 {
		t.Fatalf("single-flight: 201=%d 200=%d 409=%d execCalls=%d", ok201, replay200, conflict409, execCalls.Load())
	}

	// 2. Duplicate replay returns 200 with ZERO additional paid calls.
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+inc.IncidentID+"/investigations", strings.NewReader(body)))
	if rr.Code != http.StatusOK || execCalls.Load() != 1 {
		t.Fatalf("replay: code=%d execCalls=%d body=%s", rr.Code, execCalls.Load(), rr.Body.String())
	}

	// 3. Authorized rerun with timeout -> HTTP 502, durable UNCERTAIN, NULL telemetry.
	mode.Store("timeout")
	authBody := `{"opening_event_id":"` + ev.EventID + `","authorize_new_revision":true,"authorization_reason":"live timeout test"}`
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+inc.IncidentID+"/investigations", strings.NewReader(authBody)))
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("timeout HTTP: got %d body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "owner_token") || strings.Contains(rr.Body.String(), "lease_expires_at") {
		t.Fatalf("internal fencing field leaked: %s", rr.Body.String())
	}

	// 4. Subsequent unauthorized retry fails closed (409).
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+inc.IncidentID+"/investigations", strings.NewReader(body)))
	if rr.Code != http.StatusConflict {
		t.Fatalf("unauthorized after UNCERTAIN: got %d, want 409", rr.Code)
	}

	// 5. Untrusted fabricated citation -> FAILED validation_failed (revision 3).
	mode.Store("bad_proposal")
	authBody2 := `{"opening_event_id":"` + ev.EventID + `","authorize_new_revision":true,"authorization_reason":"untrusted citation test"}`
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+inc.IncidentID+"/investigations", strings.NewReader(authBody2)))
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("bad proposal HTTP: got %d body=%s", rr.Code, rr.Body.String())
	}

	// 6. Incident lifecycle remains untouched (OPEN)!
	incAfter, err := repo.GetIncident(ctx, inc.IncidentID)
	if err != nil || incAfter.Status != incident.StatusOpen {
		t.Fatalf("AI investigation must NOT mutate incident lifecycle: status=%v err=%v", incAfter.Status, err)
	}

	// 7. Pagination across 3 revisions (limit=2 -> page1=2 items + cursor, page2=1 item).
	rr1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr1, httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+inc.IncidentID+"/investigations?limit=2", nil))
	var p1 struct {
		Items      []map[string]any `json:"items"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(rr1.Body.Bytes(), &p1); err != nil || len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("list page 1: err=%v len=%d cursor=%q", err, len(p1.Items), p1.NextCursor)
	}
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, httptest.NewRequest(http.MethodGet, "/api/v1/incidents/"+inc.IncidentID+"/investigations?limit=2&cursor="+p1.NextCursor, nil))
	var p2 struct {
		Items      []map[string]any `json:"items"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(rr2.Body.Bytes(), &p2); err != nil || len(p2.Items) != 1 || p2.NextCursor != "" {
		t.Fatalf("list page 2: err=%v len=%d cursor=%q", err, len(p2.Items), p2.NextCursor)
	}

	// 8. Verify ErrAuthorizationRequired on direct store call with changed digest too.
	_, _, err = repo.CreateInvestigation(ctx, postgres.CreateInvestigationRequest{
		IncidentID: inc.IncidentID, OpeningEventID: ev.EventID, SnapshotID: snapID,
		EvidenceContentDigest: "sha256:" + strings.Repeat("7", 64), FrozenContextDigest: "sha256:" + strings.Repeat("7", 64),
		PreparationCompletedAt: t0.Add(1 * time.Minute), PromptVersion: "rca-v1.0",
		ProviderName: "gemini", ConfiguredModel: "gemini-test",
		ExecutionConfig: investigation.ExecutionConfig{
			MaxModelAttempts: 2, MaxValidationRetries: 1, MaxOutputTokens: 2048,
			Temperature: 0, OverallTimeoutSec: 30, MaxSamplesPerSeries: 25,
		},
		RequestedAt: t0.Add(1 * time.Minute),
	})
	if !errors.Is(err, investigation.ErrAuthorizationRequired) {
		t.Fatalf("changed digest after FAILED must still require authorization: got %v", err)
	}
}

func sha256Hex(s string) string {
	// Re-use crypto/sha256 cleanly via tiny helper.
	return hexSHA256([]byte(s))
}
