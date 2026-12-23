package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
)

var (
	recoveryIdemKeyPattern = regexp.MustCompile(`^rkey-[0-9a-f]{64}$`)
	recoveryApprovalPat    = regexp.MustCompile(`^appr-[0-9a-zA-Z_-]{4,128}$`)
)

// AuthorizeRecovery atomically validates trusted state, evaluates recovery policy,
// verifies runtime capabilities and single-use operator approvals, reserves cooldown,
// rate-limit, and blast-radius capacity, persists immutable policy decision and
// recovery_actions rows, and appends an audit event in ONE PostgreSQL transaction.
//
// Canonical deadlock-free lock ordering:
//  1. recovery_global_guard (guard_key = 'global') FOR UPDATE
//  2. incidents (incident_id) FOR UPDATE
//  3. incident_anomalies (incident_id, opening_event_id) FOR UPDATE
//  4. incident_investigations (investigation_id) FOR UPDATE
//  5. recovery_service_guards (target_component) FOR UPDATE
//  6. recovery_approvals (approval_id) FOR UPDATE (when provided)
//
// No database transaction is ever held across external infrastructure execution.
// This method authorizes records only; it NEVER executes recovery actions.
func (r *Repository) AuthorizeRecovery(ctx context.Context, req recovery.AuthorizationRequest) (recovery.AuthorizationResult, error) {
	if err := validateAuthRequest(req); err != nil {
		return recovery.AuthorizationResult{}, err
	}

	policyCfgDigest := recovery.ComputePolicyConfigDigest(req.PolicyConfig)
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = recovery.ComputeIdempotencyKey(
			req.IncidentID,
			req.ExpectedIncidentVersion,
			req.OpeningEventID,
			req.InvestigationID,
			req.ActionType,
			req.TargetComponent,
			policyCfgDigest,
			req.ExpectedEvidenceDigest,
		)
	}
	if !recoveryIdemKeyPattern.MatchString(idemKey) {
		return recovery.AuthorizationResult{}, fmt.Errorf("%w: invalid idempotency_key format", ErrInvalidInput)
	}

	authTTL := req.AuthorizationTTL
	if authTTL <= 0 {
		authTTL = recovery.DefaultAuthorizationTTL
	}
	blastRadius := req.BlastRadius
	if blastRadius < 1 {
		blastRadius = 1
	}
	caps := req.Capabilities
	if caps == nil {
		caps = recovery.NoopCapabilityRegistry{}
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	// Fast-path idempotency check before acquiring locks.
	if res, found, err := r.lookupIdempotentAction(opCtx, r.db.pool, idemKey, req, policyCfgDigest); err != nil {
		return recovery.AuthorizationResult{}, err
	} else if found {
		return res, nil
	}

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return recovery.AuthorizationResult{}, classifyError("begin authorize recovery", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	// Lock 1: global blast-radius guard (serializes global capacity & concurrent idempotency races).
	if _, err := tx.Exec(opCtx, `
		INSERT INTO recovery_global_guard (guard_key, active_blast_radius)
		VALUES ('global', 0)
		ON CONFLICT (guard_key) DO NOTHING
	`); err != nil {
		return recovery.AuthorizationResult{}, classifyError("ensure global recovery guard", err)
	}
	var activeGlobal int
	var evalAt time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT active_blast_radius, clock_timestamp()
		  FROM recovery_global_guard
		 WHERE guard_key = 'global'
		   FOR UPDATE
	`).Scan(&activeGlobal, &evalAt); err != nil {
		return recovery.AuthorizationResult{}, classifyError("lock global recovery guard", err)
	}
	evalAt = evalAt.UTC()

	// Re-check idempotency key after acquiring lock 1 so concurrent identical calls replay cleanly.
	if res, found, err := r.lookupIdempotentAction(opCtx, tx, idemKey, req, policyCfgDigest); err != nil {
		return recovery.AuthorizationResult{}, err
	} else if found {
		return res, nil
	}

	// Lock 2: incident row.
	var incState policy.TrustedIncidentState
	var incStatusStr string
	if err := tx.QueryRow(opCtx, `
		SELECT incident_id, service, status, version, updated_at
		  FROM incidents
		 WHERE incident_id = $1
		   FOR UPDATE
	`, req.IncidentID).Scan(&incState.IncidentID, &incState.Service, &incStatusStr, &incState.Version, &incState.UpdatedAt); err != nil {
		return recovery.AuthorizationResult{}, classifyError("lock incident", err)
	}
	incState.Status = incident.Status(incStatusStr)
	incState.UpdatedAt = incState.UpdatedAt.UTC()

	// Lock 3: anomaly episode row (verifies opening_event_id belongs to incident_id).
	var anomState policy.TrustedAnomalyState
	var ruleStr string
	if err := tx.QueryRow(opCtx, `
		SELECT opening_event_id, rule_id, opened_at, cleared_at
		  FROM incident_anomalies
		 WHERE incident_id = $1 AND opening_event_id = $2
		   FOR UPDATE
	`, req.IncidentID, req.OpeningEventID).Scan(&anomState.OpeningEventID, &ruleStr, &anomState.OpenedAt, &anomState.ClearedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return recovery.AuthorizationResult{}, fmt.Errorf("%w: anomaly episode does not belong to incident", ErrInvalidInput)
		}
		return recovery.AuthorizationResult{}, classifyError("lock anomaly episode", err)
	}
	anomState.RuleID = detection.RuleID(ruleStr)
	anomState.OpenedAt = anomState.OpenedAt.UTC()

	// Lock 4: investigation row (verifies investigation_id belongs to exact incident & anomaly,
	// and loads the authoritative persisted proposal_payload from PostgreSQL).
	var invState policy.TrustedInvestigationState
	var invStatusStr string
	var storedProposal json.RawMessage
	if err := tx.QueryRow(opCtx, `
		SELECT investigation_id, incident_id, opening_event_id, status,
		       snapshot_id, evidence_content_digest, completed_at, proposal_payload
		  FROM incident_investigations
		 WHERE investigation_id = $1
		   AND incident_id = $2
		   AND opening_event_id = $3
		   FOR UPDATE
	`, req.InvestigationID, req.IncidentID, req.OpeningEventID).Scan(
		&invState.InvestigationID,
		&invState.IncidentID,
		&invState.OpeningEventID,
		&invStatusStr,
		&invState.SnapshotID,
		&invState.EvidenceContentDigest,
		&invState.CompletedAt,
		&storedProposal,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return recovery.AuthorizationResult{}, fmt.Errorf("%w: investigation does not belong to incident/anomaly episode", ErrInvalidInput)
		}
		return recovery.AuthorizationResult{}, classifyError("lock investigation", err)
	}
	invState.Status = investigation.Status(invStatusStr)

	// Authoritative proposal selection: caller-supplied ProposalJSON can NEVER override or spoof
	// the persisted investigation proposal_payload in PostgreSQL.
	authoritativeProposal := storedProposal
	if len(req.ProposalJSON) > 0 {
		if len(storedProposal) > 0 {
			same, cmpErr := canonicalJSONEqual(req.ProposalJSON, storedProposal)
			if cmpErr != nil || !same {
				return recovery.AuthorizationResult{}, fmt.Errorf("%w: caller proposal_payload does not match persisted investigation proposal", ErrInvalidInput)
			}
		} else if invState.Status == investigation.StatusCompleted {
			return recovery.AuthorizationResult{}, fmt.Errorf("%w: completed investigation missing persisted proposal_payload", ErrInvalidInput)
		} else {
			authoritativeProposal = req.ProposalJSON
		}
	}

	// Lock 5: per-service/target guard row.
	if _, err := tx.Exec(opCtx, `
		INSERT INTO recovery_service_guards (service)
		VALUES ($1)
		ON CONFLICT (service) DO NOTHING
	`, req.TargetComponent); err != nil {
		return recovery.AuthorizationResult{}, classifyError("ensure service recovery guard", err)
	}
	var windowStartedAt, lastActionAt *time.Time
	var actionsInWindow int
	if err := tx.QueryRow(opCtx, `
		SELECT window_started_at, actions_in_window, last_action_at
		  FROM recovery_service_guards
		 WHERE service = $1
		   FOR UPDATE
	`, req.TargetComponent).Scan(&windowStartedAt, &actionsInWindow, &lastActionAt); err != nil {
		return recovery.AuthorizationResult{}, classifyError("lock service recovery guard", err)
	}

	effectiveActionsInWindow := 0
	if windowStartedAt != nil && req.PolicyConfig.RateWindow > 0 && evalAt.Sub(windowStartedAt.UTC()) < req.PolicyConfig.RateWindow {
		effectiveActionsInWindow = actionsInWindow
	}

	var activeConflicting int
	if err := tx.QueryRow(opCtx, `
		SELECT COUNT(*)
		  FROM recovery_actions
		 WHERE status IN ('AUTHORIZED', 'EXECUTING')
		   AND (target_component = $1 OR incident_id = $2)
	`, req.TargetComponent, req.IncidentID).Scan(&activeConflicting); err != nil {
		return recovery.AuthorizationResult{}, classifyError("count active recovery actions", err)
	}

	// Lock 6: operator approval row (when supplied).
	var appRecord *recovery.Approval
	var policyApproval policy.OperatorApproval
	approvalReplayed := false
	if strings.TrimSpace(req.ApprovalID) != "" {
		var a recovery.Approval
		err := tx.QueryRow(opCtx, `
			SELECT approval_id, incident_id, incident_version, opening_event_id, investigation_id,
			       action_type, target_component, approved_by, approved_at, expires_at,
			       consumed_by_action_id, consumed_at
			  FROM recovery_approvals
			 WHERE approval_id = $1
			   FOR UPDATE
		`, req.ApprovalID).Scan(
			&a.ApprovalID, &a.IncidentID, &a.IncidentVersion, &a.OpeningEventID, &a.InvestigationID,
			&a.ActionType, &a.TargetComponent, &a.ApprovedBy, &a.ApprovedAt, &a.ExpiresAt,
			&a.ConsumedByActionID, &a.ConsumedAt,
		)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return recovery.AuthorizationResult{}, classifyError("lock operator approval", err)
			}
		} else if a.IncidentID == req.IncidentID &&
			a.OpeningEventID == req.OpeningEventID &&
			a.InvestigationID == req.InvestigationID {
			appRecord = &a
			if a.ConsumedByActionID != nil {
				approvalReplayed = true
			} else {
				policyApproval = policy.OperatorApproval{
					ApprovalID:              a.ApprovalID,
					Approved:                true,
					ApprovedBy:              a.ApprovedBy,
					ApprovedAt:              a.ApprovedAt.UTC(),
					ExpiresAt:               a.ExpiresAt.UTC(),
					ApprovedActionType:      a.ActionType,
					ApprovedTarget:          a.TargetComponent,
					ApprovedInvestigationID: a.InvestigationID,
					ApprovedIncidentVersion: a.IncidentVersion,
				}
			}
		}
	}

	// Re-run pure deterministic policy evaluator strictly inside the transaction against locked state.
	evalIn := policy.EvaluationInput{
		EvaluatedAt:             evalAt,
		ExpectedIncidentVersion: req.ExpectedIncidentVersion,
		ExpectedEvidenceDigest:  req.ExpectedEvidenceDigest,
		Incident:                incState,
		Anomaly:                 anomState,
		Investigation:           invState,
		Evidence:                req.Evidence,
		Recovery: policy.TrustedRecoveryState{
			LastActionAt:              lastActionAt,
			RecentActionsInWindow:     effectiveActionsInWindow,
			ActiveActionsOnService:    activeConflicting,
			ActiveActionsGlobal:       activeGlobal,
			ProposedTargetBlastRadius: blastRadius,
		},
		Approval:     policyApproval,
		ProposalJSON: authoritativeProposal,
		LabCandidate: req.LabCandidate,
	}
	dec := policy.Evaluate(req.PolicyConfig, evalIn)
	capAvailable := caps.Supports(req.ActionType, req.TargetComponent)

	candidateOrigin := policy.OriginAIProposal
	var labSpecPtr *policy.LabToxicSpec
	var labSpecJSON []byte
	if req.LabCandidate != nil {
		candidateOrigin = req.LabCandidate.Origin
		specCopy := req.LabCandidate.ExpectedToxic
		labSpecPtr = &specCopy
		labSpecJSON, err = json.Marshal(specCopy)
		if err != nil {
			return recovery.AuthorizationResult{}, fmt.Errorf("%w: marshal lab toxic spec", ErrInvalidInput)
		}
	}

	// Guard against proposal-action vs requested-action mismatch.
	if dec.EvaluatedAction.ActionType != req.ActionType || dec.EvaluatedAction.TargetComponent != req.TargetComponent {
		if dec.Outcome != policy.OutcomeDeny {
			dec.Outcome = policy.OutcomeDeny
			dec.Reasons = []policy.Reason{{
				Code:   policy.ReasonUnsupportedAction,
				Detail: "requested action/target does not match evaluated proposal action/target",
			}}
		}
	}

	// Enforce single-use approval replay rejection before granting authorization.
	if approvalReplayed {
		dec.Outcome = policy.OutcomeDeny
		dec.ApprovalPresent = false
		dec.Reasons = append([]policy.Reason{{
			Code:   policy.ReasonApprovalAlreadyConsumed,
			Detail: fmt.Sprintf("operator approval %q was already consumed", req.ApprovalID),
		}}, dec.Reasons...)
	}

	// Enforce runtime capability availability (contract presence NEVER implies runtime capability).
	capabilityDenied := false
	if dec.Outcome == policy.OutcomeAllow && !capAvailable {
		capabilityDenied = true
		dec.Outcome = policy.OutcomeDeny
		dec.Reasons = []policy.Reason{{
			Code:   policy.ReasonCapabilityUnavailable,
			Detail: fmt.Sprintf("runtime capability %q on target %q is unavailable", req.ActionType, req.TargetComponent),
		}}
	}

	// Build immutable policy decision record (is_execution_authorization is ALWAYS false).
	var appIDPtr *string
	if appRecord != nil {
		id := appRecord.ApprovalID
		appIDPtr = &id
	}
	decRec := recovery.PolicyDecisionRecord{
		DecisionID:               dec.DecisionID,
		SchemaVersion:            dec.SchemaVersion,
		PolicyVersion:            dec.PolicyVersion,
		PolicyConfigDigest:       policyCfgDigest,
		IncidentID:               req.IncidentID,
		OpeningEventID:           req.OpeningEventID,
		InvestigationID:          req.InvestigationID,
		IncidentVersion:          incState.Version,
		SnapshotID:               invState.SnapshotID,
		EvidenceContentDigest:    invState.EvidenceContentDigest,
		ActionType:               req.ActionType,
		ActionCategory:           policy.ClassifyAction(req.ActionType),
		CandidateOrigin:          candidateOrigin,
		LabExpectedToxicSpec:     labSpecPtr,
		TargetComponent:          req.TargetComponent,
		Outcome:                  dec.Outcome,
		Reasons:                  dec.Reasons,
		ApprovalID:               appIDPtr,
		ApprovalPresent:          dec.ApprovalPresent,
		CapabilityAvailable:      capAvailable,
		IsExecutionAuthorization: false,
		EvaluatedAt:              evalAt,
		RecordedAt:               evalAt,
	}

	reasonsJSON, err := json.Marshal(decRec.Reasons)
	if err != nil {
		return recovery.AuthorizationResult{}, fmt.Errorf("%w: marshal policy reasons", ErrInvalidInput)
	}
	if _, err := tx.Exec(opCtx, `
		INSERT INTO recovery_policy_decisions (
			decision_id, schema_version, policy_version, policy_config_digest,
			incident_id, opening_event_id, investigation_id, incident_version,
			snapshot_id, evidence_content_digest, action_type, action_category,
			candidate_origin, lab_expected_toxic_spec,
			target_component, outcome, reasons, approval_id, approval_present,
			capability_available, is_execution_authorization, evaluated_at, recorded_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7, $8,
			$9, $10, $11, $12,
			$13, $14,
			$15, $16, $17, $18, $19,
			$20, FALSE, $21, $22
		)
	`,
		decRec.DecisionID, decRec.SchemaVersion, decRec.PolicyVersion, decRec.PolicyConfigDigest,
		decRec.IncidentID, decRec.OpeningEventID, decRec.InvestigationID, decRec.IncidentVersion,
		decRec.SnapshotID, decRec.EvidenceContentDigest, decRec.ActionType, string(decRec.ActionCategory),
		string(decRec.CandidateOrigin), labSpecJSON,
		decRec.TargetComponent, string(decRec.Outcome), reasonsJSON, decRec.ApprovalID, decRec.ApprovalPresent,
		decRec.CapabilityAvailable, decRec.EvaluatedAt, decRec.RecordedAt,
	); err != nil {
		return recovery.AuthorizationResult{}, classifyError("insert recovery policy decision", err)
	}

	reasonCodes := make([]string, len(decRec.Reasons))
	for i, reason := range decRec.Reasons {
		reasonCodes[i] = string(reason.Code)
	}

	// Non-ALLOW outcomes commit immutable decision + append-only audit event with ZERO reservation.
	if decRec.Outcome != policy.OutcomeAllow {
		evType := "recovery_denied"
		retErr := fmt.Errorf("%w: %s", recovery.ErrPolicyDenied, strings.Join(reasonCodes, ","))
		switch {
		case approvalReplayed:
			evType = "recovery_denied"
			retErr = fmt.Errorf("%w: %s", recovery.ErrApprovalReplayed, req.ApprovalID)
		case capabilityDenied:
			evType = "recovery_capability_unavailable"
			retErr = fmt.Errorf("%w: action=%s target=%s", recovery.ErrCapabilityUnavailable, req.ActionType, req.TargetComponent)
		case decRec.Outcome == policy.OutcomeRequireApproval:
			evType = "recovery_approval_required"
			retErr = fmt.Errorf("%w: action=%s target=%s", recovery.ErrApprovalRequired, req.ActionType, req.TargetComponent)
		}
		if err := insertRecoveryAuditEvent(opCtx, tx, req.IncidentID, evType, evalAt, map[string]any{
			"decision_id":      decRec.DecisionID,
			"incident_id":      req.IncidentID,
			"opening_event_id": req.OpeningEventID,
			"investigation_id": req.InvestigationID,
			"incident_version": incState.Version,
			"action_type":      req.ActionType,
			"target_component": req.TargetComponent,
			"outcome":          string(decRec.Outcome),
			"reason_codes":     reasonCodes,
			"approval_id":      decRec.ApprovalID,
			"occurred_at":      evalAt.Format(time.RFC3339Nano),
		}); err != nil {
			return recovery.AuthorizationResult{}, err
		}
		if err := tx.Commit(opCtx); err != nil {
			return recovery.AuthorizationResult{}, classifyError("commit denied recovery decision", err)
		}
		return recovery.AuthorizationResult{Decision: decRec, Replayed: false}, retErr
	}

	// ALLOW + capability available: persist AUTHORIZED action, consume approval, reserve guards, append audit.
	actionID, err := recovery.NewActionID()
	if err != nil {
		return recovery.AuthorizationResult{}, err
	}
	authExpiresAt := evalAt.Add(authTTL).UTC()
	reasonCodesJSON, err := json.Marshal(reasonCodes)
	if err != nil {
		return recovery.AuthorizationResult{}, fmt.Errorf("%w: marshal reason codes", ErrInvalidInput)
	}

	var approvedByPtr *string
	var approvedAtPtr *time.Time
	var boundApprovalID *string
	if dec.ApprovalPresent && appRecord != nil {
		aid := appRecord.ApprovalID
		aby := appRecord.ApprovedBy
		aat := appRecord.ApprovedAt.UTC()
		boundApprovalID = &aid
		approvedByPtr = &aby
		approvedAtPtr = &aat
	}

	act := recovery.Action{
		SchemaVersion:              recovery.SchemaVersionV1,
		ActionID:                   actionID,
		IdempotencyKey:             idemKey,
		IncidentID:                 req.IncidentID,
		OpeningEventID:             req.OpeningEventID,
		InvestigationID:            req.InvestigationID,
		IncidentVersion:            incState.Version,
		PolicyDecisionID:           decRec.DecisionID,
		PolicyVersion:              decRec.PolicyVersion,
		PolicyConfigDigest:         decRec.PolicyConfigDigest,
		SnapshotID:                 invState.SnapshotID,
		EvidenceContentDigest:      invState.EvidenceContentDigest,
		ActionType:                 req.ActionType,
		CandidateOrigin:            candidateOrigin,
		LabExpectedToxicSpec:       labSpecPtr,
		TargetComponent:            req.TargetComponent,
		AuthorizationOutcome:       string(policy.OutcomeAllow),
		ReasonCodes:                reasonCodes,
		BlastRadius:                blastRadius,
		ApprovalID:                 boundApprovalID,
		ApprovedBy:                 approvedByPtr,
		ApprovedAt:                 approvedAtPtr,
		Status:                     recovery.StatusAuthorized,
		AuthorizedAt:               evalAt,
		AuthorizationExpiresAt:     authExpiresAt,
		RecoveryVerificationStatus: recovery.VerificationPending,
		UpdatedAt:                  evalAt,
		Version:                    1,
	}

	if _, err := tx.Exec(opCtx, `
		INSERT INTO recovery_actions (
			action_id, idempotency_key, schema_version, incident_id, opening_event_id,
			investigation_id, incident_version, policy_decision_id, policy_version,
			policy_config_digest, snapshot_id, evidence_content_digest, action_type,
			candidate_origin, lab_expected_toxic_spec,
			target_component, authorization_outcome, reason_codes, blast_radius,
			approval_id, approved_by, approved_at, status, authorized_at,
			authorization_expires_at, recovery_verification_status, updated_at, version
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12, $13,
			$14, $15,
			$16, $17, $18, $19,
			$20, $21, $22, $23, $24,
			$25, $26, $27, $28
		)
	`,
		act.ActionID, act.IdempotencyKey, act.SchemaVersion, act.IncidentID, act.OpeningEventID,
		act.InvestigationID, act.IncidentVersion, act.PolicyDecisionID, act.PolicyVersion,
		act.PolicyConfigDigest, act.SnapshotID, act.EvidenceContentDigest, act.ActionType,
		string(act.CandidateOrigin), labSpecJSON,
		act.TargetComponent, act.AuthorizationOutcome, reasonCodesJSON, act.BlastRadius,
		act.ApprovalID, act.ApprovedBy, act.ApprovedAt, string(act.Status), act.AuthorizedAt,
		act.AuthorizationExpiresAt, string(act.RecoveryVerificationStatus), act.UpdatedAt, act.Version,
	); err != nil {
		return recovery.AuthorizationResult{}, classifyError("insert recovery action", err)
	}

	// Atomically consume single-use approval if bound.
	if boundApprovalID != nil {
		tag, err := tx.Exec(opCtx, `
			UPDATE recovery_approvals
			   SET consumed_by_action_id = $1,
			       consumed_at = $2
			 WHERE approval_id = $3
			   AND consumed_by_action_id IS NULL
		`, act.ActionID, evalAt, *boundApprovalID)
		if err != nil {
			return recovery.AuthorizationResult{}, classifyError("consume operator approval", err)
		}
		if tag.RowsAffected() != 1 {
			return recovery.AuthorizationResult{}, fmt.Errorf("%w: %s", recovery.ErrApprovalReplayed, *boundApprovalID)
		}
	}

	// Atomically reserve per-service cooldown & rate-window capacity.
	var cooldownUntil *time.Time
	if req.PolicyConfig.ServiceCooldown > 0 {
		cu := evalAt.Add(req.PolicyConfig.ServiceCooldown).UTC()
		cooldownUntil = &cu
	}
	nextWindowStart := evalAt
	nextCount := 1
	if windowStartedAt != nil && req.PolicyConfig.RateWindow > 0 && evalAt.Sub(windowStartedAt.UTC()) < req.PolicyConfig.RateWindow {
		nextWindowStart = windowStartedAt.UTC()
		nextCount = actionsInWindow + 1
	}
	if _, err := tx.Exec(opCtx, `
		UPDATE recovery_service_guards
		   SET cooldown_until = $1,
		       window_started_at = $2,
		       actions_in_window = $3,
		       last_action_id = $4,
		       last_action_at = $5,
		       updated_at = $5
		 WHERE service = $6
	`, cooldownUntil, nextWindowStart, nextCount, act.ActionID, evalAt, act.TargetComponent); err != nil {
		return recovery.AuthorizationResult{}, classifyError("update service recovery guard", err)
	}

	// Atomically reserve global blast-radius capacity.
	if _, err := tx.Exec(opCtx, `
		UPDATE recovery_global_guard
		   SET active_blast_radius = active_blast_radius + $1,
		       updated_at = $2
		 WHERE guard_key = 'global'
	`, act.BlastRadius, evalAt); err != nil {
		return recovery.AuthorizationResult{}, classifyError("reserve global blast radius", err)
	}

	// Append-only audit trail entry (failure rolls back the entire transaction atomically).
	if err := insertRecoveryAuditEvent(opCtx, tx, act.IncidentID, "recovery_authorized", evalAt, map[string]any{
		"action_id":           act.ActionID,
		"decision_id":         decRec.DecisionID,
		"incident_id":         act.IncidentID,
		"opening_event_id":    act.OpeningEventID,
		"investigation_id":    act.InvestigationID,
		"incident_version":    act.IncidentVersion,
		"action_type":         act.ActionType,
		"target_component":    act.TargetComponent,
		"outcome":             act.AuthorizationOutcome,
		"reason_codes":        act.ReasonCodes,
		"approval_id":         act.ApprovalID,
		"status":              string(act.Status),
		"blast_radius":        act.BlastRadius,
		"authorization_ttl_s": int(authTTL.Seconds()),
		"occurred_at":         evalAt.Format(time.RFC3339Nano),
		"version":             act.Version,
	}); err != nil {
		return recovery.AuthorizationResult{}, err
	}

	// Optional Phase 9.4 lifecycle step: legitimately advance INVESTIGATING -> RECOVERY_PENDING
	// (never fabricates OPEN -> INVESTIGATING or skips states).
	if req.AdvanceIncidentState {
		incFull, err := getIncidentTx(opCtx, tx, act.IncidentID, true)
		if err != nil {
			return recovery.AuthorizationResult{}, err
		}
		if incFull.Status == incident.StatusInvestigating {
			trAt := evalAt
			if trAt.Before(incFull.UpdatedAt.UTC()) {
				trAt = incFull.UpdatedAt.UTC()
			}
			if _, _, err := transitionIncidentTx(opCtx, tx, incFull, incident.StatusRecoveryPending, trAt, "recovery_action_authorized"); err != nil {
				return recovery.AuthorizationResult{}, err
			}
		}
	}

	if err := tx.Commit(opCtx); err != nil {
		return recovery.AuthorizationResult{}, classifyError("commit recovery authorization", err)
	}

	return recovery.AuthorizationResult{
		Action:   &act,
		Decision: decRec,
		Replayed: false,
	}, nil
}

// ExpireAuthorizedActions transitions stale AUTHORIZED actions whose authorization_expires_at
// has elapsed (according to PostgreSQL clock_timestamp()) to EXPIRED and releases their
// global blast-radius reservation atomically. Expired authorizations never execute.
func (r *Repository) ExpireAuthorizedActions(ctx context.Context, limit int) (int, error) {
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
		return 0, classifyError("begin expire recovery actions", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var now time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT clock_timestamp()
		  FROM recovery_global_guard
		 WHERE guard_key = 'global'
		   FOR UPDATE
	`).Scan(&now); err != nil {
		return 0, classifyError("lock global guard for expiration", err)
	}
	now = now.UTC()

	type expRow struct {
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
		 WHERE status = 'AUTHORIZED'
		   AND authorization_expires_at <= $1
		 ORDER BY authorization_expires_at ASC, action_id ASC
		 LIMIT $2
		   FOR UPDATE
	`, now, limit)
	if err != nil {
		return 0, classifyError("query expired recovery authorizations", err)
	}
	var expired []expRow
	for rows.Next() {
		var er expRow
		if err := rows.Scan(&er.actionID, &er.incidentID, &er.openingEventID, &er.investigationID,
			&er.actionType, &er.targetComponent, &er.blastRadius, &er.version); err != nil {
			rows.Close()
			return 0, classifyError("scan expired recovery authorization", err)
		}
		expired = append(expired, er)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, classifyError("iterate expired recovery authorizations", err)
	}
	rows.Close()

	if len(expired) == 0 {
		return 0, nil
	}

	released := 0
	for _, er := range expired {
		if _, err := tx.Exec(opCtx, `
			UPDATE recovery_actions
			   SET status = 'EXPIRED',
			       completed_at = $1,
			       failure_reason = 'authorization_expired',
			       updated_at = $1,
			       version = version + 1
			 WHERE action_id = $2
			   AND status = 'AUTHORIZED'
		`, now, er.actionID); err != nil {
			return 0, classifyError("expire recovery action", err)
		}
		released += er.blastRadius
		if err := insertRecoveryAuditEvent(opCtx, tx, er.incidentID, "recovery_authorization_expired", now, map[string]any{
			"action_id":        er.actionID,
			"incident_id":      er.incidentID,
			"opening_event_id": er.openingEventID,
			"investigation_id": er.investigationID,
			"action_type":      er.actionType,
			"target_component": er.targetComponent,
			"status":           string(recovery.StatusExpired),
			"blast_radius":     er.blastRadius,
			"occurred_at":      now.Format(time.RFC3339Nano),
			"version":          er.version + 1,
		}); err != nil {
			return 0, err
		}
	}

	if _, err := tx.Exec(opCtx, `
		UPDATE recovery_global_guard
		   SET active_blast_radius = GREATEST(0, active_blast_radius - $1),
		       updated_at = $2
		 WHERE guard_key = 'global'
	`, released, now); err != nil {
		return 0, classifyError("release expired blast radius", err)
	}

	if err := tx.Commit(opCtx); err != nil {
		return 0, classifyError("commit expired recovery authorizations", err)
	}
	return len(expired), nil
}

// GetRecoveryAction returns a persisted recovery action by ID.
func (r *Repository) GetRecoveryAction(ctx context.Context, actionID string) (recovery.Action, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	return scanRecoveryAction(r.db.pool.QueryRow(opCtx, selectRecoveryActionSQL+` WHERE action_id = $1`, actionID))
}

// ListPolicyDecisionsByIncident returns immutable policy decision history for an incident.
func (r *Repository) ListPolicyDecisionsByIncident(ctx context.Context, incidentID string) ([]recovery.PolicyDecisionRecord, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	rows, err := r.db.pool.Query(opCtx, selectPolicyDecisionSQL+` WHERE incident_id = $1 ORDER BY evaluated_at ASC, decision_id ASC`, incidentID)
	if err != nil {
		return nil, classifyError("list recovery policy decisions", err)
	}
	defer rows.Close()
	var out []recovery.PolicyDecisionRecord
	for rows.Next() {
		dec, err := scanPolicyDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyError("iterate recovery policy decisions", err)
	}
	return out, nil
}

// CreateRecoveryApproval inserts a scope-bound, expiring operator approval record.
func (r *Repository) CreateRecoveryApproval(ctx context.Context, a recovery.Approval) error {
	if !recoveryApprovalPat.MatchString(a.ApprovalID) ||
		strings.TrimSpace(a.ApprovedBy) == "" ||
		a.ApprovedAt.IsZero() || a.ExpiresAt.IsZero() || !a.ExpiresAt.After(a.ApprovedAt) ||
		a.IncidentVersion < 1 {
		return fmt.Errorf("%w: invalid recovery approval", ErrInvalidInput)
	}
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	_, err := r.db.pool.Exec(opCtx, `
		INSERT INTO recovery_approvals (
			approval_id, incident_id, incident_version, opening_event_id, investigation_id,
			action_type, target_component, approved_by, approved_at, expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, a.ApprovalID, a.IncidentID, a.IncidentVersion, a.OpeningEventID, a.InvestigationID,
		a.ActionType, a.TargetComponent, a.ApprovedBy, a.ApprovedAt.UTC(), a.ExpiresAt.UTC())
	return classifyError("insert recovery approval", err)
}

func validateAuthRequest(req recovery.AuthorizationRequest) error {
	if strings.TrimSpace(req.IncidentID) == "" ||
		strings.TrimSpace(req.OpeningEventID) == "" ||
		strings.TrimSpace(req.InvestigationID) == "" ||
		strings.TrimSpace(req.ActionType) == "" ||
		strings.TrimSpace(req.TargetComponent) == "" {
		return fmt.Errorf("%w: incident, opening event, investigation, action_type, and target_component are required", ErrInvalidInput)
	}
	if req.ExpectedIncidentVersion < 1 {
		return fmt.Errorf("%w: expected_incident_version must be >= 1", ErrInvalidInput)
	}
	if req.AuthorizationTTL < 0 {
		return fmt.Errorf("%w: authorization_ttl must not be negative", ErrInvalidInput)
	}
	if req.ApprovalID != "" && !recoveryApprovalPat.MatchString(req.ApprovalID) {
		return fmt.Errorf("%w: invalid approval_id format", ErrInvalidInput)
	}
	return nil
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const selectRecoveryActionSQL = `
	SELECT schema_version, action_id, idempotency_key, incident_id, opening_event_id,
	       investigation_id, incident_version, policy_decision_id, policy_version,
	       policy_config_digest, snapshot_id, evidence_content_digest, action_type,
	       candidate_origin, lab_expected_toxic_spec,
	       target_component, authorization_outcome, reason_codes, blast_radius,
	       approval_id, approved_by, approved_at, status, owner_token, lease_expires_at,
	       authorized_at, authorization_expires_at, execution_started_at, completed_at,
	       failure_reason, execution_outcome, execution_detail, recovery_verification_status,
	       updated_at, version
	  FROM recovery_actions`

const selectPolicyDecisionSQL = `
	SELECT decision_id, schema_version, policy_version, policy_config_digest,
	       incident_id, opening_event_id, investigation_id, incident_version,
	       snapshot_id, evidence_content_digest, action_type, action_category,
	       candidate_origin, lab_expected_toxic_spec,
	       target_component, outcome, reasons, approval_id, approval_present,
	       capability_available, is_execution_authorization, evaluated_at, recorded_at
	  FROM recovery_policy_decisions`

func (r *Repository) lookupIdempotentAction(ctx context.Context, q queryRower, idemKey string, req recovery.AuthorizationRequest, cfgDigest string) (recovery.AuthorizationResult, bool, error) {
	act, err := scanRecoveryAction(q.QueryRow(ctx, selectRecoveryActionSQL+` WHERE idempotency_key = $1`, idemKey))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return recovery.AuthorizationResult{}, false, nil
		}
		return recovery.AuthorizationResult{}, false, err
	}
	reqBlast := req.BlastRadius
	if reqBlast < 1 {
		reqBlast = 1
	}
	reqOrigin := policy.OriginAIProposal
	if req.LabCandidate != nil {
		reqOrigin = req.LabCandidate.Origin
	}
	if act.IncidentID != req.IncidentID ||
		act.OpeningEventID != req.OpeningEventID ||
		act.InvestigationID != req.InvestigationID ||
		act.IncidentVersion != req.ExpectedIncidentVersion ||
		act.ActionType != req.ActionType ||
		act.CandidateOrigin != reqOrigin ||
		act.TargetComponent != req.TargetComponent ||
		act.PolicyConfigDigest != cfgDigest ||
		act.BlastRadius != reqBlast ||
		!stringPtrMatches(act.ApprovalID, strings.TrimSpace(req.ApprovalID)) ||
		(req.ExpectedEvidenceDigest != "" && act.EvidenceContentDigest != req.ExpectedEvidenceDigest) {
		return recovery.AuthorizationResult{}, false, fmt.Errorf("%w: idempotency_key reused with conflicting authorization scope", ErrConflict)
	}
	dec, err := scanPolicyDecision(q.QueryRow(ctx, selectPolicyDecisionSQL+` WHERE decision_id = $1`, act.PolicyDecisionID))
	if err != nil {
		return recovery.AuthorizationResult{}, false, err
	}
	return recovery.AuthorizationResult{
		Action:   &act,
		Decision: dec,
		Replayed: true,
	}, true, nil
}

