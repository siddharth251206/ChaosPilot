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
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/verifier"
)

// RecordVerificationObservationRequest submits one fresh telemetry.Snapshot against
// a persisted PENDING/IN_PROGRESS recovery verification.
type RecordVerificationObservationRequest struct {
	VerificationID         string
	ExpectedVersion        int
	Snapshot               telemetry.Snapshot
	MaxUnhealthyBeforeFail int
	CheckPaymentDependency bool
}

// RecordVerificationObservationResult reports the updated verification row, appended observation,
// and resulting parent incident status.
type RecordVerificationObservationResult struct {
	Verification   verifier.Record
	Observation    verifier.ObservationRecord
	IncidentStatus incident.Status
}

// CreateVerificationForActionTx inserts a durable PENDING recovery_verifications row inside
// an existing transaction after a recovery action completes successfully.
func createVerificationForActionTx(
	ctx context.Context,
	tx pgx.Tx,
	act recovery.Action,
	service string,
	actionCompletedAt time.Time,
	vcfg verifier.Config,
) (verifier.Record, error) {
	vid, err := verifier.NewVerificationID()
	if err != nil {
		return verifier.Record{}, err
	}
	lookback := vcfg.LookbackWindow
	if lookback <= 0 {
		lookback = verifier.DefaultLookbackWindow
	}
	timeout := vcfg.VerificationTimeout
	if timeout <= lookback {
		timeout = verifier.DefaultVerificationTimeout
	}
	reqHealthy := vcfg.RequiredConsecutiveHealthy
	if reqHealthy < 1 {
		reqHealthy = verifier.DefaultConsecutiveHealthy
	}
	maxLat := vcfg.MaxLatencyP95Seconds
	if maxLat <= 0 {
		maxLat = verifier.DefaultMaxLatencyP95Seconds
	}
	maxErr := vcfg.MaxErrorRatio5xx
	if maxErr < 0 || maxErr > 1 {
		maxErr = verifier.DefaultMaxErrorRatio5xx
	}
	minReq := vcfg.MinRequestCount
	if minReq <= 0 {
		minReq = verifier.DefaultMinRequestCount
	}
	maxAge := vcfg.MaxSampleAge
	if maxAge <= 0 {
		maxAge = verifier.DefaultMaxSampleAge
	}

	lookbackSecs := int(lookback.Seconds())
	if lookbackSecs < 1 {
		lookbackSecs = 1
	}
	maxAgeSecs := int(maxAge.Seconds())
	if maxAgeSecs < 1 {
		maxAgeSecs = 1
	}
	startsAt := actionCompletedAt.UTC().Add(time.Duration(lookbackSecs) * time.Second)
	deadlineAt := actionCompletedAt.UTC().Add(timeout)

	rec := verifier.Record{
		SchemaVersion:              verifier.SchemaVersionV1,
		VerificationID:             vid,
		ActionID:                   act.ActionID,
		IncidentID:                 act.IncidentID,
		OpeningEventID:             act.OpeningEventID,
		Service:                    service,
		Status:                     verifier.StatusPending,
		ActionCompletedAt:          actionCompletedAt.UTC(),
		LookbackWindowSeconds:      lookbackSecs,
		MeasurementStartsAt:        startsAt,
		StartedAt:                  actionCompletedAt.UTC(),
		DeadlineAt:                 deadlineAt,
		RequiredConsecutiveHealthy: reqHealthy,
		MaxLatencyP95Seconds:       maxLat,
		MaxErrorRatio5xx:           maxErr,
		MinRequestCount:            minReq,
		MaxSampleAgeSeconds:        maxAgeSecs,
		UpdatedAt:                  actionCompletedAt.UTC(),
		Version:                    1,
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO recovery_verifications (
			verification_id, schema_version, action_id, incident_id, opening_event_id,
			service, status, action_completed_at, lookback_window_seconds,
			measurement_starts_at, started_at, deadline_at,
			required_consecutive_healthy, max_latency_p95_seconds, max_error_ratio_5xx,
			min_request_count, max_sample_age_seconds, updated_at, version
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12,
			$13, $14, $15,
			$16, $17, $18, $19
		)
	`,
		rec.VerificationID, rec.SchemaVersion, rec.ActionID, rec.IncidentID, rec.OpeningEventID,
		rec.Service, string(rec.Status), rec.ActionCompletedAt, rec.LookbackWindowSeconds,
		rec.MeasurementStartsAt, rec.StartedAt, rec.DeadlineAt,
		rec.RequiredConsecutiveHealthy, rec.MaxLatencyP95Seconds, rec.MaxErrorRatio5xx,
		rec.MinRequestCount, rec.MaxSampleAgeSeconds, rec.UpdatedAt, rec.Version,
	); err != nil {
		return verifier.Record{}, classifyError("insert recovery verification", err)
	}
	return rec, nil
}

// StartRecoveryVerification explicitly creates a durable PENDING verification record
// for an already COMPLETED recovery action whose verification record does not yet exist.
func (r *Repository) StartRecoveryVerification(ctx context.Context, actionID string, vcfg verifier.Config) (verifier.Record, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return verifier.Record{}, classifyError("begin start verification", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var now time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT clock_timestamp() FROM recovery_global_guard WHERE guard_key = 'global' FOR UPDATE
	`).Scan(&now); err != nil {
		return verifier.Record{}, classifyError("lock global guard for verification", err)
	}
	now = now.UTC()

	act, err := scanRecoveryAction(tx.QueryRow(opCtx, selectRecoveryActionSQL+` WHERE action_id = $1 FOR UPDATE`, actionID))
	if err != nil {
		return verifier.Record{}, err
	}
	if act.Status != recovery.StatusCompleted {
		return verifier.Record{}, fmt.Errorf("%w: action status is %s (must be COMPLETED)", recovery.ErrInvalidActionState, act.Status)
	}
	var incService string
	if err := tx.QueryRow(opCtx, `SELECT service FROM incidents WHERE incident_id = $1`, act.IncidentID).Scan(&incService); err != nil {
		return verifier.Record{}, classifyError("load incident service for verification", err)
	}
	completedAt := now
	if act.CompletedAt != nil {
		completedAt = act.CompletedAt.UTC()
	}
	rec, err := createVerificationForActionTx(opCtx, tx, act, incService, completedAt, vcfg)
	if err != nil {
		return verifier.Record{}, err
	}
	if err := insertRecoveryAuditEvent(opCtx, tx, act.IncidentID, "recovery_verification_started", now, map[string]any{
		"action_id":           act.ActionID,
		"incident_id":         act.IncidentID,
		"opening_event_id":    act.OpeningEventID,
		"status":              string(rec.Status),
		"verification_status": string(rec.Status),
		"occurred_at":         now.Format(time.RFC3339Nano),
		"version":             rec.Version,
	}); err != nil {
		return verifier.Record{}, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return verifier.Record{}, classifyError("commit start verification", err)
	}
	return rec, nil
}

