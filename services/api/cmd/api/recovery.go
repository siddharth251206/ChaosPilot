package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/actuator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/config"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/executor"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/server"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type labRecoveryAdapter struct {
	cfg       config.Config
	repo      *postgres.Repository
	collector *telemetry.Collector
	labAct    *actuator.ToxiproxyLabActuator
	exec      *executor.Executor
}

func (a *labRecoveryAdapter) TriggerLabRecovery(ctx context.Context, incidentID string, req server.LabRecoveryTriggerRequest) (recovery.Action, error) {
	if a.labAct == nil || !a.labAct.Supports(policy.ActionRemoveManagedLatencyToxic, req.TargetComponent) {
		return recovery.Action{}, fmt.Errorf("%w: action=%s target=%s", recovery.ErrCapabilityUnavailable, policy.ActionRemoveManagedLatencyToxic, req.TargetComponent)
	}

	// 1. Load trusted incident & current-episode investigation (never reuse unrelated history).
	inc, err := a.repo.GetIncident(ctx, incidentID)
	if err != nil {
		return recovery.Action{}, err
	}
	inv, err := a.repo.GetInvestigation(ctx, req.InvestigationID)
	if err != nil {
		return recovery.Action{}, err
	}
	if inv.IncidentID != incidentID || inv.OpeningEventID != req.OpeningEventID || inv.Status != investigation.StatusCompleted {
		return recovery.Action{}, fmt.Errorf("%w: investigation must be COMPLETED for this incident and opening event", postgres.ErrInvalidInput)
	}

	// 2. Collect fresh live telemetry for the affected service (never fabricate TelemetryFresh=true).
	evalNow := time.Now().UTC()
	snap, err := a.collector.Collect(ctx)
	if err != nil {
		return recovery.Action{}, fmt.Errorf("collect fresh telemetry: %w", err)
	}
	telFresh, lastTelAt := checkFreshTelemetry(snap, inc.Service, a.cfg.TelemetryMaxSampleAge)

	// 3. Independently inspect Toxiproxy read-only state before authorization or approval creation.
	proxySnap, err := a.labAct.InspectManagedLatencyToxic(ctx, req.TargetComponent)
	if err != nil {
		return recovery.Action{}, fmt.Errorf("inspect Toxiproxy state: %w", err)
	}
	faultMatches := proxySnap.Enabled && proxySnap.ManagedToxic != nil &&
		proxySnap.ManagedToxic.Name == req.ExpectedToxic.Name &&
		proxySnap.ManagedToxic.Type == req.ExpectedToxic.Type &&
		proxySnap.ManagedToxic.Stream == req.ExpectedToxic.Stream &&
		proxySnap.ManagedToxic.LatencyMS == req.ExpectedToxic.LatencyMS &&
		proxySnap.ManagedToxic.JitterMS == req.ExpectedToxic.JitterMS &&
		math.Abs(proxySnap.ManagedToxic.Toxicity-req.ExpectedToxic.Toxicity) <= 1e-9

	// 4. Legitimately advance OPEN -> INVESTIGATING when a real COMPLETED investigation exists.
	expectedIncVer := req.ExpectedIncidentVersion
	if inc.Status == incident.StatusOpen && inc.Version == req.ExpectedIncidentVersion {
		updated, _, trErr := a.repo.TransitionIncident(ctx, inc.IncidentID, inc.Version, incident.StatusInvestigating, evalNow, "investigation_completed_for_recovery")
		if trErr != nil {
			return recovery.Action{}, trErr
		}
		expectedIncVer = updated.Version
	}

	// 5. Extract verified citation IDs from persisted AI proposal only for trusted reference count.
	verifiedCits := extractCitationIDs(inv.ProposalPayload)

	// 6. Create scope-bound, expiring, single-use operator approval (authenticated via operator token).
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return recovery.Action{}, fmt.Errorf("generate approval id: %w", err)
	}
	apprID := "appr-" + hex.EncodeToString(buf[:])
	apprTTL := time.Duration(req.ApprovalTTLSeconds) * time.Second
	if apprTTL <= 0 || apprTTL > 10*time.Minute {
		apprTTL = 2 * time.Minute
	}
	appr := recovery.Approval{
		ApprovalID:      apprID,
		IncidentID:      inc.IncidentID,
		IncidentVersion: expectedIncVer,
		OpeningEventID:  req.OpeningEventID,
		InvestigationID: inv.InvestigationID,
		ActionType:      policy.ActionRemoveManagedLatencyToxic,
		TargetComponent: req.TargetComponent,
		ApprovedBy:      req.ApprovedBy,
		ApprovedAt:      evalNow,
		ExpiresAt:       evalNow.Add(apprTTL),
	}
	if err := a.repo.CreateRecoveryApproval(ctx, appr); err != nil {
		return recovery.Action{}, err
	}

	// 7. Authorize transactionally (INVESTIGATING -> RECOVERY_PENDING) with explicit lab provenance.
	allowedTargets := make(map[string]bool)
	for _, p := range a.cfg.AllowedProxiesList() {
		allowedTargets[p] = true
	}
	pCfg := policy.PolicyConfig{
		RecoveryEnabled:          a.cfg.RecoveryEnabled,
		AllowedActions:           map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
		AllowedTargets:           allowedTargets,
		RequireApprovalActions:   map[string]bool{policy.ActionRemoveManagedLatencyToxic: true},
		RequireApprovalByDefault: true,
		ServiceCooldown:          10 * time.Minute,
		MaxActionsPerWindow:      1,
		RateWindow:               30 * time.Minute,
		MaxBlastRadius:           1,
		MaxInvestigationAge:      10 * time.Minute,
		MaxTelemetryAge:          30 * time.Second,
		MinValidNumericCitations: 1,
	}
	authRes, err := a.repo.AuthorizeRecovery(ctx, recovery.AuthorizationRequest{
		IdempotencyKey:          req.IdempotencyKey,
		IncidentID:              inc.IncidentID,
		OpeningEventID:          req.OpeningEventID,
		InvestigationID:         inv.InvestigationID,
		ExpectedIncidentVersion: expectedIncVer,
		ExpectedEvidenceDigest:  req.ExpectedEvidenceDigest,
		ActionType:              policy.ActionRemoveManagedLatencyToxic,
		TargetComponent:         req.TargetComponent,
		BlastRadius:             1,
		ApprovalID:              apprID,
		AuthorizationTTL:        2 * time.Minute,
		PolicyConfig:            pCfg,
		Evidence: policy.TrustedEvidenceState{
			CoverageStatus:            "complete",
			ValidNumericCitationCount: len(verifiedCits),
			VerifiedCitationIDs:       verifiedCits,
			TelemetryFresh:            telFresh,
			LastTelemetryAt:           lastTelAt,
		},
		LabCandidate: &policy.LabActionCandidate{
			Origin:               policy.OriginLabOperatorCandidate,
			ActionType:           policy.ActionRemoveManagedLatencyToxic,
			TargetComponent:      req.TargetComponent,
			ExpectedToxic:        req.ExpectedToxic,
			ObservedFaultMatches: faultMatches,
			ObservedAt:           proxySnap.ObservedAt,
		},
		Capabilities:         a.labAct,
		AdvanceIncidentState: true,
	})
	if err != nil {
		return recovery.Action{}, err
	}
	if authRes.Action == nil {
		return recovery.Action{}, fmt.Errorf("%w: no authorized action returned", recovery.ErrPolicyDenied)
	}

	// 8. Execute strictly outside any DB transaction (RECOVERY_PENDING -> RECOVERING -> VERIFYING).
	return a.exec.ExecuteAuthorized(ctx, authRes.Action.ActionID, authRes.Action.Version)
}

