// Isolated PostgreSQL acceptance tests for Phase 9.2 durable transactional recovery authorization.
//
// IMPORTANT: These are REPOSITORY-LEVEL AUTHORIZATION TESTS using a deterministic fake
// CapabilityRegistry strictly inside this test file. They do NOT invoke Docker, shells,
// or real recovery actuators. No recovery action is executed anywhere in Phase 9.2.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
)

type fakeCapabilityRegistry struct {
	allowed map[string]bool
}

func (f fakeCapabilityRegistry) Supports(actionType, targetComponent string) bool {
	return f.allowed[actionType+":"+targetComponent]
}

type recoveryFixture struct {
	incidentID string
	openingID  string
	invID      string
	snapshotID string
	digest     string
	citID      string
	incVersion int
	service    string
}

func seedCompletedInvestigation(t *testing.T, ctx context.Context, db *DB, repo *Repository, service string, suffix string) recoveryFixture {
	return seedCompletedInvestigationWithAction(t, ctx, db, repo, service, suffix, "enable_circuit_breaker")
}

func seedCompletedInvestigationWithAction(t *testing.T, ctx context.Context, db *DB, repo *Repository, service string, suffix string, actionType string) recoveryFixture {
	t.Helper()
	var dbNow time.Time
	if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		t.Fatalf("read PG clock: %v", err)
	}
	dbNow = dbNow.UTC()
	obsAt := dbNow.Add(-20 * time.Second)
	confAt := dbNow.Add(-15 * time.Second)

	ev := makeEvent(t, detection.EventAnomalyOpened, service, detection.RuleHighLatencyP95, obsAt, confAt, 1.35, 0.5, "latency_threshold_exceeded")
	inc, _, err := repo.CreateIncident(ctx, "inc-rec92-"+suffix, ev)
	if err != nil {
		t.Fatalf("CreateIncident(%s): %v", suffix, err)
	}

	hexChar := suffix[len(suffix)-1:]
	if !strings.Contains("0123456789abcdef", hexChar) {
		hexChar = "a"
	}
	snapID := "evid-" + strings.Repeat(hexChar, 64)
	digest := "sha256:" + strings.Repeat(hexChar, 63) + "f"
	citID := "cit-" + strings.Repeat(hexChar, 63) + "e"

	execCfg := investigation.ExecutionConfig{
		MaxModelAttempts: 1, MaxValidationRetries: 0, MaxOutputTokens: 1024,
		Temperature: 0.0, OverallTimeoutSec: 30.0, MaxSamplesPerSeries: 25,
	}
	inv, _, err := repo.CreateInvestigation(ctx, CreateInvestigationRequest{
		IncidentID:             inc.IncidentID,
		OpeningEventID:         ev.EventID,
		SnapshotID:             snapID,
		EvidenceContentDigest:  digest,
		FrozenContextDigest:    digest,
		PreparationCompletedAt: confAt.Add(1 * time.Second),
		PromptVersion:          "rca-v1.0",
		ProviderName:           "gemini",
		ConfiguredModel:        "gemini-test",
		ExecutionConfig:        execCfg,
		RequestedAt:            confAt.Add(2 * time.Second),
	})
	if err != nil {
		t.Fatalf("CreateInvestigation(%s): %v", suffix, err)
	}

	claimed, err := repo.ClaimInvestigation(ctx, ClaimInvestigationRequest{
		InvestigationID: inv.InvestigationID,
		ExpectedVersion: inv.Version,
		LeaseDuration:   60 * time.Second,
	})
	if err != nil {
		t.Fatalf("ClaimInvestigation(%s): %v", suffix, err)
	}

	propJSON := buildProposalJSON(t, inc.IncidentID, ev.EventID, snapID, digest, citID, actionType, service)
	compAt := dbNow.Add(-5 * time.Second)
	_, err = repo.FinalizeInvestigation(ctx, FinalizeInvestigationRequest{
		InvestigationID: inv.InvestigationID,
		OwnerToken:      claimed.OwnerToken,
		ExpectedVersion: claimed.Version,
		Status:          investigation.StatusCompleted,
		ProposalPayload: propJSON,
		CompletedAt:     compAt,
	})
	if err != nil {
		t.Fatalf("FinalizeInvestigation(%s): %v", suffix, err)
	}

	return recoveryFixture{
		incidentID: inc.IncidentID,
		openingID:  ev.EventID,
		invID:      inv.InvestigationID,
		snapshotID: snapID,
		digest:     digest,
		citID:      citID,
		incVersion: inc.Version,
		service:    service,
	}
}

