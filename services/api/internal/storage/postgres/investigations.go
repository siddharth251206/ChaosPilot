package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
)

// CreateInvestigationRequest supplies validated frozen-evidence metadata to queue a new investigation.
type CreateInvestigationRequest struct {
	IncidentID             string
	OpeningEventID         string
	SnapshotID             string
	EvidenceContentDigest  string
	FrozenContextDigest    string
	PreparationCompletedAt time.Time
	PromptVersion          string
	ProviderName           string
	ConfiguredModel        string
	ExecutionConfig        investigation.ExecutionConfig
	RequestedAt            time.Time
	// AuthorizeNewRevision must be true (with non-empty AuthorizationReason) to create a new
	// execution revision after a previous COMPLETED, FAILED, TIMED_OUT, or UNCERTAIN record.
	AuthorizeNewRevision bool
	AuthorizationReason  string
}

// ClaimInvestigationRequest transitions a QUEUED investigation into RUNNING with a fencing token.
// StartedAt is retained for struct compatibility; PostgreSQL clock_timestamp() is always used
// authoritatively for started_at and lease_expires_at so caller clock skew cannot extend leases.
type ClaimInvestigationRequest struct {
	InvestigationID string
	ExpectedVersion int
	StartedAt       time.Time
	LeaseDuration   time.Duration
}

// FinalizeInvestigationRequest records the terminal outcome of a RUNNING investigation.
// Requires ExpectedVersion, exact OwnerToken, and an unexpired lease against PostgreSQL clock_timestamp().
// CompletedAt is retained for struct compatibility; PostgreSQL clock_timestamp() is authoritative.
type FinalizeInvestigationRequest struct {
	InvestigationID string
	ExpectedVersion int
	OwnerToken      string
	Status          investigation.Status
	ModelVersion    string
	FinishReason    string
	Telemetry       investigation.Telemetry
	FailureReason   string
	ErrorDetail     string
	ProposalPayload json.RawMessage
	Uncertainty     []string
	CompletedAt     time.Time
}

// ListInvestigationsFilter specifies optional episode/status filters and keyset pagination.
type ListInvestigationsFilter struct {
	IncidentID     string
	OpeningEventID string
	Status         investigation.Status
	Limit          int
	Cursor         string
}

// ListInvestigationsPage is one bounded page of durable investigation records.
type ListInvestigationsPage struct {
	Items      []investigation.Record `json:"items"`
	Limit      int                    `json:"limit"`
	NextCursor string                 `json:"next_cursor,omitempty"`
}

func episodeAdvisoryLockKey(incidentID, openingEventID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(incidentID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(openingEventID))
	return int64(h.Sum64())
}

