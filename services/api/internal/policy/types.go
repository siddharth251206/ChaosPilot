// Package policy implements ChaosPilot's pure, deterministic, fail-closed recovery policy evaluator.
//
// Architectural boundary:
//   - Zero I/O, zero database access, zero Docker/shell/actuator code.
//   - AI outputs (ProposalJSON, confidence.score, root_cause_summary) are untrusted inputs.
//   - Standalone Evaluate() decisions NEVER constitute atomic execution authorization
//     (Decision.IsExecutionAuthorization is always false).
package policy

import (
	"encoding/json"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
)

const (
	SchemaVersionV1 = "1.0"
	PolicyVersionV1 = "policy-v1.0"

	TrustedInputsNote = "Policy decisions rely solely on trusted Go control-plane state (incident, anomaly, investigation status, verified evidence coverage/citations, cooldowns, blast radius, and bound operator approvals). AI-generated prose and confidence.score are untrusted and never authorize execution."
)

// Outcome is the closed deterministic policy decision verdict.
type Outcome string

const (
	OutcomeAllow           Outcome = "ALLOW"
	OutcomeDeny            Outcome = "DENY"
	OutcomeRequireApproval Outcome = "REQUIRE_APPROVAL"
)

// ActionCategory distinguishes non-executable diagnostic advice from executable recovery actions.
type ActionCategory string

const (
	CategoryDiagnosticOnly     ActionCategory = "diagnostic_only"
	CategoryExecutableRecovery ActionCategory = "executable_recovery"
	CategoryLabRemediation     ActionCategory = "lab_remediation"
	CategoryUnknown            ActionCategory = "unknown"
)

// CandidateOrigin explicitly distinguishes untrusted AI proposals from operator-supplied lab candidates.
type CandidateOrigin string

const (
	OriginAIProposal           CandidateOrigin = "ai_proposal"
	OriginLabOperatorCandidate CandidateOrigin = "lab_operator_candidate"

	ActionRemoveManagedLatencyToxic = "remove_managed_latency_toxic"
)

// ReasonCode is a stable machine-readable explanation emitted by policy evaluation.
type ReasonCode string

const (
	ReasonRecoveryDisabled            ReasonCode = "recovery_disabled"
	ReasonUnsupportedAction           ReasonCode = "unsupported_action"
	ReasonDiagnosticActionNotExec     ReasonCode = "diagnostic_action_not_executable"
	ReasonTargetNotAllowlisted        ReasonCode = "target_not_allowlisted"
	ReasonInvestigationNotCompleted   ReasonCode = "investigation_not_completed"
	ReasonMalformedProposal           ReasonCode = "malformed_proposal"
	ReasonMissingOrInvalidEvidence    ReasonCode = "missing_or_invalid_evidence"
	ReasonStaleInvestigation          ReasonCode = "stale_investigation"
	ReasonStaleTelemetry              ReasonCode = "stale_telemetry"
	ReasonStaleIncidentState          ReasonCode = "stale_incident_state"
	ReasonAnomalyAlreadyCleared       ReasonCode = "anomaly_already_cleared"
	ReasonInsufficientTrustedEvidence ReasonCode = "insufficient_trusted_evidence"
	ReasonCooldownExceeded            ReasonCode = "cooldown_exceeded"
	ReasonRateLimitExceeded           ReasonCode = "rate_limit_exceeded"
	ReasonBlastRadiusExceeded         ReasonCode = "blast_radius_exceeded"
	ReasonConflictingActiveAction     ReasonCode = "conflicting_active_action"
	ReasonOperatorApprovalRequired    ReasonCode = "operator_approval_required"
	ReasonApprovalAlreadyConsumed     ReasonCode = "approval_already_consumed"
	ReasonCapabilityUnavailable       ReasonCode = "capability_unavailable"
	ReasonInvalidLabCandidate         ReasonCode = "invalid_lab_candidate"
	ReasonLabFaultStateMismatch       ReasonCode = "lab_fault_state_mismatch"
	ReasonPolicyChecksPassed          ReasonCode = "policy_checks_passed"
)

// Reason pairs a machine-readable code with a bounded, sanitized human explanation.
type Reason struct {
	Code   ReasonCode `json:"code"`
	Detail string     `json:"detail"`
}

// EvaluatedAction records the normalized action and classification inspected by the policy engine.
type EvaluatedAction struct {
	ActionType      string         `json:"action_type"`
	ActionCategory  ActionCategory `json:"action_category"`
	TargetComponent string         `json:"target_component"`
}

// Decision matches contracts/recovery-policy-decision.v1.schema.json.
type Decision struct {
	SchemaVersion            string          `json:"schema_version"`
	PolicyVersion            string          `json:"policy_version"`
	DecisionID               string          `json:"decision_id"`
	Outcome                  Outcome         `json:"outcome"`
	IncidentID               string          `json:"incident_id"`
	OpeningEventID           string          `json:"opening_event_id"`
	InvestigationID          string          `json:"investigation_id"`
	SnapshotID               string          `json:"snapshot_id"`
	EvidenceContentDigest    string          `json:"evidence_content_digest"`
	EvaluatedAction          EvaluatedAction `json:"evaluated_action"`
	CandidateOrigin          CandidateOrigin `json:"candidate_origin,omitempty"`
	Reasons                  []Reason        `json:"reasons"`
	EvaluatedAt              time.Time       `json:"evaluated_at"`
	ApprovalPresent          bool            `json:"approval_present"`
	IsExecutionAuthorization bool            `json:"is_execution_authorization"`
	TrustedInputsNote        string          `json:"trusted_inputs_note"`
}

