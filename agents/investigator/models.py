"""Strict Pydantic v2 models mirroring contracts/*.v1.schema.json.

All timestamps are preserved verbatim as validated UTC RFC3339/RFC3339Nano strings
so Python datetime's microsecond precision never silently alters identity or cutoffs.
"""

from __future__ import annotations

import calendar
import math
import re
from typing import Any, Literal

from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator

SCHEMA_VERSION_V1 = "1.0"

INCIDENT_ID_RE = re.compile(r"^inc-[0-9a-zA-Z_-]{8,128}$")
ANOMALY_EVENT_ID_RE = re.compile(r"^anom-[0-9a-f]{64}$")
SNAPSHOT_ID_RE = re.compile(r"^evid-[0-9a-f]{64}$")
CITATION_ID_RE = re.compile(r"^cit-[0-9a-f]{64}$")
DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")
RFC3339_UTC_RE = re.compile(
    r"^(?P<year>\d{4})-(?P<month>\d{2})-(?P<day>\d{2})T"
    r"(?P<hour>\d{2}):(?P<minute>\d{2}):(?P<second>\d{2})"
    r"(?:\.(?P<frac>\d{1,9}))?Z$"
)


def parse_rfc3339_ns(ts: str) -> int:
    """Strictly parse a UTC RFC3339/RFC3339Nano timestamp into exact integer epoch nanoseconds."""
    m = RFC3339_UTC_RE.match(ts)
    if not m:
        raise ValueError(f"invalid UTC RFC3339Nano timestamp: {ts!r}")
    year = int(m.group("year"))
    month = int(m.group("month"))
    day = int(m.group("day"))
    hour = int(m.group("hour"))
    minute = int(m.group("minute"))
    second = int(m.group("second"))
    frac = (m.group("frac") or "").ljust(9, "0")
    try:
        epoch_sec = calendar.timegm((year, month, day, hour, minute, second, 0, 0, 0))
    except (ValueError, OverflowError) as exc:
        raise ValueError(f"invalid calendar timestamp: {ts!r}") from exc
    return epoch_sec * 1_000_000_000 + int(frac)


def _check_finite(v: float | None) -> float | None:
    if v is not None and not math.isfinite(v):
        raise ValueError("numeric value must be finite")
    return v


def _check_rfc3339(v: str) -> str:
    parse_rfc3339_ns(v)
    return v


class StrictModel(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, allow_inf_nan=False)


# --- Evidence Snapshot Models (read from Go control plane) ---


class EvidenceWindow(StrictModel):
    start: str
    end: str
    step_seconds: int = Field(ge=1)
    duration_seconds: int = Field(ge=1)
    rate_window_seconds: int = Field(ge=1)
    anchor_source: Literal["opening_event_confirmed_at"]

    _v_start = field_validator("start")(_check_rfc3339)
    _v_end = field_validator("end")(_check_rfc3339)

    @model_validator(mode="after")
    def check_order(self) -> EvidenceWindow:
        if parse_rfc3339_ns(self.end) < parse_rfc3339_ns(self.start):
            raise ValueError("window.end must not precede window.start")
        return self


class HistoricalOpeningEvent(StrictModel):
    event_id: str = Field(pattern=ANOMALY_EVENT_ID_RE.pattern)
    service: str = Field(min_length=1, max_length=128)
    rule_id: Literal["availability", "http_error_ratio_5xx", "http_p95_latency"]
    first_observed_at: str
    confirmed_at: str
    observed: float | None = None
    threshold: float
    unit: Literal["bool_0_1", "ratio_0_1", "seconds"]
    consecutive_count: int = Field(ge=1)
    reason: str = Field(min_length=1, max_length=128)
    message: str | None = Field(default=None, max_length=512)

    _v_first = field_validator("first_observed_at")(_check_rfc3339)
    _v_conf = field_validator("confirmed_at")(_check_rfc3339)
    _v_obs = field_validator("observed")(_check_finite)
    _v_thr = field_validator("threshold")(_check_finite)


class CurrentIncidentMetadata(StrictModel):
    is_historical_snapshot: Literal[False]
    current_status: Literal[
        "OPEN",
        "INVESTIGATING",
        "RECOVERY_PENDING",
        "RECOVERING",
        "VERIFYING",
        "RESOLVED",
        "ESCALATED",
    ]
    current_version: int = Field(ge=1)
    current_updated_at: str
    current_resolved_at: str | None = None
    current_escalated_at: str | None = None
    note: str = Field(min_length=1, max_length=512)

    _v_upd = field_validator("current_updated_at")(_check_rfc3339)

    @field_validator("current_resolved_at", "current_escalated_at")
    @classmethod
    def check_opt_ts(cls, v: str | None) -> str | None:
        return _check_rfc3339(v) if v is not None else None


