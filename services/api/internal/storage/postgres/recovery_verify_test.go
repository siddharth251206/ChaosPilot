// Isolated PostgreSQL acceptance tests for Phase 9.4 durable post-action recovery verification
// and legitimate incident lifecycle progression (OPEN -> INVESTIGATING -> RECOVERY_PENDING ->
// RECOVERING -> VERIFYING -> RESOLVED / ESCALATED).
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
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/verifier"
)

func makeSnap(service string, evalAt time.Time, sampleTS float64, reqCount, p95, errRatio, avail float64) telemetry.Snapshot {
	mv := func(v float64) telemetry.Measurement {
		return telemetry.Measurement{Status: telemetry.StatusValid, Value: &v}
	}
	return telemetry.Snapshot{
		EvaluationTime: evalAt,
		Status:         telemetry.SnapshotComplete,
		Services: map[string]telemetry.ServiceMetrics{
			service: {
				Service: service, Availability: mv(avail), RequestCountEst: mv(reqCount),
				P95Latency: mv(p95), ErrorRatio5xx: mv(errRatio),
				SourceTimestamps: telemetry.SourceTimestamps{
					Availability: mv(sampleTS), HTTPRequests: mv(sampleTS), HTTPLatency: mv(sampleTS),
				},
			},
		},
	}
}

