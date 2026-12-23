package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
)

var (
	unsafeActionTextPattern = regexp.MustCompile(`(?i)(https?://|sudo\s|rm\s+-rf|curl\s|docker\s+exec|sh\s+-c|bash\s+-c)`)
	digestPattern           = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

	diagnosticOnlyActions = map[string]bool{
		"no_action_escalate":     true,
		"observe_and_verify":     true,
		"investigate_dependency": true,
	}
	knownExecutableActions = map[string]bool{
		"restart_service":        true,
		"enable_circuit_breaker": true,
	}
	knownLabActions = map[string]bool{
		ActionRemoveManagedLatencyToxic: true,
	}
	managedToxicNamePattern = regexp.MustCompile(`^chaospilot-[a-zA-Z0-9._-]+$`)
)

type untrustedProposal struct {
	SchemaVersion         string              `json:"schema_version"`
	IncidentID            string              `json:"incident_id"`
	OpeningEventID        string              `json:"opening_event_id"`
	SnapshotID            string              `json:"snapshot_id"`
	EvidenceContentDigest string              `json:"evidence_content_digest"`
	AssessmentStatus      string              `json:"assessment_status"`
	RootCauseSummary      string              `json:"root_cause_summary"`
	AffectedComponent     string              `json:"affected_component"`
	DependencyPath        []string            `json:"dependency_path"`
	Confidence            untrustedConfidence `json:"confidence"`
	EvidenceCitations     []untrustedCitation `json:"evidence_citations"`
	AlternativeHypotheses []any               `json:"alternative_hypotheses"`
	UncertaintyNotes      []string            `json:"uncertainty_notes"`
	RecommendedAction     untrustedAction     `json:"recommended_action"`
}

type untrustedConfidence struct {
	Score                   *float64 `json:"score"`
	IsCalibratedProbability *bool    `json:"is_calibrated_probability"`
	Rationale               string   `json:"rationale"`
}

type untrustedCitation struct {
	CitationID          string   `json:"citation_id"`
	QueryID             string   `json:"query_id"`
	ObservationSummary  string   `json:"observation_summary"`
	ReferencedStatus    string   `json:"referenced_status"`
	ReferencedValue     *float64 `json:"referenced_value"`
	ReferencedTimestamp string   `json:"referenced_timestamp"`
}

type untrustedAction struct {
	ActionType      string `json:"action_type"`
	TargetComponent string `json:"target_component"`
	Rationale       string `json:"rationale"`
}

// ClassifyAction distinguishes diagnostic recommendations, executable recovery actions,
// and explicit lab remediation actions.
func ClassifyAction(actionType string) ActionCategory {
	if diagnosticOnlyActions[actionType] {
		return CategoryDiagnosticOnly
	}
	if knownExecutableActions[actionType] {
		return CategoryExecutableRecovery
	}
	if knownLabActions[actionType] {
		return CategoryLabRemediation
	}
	return CategoryUnknown
}

// ValidateLabToxicSpec validates a typed ChaosPilot-managed Toxiproxy latency toxic specification.
func ValidateLabToxicSpec(spec LabToxicSpec) bool {
	if !managedToxicNamePattern.MatchString(spec.Name) {
		return false
	}
	if spec.Type != "latency" || spec.Stream != "downstream" {
		return false
	}
	if spec.LatencyMS < 1 || spec.LatencyMS > 30000 {
		return false
	}
	if spec.JitterMS < 0 || spec.JitterMS > 10000 {
		return false
	}
	if math.IsNaN(spec.Toxicity) || math.IsInf(spec.Toxicity, 0) || spec.Toxicity <= 0 || spec.Toxicity > 1 {
		return false
	}
	return true
}

