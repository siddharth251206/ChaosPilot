package investigator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

// Store defines the PostgreSQL investigation repository boundary consumed by the orchestrator.
type Store interface {
	CreateInvestigation(ctx context.Context, req postgres.CreateInvestigationRequest) (investigation.Record, bool, error)
	ClaimInvestigation(ctx context.Context, req postgres.ClaimInvestigationRequest) (investigation.Record, error)
	FinalizeInvestigation(ctx context.Context, req postgres.FinalizeInvestigationRequest) (investigation.Record, error)
	GetInvestigation(ctx context.Context, investigationID string) (investigation.Record, error)
	ListInvestigations(ctx context.Context, filter postgres.ListInvestigationsFilter) (postgres.ListInvestigationsPage, error)
	ReconcileExpiredLeases(ctx context.Context, now time.Time, limit int) ([]investigation.Record, error)
}

// RemoteClient defines the narrow HTTP client boundary to the Python investigator service.
type RemoteClient interface {
	Prepare(ctx context.Context, incidentID, openingEventID string) (investigatorclient.PrepareResponse, error)
	ExecuteFrozen(ctx context.Context, payload investigatorclient.FrozenExecutionRequest) (investigatorclient.ExecuteFrozenResponse, error)
}

// Config configures the durable Go-to-Python two-stage investigation orchestrator.
type Config struct {
	PromptVersion   string
	ProviderName    string
	ConfiguredModel string
	PrepareTimeout  time.Duration
	Timeout         time.Duration
	LeaseDuration   time.Duration
	ExecutionConfig investigation.ExecutionConfig
	Logger          *slog.Logger
	Now             func() time.Time
}

// TriggerRequest represents a validated manual request to run or replay an episode investigation.
type TriggerRequest struct {
	IncidentID           string
	OpeningEventID       string
	AuthorizeNewRevision bool
	AuthorizationReason  string
}

// TriggerOutcome carries the persisted record and replay flag returned to HTTP handlers.
type TriggerOutcome struct {
	Record   investigation.Record
	Replayed bool
}

// Orchestrator executes the strict 7-step frozen-context protocol:
// prepare -> freeze -> verify raw UTF-8 SHA-256 -> reserve/claim in PG ->
// execute-frozen outside DB tx -> validate untrusted result -> finalize with owner+version+lease fence.
type Orchestrator struct {
	store  Store
	client RemoteClient
	cfg    Config
}

