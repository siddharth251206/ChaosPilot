package config

import "testing"

func TestInvestigatorConfigValidation(t *testing.T) {
	base := map[string]string{
		"CHAOSPILOT_MONITOR_ENABLED":              "true",
		"CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED": "true",
		"CHAOSPILOT_DB_APP_USER":                  "chaospilot_app",
		"CHAOSPILOT_DB_APP_PASSWORD":              "test-pw",
		"CHAOSPILOT_INVESTIGATOR_ENABLED":         "true",
		"CHAOSPILOT_INVESTIGATOR_MODEL":           "gemini-3.5-flash-lite",
		"CHAOSPILOT_INVESTIGATOR_TIMEOUT":         "35s",
		"CHAOSPILOT_INVESTIGATOR_LEASE_DURATION":  "45s",
	}
	lookup := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := m[k]
			return v, ok
		}
	}

	if cfg, err := LoadFrom(lookup(base)); err != nil || !cfg.InvestigatorEnabled {
		t.Fatalf("valid investigator config failed: %v", err)
	}

	// Lease <= timeout must fail closed.
	badLease := copyMap(base)
	badLease["CHAOSPILOT_INVESTIGATOR_LEASE_DURATION"] = "35s"
	if _, err := LoadFrom(lookup(badLease)); err == nil {
		t.Fatal("expected error when lease_duration <= timeout")
	}

	// Missing model must fail closed.
	noModel := copyMap(base)
	delete(noModel, "CHAOSPILOT_INVESTIGATOR_MODEL")
	if _, err := LoadFrom(lookup(noModel)); err == nil {
		t.Fatal("expected error when model is missing")
	}

	// Credentials in base URL must fail closed.
	badURL := copyMap(base)
	badURL["CHAOSPILOT_INVESTIGATOR_BASE_URL"] = "http://user:pass@127.0.0.1:8090"
	if _, err := LoadFrom(lookup(badURL)); err == nil {
		t.Fatal("expected error when base URL embeds credentials")
	}

	// Disabled default passes without model or persistence.
	if cfg, err := LoadFrom(lookup(map[string]string{})); err != nil || cfg.InvestigatorEnabled || cfg.AutoDispatchEnabled {
		t.Fatalf("default config should disable investigator and auto-dispatch cleanly: inv=%v disp=%v err=%v", cfg.InvestigatorEnabled, cfg.AutoDispatchEnabled, err)
	}

	// Auto-dispatch requires investigator enabled and lease >= prepare_timeout + timeout + 10s (60s for 15s + 35s).
	noInvDisp := map[string]string{"CHAOSPILOT_AUTO_DISPATCH_ENABLED": "true"}
	if _, err := LoadFrom(lookup(noInvDisp)); err == nil {
		t.Fatal("expected error when auto-dispatch enabled without investigator")
	}
	for _, shortLease := range []string{"35s", "55s", "59s"} {
		badDispLease := copyMap(base)
		badDispLease["CHAOSPILOT_AUTO_DISPATCH_ENABLED"] = "true"
		badDispLease["CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION"] = shortLease
		if _, err := LoadFrom(lookup(badDispLease)); err == nil {
			t.Fatalf("expected error when auto-dispatch lease (%s) < prepare_timeout+timeout+10s", shortLease)
		}
	}
	for _, validLease := range []string{"60s", "85s"} {
		goodDisp := copyMap(base)
		goodDisp["CHAOSPILOT_AUTO_DISPATCH_ENABLED"] = "true"
		goodDisp["CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION"] = validLease
		if cfg, err := LoadFrom(lookup(goodDisp)); err != nil || !cfg.AutoDispatchEnabled {
			t.Fatalf("valid auto-dispatch config (lease=%s) failed: %v", validLease, err)
		}
	}
}

func copyMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