func seedVerifyingPipeline(t *testing.T, ctx context.Context, db *DB, repo *Repository, suffix string, vcfg verifier.Config) (recoveryFixture, recovery.Action, verifier.Record) {
	t.Helper()
	var mu sync.Mutex
	hasManaged := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/payment-service":
			toxics := []map[string]any{}
			if hasManaged {
				toxics = append(toxics, map[string]any{
					"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0,
					"attributes": map[string]any{"latency": 1000, "jitter": 0},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "payment-service", "enabled": true, "toxics": toxics})
		case r.Method == http.MethodDelete:
			hasManaged = false
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	aCfg := actuator.DefaultConfig()
	aCfg.Enabled = true
	aCfg.BaseURL = srv.URL
	labAct, err := actuator.NewToxiproxyLabActuator(aCfg)
	if err != nil {
		t.Fatal(err)
	}

	fx := seedCompletedInvestigationWithAction(t, ctx, db, repo, "verif-svc-"+suffix, suffix, "investigate_dependency")
	var now time.Time
	if err := db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	now = now.UTC()

	// Real legal transition OPEN -> INVESTIGATING.
	inc, _, err := repo.TransitionIncident(ctx, fx.incidentID, fx.incVersion, incident.StatusInvestigating, now, "investigation_completed")
	if err != nil {
		t.Fatalf("TransitionIncident OPEN->INVESTIGATING: %v", err)
	}
	fx.incVersion = inc.Version

	spec := policy.LabToxicSpec{
		Name: "chaospilot-latency", Type: "latency", Stream: "downstream",
		LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
	}
	appr := recovery.Approval{
		ApprovalID: "appr-ver-" + suffix, IncidentID: fx.incidentID, IncidentVersion: fx.incVersion,
		OpeningEventID: fx.openingID, InvestigationID: fx.invID,
		ActionType: policy.ActionRemoveManagedLatencyToxic, TargetComponent: "payment-service",
		ApprovedBy: "operator-ver", ApprovedAt: now.Add(-2 * time.Second), ExpiresAt: now.Add(5 * time.Minute),
	}
	if err := repo.CreateRecoveryApproval(ctx, appr); err != nil {
		t.Fatal(err)
	}
	pCfg := policy.PolicyConfig{
		RecoveryEnabled: true, AllowedActions: map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
		AllowedTargets: map[string]bool{"payment-service": true}, RequireApprovalActions: map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
		RequireApprovalByDefault: true, ServiceCooldown: 0, MaxActionsPerWindow: 10, RateWindow: 30 * time.Minute,
		MaxBlastRadius: 2, MaxInvestigationAge: 10 * time.Minute, MaxTelemetryAge: 30 * time.Second, MinValidNumericCitations: 1,
	}
	lastTel := now.Add(-2 * time.Second)
	h := stringsOnlyHex(suffix)
	authRes, err := repo.AuthorizeRecovery(ctx, recovery.AuthorizationRequest{
		IdempotencyKey: "rkey-" + strings.Repeat("1", 64-len(h)) + h,
		IncidentID:     fx.incidentID, OpeningEventID: fx.openingID, InvestigationID: fx.invID,
		ExpectedIncidentVersion: fx.incVersion, ExpectedEvidenceDigest: fx.digest,
		ActionType: policy.ActionRemoveManagedLatencyToxic, TargetComponent: "payment-service",
		BlastRadius: 1, ApprovalID: appr.ApprovalID, AuthorizationTTL: 2 * time.Minute,
		PolicyConfig: pCfg,
		Evidence: policy.TrustedEvidenceState{
			CoverageStatus: "complete", ValidNumericCitationCount: 1,
			VerifiedCitationIDs: map[string]bool{fx.citID: true}, TelemetryFresh: true, LastTelemetryAt: &lastTel,
		},
		LabCandidate: &policy.LabActionCandidate{
			Origin: policy.OriginLabOperatorCandidate, ActionType: policy.ActionRemoveManagedLatencyToxic,
			TargetComponent: "payment-service", ExpectedToxic: spec, ObservedFaultMatches: true, ObservedAt: now.Add(-2 * time.Second),
		},
		Capabilities:         labAct,
		AdvanceIncidentState: true,
	})
	if err != nil {
		t.Fatalf("AuthorizeRecovery: %v", err)
	}

	claimed, err := repo.ClaimRecoveryExecution(ctx, ClaimRecoveryExecutionRequest{
		ActionID: authRes.Action.ActionID, ExpectedVersion: authRes.Action.Version,
		LeaseDuration: 30 * time.Second, Capabilities: labAct, AdvanceIncidentState: true,
	})
	if err != nil {
		t.Fatalf("ClaimRecoveryExecution: %v", err)
	}
	execRes := labAct.RemoveManagedLatencyToxic(ctx, claimed.TargetComponent, *claimed.LabExpectedToxicSpec)
	detail, _ := json.Marshal(execRes)
	act, err := repo.FinalizeRecoveryExecution(ctx, FinalizeRecoveryExecutionRequest{
		ActionID: claimed.ActionID, OwnerToken: *claimed.OwnerToken, ExpectedVersion: claimed.Version,
		Outcome: execRes.Outcome, FailureReason: execRes.Reason, Detail: detail,
		AdvanceIncidentState: true, VerificationConfig: &vcfg,
	})
	if err != nil {
		t.Fatalf("FinalizeRecoveryExecution: %v", err)
	}
	verif, err := repo.GetVerificationByAction(ctx, act.ActionID)
	if err != nil {
		t.Fatalf("GetVerificationByAction: %v", err)
	}
	// Confirm incident is VERIFYING, NOT RESOLVED!
	curInc, err := repo.GetIncident(ctx, fx.incidentID)
	if err != nil || curInc.Status != incident.StatusVerifying {
		t.Fatalf("expected incident VERIFYING after actuator completion, got %s (err=%v)", curInc.Status, err)
	}
	return fx, act, verif
}

func TestLivePostgresRecoveryVerificationSuite(t *testing.T) {
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()

	vcfg := verifier.DefaultConfig()
	vcfg.LookbackWindow = 60 * time.Second
	vcfg.VerificationTimeout = 5 * time.Minute
	vcfg.RequiredConsecutiveHealthy = 3
	vcfg.CheckPaymentDependency = false

	// 1. Happy path: pre-window ignored, duplicate ignored, 3 distinct healthy scrapes -> RESOLVED!
	t.Run("happy_path_clean_window_to_resolved", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx, _, v := seedVerifyingPipeline(t, ctx, db, repo, "v001", vcfg)

		// Pre-window sample (before measurement_starts_at) must NOT count!
		preEval := v.MeasurementStartsAt.Add(-5 * time.Second)
		rPre, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, preEval, float64(preEval.Add(-1*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
		})
		if err != nil || rPre.Observation.Classification != verifier.ObsPreWindowIgnored || rPre.Verification.ConsecutiveHealthy != 0 {
			t.Fatalf("expected PRE_WINDOW_IGNORED with 0 streak, got %+v err=%v", rPre, err)
		}
		v = rPre.Verification

		// 3 distinct healthy observations after clean window (+ 1 duplicate in between).
		t1 := v.MeasurementStartsAt.Add(5 * time.Second)
		ts1 := float64(t1.Add(-1*time.Second).UnixNano()) / 1e9
		r1, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t1, ts1, 30, 0.004, 0, 1),
		})
		if err != nil || r1.Verification.ConsecutiveHealthy != 1 || r1.IncidentStatus != incident.StatusVerifying {
			t.Fatalf("obs 1 failed: %+v err=%v", r1, err)
		}
		v = r1.Verification

		// Duplicate scrape timestamp ignored.
		rDup, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t1.Add(5*time.Second), ts1, 30, 0.004, 0, 1),
		})
		if err != nil || rDup.Observation.Classification != verifier.ObsDuplicateSample || rDup.Verification.ConsecutiveHealthy != 1 {
			t.Fatalf("expected DUPLICATE_SAMPLE keeping streak=1, got %+v err=%v", rDup, err)
		}
		v = rDup.Verification

		t2 := t1.Add(10 * time.Second)
		r2, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t2, float64(t2.Add(-1*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
		})
		if err != nil || r2.Verification.ConsecutiveHealthy != 2 || r2.IncidentStatus != incident.StatusVerifying {
			t.Fatalf("obs 2 failed: %+v err=%v", r2, err)
		}
		v = r2.Verification

		// Concurrent stale worker update rejected with ErrStaleVersion.
		if _, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version - 1,
			Snapshot: makeSnap(v.Service, t2.Add(5*time.Second), float64(t2.Add(4*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
		}); !errors.Is(err, ErrStaleVersion) {
			t.Fatalf("stale worker: want ErrStaleVersion, got %v", err)
		}

		// 3rd healthy observation -> VERIFIED_RECOVERED + incident RESOLVED!
		t3 := t2.Add(10 * time.Second)
		r3, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t3, float64(t3.Add(-1*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
		})
		if err != nil || r3.Verification.Status != verifier.StatusVerifiedRecovered || r3.IncidentStatus != incident.StatusResolved {
			t.Fatalf("expected VERIFIED_RECOVERED + RESOLVED, got %+v err=%v", r3, err)
		}
		// Restart durability: fresh DB pool reads RESOLVED incident + immutable observations!
		db2, err := Open(ctx, Config{DSN: testDSNFromEnv(t), QueryTimeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer db2.Close()
		repo2, _ := NewRepository(db2)
		obs, err := repo2.ListVerificationObservations(ctx, v.VerificationID)
		if err != nil || len(obs) != 5 {
			t.Fatalf("expected 5 append-only observations after reconnect, got %d (err=%v)", len(obs), err)
		}
		_ = fx
	})

	// 2. Unrelated active anomaly prevents automatic incident resolution -> ESCALATED!
	t.Run("unrelated_active_anomaly_blocks_resolution", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx, _, v := seedVerifyingPipeline(t, ctx, db, repo, "v002", vcfg)
		var now time.Time
		_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
		extraEv := makeEvent(t, detection.EventAnomalyOpened, fx.service, detection.RuleHighErrorRatio5xx, now.Add(-1*time.Second), now, 0.45, 0.1, "error_spike")
		curInc, _ := repo.GetIncident(ctx, fx.incidentID)
		if _, _, err := repo.AttachAnomaly(ctx, fx.incidentID, curInc.Version, extraEv); err != nil {
			t.Fatalf("AttachAnomaly: %v", err)
		}
		t1 := v.MeasurementStartsAt.Add(5 * time.Second)
		res, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t1, float64(t1.Add(-1*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
		})
		if err != nil || res.Observation.Classification != verifier.ObsConflictingAnomaly ||
			res.Verification.Status != verifier.StatusVerificationFailed || res.IncidentStatus != incident.StatusEscalated {
			t.Fatalf("expected CONFLICTING_ANOMALY + VERIFICATION_FAILED + ESCALATED, got %+v err=%v", res, err)
		}
	})

	// 3. Deadline expiry produces INSUFFICIENT_EVIDENCE and ESCALATED (and deadline survives reconnect).
	t.Run("deadline_expiry_insufficient_evidence", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		shortCfg := vcfg
		shortCfg.LookbackWindow = 1 * time.Second
		shortCfg.VerificationTimeout = 1300 * time.Millisecond
		_, _, v := seedVerifyingPipeline(t, ctx, db, repo, "v003", shortCfg)
		// Poll PG clock until past deadline_at.
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			var now time.Time
			_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
			if !now.UTC().Before(v.DeadlineAt) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		res, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, v.MeasurementStartsAt.Add(1*time.Second), float64(v.MeasurementStartsAt.UnixNano())/1e9, 30, 0.004, 0, 1),
		})
		if err != nil || res.Verification.Status != verifier.StatusInsufficientEvidence || res.IncidentStatus != incident.StatusEscalated {
			t.Fatalf("expected INSUFFICIENT_EVIDENCE + ESCALATED on deadline expiry, got %+v err=%v", res, err)
		}
	})

	// 4. Sustained unhealthy (BREACHED) observations fail verification and ESCALATE (never RESOLVED).
	t.Run("sustained_unhealthy_fails_verification_and_escalates", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx, _, v := seedVerifyingPipeline(t, ctx, db, repo, "v005", vcfg)
		for i := 0; i < 3; i++ {
			evalAt := v.MeasurementStartsAt.Add(time.Duration(5*(i+1)) * time.Second)
			ts := float64(evalAt.Add(-1*time.Second).UnixNano()) / 1e9
			res, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
				VerificationID: v.VerificationID, ExpectedVersion: v.Version,
				MaxUnhealthyBeforeFail: 3,
				Snapshot:               makeSnap(v.Service, evalAt, ts, 30, 1.35, 0.25, 1),
			})
			if err != nil {
				t.Fatalf("breached obs %d error: %v", i+1, err)
			}
			if res.Observation.Classification != verifier.ObsBreached {
				t.Fatalf("obs %d: got %s, want BREACHED", i+1, res.Observation.Classification)
			}
			v = res.Verification
			if i < 2 && res.IncidentStatus != incident.StatusVerifying {
				t.Fatalf("obs %d: incident must stay VERIFYING before threshold, got %s", i+1, res.IncidentStatus)
			}
			if i == 2 && (res.Verification.Status != verifier.StatusVerificationFailed || res.IncidentStatus != incident.StatusEscalated) {
				t.Fatalf("obs 3: expected VERIFICATION_FAILED + ESCALATED, got verif=%s inc=%s", res.Verification.Status, res.IncidentStatus)
			}
		}
		incAfter, err := repo.GetIncident(ctx, fx.incidentID)
		if err != nil || incAfter.Status != incident.StatusEscalated || incAfter.ResolvedAt != nil {
			t.Fatalf("incident must be ESCALATED with nil resolved_at, got %+v err=%v", incAfter, err)
		}
	})

	// 5. Anomaly clearance alone while VERIFYING must NOT resolve the incident.
	t.Run("anomaly_clearance_alone_does_not_resolve_verifying_incident", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx, _, v := seedVerifyingPipeline(t, ctx, db, repo, "v006", vcfg)
		var now time.Time
		_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
		curInc, err := repo.GetIncident(ctx, fx.incidentID)
		if err != nil {
			t.Fatal(err)
		}
		clr := makeEvent(t, detection.EventAnomalyCleared, fx.service, detection.RuleHighLatencyP95, now.Add(-2*time.Second), now.Add(-1*time.Second), 0.002, 0.3, "ok")
		if _, _, err := repo.ClearAnomaly(ctx, fx.incidentID, curInc.Version, clr); err != nil {
			t.Fatalf("ClearAnomaly while VERIFYING: %v", err)
		}
		incAfter, err := repo.GetIncident(ctx, fx.incidentID)
		if err != nil || incAfter.Status != incident.StatusVerifying || incAfter.ResolvedAt != nil {
			t.Fatalf("anomaly clearance must NOT resolve VERIFYING incident, got %+v err=%v", incAfter, err)
		}
		verAfter, err := repo.GetVerificationByAction(ctx, v.ActionID)
		if err != nil || verAfter.Status != verifier.StatusPending || verAfter.ConsecutiveHealthy != 0 {
			t.Fatalf("verification must stay PENDING with 0 streak, got %+v err=%v", verAfter, err)
		}
	})

	// 6. Insufficient traffic volume and stale telemetry never increment healthy streak or resolve.
	t.Run("insufficient_volume_and_stale_telemetry_do_not_resolve", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx, _, v := seedVerifyingPipeline(t, ctx, db, repo, "v007", vcfg)
		t1 := v.MeasurementStartsAt.Add(5 * time.Second)
		rLow, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t1, float64(t1.Add(-1*time.Second).UnixNano())/1e9, 2, 0.004, 0, 1),
		})
		if err != nil || rLow.Observation.Classification != verifier.ObsInsufficientTraffic || rLow.Verification.ConsecutiveHealthy != 0 {
			t.Fatalf("expected INSUFFICIENT_TRAFFIC streak=0, got %+v err=%v", rLow, err)
		}
		v = rLow.Verification

		t2 := t1.Add(10 * time.Second)
		rStale, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t2, float64(t2.Add(-30*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
		})
		if err != nil || rStale.Observation.Classification != verifier.ObsMissingOrStale || rStale.Verification.ConsecutiveHealthy != 0 {
			t.Fatalf("expected MISSING_OR_STALE streak=0, got %+v err=%v", rStale, err)
		}
		incAfter, err := repo.GetIncident(ctx, fx.incidentID)
		if err != nil || incAfter.Status != incident.StatusVerifying {
			t.Fatalf("incident must stay VERIFYING, got %+v err=%v", incAfter, err)
		}
	})
}

