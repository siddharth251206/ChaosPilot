package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/reliability"
)

// GetEpisodeReliabilityReport returns a deterministic, read-only reliability report
// for exactly one (incident_id, opening_event_id) anomaly episode using a single
// REPEATABLE READ, READ ONLY PostgreSQL MVCC snapshot (Phase 10.3.1).
//
// Zero migrations are required; all fields derive strictly from persisted tables.
func (r *Repository) GetEpisodeReliabilityReport(ctx context.Context, incidentID, openingEventID string) (reliability.Report, error) {
	if !incidentIDQueryPattern.MatchString(incidentID) {
		return reliability.Report{}, fmt.Errorf("%w: invalid incident_id format", ErrInvalidInput)
	}
	if !eventIDQueryPattern.MatchString(openingEventID) {
		return reliability.Report{}, fmt.Errorf("%w: invalid opening_event_id format", ErrInvalidInput)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.BeginTx(opCtx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return reliability.Report{}, classifyError("begin reliability snapshot tx", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var genAt time.Time
	if err := tx.QueryRow(opCtx, `SELECT clock_timestamp()`).Scan(&genAt); err != nil {
		return reliability.Report{}, classifyError("read reliability snapshot clock", err)
	}

	// 1. Load incident summary.
	var inc reliability.IncidentSection
	if err := tx.QueryRow(opCtx, `
		SELECT incident_id, service, status, opened_at, updated_at, resolved_at, escalated_at, version
		  FROM incidents
		 WHERE incident_id = $1
	`, incidentID).Scan(
		&inc.IncidentID, &inc.Service, &inc.Status,
		&inc.OpenedAt, &inc.UpdatedAt, &inc.ResolvedAt, &inc.EscalatedAt, &inc.Version,
	); err != nil {
		return reliability.Report{}, classifyError("get incident for reliability report", err)
	}

	// 2. Load exact anomaly episode row (strictly scoped to incident_id + opening_event_id).
	var ruleID string
	var openedAt time.Time
	var clearedAt *time.Time
	var clearingEventID *string
	if err := tx.QueryRow(opCtx, `
		SELECT rule_id, opened_at, cleared_at, clearing_event_id
		  FROM incident_anomalies
		 WHERE incident_id = $1 AND opening_event_id = $2
	`, incidentID, openingEventID).Scan(&ruleID, &openedAt, &clearedAt, &clearingEventID); err != nil {
		return reliability.Report{}, classifyError("get anomaly episode for reliability report", err)
	}

	// 3. Extract optional first_observed_at / confirmed_at from immutable anomaly_opened event payload.
	var firstObservedAt *time.Time
	confirmedAt := openedAt.UTC()
	var evPayload []byte
	err = tx.QueryRow(opCtx, `
		SELECT payload
		  FROM incident_events
		 WHERE incident_id = $1 AND source_anomaly_event_id = $2 AND event_type = 'anomaly_opened'
	`, incidentID, openingEventID).Scan(&evPayload)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return reliability.Report{}, classifyError("get opening anomaly event payload", err)
	}
	if err == nil && len(evPayload) > 0 {
		var parsed struct {
			FirstObservedAt string `json:"first_observed_at"`
			ConfirmedAt     string `json:"confirmed_at"`
		}
		if json.Unmarshal(evPayload, &parsed) == nil {
			if parsed.FirstObservedAt != "" {
				if t, pErr := time.Parse(time.RFC3339Nano, parsed.FirstObservedAt); pErr == nil {
					u := t.UTC()
					firstObservedAt = &u
				}
			}
			if parsed.ConfirmedAt != "" {
				if t, pErr := time.Parse(time.RFC3339Nano, parsed.ConfirmedAt); pErr == nil {
					confirmedAt = t.UTC()
				}
			}
		}
	}

	limitPlusOne := reliability.MaxReportItems + 1
	var invsTruncated, dispsTruncated, recsTruncated bool

	// 4. Bounded investigations for this exact episode (ordered chronologically by revision),
	// LEFT JOINed directly to investigation_dispatch_jobs (UNIQUE per opening_event_id, so
	// zero row multiplication) so truncation never mislabels automatic jobs as manual.
	invRows, err := tx.Query(opCtx, `
		SELECT ii.investigation_id, ii.revision, ii.previous_investigation_id, ii.status, ii.failure_reason,
		       ii.configured_model, ii.model_version, ii.requested_at, ii.started_at, ii.completed_at,
		       ii.duration_ms, ii.model_requests_initiated, ii.model_responses_completed,
		       ii.validation_retries, ii.evidence_fetches, ii.prompt_tokens, ii.output_tokens, ii.total_tokens,
		       dj.job_id, dj.investigation_id, dj.status, dj.reason, dj.enqueued_at, dj.claimed_at, dj.completed_at,
		       dj.reserved_model_attempts, dj.consumed_model_attempts
		  FROM incident_investigations ii
		  LEFT JOIN investigation_dispatch_jobs dj
		         ON dj.incident_id = ii.incident_id
		        AND dj.opening_event_id = ii.opening_event_id
		        AND dj.investigation_id = ii.investigation_id
		 WHERE ii.incident_id = $1 AND ii.opening_event_id = $2
		 ORDER BY ii.revision ASC, ii.requested_at ASC, ii.investigation_id ASC
		 LIMIT $3
	`, incidentID, openingEventID, limitPlusOne)
	if err != nil {
		return reliability.Report{}, classifyError("list investigations for reliability report", err)
	}
	var invs []reliability.InvestigationRecord
	for invRows.Next() {
		var (
			ir            reliability.InvestigationRecord
			djJobID       *string
			djInvID       *string
			djStatus      *string
			djReason      *string
			djEnqueuedAt  *time.Time
			djClaimedAt   *time.Time
			djCompletedAt *time.Time
			djReserved    *int
			djConsumed    *int
		)
		if err := invRows.Scan(
			&ir.InvestigationID, &ir.Revision, &ir.PreviousInvestigationID, &ir.Status, &ir.FailureReason,
			&ir.ConfiguredModel, &ir.ModelVersion, &ir.RequestedAt, &ir.StartedAt, &ir.CompletedAt,
			&ir.DurationMS, &ir.ModelRequestsInitiated, &ir.ModelResponsesCompleted,
			&ir.ValidationRetries, &ir.EvidenceFetches, &ir.PromptTokens, &ir.OutputTokens, &ir.TotalTokens,
			&djJobID, &djInvID, &djStatus, &djReason, &djEnqueuedAt, &djClaimedAt, &djCompletedAt,
			&djReserved, &djConsumed,
		); err != nil {
			invRows.Close()
			return reliability.Report{}, classifyError("scan investigation for reliability report", err)
		}
		if djJobID != nil && djStatus != nil && djEnqueuedAt != nil && djReserved != nil {
			ir.LinkedDispatch = &reliability.DispatchRecord{
				JobID:                 *djJobID,
				InvestigationID:       djInvID,
				Status:                *djStatus,
				Reason:                djReason,
				EnqueuedAt:            *djEnqueuedAt,
				ClaimedAt:             djClaimedAt,
				CompletedAt:           djCompletedAt,
				ReservedModelAttempts: *djReserved,
				ConsumedModelAttempts: djConsumed,
			}
		}
		invs = append(invs, ir)
	}
	invRows.Close()
	if err := invRows.Err(); err != nil {
		return reliability.Report{}, classifyError("iterate investigations for reliability report", err)
	}
	if len(invs) > reliability.MaxReportItems {
		invs = invs[:reliability.MaxReportItems]
		invsTruncated = true
	}

	// 5. Bounded automatic dispatch jobs for this exact episode.
	dispRows, err := tx.Query(opCtx, `
		SELECT job_id, investigation_id, status, reason, enqueued_at, claimed_at, completed_at,
		       reserved_model_attempts, consumed_model_attempts
		  FROM investigation_dispatch_jobs
		 WHERE incident_id = $1 AND opening_event_id = $2
		 ORDER BY enqueued_at ASC, job_id ASC
		 LIMIT $3
	`, incidentID, openingEventID, limitPlusOne)
	if err != nil {
		return reliability.Report{}, classifyError("list dispatch jobs for reliability report", err)
	}
	var disps []reliability.DispatchRecord
	for dispRows.Next() {
		var dr reliability.DispatchRecord
		if err := dispRows.Scan(
			&dr.JobID, &dr.InvestigationID, &dr.Status, &dr.Reason,
			&dr.EnqueuedAt, &dr.ClaimedAt, &dr.CompletedAt,
			&dr.ReservedModelAttempts, &dr.ConsumedModelAttempts,
		); err != nil {
			dispRows.Close()
			return reliability.Report{}, classifyError("scan dispatch job for reliability report", err)
		}
		disps = append(disps, dr)
	}
	dispRows.Close()
	if err := dispRows.Err(); err != nil {
		return reliability.Report{}, classifyError("iterate dispatch jobs for reliability report", err)
	}
	if len(disps) > reliability.MaxReportItems {
		disps = disps[:reliability.MaxReportItems]
		dispsTruncated = true
	}

	// 6. Bounded recovery actions + joined verification rows for this exact episode.
	recRows, err := tx.Query(opCtx, `
		SELECT ra.action_id, ra.opening_event_id, ra.investigation_id, ra.policy_decision_id,
		       ra.authorization_outcome, ra.action_type, ra.target_component, ra.status,
		       ra.authorized_at, ra.execution_started_at, ra.completed_at,
		       ra.execution_outcome, ra.recovery_verification_status,
		       rv.verification_id, rv.status, rv.started_at, rv.measurement_starts_at, rv.completed_at,
		       rv.total_observations, rv.consecutive_healthy, rv.consecutive_unhealthy, rv.outcome_reason
		  FROM recovery_actions ra
		  LEFT JOIN recovery_verifications rv ON rv.action_id = ra.action_id
		 WHERE ra.incident_id = $1 AND ra.opening_event_id = $2
		 ORDER BY ra.authorized_at ASC, ra.action_id ASC
		 LIMIT $3
	`, incidentID, openingEventID, limitPlusOne)
	if err != nil {
		return reliability.Report{}, classifyError("list recovery actions for reliability report", err)
	}
	var recs []reliability.RecoveryRecord
	for recRows.Next() {
		var (
			rr           reliability.RecoveryRecord
			verID        *string
			verStatus    *string
			verStart     *time.Time
			verMeasStart *time.Time
			verDone      *time.Time
			verTotalObs  *int
			verHealthy   *int
			verUnhealthy *int
			verReason    *string
		)
		if err := recRows.Scan(
			&rr.ActionID, &rr.OpeningEventID, &rr.InvestigationID, &rr.PolicyDecisionID,
			&rr.AuthorizationOutcome, &rr.ActionType, &rr.TargetComponent, &rr.Status,
			&rr.AuthorizedAt, &rr.ExecutionStartedAt, &rr.ExecutionCompletedAt,
			&rr.ExecutionOutcome, &rr.RecoveryVerificationStatus,
			&verID, &verStatus, &verStart, &verMeasStart, &verDone,
			&verTotalObs, &verHealthy, &verUnhealthy, &verReason,
		); err != nil {
			recRows.Close()
			return reliability.Report{}, classifyError("scan recovery action for reliability report", err)
		}
		if verID != nil && verStatus != nil && verStart != nil && verMeasStart != nil {
			v := reliability.VerificationRecord{
				VerificationID:      *verID,
				ActionID:            rr.ActionID,
				Status:              *verStatus,
				StartedAt:           *verStart,
				MeasurementStartsAt: *verMeasStart,
				CompletedAt:         verDone,
				OutcomeReason:       verReason,
			}
			if verTotalObs != nil {
				v.TotalObservations = *verTotalObs
			}
			if verHealthy != nil {
				v.ConsecutiveHealthy = *verHealthy
			}
			if verUnhealthy != nil {
				v.ConsecutiveUnhealthy = *verUnhealthy
			}
			rr.Verification = &v
		}
		recs = append(recs, rr)
	}
	recRows.Close()
	if err := recRows.Err(); err != nil {
		return reliability.Report{}, classifyError("iterate recovery actions for reliability report", err)
	}
	if len(recs) > reliability.MaxReportItems {
		recs = recs[:reliability.MaxReportItems]
		recsTruncated = true
	}

	if err := tx.Commit(opCtx); err != nil {
		return reliability.Report{}, classifyError("commit reliability snapshot tx", err)
	}

	return reliability.BuildReport(reliability.BuildInput{
		GeneratedAt:             genAt,
		Incident:                inc,
		OpeningEventID:          openingEventID,
		RuleID:                  ruleID,
		FirstObservedAt:         firstObservedAt,
		ConfirmedAt:             confirmedAt,
		ClearedAt:               clearedAt,
		ClearingEventID:         clearingEventID,
		Investigations:          invs,
		DispatchJobs:            disps,
		Recoveries:              recs,
		InvestigationsTruncated: invsTruncated,
		DispatchJobsTruncated:   dispsTruncated,
		RecoveriesTruncated:     recsTruncated,
	})
}