class IncidentContextModel(StrictModel):
    historical_opening_event: HistoricalOpeningEvent
    current_metadata: CurrentIncidentMetadata


class TopologyEdge(StrictModel):
    from_service: str = Field(min_length=1, max_length=128)
    to_service: str = Field(min_length=1, max_length=128)
    dependency: str = Field(min_length=1, max_length=128)
    operation: str = Field(min_length=1, max_length=128)
    protocol: Literal["http_json"]
    relation_type: Literal["configured_dependency"]


class ConfiguredTopology(StrictModel):
    source: Literal["static_configuration"]
    services: list[str] = Field(min_length=1)
    edges: list[TopologyEdge]


class SnapshotEventItem(StrictModel):
    event_id: str = Field(min_length=1, max_length=128)
    event_type: str = Field(min_length=1, max_length=64)
    source_anomaly_event_id: str | None = Field(default=None, pattern=ANOMALY_EVENT_ID_RE.pattern)
    recorded_at: str
    payload: dict[str, Any]

    _v_rec = field_validator("recorded_at")(_check_rfc3339)


class EventsSection(StrictModel):
    cutoff_at: str
    inclusion_rule: str = Field(min_length=1, max_length=256)
    truncated: bool
    prior_background_events: list[SnapshotEventItem] | None = None
    items: list[SnapshotEventItem]

    _v_cut = field_validator("cutoff_at")(_check_rfc3339)


class SamplePoint(StrictModel):
    timestamp: str
    value: float | None = None
    raw_value: str
    quality: Literal["valid", "non_finite", "invalid_domain"]

    _v_ts = field_validator("timestamp")(_check_rfc3339)
    _v_val = field_validator("value")(_check_finite)


class SeriesSummary(StrictModel):
    sample_count: int = Field(ge=1)
    valid_count: int = Field(ge=1)
    non_finite_count: int = Field(ge=0)
    invalid_domain_count: int = Field(ge=0)
    min: float
    max: float
    mean: float
    first_value: float
    last_value: float
    first_timestamp: str
    last_timestamp: str

    _v_fts = field_validator("first_timestamp")(_check_rfc3339)
    _v_lts = field_validator("last_timestamp")(_check_rfc3339)


class MetricEvidenceItem(StrictModel):
    citation_id: str = Field(pattern=CITATION_ID_RE.pattern)
    query_id: str = Field(min_length=1, max_length=64)
    promql: str = Field(min_length=1, max_length=1024)
    category: Literal[
        "availability",
        "request_rate",
        "error_ratio",
        "latency_p95",
        "dependency_outcome_rate",
        "dependency_latency_p95",
    ]
    service: str = Field(min_length=1, max_length=128)
    dependency: str | None = Field(default=None, max_length=128)
    operation: str | None = Field(default=None, max_length=128)
    outcome: str | None = Field(default=None, max_length=64)
    labels: dict[str, str]
    unit: Literal[
        "bool_0_1",
        "requests_per_second",
        "ratio_0_1",
        "seconds",
        "ops_per_second",
    ]
    status: Literal[
        "valid",
        "missing",
        "non_finite",
        "partial",
        "query_error",
        "invalid_domain",
        "ambiguous",
    ]
    provenance: Literal["observed_fact", "derived_metric_summary"]
    summary: SeriesSummary | None = None
    samples: list[SamplePoint]
    error: str | None = Field(default=None, max_length=512)


class MissingEvidenceItem(StrictModel):
    category: str = Field(min_length=1, max_length=64)
    target: str = Field(min_length=1, max_length=256)
    status: Literal[
        "missing",
        "non_finite",
        "partial",
        "query_error",
        "invalid_domain",
        "ambiguous",
        "deferred",
    ]
    detail: str = Field(min_length=1, max_length=512)


class EvidenceLimits(StrictModel):
    max_concurrency: int = Field(ge=1)
    max_samples_per_series: int = Field(ge=1)
    max_series_per_query: int = Field(ge=1)
    query_timeout_seconds: float = Field(gt=0)
    collection_timeout_seconds: float = Field(gt=0)
    max_window_seconds: int = Field(ge=1)


