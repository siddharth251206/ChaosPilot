// Package recovery defines ChaosPilot's durable recovery authorization domain,
// lifecycle state machine, and fail-closed runtime CapabilityRegistry contract.
//
// Architectural boundary (ADR-034):
//   - No Docker socket, shell execution, HTTP client, or infrastructure actuator exists here.
//   - NoopCapabilityRegistry is the safe default and reports ZERO executable capabilities.
//   - Authorization persistence and atomic guard reservations live in storage/postgres.
package recovery

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
)

const (
	SchemaVersionV1 = "1.0"

	DefaultAuthorizationTTL = 2 * time.Minute
	DefaultExecutionLease   = 30 * time.Second
)

// ExecutionOutcome records the actuator's bounded result independently of incident recovery verification.
type ExecutionOutcome string

const (
	OutcomeConfirmedRemoved ExecutionOutcome = "confirmed_removed"
	OutcomeAlreadyAbsent    ExecutionOutcome = "already_absent"
	OutcomeExecFailed       ExecutionOutcome = "failed"
	OutcomeExecUncertain    ExecutionOutcome = "uncertain"
	OutcomeRejectedPrecheck ExecutionOutcome = "rejected_precheck"
)

// VerificationStatus records whether post-action telemetry recovery verification has occurred.
// Phase 9.3 NEVER sets VerificationRecovered; that belongs to Phase 9.4.
type VerificationStatus string

const (
	VerificationNotApplicable VerificationStatus = "NOT_APPLICABLE"
	VerificationPending       VerificationStatus = "PENDING_VERIFICATION"
	VerificationRecovered     VerificationStatus = "VERIFIED_RECOVERED"
	VerificationFailed        VerificationStatus = "VERIFICATION_FAILED"
)

// Status represents the durable lifecycle state of a recovery action.
type Status string

const (
	StatusAuthorized Status = "AUTHORIZED"
	StatusExecuting  Status = "EXECUTING"
	StatusCompleted  Status = "COMPLETED"
	StatusFailed     Status = "FAILED"
	StatusUncertain  Status = "UNCERTAIN"
	StatusCancelled  Status = "CANCELLED"
	StatusExpired    Status = "EXPIRED"
)

// Domain sentinel errors returned by transactional authorization workflows.
var (
	ErrCapabilityUnavailable = errors.New("recovery capability is not available at runtime")
	ErrAuthorizationExpired  = errors.New("recovery authorization has expired")
	ErrApprovalReplayed      = errors.New("operator approval has already been consumed")
	ErrPolicyDenied          = errors.New("recovery policy denied action")
	ErrApprovalRequired      = errors.New("recovery action requires scope-bound operator approval")
	ErrLeaseExpired          = errors.New("recovery execution lease has expired")
	ErrExecutionConflict     = errors.New("recovery action is already claimed or not authorized")
	ErrInvalidActionState    = errors.New("invalid recovery action lifecycle state")
)

// CapabilityRegistry reports which typed recovery actions are genuinely implemented
// and available at runtime. Contract presence (e.g., restart_service in JSON Schema)
// NEVER implies runtime availability.
type CapabilityRegistry interface {
	Supports(actionType, targetComponent string) bool
}

// NoopCapabilityRegistry is the default fail-closed registry: zero runtime capabilities enabled.
type NoopCapabilityRegistry struct{}

// Supports always returns false (fail closed).
func (NoopCapabilityRegistry) Supports(_, _ string) bool {
	return false
}

// IsValidStatus reports whether s is a known recovery action lifecycle state.
func IsValidStatus(s Status) bool {
	switch s {
	case StatusAuthorized, StatusExecuting, StatusCompleted,
		StatusFailed, StatusUncertain, StatusCancelled, StatusExpired:
		return true
	default:
		return false
	}
}

// IsActiveStatus reports whether s holds single-flight and blast-radius capacity.
func IsActiveStatus(s Status) bool {
	return s == StatusAuthorized || s == StatusExecuting
}

// CanTransition enforces legal forward-only recovery action lifecycle transitions.
func CanTransition(from, to Status) bool {
	switch from {
	case StatusAuthorized:
		return to == StatusExecuting || to == StatusCancelled || to == StatusExpired
	case StatusExecuting:
		return to == StatusCompleted || to == StatusFailed || to == StatusUncertain
	case StatusCompleted, StatusFailed, StatusUncertain, StatusCancelled, StatusExpired:
		return false
	default:
		return false
	}
}

// NewActionID returns a cryptographically random recovery action identifier (`ract-<32 hex>`).
func NewActionID() (string, error) {
	return randomPrefixedID("ract-", 16)
}

// NewOwnerToken returns a cryptographically random execution ownership token (`own-<32 hex>`).
func NewOwnerToken() (string, error) {
	return randomPrefixedID("own-", 16)
}

func randomPrefixedID(prefix string, nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate %s id: %w", prefix, err)
	}
	return prefix + hex.EncodeToString(buf), nil
}

