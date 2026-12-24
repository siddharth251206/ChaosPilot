package reliability

import (
	"fmt"
	"math"
	"time"
)

func strPtr(s string) *string { return &s }

func unavailable(reason string) DurationMS {
	return DurationMS{ValueMS: nil, UnavailableReason: strPtr(reason)}
}

func unavailableTimestamp(reason string) TimestampRFC3339 {
	return TimestampRFC3339{Value: nil, UnavailableReason: strPtr(reason)}
}

func msBetween(start, end *time.Time, missingReason string) DurationMS {
	if start == nil || end == nil || start.IsZero() || end.IsZero() {
		return unavailable(missingReason)
	}
	diff := end.UTC().Sub(start.UTC())
	if diff < 0 {
		return unavailable("invalid_timestamp_ordering")
	}
	ms := float64(diff.Nanoseconds()) / 1e6
	if math.IsNaN(ms) || math.IsInf(ms, 0) {
		return unavailable("non_finite_duration")
	}
	return DurationMS{ValueMS: &ms}
}

func msFromPtr(v *float64, missingReason string) DurationMS {
	if v == nil {
		return unavailable(missingReason)
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
		return unavailable("invalid_persisted_duration")
	}
	cp := *v
	return DurationMS{ValueMS: &cp}
}

func normTimePtr(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func convertDispatch(d DispatchRecord) DispatchEntry {
	claimed := normTimePtr(d.ClaimedAt)
	completed := normTimePtr(d.CompletedAt)
	enq := d.EnqueuedAt.UTC()
	return DispatchEntry{
		JobID:                 d.JobID,
		Status:                d.Status,
		Reason:                d.Reason,
		InvestigationID:       d.InvestigationID,
		EnqueuedAt:            enq,
		ClaimedAt:             claimed,
		CompletedAt:           completed,
		QueueWaitMS:           msBetween(&enq, claimed, "job_not_claimed"),
		TotalDispatchMS:       msBetween(&enq, completed, "job_not_completed"),
		ReservedModelAttempts: d.ReservedModelAttempts,
		ConsumedModelAttempts: d.ConsumedModelAttempts,
	}
}

// BuildReport deterministically transforms persisted records from one episode snapshot
// into a strict, non-fabricating reliability report.
func BuildReport(in BuildInput) (Report, error) {
	if in.Incident.IncidentID == "" || in.OpeningEventID == "" {
		return Report{}, fmt.Errorf("incident_id and opening_event_id are required")
	}
	if in.ConfirmedAt.IsZero() {
		return Report{}, fmt.Errorf("anomaly confirmed_at timestamp is required")
	}

	genAt := in.GeneratedAt.UTC()
	if genAt.IsZero() {
		genAt = time.Now().UTC()
	}

	inc := in.Incident
	inc.OpenedAt = inc.OpenedAt.UTC()
	inc.UpdatedAt = inc.UpdatedAt.UTC()
	inc.ResolvedAt = normTimePtr(inc.ResolvedAt)
	inc.EscalatedAt = normTimePtr(inc.EscalatedAt)

	confirmed := in.ConfirmedAt.UTC()
	firstObs := normTimePtr(in.FirstObservedAt)
	cleared := normTimePtr(in.ClearedAt)

	anomaly := AnomalySection{
		OpeningEventID:       in.OpeningEventID,
		RuleID:               in.RuleID,
		FirstObservedAt:      firstObs,
		ConfirmedAt:          confirmed,
		BreachConfirmationMS: msBetween(firstObs, &confirmed, "first_observed_at_unavailable"),
		ClearedAt:            cleared,
		ClearingEventID:      in.ClearingEventID,
		ActiveDurationMS:     msBetween(&confirmed, cleared, "anomaly_not_cleared"),
	}

	trunc := TruncationFlags{
		Investigations: in.InvestigationsTruncated,
		DispatchJobs:   in.DispatchJobsTruncated,
		Recoveries:     in.RecoveriesTruncated,
	}

	rawInvs := in.Investigations
	if len(rawInvs) > MaxReportItems {
		rawInvs = rawInvs[:MaxReportItems]
		trunc.Investigations = true
	}

	rawDisps := in.DispatchJobs
	if len(rawDisps) > MaxReportItems {
		rawDisps = rawDisps[:MaxReportItems]
		trunc.DispatchJobs = true
	}

	// Preserve direct SQL-joined dispatch linkage first so truncation of either
	// collection never mislabels an automatic investigation as manual.
	attachedJobIDs := make(map[string]struct{}, len(rawInvs))
	for _, ir := range rawInvs {
		if ir.LinkedDispatch != nil && ir.LinkedDispatch.JobID != "" {
			attachedJobIDs[ir.LinkedDispatch.JobID] = struct{}{}
		}
	}

	// Index remaining dispatch jobs by investigation_id deterministically (first match wins).
	firstJobByInv := make(map[string]int, len(rawDisps))
	for idx, dj := range rawDisps {
		if _, already := attachedJobIDs[dj.JobID]; already {
			continue
		}
		if dj.InvestigationID != nil && *dj.InvestigationID != "" {
			if _, exists := firstJobByInv[*dj.InvestigationID]; !exists {
				firstJobByInv[*dj.InvestigationID] = idx
			}
		}
	}

	invs := make([]InvestigationEntry, 0, len(rawInvs))
	for _, ir := range rawInvs {
		reqAt := ir.RequestedAt.UTC()
		started := normTimePtr(ir.StartedAt)
		completed := normTimePtr(ir.CompletedAt)

		var disp *DispatchEntry
		mode := "manual"
		if ir.LinkedDispatch != nil {
			entry := convertDispatch(*ir.LinkedDispatch)
			disp = &entry
			mode = "automatic"
			attachedJobIDs[entry.JobID] = struct{}{}
		} else if idx, ok := firstJobByInv[ir.InvestigationID]; ok {
			entry := convertDispatch(rawDisps[idx])
			disp = &entry
			mode = "automatic"
			attachedJobIDs[entry.JobID] = struct{}{}
		} else if trunc.DispatchJobs {
			// Cannot prove manual initiation when dispatch jobs were truncated.
			mode = "unknown"
		}

		startedToCompletedReason := "investigation_not_completed"
		if started == nil {
			startedToCompletedReason = "investigation_not_started"
		}

		invs = append(invs, InvestigationEntry{
			InvestigationID:         ir.InvestigationID,
			Revision:                ir.Revision,
			PreviousInvestigationID: ir.PreviousInvestigationID,
			DispatchMode:            mode,
			Status:                  ir.Status,
			FailureReason:           ir.FailureReason,
			ConfiguredModel:         ir.ConfiguredModel,
			ModelVersion:            ir.ModelVersion,
			RequestedAt:             reqAt,
			StartedAt:               started,
			CompletedAt:             completed,
			ModelWorkflowDurationMS: msFromPtr(ir.DurationMS, "model_duration_not_reported"),
			WallClockDurationMS:     msBetween(&reqAt, completed, "investigation_not_completed"),
			StartedToCompletedMS:    msBetween(started, completed, startedToCompletedReason),
			ModelRequestsInitiated:  ir.ModelRequestsInitiated,
			ModelResponsesCompleted: ir.ModelResponsesCompleted,
			ValidationRetries:       ir.ValidationRetries,
			EvidenceFetches:         ir.EvidenceFetches,
			PromptTokens:            ir.PromptTokens,
			OutputTokens:            ir.OutputTokens,
			TotalTokens:             ir.TotalTokens,
			Dispatch:                disp,
		})
	}

	// Partition remaining dispatch jobs in deterministic slice order:
	// - unlinked_dispatch_jobs: strictly jobs with investigation_id == nil/empty.
	// - unmatched_linked_dispatch_jobs: jobs with non-empty investigation_id that
	//   could not be attached to an investigation in this bounded report slice.
	unlinked := make([]DispatchEntry, 0)
	unmatchedLinked := make([]DispatchEntry, 0)
	for _, dj := range rawDisps {
		if _, attached := attachedJobIDs[dj.JobID]; attached {
			continue
		}
		entry := convertDispatch(dj)
		if dj.InvestigationID != nil && *dj.InvestigationID != "" {
			unmatchedLinked = append(unmatchedLinked, entry)
		} else {
			unlinked = append(unlinked, entry)
		}
	}

	// Filter recovery attempts strictly to this opening_event_id before bounding at MaxReportItems.
	filteredRecs := make([]RecoveryRecord, 0, len(in.Recoveries))
	for _, rr := range in.Recoveries {
		if rr.OpeningEventID == in.OpeningEventID {
			filteredRecs = append(filteredRecs, rr)
		}
	}
	if len(filteredRecs) > MaxReportItems {
		filteredRecs = filteredRecs[:MaxReportItems]
		trunc.Recoveries = true
	}

	recs := make([]RecoveryEntry, 0, len(filteredRecs))
	for _, rr := range filteredRecs {
		execStart := normTimePtr(rr.ExecutionStartedAt)
		execDone := normTimePtr(rr.ExecutionCompletedAt)
		execReason := "execution_not_completed"
		if execStart == nil {
			execReason = "execution_not_started"
		}
		entry := RecoveryEntry{
			ActionID:                   rr.ActionID,
			InvestigationID:            rr.InvestigationID,
			PolicyDecisionID:           rr.PolicyDecisionID,
			AuthorizationOutcome:       rr.AuthorizationOutcome,
			ActionType:                 rr.ActionType,
			TargetComponent:            rr.TargetComponent,
			Status:                     rr.Status,
			AuthorizedAt:               rr.AuthorizedAt.UTC(),
			ExecutionStartedAt:         execStart,
			ExecutionCompletedAt:       execDone,
			ExecutionDurationMS:        msBetween(execStart, execDone, execReason),
			ExecutionOutcome:           rr.ExecutionOutcome,
			RecoveryVerificationStatus: rr.RecoveryVerificationStatus,
		}
		if rr.Verification != nil {
			vr := rr.Verification
			vStart := vr.StartedAt.UTC()
			vMeas := vr.MeasurementStartsAt.UTC()
			vDone := normTimePtr(vr.CompletedAt)

			// Current schema does not persist an explicit action_id or verification_id
			// on incidents or lifecycle_transition(RESOLVED) audit events. Timestamp
			// proximity alone is NEVER treated as proof of causal resolution attribution;
			// top-level incident.resolved_at remains available as current incident metadata.
			var resReason *string
			switch {
			case inc.Status != "RESOLVED" || inc.ResolvedAt == nil:
				resReason = strPtr("incident_not_resolved")
			case vr.Status != "VERIFIED_RECOVERED" || vDone == nil:
				resReason = strPtr("verification_not_recovered")
			default:
				resReason = strPtr("causal_resolution_linkage_not_persisted")
			}

			entry.Verification = &VerificationEntry{
				VerificationID:           vr.VerificationID,
				Status:                   vr.Status,
				StartedAt:                vStart,
				MeasurementStartsAt:      vMeas,
				CompletedAt:              vDone,
				DurationMS:               msBetween(&vStart, vDone, "verification_not_completed"),
				TotalObservations:        vr.TotalObservations,
				ConsecutiveHealthy:       vr.ConsecutiveHealthy,
				ConsecutiveUnhealthy:     vr.ConsecutiveUnhealthy,
				OutcomeReason:            vr.OutcomeReason,
				IncidentResolvedAt:       nil,
				IncidentResolutionReason: resReason,
			}
		}
		recs = append(recs, entry)
	}

	return Report{
		SchemaVersion:               SchemaVersionV1,
		GeneratedAt:                 genAt,
		SnapshotIsolation:           SnapshotIsolation,
		Incident:                    inc,
		Anomaly:                     anomaly,
		Investigations:              invs,
		UnlinkedDispatchJobs:        unlinked,
		UnmatchedLinkedDispatchJobs: unmatchedLinked,
		Recoveries:                  recs,
		ExternalGroundTruth: ExternalGroundTruth{
			FaultInjectedAt: unavailableTimestamp("external_ground_truth_not_persisted"),
			TTDMS:           unavailable("requires_external_fault_injection_timestamp"),
			TTRMS:           unavailable("requires_external_fault_injection_timestamp"),
			MTTDMS:          unavailable("single_episode_report_not_statistical_average"),
			MTTRMS:          unavailable("single_episode_report_not_statistical_average"),
		},
		Truncated:  trunc.Investigations || trunc.DispatchJobs || trunc.Recoveries,
		Truncation: trunc,
		Disclaimers: []string{
			"breach_confirmation_ms measures first_observed_at to confirmed_at, NOT fault onset to detection (TTD).",
			"Anomaly clearance does NOT imply incident resolution.",
			"Actuator execution completion does NOT imply verified recovery.",
			"model_workflow_duration_ms is NOT full automatic dispatch duration.",
			"Single-episode timings are NOT statistical MTTD or MTTR.",
			"Episode-specific verification.incident_resolved_at is null because no explicit action_id/verification_id causal linkage is persisted on RESOLVED lifecycle transitions; top-level incident.resolved_at is current incident metadata only.",
			"Manual fault removal or operator-approved lab remediation is NOT autonomous remediation.",
		},
	}, nil
}
