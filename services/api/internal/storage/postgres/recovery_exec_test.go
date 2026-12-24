// Isolated PostgreSQL acceptance tests for Phase 9.3 bounded recovery execution
// and the controlled Toxiproxy lab actuator (driven against an httptest fake Toxiproxy server).
//
// No real live Toxiproxy instance, Docker socket, shell command, or main database is touched.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/actuator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
)

func seedLabAuthorization(t *testing.T, ctx context.Context, db *DB, repo *Repository, suffix string, caps recovery.CapabilityRegistry, ttl time.Duration) (recoveryFixture, recovery.Action) {
	t.Helper()
	// AI investigation genuinely recommends diagnostic-only "investigate_dependency".
	fx := seedCompletedInvestigationWithAction(t, ctx, db, repo, "order-service-"+suffix, suffix, "investigate_dependency")
	var now time.Time
	if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	now = now.UTC()
	spec := policy.LabToxicSpec{
		Name: "chaospilot-latency", Type: "latency", Stream: "downstream",
		LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
	}
	appr := recovery.Approval{
		ApprovalID: "appr-lab-" + suffix, IncidentID: fx.incidentID, IncidentVersion: fx.incVersion,
		OpeningEventID: fx.openingID, InvestigationID: fx.invID,
		ActionType: policy.ActionRemoveManagedLatencyToxic, TargetComponent: "payment-service",
		ApprovedBy: "operator-lab", ApprovedAt: now.Add(-5 * time.Second), ExpiresAt: now.Add(5 * time.Minute),
	}
	if err := repo.CreateRecoveryApproval(ctx, appr); err != nil {
		t.Fatalf("CreateRecoveryApproval: %v", err)
	}
	cfg := policy.PolicyConfig{
		RecoveryEnabled:          true,
		AllowedActions:           map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
		AllowedTargets:           map[string]bool{"payment-service": true},
		RequireApprovalActions:   map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
		RequireApprovalByDefault: false,
		ServiceCooldown:          0,
		MaxActionsPerWindow:      10,
		RateWindow:               30 * time.Minute,
		MaxBlastRadius:           2,
		MaxInvestigationAge:      10 * time.Minute,
		MaxTelemetryAge:          30 * time.Second,
		MinValidNumericCitations: 1,
	}
	lastTel := now.Add(-2 * time.Second)
	hexSuffix := stringsOnlyHex(suffix)
	res, err := repo.AuthorizeRecovery(ctx, recovery.AuthorizationRequest{
		IdempotencyKey:          "rkey-" + strings.Repeat("0", 64-len(hexSuffix)) + hexSuffix,
		IncidentID:              fx.incidentID,
		OpeningEventID:          fx.openingID,
		InvestigationID:         fx.invID,
		ExpectedIncidentVersion: fx.incVersion,
		ExpectedEvidenceDigest:  fx.digest,
		ActionType:              policy.ActionRemoveManagedLatencyToxic,
		TargetComponent:         "payment-service",
		BlastRadius:             1,
		ApprovalID:              appr.ApprovalID,
		AuthorizationTTL:        ttl,
		PolicyConfig:            cfg,
		Evidence: policy.TrustedEvidenceState{
			CoverageStatus: "complete", ValidNumericCitationCount: 1,
			VerifiedCitationIDs: map[string]bool{fx.citID: true},
			TelemetryFresh:      true, LastTelemetryAt: &lastTel,
		},
		LabCandidate: &policy.LabActionCandidate{
			Origin:               policy.OriginLabOperatorCandidate,
			ActionType:           policy.ActionRemoveManagedLatencyToxic,
			TargetComponent:      "payment-service",
			ExpectedToxic:        spec,
			ObservedFaultMatches: true,
			ObservedAt:           now.Add(-2 * time.Second),
		},
		Capabilities: caps,
	})
	if err != nil {
		t.Fatalf("AuthorizeRecovery(%s): %v", suffix, err)
	}
	if res.Action == nil || res.Action.CandidateOrigin != policy.OriginLabOperatorCandidate {
		t.Fatalf("expected lab_operator_candidate action, got %+v", res.Action)
	}
	return fx, *res.Action
}

func stringsOnlyHex(s string) string {
	var out []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			out = append(out, c)
		} else {
			out = append(out, '0'+byte(c%10))
		}
	}
	return string(out)
}

