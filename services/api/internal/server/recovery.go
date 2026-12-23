package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/verifier"
)

const (
	operatorTokenHeader = "X-ChaosPilot-Operator-Token"
	maxLabRecoveryBytes = 8 * 1024
)

var recoveryActionIDPattern = regexp.MustCompile(`^ract-[0-9a-f]{32}$`)

// RecoveryReader provides read-only access to persisted recovery actions and verification history.
type RecoveryReader interface {
	ListRecoveryActionsByIncident(ctx context.Context, incidentID string) ([]recovery.Action, error)
	GetRecoveryAction(ctx context.Context, actionID string) (recovery.Action, error)
	GetVerificationByAction(ctx context.Context, actionID string) (verifier.Record, error)
	ListVerificationObservations(ctx context.Context, verificationID string) ([]verifier.ObservationRecord, error)
}

// LabRecoveryTriggerRequest is the strict, typed payload for explicit operator-approved lab remediation.
// No arbitrary shell commands, URLs, or dynamic action strings are accepted.
type LabRecoveryTriggerRequest struct {
	OpeningEventID          string              `json:"opening_event_id"`
	InvestigationID         string              `json:"investigation_id"`
	ExpectedIncidentVersion int                 `json:"expected_incident_version"`
	ExpectedEvidenceDigest  string              `json:"expected_evidence_digest"`
	TargetComponent         string              `json:"target_component"`
	ExpectedToxic           policy.LabToxicSpec `json:"expected_toxic"`
	ApprovedBy              string              `json:"approved_by"`
	ApprovalTTLSeconds      int                 `json:"approval_ttl_seconds"`
	IdempotencyKey          string              `json:"idempotency_key,omitempty"`
}

// LabRecoveryTriggerResponse reports execution status honestly without claiming incident resolution.
type LabRecoveryTriggerResponse struct {
	Action                     recoveryActionDTO `json:"action"`
	RecoveryVerificationStatus string            `json:"recovery_verification_status"`
	Note                       string            `json:"note"`
}

// LabRecoveryService executes one explicit, operator-approved lab recovery request.
type LabRecoveryService interface {
	TriggerLabRecovery(ctx context.Context, incidentID string, req LabRecoveryTriggerRequest) (recovery.Action, error)
}

// recoveryActionDTO strips owner_token and lease_expires_at before returning over HTTP.
type recoveryActionDTO struct {
	SchemaVersion              string                      `json:"schema_version"`
	ActionID                   string                      `json:"action_id"`
	IdempotencyKey             string                      `json:"idempotency_key"`
	IncidentID                 string                      `json:"incident_id"`
	OpeningEventID             string                      `json:"opening_event_id"`
	InvestigationID            string                      `json:"investigation_id"`
	IncidentVersion            int                         `json:"incident_version"`
	PolicyDecisionID           string                      `json:"policy_decision_id"`
	PolicyVersion              string                      `json:"policy_version"`
	PolicyConfigDigest         string                      `json:"policy_config_digest"`
	SnapshotID                 string                      `json:"snapshot_id"`
	EvidenceContentDigest      string                      `json:"evidence_content_digest"`
	ActionType                 string                      `json:"action_type"`
	CandidateOrigin            policy.CandidateOrigin      `json:"candidate_origin"`
	LabExpectedToxicSpec       *policy.LabToxicSpec        `json:"lab_expected_toxic_spec,omitempty"`
	TargetComponent            string                      `json:"target_component"`
	AuthorizationOutcome       string                      `json:"authorization_outcome"`
	ReasonCodes                []string                    `json:"reason_codes"`
	BlastRadius                int                         `json:"blast_radius"`
	ApprovalID                 *string                     `json:"approval_id,omitempty"`
	ApprovedBy                 *string                     `json:"approved_by,omitempty"`
	ApprovedAt                 *time.Time                  `json:"approved_at,omitempty"`
	Status                     recovery.Status             `json:"status"`
	AuthorizedAt               time.Time                   `json:"authorized_at"`
	AuthorizationExpiresAt     time.Time                   `json:"authorization_expires_at"`
	ExecutionStartedAt         *time.Time                  `json:"execution_started_at,omitempty"`
	CompletedAt                *time.Time                  `json:"completed_at,omitempty"`
	FailureReason              *string                     `json:"failure_reason,omitempty"`
	ExecutionOutcome           *recovery.ExecutionOutcome  `json:"execution_outcome,omitempty"`
	ExecutionDetail            json.RawMessage             `json:"execution_detail,omitempty"`
	RecoveryVerificationStatus recovery.VerificationStatus `json:"recovery_verification_status"`
	UpdatedAt                  time.Time                   `json:"updated_at"`
	Version                    int                         `json:"version"`
}

