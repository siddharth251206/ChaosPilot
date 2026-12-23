package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
)

const (
	dispatchQueueAdvisoryLockKey = int64(72408601)
	GlobalBudgetKey              = "global"
)

// DispatchStatus identifies the durable lifecycle state of one automatic investigation dispatch job.
type DispatchStatus string

const (
	DispatchPending           DispatchStatus = "PENDING"
	DispatchDispatching       DispatchStatus = "DISPATCHING"
	DispatchDispatched        DispatchStatus = "DISPATCHED"
	DispatchSuppressed        DispatchStatus = "SUPPRESSED"
	DispatchSkippedHistorical DispatchStatus = "SKIPPED_HISTORICAL"
	DispatchFailed            DispatchStatus = "FAILED"
	DispatchUncertain         DispatchStatus = "UNCERTAIN"
)

var (
	// ErrDispatchLeaseExpired indicates the dispatch worker lease expired or ownership changed.
	ErrDispatchLeaseExpired = errors.New("dispatch job lease expired or stale owner")
)

// AutoDispatchEnqueueConfig configures optional transactional outbox enqueue inside
// CreateIncident and AttachAnomaly. Disabled by default (zero extra DB queries when Enabled=false).
type AutoDispatchEnqueueConfig struct {
	Enabled           bool
	MaxQueueDepth     int
	CorrelationWindow time.Duration
}

// DispatchJob represents one row in investigation_dispatch_jobs.
type DispatchJob struct {
	JobID                 string
	IncidentID            string
	OpeningEventID        string
	Service               string
	RuleID                detection.RuleID
	Status                DispatchStatus
	Reason                string
	InvestigationID       string
	ReservedModelAttempts int
	ConsumedModelAttempts *int
	OwnerToken            string
	LeaseExpiresAt        *time.Time
	EnqueuedAt            time.Time
	ClaimedAt             *time.Time
	CompletedAt           *time.Time
	UpdatedAt             time.Time
	Version               int
}

// DispatchBudget represents the durable global model-call budget row.
type DispatchBudget struct {
	BudgetKey     string
	MaxModelCalls int
	ReservedCalls int
	ConsumedCalls int
	UpdatedAt     time.Time
}

// ClaimDispatchRequest configures claiming one PENDING job with atomic eligibility, cooldown, and budget checks.
type ClaimDispatchRequest struct {
	BudgetKey        string
	MaxModelCalls    int
	MaxModelAttempts int
	ServiceCooldown  time.Duration
	LeaseDuration    time.Duration
}

// ClaimDispatchOutcome returns either a claimed DISPATCHING job, a deterministically SUPPRESSED job,
// or nil Job when no PENDING job is currently queued.
type ClaimDispatchOutcome struct {
	Job *DispatchJob
}

// FinalizeDispatchRequest settles a DISPATCHING job and its reserved budget atomically.
type FinalizeDispatchRequest struct {
	JobID                 string
	ExpectedVersion       int
	OwnerToken            string
	BudgetKey             string
	Status                DispatchStatus
	Reason                string
	InvestigationID       string
	ConsumedModelAttempts *int // nil on UNCERTAIN; budget conservatively retains full reserved amount.
}

// SetAutoDispatchPolicy enables or disables atomic transactional outbox enqueue inside
// CreateIncident and AttachAnomaly. Must be configured before serving concurrent traffic.
func (r *Repository) SetAutoDispatchPolicy(cfg AutoDispatchEnqueueConfig) error {
	if cfg.Enabled {
		if cfg.MaxQueueDepth < 1 {
			return fmt.Errorf("%w: MaxQueueDepth must be >= 1", ErrInvalidInput)
		}
		if cfg.CorrelationWindow < 0 {
			return fmt.Errorf("%w: CorrelationWindow must not be negative", ErrInvalidInput)
		}
	}
	r.dispatchCfg = cfg
	return nil
}