// Evaluate computes a pure, deterministic, fail-closed recovery policy decision.
// Collects ALL applicable deny reasons deterministically. Never executes recovery actions,
// and always sets IsExecutionAuthorization=false.
func Evaluate(cfg PolicyConfig, in EvaluationInput) Decision {
	evalAt := in.EvaluatedAt.UTC()
	var denyReasons []Reason
	addDeny := func(code ReasonCode, detail string) {
		denyReasons = append(denyReasons, Reason{Code: code, Detail: detail})
	}

	evalAction := EvaluatedAction{
		ActionType:      "",
		ActionCategory:  CategoryUnknown,
		TargetComponent: "",
	}
	origin := OriginAIProposal
	if in.LabCandidate != nil {
		origin = OriginLabOperatorCandidate
	}

	// 1. Recovery enabled gate (disabled by default).
	if !cfg.RecoveryEnabled {
		addDeny(ReasonRecoveryDisabled, "recovery execution policy is disabled by configuration")
	}

	// 2. Parse and strictly validate untrusted AI proposal payload (always verified against scope).
	prop, propOK := parseUntrustedProposal(in.ProposalJSON)
	if !propOK {
		addDeny(ReasonMalformedProposal, "proposal payload failed strict JSON or structural safety validation")
	}

	// 3. Action selection & allowlist checks strictly separated by candidate origin.
	if in.LabCandidate != nil {
		lc := in.LabCandidate
		evalAction.ActionType = strings.TrimSpace(lc.ActionType)
		evalAction.TargetComponent = strings.TrimSpace(lc.TargetComponent)
		evalAction.ActionCategory = ClassifyAction(evalAction.ActionType)

		if lc.Origin != OriginLabOperatorCandidate ||
			evalAction.ActionCategory != CategoryLabRemediation ||
			!ValidateLabToxicSpec(lc.ExpectedToxic) {
			addDeny(ReasonInvalidLabCandidate, "lab remediation candidate has invalid origin, action type, or toxic specification")
		} else if !cfg.AllowedActions[evalAction.ActionType] {
			addDeny(ReasonUnsupportedAction, fmt.Sprintf("lab action %q is not allowlisted by policy", evalAction.ActionType))
		}
		if evalAction.TargetComponent == "" || evalAction.TargetComponent == "none" || !cfg.AllowedTargets[evalAction.TargetComponent] {
			addDeny(ReasonTargetNotAllowlisted, fmt.Sprintf("lab target %q is not allowlisted by policy", evalAction.TargetComponent))
		}
		// Require independently observed matching fault state that is fresh relative to evalAt.
		if !lc.ObservedFaultMatches || lc.ObservedAt.IsZero() || evalAt.IsZero() || cfg.MaxTelemetryAge <= 0 {
			addDeny(ReasonLabFaultStateMismatch, "independently observed managed fault state is missing or does not match expected toxic")
		} else {
			obsUTC := lc.ObservedAt.UTC()
			if obsUTC.After(evalAt) || evalAt.Sub(obsUTC) > cfg.MaxTelemetryAge {
				addDeny(ReasonLabFaultStateMismatch, "observed lab fault state timestamp is stale or in the future")
			}
		}
	} else if propOK {
		evalAction.ActionType = strings.TrimSpace(prop.RecommendedAction.ActionType)
		evalAction.TargetComponent = strings.TrimSpace(prop.RecommendedAction.TargetComponent)
		evalAction.ActionCategory = ClassifyAction(evalAction.ActionType)

		switch evalAction.ActionCategory {
		case CategoryDiagnosticOnly:
			addDeny(ReasonDiagnosticActionNotExec, fmt.Sprintf("diagnostic recommendation %q is not an executable recovery action", evalAction.ActionType))
		case CategoryLabRemediation:
			// AI proposals can NEVER directly trigger lab remediation mutations.
			addDeny(ReasonUnsupportedAction, fmt.Sprintf("AI proposal cannot directly invoke lab remediation action %q", evalAction.ActionType))
		case CategoryUnknown:
			addDeny(ReasonUnsupportedAction, fmt.Sprintf("action %q is not a recognized executable recovery action", evalAction.ActionType))
		case CategoryExecutableRecovery:
			if !cfg.AllowedActions[evalAction.ActionType] {
				addDeny(ReasonUnsupportedAction, fmt.Sprintf("executable action %q is not allowlisted by policy", evalAction.ActionType))
			}
		}

		// 4. Target allowlist check.
		if evalAction.TargetComponent == "" || evalAction.TargetComponent == "none" || !cfg.AllowedTargets[evalAction.TargetComponent] {
			addDeny(ReasonTargetNotAllowlisted, fmt.Sprintf("target %q is not allowlisted by policy", evalAction.TargetComponent))
		}
	}

	// 5. Investigation completion & identity check (trusted DB state).
	if in.Investigation.Status != investigation.StatusCompleted {
		addDeny(ReasonInvestigationNotCompleted, fmt.Sprintf("investigation status is %q (must be COMPLETED)", in.Investigation.Status))
	}
	if in.Investigation.IncidentID == "" || in.Investigation.IncidentID != in.Incident.IncidentID ||
		in.Investigation.OpeningEventID == "" || in.Investigation.OpeningEventID != in.Anomaly.OpeningEventID {
		addDeny(ReasonMissingOrInvalidEvidence, "investigation identity does not match trusted incident or anomaly episode")
	}

	// 6. Anomaly lifecycle check: historical cleared episodes must NEVER authorize live recovery.
	if in.Anomaly.ClearedAt != nil {
		addDeny(ReasonAnomalyAlreadyCleared, fmt.Sprintf("anomaly episode already cleared at %s", in.Anomaly.ClearedAt.UTC().Format(time.RFC3339Nano)))
	}

	// 7. Incident lifecycle & optimistic version check (trusted DB state).
	switch in.Incident.Status {
	case incident.StatusResolved, incident.StatusEscalated, incident.StatusVerifying, incident.StatusRecovering:
		addDeny(ReasonStaleIncidentState, fmt.Sprintf("incident status %q is not eligible for new recovery action", in.Incident.Status))
	case incident.StatusOpen, incident.StatusInvestigating, incident.StatusRecoveryPending:
		// Eligible statuses.
	default:
		addDeny(ReasonStaleIncidentState, fmt.Sprintf("unknown or invalid incident status %q", in.Incident.Status))
	}
	if in.Incident.Version < 1 || (in.ExpectedIncidentVersion > 0 && in.Incident.Version != in.ExpectedIncidentVersion) {
		addDeny(ReasonStaleIncidentState, fmt.Sprintf("incident version %d does not match expected version %d", in.Incident.Version, in.ExpectedIncidentVersion))
	}

	// 8. Trusted evidence integrity & freshness check.
	// Whitelist accepted coverage statuses so unknown values fail closed.
	if (in.Evidence.CoverageStatus != "complete" && in.Evidence.CoverageStatus != "partial") ||
		in.Investigation.SnapshotID == "" || !digestPattern.MatchString(in.Investigation.EvidenceContentDigest) {
		addDeny(ReasonMissingOrInvalidEvidence, "trusted diagnostic evidence metadata is missing, unavailable, or invalid")
	}
	if in.ExpectedEvidenceDigest != "" && in.Investigation.EvidenceContentDigest != in.ExpectedEvidenceDigest {
		addDeny(ReasonMissingOrInvalidEvidence, "investigation evidence digest does not match expected digest")
	}
	if propOK {
		if prop.IncidentID != in.Incident.IncidentID ||
			prop.OpeningEventID != in.Anomaly.OpeningEventID ||
			prop.SnapshotID != in.Investigation.SnapshotID ||
			prop.EvidenceContentDigest != in.Investigation.EvidenceContentDigest {
			addDeny(ReasonMissingOrInvalidEvidence, "proposal scope or evidence digest does not match trusted investigation record")
		}
	}

	// 8b. Fresh live telemetry requirement: restored active anomalies without fresh supporting
	// observations MUST NOT authorize recovery.
	if !in.Evidence.TelemetryFresh || in.Evidence.LastTelemetryAt == nil || in.Evidence.LastTelemetryAt.IsZero() {
		addDeny(ReasonStaleTelemetry, "fresh supporting telemetry observation is missing for active anomaly")
	} else if evalAt.IsZero() || cfg.MaxTelemetryAge <= 0 {
		addDeny(ReasonStaleTelemetry, "evaluation clock or max telemetry age is invalid")
	} else {
		lastTelUTC := in.Evidence.LastTelemetryAt.UTC()
		if lastTelUTC.After(evalAt) {
			addDeny(ReasonStaleTelemetry, "last telemetry timestamp is in the future relative to evaluation clock")
		} else if evalAt.Sub(lastTelUTC) > cfg.MaxTelemetryAge {
			addDeny(ReasonStaleTelemetry, fmt.Sprintf("telemetry age (%s) exceeds max allowed (%s)", evalAt.Sub(lastTelUTC), cfg.MaxTelemetryAge))
		}
	}

	// 9. Investigation staleness check (trusted clock vs completion timestamp).
	if in.Investigation.CompletedAt == nil || in.Investigation.CompletedAt.IsZero() {
		addDeny(ReasonStaleInvestigation, "investigation completion timestamp is missing")
	} else if evalAt.IsZero() || cfg.MaxInvestigationAge <= 0 {
		addDeny(ReasonStaleInvestigation, "evaluation clock or max investigation age is invalid")
	} else {
		compUTC := in.Investigation.CompletedAt.UTC()
		if compUTC.After(evalAt) {
			addDeny(ReasonStaleInvestigation, "investigation completion timestamp is in the future relative to evaluation clock")
		} else if evalAt.Sub(compUTC) > cfg.MaxInvestigationAge {
			addDeny(ReasonStaleInvestigation, fmt.Sprintf("investigation age (%s) exceeds max allowed (%s)", evalAt.Sub(compUTC), cfg.MaxInvestigationAge))
		}
	}

	// 10. Trusted evidence sufficiency (LLM confidence.score is NEVER sufficient authorization!).
	minCitations := cfg.MinValidNumericCitations
	if minCitations < 1 {
		minCitations = 1
	}
	if propOK {
		if prop.AssessmentStatus != "supported_hypothesis" {
			addDeny(ReasonInsufficientTrustedEvidence, fmt.Sprintf("proposal assessment_status is %q (must be supported_hypothesis)", prop.AssessmentStatus))
		}
		if len(prop.EvidenceCitations) == 0 {
			addDeny(ReasonInsufficientTrustedEvidence, "proposal contains zero evidence citations")
		} else {
			for _, cit := range prop.EvidenceCitations {
				if !in.Evidence.VerifiedCitationIDs[cit.CitationID] {
					addDeny(ReasonInsufficientTrustedEvidence, fmt.Sprintf("proposal cites unverified citation %s", cit.CitationID))
					break
				}
			}
		}
	}
	if in.Evidence.ValidNumericCitationCount < minCitations {
		addDeny(ReasonInsufficientTrustedEvidence, fmt.Sprintf("trusted valid numeric citations (%d) below minimum (%d)", in.Evidence.ValidNumericCitationCount, minCitations))
	}

	// 11. Active/conflicting recovery action check.
	if in.Recovery.ActiveActionsOnService > 0 {
		addDeny(ReasonConflictingActiveAction, fmt.Sprintf("%d recovery action(s) already active on service %q", in.Recovery.ActiveActionsOnService, in.Incident.Service))
	}

	// 12. Service cooldown & rate-limit checks (trusted DB state).
	if in.Recovery.LastActionAt != nil && !in.Recovery.LastActionAt.IsZero() && cfg.ServiceCooldown > 0 && !evalAt.IsZero() {
		elapsed := evalAt.Sub(in.Recovery.LastActionAt.UTC())
		if elapsed < cfg.ServiceCooldown {
			addDeny(ReasonCooldownExceeded, fmt.Sprintf("service cooldown active (%s elapsed < %s required)", elapsed, cfg.ServiceCooldown))
		}
	}
	if cfg.MaxActionsPerWindow < 0 || in.Recovery.RecentActionsInWindow >= cfg.MaxActionsPerWindow {
		addDeny(ReasonRateLimitExceeded, fmt.Sprintf("recent actions (%d) reached window limit (%d)", in.Recovery.RecentActionsInWindow, cfg.MaxActionsPerWindow))
	}

	// 13. Blast-radius guard (must have explicit positive bound).
	if cfg.MaxBlastRadius < 1 || in.Recovery.ProposedTargetBlastRadius < 1 ||
		in.Recovery.ProposedTargetBlastRadius > cfg.MaxBlastRadius ||
		in.Recovery.ActiveActionsGlobal+in.Recovery.ProposedTargetBlastRadius > cfg.MaxBlastRadius {
		addDeny(ReasonBlastRadiusExceeded, fmt.Sprintf("blast radius (active=%d + proposed=%d) exceeds limit (%d)",
			in.Recovery.ActiveActionsGlobal, in.Recovery.ProposedTargetBlastRadius, cfg.MaxBlastRadius))
	}

	// Check bound, non-expired operator approval against exact scope.
	approvalValid := isValidBoundApproval(in.Approval, evalAction, in.Investigation.InvestigationID, in.Incident.Version, evalAt)
	// Lab remediation actions ALWAYS require explicit scope-bound operator approval.
	requireApproval := cfg.RequireApprovalByDefault ||
		cfg.RequireApprovalActions[evalAction.ActionType] ||
		origin == OriginLabOperatorCandidate

	var outcome Outcome
	var reasons []Reason
	if len(denyReasons) > 0 {
		outcome = OutcomeDeny
		reasons = denyReasons
	} else if requireApproval && !approvalValid {
		outcome = OutcomeRequireApproval
		reasons = []Reason{{
			Code:   ReasonOperatorApprovalRequired,
			Detail: fmt.Sprintf("action %q on target %q requires explicit scope-bound, non-expired operator approval", evalAction.ActionType, evalAction.TargetComponent),
		}}
	} else {
		outcome = OutcomeAllow
		reasons = []Reason{{
			Code:   ReasonPolicyChecksPassed,
			Detail: "all deterministic policy checks passed; separate transactional execution authorization is still required",
		}}
	}

	decID := computeDecisionID(cfg, in, origin, evalAction, outcome, approvalValid, reasons, evalAt)
	return Decision{
		SchemaVersion:            SchemaVersionV1,
		PolicyVersion:            PolicyVersionV1,
		DecisionID:               decID,
		Outcome:                  outcome,
		IncidentID:               in.Incident.IncidentID,
		OpeningEventID:           in.Anomaly.OpeningEventID,
		InvestigationID:          in.Investigation.InvestigationID,
		SnapshotID:               in.Investigation.SnapshotID,
		EvidenceContentDigest:    in.Investigation.EvidenceContentDigest,
		EvaluatedAction:          evalAction,
		CandidateOrigin:          origin,
		Reasons:                  reasons,
		EvaluatedAt:              evalAt,
		ApprovalPresent:          approvalValid,
		IsExecutionAuthorization: false,
		TrustedInputsNote:        TrustedInputsNote,
	}
}

