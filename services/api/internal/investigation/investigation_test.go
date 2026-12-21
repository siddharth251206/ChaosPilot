package investigation

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func validBaseRecord(t *testing.T) Record {
	t.Helper()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	cfgDigest, err := ComputeExecutionConfigDigest(ExecutionConfig{
		MaxModelAttempts:     2,
		MaxValidationRetries: 1,
		MaxOutputTokens:      2048,
		Temperature:          0.0,
		OverallTimeoutSec:    30.0,
		MaxSamplesPerSeries:  25,
	})
	if err != nil {
		t.Fatalf("ComputeExecutionConfigDigest: %v", err)
	}
	lsk, err := ComputeLogicalScopeKey(ScopeInput{
		SchemaVersion:         SchemaVersionV1,
		IncidentID:            "inc-ceecf6d702b7435874fe2769cdadbaa2",
		OpeningEventID:        "anom-" + strings.Repeat("a", 64),
		EvidenceContentDigest: "sha256:" + strings.Repeat("b", 64),
		PromptVersion:         "rca-v1.0",
		ProviderName:          "gemini",
		ConfiguredModel:       "gemini-3.5-flash-lite",
		ExecutionConfigDigest: cfgDigest,
	})
	if err != nil {
		t.Fatalf("ComputeLogicalScopeKey: %v", err)
	}
	id, err := GenerateInvestigationID()
	if err != nil {
		t.Fatalf("GenerateInvestigationID: %v", err)
	}
	return Record{
		SchemaVersion:          SchemaVersionV1,
		InvestigationID:        id,
		IncidentID:             "inc-ceecf6d702b7435874fe2769cdadbaa2",
		OpeningEventID:         "anom-" + strings.Repeat("a", 64),
		LogicalScopeKey:        lsk,
		Revision:               1,
		AttemptNumber:          1,
		Status:                 StatusQueued,
		SnapshotID:             "evid-" + strings.Repeat("c", 64),
		EvidenceContentDigest:  "sha256:" + strings.Repeat("b", 64),
		FrozenContextDigest:    "sha256:" + strings.Repeat("b", 64),
		PreparationCompletedAt: t0,
		PromptVersion:          "rca-v1.0",
		ProviderName:           "gemini",
		ConfiguredModel:        "gemini-3.5-flash-lite",
		ExecutionConfigDigest:  cfgDigest,
		UncertaintyNotes:       []string{},
		RequestedAt:            t0,
		UpdatedAt:              t0,
		Version:                1,
	}
}

func TestTransitionMatrixAndTerminalImmutability(t *testing.T) {
	all := []Status{
		StatusQueued, StatusRunning, StatusCompleted,
		StatusInsufficientEvidence, StatusFailed, StatusTimedOut, StatusUncertain,
	}
	allowed := map[Status]map[Status]bool{
		StatusQueued:  {StatusRunning: true, StatusFailed: true, StatusTimedOut: true},
		StatusRunning: {StatusCompleted: true, StatusInsufficientEvidence: true, StatusFailed: true, StatusTimedOut: true, StatusUncertain: true},
	}
	for _, from := range all {
		for _, to := range all {
			want := allowed[from][to]
			got := CanTransition(from, to)
			if got != want {
				t.Fatalf("CanTransition(%s -> %s) = %v, want %v", from, to, got, want)
			}
			err := ValidateTransition(from, to)
			if want && err != nil {
				t.Fatalf("ValidateTransition(%s -> %s) unexpected err: %v", from, to, err)
			}
			if !want && err == nil {
				t.Fatalf("ValidateTransition(%s -> %s) expected error", from, to)
			}
			if from.IsTerminal() && !errors.Is(err, ErrAlreadyTerminal) {
				t.Fatalf("terminal %s -> %s got %v, want ErrAlreadyTerminal", from, to, err)
			}
		}
	}
}

