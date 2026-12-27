import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { InvestigationView } from "./investigation-view";
import type { InvestigationDTO } from "@/lib/types";

const invFixture: InvestigationDTO = {
  schema_version: "chaospilot.investigation.v1",
  investigation_id: "inv-14dbf0e0708e97d333ca368c97fada31",
  incident_id: "inc-1c47777e2157a96e820af25331f040dc",
  opening_event_id: "anom-cefd44f7040c0bc9f2720112fa623246c47a44fc1501859f608ac31cd6c8ca15",
  logical_scope_key: "scope-1",
  revision: 1,
  attempt_number: 1,
  status: "COMPLETED",
  snapshot_id: "snap-1",
  evidence_content_digest: "sha256:abc",
  frozen_context_digest: "sha256:def",
  preparation_completed_at: "2026-12-23T18:00:00Z",
  prompt_version: "v1",
  provider_name: "gemini",
  configured_model: "gemini-3.1-flash-lite",
  execution_config_digest: "sha256:ghi",
  telemetry: {
    evidence_fetches: 0,
    model_requests_initiated: 1,
    model_responses_completed: 1,
    validation_retries: 0,
    prompt_tokens: 22199,
    output_tokens: 1192,
    total_tokens: 23391,
    duration_ms: 5963.847,
  },
  proposal_payload: {
    schema_version: "chaospilot.rca.v1",
    incident_id: "inc-1c47777e2157a96e820af25331f040dc",
    opening_event_id: "anom-cefd44f7040c0bc9f2720112fa623246c47a44fc1501859f608ac31cd6c8ca15",
    snapshot_id: "snap-1",
    evidence_content_digest: "sha256:abc",
    assessment_status: "supported_hypothesis",
    affected_component: "order-service->payment-service",
    dependency_path: ["order-service", "toxiproxy", "payment-service"],
    root_cause_summary: "Elevated latency between order-service and payment-service.",
    confidence: {
      score: 0.85,
      rationale: "Matches dependency p95 spike.",
      is_calibrated_probability: false,
    },
    evidence_citations: [
      {
        citation_id: "cit-1234567890abcdef",
        query_id: "dependency_p95_latency",
        referenced_value: 1.352,
        referenced_status: "valid",
        referenced_timestamp: "2026-12-23T18:00:00Z",
        observation_summary: "Dependency p95 spiked above 1s.",
      },
    ],
    alternative_hypotheses: [],
    uncertainty_notes: ["Proxy state was not observed directly."],
    recommended_action: {
      action_type: "inspect_network_latency",
      target_component: "toxiproxy",
      rationale: "Verify active network faults on payment-service proxy.",
    },
  },
  uncertainty_notes: [],
  requested_at: "2026-12-23T18:00:00Z",
  completed_at: "2026-12-23T18:00:06Z",
  updated_at: "2026-12-23T18:00:06Z",
  version: 2,
};

describe("InvestigationView", () => {
  it("labels confidence as uncalibrated and states hypotheses are not confirmed root causes", () => {
    render(
      <InvestigationView
        investigations={[invFixture]}
        reliability={null}
        evidence={null}
      />,
    );

    expect(screen.getByText(/LLM Score: 85% \(uncalibrated\)/i)).toBeInTheDocument();
    expect(screen.getByText(/is_calibrated_probability=false/i)).toBeInTheDocument();
    expect(screen.getByText(/confirmed root causes/i)).toBeInTheDocument();
    expect(screen.getByText("advisory only")).toBeInTheDocument();
    expect(screen.getByText("dependency_p95_latency")).toBeInTheDocument();
    expect(screen.getByText(/22,199 \/ 1,192 \/ 23,391/)).toBeInTheDocument();
  });
});
