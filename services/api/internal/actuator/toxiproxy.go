// Package actuator implements ChaosPilot's single, narrowly scoped, opt-in
// controlled lab actuator for removing a ChaosPilot-managed latency toxic via
// Toxiproxy's internal HTTP management API.
//
// Safety invariants (ADR-035):
//   - Disabled by default (Enabled: false).
//   - Implements recovery.CapabilityRegistry strictly for remove_managed_latency_toxic
//     on explicitly allowlisted proxy names. restart_service and enable_circuit_breaker
//     ALWAYS return false.
//   - Fixed configured Toxiproxy base URL (never dynamic/caller-supplied URLs).
//   - Never deletes unrelated, unknown, or unowned toxics.
//   - Never resets proxies, broadly enables disabled proxies, or retries uncertain DELETEs.
//   - Concurrent out-of-band modification limitation: Toxiproxy's HTTP API exposes no
//     ETags or compare-and-swap on DELETE /proxies/{proxy}/toxics/{name}; read-before-write
//     and read-after-write shrink but cannot mathematically eliminate TOCTOU races.
package actuator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
)

const (
	DefaultManagedToxicName = "chaospilot-latency"
	DefaultHTTPTimeout      = 3 * time.Second
	MaxHTTPTimeout          = 10 * time.Second
	DefaultMaxResponseBytes = 64 * 1024 // 64 KiB
)

// Config configures the opt-in Toxiproxy controlled lab actuator.
type Config struct {
	Enabled          bool
	BaseURL          string
	AllowedProxies   map[string]bool
	ManagedToxicName string
	HTTPTimeout      time.Duration
	MaxResponseBytes int64
}

// DefaultConfig returns the safest disabled-by-default configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:          false,
		BaseURL:          "http://toxiproxy:8474",
		AllowedProxies:   map[string]bool{"payment-service": true},
		ManagedToxicName: DefaultManagedToxicName,
		HTTPTimeout:      DefaultHTTPTimeout,
		MaxResponseBytes: DefaultMaxResponseBytes,
	}
}

// ProxySnapshot holds a validated read-only observation of a Toxiproxy proxy.
type ProxySnapshot struct {
	Name               string
	Enabled            bool
	Listen             string
	Upstream           string
	ManagedToxic       *policy.LabToxicSpec
	OtherManagedToxics []string
	UnrelatedToxics    []string
	ObservedAt         time.Time
}

// ExecutionResult captures the bounded outcome of a single RemoveManagedLatencyToxic attempt.
type ExecutionResult struct {
	Outcome                 recovery.ExecutionOutcome `json:"outcome"`
	Reason                  string                    `json:"reason"`
	Proxy                   string                    `json:"proxy"`
	ToxicName               string                    `json:"toxic_name"`
	HTTPStatus              int                       `json:"http_status,omitempty"`
	PreservedUnrelatedCount int                       `json:"preserved_unrelated_count"`
	PreservedUnrelatedNames []string                  `json:"preserved_unrelated_names,omitempty"`
	DeleteAttempted         bool                      `json:"delete_attempted"`
}

// ToxiproxyLabActuator talks solely to a fixed configured Toxiproxy management endpoint.
type ToxiproxyLabActuator struct {
	cfg    Config
	base   *url.URL
	client *http.Client
}

// NewToxiproxyLabActuator validates cfg and builds a bounded stdlib HTTP client.
func NewToxiproxyLabActuator(cfg Config) (*ToxiproxyLabActuator, error) {
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = DefaultHTTPTimeout
	}
	if cfg.HTTPTimeout > MaxHTTPTimeout {
		return nil, fmt.Errorf("toxiproxy actuator timeout %s exceeds max %s", cfg.HTTPTimeout, MaxHTTPTimeout)
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if cfg.ManagedToxicName == "" {
		cfg.ManagedToxicName = DefaultManagedToxicName
	}
	if !strings.HasPrefix(cfg.ManagedToxicName, "chaospilot-") {
		return nil, fmt.Errorf("managed toxic name %q must start with \"chaospilot-\"", cfg.ManagedToxicName)
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("invalid fixed Toxiproxy BaseURL %q", cfg.BaseURL)
	}
	allowedCopy := make(map[string]bool, len(cfg.AllowedProxies))
	for k, v := range cfg.AllowedProxies {
		if v && strings.TrimSpace(k) != "" {
			allowedCopy[k] = true
		}
	}
	cfg.AllowedProxies = allowedCopy
	return &ToxiproxyLabActuator{
		cfg:  cfg,
		base: base,
		client: &http.Client{
			Timeout: cfg.HTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse // refuse redirects off fixed destination
			},
		},
	}, nil
}