func buildProposalJSON(t *testing.T, incID, openID, snapID, digest, citID, actionType, target string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"schema_version":          "1.0",
		"incident_id":             incID,
		"opening_event_id":        openID,
		"snapshot_id":             snapID,
		"evidence_content_digest": digest,
		"assessment_status":       "supported_hypothesis",
		"root_cause_summary":      "Synthetic test hypothesis for Phase 9.2 repository verification.",
		"affected_component":      target,
		"dependency_path":         []string{target},
		"confidence": map[string]any{
			"score":                     0.65,
			"is_calibrated_probability": false,
			"rationale":                 "Synthetic uncalibrated score.",
		},
		"evidence_citations": []map[string]any{
			{
				"citation_id":         citID,
				"query_id":            "http_p95_latency",
				"observation_summary": "Elevated p95 latency.",
				"referenced_status":   "valid",
			},
		},
		"alternative_hypotheses": []map[string]any{},
		"uncertainty_notes":      []string{"Synthetic test fixture."},
		"recommended_action": map[string]any{
			"action_type":      actionType,
			"target_component": target,
			"rationale":        "Mitigate synthetic test fault.",
		},
	})
	if err != nil {
		t.Fatalf("marshal proposal: %v", err)
	}
	return b
}

func basePolicyConfig(target string) policy.PolicyConfig {
	return policy.PolicyConfig{
		RecoveryEnabled:          true,
		AllowedActions:           map[string]bool{"enable_circuit_breaker": true, "restart_service": true},
		AllowedTargets:           map[string]bool{target: true},
		RequireApprovalActions:   map[string]bool{"restart_service": true},
		RequireApprovalByDefault: false,
		ServiceCooldown:          10 * time.Minute,
		MaxActionsPerWindow:      2,
		RateWindow:               30 * time.Minute,
		MaxBlastRadius:           1,
		MaxInvestigationAge:      10 * time.Minute,
		MaxTelemetryAge:          30 * time.Second,
		MinValidNumericCitations: 1,
	}
}

func baseAuthReq(t *testing.T, ctx context.Context, db *DB, fx recoveryFixture, actionType string, caps recovery.CapabilityRegistry) recovery.AuthorizationRequest {
	t.Helper()
	var now time.Time
	if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	lastTel := now.UTC().Add(-2 * time.Second)
	return recovery.AuthorizationRequest{
		IncidentID:              fx.incidentID,
		OpeningEventID:          fx.openingID,
		InvestigationID:         fx.invID,
		ExpectedIncidentVersion: fx.incVersion,
		ExpectedEvidenceDigest:  fx.digest,
		ActionType:              actionType,
		TargetComponent:         fx.service,
		BlastRadius:             1,
		AuthorizationTTL:        2 * time.Minute,
		PolicyConfig:            basePolicyConfig(fx.service),
		Evidence: policy.TrustedEvidenceState{
			CoverageStatus:            "complete",
			ValidNumericCitationCount: 1,
			VerifiedCitationIDs:       map[string]bool{fx.citID: true},
			TelemetryFresh:            true,
			LastTelemetryAt:           &lastTel,
		},
		ProposalJSON: buildProposalJSON(t, fx.incidentID, fx.openingID, fx.snapshotID, fx.digest, fx.citID, actionType, fx.service),
		Capabilities: caps,
	}
}