func generateDispatchJobID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate dispatch job id: %w", err)
	}
	return "job-" + hex.EncodeToString(buf[:]), nil
}

// enqueueDispatchJobTx runs INSIDE the CreateIncident / AttachAnomaly transaction so the job row
// and audit event commit or roll back atomically with the anomaly_opened episode.
func (r *Repository) enqueueDispatchJobTx(ctx context.Context, tx pgx.Tx, incidentID string, ev incident.AnomalyEvent) error {
	if !r.dispatchCfg.Enabled {
		return nil
	}
	// Serialize queue-depth and correlation window checks across concurrent enqueues.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, dispatchQueueAdvisoryLockKey); err != nil {
		return classifyError("lock dispatch queue", err)
	}

	// Idempotent: if this opening_event_id already has a dispatch job, do nothing.
	var existingID string
	err := tx.QueryRow(ctx, `SELECT job_id FROM investigation_dispatch_jobs WHERE opening_event_id = $1`, ev.EventID).Scan(&existingID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return classifyError("check existing dispatch job", err)
	}

	var nowDB time.Time
	if err := tx.QueryRow(ctx, `SELECT GREATEST($1::timestamptz, clock_timestamp())`, ev.ConfirmedAt.UTC()).Scan(&nowDB); err != nil {
		return classifyError("read dispatch enqueue time", err)
	}
	nowDB = nowDB.UTC()

	status := DispatchPending
	reason := ""
	var completedAt *time.Time

	// 1. Conservative correlated-rule suppression: avoid paying for redundant investigations
	//    when another rule on the same incident recently queued, is active, or dispatched.
	if r.dispatchCfg.CorrelationWindow > 0 {
		windowMicros := r.dispatchCfg.CorrelationWindow.Microseconds()
		var correlated bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				  FROM investigation_dispatch_jobs
				 WHERE incident_id = $1
				   AND (
				       status IN ('PENDING', 'DISPATCHING')
				       OR (status = 'DISPATCHED' AND completed_at >= $2::timestamptz - ($3::bigint * interval '1 microsecond'))
				   )
			)
		`, incidentID, nowDB, windowMicros).Scan(&correlated); err != nil {
			return classifyError("check correlated dispatch job", err)
		}
		if correlated {
			status = DispatchSuppressed
			reason = "correlated_recent_job"
			cp := nowDB
			completedAt = &cp
		}
	}

	// 2. Bounded queue capacity backpressure (preserves episode traceability as SUPPRESSED).
	if status == DispatchPending {
		var activeDepth int
		if err := tx.QueryRow(ctx, `
			SELECT count(*)::int FROM investigation_dispatch_jobs WHERE status IN ('PENDING', 'DISPATCHING')
		`).Scan(&activeDepth); err != nil {
			return classifyError("count active dispatch queue", err)
		}
		if activeDepth >= r.dispatchCfg.MaxQueueDepth {
			status = DispatchSuppressed
			reason = "queue_capacity_exceeded"
			cp := nowDB
			completedAt = &cp
		}
	}

	jobID, err := generateDispatchJobID()
	if err != nil {
		return err
	}
	var reasonPtr *string
	if reason != "" {
		reasonPtr = &reason
	}
	job := DispatchJob{
		JobID:          jobID,
		IncidentID:     incidentID,
		OpeningEventID: ev.EventID,
		Service:        ev.Service,
		RuleID:         ev.RuleID,
		Status:         status,
		Reason:         reason,
		EnqueuedAt:     nowDB,
		CompletedAt:    completedAt,
		UpdatedAt:      nowDB,
		Version:        1,
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO investigation_dispatch_jobs (
			job_id, incident_id, opening_event_id, service, rule_id, status, reason,
			reserved_model_attempts, enqueued_at, completed_at, updated_at, version
		) VALUES ($1, $2, $3, $4, $5, $6, $7, 0, $8, $9, $10, 1)
	`, job.JobID, job.IncidentID, job.OpeningEventID, job.Service, string(job.RuleID), string(job.Status),
		reasonPtr, job.EnqueuedAt, job.CompletedAt, job.UpdatedAt); err != nil {
		return classifyError("insert dispatch job", err)
	}

	auditType := "dispatch_enqueued"
	if status == DispatchSuppressed {
		auditType = "dispatch_suppressed"
	}
	return appendDispatchAuditTx(ctx, tx, auditType, job, nowDB)
}