// Supports implements recovery.CapabilityRegistry.
// Returns true ONLY when explicitly enabled for remove_managed_latency_toxic on an allowlisted proxy.
// restart_service and enable_circuit_breaker ALWAYS return false.
func (a *ToxiproxyLabActuator) Supports(actionType, targetComponent string) bool {
	if a == nil || !a.cfg.Enabled {
		return false
	}
	if actionType != policy.ActionRemoveManagedLatencyToxic {
		return false
	}
	return a.cfg.AllowedProxies[targetComponent]
}

// InspectManagedLatencyToxic performs a read-only GET /proxies/{proxy} observation.
func (a *ToxiproxyLabActuator) InspectManagedLatencyToxic(ctx context.Context, proxyName string) (ProxySnapshot, error) {
	if !a.cfg.AllowedProxies[proxyName] {
		return ProxySnapshot{}, fmt.Errorf("proxy %q is not allowlisted", proxyName)
	}
	snap, status, err := a.getProxy(ctx, proxyName)
	if err != nil {
		return ProxySnapshot{}, fmt.Errorf("inspect proxy %q (status=%d): %w", proxyName, status, err)
	}
	snap.ObservedAt = time.Now().UTC()
	return snap, nil
}

// RemoveManagedLatencyToxic removes the exact configured ChaosPilot-managed latency toxic
// after verifying proxy state and toxic configuration. Performs AT MOST ONE DELETE request
// and NEVER retries uncertain transport/server failures.
func (a *ToxiproxyLabActuator) RemoveManagedLatencyToxic(ctx context.Context, proxyName string, expected policy.LabToxicSpec) ExecutionResult {
	res := ExecutionResult{
		Proxy:     proxyName,
		ToxicName: expected.Name,
	}
	if !a.cfg.Enabled {
		res.Outcome = recovery.OutcomeRejectedPrecheck
		res.Reason = "actuator_disabled"
		return res
	}
	if !a.cfg.AllowedProxies[proxyName] {
		res.Outcome = recovery.OutcomeRejectedPrecheck
		res.Reason = "proxy_not_allowlisted"
		return res
	}
	if expected.Name != a.cfg.ManagedToxicName || !policy.ValidateLabToxicSpec(expected) {
		res.Outcome = recovery.OutcomeRejectedPrecheck
		res.Reason = "invalid_expected_toxic_spec"
		return res
	}

	// Step 1: Independent read-before-write observation.
	before, status, err := a.getProxy(ctx, proxyName)
	res.HTTPStatus = status
	if err != nil {
		res.Outcome = recovery.OutcomeExecFailed
		res.Reason = "precheck_get_failed"
		return res
	}
	res.PreservedUnrelatedCount = len(before.UnrelatedToxics)
	res.PreservedUnrelatedNames = before.UnrelatedToxics
	if !before.Enabled {
		res.Outcome = recovery.OutcomeRejectedPrecheck
		res.Reason = "proxy_disabled_refusing_mutation"
		return res
	}
	if before.ManagedToxic == nil {
		res.Outcome = recovery.OutcomeAlreadyAbsent
		res.Reason = "managed_toxic_already_absent"
		return res
	}
	if !toxicSpecsMatch(*before.ManagedToxic, expected) {
		res.Outcome = recovery.OutcomeRejectedPrecheck
		res.Reason = "toxic_config_mismatch"
		return res
	}

	// Step 2: Single bounded DELETE (zero retries).
	res.DeleteAttempted = true
	delURL := a.proxyURL(proxyName) + "/toxics/" + url.PathEscape(expected.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, delURL, nil)
	if err != nil {
		res.Outcome = recovery.OutcomeExecFailed
		res.Reason = "build_delete_request_failed"
		return res
	}
	resp, err := a.client.Do(req)
	if err != nil {
		// Remote Toxiproxy may have executed DELETE before connection dropped / timed out.
		res.Outcome = recovery.OutcomeExecUncertain
		res.Reason = "delete_transport_or_timeout_error"
		return res
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, a.cfg.MaxResponseBytes+1))
	res.HTTPStatus = resp.StatusCode

	if resp.StatusCode == http.StatusNotFound {
		res.Outcome = recovery.OutcomeAlreadyAbsent
		res.Reason = "concurrent_external_removal_404"
		return res
	}
	if resp.StatusCode >= 500 {
		res.Outcome = recovery.OutcomeExecUncertain
		res.Reason = "delete_upstream_5xx"
		return res
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Outcome = recovery.OutcomeExecFailed
		res.Reason = fmt.Sprintf("delete_rejected_http_%d", resp.StatusCode)
		return res
	}

	// Step 3: Read-after-write verification (confirms removal; preserves unrelated toxics).
	after, vStatus, vErr := a.getProxy(ctx, proxyName)
	if vErr != nil {
		res.Outcome = recovery.OutcomeExecUncertain
		res.Reason = "delete_sent_verification_get_failed"
		return res
	}
	res.HTTPStatus = vStatus
	res.PreservedUnrelatedCount = len(after.UnrelatedToxics)
	res.PreservedUnrelatedNames = after.UnrelatedToxics
	if after.ManagedToxic != nil {
		// Could be an out-of-band concurrent re-injection or silent proxy anomaly.
		res.Outcome = recovery.OutcomeExecUncertain
		res.Reason = "managed_toxic_still_present_after_delete"
		return res
	}
	if !after.Enabled {
		res.Outcome = recovery.OutcomeExecUncertain
		res.Reason = "proxy_disabled_during_delete_verification"
		return res
	}

	res.Outcome = recovery.OutcomeConfirmedRemoved
	res.Reason = "managed_toxic_removed_and_verified"
	return res
}

