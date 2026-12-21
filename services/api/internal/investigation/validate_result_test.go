package investigation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCrossLanguageCanonicalFixture(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "contracts", "fixtures", "canonical-context-v1.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cross-language fixture: %v", err)
	}
	var fx struct {
		CanonicalJSON  string `json:"canonical_json"`
		ExpectedDigest string `json:"expected_digest"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if err := VerifyFrozenContextDigest([]byte(fx.CanonicalJSON), fx.ExpectedDigest); err != nil {
		t.Fatalf("VerifyFrozenContextDigest failed on shared fixture: %v", err)
	}
	if err := VerifyFrozenContextDigest([]byte(fx.CanonicalJSON+" "), fx.ExpectedDigest); err == nil {
		t.Fatal("expected mismatch for trailing whitespace tamper")
	}
}

func makeFrozenHeader(t *testing.T) (FrozenContextHeader, string) {
	t.Helper()
	incID := "inc-test-0001"
	openID := "anom-" + strings.Repeat("a", 64)
	snapID := "evid-" + strings.Repeat("b", 64)
	citID := "cit-" + strings.Repeat("c", 64)
	canonical := `{"configured_topology":{"services":["order-service","payment-service"]},"derived_metric_summaries":[{"bounded_samples":[{"quality":"valid","timestamp":"2026-12-21T11:03:39.629735974Z","value":1.351923076923077}],"citation_id":"` + citID + `","query_id":"http_p95_latency","status":"valid","summary":{"first_timestamp":"2026-12-21T11:03:39.629735974Z","first_value":1.351923076923077,"last_timestamp":"2026-12-21T11:03:39.629735974Z","last_value":1.351923076923077,"max":1.351923076923077,"mean":1.351923076923077,"min":1.351923076923077}}],"incident_id":"` + incID + `","observed_facts":[],"opening_event_id":"` + openID + `","schema_version":"1.0","snapshot_id":"` + snapID + `"}`
	// Compute digest directly.
	var hdr FrozenContextHeader
	if err := json.Unmarshal([]byte(canonical), &hdr); err != nil {
		t.Fatalf("unmarshal hdr: %v", err)
	}
	return hdr, canonical
}

func validResultMap(hdr FrozenContextHeader, digest string) map[string]any {
	citID := hdr.DerivedMetricSummaries[0].CitationID
	return map[string]any{
		"schema_version":          "1.0",
		"incident_id":             hdr.IncidentID,
		"opening_event_id":        hdr.OpeningEventID,
		"status":                  "completed",
		"snapshot_id":             hdr.SnapshotID,
		"evidence_content_digest": digest,
		"attempts": map[string]any{
			"evidence_fetches":          0,
			"model_attempts":            1,
			"validation_retries":        0,
			"model_requests_initiated":  1,
			"model_responses_completed": 1,
		},
		"proposal": map[string]any{
			"schema_version":          "1.0",
			"incident_id":             hdr.IncidentID,
			"opening_event_id":        hdr.OpeningEventID,
			"snapshot_id":             hdr.SnapshotID,
			"evidence_content_digest": digest,
			"assessment_status":       "supported_hypothesis",
			"root_cause_summary":      "Latency spike observed.",
			"affected_component":      "order-service->payment-service",
			"dependency_path":         []string{"order-service", "payment-service"},
			"confidence": map[string]any{
				"score":                     0.6,
				"is_calibrated_probability": false,
				"rationale":                 "Bounded heuristic.",
			},
			"evidence_citations": []map[string]any{
				{
					"citation_id":          citID,
					"query_id":             "http_p95_latency",
					"observation_summary":  "Elevated p95 latency.",
					"referenced_status":    "valid",
					"referenced_value":     1.351923076923077,
					"referenced_timestamp": "2026-12-21T11:03:39.629735974Z",
				},
			},
			"alternative_hypotheses": []map[string]any{
				{"summary": "Local saturation", "why_not_primary": "Not observed"},
			},
			"uncertainty_notes": []string{"Raw logs deferred."},
			"recommended_action": map[string]any{
				"action_type":      "investigate_dependency",
				"target_component": "payment-service",
				"rationale":        "Check downstream payment latency.",
			},
		},
		"uncertainty_notes": []string{"Raw logs deferred."},
		"telemetry": map[string]any{
			"prompt_version":     "rca-v1.0",
			"model_version":      "fake-001",
			"finish_reason":      "STOP",
			"duration_ms":        120.5,
			"provider_outcome":   "ok",
			"validation_outcome": "valid",
		},
	}
}

func TestValidateFrozenResultCases(t *testing.T) {
	hdr, _ := makeFrozenHeader(t)
	digest := "sha256:" + strings.Repeat("d", 64)

	rawValid, _ := json.Marshal(validResultMap(hdr, digest))
	got, err := ValidateFrozenResult(rawValid, hdr, digest)
	if err != nil {
		t.Fatalf("valid result rejected: %v", err)
	}
	if got.Status != StatusCompleted || got.Telemetry.PromptTokens != nil {
		t.Fatalf("unexpected valid result: %+v", got)
	}

	mutate := func(fn func(m map[string]any)) []byte {
		m := validResultMap(hdr, digest)
		fn(m)
		b, _ := json.Marshal(m)
		return b
	}
	cases := []struct {
		name string
		raw  []byte
	}{
		{"evidence_fetches nonzero", mutate(func(m map[string]any) { m["attempts"].(map[string]any)["evidence_fetches"] = 1 })},
		{"responses > initiated", mutate(func(m map[string]any) { m["attempts"].(map[string]any)["model_responses_completed"] = 2 })},
		{"calibrated true", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["confidence"].(map[string]any)["is_calibrated_probability"] = true
		})},
		{"fabricated citation", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["evidence_citations"].([]map[string]any)[0]["citation_id"] = "cit-" + strings.Repeat("9", 64)
		})},
		{"wrong value", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["evidence_citations"].([]map[string]any)[0]["referenced_value"] = 99.0
		})},
		{"wrong timestamp", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["evidence_citations"].([]map[string]any)[0]["referenced_timestamp"] = "2026-12-21T00:00:00Z"
		})},
		{"unsafe shell action", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["recommended_action"].(map[string]any)["rationale"] = "run curl http://evil"
		})},
		{"unknown action", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["recommended_action"].(map[string]any)["action_type"] = "delete_database"
		})},
		{"digest mismatch", mutate(func(m map[string]any) { m["evidence_content_digest"] = "sha256:" + strings.Repeat("0", 64) })},
		{"unknown field", mutate(func(m map[string]any) { m["extra"] = true })},
		{"null proposal on completed", mutate(func(m map[string]any) { m["proposal"] = nil })},
		{"unknown dependency_path hop", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["dependency_path"] = []string{"order-service", "rogue-service"}
		})},
		{"dependency_path > 4", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["dependency_path"] = []string{"order-service", "payment-service", "order-service", "payment-service", "order-service"}
		})},
		{"rationale > 512", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["recommended_action"].(map[string]any)["rationale"] = strings.Repeat("a", 513)
		})},
		{"confidence rationale > 512", mutate(func(m map[string]any) {
			m["proposal"].(map[string]any)["confidence"].(map[string]any)["rationale"] = strings.Repeat("b", 513)
		})},
		{"citations > 32", mutate(func(m map[string]any) {
			base := m["proposal"].(map[string]any)["evidence_citations"].([]map[string]any)[0]
			many := make([]map[string]any, 33)
			for i := range many {
				many[i] = base
			}
			m["proposal"].(map[string]any)["evidence_citations"] = many
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateFrozenResult(tc.raw, hdr, digest); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	// Verify timeout -> TIMED_OUT and provider_error (post-dispatch) -> UNCERTAIN.
	timeoutRaw, _ := json.Marshal(map[string]any{
		"schema_version":   "1.0",
		"incident_id":      hdr.IncidentID,
		"opening_event_id": hdr.OpeningEventID,
		"status":           "failed",
		"failure_reason":   "timeout",
		"attempts": map[string]any{
			"evidence_fetches": 0, "model_attempts": 1, "validation_retries": 0,
			"model_requests_initiated": 1, "model_responses_completed": 0,
		},
		"proposal": nil,
	})
	tr, err := ValidateFrozenResult(timeoutRaw, hdr, digest)
	if err != nil || tr.Status != StatusTimedOut {
		t.Fatalf("timeout mapping: status=%v err=%v", tr.Status, err)
	}

	provRaw, _ := json.Marshal(map[string]any{
		"schema_version":   "1.0",
		"incident_id":      hdr.IncidentID,
		"opening_event_id": hdr.OpeningEventID,
		"status":           "failed",
		"failure_reason":   "provider_error",
		"attempts": map[string]any{
			"evidence_fetches": 0, "model_attempts": 1, "validation_retries": 0,
			"model_requests_initiated": 1, "model_responses_completed": 0,
		},
	})
	pr, err := ValidateFrozenResult(provRaw, hdr, digest)
	if err != nil || pr.Status != StatusUncertain {
		t.Fatalf("provider_error mapping: status=%v err=%v", pr.Status, err)
	}
}