// CreateInvestigation queues a new revision for an anomaly episode or returns an existing COMPLETED
// record for the exact same logical scope key (replayed=true, zero duplicate model calls).
// Never holds a transaction open across external HTTP or LLM calls.
func (r *Repository) CreateInvestigation(ctx context.Context, req CreateInvestigationRequest) (investigation.Record, bool, error) {
	cfgDigest, err := investigation.ComputeExecutionConfigDigest(req.ExecutionConfig)
	if err != nil {
		return investigation.Record{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	scopeKey, err := investigation.ComputeLogicalScopeKey(investigation.ScopeInput{
		SchemaVersion:         investigation.SchemaVersionV1,
		IncidentID:            req.IncidentID,
		OpeningEventID:        req.OpeningEventID,
		EvidenceContentDigest: req.EvidenceContentDigest,
		PromptVersion:         req.PromptVersion,
		ProviderName:          req.ProviderName,
		ConfiguredModel:       req.ConfiguredModel,
		ExecutionConfigDigest: cfgDigest,
	})
	if err != nil {
		return investigation.Record{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	authReason := strings.TrimSpace(req.AuthorizationReason)
	if req.AuthorizeNewRevision && authReason == "" {
		return investigation.Record{}, false, fmt.Errorf("%w: authorization_reason required when AuthorizeNewRevision=true", ErrInvalidInput)
	}
	if req.AuthorizeNewRevision && len(authReason) > 256 {
		return investigation.Record{}, false, fmt.Errorf("%w: authorization_reason exceeds 256 bytes", ErrInvalidInput)
	}
	reqAt := req.RequestedAt.UTC()
	if reqAt.IsZero() {
		reqAt = time.Now().UTC()
	}
	prepAt := req.PreparationCompletedAt.UTC()
	if prepAt.IsZero() {
		return investigation.Record{}, false, fmt.Errorf("%w: preparation_completed_at must not be zero", ErrInvalidInput)
	}
	invID, err := investigation.GenerateInvestigationID()
	if err != nil {
		return investigation.Record{}, false, fmt.Errorf("create investigation id: %w", err)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return investigation.Record{}, false, classifyError("begin create investigation", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	// Serialize revision numbering & single-flight checks per anomaly episode.
	lockKey := episodeAdvisoryLockKey(req.IncidentID, req.OpeningEventID)
	if _, err := tx.Exec(opCtx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return investigation.Record{}, false, classifyError("lock investigation episode", err)
	}

	// Verify exact (incident_id, opening_event_id) exists (matches composite FK).
	var epExists int
	if err := tx.QueryRow(opCtx, `
		SELECT 1 FROM incident_anomalies WHERE incident_id = $1 AND opening_event_id = $2
	`, req.IncidentID, req.OpeningEventID).Scan(&epExists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return investigation.Record{}, false, fmt.Errorf("%w: anomaly episode does not belong to incident", ErrInvalidInput)
		}
		return investigation.Record{}, false, classifyError("verify episode ownership", err)
	}

	// Check for an active single-flight execution on this episode.
	var activeID string
	err = tx.QueryRow(opCtx, `
		SELECT investigation_id FROM incident_investigations
		 WHERE incident_id = $1 AND opening_event_id = $2 AND status IN ('QUEUED', 'RUNNING')
		 LIMIT 1
	`, req.IncidentID, req.OpeningEventID).Scan(&activeID)
	if err == nil {
		return investigation.Record{}, false, fmt.Errorf("%w: active investigation %s already exists for episode", ErrConflict, activeID)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return investigation.Record{}, false, classifyError("check active investigation", err)
	}

	// Inspect latest historical revision for lineage & authorization checks first so an older
	// COMPLETED revision never masks a newer FAILED/TIMED_OUT/UNCERTAIN attempt.
	var (
		prevID        *string
		prevStatusStr *string
		maxRev        int
		sameScopeCnt  int
	)
	err = tx.QueryRow(opCtx, `
		SELECT investigation_id, status, revision
		  FROM incident_investigations
		 WHERE incident_id = $1 AND opening_event_id = $2
		 ORDER BY revision DESC
		 LIMIT 1
	`, req.IncidentID, req.OpeningEventID).Scan(&prevID, &prevStatusStr, &maxRev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return investigation.Record{}, false, classifyError("load latest investigation revision", err)
	}
	if prevStatusStr != nil {
		prevStatus := investigation.Status(*prevStatusStr)
		if prevStatus.RequiresAuthorizationForRerun() && !req.AuthorizeNewRevision {
			return investigation.Record{}, false, fmt.Errorf("%w: previous status=%s", investigation.ErrAuthorizationRequired, prevStatus)
		}
	}

	// Check idempotent COMPLETED replay on the exact logical scope key unless operator explicitly requested a fresh revision.
	if !req.AuthorizeNewRevision {
		var existingID string
		err = tx.QueryRow(opCtx, `
			SELECT investigation_id FROM incident_investigations
			 WHERE logical_scope_key = $1 AND status = 'COMPLETED'
			 ORDER BY revision DESC
			 LIMIT 1
		`, scopeKey).Scan(&existingID)
		if err == nil {
			rec, loadErr := loadInvestigationTx(opCtx, tx, existingID)
			if loadErr != nil {
				return investigation.Record{}, false, loadErr
			}
			return rec, true, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return investigation.Record{}, false, classifyError("lookup completed scope replay", err)
		}
	}
	if err := tx.QueryRow(opCtx, `
		SELECT count(*)::int FROM incident_investigations WHERE logical_scope_key = $1
	`, scopeKey).Scan(&sameScopeCnt); err != nil {
		return investigation.Record{}, false, classifyError("count scope attempts", err)
	}

	rec := investigation.Record{
		SchemaVersion:          investigation.SchemaVersionV1,
		InvestigationID:        invID,
		IncidentID:             req.IncidentID,
		OpeningEventID:         req.OpeningEventID,
		LogicalScopeKey:        scopeKey,
		Revision:               maxRev + 1,
		AttemptNumber:          sameScopeCnt + 1,
		AuthorizationReason:    authReason,
		Status:                 investigation.StatusQueued,
		SnapshotID:             req.SnapshotID,
		EvidenceContentDigest:  req.EvidenceContentDigest,
		FrozenContextDigest:    req.FrozenContextDigest,
		PreparationCompletedAt: prepAt,
		PromptVersion:          req.PromptVersion,
		ProviderName:           req.ProviderName,
		ConfiguredModel:        req.ConfiguredModel,
		ExecutionConfigDigest:  cfgDigest,
		UncertaintyNotes:       []string{},
		RequestedAt:            reqAt,
		UpdatedAt:              reqAt,
		Version:                1,
	}
	if prevID != nil {
		rec.PreviousInvestigationID = *prevID
	}
	if err := investigation.ValidateRecord(rec); err != nil {
		return investigation.Record{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	var prevParam, authParam *string
	if rec.PreviousInvestigationID != "" {
		prevParam = &rec.PreviousInvestigationID
	}
	if rec.AuthorizationReason != "" {
		authParam = &rec.AuthorizationReason
	}
	_, err = tx.Exec(opCtx, `
		INSERT INTO incident_investigations (
			investigation_id, schema_version, incident_id, opening_event_id,
			logical_scope_key, revision, previous_investigation_id, attempt_number, authorization_reason,
			status, snapshot_id, evidence_content_digest, frozen_context_digest, preparation_completed_at,
			prompt_version, provider_name, configured_model, execution_config_digest,
			uncertainty_notes, requested_at, updated_at, version
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7, $8, $9,
			$10, $11, $12, $13, $14,
			$15, $16, $17, $18,
			'[]'::jsonb, $19, $20, $21
		)
	`, rec.InvestigationID, rec.SchemaVersion, rec.IncidentID, rec.OpeningEventID,
		rec.LogicalScopeKey, rec.Revision, prevParam, rec.AttemptNumber, authParam,
		string(rec.Status), rec.SnapshotID, rec.EvidenceContentDigest, rec.FrozenContextDigest, rec.PreparationCompletedAt,
		rec.PromptVersion, rec.ProviderName, rec.ConfiguredModel, rec.ExecutionConfigDigest,
		rec.RequestedAt, rec.UpdatedAt, rec.Version)
	if err != nil {
		return investigation.Record{}, false, classifyError("insert investigation", err)
	}

	if err := appendInvestigationAuditTx(opCtx, tx, "investigation_created", rec, reqAt); err != nil {
		return investigation.Record{}, false, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return investigation.Record{}, false, classifyError("commit create investigation", err)
	}
	return rec, false, nil
}

// ClaimInvestigation atomically transitions QUEUED -> RUNNING with a cryptographically random owner token
// and a lease computed from PostgreSQL's trusted clock_timestamp().
func (r *Repository) ClaimInvestigation(ctx context.Context, req ClaimInvestigationRequest) (investigation.Record, error) {
	if req.ExpectedVersion < 1 || req.LeaseDuration <= 0 {
		return investigation.Record{}, fmt.Errorf("%w: expected_version >= 1 and positive lease_duration required", ErrInvalidInput)
	}
	leaseMicros := req.LeaseDuration.Microseconds()
	if leaseMicros < 1 {
		leaseMicros = 1
	}
	ownerToken, err := investigation.GenerateOwnerToken()
	if err != nil {
		return investigation.Record{}, err
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return investigation.Record{}, classifyError("begin claim investigation", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	cur, err := loadInvestigationForUpdateTx(opCtx, tx, req.InvestigationID)
	if err != nil {
		return investigation.Record{}, err
	}
	if cur.Version != req.ExpectedVersion {
		return investigation.Record{}, fmt.Errorf("%w: expected %d, actual %d", ErrStaleVersion, req.ExpectedVersion, cur.Version)
	}
	if err := investigation.ValidateTransition(cur.Status, investigation.StatusRunning); err != nil {
		return investigation.Record{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	var startedAt, leaseExp time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT GREATEST($1::timestamptz, clock_timestamp()) AS started_at,
		       GREATEST($1::timestamptz, clock_timestamp()) + ($2::bigint * interval '1 microsecond') AS lease_expires_at
	`, cur.RequestedAt, leaseMicros).Scan(&startedAt, &leaseExp); err != nil {
		return investigation.Record{}, classifyError("compute db lease timestamps", err)
	}
	startedAt = startedAt.UTC()
	leaseExp = leaseExp.UTC()

	cur.Status = investigation.StatusRunning
	cur.OwnerToken = ownerToken
	cur.LeaseExpiresAt = &leaseExp
	cur.StartedAt = &startedAt
	cur.UpdatedAt = startedAt
	cur.Version++

	if err := investigation.ValidateRecord(cur); err != nil {
		return investigation.Record{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	if _, err := tx.Exec(opCtx, `
		UPDATE incident_investigations
		   SET status = $1, owner_token = $2, lease_expires_at = $3, started_at = $4, updated_at = $5, version = $6
		 WHERE investigation_id = $7 AND version = $8
	`, string(cur.Status), cur.OwnerToken, cur.LeaseExpiresAt, cur.StartedAt, cur.UpdatedAt, cur.Version,
		cur.InvestigationID, req.ExpectedVersion); err != nil {
		return investigation.Record{}, classifyError("update claim investigation", err)
	}

	if err := appendInvestigationAuditTx(opCtx, tx, "investigation_claimed", cur, startedAt); err != nil {
		return investigation.Record{}, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return investigation.Record{}, classifyError("commit claim investigation", err)
	}
	return cur, nil
}

// FinalizeInvestigation records the terminal outcome of a RUNNING investigation.
// Fails closed on stale version, stale owner_token, OR lease expiry against PostgreSQL clock_timestamp()
// (ignoring caller-supplied CompletedAt so backdated clocks can never finalize expired leases).
func (r *Repository) FinalizeInvestigation(ctx context.Context, req FinalizeInvestigationRequest) (investigation.Record, error) {
	if req.ExpectedVersion < 1 || req.OwnerToken == "" {
		return investigation.Record{}, fmt.Errorf("%w: expected_version and owner_token required", ErrInvalidInput)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return investigation.Record{}, classifyError("begin finalize investigation", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	cur, err := loadInvestigationForUpdateTx(opCtx, tx, req.InvestigationID)
	if err != nil {
		return investigation.Record{}, err
	}
	if cur.Status != investigation.StatusRunning {
		return investigation.Record{}, fmt.Errorf("%w: cannot finalize investigation in status %s", ErrInvalidInput, cur.Status)
	}
	if cur.OwnerToken != req.OwnerToken {
		return investigation.Record{}, fmt.Errorf("%w: investigation %s", investigation.ErrStaleOwner, cur.InvestigationID)
	}
	if cur.Version != req.ExpectedVersion {
		return investigation.Record{}, fmt.Errorf("%w: expected %d, actual %d", ErrStaleVersion, req.ExpectedVersion, cur.Version)
	}
	var dbNow time.Time
	if err := tx.QueryRow(opCtx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		return investigation.Record{}, classifyError("read db clock_timestamp", err)
	}
	dbNow = dbNow.UTC()
	// Reject expired leases using trusted PostgreSQL time even before ReconcileExpiredLeases sweeps the row.
	if cur.LeaseExpiresAt != nil && !dbNow.Before(*cur.LeaseExpiresAt) {
		return investigation.Record{}, fmt.Errorf("%w: investigation %s lease expired at %s (db_now=%s)",
			investigation.ErrLeaseExpired, cur.InvestigationID,
			cur.LeaseExpiresAt.UTC().Format(time.RFC3339Nano), dbNow.Format(time.RFC3339Nano))
	}
	completedAt := dbNow
	if cur.StartedAt != nil && completedAt.Before(*cur.StartedAt) {
		completedAt = cur.StartedAt.UTC()
	}
	if err := investigation.ValidateTransition(cur.Status, req.Status); err != nil {
		return investigation.Record{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	notes := req.Uncertainty
	if notes == nil {
		notes = []string{}
	}
	notesJSON, err := json.Marshal(notes)
	if err != nil {
		return investigation.Record{}, fmt.Errorf("%w: marshal uncertainty_notes", ErrInvalidInput)
	}

	cur.Status = req.Status
	cur.OwnerToken = ""
	cur.LeaseExpiresAt = nil
	cur.ModelVersion = strings.TrimSpace(req.ModelVersion)
	cur.FinishReason = strings.TrimSpace(req.FinishReason)
	cur.Telemetry = req.Telemetry
	cur.FailureReason = strings.TrimSpace(req.FailureReason)
	cur.ErrorDetail = strings.TrimSpace(req.ErrorDetail)
	cur.ProposalPayload = req.ProposalPayload
	cur.UncertaintyNotes = notes
	cur.CompletedAt = &completedAt
	cur.UpdatedAt = completedAt
	cur.Version++

	if err := investigation.ValidateRecord(cur); err != nil {
		return investigation.Record{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	var modelVer, finReason, failReason, errDetail *string
	if cur.ModelVersion != "" {
		modelVer = &cur.ModelVersion
	}
	if cur.FinishReason != "" {
		finReason = &cur.FinishReason
	}
	if cur.FailureReason != "" {
		failReason = &cur.FailureReason
	}
	if cur.ErrorDetail != "" {
		errDetail = &cur.ErrorDetail
	}
	var propParam any
	if len(cur.ProposalPayload) > 0 {
		propParam = cur.ProposalPayload
	}

	cmdTag, err := tx.Exec(opCtx, `
		UPDATE incident_investigations
		   SET status = $1,
		       owner_token = NULL,
		       lease_expires_at = NULL,
		       model_version = $2,
		       finish_reason = $3,
		       evidence_fetches = $4,
		       model_requests_initiated = $5,
		       model_responses_completed = $6,
		       validation_retries = $7,
		       prompt_tokens = $8,
		       output_tokens = $9,
		       thought_tokens = $10,
		       cached_tokens = $11,
		       total_tokens = $12,
		       duration_ms = $13,
		       failure_reason = $14,
		       error_detail = $15,
		       proposal_payload = $16,
		       uncertainty_notes = $17,
		       completed_at = $18,
		       updated_at = $19,
		       version = $20
		 WHERE investigation_id = $21 AND version = $22 AND owner_token = $23 AND lease_expires_at > clock_timestamp()
	`, string(cur.Status), modelVer, finReason,
		cur.Telemetry.EvidenceFetches, cur.Telemetry.ModelRequestsInitiated, cur.Telemetry.ModelResponsesCompleted,
		cur.Telemetry.ValidationRetries, cur.Telemetry.PromptTokens, cur.Telemetry.OutputTokens,
		cur.Telemetry.ThoughtTokens, cur.Telemetry.CachedTokens, cur.Telemetry.TotalTokens,
		cur.Telemetry.DurationMS, failReason, errDetail, propParam, notesJSON,
		cur.CompletedAt, cur.UpdatedAt, cur.Version,
		cur.InvestigationID, req.ExpectedVersion, req.OwnerToken)
	if err != nil {
		return investigation.Record{}, classifyError("update finalize investigation", err)
	}
	if cmdTag.RowsAffected() != 1 {
		return investigation.Record{}, fmt.Errorf("%w: investigation %s lost ownership or lease expired", investigation.ErrLeaseExpired, cur.InvestigationID)
	}

	auditType := "investigation_" + strings.ToLower(string(cur.Status))
	if err := appendInvestigationAuditTx(opCtx, tx, auditType, cur, completedAt); err != nil {
		return investigation.Record{}, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return investigation.Record{}, classifyError("commit finalize investigation", err)
	}
	return cur, nil
}

// ReconcileExpiredLeases moves expired RUNNING investigations to UNCERTAIN (NEVER back to QUEUED)
// using PostgreSQL clock_timestamp() authoritatively (caller-supplied now is ignored).
// Unknown attempt counts remain NULL rather than being fabricated as zero.
func (r *Repository) ReconcileExpiredLeases(ctx context.Context, _ time.Time, limit int) ([]investigation.Record, error) {
	if limit < 1 || limit > MaxPageLimit {
		return nil, fmt.Errorf("%w: reconcile limit must be 1..%d", ErrInvalidInput, MaxPageLimit)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return nil, classifyError("begin reconcile expired leases", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var dbNow time.Time
	if err := tx.QueryRow(opCtx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		return nil, classifyError("read db clock_timestamp", err)
	}
	dbNow = dbNow.UTC()

	rows, err := tx.Query(opCtx, `
		SELECT investigation_id
		  FROM incident_investigations
		 WHERE status = 'RUNNING' AND lease_expires_at <= clock_timestamp()
		 ORDER BY lease_expires_at ASC, investigation_id ASC
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED
	`, limit)
	if err != nil {
		return nil, classifyError("query expired investigation leases", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, classifyError("scan expired investigation id", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, classifyError("iterate expired investigation ids", err)
	}

	reconciled := make([]investigation.Record, 0, len(ids))
	for _, id := range ids {
		cur, err := loadInvestigationTx(opCtx, tx, id)
		if err != nil {
			return nil, err
		}
		cur.Status = investigation.StatusUncertain
		cur.OwnerToken = ""
		cur.LeaseExpiresAt = nil
		cur.FailureReason = "lease_expired"
		cur.ErrorDetail = "execution lease expired before completion; remote model call outcome is uncertain"
		cur.CompletedAt = &dbNow
		cur.UpdatedAt = dbNow
		cur.Version++

		if _, err := tx.Exec(opCtx, `
			UPDATE incident_investigations
			   SET status = 'UNCERTAIN',
			       owner_token = NULL,
			       lease_expires_at = NULL,
			       failure_reason = $1,
			       error_detail = $2,
			       completed_at = $3,
			       updated_at = $4,
			       version = $5
			 WHERE investigation_id = $6 AND status = 'RUNNING'
		`, cur.FailureReason, cur.ErrorDetail, cur.CompletedAt, cur.UpdatedAt, cur.Version, cur.InvestigationID); err != nil {
			return nil, classifyError("reconcile expired investigation", err)
		}

		if err := appendInvestigationAuditTx(opCtx, tx, "investigation_uncertain", cur, dbNow); err != nil {
			return nil, err
		}
		reconciled = append(reconciled, cur)
	}

	if err := tx.Commit(opCtx); err != nil {
		return nil, classifyError("commit reconcile expired leases", err)
	}
	return reconciled, nil
}

// GetInvestigation retrieves one durable investigation record by its execution ID.
func (r *Repository) GetInvestigation(ctx context.Context, investigationID string) (investigation.Record, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	return scanInvestigationRow(r.db.pool.QueryRow(opCtx, selectInvestigationSQL+` WHERE investigation_id = $1`, investigationID))
}

// ListInvestigations returns one bounded, keyset-paginated page ordered by (requested_at DESC, investigation_id DESC).
func (r *Repository) ListInvestigations(ctx context.Context, filter ListInvestigationsFilter) (ListInvestigationsPage, error) {
	limit, err := NormalizePageLimit(filter.Limit)
	if err != nil {
		return ListInvestigationsPage{}, err
	}
	var (
		hasCursor bool
		cur       Cursor
	)
	if filter.Cursor != "" {
		cur, err = DecodeCursor(filter.Cursor)
		if err != nil {
			return ListInvestigationsPage{}, err
		}
		hasCursor = true
	}
	if filter.Status != "" && !investigation.IsKnownStatus(filter.Status) {
		return ListInvestigationsPage{}, fmt.Errorf("%w: invalid investigation status filter", ErrInvalidInput)
	}

	var (
		clauses []string
		args    []any
	)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if filter.IncidentID != "" {
		clauses = append(clauses, "incident_id = "+addArg(filter.IncidentID))
	}
	if filter.OpeningEventID != "" {
		clauses = append(clauses, "opening_event_id = "+addArg(filter.OpeningEventID))
	}
	if filter.Status != "" {
		clauses = append(clauses, "status = "+addArg(string(filter.Status)))
	}
	if hasCursor {
		pT := addArg(cur.Timestamp)
		pID := addArg(cur.ID)
		clauses = append(clauses, fmt.Sprintf("(requested_at, investigation_id) < (%s, %s)", pT, pID))
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}
	limitP := addArg(limit + 1)

	query := fmt.Sprintf(`%s %s ORDER BY requested_at DESC, investigation_id DESC LIMIT %s`,
		selectInvestigationSQL, whereSQL, limitP)

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	rows, err := r.db.pool.Query(opCtx, query, args...)
	if err != nil {
		return ListInvestigationsPage{}, classifyError("list investigations", err)
	}
	defer rows.Close()

	items := make([]investigation.Record, 0, limit)
	for rows.Next() {
		rec, err := scanInvestigationRow(rows)
		if err != nil {
			return ListInvestigationsPage{}, err
		}
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ListInvestigationsPage{}, classifyError("iterate investigations", err)
	}

	var next string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		next = EncodeCursor(last.RequestedAt, last.InvestigationID)
	}
	return ListInvestigationsPage{Items: items, Limit: limit, NextCursor: next}, nil
}

const selectInvestigationSQL = `
	SELECT schema_version, investigation_id, incident_id, opening_event_id,
	       logical_scope_key, revision, previous_investigation_id, attempt_number, authorization_reason,
	       status, snapshot_id, evidence_content_digest, frozen_context_digest, preparation_completed_at,
	       prompt_version, provider_name, configured_model, execution_config_digest, model_version, finish_reason,
	       owner_token, lease_expires_at,
	       evidence_fetches, model_requests_initiated, model_responses_completed, validation_retries,
	       prompt_tokens, output_tokens, thought_tokens, cached_tokens, total_tokens, duration_ms,
	       failure_reason, error_detail, proposal_payload, uncertainty_notes,
	       requested_at, started_at, completed_at, updated_at, version
	  FROM incident_investigations`

func loadInvestigationTx(ctx context.Context, tx pgx.Tx, id string) (investigation.Record, error) {
	return scanInvestigationRow(tx.QueryRow(ctx, selectInvestigationSQL+` WHERE investigation_id = $1`, id))
}

func loadInvestigationForUpdateTx(ctx context.Context, tx pgx.Tx, id string) (investigation.Record, error) {
	return scanInvestigationRow(tx.QueryRow(ctx, selectInvestigationSQL+` WHERE investigation_id = $1 FOR UPDATE`, id))
}

func scanInvestigationRow(row pgx.Row) (investigation.Record, error) {
	var (
		rec        investigation.Record
		statusStr  string
		prevID     *string
		authReason *string
		modelVer   *string
		finReason  *string
		ownerTok   *string
		failReason *string
		errDetail  *string
		notesRaw   []byte
	)
	if err := row.Scan(
		&rec.SchemaVersion, &rec.InvestigationID, &rec.IncidentID, &rec.OpeningEventID,
		&rec.LogicalScopeKey, &rec.Revision, &prevID, &rec.AttemptNumber, &authReason,
		&statusStr, &rec.SnapshotID, &rec.EvidenceContentDigest, &rec.FrozenContextDigest, &rec.PreparationCompletedAt,
		&rec.PromptVersion, &rec.ProviderName, &rec.ConfiguredModel, &rec.ExecutionConfigDigest, &modelVer, &finReason,
		&ownerTok, &rec.LeaseExpiresAt,
		&rec.Telemetry.EvidenceFetches, &rec.Telemetry.ModelRequestsInitiated, &rec.Telemetry.ModelResponsesCompleted, &rec.Telemetry.ValidationRetries,
		&rec.Telemetry.PromptTokens, &rec.Telemetry.OutputTokens, &rec.Telemetry.ThoughtTokens, &rec.Telemetry.CachedTokens, &rec.Telemetry.TotalTokens, &rec.Telemetry.DurationMS,
		&failReason, &errDetail, &rec.ProposalPayload, &notesRaw,
		&rec.RequestedAt, &rec.StartedAt, &rec.CompletedAt, &rec.UpdatedAt, &rec.Version,
	); err != nil {
		return investigation.Record{}, classifyError("scan investigation", err)
	}
	rec.Status = investigation.Status(statusStr)
	if prevID != nil {
		rec.PreviousInvestigationID = *prevID
	}
	if authReason != nil {
		rec.AuthorizationReason = *authReason
	}
	if modelVer != nil {
		rec.ModelVersion = *modelVer
	}
	if finReason != nil {
		rec.FinishReason = *finReason
	}
	if ownerTok != nil {
		rec.OwnerToken = *ownerTok
	}
	if failReason != nil {
		rec.FailureReason = *failReason
	}
	if errDetail != nil {
		rec.ErrorDetail = *errDetail
	}
	rec.PreparationCompletedAt = rec.PreparationCompletedAt.UTC()
	rec.RequestedAt = rec.RequestedAt.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	if rec.StartedAt != nil {
		t := rec.StartedAt.UTC()
		rec.StartedAt = &t
	}
	if rec.CompletedAt != nil {
		t := rec.CompletedAt.UTC()
		rec.CompletedAt = &t
	}
	if rec.LeaseExpiresAt != nil {
		t := rec.LeaseExpiresAt.UTC()
		rec.LeaseExpiresAt = &t
	}
	rec.UncertaintyNotes = []string{}
	if len(notesRaw) > 0 {
		_ = json.Unmarshal(notesRaw, &rec.UncertaintyNotes)
	}
	return rec, nil
}

func appendInvestigationAuditTx(ctx context.Context, tx pgx.Tx, eventType string, rec investigation.Record, occurredAt time.Time) error {
	eventID := fmt.Sprintf("ie-%s-v%d", rec.InvestigationID, rec.Version)
	payload := map[string]any{
		"investigation_id":        rec.InvestigationID,
		"incident_id":             rec.IncidentID,
		"opening_event_id":        rec.OpeningEventID,
		"logical_scope_key":       rec.LogicalScopeKey,
		"revision":                rec.Revision,
		"attempt_number":          rec.AttemptNumber,
		"status":                  string(rec.Status),
		"snapshot_id":             rec.SnapshotID,
		"evidence_content_digest": rec.EvidenceContentDigest,
		"prompt_version":          rec.PromptVersion,
		"provider_name":           rec.ProviderName,
		"configured_model":        rec.ConfiguredModel,
		"occurred_at":             occurredAt.UTC().Format(time.RFC3339Nano),
		"version":                 rec.Version,
	}
	if rec.ModelVersion != "" {
		payload["model_version"] = rec.ModelVersion
	}
	if rec.FailureReason != "" {
		payload["failure_reason"] = rec.FailureReason
	}
	if rec.AuthorizationReason != "" {
		payload["authorization_reason"] = rec.AuthorizationReason
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("%w: marshal investigation audit payload", ErrInvalidInput)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, $3, NULL, $4, $5)
	`, eventID, rec.IncidentID, eventType, occurredAt.UTC(), raw); err != nil {
		return classifyError("insert investigation audit event", err)
	}
	return nil
}
