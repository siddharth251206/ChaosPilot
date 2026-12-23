package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
)

var (
	// ErrNotFound indicates the requested incident or active anomaly episode does not exist.
	ErrNotFound = errors.New("storage record not found")
	// ErrConflict indicates a uniqueness or state conflict (e.g., existing unresolved incident or duplicate active rule episode).
	ErrConflict = errors.New("storage conflict")
	// ErrEventPayloadConflict indicates an existing event_id was replayed with a conflicting payload.
	ErrEventPayloadConflict = errors.New("event id replayed with conflicting payload")
	// ErrInvalidInput indicates invalid contract input or mismatched service/rule/incident association.
	ErrInvalidInput = errors.New("invalid storage input")
	// ErrStaleVersion indicates optimistic concurrency failure (expectedVersion != current version).
	ErrStaleVersion = errors.New("stale incident version")
	// ErrStorageUnavailable indicates connection failure, timeout, cancellation, or unavailable database.
	ErrStorageUnavailable = errors.New("storage unavailable")
)

// classifyError maps driver and context errors into typed sentinel errors without exposing credentials.
func classifyError(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrNotFound) ||
		errors.Is(err, ErrConflict) ||
		errors.Is(err, ErrEventPayloadConflict) ||
		errors.Is(err, ErrInvalidInput) ||
		errors.Is(err, ErrStaleVersion) ||
		errors.Is(err, ErrStorageUnavailable) ||
		errors.Is(err, recovery.ErrCapabilityUnavailable) ||
		errors.Is(err, recovery.ErrAuthorizationExpired) ||
		errors.Is(err, recovery.ErrApprovalReplayed) ||
		errors.Is(err, recovery.ErrPolicyDenied) ||
		errors.Is(err, recovery.ErrApprovalRequired) ||
		errors.Is(err, recovery.ErrLeaseExpired) ||
		errors.Is(err, recovery.ErrExecutionConflict) ||
		errors.Is(err, recovery.ErrInvalidActionState) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%s: %w", op, ErrNotFound)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w: %v", op, ErrStorageUnavailable, err)
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return fmt.Errorf("%s: %w (constraint=%s)", op, ErrConflict, pgErr.ConstraintName)
		case "23503", "23514", "22P02": // foreign_key_violation, check_violation, invalid_text_representation
			return fmt.Errorf("%s: %w (sqlstate=%s, constraint=%s)", op, ErrInvalidInput, pgErr.Code, pgErr.ConstraintName)
		case "57P01", "57P02", "57P03", "53300": // shutdown / cannot_connect_now / too_many_connections
			return fmt.Errorf("%s: %w (sqlstate=%s)", op, ErrStorageUnavailable, pgErr.Code)
		default:
			if strings.HasPrefix(pgErr.Code, "08") {
				return fmt.Errorf("%s: %w (sqlstate=%s)", op, ErrStorageUnavailable, pgErr.Code)
			}
			return fmt.Errorf("%s: postgres error (sqlstate=%s)", op, pgErr.Code)
		}
	}

	// Avoid echoing raw driver error messages that might contain DSN fragments.
	var connErr *pgconn.ConnectError
	if errors.As(err, &connErr) {
		return fmt.Errorf("%s: %w: connection failed", op, ErrStorageUnavailable)
	}
	return fmt.Errorf("%s: %w", op, ErrStorageUnavailable)
}

func pgConstraintName(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName
	}
	return ""
}