// PolicyConfig holds explicit trusted policy settings. Defaults fail closed (recovery disabled, empty allowlists).
type PolicyConfig struct {
	RecoveryEnabled          bool
	AllowedActions           map[string]bool
	AllowedTargets           map[string]bool
	RequireApprovalActions   map[string]bool
	RequireApprovalByDefault bool
	ServiceCooldown          time.Duration
	MaxActionsPerWindow      int
	RateWindow               time.Duration
	MaxBlastRadius           int
	MaxInvestigationAge      time.Duration
	MaxTelemetryAge          time.Duration
	MinValidNumericCitations int
}

// DefaultPolicyConfig returns the safest fail-closed configuration (recovery disabled, no allowed actions/targets).
func DefaultPolicyConfig() PolicyConfig {
	return PolicyConfig{
		RecoveryEnabled:          false,
		AllowedActions:           map[string]bool{},
		AllowedTargets:           map[string]bool{},
		RequireApprovalActions:   map[string]bool{},
		RequireApprovalByDefault: true,
		ServiceCooldown:          10 * time.Minute,
		MaxActionsPerWindow:      1,
		RateWindow:               30 * time.Minute,
		MaxBlastRadius:           1,
		MaxInvestigationAge:      10 * time.Minute,
		MaxTelemetryAge:          30 * time.Second,
		MinValidNumericCitations: 1,
	}
}

// TrustedIncidentState comes exclusively from PostgreSQL incidents (never AI prose).
type TrustedIncidentState struct {
	IncidentID string
	Service    string
	Status     incident.Status
	Version    int
	UpdatedAt  time.Time
}

// TrustedAnomalyState comes exclusively from PostgreSQL incident_anomalies (never AI prose).
type TrustedAnomalyState struct {
	OpeningEventID string
	RuleID         detection.RuleID
	OpenedAt       time.Time
	ClearedAt      *time.Time
}

// TrustedInvestigationState comes exclusively from PostgreSQL incident_investigations.
type TrustedInvestigationState struct {
	InvestigationID       string
	IncidentID            string
	OpeningEventID        string
	Status                investigation.Status
	SnapshotID            string
	EvidenceContentDigest string
	CompletedAt           *time.Time
}

// TrustedEvidenceState comes from Go-verified frozen diagnostic evidence (not LLM self-report)
// plus fresh live telemetry confirmation for the currently active anomaly.
// An active persisted anomaly restored after restart without fresh supporting observations
// MUST set TelemetryFresh=false (or omit LastTelemetryAt) so policy fails closed.
type TrustedEvidenceState struct {
	CoverageStatus            string
	ValidNumericCitationCount int
	VerifiedCitationIDs       map[string]bool
	TelemetryFresh            bool
	LastTelemetryAt           *time.Time
}

// TrustedRecoveryState comes exclusively from future PostgreSQL recovery_actions state.
type TrustedRecoveryState struct {
	LastActionAt              *time.Time
	RecentActionsInWindow     int
	ActiveActionsOnService    int
	ActiveActionsGlobal       int
	ProposedTargetBlastRadius int
}

// OperatorApproval represents a trusted, scope-bound, expiring human approval record.
type OperatorApproval struct {
	ApprovalID              string
	Approved                bool
	ApprovedBy              string
	ApprovedAt              time.Time
	ExpiresAt               time.Time
	ApprovedActionType      string
	ApprovedTarget          string
	ApprovedInvestigationID string
	ApprovedIncidentVersion int
}

// LabToxicSpec describes an exact expected ChaosPilot-managed Toxiproxy latency toxic.
type LabToxicSpec struct {
	Name      string  `json:"name"`
	Type      string  `json:"type"`
	Stream    string  `json:"stream"`
	LatencyMS int     `json:"latency_ms"`
	JitterMS  int     `json:"jitter_ms"`
	Toxicity  float64 `json:"toxicity"`
}

// LabActionCandidate carries an explicit, trusted-origin lab remediation candidate.
// It is strictly separate from ProposalJSON so AI diagnostic recommendations (e.g.,
// investigate_dependency) are NEVER rewritten or silently promoted into mutations.
type LabActionCandidate struct {
	Origin               CandidateOrigin
	ActionType           string
	TargetComponent      string
	ExpectedToxic        LabToxicSpec
	ObservedFaultMatches bool
	ObservedAt           time.Time
}

// EvaluationInput combines trusted Go control-plane state with the untrusted AI proposal payload
// and an optional explicit lab remediation candidate.
type EvaluationInput struct {
	EvaluatedAt             time.Time
	ExpectedIncidentVersion int
	ExpectedEvidenceDigest  string
	Incident                TrustedIncidentState
	Anomaly                 TrustedAnomalyState
	Investigation           TrustedInvestigationState
	Evidence                TrustedEvidenceState
	Recovery                TrustedRecoveryState
	Approval                OperatorApproval
	// ProposalJSON is strictly untrusted AI output validated before evaluation.
	ProposalJSON json.RawMessage
	// LabCandidate, when non-nil, evaluates a typed lab remediation candidate under mandatory approval.
	LabCandidate *LabActionCandidate
}