// RecordVerificationObservation atomically evaluates one telemetry snapshot, appends an immutable
// observation row, updates verification progress, and — ONLY on sustained verified recovery with
// zero conflicting active anomalies — transitions a VERIFYING incident to RESOLVED.
func (r *Repository) RecordVerificationObservation(ctx context.Context, req RecordVerificationObservationRequest) (RecordVerificationObservationResult, error) {
	if strings.TrimSpace(req.VerificationID) == "" || req.ExpectedVersion < 1 {
		return RecordVerificationObservationResult{}, fmt.Errorf("%w: verification_id and expected_version >= 1 required", ErrInvalidInput)
	}
	maxUnhealthy := req.MaxUnhealthyBeforeFail
	if maxUnhealthy < 1 {
		maxUnhealthy = verifier.DefaultMaxUnhealthy
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return RecordVerificationObservationResult{}, classifyError("begin record verification observation", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	// Lock 1: global guard (authoritative clock + consistent lock order).
	var now time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT clock_timestamp() FROM recovery_global_guard WHERE guard_key = 'global' FOR UPDATE
	`).Scan(&now); err != nil {
		return RecordVerificationObservationResult{}, classifyError("lock global guard", err)
	}
	now = now.UTC()

	// Lookup incident scope (immutable) before locking parent first.
	var incID string
	if err := tx.QueryRow(opCtx, `SELECT incident_id FROM recovery_verifications WHERE verification_id = $1`, req.VerificationID).Scan(&incID); err != nil {
		return RecordVerificationObservationResult{}, classifyError("lookup verification incident", err)
	}

	// Lock 2: incident row.
	inc, err := getIncidentTx(opCtx, tx, incID, true)
	if err != nil {
		return RecordVerificationObservationResult{}, err
	}

	// Lock 3: verification row.
	rec, err := scanVerification(tx.QueryRow(opCtx, selectVerificationSQL+` WHERE verification_id = $1 FOR UPDATE`, req.VerificationID))
	if err != nil {
		return RecordVerificationObservationResult{}, err
	}
	if rec.Status.IsTerminal() {
		return RecordVerificationObservationResult{}, fmt.Errorf("%w: verification already terminal (%s)", recovery.ErrInvalidActionState, rec.Status)
	}
	if rec.Version != req.ExpectedVersion {
		return RecordVerificationObservationResult{}, fmt.Errorf("%w: verification version %d != expected %d", ErrStaleVersion, rec.Version, req.ExpectedVersion)
	}

	// Lock 4: recovery action row.
	act, err := scanRecoveryAction(tx.QueryRow(opCtx, selectRecoveryActionSQL+` WHERE action_id = $1 FOR UPDATE`, rec.ActionID))
	if err != nil {
		return RecordVerificationObservationResult{}, err
	}

	// Check for any unrelated active anomaly OR new anomaly opened after action_completed_at.
	var conflictingCnt int
	if err := tx.QueryRow(opCtx, `
		SELECT COUNT(*)
		  FROM incident_anomalies
		 WHERE incident_id = $1
		   AND cleared_at IS NULL
		   AND (opening_event_id <> $2 OR opened_at > $3)
	`, rec.IncidentID, rec.OpeningEventID, rec.ActionCompletedAt).Scan(&conflictingCnt); err != nil {
		return RecordVerificationObservationResult{}, classifyError("check conflicting active anomalies", err)
	}
	hasConflicting := conflictingCnt > 0

	// Check deadline expiry against authoritative PG clock_timestamp().
	var evalRes verifier.EvaluationResult
	deadlineExpired := !now.Before(rec.DeadlineAt.UTC())
	if deadlineExpired {
		evalRes = verifier.EvaluationResult{
			Classification: verifier.ObsMissingOrStale,
			ReasonCodes:    []string{"verification_deadline_expired"},
			MeasuredValues: map[string]any{},
		}
	} else {
		evalRes = verifier.EvaluateObservation(rec, req.Snapshot, hasConflicting, req.CheckPaymentDependency)
	}

	// Persist immutable observation record.
	obsID, err := verifier.NewObservationID()
	if err != nil {
		return RecordVerificationObservationResult{}, err
	}
	evalTime := req.Snapshot.EvaluationTime.UTC()
	if evalTime.IsZero() {
		evalTime = now
	}
	reasonsJSON, err := json.Marshal(evalRes.ReasonCodes)
	if err != nil {
		return RecordVerificationObservationResult{}, fmt.Errorf("%w: marshal obs reasons", ErrInvalidInput)
	}
	valuesJSON, err := json.Marshal(evalRes.MeasuredValues)
	if err != nil {
		return RecordVerificationObservationResult{}, fmt.Errorf("%w: marshal obs values", ErrInvalidInput)
	}
	if _, err := tx.Exec(opCtx, `
		INSERT INTO recovery_verification_observations (
			observation_id, verification_id, eval_time, source_sample_timestamp,
			classification, reason_codes, measured_values, recorded_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, obsID, rec.VerificationID, evalTime, evalRes.SourceSampleTimestamp,
		string(evalRes.Classification), reasonsJSON, valuesJSON, now); err != nil {
		return RecordVerificationObservationResult{}, classifyError("insert verification observation", err)
	}

	obs := verifier.ObservationRecord{
		ObservationID:         obsID,
		VerificationID:        rec.VerificationID,
		EvalTime:              evalTime,
		SourceSampleTimestamp: evalRes.SourceSampleTimestamp,
		Classification:        evalRes.Classification,
		ReasonCodes:           evalRes.ReasonCodes,
		MeasuredValues:        evalRes.MeasuredValues,
		RecordedAt:            now,
	}

	// Advance verification state machine deterministically.
	nextStatus := verifier.StatusInProgress
	nextHealthy := rec.ConsecutiveHealthy
	nextUnhealthy := rec.ConsecutiveUnhealthy
	nextTotal := rec.TotalObservations + 1
	nextEvalTime := rec.LastEvalTime
	nextSampleTS := rec.LastSampleTimestamp
	var completedAtPtr *time.Time
	var outcomeReasonPtr *string

	if deadlineExpired {
		nextHealthy = 0
		completedAtPtr = &now
		if rec.ConsecutiveUnhealthy > 0 {
			nextStatus = verifier.StatusVerificationFailed
			rStr := "verification_deadline_expired_after_breaches"
			outcomeReasonPtr = &rStr
		} else {
			nextStatus = verifier.StatusInsufficientEvidence
			rStr := "verification_deadline_expired_insufficient_evidence"
			outcomeReasonPtr = &rStr
		}
	} else {
		switch evalRes.Classification {
		case verifier.ObsQualifyingHealthy:
			nextHealthy++
			nextUnhealthy = 0
			nextEvalTime = &evalTime
			nextSampleTS = evalRes.SourceSampleTimestamp
			if nextHealthy >= rec.RequiredConsecutiveHealthy {
				nextStatus = verifier.StatusVerifiedRecovered
				completedAtPtr = &now
				rStr := "sustained_healthy_recovery_verified"
				outcomeReasonPtr = &rStr
			}
		case verifier.ObsBreached:
			nextHealthy = 0
			nextUnhealthy++
			nextEvalTime = &evalTime
			nextSampleTS = evalRes.SourceSampleTimestamp
			if nextUnhealthy >= maxUnhealthy {
				nextStatus = verifier.StatusVerificationFailed
				completedAtPtr = &now
				rStr := strings.Join(evalRes.ReasonCodes, ",")
				outcomeReasonPtr = &rStr
			}
		case verifier.ObsConflictingAnomaly:
			nextHealthy = 0
			nextStatus = verifier.StatusVerificationFailed
			completedAtPtr = &now
			rStr := "conflicting_active_anomaly"
			outcomeReasonPtr = &rStr
		case verifier.ObsMissingOrStale, verifier.ObsInsufficientTraffic:
			nextHealthy = 0
			nextEvalTime = &evalTime
			if evalRes.SourceSampleTimestamp != nil {
				nextSampleTS = evalRes.SourceSampleTimestamp
			}
		case verifier.ObsPreWindowIgnored, verifier.ObsDuplicateSample:
			// Do not advance or corrupt streak on ignored pre-window / duplicate samples.
		}
	}

	nextVersion := rec.Version + 1
	if _, err := tx.Exec(opCtx, `
		UPDATE recovery_verifications
		   SET status = $1,
		       consecutive_healthy = $2,
		       consecutive_unhealthy = $3,
		       total_observations = $4,
		       last_eval_time = $5,
		       last_sample_timestamp = $6,
		       outcome_reason = $7,
		       completed_at = $8,
		       updated_at = $9,
		       version = $10
		 WHERE verification_id = $11
		   AND version = $12
	`, string(nextStatus), nextHealthy, nextUnhealthy, nextTotal,
		nextEvalTime, nextSampleTS, outcomeReasonPtr, completedAtPtr, now, nextVersion,
		rec.VerificationID, rec.Version); err != nil {
		return RecordVerificationObservationResult{}, classifyError("update recovery verification", err)
	}

	finalIncStatus := inc.Status
	if nextStatus.IsTerminal() {
		verifActionStatus := recovery.VerificationFailed
		evType := "recovery_verification_failed"
		if nextStatus == verifier.StatusVerifiedRecovered {
			verifActionStatus = recovery.VerificationRecovered
			evType = "recovery_verification_completed"
		}
		if _, err := tx.Exec(opCtx, `
			UPDATE recovery_actions
			   SET recovery_verification_status = $1,
			       updated_at = $2
			 WHERE action_id = $3
		`, string(verifActionStatus), now, act.ActionID); err != nil {
			return RecordVerificationObservationResult{}, classifyError("update action verification status", err)
		}
		if err := insertRecoveryAuditEvent(opCtx, tx, rec.IncidentID, evType, now, map[string]any{
			"action_id":           act.ActionID,
			"incident_id":         rec.IncidentID,
			"opening_event_id":    rec.OpeningEventID,
			"status":              string(nextStatus),
			"verification_status": string(verifActionStatus),
			"reason_codes":        evalRes.ReasonCodes,
			"occurred_at":         now.Format(time.RFC3339Nano),
			"version":             nextVersion,
		}); err != nil {
			return RecordVerificationObservationResult{}, err
		}

		// Legitimate incident lifecycle transition ONLY when currently VERIFYING.
		if inc.Status == incident.StatusVerifying && act.Status == recovery.StatusCompleted {
			transAt := now
			if transAt.Before(inc.UpdatedAt.UTC()) {
				transAt = inc.UpdatedAt.UTC()
			}
			var targetIncStatus incident.Status
			var transReason string
			if nextStatus == verifier.StatusVerifiedRecovered && !hasConflicting {
				targetIncStatus = incident.StatusResolved
				transReason = "post_action_recovery_verified"
			} else {
				targetIncStatus = incident.StatusEscalated
				transReason = "post_action_recovery_verification_" + strings.ToLower(string(nextStatus))
			}
			nextInc, trRec, trErr := transitionIncidentTx(opCtx, tx, inc, targetIncStatus, transAt, transReason)
			if trErr != nil {
				return RecordVerificationObservationResult{}, trErr
			}
			finalIncStatus = nextInc.Status
			_ = trRec
		}
	}

	if err := tx.Commit(opCtx); err != nil {
		return RecordVerificationObservationResult{}, classifyError("commit verification observation", err)
	}

	rec.Status = nextStatus
	rec.ConsecutiveHealthy = nextHealthy
	rec.ConsecutiveUnhealthy = nextUnhealthy
	rec.TotalObservations = nextTotal
	rec.LastEvalTime = nextEvalTime
	rec.LastSampleTimestamp = nextSampleTS
	rec.OutcomeReason = outcomeReasonPtr
	rec.CompletedAt = completedAtPtr
	rec.UpdatedAt = now
	rec.Version = nextVersion

	return RecordVerificationObservationResult{
		Verification:   rec,
		Observation:    obs,
		IncidentStatus: finalIncStatus,
	}, nil
}

// ListActiveVerifications returns PENDING/IN_PROGRESS verifications ordered by deadline.
func (r *Repository) ListActiveVerifications(ctx context.Context, limit int) ([]verifier.Record, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	rows, err := r.db.pool.Query(opCtx, selectVerificationSQL+`
		 WHERE status IN ('PENDING', 'IN_PROGRESS')
		 ORDER BY deadline_at ASC, verification_id ASC
		 LIMIT $1
	`, limit)
	if err != nil {
		return nil, classifyError("list active verifications", err)
	}
	defer rows.Close()
	var out []verifier.Record
	for rows.Next() {
		v, err := scanVerification(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, classifyError("iterate active verifications", rows.Err())
}

// GetVerificationByAction returns the verification record for a recovery action.
func (r *Repository) GetVerificationByAction(ctx context.Context, actionID string) (verifier.Record, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	return scanVerification(r.db.pool.QueryRow(opCtx, selectVerificationSQL+` WHERE action_id = $1`, actionID))
}

// ListVerificationObservations returns append-only observations for a verification record.
func (r *Repository) ListVerificationObservations(ctx context.Context, verificationID string) ([]verifier.ObservationRecord, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	rows, err := r.db.pool.Query(opCtx, `
		SELECT observation_id, verification_id, eval_time, source_sample_timestamp,
		       classification, reason_codes, measured_values, recorded_at
		  FROM recovery_verification_observations
		 WHERE verification_id = $1
		 ORDER BY eval_time ASC, observation_id ASC
	`, verificationID)
	if err != nil {
		return nil, classifyError("list verification observations", err)
	}
	defer rows.Close()
	var out []verifier.ObservationRecord
	for rows.Next() {
		var o verifier.ObservationRecord
		var classStr string
		var rJSON, vJSON []byte
		if err := rows.Scan(&o.ObservationID, &o.VerificationID, &o.EvalTime, &o.SourceSampleTimestamp,
			&classStr, &rJSON, &vJSON, &o.RecordedAt); err != nil {
			return nil, classifyError("scan verification observation", err)
		}
		o.Classification = verifier.ObservationClass(classStr)
		_ = json.Unmarshal(rJSON, &o.ReasonCodes)
		_ = json.Unmarshal(vJSON, &o.MeasuredValues)
		o.EvalTime = o.EvalTime.UTC()
		o.RecordedAt = o.RecordedAt.UTC()
		out = append(out, o)
	}
	return out, classifyError("iterate verification observations", rows.Err())
}

// ListRecoveryActionsByIncident returns recovery actions for an incident ordered newest first.
func (r *Repository) ListRecoveryActionsByIncident(ctx context.Context, incidentID string) ([]recovery.Action, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	rows, err := r.db.pool.Query(opCtx, selectRecoveryActionSQL+` WHERE incident_id = $1 ORDER BY authorized_at DESC, action_id DESC`, incidentID)
	if err != nil {
		return nil, classifyError("list recovery actions by incident", err)
	}
	defer rows.Close()
	var out []recovery.Action
	for rows.Next() {
		a, err := scanRecoveryAction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, classifyError("iterate recovery actions", rows.Err())
}

const selectVerificationSQL = `
	SELECT schema_version, verification_id, action_id, incident_id, opening_event_id,
	       service, status, action_completed_at, lookback_window_seconds,
	       measurement_starts_at, started_at, deadline_at, completed_at,
	       required_consecutive_healthy, max_latency_p95_seconds, max_error_ratio_5xx,
	       min_request_count, max_sample_age_seconds, consecutive_healthy,
	       consecutive_unhealthy, total_observations, last_eval_time, last_sample_timestamp,
	       outcome_reason, updated_at, version
	  FROM recovery_verifications`

func scanVerification(row pgx.Row) (verifier.Record, error) {
	var v verifier.Record
	var statusStr string
	err := row.Scan(
		&v.SchemaVersion, &v.VerificationID, &v.ActionID, &v.IncidentID, &v.OpeningEventID,
		&v.Service, &statusStr, &v.ActionCompletedAt, &v.LookbackWindowSeconds,
		&v.MeasurementStartsAt, &v.StartedAt, &v.DeadlineAt, &v.CompletedAt,
		&v.RequiredConsecutiveHealthy, &v.MaxLatencyP95Seconds, &v.MaxErrorRatio5xx,
		&v.MinRequestCount, &v.MaxSampleAgeSeconds, &v.ConsecutiveHealthy,
		&v.ConsecutiveUnhealthy, &v.TotalObservations, &v.LastEvalTime, &v.LastSampleTimestamp,
		&v.OutcomeReason, &v.UpdatedAt, &v.Version,
	)
	if err != nil {
		return verifier.Record{}, classifyError("scan recovery verification", err)
	}
	v.Status = verifier.Status(statusStr)
	v.ActionCompletedAt = v.ActionCompletedAt.UTC()
	v.MeasurementStartsAt = v.MeasurementStartsAt.UTC()
	v.StartedAt = v.StartedAt.UTC()
	v.DeadlineAt = v.DeadlineAt.UTC()
	v.UpdatedAt = v.UpdatedAt.UTC()
	return v, nil
}

func getIncidentTx(ctx context.Context, tx pgx.Tx, incidentID string, forUpdate bool) (incident.Incident, error) {
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE"
	}
	var inc incident.Incident
	var statusStr string
	if err := tx.QueryRow(ctx, `
		SELECT schema_version, incident_id, service, status, opened_at, updated_at,
		       resolved_at, escalated_at, COALESCE(escalation_reason, ''), version
		  FROM incidents
		 WHERE incident_id = $1`+lock, incidentID).Scan(
		&inc.SchemaVersion, &inc.IncidentID, &inc.Service, &statusStr,
		&inc.OpenedAt, &inc.UpdatedAt, &inc.ResolvedAt, &inc.EscalatedAt,
		&inc.EscalationReason, &inc.Version,
	); err != nil {
		return incident.Incident{}, classifyError("load incident in tx", err)
	}
	inc.Status = incident.Status(statusStr)
	rows, err := tx.Query(ctx, `SELECT opening_event_id FROM incident_anomalies WHERE incident_id = $1 ORDER BY opened_at ASC, id ASC`, incidentID)
	if err != nil {
		return incident.Incident{}, classifyError("load incident triggers in tx", err)
	}
	defer rows.Close()
	for rows.Next() {
		var eid string
		if err := rows.Scan(&eid); err != nil {
			return incident.Incident{}, classifyError("scan trigger id in tx", err)
		}
		inc.TriggerEventIDs = append(inc.TriggerEventIDs, eid)
	}
	return inc, classifyError("iterate trigger ids in tx", rows.Err())
}

func transitionIncidentTx(ctx context.Context, tx pgx.Tx, inc incident.Incident, to incident.Status, at time.Time, reason string) (incident.Incident, incident.TransitionRecord, error) {
	next, rec, err := incident.Transition(inc, to, at, reason)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	var escReason *string
	if next.EscalationReason != "" {
		r := next.EscalationReason
		escReason = &r
	}
	if _, err := tx.Exec(ctx, `
		UPDATE incidents
		   SET status = $1,
		       updated_at = $2,
		       resolved_at = $3,
		       escalated_at = $4,
		       escalation_reason = $5,
		       version = $6
		 WHERE incident_id = $7
		   AND version = $8
	`, string(next.Status), next.UpdatedAt, next.ResolvedAt, next.EscalatedAt, escReason, next.Version, inc.IncidentID, inc.Version); err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, classifyError("update incident status in tx", err)
	}
	evID := fmt.Sprintf("tr-%s-v%d", next.IncidentID, next.Version)
	payload, err := json.Marshal(rec)
	if err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, fmt.Errorf("%w: marshal transition", ErrInvalidInput)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, 'lifecycle_transition', NULL, $3, $4)
	`, evID, next.IncidentID, rec.OccurredAt, payload); err != nil {
		return incident.Incident{}, incident.TransitionRecord{}, classifyError("insert lifecycle transition audit", err)
	}
	return next, rec, nil
}

// VerifyRecoverySchema checks that migrations 0005, 0006, and 0007 are applied and queryable.
func (r *Repository) VerifyRecoverySchema(ctx context.Context) error {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	for _, q := range []string{
		`SELECT 1 FROM recovery_policy_decisions LIMIT 0`,
		`SELECT 1 FROM recovery_approvals LIMIT 0`,
		`SELECT 1 FROM recovery_actions LIMIT 0`,
		`SELECT 1 FROM recovery_service_guards LIMIT 0`,
		`SELECT 1 FROM recovery_global_guard LIMIT 0`,
		`SELECT 1 FROM recovery_verifications LIMIT 0`,
		`SELECT 1 FROM recovery_verification_observations LIMIT 0`,
	} {
		if _, err := r.db.pool.Exec(opCtx, q); err != nil {
			return classifyError("verify recovery schema", err)
		}
	}
	return nil
}

var _ = errors.Is
