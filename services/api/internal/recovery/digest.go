package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
)

// ComputePolicyConfigDigest computes a deterministic, canonical SHA-256 digest
// (`sha256:<64 hex>`) over all security-relevant fields of policy.PolicyConfig.
func ComputePolicyConfigDigest(cfg policy.PolicyConfig) string {
	fields := []string{
		policy.PolicyVersionV1,
		fmt.Sprintf("enabled=%t", cfg.RecoveryEnabled),
		"allowed_actions=" + sortedTrueKeys(cfg.AllowedActions),
		"allowed_targets=" + sortedTrueKeys(cfg.AllowedTargets),
		"require_approval_actions=" + sortedTrueKeys(cfg.RequireApprovalActions),
		fmt.Sprintf("require_approval_default=%t", cfg.RequireApprovalByDefault),
		fmt.Sprintf("service_cooldown_ns=%d", cfg.ServiceCooldown.Nanoseconds()),
		fmt.Sprintf("max_actions_per_window=%d", cfg.MaxActionsPerWindow),
		fmt.Sprintf("rate_window_ns=%d", cfg.RateWindow.Nanoseconds()),
		fmt.Sprintf("max_blast_radius=%d", cfg.MaxBlastRadius),
		fmt.Sprintf("max_investigation_age_ns=%d", cfg.MaxInvestigationAge.Nanoseconds()),
		fmt.Sprintf("max_telemetry_age_ns=%d", cfg.MaxTelemetryAge.Nanoseconds()),
		fmt.Sprintf("min_valid_numeric_citations=%d", cfg.MinValidNumericCitations),
	}
	return "sha256:" + lengthPrefixedSHA256(fields)
}

// ComputeIdempotencyKey computes a deterministic, collision-safe idempotency key
// (`rkey-<64 hex>`) binding the exact authorization scope.
func ComputeIdempotencyKey(
	incidentID string,
	incidentVersion int,
	openingEventID string,
	investigationID string,
	actionType string,
	targetComponent string,
	policyConfigDigest string,
	evidenceDigest string,
) string {
	fields := []string{
		SchemaVersionV1,
		policy.PolicyVersionV1,
		incidentID,
		fmt.Sprintf("%d", incidentVersion),
		openingEventID,
		investigationID,
		actionType,
		targetComponent,
		policyConfigDigest,
		evidenceDigest,
	}
	return "rkey-" + lengthPrefixedSHA256(fields)
}

func sortedTrueKeys(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%d:%s;", len(k), k)
	}
	return b.String()
}

func lengthPrefixedSHA256(fields []string) string {
	var b strings.Builder
	for _, f := range fields {
		fmt.Fprintf(&b, "%d:%s,", len(f), f)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
