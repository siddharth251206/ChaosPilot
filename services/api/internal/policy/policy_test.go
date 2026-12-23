// Deterministic unit tests for the Phase 9.1 recovery policy engine.
//
// All fixtures below are SYNTHETIC test fixtures explicitly constructed to exercise
// every positive, negative, boundary, and fail-closed policy invariant.
package policy

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
)

func baseTestFixture(t *testing.T) (PolicyConfig, EvaluationInput) {
	t.Helper()
	t0 := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	compAt := t0.Add(-2 * time.Minute)
	lastTel := t0.Add(-5 * time.Second)
	incID := "inc-synth-0001"
	openID := "anom-" + strings.Repeat("a", 64)
	invID := "inv-" + strings.Repeat("b", 32)
	snapID := "evid-" + strings.Repeat("c", 64)
	digest := "sha256:" + strings.Repeat("d", 64)
	citID := "cit-" + strings.Repeat("e", 64)

	cfg := PolicyConfig{
		RecoveryEnabled:          true,
		AllowedActions:           map[string]bool{"restart_service": true, "enable_circuit_breaker": true},
		AllowedTargets:           map[string]bool{"order-service": true, "payment-service": true},
		RequireApprovalActions:   map[string]bool{"restart_service": true},
		RequireApprovalByDefault: false,
		ServiceCooldown:          10 * time.Minute,
		MaxActionsPerWindow:      2,
		RateWindow:               30 * time.Minute,
		MaxBlastRadius:           1,
		MaxInvestigationAge:      10 * time.Minute,
		MaxTelemetryAge:          30 * time.Second,
		MinValidNumericCitations: 1,
	}

	rawProp, err := json.Marshal(map[string]any{
		"schema_version":          "1.0",
		"incident_id":             incID,
		"opening_event_id":        openID,
		"snapshot_id":             snapID,
		"evidence_content_digest": digest,
		"assessment_status":       "supported_hypothesis",
		"root_cause_summary":      "Synthetic test hypothesis.",
		"affected_component":      "order-service->payment-service",
		"dependency_path":         []string{"order-service", "payment-service"},
		"confidence": map[string]any{
			"score":                     0.65,
			"is_calibrated_probability": false,
			"rationale":                 "Uncalibrated heuristic.",
		},
		"evidence_citations": []map[string]any{
			{
				"citation_id":         citID,
				"query_id":            "http_p95_latency",
				"observation_summary": "Elevated p95 latency.",
				"referenced_status":   "valid",
			},
		},
		"alternative_hypotheses": []map[string]any{},
		"uncertainty_notes":      []string{"Synthetic fixture."},
		"recommended_action": map[string]any{
			"action_type":      "enable_circuit_breaker",
			"target_component": "order-service",
			"rationale":        "Protect order-service from downstream latency.",
		},
	})
	if err != nil {
		t.Fatalf("marshal synthetic proposal: %v", err)
	}

	in := EvaluationInput{
		EvaluatedAt:             t0,
		ExpectedIncidentVersion: 4,
		ExpectedEvidenceDigest:  digest,
		Incident: TrustedIncidentState{
			IncidentID: incID, Service: "order-service", Status: incident.StatusOpen, Version: 4, UpdatedAt: t0.Add(-3 * time.Minute),
		},
		Anomaly: TrustedAnomalyState{
			OpeningEventID: openID, RuleID: detection.RuleHighLatencyP95, OpenedAt: t0.Add(-3 * time.Minute), ClearedAt: nil,
		},
		Investigation: TrustedInvestigationState{
			InvestigationID: invID, IncidentID: incID, OpeningEventID: openID,
			Status: investigation.StatusCompleted, SnapshotID: snapID, EvidenceContentDigest: digest, CompletedAt: &compAt,
		},
		Evidence: TrustedEvidenceState{
			CoverageStatus: "complete", ValidNumericCitationCount: 1, VerifiedCitationIDs: map[string]bool{citID: true},
			TelemetryFresh: true, LastTelemetryAt: &lastTel,
		},
		Recovery: TrustedRecoveryState{
			RecentActionsInWindow: 0, ActiveActionsOnService: 0, ActiveActionsGlobal: 0, ProposedTargetBlastRadius: 1,
		},
		ProposalJSON: rawProp,
	}
	return cfg, in
}