class EvidenceSnapshot(StrictModel):
    schema_version: Literal["1.0"]
    snapshot_id: str = Field(pattern=SNAPSHOT_ID_RE.pattern)
    incident_id: str = Field(pattern=INCIDENT_ID_RE.pattern)
    opening_event_id: str = Field(pattern=ANOMALY_EVENT_ID_RE.pattern)
    collected_at: str
    coverage_status: Literal["complete", "partial", "unavailable"]
    coverage_note: str = Field(min_length=1, max_length=512)
    window: EvidenceWindow
    incident_context: IncidentContextModel
    configured_topology: ConfiguredTopology
    events: EventsSection
    metric_evidence: list[MetricEvidenceItem]
    missing_evidence: list[MissingEvidenceItem]
    warnings: list[str] | None = None
    query_errors: dict[str, str] | None = None
    limits: EvidenceLimits
    disclaimers: list[str] = Field(min_length=1)

    _v_col = field_validator("collected_at")(_check_rfc3339)


# --- Investigation Request & RCA Proposal Contracts (Phase 8.2) ---


class InvestigationRequest(StrictModel):
    schema_version: Literal["1.0"]
    incident_id: str = Field(pattern=INCIDENT_ID_RE.pattern)
    opening_event_id: str = Field(pattern=ANOMALY_EVENT_ID_RE.pattern)
    mode: Literal["prepare_only"] = "prepare_only"


class ConfidenceScore(StrictModel):
    score: float = Field(ge=0.0, le=1.0)
    is_calibrated_probability: Literal[False] = False
    rationale: str = Field(min_length=1, max_length=512)


class EvidenceCitation(StrictModel):
    citation_id: str = Field(pattern=CITATION_ID_RE.pattern)
    query_id: Literal[
        "availability",
        "request_rate",
        "error_ratio_5xx",
        "http_p95_latency",
        "dependency_p95_latency",
        "dependency_outcome_rates",
    ]
    observation_summary: str = Field(min_length=1, max_length=512)
    referenced_status: Literal[
        "valid",
        "missing",
        "non_finite",
        "partial",
        "query_error",
        "invalid_domain",
        "ambiguous",
    ]
    referenced_value: float | None = None
    referenced_timestamp: str | None = None

    _v_rv = field_validator("referenced_value")(_check_finite)

    @field_validator("referenced_timestamp")
    @classmethod
    def check_opt_ref_ts(cls, v: str | None) -> str | None:
        return _check_rfc3339(v) if v is not None else None


class AlternativeHypothesis(StrictModel):
    summary: str = Field(min_length=1, max_length=512)
    why_not_primary: str = Field(min_length=1, max_length=512)


class RecoveryRecommendation(StrictModel):
    action_type: Literal[
        "no_action_escalate",
        "observe_and_verify",
        "investigate_dependency",
        "restart_service",
        "enable_circuit_breaker",
    ]
    target_component: Literal["order-service", "payment-service", "none"]
    rationale: str = Field(min_length=1, max_length=512)


class RCAProposal(StrictModel):
    schema_version: Literal["1.0"]
    incident_id: str = Field(pattern=INCIDENT_ID_RE.pattern)
    opening_event_id: str = Field(pattern=ANOMALY_EVENT_ID_RE.pattern)
    snapshot_id: str = Field(pattern=SNAPSHOT_ID_RE.pattern)
    evidence_content_digest: str = Field(pattern=DIGEST_RE.pattern)
    assessment_status: Literal[
        "supported_hypothesis",
        "inconclusive",
        "insufficient_evidence",
    ]
    root_cause_summary: str = Field(min_length=1, max_length=1024)
    affected_component: Literal[
        "order-service",
        "payment-service",
        "order-service->payment-service",
        "unknown",
    ]
    dependency_path: list[Literal["order-service", "payment-service"]] = Field(max_length=4)
    confidence: ConfidenceScore
    evidence_citations: list[EvidenceCitation] = Field(max_length=32)
    alternative_hypotheses: list[AlternativeHypothesis] = Field(max_length=8)
    uncertainty_notes: list[str] = Field(max_length=16)
    recommended_action: RecoveryRecommendation

    @model_validator(mode="after")
    def check_assessment_invariants(self) -> RCAProposal:
        if self.assessment_status == "supported_hypothesis" and len(self.evidence_citations) < 1:
            raise ValueError("supported_hypothesis requires at least one evidence citation")
        if (
            self.assessment_status == "insufficient_evidence"
            and self.recommended_action.action_type != "no_action_escalate"
        ):
            raise ValueError("insufficient_evidence must recommend no_action_escalate")
        return self