func TestLivePostgresRecoveryExecutionSuite(t *testing.T) {
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()

	// Fake Toxiproxy server shared across positive / unrelated-preservation / timeout scenarios.
	var mu sync.Mutex
	hasManaged := true
	latencyMS := 1000
	deletes := 0
	hangDelete := false
	releaseHang := make(chan struct{})
	defer close(releaseHang)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/payment-service":
			toxics := []map[string]any{
				{"name": "user-unrelated-bw", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": map[string]any{"rate": 250}},
			}
			if hasManaged {
				toxics = append(toxics, map[string]any{
					"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0,
					"attributes": map[string]any{"latency": latencyMS, "jitter": 0},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "payment-service", "listen": "0.0.0.0:8666", "upstream": "payment-service:8082",
				"enabled": true, "toxics": toxics,
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/proxies/payment-service/toxics/chaospilot-latency":
			deletes++
			if hangDelete {
				mu.Unlock()
				select {
				case <-releaseHang:
				case <-r.Context().Done():
				}
				mu.Lock()
				return
			}
			hasManaged = false
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	actCfg := actuator.DefaultConfig()
	actCfg.Enabled = true
	actCfg.BaseURL = srv.URL
	actCfg.HTTPTimeout = 100 * time.Millisecond
	labAct, err := actuator.NewToxiproxyLabActuator(actCfg)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Happy path: concurrent claims -> 1 winner, unrelated toxic preserved, incident NOT RESOLVED!
	t.Run("concurrent_claim_confirmed_removal_incident_stays_open", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx, authAct := seedLabAuthorization(t, ctx, db, repo, "e001", labAct, 2*time.Minute)

		// Verify AI proposal remained untouched as diagnostic-only investigate_dependency.
		var rawProp string
		if err := db.pool.QueryRow(ctx, `SELECT proposal_payload::text FROM incident_investigations WHERE investigation_id = $1`, fx.invID).Scan(&rawProp); err != nil {
			t.Fatal(err)
		}
		if !containsString(rawProp, "investigate_dependency") {
			t.Fatalf("AI proposal was mutated or missing investigate_dependency: %s", rawProp)
		}

		var wg sync.WaitGroup
		var cmu sync.Mutex
		var winners []recovery.Action
		var conflicts int
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cl, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
					ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
					LeaseDuration: 30 * time.Second, Capabilities: labAct,
				})
				cmu.Lock()
				defer cmu.Unlock()
				if err == nil {
					winners = append(winners, cl)
				} else if errors.Is(err, recovery.ErrExecutionConflict) || errors.Is(err, ErrStaleVersion) {
					conflicts++
				} else {
					t.Errorf("unexpected claim error: %v", err)
				}
			}()
		}
		wg.Wait()
		if len(winners) != 1 || conflicts != 3 {
			t.Fatalf("expected 1 claim winner & 3 conflicts, got winners=%d conflicts=%d", len(winners), conflicts)
		}

		execRes := labAct.RemoveManagedLatencyToxic(ctx, winners[0].TargetComponent, *winners[0].LabExpectedToxicSpec)
		if execRes.Outcome != recovery.OutcomeConfirmedRemoved || execRes.PreservedUnrelatedCount != 1 {
			t.Fatalf("unexpected actuator result: %+v", execRes)
		}
		detail, _ := json.Marshal(execRes)
		fin, err := repo.FinalizeRecoveryExecution(ctx, FinalizeRecoveryExecutionRequest{
			ActionID: winners[0].ActionID, OwnerToken: *winners[0].OwnerToken, ExpectedVersion: winners[0].Version,
			Outcome: execRes.Outcome, Detail: detail,
		})
		if err != nil {
			t.Fatalf("FinalizeRecoveryExecution: %v", err)
		}
		if fin.Status != recovery.StatusCompleted || fin.RecoveryVerificationStatus != recovery.VerificationPending {
			t.Fatalf("expected COMPLETED + PENDING_VERIFICATION, got status=%s verif=%s", fin.Status, fin.RecoveryVerificationStatus)
		}

		// Parent incident MUST remain OPEN (NEVER RESOLVED by execution success alone!).
		inc, err := repo.GetIncident(ctx, fx.incidentID)
		if err != nil {
			t.Fatal(err)
		}
		if inc.Status != incident.StatusOpen {
			t.Fatalf("incident must remain OPEN pending Phase 9.4 verification, got %s", inc.Status)
		}
	})

	// 2. Expired authorization rejection on claim (poll PG clock until expiry, THEN call Claim once).
	t.Run("expired_authorization_rejected_on_claim", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		_, authAct := seedLabAuthorization(t, ctx, db, repo, "e002", labAct, 150*time.Millisecond)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var now time.Time
			if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
				t.Fatal(err)
			}
			if !now.UTC().Before(authAct.AuthorizationExpiresAt) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		_, claimErr := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
			ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
			LeaseDuration: 30 * time.Second, Capabilities: labAct,
		})
		if !errors.Is(claimErr, recovery.ErrAuthorizationExpired) {
			t.Fatalf("expected ErrAuthorizationExpired, got %v", claimErr)
		}
	})

	// 3. Cleared anomaly cancels authorization on claim without executing.
	t.Run("stale_cleared_anomaly_rejected_on_claim", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx, authAct := seedLabAuthorization(t, ctx, db, repo, "e003", labAct, 2*time.Minute)
		var now time.Time
		_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
		clr := makeEvent(t, detection.EventAnomalyCleared, fx.service, detection.RuleHighLatencyP95, now.Add(-3*time.Second), now.Add(-2*time.Second), 0.002, 0.3, "recovered")
		if _, _, err := repo.ClearAnomaly(ctx, fx.incidentID, fx.incVersion, clr); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
			ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
			LeaseDuration: 30 * time.Second, Capabilities: labAct,
		}); !errors.Is(err, recovery.ErrInvalidActionState) {
			t.Fatalf("expected ErrInvalidActionState for cleared anomaly, got %v", err)
		}
	})

	// 4. Timeout / ambiguous completion -> UNCERTAIN, 1 DELETE (no retry), blast radius retained.
	t.Run("timeout_uncertain_retains_blast_radius_no_retry", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		mu.Lock()
		hasManaged = true
		latencyMS = 1000
		hangDelete = true
		beforeDeletes := deletes
		mu.Unlock()
		defer func() {
			mu.Lock()
			hangDelete = false
			mu.Unlock()
		}()

		_, authAct := seedLabAuthorization(t, ctx, db, repo, "e004", labAct, 2*time.Minute)
		cl, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
			ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
			LeaseDuration: 30 * time.Second, Capabilities: labAct,
		})
		if err != nil {
			t.Fatal(err)
		}
		execRes := labAct.RemoveManagedLatencyToxic(ctx, cl.TargetComponent, *cl.LabExpectedToxicSpec)
		mu.Lock()
		deltaDeletes := deletes - beforeDeletes
		mu.Unlock()
		if execRes.Outcome != recovery.OutcomeExecUncertain || deltaDeletes != 1 {
			t.Fatalf("expected uncertain + 1 delete (no retry), got %+v deltaDeletes=%d", execRes, deltaDeletes)
		}
		fin, err := repo.FinalizeRecoveryExecution(ctx, FinalizeRecoveryExecutionRequest{
			ActionID: cl.ActionID, OwnerToken: *cl.OwnerToken, ExpectedVersion: cl.Version,
			Outcome: execRes.Outcome, FailureReason: execRes.Reason,
		})
		if err != nil || fin.Status != recovery.StatusUncertain {
			t.Fatalf("expected UNCERTAIN finalize, got fin=%+v err=%v", fin, err)
		}
		var active int
		if err := db.pool.QueryRow(ctx, `SELECT active_blast_radius FROM recovery_global_guard WHERE guard_key = 'global'`).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active != 1 {
			t.Fatalf("UNCERTAIN execution must conservatively retain blast radius (1), got %d", active)
		}
	})

	// 5. Expired execution lease reconciliation & late worker finalization rejection.
	t.Run("expired_lease_reconcile_and_late_worker_rejected", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		_, authAct := seedLabAuthorization(t, ctx, db, repo, "e005", labAct, 2*time.Minute)
		cl, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
			ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
			LeaseDuration: 150 * time.Millisecond, Capabilities: labAct,
		})
		if err != nil {
			t.Fatal(err)
		}
		// Bounded poll until PostgreSQL clock passes lease_expires_at.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var now time.Time
			if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
				t.Fatal(err)
			}
			if cl.LeaseExpiresAt != nil && !now.UTC().Before(cl.LeaseExpiresAt.UTC()) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		_, finErr := repo.FinalizeRecoveryExecution(ctx, FinalizeRecoveryExecutionRequest{
			ActionID: cl.ActionID, OwnerToken: *cl.OwnerToken, ExpectedVersion: cl.Version,
			Outcome: recovery.OutcomeConfirmedRemoved,
		})
		if !errors.Is(finErr, recovery.ErrLeaseExpired) {
			t.Fatalf("late worker must be rejected with ErrLeaseExpired, got %v", finErr)
		}

		// Reconcile transitions EXECUTING -> UNCERTAIN (never auto-re-executes).
		reconciled, err := repo.ReconcileExpiredRecoveryLeases(ctx, 10)
		if err != nil || reconciled != 1 {
			t.Fatalf("ReconcileExpiredRecoveryLeases: want 1, got %d (err=%v)", reconciled, err)
		}
		after, err := repo.GetRecoveryAction(ctx, cl.ActionID)
		if err != nil || after.Status != recovery.StatusUncertain {
			t.Fatalf("expected UNCERTAIN after reconcile, got %+v err=%v", after, err)
		}
	})

	// 6. Wrong owner_token rejected even while lease is active and unexpired.
	t.Run("wrong_owner_token_rejected_on_finalize", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		mu.Lock()
		beforeDeletes := deletes
		mu.Unlock()
		_, authAct := seedLabAuthorization(t, ctx, db, repo, "e007", labAct, 2*time.Minute)
		cl, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
			ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
			LeaseDuration: 30 * time.Second, Capabilities: labAct,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, finErr := repo.FinalizeRecoveryExecution(ctx, FinalizeRecoveryExecutionRequest{
			ActionID: cl.ActionID, OwnerToken: "own-0000000000000000000000000000dead", ExpectedVersion: cl.Version,
			Outcome: recovery.OutcomeConfirmedRemoved,
		})
		if !errors.Is(finErr, ErrStaleVersion) {
			t.Fatalf("expected ErrStaleVersion on owner_token mismatch, got %v", finErr)
		}
		after, err := repo.GetRecoveryAction(ctx, cl.ActionID)
		if err != nil || after.Status != recovery.StatusExecuting {
			t.Fatalf("action must remain EXECUTING after owner mismatch, got %+v err=%v", after, err)
		}
		var active int
		if err := db.pool.QueryRow(ctx, `SELECT active_blast_radius FROM recovery_global_guard WHERE guard_key = 'global'`).Scan(&active); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		deltaDeletes := deletes - beforeDeletes
		mu.Unlock()
		if active != 1 || deltaDeletes != 0 {
			t.Fatalf("expected blast=1 and 0 deletes on owner mismatch, got blast=%d deletes=%d", active, deltaDeletes)
		}
	})

	// 7. Identical idempotent replay after COMPLETED returns stored result and triggers 0 actuator calls.
	t.Run("idempotent_replay_after_completed_skips_actuator", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		mu.Lock()
		hasManaged = true
		latencyMS = 1000
		hangDelete = false
		beforeDeletes := deletes
		mu.Unlock()

		fx, authAct := seedLabAuthorization(t, ctx, db, repo, "e008", labAct, 2*time.Minute)
		cl, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
			ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
			LeaseDuration: 30 * time.Second, Capabilities: labAct,
		})
		if err != nil {
			t.Fatal(err)
		}
		execRes := labAct.RemoveManagedLatencyToxic(ctx, cl.TargetComponent, *cl.LabExpectedToxicSpec)
		if execRes.Outcome != recovery.OutcomeConfirmedRemoved {
			t.Fatalf("expected confirmed_removed, got %+v", execRes)
		}
		if _, err := repo.FinalizeRecoveryExecution(ctx, FinalizeRecoveryExecutionRequest{
			ActionID: cl.ActionID, OwnerToken: *cl.OwnerToken, ExpectedVersion: cl.Version,
			Outcome: execRes.Outcome,
		}); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		afterFirstDeletes := deletes
		mu.Unlock()
		if afterFirstDeletes-beforeDeletes != 1 {
			t.Fatalf("expected exactly 1 DELETE on initial execution, got %d", afterFirstDeletes-beforeDeletes)
		}

		// Replay AuthorizeRecovery with the exact same idempotency key and scope.
		var now time.Time
		_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
		lastTel := now.Add(-2 * time.Second)
		hexSuffix := stringsOnlyHex("e008")
		replayRes, err := repo.AuthorizeRecovery(ctx, recovery.AuthorizationRequest{
			IdempotencyKey:          "rkey-" + strings.Repeat("0", 64-len(hexSuffix)) + hexSuffix,
			IncidentID:              fx.incidentID,
			OpeningEventID:          fx.openingID,
			InvestigationID:         fx.invID,
			ExpectedIncidentVersion: fx.incVersion,
			ExpectedEvidenceDigest:  fx.digest,
			ActionType:              policy.ActionRemoveManagedLatencyToxic,
			TargetComponent:         "payment-service",
			BlastRadius:             1,
			ApprovalID:              "appr-lab-e008",
			AuthorizationTTL:        2 * time.Minute,
			PolicyConfig: policy.PolicyConfig{
				RecoveryEnabled: true, AllowedActions: map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
				AllowedTargets: map[string]bool{"payment-service": true}, RequireApprovalActions: map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
				MaxActionsPerWindow: 10, RateWindow: 30 * time.Minute, MaxBlastRadius: 2,
				MaxInvestigationAge: 10 * time.Minute, MaxTelemetryAge: 30 * time.Second, MinValidNumericCitations: 1,
			},
			Evidence: policy.TrustedEvidenceState{
				CoverageStatus: "complete", ValidNumericCitationCount: 1,
				VerifiedCitationIDs: map[string]bool{fx.citID: true},
				TelemetryFresh:      true, LastTelemetryAt: &lastTel,
			},
			LabCandidate: &policy.LabActionCandidate{
				Origin: policy.OriginLabOperatorCandidate, ActionType: policy.ActionRemoveManagedLatencyToxic,
				TargetComponent: "payment-service", ExpectedToxic: *authAct.LabExpectedToxicSpec,
				ObservedFaultMatches: true, ObservedAt: now.Add(-2 * time.Second),
			},
			Capabilities: labAct,
		})
		if err != nil || !replayRes.Replayed || replayRes.Action == nil || replayRes.Action.ActionID != authAct.ActionID || replayRes.Action.Status != recovery.StatusCompleted {
			t.Fatalf("expected idempotent replay of COMPLETED action %s, got %+v err=%v", authAct.ActionID, replayRes, err)
		}
		// Attempting to re-claim COMPLETED action must fail closed without invoking actuator.
		if _, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
			ActionID: replayRes.Action.ActionID, ExpectedVersion: replayRes.Action.Version,
			LeaseDuration: 30 * time.Second, Capabilities: labAct,
		}); !errors.Is(err, recovery.ErrExecutionConflict) {
			t.Fatalf("re-claim of COMPLETED action must fail with ErrExecutionConflict, got %v", err)
		}
		mu.Lock()
		finalDeletes := deletes
		mu.Unlock()
		if finalDeletes != afterFirstDeletes {
			t.Fatalf("idempotent replay must trigger 0 extra actuator DELETEs, got %d", finalDeletes-afterFirstDeletes)
		}
	})
}

