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
	if cfg, err := LoadFrom(lookup(map[string]string{})); err != nil || cfg.InvestigatorEnabled {
		t.Fatalf("default config should disable investigator cleanly: enabled=%v err=%v", cfg.InvestigatorEnabled, err)
	}
}

func copyMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