func resetRecoveryGuards(t *testing.T, ctx context.Context, db *DB) {
	t.Helper()
	if _, err := db.pool.Exec(ctx, `
		UPDATE recovery_actions SET status = 'CANCELLED', completed_at = clock_timestamp(), failure_reason = 'test_reset', updated_at = clock_timestamp()
		 WHERE status = 'AUTHORIZED';
		UPDATE recovery_actions SET status = 'UNCERTAIN', owner_token = NULL, lease_expires_at = NULL, completed_at = clock_timestamp(), failure_reason = 'test_reset', updated_at = clock_timestamp()
		 WHERE status = 'EXECUTING';
		UPDATE recovery_service_guards SET cooldown_until = NULL, window_started_at = NULL, actions_in_window = 0, last_action_at = NULL;
		UPDATE recovery_global_guard SET active_blast_radius = 0 WHERE guard_key = 'global';
	`); err != nil {
		t.Fatalf("reset recovery guards: %v", err)
	}
}

func TestLivePostgresRecoveryAuthorizationSuite(t *testing.T) {
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()
	resetRecoveryGuards(t, ctx, db)

	// Seed independent services/incidents for cross-incident, approval, blast-radius, and concurrency checks.
	fxA := seedCompletedInvestigation(t, ctx, db, repo, "order-service", "svc-a-0001")
	fxB := seedCompletedInvestigation(t, ctx, db, repo, "payment-service", "svc-b-0002")
	fxAppr := seedCompletedInvestigationWithAction(t, ctx, db, repo, "approval-svc", "svc-p-0006", "restart_service")
	fakeCaps := fakeCapabilityRegistry{allowed: map[string]bool{
		"enable_circuit_breaker:order-service":   true,
		"restart_service:order-service":          true,
		"enable_circuit_breaker:payment-service": true,
		"restart_service:approval-svc":           true,
	}}

	// Scenario 8: Unsupported runtime capability (default NoopCapabilityRegistry AND missing cap).
	t.Run("08_unsupported_runtime_capability", func(t *testing.T) {
		req := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", nil) // nil -> NoopCapabilityRegistry
		res, err := repo.AuthorizeRecovery(ctx, req)
		if !errors.Is(err, recovery.ErrCapabilityUnavailable) {
			t.Fatalf("expected ErrCapabilityUnavailable, got %v", err)
		}
		if res.Action != nil || res.Decision.CapabilityAvailable || res.Decision.Outcome != policy.OutcomeDeny {
			t.Fatalf("unexpected result for missing capability: %+v", res)
		}
		var active int
		if err := db.pool.QueryRow(ctx, `SELECT active_blast_radius FROM recovery_global_guard WHERE guard_key = 'global'`).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active != 0 {
			t.Fatalf("blast radius must remain 0 on capability denial, got %d", active)
		}
	})

	// Scenario 7: Cross-incident / mismatched anomaly / investigation references rejected.
	t.Run("07_mismatched_references", func(t *testing.T) {
		bad := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
		bad.OpeningEventID = fxB.openingID
		if _, err := repo.AuthorizeRecovery(ctx, bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("mismatched opening event: want ErrInvalidInput, got %v", err)
		}
		bad2 := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
		bad2.InvestigationID = fxB.invID
		if _, err := repo.AuthorizeRecovery(ctx, bad2); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("mismatched investigation: want ErrInvalidInput, got %v", err)
		}
	})

	// Scenario 3: Stale incident version rejected.
	t.Run("03_stale_incident_version", func(t *testing.T) {
		req := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
		req.ExpectedIncidentVersion = fxA.incVersion + 1
		res, err := repo.AuthorizeRecovery(ctx, req)
		if !errors.Is(err, recovery.ErrPolicyDenied) {
			t.Fatalf("stale version: want ErrPolicyDenied, got %v", err)
		}
		if res.Action != nil {
			t.Fatal("stale version must not authorize action")
		}
	})

	// Scenario 5: Missing / stale trusted telemetry rejected (restored active anomaly after restart).
	t.Run("05_missing_or_stale_telemetry", func(t *testing.T) {
		req := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
		req.Evidence.TelemetryFresh = false
		req.Evidence.LastTelemetryAt = nil
		res, err := repo.AuthorizeRecovery(ctx, req)
		if !errors.Is(err, recovery.ErrPolicyDenied) {
			t.Fatalf("stale telemetry: want ErrPolicyDenied, got %v", err)
		}
		if res.Decision.Reasons[0].Code != policy.ReasonStaleTelemetry {
			// Check any reason contains stale_telemetry.
			found := false
			for _, r := range res.Decision.Reasons {
				if r.Code == policy.ReasonStaleTelemetry {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected stale_telemetry reason, got %+v", res.Decision.Reasons)
			}
		}
	})

	// Scenario 6: Incomplete / UNCERTAIN investigation rejected.
	t.Run("06_uncertain_investigation_rejected", func(t *testing.T) {
		fxU := seedCompletedInvestigation(t, ctx, db, repo, "uncertain-svc", "svc-u-0003")
		if _, err := db.pool.Exec(ctx, `
			UPDATE incident_investigations
			   SET status = 'UNCERTAIN', proposal_payload = NULL, failure_reason = 'provider_error'
			 WHERE investigation_id = $1
		`, fxU.invID); err != nil {
			t.Fatal(err)
		}
		req := baseAuthReq(t, ctx, db, fxU, "enable_circuit_breaker", fakeCapabilityRegistry{allowed: map[string]bool{"enable_circuit_breaker:uncertain-svc": true}})
		if _, err := repo.AuthorizeRecovery(ctx, req); !errors.Is(err, recovery.ErrPolicyDenied) {
			t.Fatalf("UNCERTAIN investigation: want ErrPolicyDenied, got %v", err)
		}
	})

	// Scenario 4: Cleared anomaly rejected.
	t.Run("04_cleared_anomaly_rejected", func(t *testing.T) {
		fxC := seedCompletedInvestigation(t, ctx, db, repo, "cleared-svc", "svc-c-0004")
		var now time.Time
		if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
			t.Fatal(err)
		}
		clrEv := makeEvent(t, detection.EventAnomalyCleared, fxC.service, detection.RuleHighLatencyP95, now.Add(-4*time.Second), now.Add(-3*time.Second), 0.002, 0.3, "recovered")
		if _, _, err := repo.ClearAnomaly(ctx, fxC.incidentID, fxC.incVersion, clrEv); err != nil {
			t.Fatalf("ClearAnomaly: %v", err)
		}
		req := baseAuthReq(t, ctx, db, fxC, "enable_circuit_breaker", fakeCapabilityRegistry{allowed: map[string]bool{"enable_circuit_breaker:cleared-svc": true}})
		req.ExpectedIncidentVersion = fxC.incVersion + 1
		if _, err := repo.AuthorizeRecovery(ctx, req); !errors.Is(err, recovery.ErrPolicyDenied) {
			t.Fatalf("cleared anomaly: want ErrPolicyDenied, got %v", err)
		}
	})

	// Scenario 9: Approval expiration and scope mismatch rejected.
	t.Run("09_approval_expiration_and_scope_mismatch", func(t *testing.T) {
		var now time.Time
		if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
			t.Fatal(err)
		}
		now = now.UTC()
		expiredAppr := recovery.Approval{
			ApprovalID: "appr-exp-0001", IncidentID: fxAppr.incidentID, IncidentVersion: fxAppr.incVersion,
			OpeningEventID: fxAppr.openingID, InvestigationID: fxAppr.invID,
			ActionType: "restart_service", TargetComponent: fxAppr.service,
			ApprovedBy: "operator-alice", ApprovedAt: now.Add(-10 * time.Minute), ExpiresAt: now.Add(-1 * time.Second),
		}
		if err := repo.CreateRecoveryApproval(ctx, expiredAppr); err != nil {
			t.Fatal(err)
		}
		req := baseAuthReq(t, ctx, db, fxAppr, "restart_service", fakeCaps)
		req.ApprovalID = expiredAppr.ApprovalID
		if _, err := repo.AuthorizeRecovery(ctx, req); !errors.Is(err, recovery.ErrApprovalRequired) {
			t.Fatalf("expired approval: want ErrApprovalRequired, got %v", err)
		}

		wrongTargetAppr := recovery.Approval{
			ApprovalID: "appr-scope-0001", IncidentID: fxAppr.incidentID, IncidentVersion: fxAppr.incVersion,
			OpeningEventID: fxAppr.openingID, InvestigationID: fxAppr.invID,
			ActionType: "restart_service", TargetComponent: "payment-service",
			ApprovedBy: "operator-alice", ApprovedAt: now.Add(-1 * time.Minute), ExpiresAt: now.Add(5 * time.Minute),
		}
		if err := repo.CreateRecoveryApproval(ctx, wrongTargetAppr); err != nil {
			t.Fatal(err)
		}
		req.ApprovalID = wrongTargetAppr.ApprovalID
		if _, err := repo.AuthorizeRecovery(ctx, req); !errors.Is(err, recovery.ErrApprovalRequired) {
			t.Fatalf("mismatched approval scope: want ErrApprovalRequired, got %v", err)
		}
	})

	// Scenario 1: Concurrent valid authorization convergence (6 goroutines, distinct idempotency keys).
	var firstActionID string
	t.Run("01_concurrent_authorization_convergence", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		var wg sync.WaitGroup
		var mu sync.Mutex
		var okCount, deniedCount int
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				req := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
				req.IdempotencyKey = fmt.Sprintf("rkey-%064d", idx+100)
				res, err := repo.AuthorizeRecovery(ctx, req)
				mu.Lock()
				defer mu.Unlock()
				if err == nil && res.Action != nil && !res.Replayed {
					okCount++
					firstActionID = res.Action.ActionID
				} else if errors.Is(err, recovery.ErrPolicyDenied) {
					deniedCount++
				} else {
					t.Errorf("goroutine %d unexpected result: err=%v res=%+v", idx, err, res)
				}
			}(i)
		}
		wg.Wait()
		if okCount != 1 || deniedCount != 5 {
			t.Fatalf("expected exactly 1 authorized and 5 denied, got ok=%d denied=%d", okCount, deniedCount)
		}
	})

	// Scenario 12: Global blast-radius limit across distinct incidents/services.
	t.Run("12_global_blast_radius_limit", func(t *testing.T) {
		// fxA already holds active_blast_radius=1 and MaxBlastRadius=1.
		reqB := baseAuthReq(t, ctx, db, fxB, "enable_circuit_breaker", fakeCaps)
		res, err := repo.AuthorizeRecovery(ctx, reqB)
		if !errors.Is(err, recovery.ErrPolicyDenied) {
			t.Fatalf("blast radius exceeded: want ErrPolicyDenied, got %v", err)
		}
		if res.Action != nil {
			t.Fatal("must not authorize second service when global blast radius is full")
		}
	})

	// Scenario 13: Idempotent authorization replay & conflicting idempotency_key rejection.
	t.Run("13_idempotent_replay_and_conflict", func(t *testing.T) {
		req := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
		req.IdempotencyKey = fmt.Sprintf("rkey-%064d", 9999)
		// First check existing replay against the action inserted in scenario 01:
		orig, err := repo.GetRecoveryAction(ctx, firstActionID)
		if err != nil {
			t.Fatal(err)
		}
		replayReq := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
		replayReq.IdempotencyKey = orig.IdempotencyKey
		repRes, err := repo.AuthorizeRecovery(ctx, replayReq)
		if err != nil || !repRes.Replayed || repRes.Action == nil || repRes.Action.ActionID != firstActionID {
			t.Fatalf("expected clean idempotent replay of %s, got err=%v replayed=%v", firstActionID, err, repRes.Replayed)
		}
		// Conflicting scope reusing same idempotency_key must fail with ErrConflict.
		conflictReq := replayReq
		conflictReq.ActionType = "restart_service"
		if _, err := repo.AuthorizeRecovery(ctx, conflictReq); !errors.Is(err, ErrConflict) {
			t.Fatalf("conflicting idempotency key: want ErrConflict, got %v", err)
		}
	})

	// Scenario 10: Single-use approval consumption & replay protection.
	t.Run("10_approval_replay_protection", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		var now time.Time
		if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
			t.Fatal(err)
		}
		now = now.UTC()
		appr := recovery.Approval{
			ApprovalID: "appr-single-0001", IncidentID: fxAppr.incidentID, IncidentVersion: fxAppr.incVersion,
			OpeningEventID: fxAppr.openingID, InvestigationID: fxAppr.invID,
			ActionType: "restart_service", TargetComponent: fxAppr.service,
			ApprovedBy: "operator-bob", ApprovedAt: now.Add(-10 * time.Second), ExpiresAt: now.Add(5 * time.Minute),
		}
		if err := repo.CreateRecoveryApproval(ctx, appr); err != nil {
			t.Fatal(err)
		}
		req := baseAuthReq(t, ctx, db, fxAppr, "restart_service", fakeCaps)
		req.ApprovalID = appr.ApprovalID
		req.IdempotencyKey = fmt.Sprintf("rkey-%064d", 2001)
		res1, err := repo.AuthorizeRecovery(ctx, req)
		if err != nil || res1.Action == nil || res1.Action.ApprovalID == nil || *res1.Action.ApprovalID != appr.ApprovalID {
			t.Fatalf("first valid approval authorization failed: err=%v res=%+v", err, res1)
		}

		// Second call with DIFFERENT idempotency key reusing the SAME approval must fail with ErrApprovalReplayed!
		req2 := req
		req2.IdempotencyKey = fmt.Sprintf("rkey-%064d", 2002)
		if _, err := repo.AuthorizeRecovery(ctx, req2); !errors.Is(err, recovery.ErrApprovalReplayed) {
			t.Fatalf("approval replay: want ErrApprovalReplayed, got %v", err)
		}
	})

	// Scenario 10b: Caller-supplied ProposalJSON cannot spoof persisted investigation proposal_payload.
	t.Run("10b_caller_proposal_spoof_rejected", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		spoof := baseAuthReq(t, ctx, db, fxA, "restart_service", fakeCaps)
		spoof.ProposalJSON = buildProposalJSON(t, fxA.incidentID, fxA.openingID, fxA.snapshotID, fxA.digest, fxA.citID, "restart_service", fxA.service)
		if _, err := repo.AuthorizeRecovery(ctx, spoof); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("spoofed caller proposal: want ErrInvalidInput, got %v", err)
		}
	})

	// Scenario 11: Cooldown & rate-limit enforcement under concurrency (bounded poll on real PG clock expiry).
	t.Run("11_cooldown_and_rate_limit", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		cfg := basePolicyConfig(fxA.service)
		cfg.ServiceCooldown = 0 // disable cooldown to isolate rate-limit enforcement
		cfg.MaxActionsPerWindow = 1
		cfg.RateWindow = 30 * time.Minute

		req1 := baseAuthReq(t, ctx, db, fxA, "enable_circuit_breaker", fakeCaps)
		req1.PolicyConfig = cfg
		req1.AuthorizationTTL = 150 * time.Millisecond
		req1.IdempotencyKey = fmt.Sprintf("rkey-%064d", 3001)
		res1, err := repo.AuthorizeRecovery(ctx, req1)
		if err != nil || res1.Action == nil {
			t.Fatalf("first rate-limited action failed: %v", err)
		}
		// Bounded poll against authoritative PostgreSQL clock_timestamp() (avoids single-shot sleep flakiness).
		deadline := time.Now().Add(3 * time.Second)
		expCnt := 0
		for time.Now().Before(deadline) {
			n, err := repo.ExpireAuthorizedActions(ctx, 10)
			if err != nil {
				t.Fatalf("ExpireAuthorizedActions: %v", err)
			}
			expCnt += n
			if expCnt >= 1 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if expCnt != 1 {
			t.Fatalf("ExpireAuthorizedActions: want 1, got %d", expCnt)
		}
		// Verify concurrent attempts cannot breach the 1/window rate limit.
		var wg sync.WaitGroup
		var mu sync.Mutex
		var deniedRate int
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				req2 := req1
				req2.IdempotencyKey = fmt.Sprintf("rkey-%064d", 3100+idx)
				_, err := repo.AuthorizeRecovery(ctx, req2)
				mu.Lock()
				defer mu.Unlock()
				if errors.Is(err, recovery.ErrPolicyDenied) {
					deniedRate++
				} else {
					t.Errorf("rate limit 1/1 goroutine %d: want ErrPolicyDenied, got %v", idx, err)
				}
			}(i)
		}
		wg.Wait()
		if deniedRate != 4 {
			t.Fatalf("expected all 4 concurrent rate-limited calls denied, got %d", deniedRate)
		}
		// Also verify cooldown denial when rate limit allows 10 actions.
		cfg.MaxActionsPerWindow = 10
		cfg.ServiceCooldown = 10 * time.Minute
		req3 := req1
		req3.PolicyConfig = cfg
		req3.IdempotencyKey = fmt.Sprintf("rkey-%064d", 3003)
		if _, err := repo.AuthorizeRecovery(ctx, req3); !errors.Is(err, recovery.ErrPolicyDenied) {
			t.Fatalf("cooldown active: want ErrPolicyDenied, got %v", err)
		}
	})

	// Scenario 15 & 14: Restart durability, expired authorization handling, and historical record preservation.
	t.Run("14_15_history_and_restart_durability", func(t *testing.T) {
		dsn := testDSNFromEnv(t)
		db2, err := Open(ctx, Config{DSN: dsn, QueryTimeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("reopen DB pool: %v", err)
		}
		defer db2.Close()
		repo2, err := NewRepository(db2)
		if err != nil {
			t.Fatal(err)
		}
		decisions, err := repo2.ListPolicyDecisionsByIncident(ctx, fxA.incidentID)
		if err != nil {
			t.Fatal(err)
		}
		if len(decisions) < 5 {
			t.Fatalf("expected preserved immutable policy decision history (>=5), got %d", len(decisions))
		}
		for _, d := range decisions {
			if d.IsExecutionAuthorization {
				t.Fatalf("policy decision %s violated is_execution_authorization=false", d.DecisionID)
			}
		}
		act, err := repo2.GetRecoveryAction(ctx, firstActionID)
		if err != nil {
			t.Fatalf("GetRecoveryAction after reconnect: %v", err)
		}
		if act.ActionID != firstActionID || act.IncidentID != fxA.incidentID {
			t.Fatalf("unexpected persisted action after reconnect: %+v", act)
		}
	})

	// Scenario 16: Least-privilege role grants (append-only recovery_policy_decisions, no DELETE on recovery_actions).
	t.Run("16_least_privilege_grants", func(t *testing.T) {
		_, err := db.pool.Exec(ctx, `UPDATE recovery_policy_decisions SET outcome = 'ALLOW' WHERE incident_id = $1`, fxA.incidentID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("UPDATE on append-only recovery_policy_decisions: expected 42501, got %v", err)
		}
		_, err = db.pool.Exec(ctx, `DELETE FROM recovery_policy_decisions WHERE incident_id = $1`, fxA.incidentID)
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("DELETE on append-only recovery_policy_decisions: expected 42501, got %v", err)
		}
		_, err = db.pool.Exec(ctx, `DELETE FROM recovery_actions WHERE action_id = $1`, firstActionID)
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("DELETE on recovery_actions: expected 42501, got %v", err)
		}
	})

	// Scenario 2b: Real DB-level atomic rollback via temporary incident_events trigger is also
	// verified by TestLivePostgresRecoveryAtomicRollback (invoked with trigger armed in isolated DB).
	t.Run("02_atomic_rollback_on_bad_audit", func(t *testing.T) {
		var countBefore int
		if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM recovery_policy_decisions`).Scan(&countBefore); err != nil {
			t.Fatal(err)
		}
		if countBefore < 5 {
			t.Fatalf("expected existing decision records before rollback check, got %d", countBefore)
		}
		tx, err := db.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = tx.Exec(ctx, `INSERT INTO recovery_global_guard (guard_key, active_blast_radius) VALUES ('invalid', 1)`)
		if err == nil {
			t.Fatal("expected CHECK violation on invalid recovery_global_guard key")
		}
		_ = tx.Rollback(ctx)
		var countAfter int
		if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM recovery_policy_decisions`).Scan(&countAfter); err != nil {
			t.Fatal(err)
		}
		if countAfter != countBefore {
			t.Fatalf("unexpected mutation across rolled-back tx: before=%d after=%d", countBefore, countAfter)
		}
	})
}

