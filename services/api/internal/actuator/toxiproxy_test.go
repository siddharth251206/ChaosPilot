package actuator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/policy"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
)

func TestDefaultConfigDisabledAndNonLabActionsRejected(t *testing.T) {
	act, err := NewToxiproxyLabActuator(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if act.Supports(policy.ActionRemoveManagedLatencyToxic, "payment-service") {
		t.Fatal("default config must be disabled")
	}
	enabledCfg := DefaultConfig()
	enabledCfg.Enabled = true
	act2, err := NewToxiproxyLabActuator(enabledCfg)
	if err != nil {
		t.Fatal(err)
	}
	if !act2.Supports(policy.ActionRemoveManagedLatencyToxic, "payment-service") {
		t.Fatal("expected allowlisted lab action supported when enabled")
	}
	if act2.Supports(policy.ActionRemoveManagedLatencyToxic, "other-service") {
		t.Fatal("non-allowlisted proxy must not be supported")
	}
	if act2.Supports("restart_service", "payment-service") || act2.Supports("enable_circuit_breaker", "order-service") {
		t.Fatal("restart_service and enable_circuit_breaker must remain unavailable")
	}
}

func TestRemoveManagedLatencyToxicScenarios(t *testing.T) {
	expected := policy.LabToxicSpec{
		Name: "chaospilot-latency", Type: "latency", Stream: "downstream",
		LatencyMS: 1000, JitterMS: 0, Toxicity: 1.0,
	}

	t.Run("confirmed_removal_preserves_unrelated_toxic", func(t *testing.T) {
		var mu sync.Mutex
		hasManaged := true
		deletes := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/proxies/payment-service":
				toxics := []map[string]any{
					{"name": "user-custom-bw", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": map[string]any{"rate": 500}},
				}
				if hasManaged {
					toxics = append(toxics, map[string]any{
						"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0,
						"attributes": map[string]any{"latency": 1000, "jitter": 0},
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "payment-service", "listen": "0.0.0.0:8666", "upstream": "payment-service:8082",
					"enabled": true, "toxics": toxics,
				})
			case r.Method == http.MethodDelete && r.URL.Path == "/proxies/payment-service/toxics/chaospilot-latency":
				deletes++
				hasManaged = false
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Errorf("unexpected HTTP call: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		act, err := NewToxiproxyLabActuator(cfg)
		if err != nil {
			t.Fatal(err)
		}
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeConfirmedRemoved || deletes != 1 || res.PreservedUnrelatedCount != 1 {
			t.Fatalf("unexpected result: %+v deletes=%d", res, deletes)
		}
	})

	t.Run("toxic_config_mismatch_refuses_delete", func(t *testing.T) {
		deletes := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				deletes++
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "payment-service", "listen": "0.0.0.0:8666", "upstream": "payment-service:8082", "enabled": true,
				"toxics": []map[string]any{{
					"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0,
					"attributes": map[string]any{"latency": 3000, "jitter": 0}, // mismatch!
				}},
			})
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeRejectedPrecheck || deletes != 0 || res.Reason != "toxic_config_mismatch" {
			t.Fatalf("unexpected result: %+v deletes=%d", res, deletes)
		}
	})

	t.Run("proxy_disabled_refuses_mutation", func(t *testing.T) {
		deletes := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				deletes++
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "payment-service", "enabled": false, "toxics": []any{},
			})
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeRejectedPrecheck || deletes != 0 {
			t.Fatalf("expected disabled proxy refusal, got %+v deletes=%d", res, deletes)
		}
	})

	t.Run("delete_timeout_classifies_uncertain_without_retry", func(t *testing.T) {
		var deletes atomic.Int32
		release := make(chan struct{})
		defer close(release)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "payment-service", "enabled": true,
					"toxics": []map[string]any{{
						"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0,
						"attributes": map[string]any{"latency": 1000, "jitter": 0},
					}},
				})
				return
			}
			deletes.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		cfg.HTTPTimeout = 80 * time.Millisecond
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeExecUncertain || deletes.Load() != 1 {
			t.Fatalf("expected uncertain with exactly 1 DELETE (zero retries), got %+v deletes=%d", res, deletes.Load())
		}
	})

	t.Run("oversized_get_response_rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"name":"payment-service","enabled":true,"pad":"` + strings.Repeat("x", 1024) + `"}`))
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		cfg.MaxResponseBytes = 128
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeExecFailed {
			t.Fatalf("expected oversized GET failure, got %+v", res)
		}
	})

	t.Run("already_absent_sends_zero_deletes", func(t *testing.T) {
		deletes := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				deletes++
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "payment-service", "enabled": true, "toxics": []any{},
			})
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeAlreadyAbsent || deletes != 0 {
			t.Fatalf("expected already_absent with 0 deletes, got %+v deletes=%d", res, deletes)
		}
	})

	t.Run("duplicate_managed_toxic_rejected", func(t *testing.T) {
		deletes := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				deletes++
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "payment-service", "enabled": true,
				"toxics": []map[string]any{
					{"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0, "attributes": map[string]any{"latency": 1000, "jitter": 0}},
					{"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0, "attributes": map[string]any{"latency": 1000, "jitter": 0}},
				},
			})
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeExecFailed || deletes != 0 {
			t.Fatalf("expected precheck GET failure on duplicate managed toxic, got %+v deletes=%d", res, deletes)
		}
	})

	t.Run("proxy_disabled_during_verify_classifies_uncertain", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				calls++
				if calls == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"name": "payment-service", "enabled": true,
						"toxics": []map[string]any{{
							"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0,
							"attributes": map[string]any{"latency": 1000, "jitter": 0},
						}},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "payment-service", "enabled": false, "toxics": []any{},
				})
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeExecUncertain || res.Reason != "proxy_disabled_during_delete_verification" {
			t.Fatalf("expected uncertain when proxy disabled during verify, got %+v", res)
		}
	})

	t.Run("unexpected_toxic_field_mismatches_refuse_delete", func(t *testing.T) {
		cases := []struct {
			name        string
			toxic       map[string]any
			wantOutcome recovery.ExecutionOutcome
			wantReason  string
		}{
			{
				name:        "wrong_type",
				toxic:       map[string]any{"name": "chaospilot-latency", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": map[string]any{"rate": 1000}},
				wantOutcome: recovery.OutcomeRejectedPrecheck,
				wantReason:  "toxic_config_mismatch",
			},
			{
				name:        "wrong_stream",
				toxic:       map[string]any{"name": "chaospilot-latency", "type": "latency", "stream": "upstream", "toxicity": 1.0, "attributes": map[string]any{"latency": 1000, "jitter": 0}},
				wantOutcome: recovery.OutcomeRejectedPrecheck,
				wantReason:  "toxic_config_mismatch",
			},
			{
				name:        "wrong_jitter",
				toxic:       map[string]any{"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0, "attributes": map[string]any{"latency": 1000, "jitter": 50}},
				wantOutcome: recovery.OutcomeRejectedPrecheck,
				wantReason:  "toxic_config_mismatch",
			},
			{
				name:        "wrong_toxicity",
				toxic:       map[string]any{"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 0.5, "attributes": map[string]any{"latency": 1000, "jitter": 0}},
				wantOutcome: recovery.OutcomeRejectedPrecheck,
				wantReason:  "toxic_config_mismatch",
			},
			{
				name:        "different_name_treated_as_unrelated",
				toxic:       map[string]any{"name": "operator-custom-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0, "attributes": map[string]any{"latency": 1000, "jitter": 0}},
				wantOutcome: recovery.OutcomeAlreadyAbsent,
				wantReason:  "managed_toxic_already_absent",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var deletes atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodDelete {
						deletes.Add(1)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"name": "payment-service", "enabled": true,
						"toxics": []map[string]any{tc.toxic},
					})
				}))
				defer srv.Close()
				cfg := DefaultConfig()
				cfg.Enabled = true
				cfg.BaseURL = srv.URL
				act, _ := NewToxiproxyLabActuator(cfg)
				res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
				if res.Outcome != tc.wantOutcome || res.Reason != tc.wantReason || deletes.Load() != 0 {
					t.Fatalf("%s: got outcome=%s reason=%q deletes=%d, want %s/%q/0",
						tc.name, res.Outcome, res.Reason, deletes.Load(), tc.wantOutcome, tc.wantReason)
				}
			})
		}
	})

	t.Run("delete_http_500_classifies_uncertain_without_retry", func(t *testing.T) {
		var deletes atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "payment-service", "enabled": true,
					"toxics": []map[string]any{{
						"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0,
						"attributes": map[string]any{"latency": 1000, "jitter": 0},
					}},
				})
				return
			}
			deletes.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.BaseURL = srv.URL
		act, _ := NewToxiproxyLabActuator(cfg)
		res := act.RemoveManagedLatencyToxic(context.Background(), "payment-service", expected)
		if res.Outcome != recovery.OutcomeExecUncertain || res.Reason != "delete_upstream_5xx" || deletes.Load() != 1 {
			t.Fatalf("expected uncertain delete_upstream_5xx with 1 DELETE, got %+v deletes=%d", res, deletes.Load())
		}
	})
}
