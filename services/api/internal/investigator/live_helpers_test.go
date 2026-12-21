package investigator_test

import (
	"crypto/sha256"
	"encoding/hex"
)

func hexSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validResult(incID, openID, snapID, citID, digest string) map[string]any {
	return map[string]any{
		"schema_version":          "1.0",
		"incident_id":             incID,
		"opening_event_id":        openID,
		"status":                  "completed",
		"snapshot_id":             snapID,
		"evidence_content_digest": digest,
		"attempts": map[string]any{
			"evidence_fetches": 0, "model_attempts": 1, "validation_retries": 0,
			"model_requests_initiated": 1, "model_responses_completed": 1,
		},
		"proposal": map[string]any{
			"schema_version":          "1.0",
			"incident_id":             incID,
			"opening_event_id":        openID,
			"snapshot_id":             snapID,
			"evidence_content_digest": digest,
			"assessment_status":       "supported_hypothesis",
			"root_cause_summary":      "Live integration test latency hypothesis.",
			"affected_component":      "order-service->payment-service",
			"dependency_path":         []string{"order-service", "payment-service"},
			"confidence":              map[string]any{"score": 0.65, "is_calibrated_probability": false, "rationale": "Test heuristic"},
			"evidence_citations": []map[string]any{
				{
					"citation_id": citID, "query_id": "http_p95_latency", "observation_summary": "p95 elevated",
					"referenced_status": "valid", "referenced_value": 1.351923076923077, "referenced_timestamp": "2026-12-21T14:00:10Z",
				},
			},
			"alternative_hypotheses": []map[string]any{{"summary": "Local CPU", "why_not_primary": "No local saturation"}},
			"uncertainty_notes":      []string{"Raw logs deferred."},
			"recommended_action":     map[string]any{"action_type": "investigate_dependency", "target_component": "payment-service", "rationale": "Inspect downstream payment latency."},
		},
		"uncertainty_notes": []string{"Raw logs deferred."},
		"telemetry":         map[string]any{"prompt_version": "rca-v1.0", "model_version": "fake-live-1", "finish_reason": "STOP", "duration_ms": 152.3},
	}
}
