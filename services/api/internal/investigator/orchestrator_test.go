package investigator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

func makeCanonicalPrep(incID, openID, snapID, citID string) (string, string) {
	canonical := `{"configured_topology":{"services":["order-service","payment-service"]},"derived_metric_summaries":[{"bounded_samples":[{"quality":"valid","timestamp":"2026-12-21T11:03:39.629735974Z","value":1.351923076923077}],"citation_id":"` + citID + `","query_id":"http_p95_latency","status":"valid","summary":{"first_timestamp":"2026-12-21T11:03:39.629735974Z","first_value":1.351923076923077,"last_timestamp":"2026-12-21T11:03:39.629735974Z","last_value":1.351923076923077,"max":1.351923076923077,"mean":1.351923076923077,"min":1.351923076923077}}],"incident_id":"` + incID + `","observed_facts":[],"opening_event_id":"` + openID + `","schema_version":"1.0","snapshot_id":"` + snapID + `"}`
	sum := sha256.Sum256([]byte(canonical))
	return canonical, "sha256:" + hex.EncodeToString(sum[:])
}

func makeValidPythonResult(incID, openID, snapID, citID, digest string) map[string]any {
	return map[string]any{
		"schema_version":          "1.0",
		"incident_id":             incID,
		"opening_event_id":        openID,
		"status":                  "completed",
		"snapshot_id":             snapID,
		"evidence_content_digest": digest,
		"attempts": map[string]any{
			"evidence_fetches": 0, "model_attempts": 1, "validation_retries": 0,
			"model_requests_initiated": 1, "model_responses_completed": 1,
		},
		"proposal": map[string]any{
			"schema_version":          "1.0",
			"incident_id":             incID,
			"opening_event_id":        openID,
			"snapshot_id":             snapID,
			"evidence_content_digest": digest,
			"assessment_status":       "supported_hypothesis",
			"root_cause_summary":      "Downstream payment latency spike.",
			"affected_component":      "order-service->payment-service",
			"dependency_path":         []string{"order-service", "payment-service"},
			"confidence":              map[string]any{"score": 0.7, "is_calibrated_probability": false, "rationale": "Heuristic"},
			"evidence_citations": []map[string]any{
				{
					"citation_id": citID, "query_id": "http_p95_latency", "observation_summary": "p95 elevated",
					"referenced_status": "valid", "referenced_value": 1.351923076923077, "referenced_timestamp": "2026-12-21T11:03:39.629735974Z",
				},
			},
			"alternative_hypotheses": []map[string]any{{"summary": "Local CPU", "why_not_primary": "No local signal"}},
			"uncertainty_notes":      []string{"Logs deferred"},
			"recommended_action":     map[string]any{"action_type": "investigate_dependency", "target_component": "payment-service", "rationale": "Inspect payment dependency"},
		},
		"uncertainty_notes": []string{"Logs deferred"},
		"telemetry":         map[string]any{"prompt_version": "rca-v1.0", "model_version": "fake-1", "finish_reason": "STOP", "duration_ms": 42.5},
	}
}

type memStore struct {
	mu      sync.Mutex
	records map[string]investigation.Record
	order   []string
}

func newMemStore() *memStore { return &memStore{records: map[string]investigation.Record{}} }

func (m *memStore) CreateInvestigation(_ context.Context, req postgres.CreateInvestigationRequest) (investigation.Record, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfgDigest, err := investigation.ComputeExecutionConfigDigest(req.ExecutionConfig)
	if err != nil {
		return investigation.Record{}, false, err
	}
	scope, err := investigation.ComputeLogicalScopeKey(investigation.ScopeInput{
		SchemaVersion: "1.0", IncidentID: req.IncidentID, OpeningEventID: req.OpeningEventID,
		EvidenceContentDigest: req.EvidenceContentDigest, PromptVersion: req.PromptVersion,
		ProviderName: req.ProviderName, ConfiguredModel: req.ConfiguredModel, ExecutionConfigDigest: cfgDigest,
	})
	if err != nil {
		return investigation.Record{}, false, err
	}
	var latest *investigation.Record
	var replay *investigation.Record
	for _, id := range m.order {
		r := m.records[id]
		if r.IncidentID == req.IncidentID && r.OpeningEventID == req.OpeningEventID {
			if r.Status.IsActive() {
				return investigation.Record{}, false, postgres.ErrConflict
			}
			cp := r
			latest = &cp
			if r.LogicalScopeKey == scope && r.Status == investigation.StatusCompleted && !req.AuthorizeNewRevision {
				replay = &cp
			}
		}
	}
	if latest != nil && latest.Status.RequiresAuthorizationForRerun() && !req.AuthorizeNewRevision {
		return investigation.Record{}, false, investigation.ErrAuthorizationRequired
	}
	if replay != nil {
		return *replay, true, nil
	}
	id, _ := investigation.GenerateInvestigationID()
	rev := 1
	prev := ""
	if latest != nil {
		rev = latest.Revision + 1
		prev = latest.InvestigationID
	}
	rec := investigation.Record{
		SchemaVersion: "1.0", InvestigationID: id, IncidentID: req.IncidentID, OpeningEventID: req.OpeningEventID,
		LogicalScopeKey: scope, Revision: rev, PreviousInvestigationID: prev, AttemptNumber: rev,
		AuthorizationReason: req.AuthorizationReason, Status: investigation.StatusQueued,
		SnapshotID: req.SnapshotID, EvidenceContentDigest: req.EvidenceContentDigest,
		FrozenContextDigest: req.FrozenContextDigest, PreparationCompletedAt: req.PreparationCompletedAt,
		PromptVersion: req.PromptVersion, ProviderName: req.ProviderName, ConfiguredModel: req.ConfiguredModel,
		ExecutionConfigDigest: cfgDigest, UncertaintyNotes: []string{}, RequestedAt: req.RequestedAt, UpdatedAt: req.RequestedAt, Version: 1,
	}
	m.records[id] = rec
	m.order = append(m.order, id)
	return rec, false, nil
}