// TestLivePostgresRecoveryExecAuditRollback runs with a real BEFORE INSERT trigger on incident_events
// rejecting event_type='recovery_execution_completed', verifying atomic rollback of status and blast radius.
func TestLivePostgresRecoveryExecAuditRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping rollback trigger test")
	}
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()
	resetRecoveryGuards(t, ctx, db)

	caps := fakeCapabilityRegistry{allowed: map[string]bool{policy.ActionRemoveManagedLatencyToxic + ":payment-service": true}}
	_, authAct := seedLabAuthorization(t, ctx, db, repo, "e006", caps, 2*time.Minute)
	cl, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
		ActionID: authAct.ActionID, ExpectedVersion: authAct.Version,
		LeaseDuration: 30 * time.Second, Capabilities: caps,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FinalizeRecoveryExecution(ctx, FinalizeRecoveryExecutionRequest{
		ActionID: cl.ActionID, OwnerToken: *cl.OwnerToken, ExpectedVersion: cl.Version,
		Outcome: recovery.OutcomeConfirmedRemoved,
	}); err == nil {
		t.Fatal("expected finalize failure when audit trigger rejects recovery_execution_completed")
	}
	after, err := repo.GetRecoveryAction(ctx, cl.ActionID)
	if err != nil {
		t.Fatal(err)
	}
	var active int
	if err := db.pool.QueryRow(ctx, `SELECT active_blast_radius FROM recovery_global_guard WHERE guard_key = 'global'`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if after.Status != recovery.StatusExecuting || active != 1 {
		t.Fatalf("partial commit detected on finalize audit failure: status=%s active_blast=%d", after.Status, active)
	}
}

func containsString(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || func() bool {
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	}())
}
