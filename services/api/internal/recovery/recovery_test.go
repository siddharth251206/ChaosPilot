package recovery

import (
	"regexp"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
)

func TestNoopCapabilityRegistryFailsClosed(t *testing.T) {
	reg := NoopCapabilityRegistry{}
	for _, act := range []string{"restart_service", "enable_circuit_breaker", "investigate_dependency", "unknown"} {
		for _, tgt := range []string{"order-service", "payment-service", ""} {
			if reg.Supports(act, tgt) {
				t.Fatalf("NoopCapabilityRegistry must return false for (%q, %q)", act, tgt)
			}
		}
	}
}

func TestLifecycleTransitions(t *testing.T) {
	legal := [][2]Status{
		{StatusAuthorized, StatusExecuting},
		{StatusAuthorized, StatusCancelled},
		{StatusAuthorized, StatusExpired},
		{StatusExecuting, StatusCompleted},
		{StatusExecuting, StatusFailed},
		{StatusExecuting, StatusUncertain},
	}
	for _, pair := range legal {
		if !CanTransition(pair[0], pair[1]) {
			t.Fatalf("expected legal transition %s -> %s", pair[0], pair[1])
		}
	}
	illegal := [][2]Status{
		{StatusAuthorized, StatusCompleted},
		{StatusAuthorized, StatusFailed},
		{StatusExpired, StatusExecuting},
		{StatusCancelled, StatusExecuting},
		{StatusCompleted, StatusExecuting},
		{StatusFailed, StatusAuthorized},
		{StatusUncertain, StatusAuthorized},
		{StatusExecuting, StatusExpired},
	}
	for _, pair := range illegal {
		if CanTransition(pair[0], pair[1]) {
			t.Fatalf("expected illegal transition %s -> %s", pair[0], pair[1])
		}
	}
}

func TestIDsAndDigestsDeterministic(t *testing.T) {
	actID, err := NewActionID()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^ract-[0-9a-f]{32}$`).MatchString(actID) {
		t.Fatalf("unexpected action id format: %q", actID)
	}
	ownTok, err := NewOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^own-[0-9a-f]{32}$`).MatchString(ownTok) {
		t.Fatalf("unexpected owner token format: %q", ownTok)
	}

	cfg1 := policy.DefaultPolicyConfig()
	cfg1.AllowedActions = map[string]bool{"restart_service": true, "enable_circuit_breaker": true}
	cfg1.AllowedTargets = map[string]bool{"payment-service": true, "order-service": true}
	cfg2 := policy.DefaultPolicyConfig()
	cfg2.AllowedActions = map[string]bool{"enable_circuit_breaker": true, "restart_service": true}
	cfg2.AllowedTargets = map[string]bool{"order-service": true, "payment-service": true}

	d1 := ComputePolicyConfigDigest(cfg1)
	d2 := ComputePolicyConfigDigest(cfg2)
	if d1 != d2 {
		t.Fatalf("policy config digest must be map-order independent: %s vs %s", d1, d2)
	}
	cfg2.MaxTelemetryAge = 45 * time.Second
	if ComputePolicyConfigDigest(cfg2) == d1 {
		t.Fatal("policy config digest must change when MaxTelemetryAge changes")
	}

	k1 := ComputeIdempotencyKey("inc-1", 4, "anom-a", "inv-b", "enable_circuit_breaker", "order-service", d1, "sha256:x")
	k2 := ComputeIdempotencyKey("inc-1", 4, "anom-a", "inv-b", "enable_circuit_breaker", "order-service", d1, "sha256:x")
	if k1 != k2 || !regexp.MustCompile(`^rkey-[0-9a-f]{64}$`).MatchString(k1) {
		t.Fatalf("invalid or non-deterministic idempotency key: %q vs %q", k1, k2)
	}
	k3 := ComputeIdempotencyKey("inc-1", 5, "anom-a", "inv-b", "enable_circuit_breaker", "order-service", d1, "sha256:x")
	if k3 == k1 {
		t.Fatal("idempotency key must change when incident version changes")
	}
}