func TestLogicalScopeKeyStabilityAndSeparation(t *testing.T) {
	cfgDigest, _ := ComputeExecutionConfigDigest(ExecutionConfig{
		MaxModelAttempts: 2, MaxValidationRetries: 1, MaxOutputTokens: 2048,
		Temperature: 0, OverallTimeoutSec: 30, MaxSamplesPerSeries: 25,
	})
	base := ScopeInput{
		SchemaVersion:         SchemaVersionV1,
		IncidentID:            "inc-ceecf6d702b7435874fe2769cdadbaa2",
		OpeningEventID:        "anom-" + strings.Repeat("a", 64),
		EvidenceContentDigest: "sha256:" + strings.Repeat("b", 64),
		PromptVersion:         "rca-v1.0",
		ProviderName:          "gemini",
		ConfiguredModel:       "gemini-3.5-flash-lite",
		ExecutionConfigDigest: cfgDigest,
	}
	k1, err := ComputeLogicalScopeKey(base)
	if err != nil {
		t.Fatalf("k1: %v", err)
	}
	k2, _ := ComputeLogicalScopeKey(base)
	if k1 != k2 || !strings.HasPrefix(k1, "lsk-") {
		t.Fatalf("expected stable lsk- key, got %q / %q", k1, k2)
	}
	// Changing prompt version or evidence digest produces a distinct scope key.
	mod := base
	mod.PromptVersion = "rca-v1.1"
	k3, _ := ComputeLogicalScopeKey(mod)
	if k3 == k1 {
		t.Fatal("different prompt_version must yield different logical_scope_key")
	}
	// Execution IDs are distinct random attempts.
	id1, _ := GenerateInvestigationID()
	id2, _ := GenerateInvestigationID()
	if id1 == id2 {
		t.Fatal("generated investigation IDs must be distinct")
	}
}

func TestRecordAndTelemetryValidation(t *testing.T) {
	r := validBaseRecord(t)
	if err := ValidateRecord(r); err != nil {
		t.Fatalf("valid QUEUED failed: %v", err)
	}

	// Frozen digest mismatch rejected.
	badDigest := r
	badDigest.FrozenContextDigest = "sha256:" + strings.Repeat("9", 64)
	if err := ValidateRecord(badDigest); !errors.Is(err, ErrInvalid) {
		t.Fatalf("digest mismatch: got %v", err)
	}

	// Non-finite and negative duration rejected.
	for _, d := range []float64{-0.1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := ValidateTelemetry(Telemetry{DurationMS: PtrFloat(d)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("duration %v: expected ErrInvalid", d)
		}
	}

	// Responses > initiated rejected; nil (unknown) allowed!
	if err := ValidateTelemetry(Telemetry{
		ModelRequestsInitiated:  PtrInt(1),
		ModelResponsesCompleted: PtrInt(2),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("responses > initiated: expected ErrInvalid")
	}
	if err := ValidateTelemetry(Telemetry{}); err != nil {
		t.Fatalf("all-nil unknown telemetry must be valid: %v", err)
	}

	// Valid COMPLETED record.
	tok, _ := GenerateOwnerToken()
	t1 := r.RequestedAt.Add(time.Second)
	t2 := t1.Add(time.Second)
	comp := r
	comp.Status = StatusCompleted
	comp.StartedAt = &t1
	comp.CompletedAt = &t2
	comp.UpdatedAt = t2
	comp.ProposalPayload = json.RawMessage(`{"ok":true}`)
	comp.Telemetry = Telemetry{
		EvidenceFetches:         PtrInt(1),
		ModelRequestsInitiated:  PtrInt(1),
		ModelResponsesCompleted: PtrInt(1),
		ValidationRetries:       PtrInt(0),
		DurationMS:              PtrFloat(123.4),
	}
	if err := ValidateRecord(comp); err != nil {
		t.Fatalf("valid COMPLETED failed: %v", err)
	}
	// COMPLETED with owner token still set rejected.
	comp.OwnerToken = tok
	if err := ValidateRecord(comp); !errors.Is(err, ErrInvalid) {
		t.Fatalf("COMPLETED with owner_token: expected ErrInvalid")
	}

	// VerifyFrozenContextDigest checks actual UTF-8 bytes directly (no JSON re-serialization).
	raw := []byte(`{"a":1.0,"b":"ok"}`)
	if err := VerifyFrozenContextDigest(raw, "sha256:"+strings.Repeat("0", 64)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mismatched raw bytes digest: expected ErrInvalid")
	}
}
