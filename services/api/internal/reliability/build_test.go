package reliability

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func intPtr(v int) *int         { return &v }
func fltPtr(v float64) *float64 { return &v }
func tPtr(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}
func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("parse time %q: %v", s, err)
	}
	return parsed.UTC()
}

// TestBuildReport_SyntheticExp019Fixture reconstructs the Experiment 019 timeline as a
// clearly labeled SYNTHETIC test fixture verifying manual investigation, exact durations,
// and strict non-fabrication of causal incident resolution attribution.
func TestBuildReport_SyntheticExp019Fixture(t *testing.T) {
	firstObs := mustTime(t, "2026-12-23T17:57:08.772000Z")
	confirmed := mustTime(t, "2026-12-23T17:57:18.772448Z")
	cleared := mustTime(t, "2026-12-23T17:59:24.202785Z")
	invReq := mustTime(t, "2026-12-23T17:57:47.757785Z")
	invStart := mustTime(t, "2026-12-23T17:57:47.781064Z")
	invDone := mustTime(t, "2026-12-23T17:57:51.435395Z")
	actAuth := mustTime(t, "2026-12-23T17:58:18.856931Z")
	actStart := mustTime(t, "2026-12-23T17:58:18.892567Z")
	actDone := mustTime(t, "2026-12-23T17:58:18.912414Z")
	verMeas := actDone.Add(60 * time.Second)
	resolved := mustTime(t, "2026-12-23T17:59:29.187252Z")
	openID := "anom-" + strings.Repeat("a", 64)

	rep, err := BuildReport(BuildInput{
		GeneratedAt: mustTime(t, "2026-12-24T17:15:00Z"),
		Incident: IncidentSection{
			IncidentID: "inc-synth-exp019", Service: "order-service", Status: "RESOLVED",
			OpenedAt: confirmed, UpdatedAt: resolved, ResolvedAt: tPtr(resolved), Version: 23,
		},
		OpeningEventID:  openID,
		RuleID:          "http_p95_latency",
		FirstObservedAt: tPtr(firstObs),
		ConfirmedAt:     confirmed,
		ClearedAt:       tPtr(cleared),
		Investigations: []InvestigationRecord{{
			InvestigationID: "inv-synth-019", Revision: 1, Status: "COMPLETED",
			ConfiguredModel: "gemini-3.1-flash-lite", ModelVersion: strPtr("gemini-3.1-flash-lite"),
			RequestedAt: invReq, StartedAt: tPtr(invStart), CompletedAt: tPtr(invDone),
			DurationMS: fltPtr(3639.925), ModelRequestsInitiated: intPtr(1), ModelResponsesCompleted: intPtr(1),
			ValidationRetries: intPtr(0), EvidenceFetches: intPtr(0),
			PromptTokens: intPtr(22163), OutputTokens: intPtr(1122), TotalTokens: intPtr(23285),
		}},
		Recoveries: []RecoveryRecord{{
			ActionID: "ract-synth-019", OpeningEventID: openID, InvestigationID: "inv-synth-019",
			PolicyDecisionID: "pdec-synth-019", AuthorizationOutcome: "ALLOW",
			ActionType: "remove_managed_latency_toxic", TargetComponent: "payment-service",
			Status: "COMPLETED", AuthorizedAt: actAuth, ExecutionStartedAt: tPtr(actStart),
			ExecutionCompletedAt: tPtr(actDone), ExecutionOutcome: strPtr("confirmed_removed"),
			RecoveryVerificationStatus: "VERIFIED_RECOVERED",
			Verification: &VerificationRecord{
				VerificationID: "rver-synth-019", ActionID: "ract-synth-019", Status: "VERIFIED_RECOVERED",
				StartedAt: actDone, MeasurementStartsAt: verMeas, CompletedAt: tPtr(resolved),
				TotalObservations: 15, ConsecutiveHealthy: 3, ConsecutiveUnhealthy: 0,
				OutcomeReason: strPtr("sustained_healthy_recovery_verified"),
			},
		}},
	})
	if err != nil {
		t.Fatalf("BuildReport: %v", err)
	}
	if rep.Investigations[0].DispatchMode != "manual" || rep.Investigations[0].Dispatch != nil {
		t.Fatalf("expected manual investigation, got %+v", rep.Investigations[0])
	}
	if rep.Recoveries[0].ExecutionDurationMS.ValueMS == nil || math.Abs(*rep.Recoveries[0].ExecutionDurationMS.ValueMS-19.847) > 0.001 {
		t.Fatalf("expected 19.847 ms execution duration, got %+v", rep.Recoveries[0].ExecutionDurationMS)
	}
	if rep.Recoveries[0].Verification.DurationMS.ValueMS == nil || math.Abs(*rep.Recoveries[0].Verification.DurationMS.ValueMS-70274.838) > 0.01 {
		t.Fatalf("expected 70274.838 ms verification duration, got %+v", rep.Recoveries[0].Verification.DurationMS)
	}
	// Current incident.resolved_at remains exposed separately as current incident metadata.
	if rep.Incident.ResolvedAt == nil || !rep.Incident.ResolvedAt.Equal(resolved) {
		t.Fatalf("expected top-level incident.resolved_at preserved, got %+v", rep.Incident)
	}
	// Episode-specific causal resolution attribution MUST remain null without persisted ID linkage.
	if rep.Recoveries[0].Verification.IncidentResolvedAt != nil {
		t.Fatalf("expected nil causal resolution link, got %+v", rep.Recoveries[0].Verification)
	}
	if rep.Recoveries[0].Verification.IncidentResolutionReason == nil ||
		*rep.Recoveries[0].Verification.IncidentResolutionReason != "causal_resolution_linkage_not_persisted" {
		t.Fatalf("unexpected resolution reason: %+v", rep.Recoveries[0].Verification.IncidentResolutionReason)
	}
	// External ground-truth timestamp and TTD/TTR/MTTD/MTTR MUST remain explicitly null.
	if rep.ExternalGroundTruth.FaultInjectedAt.Value != nil ||
		rep.ExternalGroundTruth.FaultInjectedAt.UnavailableReason == nil ||
		*rep.ExternalGroundTruth.FaultInjectedAt.UnavailableReason != "external_ground_truth_not_persisted" {
		t.Fatalf("fault_injected_at must remain null with reason: %+v", rep.ExternalGroundTruth.FaultInjectedAt)
	}
	if rep.ExternalGroundTruth.TTDMS.ValueMS != nil || rep.ExternalGroundTruth.MTTRMS.ValueMS != nil {
		t.Fatalf("external TTD/MTTR must never be fabricated: %+v", rep.ExternalGroundTruth)
	}
	if rep.Truncated || rep.Truncation.Investigations || rep.Truncation.DispatchJobs || rep.Truncation.Recoveries {
		t.Fatalf("expected untruncated report, got truncated=%v truncation=%+v", rep.Truncated, rep.Truncation)
	}
}