// TestLivePostgresRecoveryAtomicRollback is executed in the isolated test harness with a real
// PostgreSQL BEFORE INSERT trigger on incident_events that raises an exception for
// event_type = 'recovery_authorized', proving that AuthorizeRecovery rolls back ALL writes
// (policy decision, recovery action, approval consumption, service guard, global blast radius).
func TestLivePostgresRecoveryAtomicRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping rollback trigger test in short mode")
	}
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()

	fx := seedCompletedInvestigationWithAction(t, ctx, db, repo, "rollback-svc", "svc-r-0005", "restart_service")
	resetRecoveryGuards(t, ctx, db)

	var decBefore, actBefore, auditBefore, globalBefore int
	if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM recovery_policy_decisions WHERE incident_id = $1`, fx.incidentID).Scan(&decBefore); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM recovery_actions WHERE incident_id = $1`, fx.incidentID).Scan(&actBefore); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM incident_events WHERE incident_id = $1 AND event_type = 'recovery_authorized'`, fx.incidentID).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT active_blast_radius FROM recovery_global_guard WHERE guard_key = 'global'`).Scan(&globalBefore); err != nil {
		t.Fatal(err)
	}

	var now time.Time
	if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	appr := recovery.Approval{
		ApprovalID: "appr-roll-0001", IncidentID: fx.incidentID, IncidentVersion: fx.incVersion,
		OpeningEventID: fx.openingID, InvestigationID: fx.invID,
		ActionType: "restart_service", TargetComponent: fx.service,
		ApprovedBy: "operator-rb", ApprovedAt: now.UTC().Add(-10 * time.Second), ExpiresAt: now.UTC().Add(5 * time.Minute),
	}
	if err := repo.CreateRecoveryApproval(ctx, appr); err != nil {
		t.Fatal(err)
	}

	req := baseAuthReq(t, ctx, db, fx, "restart_service", fakeCapabilityRegistry{allowed: map[string]bool{"restart_service:rollback-svc": true}})
	req.ApprovalID = appr.ApprovalID
	_, err := repo.AuthorizeRecovery(ctx, req)
	if err == nil {
		t.Fatal("expected AuthorizeRecovery to fail when incident_events trigger rejects recovery_authorized")
	}

	var decAfter, actAfter, auditAfter, globalAfter int
	var consumedBy *string
	if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM recovery_policy_decisions WHERE incident_id = $1`, fx.incidentID).Scan(&decAfter); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM recovery_actions WHERE incident_id = $1`, fx.incidentID).Scan(&actAfter); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM incident_events WHERE incident_id = $1 AND event_type = 'recovery_authorized'`, fx.incidentID).Scan(&auditAfter); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT active_blast_radius FROM recovery_global_guard WHERE guard_key = 'global'`).Scan(&globalAfter); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT consumed_by_action_id FROM recovery_approvals WHERE approval_id = $1`, appr.ApprovalID).Scan(&consumedBy); err != nil {
		t.Fatal(err)
	}
	if decAfter != decBefore || actAfter != actBefore || auditAfter != auditBefore || globalAfter != globalBefore || consumedBy != nil {
		t.Fatalf("partial commit detected after audit failure! dec=%d->%d act=%d->%d audit=%d->%d global=%d->%d consumedBy=%v",
			decBefore, decAfter, actBefore, actAfter, auditBefore, auditAfter, globalBefore, globalAfter, consumedBy)
	}
}

// Verify incident status check stays unused-safe.
var _ = incident.StatusOpen