FailureReason = Literal[
    "investigator_not_configured",
    "evidence_not_found",
    "evidence_bad_request",
    "evidence_unavailable",
    "evidence_validation_failed",
    "insufficient_evidence",
    "malformed_output",
    "validation_failed",
    "provider_error",
    "provider_refusal",
    "output_truncated",
    "timeout",
    "budget_exhausted",
    "canceled",
]


class InvestigationExecutionRequest(StrictModel):
    schema_version: Literal["1.0"] = SCHEMA_VERSION_V1
    incident_id: str = Field(pattern=INCIDENT_ID_RE.pattern)
    opening_event_id: str = Field(pattern=ANOMALY_EVENT_ID_RE.pattern)
    mode: Literal["investigate"] = "investigate"


class FrozenInvestigationExecutionRequest(StrictModel):
    schema_version: Literal["1.0"] = SCHEMA_VERSION_V1
    incident_id: str = Field(pattern=INCIDENT_ID_RE.pattern)
    opening_event_id: str = Field(pattern=ANOMALY_EVENT_ID_RE.pattern)
    snapshot_id: str = Field(pattern=SNAPSHOT_ID_RE.pattern)
    evidence_content_digest: str = Field(pattern=DIGEST_RE.pattern)
    frozen_context_json: str = Field(min_length=2, max_length=262144)
    prompt_version: str = Field(min_length=1, max_length=64)
    provider_name: str = Field(min_length=1, max_length=64)
    configured_model: str = Field(min_length=1, max_length=128)
    mode: Literal["execute_frozen"] = "execute_frozen"


class InvestigationAttempts(StrictModel):
    evidence_fetches: int = Field(ge=0)
    model_attempts: int = Field(ge=0)
    validation_retries: int = Field(ge=0)
    model_requests_initiated: int | None = Field(default=None, ge=0)
    model_responses_completed: int | None = Field(default=None, ge=0)


class UsageMetadataModel(StrictModel):
    prompt_tokens: int | None = Field(default=None, ge=0)
    output_tokens: int | None = Field(default=None, ge=0)
    thought_tokens: int | None = Field(default=None, ge=0)
    cached_tokens: int | None = Field(default=None, ge=0)
    total_tokens: int | None = Field(default=None, ge=0)


class InvestigationTelemetry(StrictModel):
    prompt_version: str
    provider_name: str | None = None
    configured_model: str | None = None
    model_version: str | None = None
    finish_reason: str | None = None
    duration_ms: float = Field(ge=0)
    provider_outcome: str
    validation_outcome: str
    usage: UsageMetadataModel | None = None


class InvestigationResult(StrictModel):
    schema_version: Literal["1.0"] = SCHEMA_VERSION_V1
    incident_id: str = Field(pattern=INCIDENT_ID_RE.pattern)
    opening_event_id: str = Field(pattern=ANOMALY_EVENT_ID_RE.pattern)
    status: Literal["completed", "insufficient_evidence", "failed"]
    failure_reason: FailureReason | None = None
    error_detail: str | None = Field(default=None, max_length=1024)
    snapshot_id: str | None = Field(default=None, pattern=SNAPSHOT_ID_RE.pattern)
    evidence_content_digest: str | None = Field(default=None, pattern=DIGEST_RE.pattern)
    coverage_status: Literal["complete", "partial", "unavailable"] | None = None
    data_sufficiency: Literal["sufficient", "partial", "insufficient"] | None = None
    attempts: InvestigationAttempts
    proposal: RCAProposal | None = None
    uncertainty_notes: list[str] = Field(default_factory=list)
    telemetry: InvestigationTelemetry | None = None

    @model_validator(mode="after")
    def check_result_invariants(self) -> InvestigationResult:
        if self.status == "completed":
            if self.proposal is None or self.snapshot_id is None or self.evidence_content_digest is None:
                raise ValueError(
                    "completed result requires proposal, snapshot_id, and evidence_content_digest"
                )
            if self.failure_reason is not None:
                raise ValueError("completed result must not set failure_reason")
        else:
            if self.failure_reason is None:
                raise ValueError("non-completed result requires failure_reason")
            if self.proposal is not None:
                raise ValueError("non-completed result must not contain a proposal")
        return self
