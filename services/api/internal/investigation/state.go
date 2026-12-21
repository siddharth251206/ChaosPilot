package investigation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

var legalTransitions = map[Status]map[Status]bool{
	StatusQueued: {
		StatusRunning:  true,
		StatusFailed:   true,
		StatusTimedOut: true,
	},
	StatusRunning: {
		StatusCompleted:            true,
		StatusInsufficientEvidence: true,
		StatusFailed:               true,
		StatusTimedOut:             true,
		StatusUncertain:            true,
	},
}

// CanTransition reports whether from -> to is permitted by the investigation state machine.
// Terminal states have zero outgoing transitions; fresh runs create new linked revisions.
func CanTransition(from, to Status) bool {
	if !IsKnownStatus(from) || !IsKnownStatus(to) {
		return false
	}
	return legalTransitions[from][to]
}

// ValidateTransition checks whether moving from -> to is legal and returns a typed error otherwise.
func ValidateTransition(from, to Status) error {
	if !IsKnownStatus(from) {
		return fmt.Errorf("%w: unknown source status %q", ErrInvalid, from)
	}
	if !IsKnownStatus(to) {
		return fmt.Errorf("%w: unknown target status %q", ErrInvalid, to)
	}
	if from.IsTerminal() {
		return fmt.Errorf("%w: cannot transition from %s to %s", ErrAlreadyTerminal, from, to)
	}
	if !CanTransition(from, to) {
		return fmt.Errorf("%w: %s -> %s is not permitted", ErrInvalidTransition, from, to)
	}
	return nil
}

// ValidateTelemetry verifies non-negativity, finiteness, and attempt-count consistency
// while strictly preserving nil (unknown) values without coercing them to zero.
func ValidateTelemetry(t Telemetry) error {
	checkNonNegInt := func(name string, p *int) error {
		if p != nil && *p < 0 {
			return fmt.Errorf("%w: telemetry.%s must be >= 0, got %d", ErrInvalid, name, *p)
		}
		return nil
	}
	for _, field := range []struct {
		name string
		val  *int
	}{
		{"evidence_fetches", t.EvidenceFetches},
		{"model_requests_initiated", t.ModelRequestsInitiated},
		{"model_responses_completed", t.ModelResponsesCompleted},
		{"validation_retries", t.ValidationRetries},
		{"prompt_tokens", t.PromptTokens},
		{"output_tokens", t.OutputTokens},
		{"thought_tokens", t.ThoughtTokens},
		{"cached_tokens", t.CachedTokens},
		{"total_tokens", t.TotalTokens},
	} {
		if err := checkNonNegInt(field.name, field.val); err != nil {
			return err
		}
	}

	if t.ModelResponsesCompleted != nil && t.ModelRequestsInitiated != nil {
		if *t.ModelResponsesCompleted > *t.ModelRequestsInitiated {
			return fmt.Errorf("%w: model_responses_completed (%d) exceeds model_requests_initiated (%d)",
				ErrInvalid, *t.ModelResponsesCompleted, *t.ModelRequestsInitiated)
		}
	}
	if t.ValidationRetries != nil && t.ModelRequestsInitiated != nil {
		if *t.ValidationRetries > 0 && *t.ValidationRetries >= *t.ModelRequestsInitiated {
			return fmt.Errorf("%w: validation_retries (%d) must be less than model_requests_initiated (%d)",
				ErrInvalid, *t.ValidationRetries, *t.ModelRequestsInitiated)
		}
	}
	if t.DurationMS != nil {
		d := *t.DurationMS
		if math.IsNaN(d) || math.IsInf(d, 0) || d < 0 {
			return fmt.Errorf("%w: duration_ms must be finite and >= 0, got %v", ErrInvalid, d)
		}
	}
	return nil
}