// TestBuildReport_CoincidentTimestampsDoNotAttributeCausalResolution proves that an unrelated
// historical recovery attempt whose verification completed at the exact same instant (0ms delta)
// as incident.resolved_at is NEVER credited with causing incident resolution.
func TestBuildReport_CoincidentTimestampsDoNotAttributeCausalResolution(t *testing.T) {
	base := mustTime(t, "2026-12-23T17:50:00Z")
	coincident := mustTime(t, "2026-12-23T17:59:29.187252Z")
	openID := "anom-" + strings.Repeat("e", 64)

	rep, err := BuildReport(BuildInput{
		GeneratedAt: coincident.Add(time.Minute),
		Incident: IncidentSection{
			IncidentID: "inc-coincident-001", Service: "order-service", Status: "RESOLVED",
			OpenedAt: base, UpdatedAt: coincident, ResolvedAt: tPtr(coincident), Version: 12,
		},
		OpeningEventID: openID,
		RuleID:         "http_p95_latency",
		ConfirmedAt:    base,
		Recoveries: []RecoveryRecord{
			{
				ActionID: "ract-unrelated-historical", OpeningEventID: openID, InvestigationID: "inv-hist-1",
				PolicyDecisionID: "pdec-hist-1", AuthorizationOutcome: "ALLOW",
				ActionType: "remove_managed_latency_toxic", TargetComponent: "payment-service",
				Status: "COMPLETED", AuthorizedAt: base.Add(time.Minute),
				ExecutionStartedAt:         tPtr(base.Add(61 * time.Second)),
				ExecutionCompletedAt:       tPtr(base.Add(62 * time.Second)),
				ExecutionOutcome:           strPtr("confirmed_removed"),
				RecoveryVerificationStatus: "VERIFIED_RECOVERED",
				Verification: &VerificationRecord{
					VerificationID: "rver-unrelated-historical", ActionID: "ract-unrelated-historical",
					Status: "VERIFIED_RECOVERED", StartedAt: base.Add(62 * time.Second),
					MeasurementStartsAt: base.Add(122 * time.Second),
					CompletedAt:         tPtr(coincident), // exact 0ms coincidence with incident.resolved_at
					TotalObservations:   10, ConsecutiveHealthy: 3,
				},
			},
			{
				ActionID: "ract-also-coincident", OpeningEventID: openID, InvestigationID: "inv-hist-2",
				PolicyDecisionID: "pdec-hist-2", AuthorizationOutcome: "ALLOW",
				ActionType: "remove_managed_latency_toxic", TargetComponent: "payment-service",
				Status: "COMPLETED", AuthorizedAt: base.Add(2 * time.Minute),
				RecoveryVerificationStatus: "VERIFIED_RECOVERED",
				Verification: &VerificationRecord{
					VerificationID: "rver-also-coincident", ActionID: "ract-also-coincident",
					Status: "VERIFIED_RECOVERED", StartedAt: base.Add(2 * time.Minute),
					MeasurementStartsAt: base.Add(3 * time.Minute),
					CompletedAt:         tPtr(coincident), // second coincident completion
					TotalObservations:   10, ConsecutiveHealthy: 3,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildReport: %v", err)
	}
	if rep.Incident.ResolvedAt == nil || !rep.Incident.ResolvedAt.Equal(coincident) {
		t.Fatalf("top-level incident.resolved_at must remain exposed as incident metadata: %+v", rep.Incident)
	}
	for _, r := range rep.Recoveries {
		if r.Verification.IncidentResolvedAt != nil {
			t.Fatalf("action %s must not claim causal resolution from timestamp coincidence: %+v", r.ActionID, r.Verification)
		}
		if r.Verification.IncidentResolutionReason == nil ||
			*r.Verification.IncidentResolutionReason != "causal_resolution_linkage_not_persisted" {
			t.Fatalf("action %s unexpected resolution reason: %+v", r.ActionID, r.Verification.IncidentResolutionReason)
		}
	}
}

// TestBuildReport_SyntheticExp020Fixture verifies automatic dispatch metrics separately from model duration.
func TestBuildReport_SyntheticExp020Fixture(t *testing.T) {
	confirmed := mustTime(t, "2026-12-24T16:57:50.626037Z")
	enq := mustTime(t, "2026-12-24T16:57:50.660482Z")
	claimed := mustTime(t, "2026-12-24T16:57:51.597305Z")
	invReq := mustTime(t, "2026-12-24T16:57:51.791781Z")
	invStart := mustTime(t, "2026-12-24T16:57:51.803371Z")
	invDone := mustTime(t, "2026-12-24T16:57:57.776149Z")
	dispDone := mustTime(t, "2026-12-24T16:57:57.782014Z")
	invID := "inv-synth-020"
	openID := "anom-" + strings.Repeat("b", 64)

	rep, err := BuildReport(BuildInput{
		GeneratedAt: mustTime(t, "2026-12-24T17:15:00Z"),
		Incident: IncidentSection{
			IncidentID: "inc-synth-exp020", Service: "order-service", Status: "OPEN",
			OpenedAt: confirmed, UpdatedAt: dispDone, Version: 4,
		},
		OpeningEventID: openID, RuleID: "http_p95_latency", ConfirmedAt: confirmed,
		Investigations: []InvestigationRecord{{
			InvestigationID: invID, Revision: 1, Status: "COMPLETED",
			ConfiguredModel: "gemini-3.1-flash-lite", RequestedAt: invReq,
			StartedAt: tPtr(invStart), CompletedAt: tPtr(invDone), DurationMS: fltPtr(5963.847),
			ModelRequestsInitiated: intPtr(1), ModelResponsesCompleted: intPtr(1),
			ValidationRetries: intPtr(0), EvidenceFetches: intPtr(0),
			PromptTokens: intPtr(22199), OutputTokens: intPtr(1192), TotalTokens: intPtr(23391),
		}},
		DispatchJobs: []DispatchRecord{{
			JobID: "job-synth-020", InvestigationID: strPtr(invID), Status: "DISPATCHED", Reason: strPtr("completed"),
			EnqueuedAt: enq, ClaimedAt: tPtr(claimed), CompletedAt: tPtr(dispDone),
			ReservedModelAttempts: 2, ConsumedModelAttempts: intPtr(1),
		}},
	})
	if err != nil {
		t.Fatalf("BuildReport: %v", err)
	}
	gotInv := rep.Investigations[0]
	if gotInv.DispatchMode != "automatic" || gotInv.Dispatch == nil {
		t.Fatalf("expected automatic dispatch mode, got %+v", gotInv)
	}
	if gotInv.Dispatch.QueueWaitMS.ValueMS == nil || math.Abs(*gotInv.Dispatch.QueueWaitMS.ValueMS-936.823) > 0.001 {
		t.Fatalf("expected 936.823 ms queue wait, got %+v", gotInv.Dispatch.QueueWaitMS)
	}
	if *gotInv.Dispatch.TotalDispatchMS.ValueMS <= *gotInv.ModelWorkflowDurationMS.ValueMS {
		t.Fatalf("total dispatch duration must exceed model duration: disp=%v model=%v",
			*gotInv.Dispatch.TotalDispatchMS.ValueMS, *gotInv.ModelWorkflowDurationMS.ValueMS)
	}
	if len(rep.Recoveries) != 0 || len(rep.UnlinkedDispatchJobs) != 0 || len(rep.UnmatchedLinkedDispatchJobs) != 0 {
		t.Fatalf("unexpected extra entries: rec=%d unlinked=%d unmatched=%d",
			len(rep.Recoveries), len(rep.UnlinkedDispatchJobs), len(rep.UnmatchedLinkedDispatchJobs))
	}
	if rep.Anomaly.BreachConfirmationMS.ValueMS != nil || *rep.Anomaly.BreachConfirmationMS.UnavailableReason != "first_observed_at_unavailable" {
		t.Fatalf("expected explicit unavailable reason for missing first_observed_at, got %+v", rep.Anomaly.BreachConfirmationMS)
	}
}

func TestBuildReport_EdgeCasesMultiRevisionIncompleteAndInvalidOrdering(t *testing.T) {
	base := mustTime(t, "2026-12-24T12:00:00Z")
	later := base.Add(10 * time.Second)
	earlier := base.Add(-5 * time.Second)
	openID := "anom-" + strings.Repeat("c", 64)
	otherOpenID := "anom-" + strings.Repeat("d", 64)
	negDur := -1.5
	nanDur := math.NaN()
	infDur := math.Inf(1)

	rep, err := BuildReport(BuildInput{
		GeneratedAt: later,
		Incident: IncidentSection{
			IncidentID: "inc-synth-edge", Service: "order-service", Status: "RESOLVED",
			OpenedAt: base, UpdatedAt: later, ResolvedAt: tPtr(later.Add(50 * time.Second)), Version: 5,
		},
		OpeningEventID:  openID,
		RuleID:          "http_p95_latency",
		FirstObservedAt: tPtr(later), // invalid ordering: first_observed > confirmed
		ConfirmedAt:     base,
		ClearedAt:       tPtr(earlier), // invalid ordering: cleared < confirmed
		Investigations: []InvestigationRecord{
			{
				InvestigationID: "inv-rev1", Revision: 1, Status: "UNCERTAIN", FailureReason: strPtr("provider_error"),
				ConfiguredModel: "gemini-3.5-flash-lite", RequestedAt: base, StartedAt: tPtr(base),
				CompletedAt: tPtr(later), DurationMS: &negDur,
				ModelRequestsInitiated: intPtr(1), ModelResponsesCompleted: intPtr(0),
			},
			{
				InvestigationID: "inv-rev2", Revision: 2, PreviousInvestigationID: strPtr("inv-rev1"),
				Status: "RUNNING", ConfiguredModel: "gemini-3.1-flash-lite", RequestedAt: later,
				DurationMS: &nanDur,
			},
			{
				InvestigationID: "inv-rev3", Revision: 3, PreviousInvestigationID: strPtr("inv-rev2"),
				Status: "TIMED_OUT", ConfiguredModel: "gemini-3.1-flash-lite", RequestedAt: later,
				StartedAt: tPtr(later), CompletedAt: tPtr(earlier), DurationMS: &infDur,
			},
		},
		DispatchJobs: []DispatchRecord{{
			JobID: "job-suppressed", Status: "SUPPRESSED", Reason: strPtr("service_cooldown"),
			EnqueuedAt: base, ClaimedAt: tPtr(earlier), CompletedAt: tPtr(base.Add(100 * time.Millisecond)),
			ReservedModelAttempts: 0,
		}},
		Recoveries: []RecoveryRecord{
			{
				// Belongs to a DIFFERENT episode -> must be filtered out!
				ActionID: "ract-other", OpeningEventID: otherOpenID, InvestigationID: "inv-other",
				PolicyDecisionID: "pdec-other", AuthorizationOutcome: "ALLOW", ActionType: "remove_managed_latency_toxic",
				TargetComponent: "payment-service", Status: "COMPLETED", AuthorizedAt: base,
				RecoveryVerificationStatus: "VERIFIED_RECOVERED",
			},
			{
				ActionID: "ract-incomplete", OpeningEventID: openID, InvestigationID: "inv-rev1",
				PolicyDecisionID: "pdec-inc", AuthorizationOutcome: "ALLOW", ActionType: "remove_managed_latency_toxic",
				TargetComponent: "payment-service", Status: "EXECUTING", AuthorizedAt: base,
				ExecutionStartedAt: tPtr(later), RecoveryVerificationStatus: "PENDING_VERIFICATION",
				Verification: &VerificationRecord{
					VerificationID: "rver-inc", ActionID: "ract-incomplete", Status: "PENDING",
					StartedAt: later, MeasurementStartsAt: later.Add(60 * time.Second),
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildReport: %v", err)
	}
	if rep.Anomaly.BreachConfirmationMS.ValueMS != nil || *rep.Anomaly.BreachConfirmationMS.UnavailableReason != "invalid_timestamp_ordering" {
		t.Fatalf("expected invalid_timestamp_ordering for breach confirmation, got %+v", rep.Anomaly.BreachConfirmationMS)
	}
	if rep.Anomaly.ActiveDurationMS.ValueMS != nil || *rep.Anomaly.ActiveDurationMS.UnavailableReason != "invalid_timestamp_ordering" {
		t.Fatalf("expected invalid_timestamp_ordering for active duration, got %+v", rep.Anomaly.ActiveDurationMS)
	}
	for i, inv := range rep.Investigations {
		if inv.ModelWorkflowDurationMS.ValueMS != nil || *inv.ModelWorkflowDurationMS.UnavailableReason != "invalid_persisted_duration" {
			t.Fatalf("inv[%d] invalid persisted duration must be null: %+v", i, inv.ModelWorkflowDurationMS)
		}
	}
	if rep.Investigations[1].StartedToCompletedMS.ValueMS != nil || *rep.Investigations[1].StartedToCompletedMS.UnavailableReason != "investigation_not_started" {
		t.Fatalf("expected investigation_not_started, got %+v", rep.Investigations[1].StartedToCompletedMS)
	}
	if rep.Investigations[2].StartedToCompletedMS.ValueMS != nil || *rep.Investigations[2].StartedToCompletedMS.UnavailableReason != "invalid_timestamp_ordering" {
		t.Fatalf("expected invalid_timestamp_ordering for started_to_completed_ms, got %+v", rep.Investigations[2].StartedToCompletedMS)
	}
	if rep.UnlinkedDispatchJobs[0].QueueWaitMS.ValueMS != nil || *rep.UnlinkedDispatchJobs[0].QueueWaitMS.UnavailableReason != "invalid_timestamp_ordering" {
		t.Fatalf("expected invalid_timestamp_ordering for queue_wait_ms, got %+v", rep.UnlinkedDispatchJobs[0].QueueWaitMS)
	}
	if len(rep.UnlinkedDispatchJobs) != 1 || rep.UnlinkedDispatchJobs[0].JobID != "job-suppressed" {
		t.Fatalf("expected suppressed unlinked dispatch job preserved, got %+v", rep.UnlinkedDispatchJobs)
	}
	if len(rep.Recoveries) != 1 || rep.Recoveries[0].ActionID != "ract-incomplete" {
		t.Fatalf("other-episode recovery must be excluded, got %+v", rep.Recoveries)
	}
	if rep.Recoveries[0].ExecutionDurationMS.ValueMS != nil || rep.Recoveries[0].Verification.IncidentResolvedAt != nil {
		t.Fatalf("incomplete recovery/verification must report null duration and resolution, got %+v", rep.Recoveries[0])
	}
	// Verify old fault_injection_time_ms field is absent from JSON output.
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if strings.Contains(string(raw), "fault_injection_time_ms") {
		t.Fatalf("deprecated fault_injection_time_ms must not appear in serialized JSON: %s", string(raw))
	}
	if !strings.Contains(string(raw), `"fault_injected_at"`) {
		t.Fatalf("expected fault_injected_at in serialized JSON")
	}
}

func TestBuildReport_PaginationAndTruncationBoundaries(t *testing.T) {
	base := mustTime(t, "2026-12-24T10:00:00Z")
	openID := "anom-" + strings.Repeat("1", 64)

	makeInvs := func(n int) []InvestigationRecord {
		out := make([]InvestigationRecord, 0, n)
		for i := 1; i <= n; i++ {
			out = append(out, InvestigationRecord{
				InvestigationID: fmt.Sprintf("inv-%03d", i),
				Revision:        i,
				Status:          "COMPLETED",
				ConfiguredModel: "gemini-3.1-flash-lite",
				RequestedAt:     base.Add(time.Duration(i) * time.Second),
			})
		}
		return out
	}
	makeDisps := func(n int) []DispatchRecord {
		out := make([]DispatchRecord, 0, n)
		for i := 1; i <= n; i++ {
			out = append(out, DispatchRecord{
				JobID:      fmt.Sprintf("job-%03d", i),
				Status:     "SUPPRESSED",
				Reason:     strPtr("service_cooldown"),
				EnqueuedAt: base.Add(time.Duration(i) * time.Second),
			})
		}
		return out
	}
	makeRecs := func(n int, invID string) []RecoveryRecord {
		out := make([]RecoveryRecord, 0, n)
		for i := 1; i <= n; i++ {
			out = append(out, RecoveryRecord{
				ActionID:                   fmt.Sprintf("ract-%03d", i),
				OpeningEventID:             openID,
				InvestigationID:            invID,
				PolicyDecisionID:           fmt.Sprintf("pdec-%03d", i),
				AuthorizationOutcome:       "DENY",
				ActionType:                 "remove_managed_latency_toxic",
				TargetComponent:            "payment-service",
				Status:                     "DENIED",
				AuthorizedAt:               base.Add(time.Duration(i) * time.Second),
				RecoveryVerificationStatus: "NOT_REQUIRED",
			})
		}
		return out
	}

	t.Run("exact_100_records_not_truncated", func(t *testing.T) {
		rep, err := BuildReport(BuildInput{
			GeneratedAt:    base.Add(time.Hour),
			Incident:       IncidentSection{IncidentID: "inc-b100", Service: "order-service", Status: "OPEN", OpenedAt: base, UpdatedAt: base, Version: 1},
			OpeningEventID: openID, RuleID: "http_p95_latency", ConfirmedAt: base,
			Investigations: makeInvs(100),
			DispatchJobs:   makeDisps(100),
			Recoveries:     makeRecs(100, "inv-100"),
		})
		if err != nil {
			t.Fatalf("BuildReport: %v", err)
		}
		if rep.Truncated || rep.Truncation.Investigations || rep.Truncation.DispatchJobs || rep.Truncation.Recoveries {
			t.Fatalf("exact 100 items must not truncate: truncated=%v truncation=%+v", rep.Truncated, rep.Truncation)
		}
		if len(rep.Investigations) != 100 || len(rep.UnlinkedDispatchJobs) != 100 || len(rep.Recoveries) != 100 {
			t.Fatalf("expected 100/100/100, got %d/%d/%d", len(rep.Investigations), len(rep.UnlinkedDispatchJobs), len(rep.Recoveries))
		}
		if rep.Investigations[0].DispatchMode != "manual" {
			t.Fatalf("untruncated investigation without job should be manual, got %s", rep.Investigations[0].DispatchMode)
		}
	})

	t.Run("101_investigations_keeps_linked_job_out_of_unlinked_and_preserves_recovery_revision", func(t *testing.T) {
		rep, err := BuildReport(BuildInput{
			GeneratedAt:    base.Add(time.Hour),
			Incident:       IncidentSection{IncidentID: "inc-b101-inv", Service: "order-service", Status: "OPEN", OpenedAt: base, UpdatedAt: base, Version: 1},
			OpeningEventID: openID, RuleID: "http_p95_latency", ConfirmedAt: base,
			Investigations: makeInvs(101),
			DispatchJobs: []DispatchRecord{
				{
					JobID: "job-for-omitted-101", InvestigationID: strPtr("inv-101"),
					Status: "DISPATCHED", Reason: strPtr("completed"), EnqueuedAt: base,
					ReservedModelAttempts: 2, ConsumedModelAttempts: intPtr(1),
				},
				{
					JobID: "job-genuinely-unlinked", Status: "SUPPRESSED", Reason: strPtr("service_cooldown"),
					EnqueuedAt: base.Add(time.Second),
				},
			},
			Recoveries: makeRecs(1, "inv-101"),
		})
		if err != nil {
			t.Fatalf("BuildReport: %v", err)
		}
		if !rep.Truncated || !rep.Truncation.Investigations || rep.Truncation.DispatchJobs || rep.Truncation.Recoveries {
			t.Fatalf("unexpected truncation flags: truncated=%v truncation=%+v", rep.Truncated, rep.Truncation)
		}
		if len(rep.Investigations) != 100 {
			t.Fatalf("expected 100 investigations, got %d", len(rep.Investigations))
		}
		if len(rep.UnlinkedDispatchJobs) != 1 || rep.UnlinkedDispatchJobs[0].JobID != "job-genuinely-unlinked" {
			t.Fatalf("linked job must NOT be labeled unlinked: %+v", rep.UnlinkedDispatchJobs)
		}
		if len(rep.UnmatchedLinkedDispatchJobs) != 1 || rep.UnmatchedLinkedDispatchJobs[0].JobID != "job-for-omitted-101" {
			t.Fatalf("expected job-for-omitted-101 in unmatched_linked_dispatch_jobs: %+v", rep.UnmatchedLinkedDispatchJobs)
		}
		if rep.Recoveries[0].InvestigationID != "inv-101" {
			t.Fatalf("recovery investigation_id must never be reassigned: got %s", rep.Recoveries[0].InvestigationID)
		}
	})

	t.Run("101_dispatch_jobs_marks_unmatched_investigation_unknown_unless_sql_joined", func(t *testing.T) {
		invs := makeInvs(2)
		joinedJob := DispatchRecord{
			JobID: "job-sql-joined-inv2", InvestigationID: strPtr("inv-002"),
			Status: "DISPATCHED", Reason: strPtr("completed"), EnqueuedAt: base,
			ReservedModelAttempts: 2, ConsumedModelAttempts: intPtr(1),
		}
		invs[1].LinkedDispatch = &joinedJob

		disps := makeDisps(100)
		// Job #101 links to inv-001 (truncated out of rawDisps and NOT SQL-joined).
		disps = append(disps, DispatchRecord{
			JobID: "job-101-inv1", InvestigationID: strPtr("inv-001"),
			Status: "DISPATCHED", Reason: strPtr("completed"), EnqueuedAt: base.Add(101 * time.Second),
			ReservedModelAttempts: 2, ConsumedModelAttempts: intPtr(1),
		})

		rep, err := BuildReport(BuildInput{
			GeneratedAt:    base.Add(time.Hour),
			Incident:       IncidentSection{IncidentID: "inc-b101-disp", Service: "order-service", Status: "OPEN", OpenedAt: base, UpdatedAt: base, Version: 1},
			OpeningEventID: openID, RuleID: "http_p95_latency", ConfirmedAt: base,
			Investigations: invs,
			DispatchJobs:   disps,
		})
		if err != nil {
			t.Fatalf("BuildReport: %v", err)
		}
		if !rep.Truncated || rep.Truncation.Investigations || !rep.Truncation.DispatchJobs || rep.Truncation.Recoveries {
			t.Fatalf("unexpected truncation flags: truncated=%v truncation=%+v", rep.Truncated, rep.Truncation)
		}
		if rep.Investigations[0].DispatchMode != "unknown" {
			t.Fatalf("inv-001 must be unknown (not manual) when dispatch_jobs truncated: got %s", rep.Investigations[0].DispatchMode)
		}
		if rep.Investigations[1].DispatchMode != "automatic" || rep.Investigations[1].Dispatch == nil || rep.Investigations[1].Dispatch.JobID != "job-sql-joined-inv2" {
			t.Fatalf("SQL-joined inv-002 must stay automatic even when dispatch_jobs truncated: %+v", rep.Investigations[1])
		}
	})

	t.Run("101_recoveries_truncates_only_recoveries_after_episode_filter", func(t *testing.T) {
		recs := makeRecs(101, "inv-001")
		// Add an unrelated-episode row that must be excluded before counting.
		recs = append([]RecoveryRecord{{
			ActionID: "ract-other-ep", OpeningEventID: "anom-" + strings.Repeat("9", 64),
			InvestigationID: "inv-other", PolicyDecisionID: "pdec-other", AuthorizationOutcome: "DENY",
			ActionType: "remove_managed_latency_toxic", TargetComponent: "payment-service", Status: "DENIED",
			AuthorizedAt: base, RecoveryVerificationStatus: "NOT_REQUIRED",
		}}, recs...)

		rep, err := BuildReport(BuildInput{
			GeneratedAt:    base.Add(time.Hour),
			Incident:       IncidentSection{IncidentID: "inc-b101-rec", Service: "order-service", Status: "OPEN", OpenedAt: base, UpdatedAt: base, Version: 1},
			OpeningEventID: openID, RuleID: "http_p95_latency", ConfirmedAt: base,
			Investigations: makeInvs(1),
			Recoveries:     recs,
		})
		if err != nil {
			t.Fatalf("BuildReport: %v", err)
		}
		if !rep.Truncated || rep.Truncation.Investigations || rep.Truncation.DispatchJobs || !rep.Truncation.Recoveries {
			t.Fatalf("unexpected truncation flags: truncated=%v truncation=%+v", rep.Truncated, rep.Truncation)
		}
		if len(rep.Recoveries) != 100 || rep.Recoveries[0].ActionID != "ract-001" {
			t.Fatalf("expected first 100 matching recoveries, got len=%d first=%s", len(rep.Recoveries), rep.Recoveries[0].ActionID)
		}
	})

	t.Run("deterministic_json_output", func(t *testing.T) {
		in := BuildInput{
			GeneratedAt:    base.Add(time.Hour),
			Incident:       IncidentSection{IncidentID: "inc-det", Service: "order-service", Status: "OPEN", OpenedAt: base, UpdatedAt: base, Version: 1},
			OpeningEventID: openID, RuleID: "http_p95_latency", ConfirmedAt: base,
			Investigations: makeInvs(3),
			DispatchJobs: []DispatchRecord{
				{JobID: "job-omitted-a", InvestigationID: strPtr("inv-901"), Status: "DISPATCHED", EnqueuedAt: base},
				{JobID: "job-omitted-b", InvestigationID: strPtr("inv-902"), Status: "DISPATCHED", EnqueuedAt: base.Add(time.Second)},
				{JobID: "job-unlinked", Status: "SUPPRESSED", EnqueuedAt: base.Add(2 * time.Second)},
			},
		}
		r1, err1 := BuildReport(in)
		r2, err2 := BuildReport(in)
		if err1 != nil || err2 != nil {
			t.Fatalf("BuildReport errors: %v %v", err1, err2)
		}
		b1, _ := json.Marshal(r1)
		b2, _ := json.Marshal(r2)
		if string(b1) != string(b2) {
			t.Fatalf("BuildReport JSON must be deterministic across repeated calls")
		}
	})
}