// PolicyDecisionRecord matches an append-only row in recovery_policy_decisions.
type PolicyDecisionRecord struct {
	DecisionID               string                 `json:"decision_id"`
	SchemaVersion            string                 `json:"schema_version"`
	PolicyVersion            string                 `json:"policy_version"`
	PolicyConfigDigest       string                 `json:"policy_config_digest"`
	IncidentID               string                 `json:"incident_id"`
	OpeningEventID           string                 `json:"opening_event_id"`
	InvestigationID          string                 `json:"investigation_id"`
	IncidentVersion          int                    `json:"incident_version"`
	SnapshotID               string                 `json:"snapshot_id"`
	EvidenceContentDigest    string                 `json:"evidence_content_digest"`
	ActionType               string                 `json:"action_type"`
	ActionCategory           policy.ActionCategory  `json:"action_category"`
	CandidateOrigin          policy.CandidateOrigin `json:"candidate_origin"`
	LabExpectedToxicSpec     *policy.LabToxicSpec   `json:"lab_expected_toxic_spec,omitempty"`
	TargetComponent          string                 `json:"target_component"`
	Outcome                  policy.Outcome         `json:"outcome"`
	Reasons                  []policy.Reason        `json:"reasons"`
	ApprovalID               *string                `json:"approval_id,omitempty"`
	ApprovalPresent          bool                   `json:"approval_present"`
	CapabilityAvailable      bool                   `json:"capability_available"`
	IsExecutionAuthorization bool                   `json:"is_execution_authorization"`
	EvaluatedAt              time.Time              `json:"evaluated_at"`
	RecordedAt               time.Time              `json:"recorded_at"`
}

// Approval matches a scope-bound, expiring, single-use row in recovery_approvals.
type Approval struct {
	ApprovalID         string     `json:"approval_id"`
	IncidentID         string     `json:"incident_id"`
	IncidentVersion    int        `json:"incident_version"`
	OpeningEventID     string     `json:"opening_event_id"`
	InvestigationID    string     `json:"investigation_id"`
	ActionType         string     `json:"action_type"`
	TargetComponent    string     `json:"target_component"`
	ApprovedBy         string     `json:"approved_by"`
	ApprovedAt         time.Time  `json:"approved_at"`
	ExpiresAt          time.Time  `json:"expires_at"`
	ConsumedByActionID *string    `json:"consumed_by_action_id,omitempty"`
	ConsumedAt         *time.Time `json:"consumed_at,omitempty"`
}

// Action matches contracts/recovery-action.v1.schema.json and a row in recovery_actions.
type Action struct {
	SchemaVersion              string                 `json:"schema_version"`
	ActionID                   string                 `json:"action_id"`
	IdempotencyKey             string                 `json:"idempotency_key"`
	IncidentID                 string                 `json:"incident_id"`
	OpeningEventID             string                 `json:"opening_event_id"`
	InvestigationID            string                 `json:"investigation_id"`
	IncidentVersion            int                    `json:"incident_version"`
	PolicyDecisionID           string                 `json:"policy_decision_id"`
	PolicyVersion              string                 `json:"policy_version"`
	PolicyConfigDigest         string                 `json:"policy_config_digest"`
	SnapshotID                 string                 `json:"snapshot_id"`
	EvidenceContentDigest      string                 `json:"evidence_content_digest"`
	ActionType                 string                 `json:"action_type"`
	CandidateOrigin            policy.CandidateOrigin `json:"candidate_origin"`
	LabExpectedToxicSpec       *policy.LabToxicSpec   `json:"lab_expected_toxic_spec,omitempty"`
	TargetComponent            string                 `json:"target_component"`
	AuthorizationOutcome       string                 `json:"authorization_outcome"`
	ReasonCodes                []string               `json:"reason_codes"`
	BlastRadius                int                    `json:"blast_radius"`
	ApprovalID                 *string                `json:"approval_id,omitempty"`
	ApprovedBy                 *string                `json:"approved_by,omitempty"`
	ApprovedAt                 *time.Time             `json:"approved_at,omitempty"`
	Status                     Status                 `json:"status"`
	OwnerToken                 *string                `json:"owner_token,omitempty"`
	LeaseExpiresAt             *time.Time             `json:"lease_expires_at,omitempty"`
	AuthorizedAt               time.Time              `json:"authorized_at"`
	AuthorizationExpiresAt     time.Time              `json:"authorization_expires_at"`
	ExecutionStartedAt         *time.Time             `json:"execution_started_at,omitempty"`
	CompletedAt                *time.Time             `json:"completed_at,omitempty"`
	FailureReason              *string                `json:"failure_reason,omitempty"`
	ExecutionOutcome           *ExecutionOutcome      `json:"execution_outcome,omitempty"`
	ExecutionDetail            json.RawMessage        `json:"execution_detail,omitempty"`
	RecoveryVerificationStatus VerificationStatus     `json:"recovery_verification_status"`
	UpdatedAt                  time.Time              `json:"updated_at"`
	Version                    int                    `json:"version"`
}

// AuthorizationRequest carries the inputs for atomic transactional recovery authorization.
// Trusted DB state (incident, anomaly, investigation, cooldowns, rate counts, blast radius,
// approval consumption, and clock_timestamp()) is ALWAYS loaded inside the transaction.
type AuthorizationRequest struct {
	IdempotencyKey          string
	IncidentID              string
	OpeningEventID          string
	InvestigationID         string
	ExpectedIncidentVersion int
	ExpectedEvidenceDigest  string
	ActionType              string
	TargetComponent         string
	BlastRadius             int
	ApprovalID              string
	AuthorizationTTL        time.Duration
	PolicyConfig            policy.PolicyConfig
	Evidence                policy.TrustedEvidenceState
	ProposalJSON            json.RawMessage
	// LabCandidate, when non-nil, requests authorization of an explicit operator-origin
	// lab remediation action without modifying or spoofing the AI proposal_payload.
	LabCandidate *policy.LabActionCandidate
	// Capabilities defaults to NoopCapabilityRegistry (fail closed) when nil.
	Capabilities CapabilityRegistry
	// AdvanceIncidentState, when true, transitions an INVESTIGATING incident to RECOVERY_PENDING
	// atomically upon authorization. Defaults to false for isolated authorization tests.
	AdvanceIncidentState bool
}

// AuthorizationResult reports the persisted outcome of AuthorizeRecovery.
type AuthorizationResult struct {
	Action   *Action
	Decision PolicyDecisionRecord
	Replayed bool
}