func toRecoveryActionDTO(a recovery.Action) recoveryActionDTO {
	return recoveryActionDTO{
		SchemaVersion:              a.SchemaVersion,
		ActionID:                   a.ActionID,
		IdempotencyKey:             a.IdempotencyKey,
		IncidentID:                 a.IncidentID,
		OpeningEventID:             a.OpeningEventID,
		InvestigationID:            a.InvestigationID,
		IncidentVersion:            a.IncidentVersion,
		PolicyDecisionID:           a.PolicyDecisionID,
		PolicyVersion:              a.PolicyVersion,
		PolicyConfigDigest:         a.PolicyConfigDigest,
		SnapshotID:                 a.SnapshotID,
		EvidenceContentDigest:      a.EvidenceContentDigest,
		ActionType:                 a.ActionType,
		CandidateOrigin:            a.CandidateOrigin,
		LabExpectedToxicSpec:       a.LabExpectedToxicSpec,
		TargetComponent:            a.TargetComponent,
		AuthorizationOutcome:       a.AuthorizationOutcome,
		ReasonCodes:                a.ReasonCodes,
		BlastRadius:                a.BlastRadius,
		ApprovalID:                 a.ApprovalID,
		ApprovedBy:                 a.ApprovedBy,
		ApprovedAt:                 a.ApprovedAt,
		Status:                     a.Status,
		AuthorizedAt:               a.AuthorizedAt,
		AuthorizationExpiresAt:     a.AuthorizationExpiresAt,
		ExecutionStartedAt:         a.ExecutionStartedAt,
		CompletedAt:                a.CompletedAt,
		FailureReason:              a.FailureReason,
		ExecutionOutcome:           a.ExecutionOutcome,
		ExecutionDetail:            a.ExecutionDetail,
		RecoveryVerificationStatus: a.RecoveryVerificationStatus,
		UpdatedAt:                  a.UpdatedAt,
		Version:                    a.Version,
	}
}

func (s *Server) handleListRecoveryActions(w http.ResponseWriter, r *http.Request) {
	if s.recoveryReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "recovery_unavailable", "recovery persistence is disabled")
		return
	}
	incID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id format")
		return
	}
	actions, err := s.recoveryReader.ListRecoveryActionsByIncident(r.Context(), incID)
	if err != nil {
		s.writeRecoveryStorageError(w, r, err)
		return
	}
	dtos := make([]recoveryActionDTO, len(actions))
	for i, a := range actions {
		dtos[i] = toRecoveryActionDTO(a)
	}
	s.writeJSON(w, r, http.StatusOK, map[string]any{"incident_id": incID, "recovery_actions": dtos})
}

func (s *Server) handleGetRecoveryAction(w http.ResponseWriter, r *http.Request) {
	if s.recoveryReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "recovery_unavailable", "recovery persistence is disabled")
		return
	}
	actID := r.PathValue("action_id")
	if !recoveryActionIDPattern.MatchString(actID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid action_id format")
		return
	}
	act, err := s.recoveryReader.GetRecoveryAction(r.Context(), actID)
	if err != nil {
		s.writeRecoveryStorageError(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, toRecoveryActionDTO(act))
}

