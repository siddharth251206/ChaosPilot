package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
)

func TestLivePostgresInvestigationsSuite(t *testing.T) {
	db, repo := openLiveTestDB(t)
	defer db.Close()

	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	// Create two distinct incidents (A and B) to verify composite FK cross-incident rejection.
	evA := makeEvent(t, detection.EventAnomalyOpened, "order-service", detection.RuleHighLatencyP95, t0, t0.Add(10*time.Second), 1.3, 0.5, "latency_threshold_exceeded")
	incA, _, err := repo.CreateIncident(ctx, "inc-invtest-a-0001", evA)
	if err != nil {
		t.Fatalf("CreateIncident A: %v", err)
	}
	evB := makeEvent(t, detection.EventAnomalyOpened, "payment-service", detection.RuleHighLatencyP95, t0, t0.Add(10*time.Second), 1.3, 0.5, "latency_threshold_exceeded")
	incB, _, err := repo.CreateIncident(ctx, "inc-invtest-b-0001", evB)
	if err != nil {
		t.Fatalf("CreateIncident B: %v", err)
	}

	execCfg := investigation.ExecutionConfig{
		MaxModelAttempts: 2, MaxValidationRetries: 1, MaxOutputTokens: 2048,
		Temperature: 0.0, OverallTimeoutSec: 30.0, MaxSamplesPerSeries: 25,
	}
	baseReq := CreateInvestigationRequest{
		IncidentID:             incA.IncidentID,
		OpeningEventID:         evA.EventID,
		SnapshotID:             "evid-" + strings.Repeat("1", 64),
		EvidenceContentDigest:  "sha256:" + strings.Repeat("2", 64),
		FrozenContextDigest:    "sha256:" + strings.Repeat("2", 64),
		PreparationCompletedAt: t0.Add(11 * time.Second),
		PromptVersion:          "rca-v1.0",
		ProviderName:           "gemini",
		ConfiguredModel:        "gemini-test",
		ExecutionConfig:        execCfg,
		RequestedAt:            t0.Add(12 * time.Second),
	}

	// 1. Cross-incident anomaly reference rejected!
	cross := baseReq
	cross.IncidentID = incB.IncidentID
	if _, _, err := repo.CreateInvestigation(ctx, cross); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("cross-incident FK: got %v, want ErrInvalidInput", err)
	}

	// 2. Concurrent single-flight claim: exactly 1 succeeds, others conflict.
	var wg sync.WaitGroup
	var okCnt, conflictCnt int
	var mu sync.Mutex
	var firstInv investigation.Record
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec, replayed, err := repo.CreateInvestigation(ctx, baseReq)
			mu.Lock()
			defer mu.Unlock()
			if err == nil && !replayed {
				okCnt++
				firstInv = rec
			} else if errors.Is(err, ErrConflict) {
				conflictCnt++
			} else {
				t.Errorf("unexpected concurrent create result: replayed=%v err=%v", replayed, err)
			}
		}()
	}
	wg.Wait()
	if okCnt != 1 || conflictCnt != 3 {
		t.Fatalf("concurrent create: ok=%d conflict=%d, want 1/3", okCnt, conflictCnt)
	}

	// 3. Claim -> stale owner & stale version rejection -> finalize COMPLETED (preserving nil usage tokens!).
	claimed, err := repo.ClaimInvestigation(ctx, ClaimInvestigationRequest{
		InvestigationID: firstInv.InvestigationID,
		ExpectedVersion: firstInv.Version,
		LeaseDuration:   30 * time.Second,
	})
	if err != nil {
		t.Fatalf("ClaimInvestigation: %v", err)
	}
	if _, err := repo.FinalizeInvestigation(ctx, FinalizeInvestigationRequest{
		InvestigationID: claimed.InvestigationID,
		ExpectedVersion: claimed.Version,
		OwnerToken:      "own-" + strings.Repeat("0", 32),
		Status:          investigation.StatusCompleted,
		ProposalPayload: json.RawMessage(`{"status":"ok"}`),
		CompletedAt:     t0.Add(15 * time.Second),
	}); !errors.Is(err, investigation.ErrStaleOwner) {
		t.Fatalf("stale owner: got %v, want ErrStaleOwner", err)
	}
	if _, err := repo.FinalizeInvestigation(ctx, FinalizeInvestigationRequest{
		InvestigationID: claimed.InvestigationID,
		ExpectedVersion: claimed.Version + 99,
		OwnerToken:      claimed.OwnerToken,
		Status:          investigation.StatusCompleted,
		ProposalPayload: json.RawMessage(`{"status":"ok"}`),
		CompletedAt:     t0.Add(15 * time.Second),
	}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("stale version: got %v, want ErrStaleVersion", err)
	}

	comp, err := repo.FinalizeInvestigation(ctx, FinalizeInvestigationRequest{
		InvestigationID: claimed.InvestigationID,
		ExpectedVersion: claimed.Version,
		OwnerToken:      claimed.OwnerToken,
		Status:          investigation.StatusCompleted,
		ModelVersion:    "gemini-test-001",
		FinishReason:    "STOP",
		Telemetry: investigation.Telemetry{
			EvidenceFetches:         investigation.PtrInt(1),
			ModelRequestsInitiated:  investigation.PtrInt(1),
			ModelResponsesCompleted: investigation.PtrInt(1),
			ValidationRetries:       investigation.PtrInt(0),
			DurationMS:              investigation.PtrFloat(1200.5),
			// Leave token counts nil -> must stay NULL in DB!
		},
		ProposalPayload: json.RawMessage(`{"root_cause_summary":"test"}`),
		Uncertainty:     []string{"raw logs deferred"},
		CompletedAt:     t0.Add(15 * time.Second),
	})
	if err != nil {
		t.Fatalf("FinalizeInvestigation COMPLETED: %v", err)
	}
	if comp.Telemetry.PromptTokens != nil || comp.Telemetry.TotalTokens != nil {
		t.Fatalf("missing provider usage must remain nil, got %+v", comp.Telemetry)
	}

	// 4. Idempotent replay of completed scope returns exact existing record (zero new row!).
	replayedRec, replayed, err := repo.CreateInvestigation(ctx, baseReq)
	if err != nil || !replayed || replayedRec.InvestigationID != comp.InvestigationID {
		t.Fatalf("replay: rec=%s replayed=%v err=%v", replayedRec.InvestigationID, replayed, err)
	}

	// 5. Explicit authorized rerun creates revision=2 preserving revision=1 untouched.
	rerunReq := baseReq
	rerunReq.RequestedAt = t0.Add(20 * time.Second)
	rerunReq.AuthorizeNewRevision = true
	rerunReq.AuthorizationReason = "operator requested verification rerun"
	rev2, replayed, err := repo.CreateInvestigation(ctx, rerunReq)
	if err != nil || replayed {
		t.Fatalf("rev2 create: replayed=%v err=%v", replayed, err)
	}
	if rev2.Revision != 2 || rev2.PreviousInvestigationID != comp.InvestigationID || rev2.AttemptNumber != 2 {
		t.Fatalf("unexpected rev2 lineage: %+v", rev2)
	}
	// Claim rev2 with short lease and verify FinalizeInvestigation rejects expired lease
	// using trusted PostgreSQL clock_timestamp() even with a backdated caller CompletedAt!
	claimed2, err := repo.ClaimInvestigation(ctx, ClaimInvestigationRequest{
		InvestigationID: rev2.InvestigationID,
		ExpectedVersion: rev2.Version,
		LeaseDuration:   80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("claim rev2: %v", err)
	}
	time.Sleep(130 * time.Millisecond)
	backdated := claimed2.StartedAt.Add(1 * time.Millisecond) // strictly before lease_expires_at!
	if _, err := repo.FinalizeInvestigation(ctx, FinalizeInvestigationRequest{
		InvestigationID: claimed2.InvestigationID,
		ExpectedVersion: claimed2.Version,
		OwnerToken:      claimed2.OwnerToken,
		Status:          investigation.StatusCompleted,
		ProposalPayload: json.RawMessage(`{"expired":true}`),
		CompletedAt:     backdated,
	}); !errors.Is(err, investigation.ErrLeaseExpired) {
		t.Fatalf("expired DB lease with backdated CompletedAt: got %v, want ErrLeaseExpired", err)
	}
	// Now let ReconcileExpiredLeases mark it UNCERTAIN using trusted DB time (NOT QUEUED!).
	reconciled, err := repo.ReconcileExpiredLeases(ctx, time.Time{}, 10)
	if err != nil || len(reconciled) != 1 || reconciled[0].Status != investigation.StatusUncertain {
		t.Fatalf("reconcile: len=%d err=%v status=%v", len(reconciled), err, reconciled)
	}
	if reconciled[0].Telemetry.ModelRequestsInitiated != nil {
		t.Fatalf("unknown telemetry after expired lease must remain nil, got %+v", reconciled[0].Telemetry)
	}
	// Late owner cannot overwrite UNCERTAIN record!
	if _, err := repo.FinalizeInvestigation(ctx, FinalizeInvestigationRequest{
		InvestigationID: claimed2.InvestigationID,
		ExpectedVersion: claimed2.Version,
		OwnerToken:      claimed2.OwnerToken,
		Status:          investigation.StatusCompleted,
		ProposalPayload: json.RawMessage(`{"late":true}`),
		CompletedAt:     t0.Add(35 * time.Second),
	}); err == nil {
		t.Fatal("late owner must not finalize UNCERTAIN investigation")
	}

	// 6. Retry after UNCERTAIN without explicit authorization fails closed!
	unauthReq := baseReq
	unauthReq.RequestedAt = t0.Add(40 * time.Second)
	unauthReq.EvidenceContentDigest = "sha256:" + strings.Repeat("d", 64)
	unauthReq.FrozenContextDigest = unauthReq.EvidenceContentDigest
	if _, _, err := repo.CreateInvestigation(ctx, unauthReq); !errors.Is(err, investigation.ErrAuthorizationRequired) {
		t.Fatalf("unauthorized retry after UNCERTAIN: got %v, want ErrAuthorizationRequired", err)
	}

	// 7. Keyset pagination across rev2 and rev1 (zero duplicates/skips).
	p1, err := repo.ListInvestigations(ctx, ListInvestigationsFilter{IncidentID: incA.IncidentID, Limit: 1})
	if err != nil || len(p1.Items) != 1 || p1.Items[0].InvestigationID != rev2.InvestigationID || p1.NextCursor == "" {
		t.Fatalf("page1 unexpected: %+v err=%v", p1, err)
	}
	p2, err := repo.ListInvestigations(ctx, ListInvestigationsFilter{IncidentID: incA.IncidentID, Limit: 1, Cursor: p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].InvestigationID != comp.InvestigationID || p2.NextCursor != "" {
		t.Fatalf("page2 unexpected: %+v err=%v", p2, err)
	}

	// 8. Negative DB check: DELETE on incident_investigations denied (42501) and NaN duration rejected (23514).
	if _, err := db.pool.Exec(ctx, `DELETE FROM incident_investigations WHERE investigation_id = $1`, comp.InvestigationID); err == nil {
		t.Fatal("expected DELETE denial for least-privilege app role")
	}
	if _, err := db.pool.Exec(ctx, `UPDATE incident_investigations SET duration_ms = 'NaN'::double precision WHERE investigation_id = $1`, comp.InvestigationID); err == nil {
		t.Fatal("expected NaN duration_ms CHECK violation")
	}
	// 9. Cross-incident raw composite FK check (SQLSTATE 23503).
	if _, err := db.pool.Exec(ctx, `
		INSERT INTO incident_investigations (
			investigation_id, schema_version, incident_id, opening_event_id,
			logical_scope_key, revision, attempt_number, status,
			snapshot_id, evidence_content_digest, frozen_context_digest, preparation_completed_at,
			prompt_version, provider_name, configured_model, execution_config_digest,
			uncertainty_notes, requested_at, updated_at, version
		) VALUES (
			'inv-' || repeat('e', 32), '1.0', $1, $2,
			'lsk-' || repeat('f', 64), 9, 1, 'QUEUED',
			'evid-' || repeat('1', 64), 'sha256:' || repeat('2', 64), 'sha256:' || repeat('2', 64), $3,
			'rca-v1.0', 'gemini', 'm', 'sha256:' || repeat('3', 64),
			'[]'::jsonb, $3, $3, 1
		)
	`, incB.IncidentID, evA.EventID, t0); err == nil {
		t.Fatal("expected composite FK violation on raw cross-incident insert")
	}
}