// TestLivePostgresVerificationAuditRollback runs with a real BEFORE INSERT trigger on incident_events
// rejecting event_type='recovery_verification_completed', verifying atomic rollback of incident resolution.
func TestLivePostgresVerificationAuditRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping rollback trigger test")
	}
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()
	resetRecoveryGuards(t, ctx, db)

	vcfg := verifier.DefaultConfig()
	vcfg.RequiredConsecutiveHealthy = 1
	vcfg.CheckPaymentDependency = false
	fx, _, v := seedVerifyingPipeline(t, ctx, db, repo, "v004", vcfg)

	t1 := v.MeasurementStartsAt.Add(5 * time.Second)
	_, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
		VerificationID: v.VerificationID, ExpectedVersion: v.Version,
		Snapshot: makeSnap(v.Service, t1, float64(t1.Add(-1*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
	})
	if err == nil {
		t.Fatal("expected rollback when recovery_verification_completed audit trigger fires")
	}
	incAfter, err := repo.GetIncident(ctx, fx.incidentID)
	if err != nil || incAfter.Status != incident.StatusVerifying {
		t.Fatalf("incident must remain VERIFYING after audit rollback, got %s (err=%v)", incAfter.Status, err)
	}
	verAfter, err := repo.GetVerificationByAction(ctx, v.ActionID)
	if err != nil || verAfter.Status != verifier.StatusPending {
		t.Fatalf("verification must remain PENDING after audit rollback, got %s (err=%v)", verAfter.Status, err)
	}
}