type rawProxyResp struct {
	Name     string     `json:"name"`
	Listen   string     `json:"listen"`
	Upstream string     `json:"upstream"`
	Enabled  *bool      `json:"enabled"`
	Toxics   []rawToxic `json:"toxics"`
}

type rawToxic struct {
	Name       string             `json:"name"`
	Type       string             `json:"type"`
	Stream     string             `json:"stream"`
	Toxicity   *float64           `json:"toxicity"`
	Attributes map[string]float64 `json:"attributes"`
}

func (a *ToxiproxyLabActuator) proxyURL(proxyName string) string {
	return a.base.String() + "/proxies/" + url.PathEscape(proxyName)
}

func (a *ToxiproxyLabActuator) getProxy(ctx context.Context, proxyName string) (ProxySnapshot, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.proxyURL(proxyName), nil)
	if err != nil {
		return ProxySnapshot{}, 0, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return ProxySnapshot{}, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, a.cfg.MaxResponseBytes+1))
	if err != nil {
		return ProxySnapshot{}, resp.StatusCode, err
	}
	if int64(len(body)) > a.cfg.MaxResponseBytes {
		return ProxySnapshot{}, resp.StatusCode, fmt.Errorf("response exceeded %d bytes", a.cfg.MaxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ProxySnapshot{}, resp.StatusCode, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}

	var raw rawProxyResp
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&raw); err != nil {
		return ProxySnapshot{}, resp.StatusCode, fmt.Errorf("decode proxy JSON: %w", err)
	}
	if raw.Name != proxyName || raw.Enabled == nil {
		return ProxySnapshot{}, resp.StatusCode, fmt.Errorf("proxy JSON identity or enabled state invalid")
	}

	snap := ProxySnapshot{
		Name:     raw.Name,
		Enabled:  *raw.Enabled,
		Listen:   raw.Listen,
		Upstream: raw.Upstream,
	}
	for _, tx := range raw.Toxics {
		switch {
		case tx.Name == a.cfg.ManagedToxicName:
			if snap.ManagedToxic != nil {
				return ProxySnapshot{}, resp.StatusCode, fmt.Errorf("duplicate managed toxic %q observed", tx.Name)
			}
			if tx.Toxicity == nil {
				return ProxySnapshot{}, resp.StatusCode, fmt.Errorf("managed toxic missing toxicity")
			}
			snap.ManagedToxic = &policy.LabToxicSpec{
				Name:      tx.Name,
				Type:      tx.Type,
				Stream:    tx.Stream,
				LatencyMS: int(math.Round(tx.Attributes["latency"])),
				JitterMS:  int(math.Round(tx.Attributes["jitter"])),
				Toxicity:  *tx.Toxicity,
			}
		case strings.HasPrefix(tx.Name, "chaospilot-"):
			snap.OtherManagedToxics = append(snap.OtherManagedToxics, tx.Name)
		default:
			snap.UnrelatedToxics = append(snap.UnrelatedToxics, tx.Name)
		}
	}
	return snap, resp.StatusCode, nil
}

func toxicSpecsMatch(observed, expected policy.LabToxicSpec) bool {
	if observed.Name != expected.Name ||
		observed.Type != expected.Type ||
		observed.Stream != expected.Stream ||
		observed.LatencyMS != expected.LatencyMS ||
		observed.JitterMS != expected.JitterMS {
		return false
	}
	return math.Abs(observed.Toxicity-expected.Toxicity) <= 1e-9
}