func hasReason(dec Decision, code ReasonCode) bool {
	for _, r := range dec.Reasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

func mutateProposal(t *testing.T, raw json.RawMessage, fn func(map[string]any)) json.RawMessage {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDefaultPolicyDeniesByDefault(t *testing.T) {
	_, in := baseTestFixture(t)
	dec := Evaluate(DefaultPolicyConfig(), in)
	if dec.Outcome != OutcomeDeny {
		t.Fatalf("default policy must DENY, got %s (%+v)", dec.Outcome, dec.Reasons)
	}
	if !hasReason(dec, ReasonRecoveryDisabled) || !hasReason(dec, ReasonUnsupportedAction) || !hasReason(dec, ReasonTargetNotAllowlisted) {
		t.Fatalf("expected recovery_disabled, unsupported_action, target_not_allowlisted, got %+v", dec.Reasons)
	}
	if dec.IsExecutionAuthorization {
		t.Fatal("standalone policy decision must never grant execution authorization")
	}
}

func TestEvaluatePolicyTable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		mutate      func(t *testing.T, cfg *PolicyConfig, in *EvaluationInput)
		wantOutcome Outcome
		wantCode    ReasonCode
	}{
		{
			name:        "allow executable allowlisted action",
			mutate:      func(_ *testing.T, _ *PolicyConfig, _ *EvaluationInput) {},
			wantOutcome: OutcomeAllow,
			wantCode:    ReasonPolicyChecksPassed,
		},
		{
			name: "require approval when absent",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "restart_service"
				})
			},
			wantOutcome: OutcomeRequireApproval,
			wantCode:    ReasonOperatorApprovalRequired,
		},
		{
			name: "allow when exact scope-bound approval present",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "restart_service"
				})
				in.Approval = OperatorApproval{
					ApprovalID: "appr-001", Approved: true, ApprovedBy: "operator-alice",
					ApprovedAt: in.EvaluatedAt.Add(-10 * time.Second), ExpiresAt: in.EvaluatedAt.Add(5 * time.Minute),
					ApprovedActionType: "restart_service", ApprovedTarget: "order-service",
					ApprovedInvestigationID: in.Investigation.InvestigationID, ApprovedIncidentVersion: in.Incident.Version,
				}
			},
			wantOutcome: OutcomeAllow,
			wantCode:    ReasonPolicyChecksPassed,
		},
		{
			name: "require approval when approval is expired",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "restart_service"
				})
				in.Approval = OperatorApproval{
					ApprovalID: "appr-expired", Approved: true, ApprovedBy: "operator-alice",
					ApprovedAt: in.EvaluatedAt.Add(-10 * time.Minute), ExpiresAt: in.EvaluatedAt,
					ApprovedActionType: "restart_service", ApprovedTarget: "order-service",
					ApprovedInvestigationID: in.Investigation.InvestigationID, ApprovedIncidentVersion: in.Incident.Version,
				}
			},
			wantOutcome: OutcomeRequireApproval,
			wantCode:    ReasonOperatorApprovalRequired,
		},
		{
			name: "require approval when approval timestamp is in the future",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "restart_service"
				})
				in.Approval = OperatorApproval{
					ApprovalID: "appr-future", Approved: true, ApprovedBy: "operator-alice",
					ApprovedAt: in.EvaluatedAt.Add(1 * time.Second), ExpiresAt: in.EvaluatedAt.Add(5 * time.Minute),
					ApprovedActionType: "restart_service", ApprovedTarget: "order-service",
					ApprovedInvestigationID: in.Investigation.InvestigationID, ApprovedIncidentVersion: in.Incident.Version,
				}
			},
			wantOutcome: OutcomeRequireApproval,
			wantCode:    ReasonOperatorApprovalRequired,
		},
		{
			name: "require approval when approval bound to stale incident version",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "restart_service"
				})
				in.Approval = OperatorApproval{
					ApprovalID: "appr-stale", Approved: true, ApprovedBy: "operator-alice",
					ApprovedAt: in.EvaluatedAt.Add(-10 * time.Second), ExpiresAt: in.EvaluatedAt.Add(5 * time.Minute),
					ApprovedActionType: "restart_service", ApprovedTarget: "order-service",
					ApprovedInvestigationID: in.Investigation.InvestigationID, ApprovedIncidentVersion: in.Incident.Version - 1,
				}
			},
			wantOutcome: OutcomeRequireApproval,
			wantCode:    ReasonOperatorApprovalRequired,
		},
		{
			name: "deny diagnostic investigate_dependency never promoted to executable",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "investigate_dependency"
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonDiagnosticActionNotExec,
		},
		{
			name: "deny diagnostic observe_and_verify",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "observe_and_verify"
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonDiagnosticActionNotExec,
		},
		{
			name: "deny unknown action",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "drop_table"
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonUnsupportedAction,
		},
		{
			name: "deny target not allowlisted",
			mutate: func(t *testing.T, cfg *PolicyConfig, in *EvaluationInput) {
				delete(cfg.AllowedTargets, "payment-service")
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["target_component"] = "payment-service"
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonTargetNotAllowlisted,
		},
		{
			name: "deny investigation UNCERTAIN",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Investigation.Status = investigation.StatusUncertain
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonInvestigationNotCompleted,
		},
		{
			name: "deny historical cleared anomaly (cannot authorize live recovery)",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				clr := in.EvaluatedAt.Add(-1 * time.Minute)
				in.Anomaly.ClearedAt = &clr
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonAnomalyAlreadyCleared,
		},
		{
			name: "deny stale incident version",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Incident.Version = 5
				in.ExpectedIncidentVersion = 4
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonStaleIncidentState,
		},
		{
			name: "deny RESOLVED incident",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Incident.Status = incident.StatusResolved
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonStaleIncidentState,
		},
		{
			name: "deny stale investigation past max age",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				old := in.EvaluatedAt.Add(-10*time.Minute - time.Nanosecond)
				in.Investigation.CompletedAt = &old
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonStaleInvestigation,
		},
		{
			name: "allow investigation at exact max age boundary",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				edge := in.EvaluatedAt.Add(-10 * time.Minute)
				in.Investigation.CompletedAt = &edge
			},
			wantOutcome: OutcomeAllow,
			wantCode:    ReasonPolicyChecksPassed,
		},
		{
			name: "deny digest mismatch",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ExpectedEvidenceDigest = "sha256:" + strings.Repeat("0", 64)
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonMissingOrInvalidEvidence,
		},
		{
			name: "deny high LLM confidence with zero trusted numeric citations",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Evidence.ValidNumericCitationCount = 0
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["confidence"].(map[string]any)["score"] = 0.99
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonInsufficientTrustedEvidence,
		},
		{
			name: "deny calibrated probability true claim in malformed proposal",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["confidence"].(map[string]any)["is_calibrated_probability"] = true
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonMalformedProposal,
		},
		{
			name: "deny unsafe shell text in rationale",
			mutate: func(t *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["rationale"] = "run docker exec order-service reboot"
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonMalformedProposal,
		},
		{
			name: "deny trailing JSON in proposal",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.ProposalJSON = append(in.ProposalJSON, []byte(`{"extra":1}`)...)
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonMalformedProposal,
		},
		{
			name: "deny cooldown active just below boundary",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				last := in.EvaluatedAt.Add(-10*time.Minute + time.Second)
				in.Recovery.LastActionAt = &last
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonCooldownExceeded,
		},
		{
			name: "allow cooldown exactly at boundary",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				last := in.EvaluatedAt.Add(-10 * time.Minute)
				in.Recovery.LastActionAt = &last
			},
			wantOutcome: OutcomeAllow,
			wantCode:    ReasonPolicyChecksPassed,
		},
		{
			name: "deny rate limit reached",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Recovery.RecentActionsInWindow = 2
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonRateLimitExceeded,
		},
		{
			name: "deny blast radius exceeded by global active + proposed",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Recovery.ActiveActionsGlobal = 1
				in.Recovery.ProposedTargetBlastRadius = 1
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonBlastRadiusExceeded,
		},
		{
			name: "deny conflicting active action on service",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Recovery.ActiveActionsOnService = 1
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonConflictingActiveAction,
		},
		{
			name: "deny restored active anomaly without fresh telemetry",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Evidence.TelemetryFresh = false
				in.Evidence.LastTelemetryAt = nil
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonStaleTelemetry,
		},
		{
			name: "deny stale telemetry observation past max age",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				old := in.EvaluatedAt.Add(-30*time.Second - time.Nanosecond)
				in.Evidence.LastTelemetryAt = &old
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonStaleTelemetry,
		},
		{
			name: "deny future telemetry observation timestamp",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				fut := in.EvaluatedAt.Add(1 * time.Second)
				in.Evidence.LastTelemetryAt = &fut
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonStaleTelemetry,
		},
		{
			name: "deny unknown coverage status fails closed",
			mutate: func(_ *testing.T, _ *PolicyConfig, in *EvaluationInput) {
				in.Evidence.CoverageStatus = "degraded_unknown"
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonMissingOrInvalidEvidence,
		},
		{
			name: "deny negative max actions per window fails closed",
			mutate: func(_ *testing.T, cfg *PolicyConfig, _ *EvaluationInput) {
				cfg.MaxActionsPerWindow = -1
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonRateLimitExceeded,
		},
		{
			name: "deny AI proposal attempting remove_managed_latency_toxic directly",
			mutate: func(t *testing.T, cfg *PolicyConfig, in *EvaluationInput) {
				cfg.AllowedActions[ActionRemoveManagedLatencyToxic] = true
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = ActionRemoveManagedLatencyToxic
				})
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonUnsupportedAction,
		},
		{
			name: "lab candidate with investigate_dependency proposal requires mandatory approval even when default false",
			mutate: func(t *testing.T, cfg *PolicyConfig, in *EvaluationInput) {
				cfg.AllowedActions[ActionRemoveManagedLatencyToxic] = true
				cfg.AllowedTargets["payment-service"] = true
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "investigate_dependency"
				})
				in.LabCandidate = &LabActionCandidate{
					Origin:          OriginLabOperatorCandidate,
					ActionType:      ActionRemoveManagedLatencyToxic,
					TargetComponent: "payment-service",
					ExpectedToxic: LabToxicSpec{
						Name: "chaospilot-latency", Type: "latency", Stream: "downstream",
						LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
					},
					ObservedFaultMatches: true,
					ObservedAt:           in.EvaluatedAt.Add(-3 * time.Second),
				}
			},
			wantOutcome: OutcomeRequireApproval,
			wantCode:    ReasonOperatorApprovalRequired,
		},
		{
			name: "lab candidate allowed only with matching observed fault and bound approval",
			mutate: func(t *testing.T, cfg *PolicyConfig, in *EvaluationInput) {
				cfg.AllowedActions[ActionRemoveManagedLatencyToxic] = true
				cfg.AllowedTargets["payment-service"] = true
				in.ProposalJSON = mutateProposal(t, in.ProposalJSON, func(m map[string]any) {
					m["recommended_action"].(map[string]any)["action_type"] = "investigate_dependency"
				})
				in.LabCandidate = &LabActionCandidate{
					Origin:          OriginLabOperatorCandidate,
					ActionType:      ActionRemoveManagedLatencyToxic,
					TargetComponent: "payment-service",
					ExpectedToxic: LabToxicSpec{
						Name: "chaospilot-latency", Type: "latency", Stream: "downstream",
						LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
					},
					ObservedFaultMatches: true,
					ObservedAt:           in.EvaluatedAt.Add(-3 * time.Second),
				}
				in.Approval = OperatorApproval{
					ApprovalID: "appr-lab-001", Approved: true, ApprovedBy: "operator-alice",
					ApprovedAt: in.EvaluatedAt.Add(-10 * time.Second), ExpiresAt: in.EvaluatedAt.Add(5 * time.Minute),
					ApprovedActionType: ActionRemoveManagedLatencyToxic, ApprovedTarget: "payment-service",
					ApprovedInvestigationID: in.Investigation.InvestigationID, ApprovedIncidentVersion: in.Incident.Version,
				}
			},
			wantOutcome: OutcomeAllow,
			wantCode:    ReasonPolicyChecksPassed,
		},
		{
			name: "lab candidate denied when observed fault does not match",
			mutate: func(t *testing.T, cfg *PolicyConfig, in *EvaluationInput) {
				cfg.AllowedActions[ActionRemoveManagedLatencyToxic] = true
				cfg.AllowedTargets["payment-service"] = true
				in.LabCandidate = &LabActionCandidate{
					Origin:          OriginLabOperatorCandidate,
					ActionType:      ActionRemoveManagedLatencyToxic,
					TargetComponent: "payment-service",
					ExpectedToxic: LabToxicSpec{
						Name: "chaospilot-latency", Type: "latency", Stream: "downstream",
						LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
					},
					ObservedFaultMatches: false,
					ObservedAt:           in.EvaluatedAt.Add(-3 * time.Second),
				}
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonLabFaultStateMismatch,
		},
		{
			name: "lab candidate denied when toxic name is not chaospilot-managed",
			mutate: func(t *testing.T, cfg *PolicyConfig, in *EvaluationInput) {
				cfg.AllowedActions[ActionRemoveManagedLatencyToxic] = true
				cfg.AllowedTargets["payment-service"] = true
				in.LabCandidate = &LabActionCandidate{
					Origin:          OriginLabOperatorCandidate,
					ActionType:      ActionRemoveManagedLatencyToxic,
					TargetComponent: "payment-service",
					ExpectedToxic: LabToxicSpec{
						Name: "operator-custom-latency", Type: "latency", Stream: "downstream",
						LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
					},
					ObservedFaultMatches: true,
					ObservedAt:           in.EvaluatedAt.Add(-3 * time.Second),
				}
			},
			wantOutcome: OutcomeDeny,
			wantCode:    ReasonInvalidLabCandidate,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, in := baseTestFixture(t)
			tc.mutate(t, &cfg, &in)

			dec := Evaluate(cfg, in)
			if dec.Outcome != tc.wantOutcome {
				t.Fatalf("outcome=%s, want %s (reasons=%+v)", dec.Outcome, tc.wantOutcome, dec.Reasons)
			}
			if !hasReason(dec, tc.wantCode) {
				t.Fatalf("missing expected reason %q in %+v", tc.wantCode, dec.Reasons)
			}
			if dec.IsExecutionAuthorization {
				t.Fatal("IsExecutionAuthorization must always be false")
			}
			// Determinism check: identical inputs yield identical decision_id.
			dec2 := Evaluate(cfg, in)
			if dec.DecisionID != dec2.DecisionID {
				t.Fatalf("non-deterministic decision_id: %s vs %s", dec.DecisionID, dec2.DecisionID)
			}
		})
	}
}