func isValidBoundApproval(app OperatorApproval, act EvaluatedAction, invID string, incVersion int, evalAt time.Time) bool {
	if !app.Approved || strings.TrimSpace(app.ApprovedBy) == "" ||
		app.ApprovedAt.IsZero() || app.ExpiresAt.IsZero() || evalAt.IsZero() {
		return false
	}
	approvedUTC := app.ApprovedAt.UTC()
	expiresUTC := app.ExpiresAt.UTC()
	if approvedUTC.After(evalAt) || !expiresUTC.After(approvedUTC) || !evalAt.Before(expiresUTC) {
		return false
	}
	return app.ApprovedActionType == act.ActionType &&
		app.ApprovedTarget == act.TargetComponent &&
		app.ApprovedInvestigationID == invID &&
		app.ApprovedIncidentVersion == incVersion
}

func parseUntrustedProposal(raw json.RawMessage) (untrustedProposal, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return untrustedProposal{}, false
	}
	var p untrustedProposal
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return untrustedProposal{}, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return untrustedProposal{}, false
	}
	if p.SchemaVersion != SchemaVersionV1 ||
		strings.TrimSpace(p.IncidentID) == "" ||
		strings.TrimSpace(p.OpeningEventID) == "" ||
		strings.TrimSpace(p.SnapshotID) == "" ||
		!digestPattern.MatchString(p.EvidenceContentDigest) ||
		strings.TrimSpace(p.RecommendedAction.ActionType) == "" ||
		strings.TrimSpace(p.RecommendedAction.TargetComponent) == "" ||
		strings.TrimSpace(p.RecommendedAction.Rationale) == "" {
		return untrustedProposal{}, false
	}
	if p.Confidence.Score == nil || math.IsNaN(*p.Confidence.Score) || math.IsInf(*p.Confidence.Score, 0) ||
		*p.Confidence.Score < 0 || *p.Confidence.Score > 1 ||
		p.Confidence.IsCalibratedProbability == nil || *p.Confidence.IsCalibratedProbability {
		return untrustedProposal{}, false
	}
	if unsafeActionTextPattern.MatchString(p.RecommendedAction.Rationale) {
		return untrustedProposal{}, false
	}
	return p, true
}