// VerifyDispatchSchema checks synchronously on startup that all migration 0004 tables
// exist and are readable by the least-privilege application role before enabling outbox enqueue.
func (r *Repository) VerifyDispatchSchema(ctx context.Context) error {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()
	for _, tbl := range []string{
		"investigation_dispatch_jobs",
		"investigation_dispatch_budget",
		"investigation_service_cooldowns",
	} {
		var dummy int
		if err := r.db.pool.QueryRow(opCtx, `SELECT count(*)::int FROM `+tbl+` WHERE false`).Scan(&dummy); err != nil {
			return classifyError("verify dispatch table "+tbl, err)
		}
	}
	return nil
}

// EnsureDispatchBudget initializes the durable global budget row without resetting existing usage.
func (r *Repository) EnsureDispatchBudget(ctx context.Context, budgetKey string, maxModelCalls int) (DispatchBudget, error) {
	if strings.TrimSpace(budgetKey) == "" || maxModelCalls < 0 {
		return DispatchBudget{}, fmt.Errorf("%w: valid budgetKey and non-negative maxModelCalls required", ErrInvalidInput)
	}
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	if _, err := r.db.pool.Exec(opCtx, `
		INSERT INTO investigation_dispatch_budget (budget_key, max_model_calls, reserved_calls, consumed_calls, updated_at)
		VALUES ($1, $2, 0, 0, clock_timestamp())
		ON CONFLICT (budget_key) DO NOTHING
	`, budgetKey, maxModelCalls); err != nil {
		return DispatchBudget{}, classifyError("ensure dispatch budget", err)
	}
	return r.GetDispatchBudget(ctx, budgetKey)
}

// GetDispatchBudget reads the current durable global budget accounting row.
func (r *Repository) GetDispatchBudget(ctx context.Context, budgetKey string) (DispatchBudget, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	var b DispatchBudget
	err := r.db.pool.QueryRow(opCtx, `
		SELECT budget_key, max_model_calls, reserved_calls, consumed_calls, updated_at
		  FROM investigation_dispatch_budget
		 WHERE budget_key = $1
	`, budgetKey).Scan(&b.BudgetKey, &b.MaxModelCalls, &b.ReservedCalls, &b.ConsumedCalls, &b.UpdatedAt)
	if err != nil {
		return DispatchBudget{}, classifyError("get dispatch budget", err)
	}
	b.UpdatedAt = b.UpdatedAt.UTC()
	return b, nil
}

