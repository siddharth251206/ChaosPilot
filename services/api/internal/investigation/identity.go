package investigation

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

var (
	investigationIDPattern = regexp.MustCompile(`^inv-[0-9a-f]{32,64}$`)
	incidentIDPattern      = regexp.MustCompile(`^inc-[0-9a-zA-Z_-]{8,128}$`)
	openingEventIDPattern  = regexp.MustCompile(`^anom-[0-9a-f]{64}$`)
	snapshotIDPattern      = regexp.MustCompile(`^evid-[0-9a-f]{64}$`)
	digestPattern          = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	logicalScopePattern    = regexp.MustCompile(`^lsk-[0-9a-f]{64}$`)
	ownerTokenPattern      = regexp.MustCompile(`^own-[0-9a-f]{32}$`)
)

// ComputeExecutionConfigDigest hashes the canonical ExecutionConfig parameters.
func ComputeExecutionConfigDigest(cfg ExecutionConfig) (string, error) {
	if cfg.MaxModelAttempts < 1 || cfg.MaxValidationRetries < 0 || cfg.MaxValidationRetries >= cfg.MaxModelAttempts {
		return "", fmt.Errorf("%w: invalid attempt/retry bounds", ErrInvalid)
	}
	if cfg.MaxOutputTokens < 1 || cfg.MaxSamplesPerSeries < 1 {
		return "", fmt.Errorf("%w: max tokens and max samples must be positive", ErrInvalid)
	}
	if math.IsNaN(cfg.Temperature) || math.IsInf(cfg.Temperature, 0) || cfg.Temperature < 0 || cfg.Temperature > 2 {
		return "", fmt.Errorf("%w: invalid temperature %v", ErrInvalid, cfg.Temperature)
	}
	if math.IsNaN(cfg.OverallTimeoutSec) || math.IsInf(cfg.OverallTimeoutSec, 0) || cfg.OverallTimeoutSec <= 0 {
		return "", fmt.Errorf("%w: overall timeout must be positive finite", ErrInvalid)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("%w: marshal execution config: %v", ErrInvalid, err)
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// ComputeLogicalScopeKey computes the deterministic logical investigation scope key
// using length-prefixed canonical framing ("<byte_len>:<value>,") so arbitrary delimiters cannot collide.
// Note: LogicalScopeKey identifies WHAT is being investigated (episode + frozen evidence + config);
// InvestigationID identifies one individual execution attempt/revision.
func ComputeLogicalScopeKey(in ScopeInput) (string, error) {
	if in.SchemaVersion != SchemaVersionV1 {
		return "", fmt.Errorf("%w: unsupported schema_version %q", ErrInvalid, in.SchemaVersion)
	}
	if !incidentIDPattern.MatchString(in.IncidentID) {
		return "", fmt.Errorf("%w: invalid incident_id", ErrInvalid)
	}
	if !openingEventIDPattern.MatchString(in.OpeningEventID) {
		return "", fmt.Errorf("%w: invalid opening_event_id", ErrInvalid)
	}
	if !digestPattern.MatchString(in.EvidenceContentDigest) {
		return "", fmt.Errorf("%w: invalid evidence_content_digest", ErrInvalid)
	}
	if !digestPattern.MatchString(in.ExecutionConfigDigest) {
		return "", fmt.Errorf("%w: invalid execution_config_digest", ErrInvalid)
	}
	if !isBoundedTrimmed(in.PromptVersion, maxPromptVersionLen) ||
		!isBoundedTrimmed(in.ProviderName, maxProviderNameLen) ||
		!isBoundedTrimmed(in.ConfiguredModel, maxModelNameLen) {
		return "", fmt.Errorf("%w: prompt_version, provider_name, and configured_model must be non-empty and bounded", ErrInvalid)
	}

	canon := encodeCanonical(
		in.SchemaVersion,
		in.IncidentID,
		in.OpeningEventID,
		in.EvidenceContentDigest,
		in.PromptVersion,
		in.ProviderName,
		in.ConfiguredModel,
		in.ExecutionConfigDigest,
	)
	sum := sha256.Sum256([]byte(canon))
	return "lsk-" + hex.EncodeToString(sum[:]), nil
}

// VerifyFrozenContextDigest computes the SHA-256 digest over exact raw UTF-8 canonical JSON bytes
// and verifies it matches expectedDigest ("sha256:<64 hex>") without re-serializing JSON floats.
func VerifyFrozenContextDigest(rawCanonicalJSON []byte, expectedDigest string) error {
	if len(rawCanonicalJSON) == 0 {
		return fmt.Errorf("%w: frozen context bytes must not be empty", ErrInvalid)
	}
	if !digestPattern.MatchString(expectedDigest) {
		return fmt.Errorf("%w: invalid expected digest format", ErrInvalid)
	}
	sum := sha256.Sum256(rawCanonicalJSON)
	actual := "sha256:" + hex.EncodeToString(sum[:])
	if actual != expectedDigest {
		return fmt.Errorf("%w: frozen context digest mismatch (actual=%s, expected=%s)", ErrInvalid, actual, expectedDigest)
	}
	return nil
}

// GenerateInvestigationID generates a 128-bit cryptographically random execution attempt identifier.
func GenerateInvestigationID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate investigation id: %w", err)
	}
	return "inv-" + hex.EncodeToString(buf[:]), nil
}

// GenerateOwnerToken generates a 128-bit cryptographically random fencing token for a RUNNING lease.
func GenerateOwnerToken() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate owner token: %w", err)
	}
	return "own-" + hex.EncodeToString(buf[:]), nil
}

func encodeCanonical(fields ...string) string {
	var b strings.Builder
	for _, f := range fields {
		fmt.Fprintf(&b, "%d:%s,", len(f), f)
	}
	return b.String()
}

func isBoundedTrimmed(s string, maxLen int) bool {
	return s != "" && len(s) <= maxLen && strings.TrimSpace(s) == s
}
