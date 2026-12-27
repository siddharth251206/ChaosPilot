export type IncidentStatus =
  | "OPEN"
  | "INVESTIGATING"
  | "RECOVERY_PENDING"
  | "RECOVERING"
  | "VERIFYING"
  | "RESOLVED"
  | "ESCALATED";

export const ALL_INCIDENT_STATUSES: IncidentStatus[] = [
  "OPEN",
  "INVESTIGATING",
  "RECOVERY_PENDING",
  "RECOVERING",
  "VERIFYING",
  "RESOLVED",
  "ESCALATED",
];

export interface ReadyResponse {
  status: string;
}

export interface IncidentSummary {
  schema_version: string;
  incident_id: string;
  service: string;
  status: IncidentStatus;
  opened_at: string;
  updated_at: string;
  resolved_at?: string | null;
  escalated_at?: string | null;
  version: number;
  active_anomaly_count: number;
  total_anomaly_count: number;
}

export interface IncidentsListResponse {
  schema_version: string;
  items: IncidentSummary[];
  limit: number;
  next_cursor?: string;
}

export interface IncidentDetail {
  schema_version: string;
  incident_id: string;
  service: string;
  status: IncidentStatus;
  opened_at: string;
  updated_at: string;
  resolved_at?: string | null;
  escalated_at?: string | null;
  escalation_reason?: string;
  trigger_event_ids: string[];
  version: number;
}

export interface IncidentDetailResponse {
  schema_version: string;
  incident: IncidentDetail;
}

export interface AnomalyEpisode {
  incident_id: string;
  rule_id: string;
  opening_event_id: string;
  clearing_event_id?: string | null;
  opened_at: string;
  cleared_at?: string | null;
}

export interface AnomaliesListResponse {
  schema_version: string;
  incident_id: string;
  items: AnomalyEpisode[];
  limit: number;
  next_cursor?: string;
}

export interface AuditEvent {
  event_id: string;
  incident_id: string;
  event_type: string;
  source_anomaly_event_id?: string | null;
  recorded_at: string;
  payload: Record<string, unknown>;
}

export interface EventsListResponse {
  schema_version: string;
  incident_id: string;
  items: AuditEvent[];
  limit: number;
  next_cursor?: string;
}

export interface EvidenceCitation {
  citation_id: string;
  query_id: string;
  referenced_value: number | null;
  referenced_status: string;
  referenced_timestamp: string;
  observation_summary: string;
}

export interface RcaProposal {
  schema_version: string;
  incident_id: string;
  opening_event_id: string;
  snapshot_id: string;
  evidence_content_digest: string;
  assessment_status: string;
  affected_component: string;
  dependency_path: string[];
  root_cause_summary: string;
  confidence: {
    score: number;
    rationale: string;
    is_calibrated_probability: boolean;
  };
  evidence_citations: EvidenceCitation[];
  alternative_hypotheses: Array<{
    summary: string;
    why_not_primary: string;
  }>;
  uncertainty_notes: string[];
  recommended_action: {
    action_type: string;
    target_component: string;
    rationale: string;
  };
}

export interface InvestigationTelemetry {
  evidence_fetches: number | null;
  model_requests_initiated: number | null;
  model_responses_completed: number | null;
  validation_retries: number | null;
  prompt_tokens: number | null;
  output_tokens: number | null;
  total_tokens: number | null;
  duration_ms: number | null;
}

export interface InvestigationDTO {
  schema_version: string;
  investigation_id: string;
  incident_id: string;
  opening_event_id: string;
  logical_scope_key: string;
  revision: number;
  previous_investigation_id?: string;
  attempt_number: number;
  authorization_reason?: string;
  status: string;
  snapshot_id: string;
  evidence_content_digest: string;
  frozen_context_digest: string;
  preparation_completed_at: string;
  prompt_version: string;
  provider_name: string;
  configured_model: string;
  execution_config_digest: string;
  model_version?: string;
  finish_reason?: string;
  telemetry: InvestigationTelemetry;
  failure_reason?: string;
  error_detail?: string;
  proposal_payload?: RcaProposal;
  uncertainty_notes: string[];
  requested_at: string;
  started_at?: string | null;
  completed_at?: string | null;
  updated_at: string;
  version: number;
}

export interface InvestigationsListResponse {
  schema_version: string;
  incident_id: string;
  items: InvestigationDTO[];
  limit: number;
  next_cursor?: string;
}

export interface NullableDurationMS {
  value_ms: number | null;
  unavailable_reason?: string | null;
}

export interface NullableTimestamp {
  value: string | null;
  unavailable_reason?: string | null;
}

export interface ReliabilityDispatchEntry {
  job_id: string;
  status: string;
  reason?: string | null;
  investigation_id?: string | null;
  enqueued_at: string;
  claimed_at?: string | null;
  completed_at?: string | null;
  queue_wait_ms: NullableDurationMS;
  total_dispatch_ms: NullableDurationMS;
  reserved_model_attempts: number;
  consumed_model_attempts: number | null;
}