// ClaimNextDispatchJob atomically selects the oldest PENDING job (SKIP LOCKED), rechecks incident/anomaly
// eligibility, enforces durable per-service cooldown, and reserves worst-case model_attempts from the
// durable global budget. Never holds a DB transaction open during remote HTTP/LLM execution.
func (r *Repository) ClaimNextDispatchJob(ctx context.Context, req ClaimDispatchRequest) (ClaimDispatchOutcome, error) {
	if strings.TrimSpace(req.BudgetKey) == "" || req.MaxModelCalls < 0 || req.MaxModelAttempts < 1 || req.LeaseDuration <= 0 || req.ServiceCooldown < 0 {
		return ClaimDispatchOutcome{}, fmt.Errorf("%w: invalid claim dispatch request", ErrInvalidInput)
	}
	leaseMicros := req.LeaseDuration.Microseconds()
	if leaseMicros < 1 {
		leaseMicros = 1
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return ClaimDispatchOutcome{}, classifyError("begin claim dispatch job", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	job, err := scanDispatchJobRow(tx.QueryRow(opCtx, selectDispatchJobSQL+`
		 WHERE status = 'PENDING'
		 ORDER BY enqueued_at ASC, job_id ASC
		 LIMIT 1
		 FOR UPDATE SKIP LOCKED
	`))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ClaimDispatchOutcome{}, nil
		}
		return ClaimDispatchOutcome{}, err
	}

	var dbNow time.Time
	if err := tx.QueryRow(opCtx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		return ClaimDispatchOutcome{}, classifyError("read db clock_timestamp", err)
	}
	dbNow = dbNow.UTC()

	suppress := func(reason string) (ClaimDispatchOutcome, error) {
		job.Status = DispatchSuppressed
		job.Reason = reason
		job.OwnerToken = ""
		job.LeaseExpiresAt = nil
		job.CompletedAt = &dbNow
		job.UpdatedAt = dbNow
		job.Version++
		if _, err := tx.Exec(opCtx, `
			UPDATE investigation_dispatch_jobs
			   SET status = 'SUPPRESSED', reason = $1, completed_at = $2, updated_at = $3, version = $4
			 WHERE job_id = $5 AND version = $6
		`, reason, dbNow, dbNow, job.Version, job.JobID, job.Version-1); err != nil {
			return ClaimDispatchOutcome{}, classifyError("suppress dispatch job", err)
		}
		if err := appendDispatchAuditTx(opCtx, tx, "dispatch_suppressed", job, dbNow); err != nil {
			return ClaimDispatchOutcome{}, err
		}
		if err := tx.Commit(opCtx); err != nil {
			return ClaimDispatchOutcome{}, classifyError("commit suppressed dispatch job", err)
		}
		return ClaimDispatchOutcome{Job: &job}, nil
	}

	// 1. Recheck incident & anomaly eligibility before spending any model budget.
	var incStatus string
	var clearedAt *time.Time
	if err := tx.QueryRow(opCtx, `
		SELECT i.status, a.cleared_at
		  FROM incidents i
		  JOIN incident_anomalies a ON a.incident_id = i.incident_id
		 WHERE i.incident_id = $1 AND a.opening_event_id = $2
	`, job.IncidentID, job.OpeningEventID).Scan(&incStatus, &clearedAt); err != nil {
		return ClaimDispatchOutcome{}, classifyError("recheck dispatch eligibility", err)
	}
	if incStatus == string(incident.StatusResolved) || incStatus == string(incident.StatusEscalated) {
		return suppress("incident_not_eligible")
	}
	if clearedAt != nil {
		return suppress("anomaly_already_cleared")
	}

	// 2. Check durable per-service cooldown (PostgreSQL clock_timestamp()).
	var cooldownUntil time.Time
	err = tx.QueryRow(opCtx, `
		SELECT cooldown_until FROM investigation_service_cooldowns WHERE service = $1 FOR UPDATE
	`, job.Service).Scan(&cooldownUntil)
	if err == nil && cooldownUntil.UTC().After(dbNow) {
		return suppress("service_cooldown")
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ClaimDispatchOutcome{}, classifyError("check service cooldown", err)
	}

	// 3. Ensure & lock durable global budget row, then reserve worst-case model_attempts.
	if _, err := tx.Exec(opCtx, `
		INSERT INTO investigation_dispatch_budget (budget_key, max_model_calls, reserved_calls, consumed_calls, updated_at)
		VALUES ($1, $2, 0, 0, clock_timestamp())
		ON CONFLICT (budget_key) DO NOTHING
	`, req.BudgetKey, req.MaxModelCalls); err != nil {
		return ClaimDispatchOutcome{}, classifyError("init dispatch budget row", err)
	}
	var maxCalls, reserved, consumed int
	if err := tx.QueryRow(opCtx, `
		SELECT max_model_calls, reserved_calls, consumed_calls
		  FROM investigation_dispatch_budget
		 WHERE budget_key = $1
		 FOR UPDATE
	`, req.BudgetKey).Scan(&maxCalls, &reserved, &consumed); err != nil {
		return ClaimDispatchOutcome{}, classifyError("lock dispatch budget", err)
	}
	if consumed+reserved+req.MaxModelAttempts > maxCalls {
		return suppress("budget_exhausted")
	}

	ownerToken, err := investigation.GenerateOwnerToken()
	if err != nil {
		return ClaimDispatchOutcome{}, err
	}
	leaseExp := dbNow.Add(time.Duration(leaseMicros) * time.Microsecond)

	if _, err := tx.Exec(opCtx, `
		UPDATE investigation_dispatch_budget
		   SET reserved_calls = reserved_calls + $1, updated_at = $2
		 WHERE budget_key = $3
	`, req.MaxModelAttempts, dbNow, req.BudgetKey); err != nil {
		return ClaimDispatchOutcome{}, classifyError("reserve dispatch budget", err)
	}

	if req.ServiceCooldown > 0 {
		nextCooldown := dbNow.Add(req.ServiceCooldown)
		if _, err := tx.Exec(opCtx, `
			INSERT INTO investigation_service_cooldowns (service, cooldown_until, last_job_id, updated_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (service) DO UPDATE
			   SET cooldown_until = EXCLUDED.cooldown_until,
			       last_job_id = EXCLUDED.last_job_id,
			       updated_at = EXCLUDED.updated_at
		`, job.Service, nextCooldown, job.JobID, dbNow); err != nil {
			return ClaimDispatchOutcome{}, classifyError("update service cooldown", err)
		}
	}

	job.Status = DispatchDispatching
	job.ReservedModelAttempts = req.MaxModelAttempts
	job.OwnerToken = ownerToken
	job.LeaseExpiresAt = &leaseExp
	job.ClaimedAt = &dbNow
	job.UpdatedAt = dbNow
	job.Version++

	if _, err := tx.Exec(opCtx, `
		UPDATE investigation_dispatch_jobs
		   SET status = 'DISPATCHING',
		       reserved_model_attempts = $1,
		       owner_token = $2,
		       lease_expires_at = $3,
		       claimed_at = $4,
		       updated_at = $5,
		       version = $6
		 WHERE job_id = $7 AND version = $8 AND status = 'PENDING'
	`, job.ReservedModelAttempts, job.OwnerToken, job.LeaseExpiresAt, job.ClaimedAt, job.UpdatedAt, job.Version,
		job.JobID, job.Version-1); err != nil {
		return ClaimDispatchOutcome{}, classifyError("claim dispatch job", err)
	}

	if err := appendDispatchAuditTx(opCtx, tx, "dispatch_claimed", job, dbNow); err != nil {
		return ClaimDispatchOutcome{}, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return ClaimDispatchOutcome{}, classifyError("commit claim dispatch job", err)
	}
	return ClaimDispatchOutcome{Job: &job}, nil
}