func (m *memStore) ClaimInvestigation(_ context.Context, req postgres.ClaimInvestigationRequest) (investigation.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[req.InvestigationID]
	if !ok {
		return investigation.Record{}, postgres.ErrNotFound
	}
	tok, _ := investigation.GenerateOwnerToken()
	exp := req.StartedAt.Add(req.LeaseDuration)
	rec.Status = investigation.StatusRunning
	rec.OwnerToken = tok
	rec.LeaseExpiresAt = &exp
	rec.StartedAt = &req.StartedAt
	rec.Version++
	m.records[rec.InvestigationID] = rec
	return rec, nil
}

func (m *memStore) FinalizeInvestigation(_ context.Context, req postgres.FinalizeInvestigationRequest) (investigation.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.records[req.InvestigationID]
	if rec.OwnerToken != req.OwnerToken {
		return investigation.Record{}, investigation.ErrStaleOwner
	}
	if rec.LeaseExpiresAt != nil && !req.CompletedAt.Before(*rec.LeaseExpiresAt) {
		return investigation.Record{}, investigation.ErrLeaseExpired
	}
	rec.Status = req.Status
	rec.FailureReason = req.FailureReason
	rec.ErrorDetail = req.ErrorDetail
	rec.Telemetry = req.Telemetry
	rec.ProposalPayload = req.ProposalPayload
	rec.UncertaintyNotes = req.Uncertainty
	rec.OwnerToken = ""
	rec.LeaseExpiresAt = nil
	rec.CompletedAt = &req.CompletedAt
	rec.Version++
	m.records[rec.InvestigationID] = rec
	return rec, nil
}

func (m *memStore) GetInvestigation(_ context.Context, invID string) (investigation.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[invID]
	if !ok {
		return investigation.Record{}, postgres.ErrNotFound
	}
	return r, nil
}

func (m *memStore) ListInvestigations(_ context.Context, filter postgres.ListInvestigationsFilter) (postgres.ListInvestigationsPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var items []investigation.Record
	for _, id := range m.order {
		r := m.records[id]
		if r.IncidentID == filter.IncidentID {
			items = append(items, r)
		}
	}
	return postgres.ListInvestigationsPage{Items: items, Limit: filter.Limit}, nil
}

func (m *memStore) ReconcileExpiredLeases(_ context.Context, now time.Time, _ int) ([]investigation.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []investigation.Record
	for id, r := range m.records {
		if r.Status == investigation.StatusRunning && r.LeaseExpiresAt != nil && !r.LeaseExpiresAt.After(now) {
			r.Status = investigation.StatusUncertain
			r.OwnerToken = ""
			r.LeaseExpiresAt = nil
			r.Version++
			m.records[id] = r
			out = append(out, r)
		}
	}
	return out, nil
}