func scanRecoveryAction(row pgx.Row) (recovery.Action, error) {
	var a recovery.Action
	var reasonCodesJSON, labSpecJSON, execDetailJSON []byte
	var statusStr, originStr, verifStr string
	var execOutcomeStr *string
	err := row.Scan(
		&a.SchemaVersion, &a.ActionID, &a.IdempotencyKey, &a.IncidentID, &a.OpeningEventID,
		&a.InvestigationID, &a.IncidentVersion, &a.PolicyDecisionID, &a.PolicyVersion,
		&a.PolicyConfigDigest, &a.SnapshotID, &a.EvidenceContentDigest, &a.ActionType,
		&originStr, &labSpecJSON,
		&a.TargetComponent, &a.AuthorizationOutcome, &reasonCodesJSON, &a.BlastRadius,
		&a.ApprovalID, &a.ApprovedBy, &a.ApprovedAt, &statusStr, &a.OwnerToken, &a.LeaseExpiresAt,
		&a.AuthorizedAt, &a.AuthorizationExpiresAt, &a.ExecutionStartedAt, &a.CompletedAt,
		&a.FailureReason, &execOutcomeStr, &execDetailJSON, &verifStr,
		&a.UpdatedAt, &a.Version,
	)
	if err != nil {
		return recovery.Action{}, classifyError("scan recovery action", err)
	}
	a.Status = recovery.Status(statusStr)
	a.CandidateOrigin = policy.CandidateOrigin(originStr)
	a.RecoveryVerificationStatus = recovery.VerificationStatus(verifStr)
	if execOutcomeStr != nil {
		eo := recovery.ExecutionOutcome(*execOutcomeStr)
		a.ExecutionOutcome = &eo
	}
	if len(labSpecJSON) > 0 {
		var spec policy.LabToxicSpec
		if err := json.Unmarshal(labSpecJSON, &spec); err != nil {
			return recovery.Action{}, fmt.Errorf("%w: decode lab toxic spec", ErrStorageUnavailable)
		}
		a.LabExpectedToxicSpec = &spec
	}
	if len(execDetailJSON) > 0 {
		a.ExecutionDetail = json.RawMessage(execDetailJSON)
	}
	if err := json.Unmarshal(reasonCodesJSON, &a.ReasonCodes); err != nil {
		return recovery.Action{}, fmt.Errorf("%w: decode recovery reason codes", ErrStorageUnavailable)
	}
	a.AuthorizedAt = a.AuthorizedAt.UTC()
	a.AuthorizationExpiresAt = a.AuthorizationExpiresAt.UTC()
	a.UpdatedAt = a.UpdatedAt.UTC()
	return a, nil
}