// FinalizeDispatchJob settles a DISPATCHING job and its reserved global budget atomically
// using PostgreSQL clock_timestamp() lease fencing. On UNCERTAIN (or nil ConsumedModelAttempts),
// the full worst-case reserved amount is conservatively charged to consumed_calls.
func (r *Repository) FinalizeDispatchJob(ctx context.Context, req FinalizeDispatchRequest) (DispatchJob, error) {
	if req.ExpectedVersion < 1 || req.OwnerToken == "" || strings.TrimSpace(req.BudgetKey) == "" {
		return DispatchJob{}, fmt.Errorf("%w: invalid finalize dispatch request", ErrInvalidInput)
	}
	switch req.Status {
	case DispatchDispatched, DispatchSuppressed, DispatchFailed, DispatchUncertain:
	default:
		return DispatchJob{}, fmt.Errorf("%w: invalid terminal dispatch status %q", ErrInvalidInput, req.Status)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return DispatchJob{}, classifyError("begin finalize dispatch job", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	job, err := scanDispatchJobRow(tx.QueryRow(opCtx, selectDispatchJobSQL+` WHERE job_id = $1 FOR UPDATE`, req.JobID))
	if err != nil {
		return DispatchJob{}, err
	}
	if job.Status != DispatchDispatching || job.OwnerToken != req.OwnerToken || job.Version != req.ExpectedVersion {
		return DispatchJob{}, fmt.Errorf("%w: dispatch job %s", ErrDispatchLeaseExpired, job.JobID)
	}

	var dbNow time.Time
	if err := tx.QueryRow(opCtx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		return DispatchJob{}, classifyError("read db clock_timestamp", err)
	}
	dbNow = dbNow.UTC()
	if job.LeaseExpiresAt != nil && !dbNow.Before(*job.LeaseExpiresAt) {
		return DispatchJob{}, fmt.Errorf("%w: dispatch job %s expired at %s", ErrDispatchLeaseExpired, job.JobID, job.LeaseExpiresAt.UTC().Format(time.RFC3339Nano))
	}

	charge := job.ReservedModelAttempts
	if req.Status != DispatchUncertain && req.ConsumedModelAttempts != nil {
		if *req.ConsumedModelAttempts < 0 {
			return DispatchJob{}, fmt.Errorf("%w: consumed_model_attempts must be >= 0", ErrInvalidInput)
		}
		charge = *req.ConsumedModelAttempts
	}

	if _, err := tx.Exec(opCtx, `
		UPDATE investigation_dispatch_budget
		   SET reserved_calls = GREATEST(0, reserved_calls - $1),
		       consumed_calls = consumed_calls + $2,
		       updated_at = $3
		 WHERE budget_key = $4
	`, job.ReservedModelAttempts, charge, dbNow, req.BudgetKey); err != nil {
		return DispatchJob{}, classifyError("settle dispatch budget", err)
	}

	job.Status = req.Status
	job.Reason = strings.TrimSpace(req.Reason)
	job.InvestigationID = strings.TrimSpace(req.InvestigationID)
	job.ConsumedModelAttempts = req.ConsumedModelAttempts
	job.OwnerToken = ""
	job.LeaseExpiresAt = nil
	job.CompletedAt = &dbNow
	job.UpdatedAt = dbNow
	job.Version++

	var reasonPtr, invPtr *string
	if job.Reason != "" {
		reasonPtr = &job.Reason
	}
	if job.InvestigationID != "" {
		invPtr = &job.InvestigationID
	}

	cmdTag, err := tx.Exec(opCtx, `
		UPDATE investigation_dispatch_jobs
		   SET status = $1,
		       reason = $2,
		       investigation_id = $3,
		       consumed_model_attempts = $4,
		       owner_token = NULL,
		       lease_expires_at = NULL,
		       completed_at = $5,
		       updated_at = $6,
		       version = $7
		 WHERE job_id = $8 AND version = $9 AND owner_token = $10 AND lease_expires_at > clock_timestamp()
	`, string(job.Status), reasonPtr, invPtr, job.ConsumedModelAttempts,
		job.CompletedAt, job.UpdatedAt, job.Version,
		job.JobID, req.ExpectedVersion, req.OwnerToken)
	if err != nil {
		return DispatchJob{}, classifyError("update finalize dispatch job", err)
	}
	if cmdTag.RowsAffected() != 1 {
		return DispatchJob{}, fmt.Errorf("%w: dispatch job %s lost lease", ErrDispatchLeaseExpired, job.JobID)
	}

	auditType := "dispatch_" + strings.ToLower(string(job.Status))
	if err := appendDispatchAuditTx(opCtx, tx, auditType, job, dbNow); err != nil {
		return DispatchJob{}, err
	}
	if err := tx.Commit(opCtx); err != nil {
		return DispatchJob{}, classifyError("commit finalize dispatch job", err)
	}
	return job, nil
}

// ReconcileExpiredDispatchLeases transitions expired DISPATCHING jobs to UNCERTAIN (NEVER back to PENDING),
// conservatively charging their full reserved_model_attempts to consumed_calls.
func (r *Repository) ReconcileExpiredDispatchLeases(ctx context.Context, budgetKey string, limit int) ([]DispatchJob, error) {
	if strings.TrimSpace(budgetKey) == "" || limit < 1 || limit > MaxPageLimit {
		return nil, fmt.Errorf("%w: valid budgetKey and limit 1..%d required", ErrInvalidInput, MaxPageLimit)
	}

	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	tx, err := r.db.pool.Begin(opCtx)
	if err != nil {
		return nil, classifyError("begin reconcile expired dispatch leases", err)
	}
	defer func() { _ = tx.Rollback(opCtx) }()

	var dbNow time.Time
	if err := tx.QueryRow(opCtx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		return nil, classifyError("read db clock_timestamp", err)
	}
	dbNow = dbNow.UTC()

	rows, err := tx.Query(opCtx, `
		SELECT job_id
		  FROM investigation_dispatch_jobs
		 WHERE status = 'DISPATCHING' AND lease_expires_at <= clock_timestamp()
		 ORDER BY lease_expires_at ASC, job_id ASC
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED
	`, limit)
	if err != nil {
		return nil, classifyError("query expired dispatch jobs", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, classifyError("scan expired dispatch job id", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, classifyError("iterate expired dispatch job ids", err)
	}

	out := make([]DispatchJob, 0, len(ids))
	for _, id := range ids {
		job, err := scanDispatchJobRow(tx.QueryRow(opCtx, selectDispatchJobSQL+` WHERE job_id = $1`, id))
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(opCtx, `
			UPDATE investigation_dispatch_budget
			   SET reserved_calls = GREATEST(0, reserved_calls - $1),
			       consumed_calls = consumed_calls + $1,
			       updated_at = $2
			 WHERE budget_key = $3
		`, job.ReservedModelAttempts, dbNow, budgetKey); err != nil {
			return nil, classifyError("settle expired dispatch budget", err)
		}

		job.Status = DispatchUncertain
		job.Reason = "lease_expired"
		job.ConsumedModelAttempts = nil
		job.OwnerToken = ""
		job.LeaseExpiresAt = nil
		job.CompletedAt = &dbNow
		job.UpdatedAt = dbNow
		job.Version++

		if _, err := tx.Exec(opCtx, `
			UPDATE investigation_dispatch_jobs
			   SET status = 'UNCERTAIN',
			       reason = 'lease_expired',
			       consumed_model_attempts = NULL,
			       owner_token = NULL,
			       lease_expires_at = NULL,
			       completed_at = $1,
			       updated_at = $2,
			       version = $3
			 WHERE job_id = $4 AND status = 'DISPATCHING'
		`, dbNow, dbNow, job.Version, job.JobID); err != nil {
			return nil, classifyError("reconcile expired dispatch job", err)
		}
		if err := appendDispatchAuditTx(opCtx, tx, "dispatch_uncertain", job, dbNow); err != nil {
			return nil, err
		}
		out = append(out, job)
	}

	if err := tx.Commit(opCtx); err != nil {
		return nil, classifyError("commit reconcile expired dispatch leases", err)
	}
	return out, nil
}

// ListDispatchJobs retrieves dispatch jobs for an incident ordered deterministically (enqueued_at ASC, job_id ASC).
func (r *Repository) ListDispatchJobs(ctx context.Context, incidentID string) ([]DispatchJob, error) {
	opCtx, cancel := context.WithTimeout(ctx, r.db.queryTimeout)
	defer cancel()

	rows, err := r.db.pool.Query(opCtx, selectDispatchJobSQL+` WHERE incident_id = $1 ORDER BY enqueued_at ASC, job_id ASC`, incidentID)
	if err != nil {
		return nil, classifyError("list dispatch jobs", err)
	}
	defer rows.Close()

	var out []DispatchJob
	for rows.Next() {
		job, err := scanDispatchJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyError("iterate dispatch jobs", err)
	}
	return out, nil
}

const selectDispatchJobSQL = `
	SELECT job_id, incident_id, opening_event_id, service, rule_id, status, reason, investigation_id,
	       reserved_model_attempts, consumed_model_attempts, owner_token, lease_expires_at,
	       enqueued_at, claimed_at, completed_at, updated_at, version
	  FROM investigation_dispatch_jobs`

func scanDispatchJobRow(row pgx.Row) (DispatchJob, error) {
	var (
		j         DispatchJob
		ruleStr   string
		statusStr string
		reason    *string
		invID     *string
		ownerTok  *string
	)
	if err := row.Scan(
		&j.JobID, &j.IncidentID, &j.OpeningEventID, &j.Service, &ruleStr, &statusStr, &reason, &invID,
		&j.ReservedModelAttempts, &j.ConsumedModelAttempts, &ownerTok, &j.LeaseExpiresAt,
		&j.EnqueuedAt, &j.ClaimedAt, &j.CompletedAt, &j.UpdatedAt, &j.Version,
	); err != nil {
		return DispatchJob{}, classifyError("scan dispatch job", err)
	}
	j.RuleID = detection.RuleID(ruleStr)
	j.Status = DispatchStatus(statusStr)
	if reason != nil {
		j.Reason = *reason
	}
	if invID != nil {
		j.InvestigationID = *invID
	}
	if ownerTok != nil {
		j.OwnerToken = *ownerTok
	}
	j.EnqueuedAt = j.EnqueuedAt.UTC()
	j.UpdatedAt = j.UpdatedAt.UTC()
	if j.ClaimedAt != nil {
		t := j.ClaimedAt.UTC()
		j.ClaimedAt = &t
	}
	if j.CompletedAt != nil {
		t := j.CompletedAt.UTC()
		j.CompletedAt = &t
	}
	if j.LeaseExpiresAt != nil {
		t := j.LeaseExpiresAt.UTC()
		j.LeaseExpiresAt = &t
	}
	return j, nil
}

func appendDispatchAuditTx(ctx context.Context, tx pgx.Tx, eventType string, job DispatchJob, occurredAt time.Time) error {
	eventID := fmt.Sprintf("de-%s-v%d", job.JobID, job.Version)
	payload := map[string]any{
		"job_id":                  job.JobID,
		"incident_id":             job.IncidentID,
		"opening_event_id":        job.OpeningEventID,
		"service":                 job.Service,
		"rule_id":                 string(job.RuleID),
		"status":                  string(job.Status),
		"reserved_model_attempts": job.ReservedModelAttempts,
		"occurred_at":             occurredAt.UTC().Format(time.RFC3339Nano),
		"version":                 job.Version,
	}
	if job.Reason != "" {
		payload["reason"] = job.Reason
	}
	if job.InvestigationID != "" {
		payload["investigation_id"] = job.InvestigationID
	}
	if job.ConsumedModelAttempts != nil {
		payload["consumed_model_attempts"] = *job.ConsumedModelAttempts
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("%w: marshal dispatch audit payload", ErrInvalidInput)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO incident_events (
			event_id, incident_id, event_type, source_anomaly_event_id, recorded_at, payload
		) VALUES ($1, $2, $3, NULL, $4, $5)
	`, eventID, job.IncidentID, eventType, occurredAt.UTC(), raw); err != nil {
		return classifyError("insert dispatch audit event", err)
	}
	return nil
}