func TestOrchestratorTwoStageProtocolAndReplay(t *testing.T) {
	incID := "inc-orch-0001"
	openID := "anom-" + strings.Repeat("a", 64)
	snapID := "evid-" + strings.Repeat("b", 64)
	citID := "cit-" + strings.Repeat("c", 64)
	canonical, digest := makeCanonicalPrep(incID, openID, snapID, citID)

	var execHits atomic.Int32
	var mode atomic.Value
	mode.Store("ok")

	pySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/investigations/prepare":
			d := digest
			if mode.Load().(string) == "tamper_digest" {
				d = "sha256:" + strings.Repeat("0", 64)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version":          "1.0",
				"mode":                    "prepare_only",
				"evidence_content_digest": d,
				"frozen_context_json":     canonical,
			})
		case "/api/v1/investigations/execute-frozen":
			execHits.Add(1)
			var body investigatorclient.FrozenExecutionRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.FrozenContextJSON != canonical {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch mode.Load().(string) {
			case "ok":
				_ = json.NewEncoder(w).Encode(makeValidPythonResult(incID, openID, snapID, citID, digest))
			case "timeout":
				time.Sleep(150 * time.Millisecond)
			case "not_configured":
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"investigator_not_configured","message":"none"}`))
			case "bad_proposal":
				m := makeValidPythonResult(incID, openID, snapID, citID, digest)
				m["proposal"].(map[string]any)["evidence_citations"].([]map[string]any)[0]["citation_id"] = "cit-" + strings.Repeat("9", 64)
				_ = json.NewEncoder(w).Encode(m)
			}
		}
	}))
	defer pySrv.Close()

	cli, err := investigatorclient.New(pySrv.URL, 80*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	store := newMemStore()
	orch, err := New(store, cli, Config{
		PromptVersion: "rca-v1.0", ProviderName: "gemini", ConfiguredModel: "gemini-test",
		Timeout: 80 * time.Millisecond, LeaseDuration: 300 * time.Millisecond,
		ExecutionConfig: investigation.ExecutionConfig{
			MaxModelAttempts: 2, MaxValidationRetries: 1, MaxOutputTokens: 2048,
			Temperature: 0, OverallTimeoutSec: 30, MaxSamplesPerSeries: 25,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Happy path -> COMPLETED, 1 execute call.
	out1, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID})
	if err != nil || out1.Replayed || out1.Record.Status != investigation.StatusCompleted || execHits.Load() != 1 {
		t.Fatalf("happy path: out=%+v err=%v hits=%d", out1, err, execHits.Load())
	}

	// 2. Duplicate completed request -> replayed=true, STILL 1 execute call!
	out2, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID})
	if err != nil || !out2.Replayed || out2.Record.InvestigationID != out1.Record.InvestigationID || execHits.Load() != 1 {
		t.Fatalf("replay failed: out=%+v err=%v hits=%d", out2, err, execHits.Load())
	}

	// 3. Tampered digest rejected before creating record or calling execute-frozen.
	mode.Store("tamper_digest")
	if _, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID}); !errors.Is(err, investigation.ErrInvalid) || execHits.Load() != 1 {
		t.Fatalf("tampered digest: err=%v hits=%d", err, execHits.Load())
	}

	// 4. Authorized rerun with timeout -> UNCERTAIN with NULL telemetry.
	mode.Store("timeout")
	out3, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID, AuthorizeNewRevision: true, AuthorizationReason: "test timeout"})
	if err != nil || out3.Record.Status != investigation.StatusUncertain || out3.Record.Telemetry.ModelRequestsInitiated != nil {
		t.Fatalf("timeout uncertain: out=%+v err=%v", out3, err)
	}

	// 5. Subsequent unauthorized retry after UNCERTAIN fails closed even without matching digest.
	mode.Store("ok")
	if _, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID}); !errors.Is(err, investigation.ErrAuthorizationRequired) {
		t.Fatalf("expected ErrAuthorizationRequired after UNCERTAIN, got %v", err)
	}

	// 6. Explicit 503 investigator_not_configured -> FAILED with 0 attempts.
	mode.Store("not_configured")
	out4, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID, AuthorizeNewRevision: true, AuthorizationReason: "test not configured"})
	if err != nil || out4.Record.Status != investigation.StatusFailed || out4.Record.FailureReason != "investigator_not_configured" || out4.Record.Telemetry.ModelRequestsInitiated == nil || *out4.Record.Telemetry.ModelRequestsInitiated != 0 {
		t.Fatalf("not_configured: out=%+v err=%v", out4, err)
	}

	// 7. Untrusted fabricated citation rejected by Go validator -> FAILED validation_failed.
	mode.Store("bad_proposal")
	out5, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID, AuthorizeNewRevision: true, AuthorizationReason: "test bad proposal"})
	if err != nil || out5.Record.Status != investigation.StatusFailed || out5.Record.FailureReason != "validation_failed" || len(out5.Record.ProposalPayload) != 0 {
		t.Fatalf("bad_proposal: out=%+v err=%v", out5, err)
	}

	_ = fmt.Sprintf("checked %d revisions", len(store.records))
}