func scanPolicyDecision(row pgx.Row) (recovery.PolicyDecisionRecord, error) {
	var d recovery.PolicyDecisionRecord
	var catStr, outStr, originStr string
	var reasonsJSON, labSpecJSON []byte
	err := row.Scan(
		&d.DecisionID, &d.SchemaVersion, &d.PolicyVersion, &d.PolicyConfigDigest,
		&d.IncidentID, &d.OpeningEventID, &d.InvestigationID, &d.IncidentVersion,
		&d.SnapshotID, &d.EvidenceContentDigest, &d.ActionType, &catStr,
		&originStr, &labSpecJSON,
		&d.TargetComponent, &outStr, &reasonsJSON, &d.ApprovalID, &d.ApprovalPresent,
		&d.CapabilityAvailable, &d.IsExecutionAuthorization, &d.EvaluatedAt, &d.RecordedAt,
	)
	if err != nil {
		return recovery.PolicyDecisionRecord{}, classifyError("scan recovery policy decision", err)
	}
	d.ActionCategory = policy.ActionCategory(catStr)
	d.CandidateOrigin = policy.CandidateOrigin(originStr)
	d.Outcome = policy.Outcome(outStr)
	if len(labSpecJSON) > 0 {
		var spec policy.LabToxicSpec
		if err := json.Unmarshal(labSpecJSON, &spec); err != nil {
			return recovery.PolicyDecisionRecord{}, fmt.Errorf("%w: decode policy lab toxic spec", ErrStorageUnavailable)
		}
		d.LabExpectedToxicSpec = &spec
	}
	if err := json.Unmarshal(reasonsJSON, &d.Reasons); err != nil {
		return recovery.PolicyDecisionRecord{}, fmt.Errorf("%w: decode recovery policy reasons", ErrStorageUnavailable)
	}
	d.EvaluatedAt = d.EvaluatedAt.UTC()
	d.RecordedAt = d.RecordedAt.UTC()
	return d, nil
}

func stringPtrMatches(ptr *string, s string) bool {
	if ptr == nil {
		return s == ""
	}
	return *ptr == s
}

func canonicalJSONEqual(a, b json.RawMessage) (bool, error) {
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		return false, err
	}
	ba, err := json.Marshal(va)
	if err != nil {
		return false, err
	}
	bb, err := json.Marshal(vb)
	if err != nil {
		return false, err
	}
	return string(ba) == string(bb), nil
}

func insertRecoveryAuditEvent(ctx context.Context, tx pgx.Tx, incidentID, eventType string, recordedAt time.Time, payloadMap map[string]any) error {
	var randBuf [16]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		return fmt.Errorf("generate recovery audit event id: %w", err)
	}
	eventID := "revt-" + hex.EncodeToString(randBuf[:])
	payload, err := json.Marshal(payloadMap)
	if err != nil {
		return fmt.Errorf("%w: marshal recovery audit event", ErrInvalidInput)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, $3, NULL, $4, $5)
	`, eventID, incidentID, eventType, recordedAt.UTC(), payload); err != nil {
		return classifyError("insert recovery audit event", err)
	}
	return nil
}
