package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/verifier"
)

// ClaimRecoveryExecutionRequest claims an already-persisted AUTHORIZED recovery action for execution.
type ClaimRecoveryExecutionRequest struct {
	ActionID             string
	ExpectedVersion      int
	LeaseDuration        time.Duration
	Capabilities         recovery.CapabilityRegistry
	AdvanceIncidentState bool
}

// FinalizeRecoveryExecutionRequest persists the execution outcome of an EXECUTING recovery action.
// Strictly fenced by owner_token, expected_version, and unexpired lease_expires_at against PG clock_timestamp().
type FinalizeRecoveryExecutionRequest struct {
	ActionID             string
	OwnerToken           string
	ExpectedVersion      int
	Outcome              recovery.ExecutionOutcome
	FailureReason        string
	Detail               json.RawMessage
	AdvanceIncidentState bool
	VerificationConfig   *verifier.Config
}

// ClaimRecoveryExecution atomically re-verifies authorization expiry, current incident/anomaly state,
// capability availability, and optimistic version, then transitions AUTHORIZED -> EXECUTING with
// a cryptographically random owner_token and bounded lease_expires_at using PG clock_timestamp().
//
// No external side effects run inside this transaction.
func (r *Repository) ClaimRecoveryExecution(ctx context.Context, req ClaimRecoveryExecutionRequest) (recovery.Action, error) {
	if strings.TrimSpace(req.ActionID) == "" || req.ExpectedVersion < 1 {
		return recovery.Action{}, fmt.Errorf("%w: action_id and expected_version >= 1 required", ErrInvalidInput)
	}
	lease := req.LeaseDuration
	if lease <= 0 {
		lease = recovery.DefaultExecutionLease
	}
	caps := req.Capabilities
	if caps == nil {
		caps = recovery.NoopCapabilityRegistry{}
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return recovery.Action{}, classifyError("begin claim recovery execution", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	// Lock 1: global guard (authoritative clock + consistent lock order with AuthorizeRecovery).
	var now time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT clock_timestamp()
		  FROM recovery_global_guard
		 WHERE guard_key = 'global'
		   FOR UPDATE
	`).Scan(&now); err != nil {
		return recovery.Action{}, classifyError("lock global guard for claim", err)
	}
	now = now.UTC()

	// Locate action scope (immutable columns) to lock parent rows in canonical order.
	var incidentID, openingEventID string
	if err := tx.QueryRow(opCtx, `
		SELECT incident_id, opening_event_id
		  FROM recovery_actions
		 WHERE action_id = $1
	`, req.ActionID).Scan(&incidentID, &openingEventID); err != nil {
		return recovery.Action{}, classifyError("lookup recovery action scope", err)
	}

	// Lock 2: incident row.
	var incStatusStr string
	if err := tx.QueryRow(opCtx, `
		SELECT status
		  FROM incidents
		 WHERE incident_id = $1
		   FOR UPDATE
	`, incidentID).Scan(&incStatusStr); err != nil {
		return recovery.Action{}, classifyError("lock incident for claim", err)
	}
	incStatus := incident.Status(incStatusStr)

	// Lock 3: anomaly row.
	var clearedAt *time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT cleared_at
		  FROM incident_anomalies
		 WHERE incident_id = $1 AND opening_event_id = $2
		   FOR UPDATE
	`, incidentID, openingEventID).Scan(&clearedAt); err != nil {
		return recovery.Action{}, classifyError("lock anomaly for claim", err)
	}

	// Lock 4: recovery_actions row.
	act, err := scanRecoveryAction(tx.QueryRow(opCtx, selectRecoveryActionSQL+` WHERE action_id = $1 FOR UPDATE`, req.ActionID))
	if err != nil {
		return recovery.Action{}, err
	}

	if act.Status != recovery.StatusAuthorized {
		return recovery.Action{}, fmt.Errorf("%w: action status is %s (expected AUTHORIZED)", recovery.ErrExecutionConflict, act.Status)
	}
	if act.Version != req.ExpectedVersion {
		return recovery.Action{}, fmt.Errorf("%w: action version %d != expected %d", ErrStaleVersion, act.Version, req.ExpectedVersion)
	}

	// Authoritative expiry check against PostgreSQL clock_timestamp().
	if !now.Before(act.AuthorizationExpiresAt) {
		if err := cancelOrExpireClaimTx(opCtx, tx, &act, recovery.StatusExpired, "authorization_expired", now); err != nil {
			return recovery.Action{}, err
		}
		if err := tx.Commit(opCtx); err != nil {
			return recovery.Action{}, classifyError("commit expired authorization on claim", err)
		}
		return recovery.Action{}, fmt.Errorf("%w: %s", recovery.ErrAuthorizationExpired, act.ActionID)
	}

	// Recheck current incident eligibility & active anomaly state immediately before execution.
	if incStatus == incident.StatusResolved || incStatus == incident.StatusEscalated || clearedAt != nil {
		reason := "incident_no_longer_eligible"
		if clearedAt != nil {
			reason = "anomaly_already_cleared"
		}
		if err := cancelOrExpireClaimTx(opCtx, tx, &act, recovery.StatusCancelled, reason, now); err != nil {
			return recovery.Action{}, err
		}
		if err := tx.Commit(opCtx); err != nil {
			return recovery.Action{}, classifyError("commit cancelled authorization on claim", err)
		}
		return recovery.Action{}, fmt.Errorf("%w: %s", recovery.ErrInvalidActionState, reason)
	}

	// Recheck runtime capability availability immediately before claiming execution.
	if !caps.Supports(act.ActionType, act.TargetComponent) {
		return recovery.Action{}, fmt.Errorf("%w: action=%s target=%s", recovery.ErrCapabilityUnavailable, act.ActionType, act.TargetComponent)
	}

	ownerToken, err := recovery.NewOwnerToken()
	if err != nil {
		return recovery.Action{}, err
	}
	leaseExpiresAt := now.Add(lease).UTC()
	nextVersion := act.Version + 1

	if _, err := tx.Exec(opCtx, `
		UPDATE recovery_actions
		   SET status = 'EXECUTING',
		       owner_token = $1,
		       lease_expires_at = $2,
		       execution_started_at = $3,
		       updated_at = $3,
		       version = $4
		 WHERE action_id = $5
		   AND status = 'AUTHORIZED'
		   AND version = $6
	`, ownerToken, leaseExpiresAt, now, nextVersion, act.ActionID, act.Version); err != nil {
		return recovery.Action{}, classifyError("claim recovery execution", err)
	}

	if err := insertRecoveryAuditEvent(opCtx, tx, act.IncidentID, "recovery_execution_claimed", now, map[string]any{
		"action_id":        act.ActionID,
		"decision_id":      act.PolicyDecisionID,
		"incident_id":      act.IncidentID,
		"opening_event_id": act.OpeningEventID,
		"investigation_id": act.InvestigationID,
		"action_type":      act.ActionType,
		"target_component": act.TargetComponent,
		"status":           string(recovery.StatusExecuting),
		"blast_radius":     act.BlastRadius,
		"occurred_at":      now.Format(time.RFC3339Nano),
		"version":          nextVersion,
	}); err != nil {
		return recovery.Action{}, err
	}

	if req.AdvanceIncidentState && incStatus == incident.StatusRecoveryPending {
		incFull, err := getIncidentTx(opCtx, tx, act.IncidentID, true)
		if err != nil {
			return recovery.Action{}, err
		}
		trAt := now
		if trAt.Before(incFull.UpdatedAt.UTC()) {
			trAt = incFull.UpdatedAt.UTC()
		}
		if _, _, err := transitionIncidentTx(opCtx, tx, incFull, incident.StatusRecovering, trAt, "recovery_execution_claimed"); err != nil {
			return recovery.Action{}, err
		}
	}

	if err := tx.Commit(opCtx); err != nil {
		return recovery.Action{}, classifyError("commit claim recovery execution", err)
	}

	act.Status = recovery.StatusExecuting
	act.OwnerToken = &ownerToken
	act.LeaseExpiresAt = &leaseExpiresAt
	act.ExecutionStartedAt = &now
	act.UpdatedAt = now
	act.Version = nextVersion
	return act, nil
}

// FinalizeRecoveryExecution atomically records execution outcome and audit history with strict
// ownership token, optimistic version, and unexpired lease fencing against PG clock_timestamp().
//
// IMPORTANT: Completing an execution NEVER marks the parent incident RESOLVED. Post-action
// recovery verification is strictly deferred to Phase 9.4 (recovery_verification_status stays
// PENDING_VERIFICATION for completed/uncertain executions).
// Blast-radius capacity is released on COMPLETED/FAILED, and conservatively RETAINED on UNCERTAIN.
func (r *Repository) FinalizeRecoveryExecution(ctx context.Context, req FinalizeRecoveryExecutionRequest) (recovery.Action, error) {
	if strings.TrimSpace(req.ActionID) == "" || strings.TrimSpace(req.OwnerToken) == "" || req.ExpectedVersion < 1 {
		return recovery.Action{}, fmt.Errorf("%w: action_id, owner_token, and expected_version >= 1 required", ErrInvalidInput)
	}

	var targetStatus recovery.Status
	var verifStatus recovery.VerificationStatus
	var auditEventType string
	var releaseBlast bool
	var failureReasonPtr *string

	switch req.Outcome {
	case recovery.OutcomeConfirmedRemoved, recovery.OutcomeAlreadyAbsent:
		targetStatus = recovery.StatusCompleted
		verifStatus = recovery.VerificationPending
		auditEventType = "recovery_execution_completed"
		releaseBlast = true
	case recovery.OutcomeExecFailed, recovery.OutcomeRejectedPrecheck:
		targetStatus = recovery.StatusFailed
		verifStatus = recovery.VerificationNotApplicable
		auditEventType = "recovery_execution_failed"
		releaseBlast = true
		fr := strings.TrimSpace(req.FailureReason)
		if fr == "" {
			fr = string(req.Outcome)
		}
		failureReasonPtr = &fr
	case recovery.OutcomeExecUncertain:
		targetStatus = recovery.StatusUncertain
		verifStatus = recovery.VerificationPending
		auditEventType = "recovery_execution_uncertain"
		releaseBlast = false // conservative: retain global blast radius while remote state is unknown
		fr := strings.TrimSpace(req.FailureReason)
		if fr == "" {
			fr = "uncertain_execution_outcome"
		}
		failureReasonPtr = &fr
	default:
		return recovery.Action{}, fmt.Errorf("%w: invalid execution outcome %q", ErrInvalidInput, req.Outcome)
	}

	var detailJSON []byte
	if len(req.Detail) > 0 {
		if !json.Valid(req.Detail) {
			return recovery.Action{}, fmt.Errorf("%w: invalid execution_detail JSON", ErrInvalidInput)
		}
		detailJSON = req.Detail
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return recovery.Action{}, classifyError("begin finalize recovery execution", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var now time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT clock_timestamp()
		  FROM recovery_global_guard
		 WHERE guard_key = 'global'
		   FOR UPDATE
	`).Scan(&now); err != nil {
		return recovery.Action{}, classifyError("lock global guard for finalize", err)
	}
	now = now.UTC()

	act, err := scanRecoveryAction(tx.QueryRow(opCtx, selectRecoveryActionSQL+` WHERE action_id = $1 FOR UPDATE`, req.ActionID))
	if err != nil {
		return recovery.Action{}, err
	}

	if act.Status != recovery.StatusExecuting {
		return recovery.Action{}, fmt.Errorf("%w: action is %s (cannot finalize)", recovery.ErrInvalidActionState, act.Status)
	}
	if act.OwnerToken == nil || *act.OwnerToken != req.OwnerToken {
		return recovery.Action{}, fmt.Errorf("%w: owner_token mismatch", ErrStaleVersion)
	}
	if act.Version != req.ExpectedVersion {
		return recovery.Action{}, fmt.Errorf("%w: action version %d != expected %d", ErrStaleVersion, act.Version, req.ExpectedVersion)
	}
	// Strict DB-clock lease fencing: late worker CANNOT overwrite after lease expiration.
	if act.LeaseExpiresAt == nil || !now.Before(act.LeaseExpiresAt.UTC()) {
		return recovery.Action{}, fmt.Errorf("%w: %s", recovery.ErrLeaseExpired, act.ActionID)
	}

	nextVersion := act.Version + 1
	outcomeStr := string(req.Outcome)
	if _, err := tx.Exec(opCtx, `
		UPDATE recovery_actions
		   SET status = $1,
		       owner_token = NULL,
		       lease_expires_at = NULL,
		       completed_at = $2,
		       failure_reason = $3,
		       execution_outcome = $4,
		       execution_detail = $5,
		       recovery_verification_status = $6,
		       updated_at = $2,
		       version = $7
		 WHERE action_id = $8
		   AND status = 'EXECUTING'
		   AND owner_token = $9
		   AND version = $10
	`, string(targetStatus), now, failureReasonPtr, outcomeStr, detailJSON, string(verifStatus), nextVersion,
		act.ActionID, req.OwnerToken, req.ExpectedVersion); err != nil {
		return recovery.Action{}, classifyError("finalize recovery execution", err)
	}

	if releaseBlast {
		if _, err := tx.Exec(opCtx, `
			UPDATE recovery_global_guard
			   SET active_blast_radius = GREATEST(0, active_blast_radius - $1),
			       updated_at = $2
			 WHERE guard_key = 'global'
		`, act.BlastRadius, now); err != nil {
			return recovery.Action{}, classifyError("release blast radius on finalize", err)
		}
	}

	if err := insertRecoveryAuditEvent(opCtx, tx, act.IncidentID, auditEventType, now, map[string]any{
		"action_id":           act.ActionID,
		"decision_id":         act.PolicyDecisionID,
		"incident_id":         act.IncidentID,
		"opening_event_id":    act.OpeningEventID,
		"investigation_id":    act.InvestigationID,
		"action_type":         act.ActionType,
		"target_component":    act.TargetComponent,
		"status":              string(targetStatus),
		"execution_outcome":   outcomeStr,
		"verification_status": string(verifStatus),
		"blast_radius":        act.BlastRadius,
		"occurred_at":         now.Format(time.RFC3339Nano),
		"version":             nextVersion,
	}); err != nil {
		return recovery.Action{}, err
	}

	// Optional Phase 9.4 lifecycle & verification creation on COMPLETED execution (NEVER resolves!).
	if req.AdvanceIncidentState && targetStatus == recovery.StatusCompleted {
		incFull, err := getIncidentTx(opCtx, tx, act.IncidentID, true)
		if err != nil {
			return recovery.Action{}, err
		}
		if incFull.Status == incident.StatusRecovering {
			trAt := now
			if trAt.Before(incFull.UpdatedAt.UTC()) {
				trAt = incFull.UpdatedAt.UTC()
			}
			if _, _, err := transitionIncidentTx(opCtx, tx, incFull, incident.StatusVerifying, trAt, "recovery_execution_completed_awaiting_verification"); err != nil {
				return recovery.Action{}, err
			}
		}
		if req.VerificationConfig != nil {
			if _, err := createVerificationForActionTx(opCtx, tx, act, incFull.Service, now, *req.VerificationConfig); err != nil {
				return recovery.Action{}, err
			}
		}
	}

	if err := tx.Commit(opCtx); err != nil {
		return recovery.Action{}, classifyError("commit finalize recovery execution", err)
	}

	act.Status = targetStatus
	act.OwnerToken = nil
	act.LeaseExpiresAt = nil
	act.CompletedAt = &now
	act.FailureReason = failureReasonPtr
	eo := req.Outcome
	act.ExecutionOutcome = &eo
	if len(detailJSON) > 0 {
		act.ExecutionDetail = json.RawMessage(detailJSON)
	}
	act.RecoveryVerificationStatus = verifStatus
	act.UpdatedAt = now
	act.Version = nextVersion
	return act, nil
}

// ReconcileExpiredRecoveryLeases transitions EXECUTING recovery actions whose lease_expires_at
// has elapsed (against PostgreSQL clock_timestamp()) to UNCERTAIN without automatically
// re-executing side effects. Global blast-radius capacity is conservatively retained.
func (r *Repository) ReconcileExpiredRecoveryLeases(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return 0, classifyError("begin reconcile expired recovery leases", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var now time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT clock_timestamp()
		  FROM recovery_global_guard
		 WHERE guard_key = 'global'
		   FOR UPDATE
	`).Scan(&now); err != nil {
		return 0, classifyError("lock global guard for lease reconciliation", err)
	}
	now = now.UTC()

	type rowInfo struct {
		actionID        string
		incidentID      string
		openingEventID  string
		investigationID string
		actionType      string
		targetComponent string
		blastRadius     int
		version         int
	}
	rows, err := tx.Query(opCtx, `
		SELECT action_id, incident_id, opening_event_id, investigation_id,
		       action_type, target_component, blast_radius, version
		  FROM recovery_actions
		 WHERE status = 'EXECUTING'
		   AND lease_expires_at <= $1
		 ORDER BY lease_expires_at ASC, action_id ASC
		 LIMIT $2
		   FOR UPDATE
	`, now, limit)
	if err != nil {
		return 0, classifyError("query expired executing leases", err)
	}
	var expired []rowInfo
	for rows.Next() {
		var ri rowInfo
		if err := rows.Scan(&ri.actionID, &ri.incidentID, &ri.openingEventID, &ri.investigationID,
			&ri.actionType, &ri.targetComponent, &ri.blastRadius, &ri.version); err != nil {
			rows.Close()
			return 0, classifyError("scan expired executing lease", err)
		}
		expired = append(expired, ri)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, classifyError("iterate expired executing leases", err)
	}
	rows.Close()

	if len(expired) == 0 {
		return 0, nil
	}

	for _, ri := range expired {
		if _, err := tx.Exec(opCtx, `
			UPDATE recovery_actions
			   SET status = 'UNCERTAIN',
			       owner_token = NULL,
			       lease_expires_at = NULL,
			       completed_at = $1,
			       failure_reason = 'execution_lease_expired',
			       execution_outcome = 'uncertain',
			       recovery_verification_status = 'PENDING_VERIFICATION',
			       updated_at = $1,
			       version = version + 1
			 WHERE action_id = $2
			   AND status = 'EXECUTING'
		`, now, ri.actionID); err != nil {
			return 0, classifyError("mark expired lease uncertain", err)
		}
		if err := insertRecoveryAuditEvent(opCtx, tx, ri.incidentID, "recovery_execution_uncertain", now, map[string]any{
			"action_id":           ri.actionID,
			"incident_id":         ri.incidentID,
			"opening_event_id":    ri.openingEventID,
			"investigation_id":    ri.investigationID,
			"action_type":         ri.actionType,
			"target_component":    ri.targetComponent,
			"status":              string(recovery.StatusUncertain),
			"execution_outcome":   string(recovery.OutcomeExecUncertain),
			"verification_status": string(recovery.VerificationPending),
			"blast_radius":        ri.blastRadius,
			"occurred_at":         now.Format(time.RFC3339Nano),
			"version":             ri.version + 1,
		}); err != nil {
			return 0, err
		}
	}

	if err := tx.Commit(opCtx); err != nil {
		return 0, classifyError("commit expired lease reconciliation", err)
	}
	return len(expired), nil
}

func cancelOrExpireClaimTx(ctx context.Context, tx pgx.Tx, act *recovery.Action, status recovery.Status, reason string, now time.Time) error {
	nextVer := act.Version + 1
	if _, err := tx.Exec(ctx, `
		UPDATE recovery_actions
		   SET status = $1,
		       completed_at = $2,
		       failure_reason = $3,
		       recovery_verification_status = 'NOT_APPLICABLE',
		       updated_at = $2,
		       version = $4
		 WHERE action_id = $5
		   AND status = 'AUTHORIZED'
	`, string(status), now, reason, nextVer, act.ActionID); err != nil {
		return classifyError("transition stale authorized action", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE recovery_global_guard
		   SET active_blast_radius = GREATEST(0, active_blast_radius - $1),
		       updated_at = $2
		 WHERE guard_key = 'global'
	`, act.BlastRadius, now); err != nil {
		return classifyError("release blast radius on stale claim", err)
	}
	evType := "recovery_authorization_expired"
	if status == recovery.StatusCancelled {
		evType = "recovery_denied"
	}
	return insertRecoveryAuditEvent(ctx, tx, act.IncidentID, evType, now, map[string]any{
		"action_id":        act.ActionID,
		"incident_id":      act.IncidentID,
		"opening_event_id": act.OpeningEventID,
		"investigation_id": act.InvestigationID,
		"action_type":      act.ActionType,
		"target_component": act.TargetComponent,
		"status":           string(status),
		"blast_radius":     act.BlastRadius,
		"occurred_at":      now.Format(time.RFC3339Nano),
		"version":          nextVer,
	})
}

var _ = errors.Is