// New constructs a validated Orchestrator. LeaseDuration must strictly exceed Timeout.
func New(store Store, client RemoteClient, cfg Config) (*Orchestrator, error) {
	if store == nil {
		return nil, fmt.Errorf("investigation orchestrator store must not be nil")
	}
	if client == nil {
		return nil, fmt.Errorf("investigation orchestrator client must not be nil")
	}
	if strings.TrimSpace(cfg.PromptVersion) == "" || strings.TrimSpace(cfg.ProviderName) == "" || strings.TrimSpace(cfg.ConfiguredModel) == "" {
		return nil, fmt.Errorf("prompt_version, provider_name, and configured_model are required")
	}
	if cfg.Timeout <= 0 || cfg.LeaseDuration <= cfg.Timeout {
		return nil, fmt.Errorf("lease_duration (%s) must be strictly greater than timeout (%s)", cfg.LeaseDuration, cfg.Timeout)
	}
	if cfg.PrepareTimeout <= 0 {
		cfg.PrepareTimeout = cfg.Timeout
	}
	if _, err := investigation.ComputeExecutionConfigDigest(cfg.ExecutionConfig); err != nil {
		return nil, fmt.Errorf("invalid execution config: %w", err)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Orchestrator{store: store, client: client, cfg: cfg}, nil
}

// Trigger executes or replays a manual durable investigation for one anomaly episode.
func (o *Orchestrator) Trigger(ctx context.Context, req TriggerRequest) (TriggerOutcome, error) {
	// Step 1: Prepare historical evidence (read-only, zero model calls).
	prepCtx, cancelPrep := context.WithTimeout(ctx, o.cfg.PrepareTimeout)
	defer cancelPrep()
	prep, err := o.client.Prepare(prepCtx, req.IncidentID, req.OpeningEventID)
	if err != nil {
		return TriggerOutcome{}, err
	}
	prepCompletedAt := o.cfg.Now().UTC()

	// Step 2 & 3: Parse snapshot_id and verify SHA-256 directly over exact raw UTF-8 canonical bytes.
	var scopeProbe struct {
		SnapshotID string `json:"snapshot_id"`
	}
	if err := json.Unmarshal([]byte(prep.FrozenContextJSON), &scopeProbe); err != nil || scopeProbe.SnapshotID == "" {
		return TriggerOutcome{}, fmt.Errorf("%w: prepared frozen context missing snapshot_id", investigation.ErrInvalid)
	}
	hdr, err := investigation.ParseAndVerifyFrozenContext(
		[]byte(prep.FrozenContextJSON),
		prep.EvidenceContentDigest,
		req.IncidentID,
		req.OpeningEventID,
		scopeProbe.SnapshotID,
	)
	if err != nil {
		return TriggerOutcome{}, err
	}

	// Step 4: Reserve durable record in PostgreSQL (handles completed replay & authorization checks).
	rec, replayed, err := o.store.CreateInvestigation(ctx, postgres.CreateInvestigationRequest{
		IncidentID:             hdr.IncidentID,
		OpeningEventID:         hdr.OpeningEventID,
		SnapshotID:             hdr.SnapshotID,
		EvidenceContentDigest:  prep.EvidenceContentDigest,
		FrozenContextDigest:    prep.EvidenceContentDigest,
		PreparationCompletedAt: prepCompletedAt,
		PromptVersion:          o.cfg.PromptVersion,
		ProviderName:           o.cfg.ProviderName,
		ConfiguredModel:        o.cfg.ConfiguredModel,
		ExecutionConfig:        o.cfg.ExecutionConfig,
		RequestedAt:            prepCompletedAt,
		AuthorizeNewRevision:   req.AuthorizeNewRevision,
		AuthorizationReason:    req.AuthorizationReason,
	})
	if err != nil {
		return TriggerOutcome{}, err
	}
	if replayed {
		// Exact completed logical scope already exists: return stored record with ZERO paid model calls.
		return TriggerOutcome{Record: rec, Replayed: true}, nil
	}

	claimed, err := o.store.ClaimInvestigation(ctx, postgres.ClaimInvestigationRequest{
		InvestigationID: rec.InvestigationID,
		ExpectedVersion: rec.Version,
		StartedAt:       o.cfg.Now().UTC(),
		LeaseDuration:   o.cfg.LeaseDuration,
	})
	if err != nil {
		return TriggerOutcome{}, err
	}

	// Step 5: Dispatch exact frozen UTF-8 canonical bytes OUTSIDE any PostgreSQL transaction.
	execCtx, cancelExec := context.WithTimeout(ctx, o.cfg.Timeout)
	execResp, execErr := o.client.ExecuteFrozen(execCtx, investigatorclient.FrozenExecutionRequest{
		SchemaVersion:         investigation.SchemaVersionV1,
		IncidentID:            hdr.IncidentID,
		OpeningEventID:        hdr.OpeningEventID,
		SnapshotID:            hdr.SnapshotID,
		EvidenceContentDigest: prep.EvidenceContentDigest,
		FrozenContextJSON:     prep.FrozenContextJSON,
		PromptVersion:         o.cfg.PromptVersion,
		ProviderName:          o.cfg.ProviderName,
		ConfiguredModel:       o.cfg.ConfiguredModel,
		Mode:                  "execute_frozen",
	})
	cancelExec()

	// Step 6 & 7: Classify outcome, validate untrusted response, and finalize with owner+version+lease fence.
	finReq := o.buildFinalizeRequest(claimed, hdr, prep.EvidenceContentDigest, execResp, execErr)
	finReq.CompletedAt = o.cfg.Now().UTC()

	// Detach finalization briefly if caller canceled mid-flight so we record terminal/UNCERTAIN state promptly.
	finCtx, cancelFin := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFin()

	finalized, finErr := o.store.FinalizeInvestigation(finCtx, finReq)
	if finErr != nil {
		o.cfg.Logger.Error("investigation finalization failed",
			"investigation_id", claimed.InvestigationID,
			"incident_id", claimed.IncidentID,
			"attempted_status", string(finReq.Status),
			"error", finErr.Error(),
		)
		return TriggerOutcome{}, finErr
	}
	return TriggerOutcome{Record: finalized, Replayed: false}, nil
}

func (o *Orchestrator) buildFinalizeRequest(
	claimed investigation.Record,
	hdr investigation.FrozenContextHeader,
	expectedDigest string,
	resp investigatorclient.ExecuteFrozenResponse,
	execErr error,
) postgres.FinalizeInvestigationRequest {
	base := postgres.FinalizeInvestigationRequest{
		InvestigationID: claimed.InvestigationID,
		ExpectedVersion: claimed.Version,
		OwnerToken:      claimed.OwnerToken,
	}

	if execErr != nil {
		switch {
		case errors.Is(execErr, investigatorclient.ErrNotConfigured):
			base.Status = investigation.StatusFailed
			base.FailureReason = "investigator_not_configured"
			base.ErrorDetail = "investigator service has no model provider configured"
			base.Telemetry = investigation.Telemetry{
				EvidenceFetches:         investigation.PtrInt(0),
				ModelRequestsInitiated:  investigation.PtrInt(0),
				ModelResponsesCompleted: investigation.PtrInt(0),
				ValidationRetries:       investigation.PtrInt(0),
			}
			return base
		case errors.Is(execErr, investigatorclient.ErrBadRequest):
			base.Status = investigation.StatusFailed
			base.FailureReason = "evidence_bad_request"
			base.ErrorDetail = "investigator rejected frozen execution request before model call"
			base.Telemetry = investigation.Telemetry{
				EvidenceFetches:         investigation.PtrInt(0),
				ModelRequestsInitiated:  investigation.PtrInt(0),
				ModelResponsesCompleted: investigation.PtrInt(0),
				ValidationRetries:       investigation.PtrInt(0),
			}
			return base
		default:
			// Ambiguous post-dispatch outcome: leave unknown telemetry NULL (never coerce to zero).
			base.Status = investigation.StatusUncertain
			base.FailureReason = "provider_error"
			base.ErrorDetail = "ambiguous failure after dispatching execute-frozen request"
			return base
		}
	}

	validated, valErr := investigation.ValidateFrozenResult(resp.RawBody, hdr, expectedDigest)
	if valErr != nil {
		// Response arrived after dispatch but failed Go untrusted-data validation.
		base.Status = investigation.StatusFailed
		base.FailureReason = "validation_failed"
		base.ErrorDetail = safeErrorSummary(valErr.Error(), 256)
		return base
	}

	base.Status = validated.Status
	base.FailureReason = validated.FailureReason
	base.ErrorDetail = validated.ErrorDetail
	base.ModelVersion = validated.ModelVersion
	base.FinishReason = validated.FinishReason
	base.Telemetry = validated.Telemetry
	base.ProposalPayload = validated.ProposalPayload
	base.Uncertainty = validated.Uncertainty
	return base
}

func (o *Orchestrator) GetInvestigation(ctx context.Context, incidentID, investigationID string) (investigation.Record, error) {
	rec, err := o.store.GetInvestigation(ctx, investigationID)
	if err != nil {
		return investigation.Record{}, err
	}
	if rec.IncidentID != incidentID {
		return investigation.Record{}, postgres.ErrNotFound
	}
	return rec, nil
}

func (o *Orchestrator) ListInvestigations(ctx context.Context, filter postgres.ListInvestigationsFilter) (postgres.ListInvestigationsPage, error) {
	return o.store.ListInvestigations(ctx, filter)
}

func (o *Orchestrator) ReconcileExpiredLeases(ctx context.Context, limit int) ([]investigation.Record, error) {
	return o.store.ReconcileExpiredLeases(ctx, o.cfg.Now().UTC(), limit)
}

func safeErrorSummary(msg string, maxLen int) string {
	s := strings.TrimSpace(msg)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