// ValidateRecord enforces all v1.0 contract, digest, ownership, telemetry, and lifecycle invariants.
func ValidateRecord(r Record) error {
	if r.SchemaVersion != SchemaVersionV1 {
		return fmt.Errorf("%w: unsupported schema_version %q", ErrInvalid, r.SchemaVersion)
	}
	if !investigationIDPattern.MatchString(r.InvestigationID) {
		return fmt.Errorf("%w: invalid investigation_id", ErrInvalid)
	}
	if !incidentIDPattern.MatchString(r.IncidentID) {
		return fmt.Errorf("%w: invalid incident_id", ErrInvalid)
	}
	if !openingEventIDPattern.MatchString(r.OpeningEventID) {
		return fmt.Errorf("%w: invalid opening_event_id", ErrInvalid)
	}
	if !logicalScopePattern.MatchString(r.LogicalScopeKey) {
		return fmt.Errorf("%w: invalid logical_scope_key", ErrInvalid)
	}
	if r.Revision < 1 || r.AttemptNumber < 1 || r.Version < 1 {
		return fmt.Errorf("%w: revision, attempt_number, and version must be >= 1", ErrInvalid)
	}
	if r.PreviousInvestigationID != "" {
		if !investigationIDPattern.MatchString(r.PreviousInvestigationID) || r.PreviousInvestigationID == r.InvestigationID {
			return fmt.Errorf("%w: invalid previous_investigation_id", ErrInvalid)
		}
	}
	if r.AuthorizationReason != "" && !isBoundedTrimmed(r.AuthorizationReason, maxAuthReasonLen) {
		return fmt.Errorf("%w: invalid authorization_reason", ErrInvalid)
	}
	if !IsKnownStatus(r.Status) {
		return fmt.Errorf("%w: unknown status %q", ErrInvalid, r.Status)
	}
	if !snapshotIDPattern.MatchString(r.SnapshotID) {
		return fmt.Errorf("%w: invalid snapshot_id", ErrInvalid)
	}
	if !digestPattern.MatchString(r.EvidenceContentDigest) || !digestPattern.MatchString(r.FrozenContextDigest) {
		return fmt.Errorf("%w: invalid evidence/frozen digest format", ErrInvalid)
	}
	if r.FrozenContextDigest != r.EvidenceContentDigest {
		return fmt.Errorf("%w: frozen_context_digest must equal evidence_content_digest", ErrInvalid)
	}
	if !digestPattern.MatchString(r.ExecutionConfigDigest) {
		return fmt.Errorf("%w: invalid execution_config_digest", ErrInvalid)
	}
	if r.PreparationCompletedAt.IsZero() || r.RequestedAt.IsZero() || r.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: preparation_completed_at, requested_at, and updated_at must be non-zero", ErrInvalid)
	}
	if r.UpdatedAt.Before(r.RequestedAt) {
		return fmt.Errorf("%w: updated_at precedes requested_at", ErrInvalid)
	}
	if !isBoundedTrimmed(r.PromptVersion, maxPromptVersionLen) ||
		!isBoundedTrimmed(r.ProviderName, maxProviderNameLen) ||
		!isBoundedTrimmed(r.ConfiguredModel, maxModelNameLen) {
		return fmt.Errorf("%w: prompt_version, provider_name, and configured_model must be non-empty and bounded", ErrInvalid)
	}
	if err := ValidateTelemetry(r.Telemetry); err != nil {
		return err
	}
	if len(r.ProposalPayload) > 0 && !isJSONObject(r.ProposalPayload) {
		return fmt.Errorf("%w: proposal_payload must be a JSON object", ErrInvalid)
	}

	switch r.Status {
	case StatusQueued:
		if r.OwnerToken != "" || r.LeaseExpiresAt != nil || r.StartedAt != nil || r.CompletedAt != nil || len(r.ProposalPayload) > 0 || r.FailureReason != "" {
			return fmt.Errorf("%w: QUEUED record must not have owner, lease, start, completion, proposal, or failure_reason", ErrInvalid)
		}
	case StatusRunning:
		if !ownerTokenPattern.MatchString(r.OwnerToken) || r.LeaseExpiresAt == nil || r.StartedAt == nil {
			return fmt.Errorf("%w: RUNNING record requires valid owner_token, lease_expires_at, and started_at", ErrInvalid)
		}
		if r.StartedAt.Before(r.RequestedAt) || r.LeaseExpiresAt.Before(*r.StartedAt) {
			return fmt.Errorf("%w: RUNNING timestamps out of order", ErrInvalid)
		}
		if r.CompletedAt != nil || len(r.ProposalPayload) > 0 || r.FailureReason != "" {
			return fmt.Errorf("%w: RUNNING record must not have completion, proposal, or failure_reason", ErrInvalid)
		}
	case StatusCompleted:
		if r.OwnerToken != "" || r.LeaseExpiresAt != nil || r.StartedAt == nil || r.CompletedAt == nil || len(r.ProposalPayload) == 0 || r.FailureReason != "" {
			return fmt.Errorf("%w: COMPLETED record requires started_at, completed_at, proposal_payload, and no owner/lease/failure_reason", ErrInvalid)
		}
		if r.CompletedAt.Before(*r.StartedAt) {
			return fmt.Errorf("%w: completed_at precedes started_at", ErrInvalid)
		}
	case StatusInsufficientEvidence, StatusFailed, StatusTimedOut, StatusUncertain:
		if r.OwnerToken != "" || r.LeaseExpiresAt != nil || r.CompletedAt == nil || len(r.ProposalPayload) > 0 || !isBoundedTrimmed(r.FailureReason, maxFailureReasonLen) {
			return fmt.Errorf("%w: %s record requires completed_at, failure_reason, and no owner/lease/proposal", ErrInvalid, r.Status)
		}
		if r.CompletedAt.Before(r.RequestedAt) {
			return fmt.Errorf("%w: completed_at precedes requested_at", ErrInvalid)
		}
		if r.StartedAt != nil && r.CompletedAt.Before(*r.StartedAt) {
			return fmt.Errorf("%w: completed_at precedes started_at", ErrInvalid)
		}
	}

	return nil
}

// PtrInt returns a pointer to v (helper for distinguishing explicit zero from nil/unknown).
func PtrInt(v int) *int { return &v }

// PtrFloat returns a pointer to v (helper for distinguishing explicit zero from nil/unknown).
func PtrFloat(v float64) *float64 { return &v }

// PtrTime returns a pointer to t normalized to UTC.
func PtrTime(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) >= 2 && trimmed[0] == '{' && json.Valid(trimmed)
}