func (s *Server) handleGetRecoveryVerification(w http.ResponseWriter, r *http.Request) {
	if s.recoveryReader == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "recovery_unavailable", "recovery persistence is disabled")
		return
	}
	actID := r.PathValue("action_id")
	if !recoveryActionIDPattern.MatchString(actID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid action_id format")
		return
	}
	verif, err := s.recoveryReader.GetVerificationByAction(r.Context(), actID)
	if err != nil {
		s.writeRecoveryStorageError(w, r, err)
		return
	}
	obs, err := s.recoveryReader.ListVerificationObservations(r.Context(), verif.VerificationID)
	if err != nil {
		s.writeRecoveryStorageError(w, r, err)
		return
	}
	if obs == nil {
		obs = []verifier.ObservationRecord{}
	}
	s.writeJSON(w, r, http.StatusOK, map[string]any{
		"verification": verif,
		"observations": obs,
	})
}

func (s *Server) handleTriggerLabRecovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		s.writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is supported on this endpoint")
		return
	}
	if s.labRecoverySvc == nil || s.operatorToken == "" {
		s.writeError(w, r, http.StatusServiceUnavailable, "recovery_disabled", "controlled lab recovery is disabled by configuration")
		return
	}
	// Constant-time operator token check; never trust unauthenticated client-supplied approval metadata.
	provided := r.Header.Get(operatorTokenHeader)
	if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), []byte(s.operatorToken)) != 1 {
		s.writeError(w, r, http.StatusForbidden, "operator_auth_required", "valid operator token is required")
		return
	}
	// Extend write deadline beyond default 15s for bounded telemetry + inspect + delete + verify.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
	incID := r.PathValue("incident_id")
	if !incidentIDPathPattern.MatchString(incID) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid incident_id format")
		return
	}

	limited := io.LimitReader(r.Body, maxLabRecoveryBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil || int64(len(raw)) > maxLabRecoveryBytes {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "request body unreadable or exceeds size limit")
		return
	}
	var req LabRecoveryTriggerRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON payload")
		return
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "trailing JSON values not allowed")
		return
	}
	if !openingEventIDPathPattern.MatchString(req.OpeningEventID) ||
		!investigationIDPathPattern.MatchString(req.InvestigationID) ||
		req.ExpectedIncidentVersion < 1 ||
		strings.TrimSpace(req.TargetComponent) == "" ||
		strings.TrimSpace(req.ApprovedBy) == "" ||
		!policy.ValidateLabToxicSpec(req.ExpectedToxic) {
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", "missing or invalid lab recovery request fields")
		return
	}

	act, err := s.labRecoverySvc.TriggerLabRecovery(r.Context(), incID, req)
	if err != nil {
		s.writeRecoveryStorageError(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusAccepted, LabRecoveryTriggerResponse{
		Action:                     toRecoveryActionDTO(act),
		RecoveryVerificationStatus: string(act.RecoveryVerificationStatus),
		Note:                       "Execution completed independently of incident resolution; post-action verification runs over a clean rolling window.",
	})
}

func (s *Server) writeRecoveryStorageError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, postgres.ErrNotFound):
		s.writeError(w, r, http.StatusNotFound, "not_found", "requested recovery record was not found")
	case errors.Is(err, postgres.ErrInvalidInput):
		s.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, postgres.ErrConflict), errors.Is(err, postgres.ErrStaleVersion),
		errors.Is(err, recovery.ErrExecutionConflict), errors.Is(err, recovery.ErrApprovalReplayed):
		s.writeError(w, r, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, recovery.ErrPolicyDenied), errors.Is(err, recovery.ErrApprovalRequired),
		errors.Is(err, recovery.ErrCapabilityUnavailable), errors.Is(err, recovery.ErrAuthorizationExpired):
		s.writeError(w, r, http.StatusForbidden, "policy_denied", err.Error())
	default:
		s.writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", "recovery operation unavailable")
	}
}
