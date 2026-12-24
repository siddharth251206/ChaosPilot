package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/reliability"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/verifier"
)

func TestLivePostgresReliabilityReportSuite(t *testing.T) {
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()

	// 1. Unknown incident / episode -> ErrNotFound.
	t.Run("unknown_incident_or_episode_returns_not_found", func(t *testing.T) {
		_, err := repo.GetEpisodeReliabilityReport(ctx, "inc-missing-0001", "anom-"+strings.Repeat("f", 64))
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	// 2. Full happy-path recovery episode + unrelated second episode in the same incident.
	t.Run("episode_isolation_and_causal_resolution", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		vcfg := verifier.DefaultConfig()
		vcfg.LookbackWindow = 60 * time.Second
		vcfg.VerificationTimeout = 5 * time.Minute
		vcfg.RequiredConsecutiveHealthy = 1
		vcfg.CheckPaymentDependency = false

		fx, _, v := seedVerifyingPipeline(t, ctx, db, repo, "rel01", vcfg)

		// Attach a second episode on a different rule so we verify episode isolation.
		var now time.Time
		_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
		curInc, err := repo.GetIncident(ctx, fx.incidentID)
		if err != nil {
			t.Fatal(err)
		}
		ep2 := makeEvent(t, detection.EventAnomalyOpened, fx.service, detection.RuleHighErrorRatio5xx, now.Add(-12*time.Second), now.Add(-2*time.Second), 0.30, 0.1, "err")
		if _, _, err := repo.AttachAnomaly(ctx, fx.incidentID, curInc.Version, ep2); err != nil {
			t.Fatalf("AttachAnomaly ep2: %v", err)
		}
		// Clear ep2 so only ep1's recovery verification proceeds to RESOLVED.
		curInc, _ = repo.GetIncident(ctx, fx.incidentID)
		ep2Clr := makeEvent(t, detection.EventAnomalyCleared, fx.service, detection.RuleHighErrorRatio5xx, now.Add(-1*time.Second), now, 0.0, 0.05, "ok")
		if _, _, err := repo.ClearAnomaly(ctx, fx.incidentID, curInc.Version, ep2Clr); err != nil {
			t.Fatalf("ClearAnomaly ep2: %v", err)
		}

		// Record 1 qualifying healthy post-window observation -> VERIFIED_RECOVERED + RESOLVED.
		t1 := v.MeasurementStartsAt.Add(5 * time.Second)
		if _, err := repo.RecordVerificationObservation(ctx, RecordVerificationObservationRequest{
			VerificationID: v.VerificationID, ExpectedVersion: v.Version,
			Snapshot: makeSnap(v.Service, t1, float64(t1.Add(-1*time.Second).UnixNano())/1e9, 30, 0.004, 0, 1),
		}); err != nil {
			t.Fatalf("RecordVerificationObservation: %v", err)
		}

		// Episode 1 report MUST include investigation and recovery; top-level incident.resolved_at
		// is exposed separately, while verification.incident_resolved_at MUST remain null because
		// no explicit action_id/verification_id linkage is persisted on RESOLVED lifecycle transitions.
		rep1, err := repo.GetEpisodeReliabilityReport(ctx, fx.incidentID, fx.openingID)
		if err != nil {
			t.Fatalf("GetEpisodeReliabilityReport ep1: %v", err)
		}
		if rep1.SnapshotIsolation != reliability.SnapshotIsolation {
			t.Fatalf("expected repeatable_read_only, got %s", rep1.SnapshotIsolation)
		}
		if rep1.Incident.Status != "RESOLVED" || rep1.Incident.ResolvedAt == nil {
			t.Fatalf("expected top-level RESOLVED incident metadata, got %+v", rep1.Incident)
		}
		if rep1.Anomaly.BreachConfirmationMS.ValueMS == nil {
			t.Fatalf("expected breach_confirmation_ms populated from opening event payload, got %+v", rep1.Anomaly)
		}
		if len(rep1.Investigations) != 1 || rep1.Investigations[0].DispatchMode != "manual" {
			t.Fatalf("expected 1 manual investigation on ep1, got %+v", rep1.Investigations)
		}
		if len(rep1.Recoveries) != 1 || rep1.Recoveries[0].Verification == nil {
			t.Fatalf("expected 1 recovery with verification on ep1, got %+v", rep1.Recoveries)
		}
		if rep1.Recoveries[0].Verification.IncidentResolvedAt != nil ||
			rep1.Recoveries[0].Verification.IncidentResolutionReason == nil ||
			*rep1.Recoveries[0].Verification.IncidentResolutionReason != "causal_resolution_linkage_not_persisted" {
			t.Fatalf("causal resolution attribution must stay null without persisted linkage, got %+v", rep1.Recoveries[0].Verification)
		}
		if rep1.ExternalGroundTruth.FaultInjectedAt.Value != nil ||
			rep1.ExternalGroundTruth.TTDMS.ValueMS != nil || rep1.ExternalGroundTruth.MTTRMS.ValueMS != nil {
			t.Fatalf("external fault_injected_at and TTD/MTTR must remain null: %+v", rep1.ExternalGroundTruth)
		}

		// Episode 2 report MUST stay isolated (0 investigations, 0 recoveries — NOT polluted by ep1!).
		rep2, err := repo.GetEpisodeReliabilityReport(ctx, fx.incidentID, ep2.EventID)
		if err != nil {
			t.Fatalf("GetEpisodeReliabilityReport ep2: %v", err)
		}
		if len(rep2.Investigations) != 0 || len(rep2.Recoveries) != 0 {
			t.Fatalf("ep2 must not aggregate ep1 investigations/recoveries: inv=%d rec=%d", len(rep2.Investigations), len(rep2.Recoveries))
		}
	})

	// 3. Episode with automatic dispatch job (no recovery action) reports dispatch timing separately.
	t.Run("automatic_dispatch_without_recovery", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		fx := seedCompletedInvestigationWithAction(t, ctx, db, repo, "order-service-rel02", "rel02", policy.ActionRemoveManagedLatencyToxic)
		var now time.Time
		_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
		now = now.UTC()
		jobID := "job-" + strings.Repeat("a", 32)
		if _, err := db.pool.Exec(ctx, `
			INSERT INTO investigation_dispatch_jobs (
				job_id, incident_id, opening_event_id, service, rule_id, status, reason, investigation_id,
				reserved_model_attempts, consumed_model_attempts, enqueued_at, claimed_at, completed_at, updated_at, version
			) VALUES ($1,$2,$3,$4,'http_p95_latency','DISPATCHED','completed',$5,2,1,$6,$7,$8,$8,3)
		`, jobID, fx.incidentID, fx.openingID, fx.service, fx.invID,
			now.Add(-8*time.Second), now.Add(-7*time.Second), now); err != nil {
			t.Fatalf("insert synthetic dispatch job: %v", err)
		}

		rep, err := repo.GetEpisodeReliabilityReport(ctx, fx.incidentID, fx.openingID)
		if err != nil {
			t.Fatalf("GetEpisodeReliabilityReport: %v", err)
		}
		if len(rep.Investigations) != 1 || rep.Investigations[0].DispatchMode != "automatic" || rep.Investigations[0].Dispatch == nil {
			t.Fatalf("expected 1 automatic investigation with dispatch details, got %+v", rep.Investigations)
		}
		if rep.Investigations[0].Dispatch.QueueWaitMS.ValueMS == nil || *rep.Investigations[0].Dispatch.QueueWaitMS.ValueMS < 900 {
			t.Fatalf("expected ~1000ms queue wait, got %+v", rep.Investigations[0].Dispatch.QueueWaitMS)
		}
		if len(rep.Recoveries) != 0 {
			t.Fatalf("expected 0 recoveries, got %d", len(rep.Recoveries))
		}
	})

	// 4. 101 investigations in PostgreSQL: linked dispatch job for omitted rev 101 MUST stay in
	//    unmatched_linked_dispatch_jobs (never unlinked_dispatch_jobs), with per-collection flags.
	t.Run("pg_101_investigations_truncation_preserves_linked_job_classification", func(t *testing.T) {
		resetRecoveryGuards(t, ctx, db)
		var now time.Time
		_ = db.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
		now = now.UTC()
		svc := "order-service-rel03"
		openEv := makeEvent(t, detection.EventAnomalyOpened, svc, detection.RuleHighLatencyP95, now.Add(-120*time.Second), now.Add(-110*time.Second), 1.5, 0.5, "lat")
		createdInc, _, err := repo.CreateIncident(ctx, "inc-rel03-0001", openEv)
		if err != nil {
			t.Fatalf("CreateIncident: %v", err)
		}

		digest := "sha256:" + strings.Repeat("1", 64)
		snapID := "evid-" + strings.Repeat("2", 64)
		lsk := "lsk-" + strings.Repeat("3", 64)
		var inv101 string
		for rev := 1; rev <= 101; rev++ {
			invID := fmt.Sprintf("inv-%032x", rev)
			if rev == 101 {
				inv101 = invID
			}
			reqAt := now.Add(time.Duration(rev-110) * time.Second)
			if _, err := db.pool.Exec(ctx, `
				INSERT INTO incident_investigations (
					investigation_id, schema_version, incident_id, opening_event_id, logical_scope_key,
					revision, attempt_number, status, snapshot_id, evidence_content_digest,
					frozen_context_digest, preparation_completed_at, prompt_version, provider_name,
					configured_model, execution_config_digest, requested_at, completed_at, updated_at,
					failure_reason, version
				) VALUES (
					$1,'1.0',$2,$3,$4,
					$5,1,'FAILED',$6,$7,
					$7,$8,'rca-v1.0','gemini',
					'gemini-3.1-flash-lite',$7,$8,$8,$8,
					'provider_error',2
				)
			`, invID, createdInc.IncidentID, openEv.EventID, lsk, rev, snapID, digest, reqAt); err != nil {
				t.Fatalf("insert investigation rev %d: %v", rev, err)
			}
		}

		jobID := "job-" + strings.Repeat("b", 32)
		if _, err := db.pool.Exec(ctx, `
			INSERT INTO investigation_dispatch_jobs (
				job_id, incident_id, opening_event_id, service, rule_id, status, reason, investigation_id,
				reserved_model_attempts, consumed_model_attempts, enqueued_at, claimed_at, completed_at, updated_at, version
			) VALUES ($1,$2,$3,$4,'http_p95_latency','DISPATCHED','completed',$5,2,1,$6,$7,$8,$8,3)
		`, jobID, createdInc.IncidentID, openEv.EventID, svc, inv101,
			now.Add(-5*time.Second), now.Add(-4*time.Second), now); err != nil {
			t.Fatalf("insert dispatch job for rev 101: %v", err)
		}

		rep, err := repo.GetEpisodeReliabilityReport(ctx, createdInc.IncidentID, openEv.EventID)
		if err != nil {
			t.Fatalf("GetEpisodeReliabilityReport: %v", err)
		}
		if !rep.Truncated || !rep.Truncation.Investigations || rep.Truncation.DispatchJobs || rep.Truncation.Recoveries {
			t.Fatalf("unexpected truncation flags: truncated=%v truncation=%+v", rep.Truncated, rep.Truncation)
		}
		if len(rep.Investigations) != 100 {
			t.Fatalf("expected 100 investigations, got %d", len(rep.Investigations))
		}
		if len(rep.UnlinkedDispatchJobs) != 0 {
			t.Fatalf("linked job for omitted rev 101 must NOT be in unlinked_dispatch_jobs: %+v", rep.UnlinkedDispatchJobs)
		}
		if len(rep.UnmatchedLinkedDispatchJobs) != 1 || rep.UnmatchedLinkedDispatchJobs[0].InvestigationID == nil || *rep.UnmatchedLinkedDispatchJobs[0].InvestigationID != inv101 {
			t.Fatalf("expected job for rev 101 in unmatched_linked_dispatch_jobs: %+v", rep.UnmatchedLinkedDispatchJobs)
		}
	})
}