func checkFreshTelemetry(snap telemetry.Snapshot, service string, maxAge time.Duration) (bool, *time.Time) {
	if snap.Status != telemetry.SnapshotComplete {
		return false, nil
	}
	svc, ok := snap.Services[service]
	if !ok ||
		!svc.Availability.IsValid() || svc.Availability.Value == nil || math.IsNaN(*svc.Availability.Value) || math.IsInf(*svc.Availability.Value, 0) ||
		!svc.RequestCountEst.IsValid() || svc.RequestCountEst.Value == nil || math.IsNaN(*svc.RequestCountEst.Value) || math.IsInf(*svc.RequestCountEst.Value, 0) ||
		!svc.P95Latency.IsValid() || svc.P95Latency.Value == nil || math.IsNaN(*svc.P95Latency.Value) || math.IsInf(*svc.P95Latency.Value, 0) ||
		!svc.ErrorRatio5xx.IsValid() || svc.ErrorRatio5xx.Value == nil || math.IsNaN(*svc.ErrorRatio5xx.Value) || math.IsInf(*svc.ErrorRatio5xx.Value, 0) {
		return false, nil
	}
	if !svc.SourceTimestamps.Availability.IsValid() || svc.SourceTimestamps.Availability.Value == nil ||
		!svc.SourceTimestamps.HTTPRequests.IsValid() || svc.SourceTimestamps.HTTPRequests.Value == nil ||
		!svc.SourceTimestamps.HTTPLatency.IsValid() || svc.SourceTimestamps.HTTPLatency.Value == nil {
		return false, nil
	}
	aTS := *svc.SourceTimestamps.Availability.Value
	rTS := *svc.SourceTimestamps.HTTPRequests.Value
	lTS := *svc.SourceTimestamps.HTTPLatency.Value
	if math.IsNaN(aTS) || math.IsInf(aTS, 0) || aTS <= 0 ||
		math.IsNaN(rTS) || math.IsInf(rTS, 0) || rTS <= 0 ||
		math.IsNaN(lTS) || math.IsInf(lTS, 0) || lTS <= 0 {
		return false, nil
	}
	oldestSec := math.Min(aTS, math.Min(rTS, lTS))
	newestSec := math.Max(aTS, math.Max(rTS, lTS))
	oldestTime := time.Unix(0, int64(oldestSec*1e9)).UTC()
	newestTime := time.Unix(0, int64(newestSec*1e9)).UTC()
	if maxAge <= 0 {
		maxAge = 15 * time.Second
	}
	evalUTC := snap.EvaluationTime.UTC()
	if evalUTC.Sub(oldestTime) > maxAge || newestTime.After(evalUTC.Add(1*time.Second)) {
		return false, &oldestTime
	}
	return true, &oldestTime
}

func extractCitationIDs(raw json.RawMessage) map[string]bool {
	out := map[string]bool{}
	var p struct {
		EvidenceCitations []struct {
			CitationID string `json:"citation_id"`
		} `json:"evidence_citations"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return out
	}
	for _, c := range p.EvidenceCitations {
		if c.CitationID != "" {
			out[c.CitationID] = true
		}
	}
	return out
}