func computeDecisionID(cfg PolicyConfig, in EvaluationInput, origin CandidateOrigin, act EvaluatedAction, outcome Outcome, approvalValid bool, reasons []Reason, evalAt time.Time) string {
	reasonCodes := make([]string, len(reasons))
	for i, r := range reasons {
		reasonCodes[i] = string(r.Code)
	}
	fields := []string{
		SchemaVersionV1,
		PolicyVersionV1,
		fmt.Sprintf("%t", cfg.RecoveryEnabled),
		string(origin),
		in.Incident.IncidentID,
		fmt.Sprintf("%d", in.Incident.Version),
		in.Anomaly.OpeningEventID,
		in.Investigation.InvestigationID,
		in.Investigation.SnapshotID,
		in.Investigation.EvidenceContentDigest,
		fmt.Sprintf("%t", in.Evidence.TelemetryFresh),
		act.ActionType,
		act.TargetComponent,
		string(outcome),
		fmt.Sprintf("%t", approvalValid),
		strings.Join(reasonCodes, "|"),
		evalAt.UTC().Format(time.RFC3339Nano),
	}
	var b strings.Builder
	for _, f := range fields {
		fmt.Fprintf(&b, "%d:%s,", len(f), f)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "pdec-" + hex.EncodeToString(sum[:])
}
