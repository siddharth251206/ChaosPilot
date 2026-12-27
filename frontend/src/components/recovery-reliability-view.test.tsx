import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { RecoveryReliabilityView } from "./recovery-reliability-view";
import type { ReliabilityReport } from "@/lib/types";

const exp019Fixture: ReliabilityReport = {
  schema_version: "chaospilot.reliability-report.v1",
  generated_at: "2026-12-26T18:00:00Z",
  snapshot_isolation: "repeatable_read",
  incident: {
    incident_id: "inc-ceecf6d702b7435874fe2769cdadbaa2",
    service: "order-service",
    status: "RESOLVED",
    opened_at: "2026-12-20T19:12:18Z",
    updated_at: "2026-12-23T17:59:29Z",
    resolved_at: "2026-12-23T17:59:29.187252Z",
    version: 23,
  },
  anomaly: {
    opening_event_id: "anom-9bd837d2899ccb6ac1ec8cd98e069a9c9f74c9c51304ea151b1da357eb52ee9a",
    rule_id: "http_p95_latency",
    first_observed_at: "2026-12-23T17:50:00Z",
    confirmed_at: "2026-12-23T17:50:10Z",
    breach_confirmation_ms: { value_ms: 10000 },
    cleared_at: "2026-12-23T17:59:20Z",
    clearing_event_id: "anom-clear-1",
    active_duration_ms: { value_ms: 550000 },
  },
  investigations: [],
  unlinked_dispatch_jobs: [],
  unmatched_linked_dispatch_jobs: [],
  recoveries: [
    {
      action_id: "ract-40ce2c230d32f8385b477c068d3acb36",
      investigation_id: "inv-fe97af43ce7ba3e858f1ec4648685667",
      policy_decision_id: "pdec-5b96389967738805c6ae1aa24b252567",
      authorization_outcome: "ALLOW",
      action_type: "remove_managed_latency_toxic",
      target_component: "payment-service",
      status: "COMPLETED",
      authorized_at: "2026-12-23T17:58:18.856931Z",
      execution_started_at: "2026-12-23T17:58:18.892567Z",
      execution_completed_at: "2026-12-23T17:58:18.912414Z",
      execution_duration_ms: { value_ms: 19.847 },
      execution_outcome: "confirmed_removed",
      recovery_verification_status: "VERIFIED_RECOVERED",
      verification: {
        verification_id: "rver-861322637dcf22ad1ecc94f218a8d0e7",
        status: "VERIFIED_RECOVERED",
        started_at: "2026-12-23T17:58:18.912414Z",
        measurement_starts_at: "2026-12-23T17:59:18.912414Z",
        completed_at: "2026-12-23T17:59:29.187252Z",
        duration_ms: { value_ms: 70274.838 },
        total_observations: 15,
        consecutive_healthy: 3,
        consecutive_unhealthy: 0,
        outcome_reason: "sustained_healthy_recovery_verified",
        incident_resolved_at: null,
        incident_resolution_reason: "causal_resolution_linkage_not_persisted",
      },
    },
  ],
  external_ground_truth: {
    fault_injected_at: { value: null, unavailable_reason: "external_ground_truth_not_stored" },
    ttd_ms: { value_ms: null, unavailable_reason: "external_ground_truth_not_stored" },
    ttr_ms: { value_ms: null, unavailable_reason: "external_ground_truth_not_stored" },
    mttd_ms: { value_ms: null, unavailable_reason: "single_episode_report" },
    mttr_ms: { value_ms: null, unavailable_reason: "single_episode_report" },
  },
  truncated: false,
  truncation: { investigations: false, dispatch_jobs: false, recoveries: false },
  disclaimers: ["Breach confirmation time is not external fault TTD."],
};

describe("RecoveryReliabilityView", () => {
  it("renders four distinct milestones, unavailable ground truth, and HTTP 503 note cleanly", () => {
    render(
      <RecoveryReliabilityView
        reliability={exp019Fixture}
        recoveryActions={[]}
        recoveryApiDisabledNote="recovery persistence is disabled (HTTP 503)."
        verificationByAction={{}}
      />,
    );

    expect(screen.getByText("1. Anomaly Cleared")).toBeInTheDocument();
    expect(screen.getByText("2. Actuator Completed")).toBeInTheDocument();
    expect(screen.getByText("3. Verified Recovery")).toBeInTheDocument();
    expect(screen.getByText("4. Incident Resolved")).toBeInTheDocument();
    expect(screen.getByText("Detailed recovery endpoint disabled")).toBeInTheDocument();
    expect(screen.getByText(/Null \(not persisted\)/i)).toBeInTheDocument();
    expect(screen.getByText(/causal resolution linkage not persisted/i)).toBeInTheDocument();
    expect(screen.getAllByText("Unavailable").length).toBeGreaterThanOrEqual(3);
    expect(screen.getByText("19.8 ms")).toBeInTheDocument();
    expect(screen.getByText("70.27 s")).toBeInTheDocument();
  });
});