export interface ReliabilityInvestigationEntry {
  investigation_id: string;
  revision: number;
  previous_investigation_id?: string | null;
  dispatch_mode: "automatic" | "manual" | "unknown";
  status: string;
  failure_reason?: string | null;
  configured_model: string;
  model_version?: string | null;
  requested_at: string;
  started_at?: string | null;
  completed_at?: string | null;
  model_workflow_duration_ms: NullableDurationMS;
  wall_clock_duration_ms: NullableDurationMS;
  started_to_completed_ms: NullableDurationMS;
  model_requests_initiated: number | null;
  model_responses_completed: number | null;
  validation_retries: number | null;
  evidence_fetches: number | null;
  prompt_tokens: number | null;
  output_tokens: number | null;
  total_tokens: number | null;
  dispatch: ReliabilityDispatchEntry | null;
}

export interface ReliabilityVerificationEntry {
  verification_id: string;
  status: string;
  started_at: string;
  measurement_starts_at: string;
  completed_at?: string | null;
  duration_ms: NullableDurationMS;
  total_observations: number;
  consecutive_healthy: number;
  consecutive_unhealthy: number;
  outcome_reason?: string | null;
  incident_resolved_at: string | null;
  incident_resolution_reason: string | null;
}

export interface ReliabilityRecoveryEntry {
  action_id: string;
  investigation_id: string;
  policy_decision_id: string;
  authorization_outcome: string;
  action_type: string;
  target_component: string;
  status: string;
  authorized_at: string;
  execution_started_at?: string | null;
  execution_completed_at?: string | null;
  execution_duration_ms: NullableDurationMS;
  execution_outcome?: string | null;
  recovery_verification_status: string;
  verification: ReliabilityVerificationEntry | null;
}

export interface ReliabilityReport {
  schema_version: string;
  generated_at: string;
  snapshot_isolation: string;
  incident: {
    incident_id: string;
    service: string;
    status: IncidentStatus;
    opened_at: string;
    updated_at: string;
    resolved_at?: string | null;
    escalated_at?: string | null;
    version: number;
  };
  anomaly: {
    opening_event_id: string;
    rule_id: string;
    first_observed_at: string | null;
    confirmed_at: string;
    breach_confirmation_ms: NullableDurationMS;
    cleared_at: string | null;
    clearing_event_id: string | null;
    active_duration_ms: NullableDurationMS;
  };
  investigations: ReliabilityInvestigationEntry[];
  unlinked_dispatch_jobs: ReliabilityDispatchEntry[];
  unmatched_linked_dispatch_jobs: ReliabilityDispatchEntry[];
  recoveries: ReliabilityRecoveryEntry[];
  external_ground_truth: {
    fault_injected_at: NullableTimestamp;
    ttd_ms: NullableDurationMS;
    ttr_ms: NullableDurationMS;
    mttd_ms: NullableDurationMS;
    mttr_ms: NullableDurationMS;
  };
  truncated: boolean;
  truncation: {
    investigations: boolean;
    dispatch_jobs: boolean;
    recoveries: boolean;
  };
  disclaimers: string[];
}

export interface EvidenceMetricSample {
  timestamp: string;
  value: number | null;
  raw_value: string;
  quality: string;
}

export interface EvidenceMetricSeries {
  citation_id?: string;
  query_id: string;
  service: string;
  dependency?: string;
  outcome?: string;
  unit: string;
  status: string;
  samples: EvidenceMetricSample[];
}

export interface EvidenceSnapshot {
  schema_version: string;
  snapshot_id: string;
  incident_id: string;
  opening_event_id: string;
  collected_at: string;
  coverage_status: string;
  coverage_note?: string;
  window: {
    start: string;
    end: string;
    step_seconds: number;
    duration_seconds: number;
    rate_window_seconds: number;
    anchor_source: string;
  };
  configured_topology: {
    source: string;
    services: string[];
    edges: Array<{
      from_service: string;
      to_service: string;
      dependency: string;
      operation: string;
      protocol: string;
      relation_type: string;
    }>;
  };
  metric_evidence: EvidenceMetricSeries[];
  missing_evidence: Array<{
    category: string;
    target: string;
    status: string;
    detail: string;
  }>;
  disclaimers: string[];
}

export interface RecoveryActionDTO {
  action_id: string;
  incident_id: string;
  opening_event_id: string;
  investigation_id: string;
  policy_decision_id: string;
  authorization_outcome: string;
  action_type: string;
  target_component: string;
  status: string;
  blast_radius: number;
  approval_id?: string | null;
  approved_by?: string | null;
  approved_at?: string | null;
  authorized_at: string;
  execution_started_at?: string | null;
  completed_at?: string | null;
  execution_outcome?: string | null;
  recovery_verification_status: string;
  reason_codes: string[];
}

export interface RecoveryVerificationDetail {
  verification: {
    verification_id: string;
    status: string;
    total_observations: number;
    consecutive_healthy: number;
    consecutive_unhealthy: number;
    outcome_reason?: string | null;
    started_at: string;
    measurement_starts_at: string;
    completed_at?: string | null;
  };
  observations: Array<{
    observation_id: string;
    eval_time: string;
    classification: string;
    reason_codes: string[];
    measured_values: Record<string, unknown>;
  }>;
}

export type ApiResult<T> =
  | { ok: true; data: T }
  | { ok: false; kind: "disconnected" | "disabled" | "not_found" | "error"; status?: number; message: string };
