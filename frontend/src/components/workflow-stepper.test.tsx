import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { WorkflowStepper } from "./workflow-stepper";
import type { ReliabilityReport } from "@/lib/types";

const diagOnlyReport: ReliabilityReport = {
  schema_version: "chaospilot.reliability-report.v1",
  generated_at: "2026-12-27T00:00:00Z",
  snapshot_isolation: "repeatable_read",
  incident: {
    incident_id: "inc-1",
    service: "order-service",
    status: "OPEN",
    opened_at: "2026-12-24T16:55:00Z",
    updated_at: "2026-12-24T17:00:00Z",
    version: 3,
  },
  anomaly: {
    opening_event_id: "anom-1",
    rule_id: "http_p95_latency",
    first_observed_at: "2026-12-24T16:55:50Z",
    confirmed_at: "2026-12-24T16:56:00Z",
    breach_confirmation_ms: { value_ms: 10000 },
    cleared_at: null,
    clearing_event_id: null,
    active_duration_ms: { value_ms: null, unavailable_reason: "not_cleared" },
  },
  investigations: [
    {
      investigation_id: "inv-1",
      revision: 1,
      dispatch_mode: "automatic",
      status: "COMPLETED",
      configured_model: "gemini-3.1-flash-lite",
      requested_at: "2026-12-24T16:56:01Z",
      model_workflow_duration_ms: { value_ms: 5963.847 },
      wall_clock_duration_ms: { value_ms: 5984.368 },
      started_to_completed_ms: { value_ms: 5972.778 },
      model_requests_initiated: 1,
      model_responses_completed: 1,
      validation_retries: 0,
      evidence_fetches: 0,
      prompt_tokens: 22199,
      output_tokens: 1192,
      total_tokens: 23391,
      dispatch: null,
    },
  ],
  unlinked_dispatch_jobs: [],
  unmatched_linked_dispatch_jobs: [],
  recoveries: [],
  external_ground_truth: {
    fault_injected_at: { value: null },
    ttd_ms: { value_ms: null },
    ttr_ms: { value_ms: null },
    mttd_ms: { value_ms: null },
    mttr_ms: { value_ms: null },
  },
  truncated: false,
  truncation: { investigations: false, dispatch_jobs: false, recoveries: false },
  disclaimers: [],
};

describe("WorkflowStepper", () => {
  it("distinguishes executed investigation from non-executed recovery stages", () => {
    render(<WorkflowStepper reliability={diagOnlyReport} />);
    expect(screen.getByText("1. Detected")).toBeInTheDocument();
    expect(screen.getByText("COMPLETED (gemini-3.1-flash-lite)")).toBeInTheDocument();
    expect(screen.getAllByText("Not executed")).toHaveLength(3);
    expect(screen.getByText("Current: OPEN")).toBeInTheDocument();
  });
});
