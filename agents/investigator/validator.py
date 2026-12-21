"""Deterministic RCA proposal and citation validator.

IMPORTANT LIMITATION: Structurally valid citations bound to actual evidence IDs
and values do NOT prove a root-cause hypothesis is semantically correct. Semantic
RCA accuracy must be evaluated separately via offline replay benchmarks.
"""

from __future__ import annotations

import math
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from pydantic import ValidationError

from investigator.context_builder import InvestigationContextPayload
from investigator.evidence_client import DEFAULT_CONTRACTS_DIR, load_schema_validator
from investigator.models import EvidenceSnapshot, RCAProposal, parse_rfc3339_ns

UNSAFE_TEXT_RE = re.compile(
    r"(https?://|sudo\s|rm\s+-rf|curl\s|docker\s+exec|sh\s+-c|bash\s+-c)",
    re.IGNORECASE,
)

VALUE_TOLERANCE = 1e-6


class ProposalValidationError(Exception):
    """Raised when an RCA proposal fails schema, identity, citation, or safety validation."""


@dataclass(frozen=True)
class _MetricRef:
    citation_id: str
    query_id: str
    status: str
    summary_values: tuple[float, ...]
    summary_timestamps: tuple[str, ...]
    sample_values: tuple[float, ...]
    sample_timestamps: tuple[str, ...]
    has_summary: bool


def _validate_proposal_common(
    raw_proposal: dict[str, Any],
    *,
    incident_id: str,
    opening_event_id: str,
    snapshot_id: str,
    allowed_services: set[str],
    metrics_by_citation: dict[str, _MetricRef],
    expected_content_digest: str,
    contracts_dir: Path,
) -> RCAProposal:
    if not isinstance(raw_proposal, dict):
        raise ProposalValidationError("RCA proposal must be a JSON object")

    validator = load_schema_validator("rca-proposal.v1.schema.json", contracts_dir)
    schema_errors = list(validator.iter_errors(raw_proposal))
    if schema_errors:
        first = schema_errors[0]
        loc = ".".join(str(p) for p in first.path) or "<root>"
        raise ProposalValidationError(f"RCA schema validation failed at {loc}")

    try:
        proposal = RCAProposal.model_validate(raw_proposal)
    except ValidationError as exc:
        raise ProposalValidationError("RCA model validation failed") from exc

    if proposal.incident_id != incident_id:
        raise ProposalValidationError("proposal incident_id does not match snapshot")
    if proposal.opening_event_id != opening_event_id:
        raise ProposalValidationError("proposal opening_event_id does not match snapshot")
    if proposal.snapshot_id != snapshot_id:
        raise ProposalValidationError("proposal snapshot_id does not match snapshot")
    if proposal.evidence_content_digest != expected_content_digest:
        raise ProposalValidationError(
            "proposal evidence_content_digest does not match canonical input digest"
        )

    # Reject executable commands or arbitrary URLs inside recommendation rationale.
    if UNSAFE_TEXT_RE.search(proposal.recommended_action.rationale):
        raise ProposalValidationError(
            "recommended_action.rationale contains disallowed URL or shell command pattern"
        )

    # Reject unknown targets outside configured topology.
    allowed_targets = allowed_services | {"none"}
    if proposal.recommended_action.target_component not in allowed_targets:
        raise ProposalValidationError("recommended_action.target_component is not in configured topology")

    has_numeric_supporting_citation = False

    for cit in proposal.evidence_citations:
        actual = metrics_by_citation.get(cit.citation_id)
        if actual is None:
            raise ProposalValidationError(f"fabricated or unknown citation_id: {cit.citation_id}")
        if cit.query_id != actual.query_id:
            raise ProposalValidationError(f"citation query_id mismatch for {cit.citation_id}")
        if cit.referenced_status != actual.status:
            raise ProposalValidationError(f"citation referenced_status mismatch for {cit.citation_id}")

        if cit.referenced_value is not None:
            if not math.isfinite(cit.referenced_value):
                raise ProposalValidationError(f"non-finite referenced_value for {cit.citation_id}")
            allowed_vals = list(actual.summary_values) + list(actual.sample_values)
            if not allowed_vals:
                raise ProposalValidationError(
                    f"citation {cit.citation_id} claims numeric value on evidence with no valid numeric samples"
                )
            if not any(
                math.isclose(cit.referenced_value, v, rel_tol=1e-6, abs_tol=VALUE_TOLERANCE)
                for v in allowed_vals
            ):
                raise ProposalValidationError(
                    f"citation {cit.citation_id} referenced_value does not match observed evidence"
                )

        if cit.referenced_timestamp is not None:
            ref_ns = parse_rfc3339_ns(cit.referenced_timestamp)
            allowed_ts = {parse_rfc3339_ns(ts) for ts in actual.sample_timestamps}
            for ts in actual.summary_timestamps:
                allowed_ts.add(parse_rfc3339_ns(ts))
            if ref_ns not in allowed_ts:
                raise ProposalValidationError(
                    f"citation {cit.citation_id} referenced_timestamp does not match any observed sample timestamp"
                )

        if actual.status in ("valid", "partial") and actual.has_summary:
            has_numeric_supporting_citation = True

    if proposal.assessment_status == "supported_hypothesis" and not has_numeric_supporting_citation:
        raise ProposalValidationError(
            "supported_hypothesis requires at least one citation backed by valid numeric observations"
        )

    return proposal


def validate_rca_proposal(
    raw_proposal: dict[str, Any],
    snapshot: EvidenceSnapshot,
    expected_content_digest: str,
    *,
    contracts_dir: Path = DEFAULT_CONTRACTS_DIR,
) -> RCAProposal:
    """Validate an untrusted RCA proposal strictly against an EvidenceSnapshot."""
    metrics_by_citation: dict[str, _MetricRef] = {}
    for me in snapshot.metric_evidence:
        summ_vals: tuple[float, ...] = ()
        summ_ts: tuple[str, ...] = ()
        if me.summary is not None:
            summ_vals = (
                me.summary.min,
                me.summary.max,
                me.summary.mean,
                me.summary.first_value,
                me.summary.last_value,
            )
            summ_ts = (me.summary.first_timestamp, me.summary.last_timestamp)
        sample_vals = tuple(pt.value for pt in me.samples if pt.value is not None and pt.quality == "valid")
        sample_ts = tuple(pt.timestamp for pt in me.samples)
        metrics_by_citation[me.citation_id] = _MetricRef(
            citation_id=me.citation_id,
            query_id=me.query_id,
            status=me.status,
            summary_values=summ_vals,
            summary_timestamps=summ_ts,
            sample_values=sample_vals,
            sample_timestamps=sample_ts,
            has_summary=me.summary is not None,
        )

    return _validate_proposal_common(
        raw_proposal,
        incident_id=snapshot.incident_id,
        opening_event_id=snapshot.opening_event_id,
        snapshot_id=snapshot.snapshot_id,
        allowed_services=set(snapshot.configured_topology.services),
        metrics_by_citation=metrics_by_citation,
        expected_content_digest=expected_content_digest,
        contracts_dir=contracts_dir,
    )


def validate_rca_proposal_against_context(
    raw_proposal: dict[str, Any],
    context: InvestigationContextPayload,
    expected_content_digest: str,
    *,
    contracts_dir: Path = DEFAULT_CONTRACTS_DIR,
) -> RCAProposal:
    """Validate an untrusted RCA proposal directly against a frozen InvestigationContextPayload."""
    metrics_by_citation: dict[str, _MetricRef] = {}
    for item in (*context.observed_facts, *context.derived_metric_summaries):
        summ_vals: tuple[float, ...] = ()
        summ_ts: tuple[str, ...] = ()
        if isinstance(item.summary, dict):
            vals: list[float] = []
            for key in ("min", "max", "mean", "first_value", "last_value"):
                v = item.summary.get(key)
                if isinstance(v, (int, float)) and not isinstance(v, bool) and math.isfinite(float(v)):
                    vals.append(float(v))
            summ_vals = tuple(vals)
            ts_list = [
                str(item.summary[key])
                for key in ("first_timestamp", "last_timestamp")
                if isinstance(item.summary.get(key), str)
            ]
            summ_ts = tuple(ts_list)
        sample_vals_list: list[float] = []
        sample_ts_list: list[str] = []
        for pt in item.bounded_samples:
            if isinstance(pt, dict):
                ts = pt.get("timestamp")
                if isinstance(ts, str):
                    sample_ts_list.append(ts)
                val = pt.get("value")
                if (
                    pt.get("quality") == "valid"
                    and isinstance(val, (int, float))
                    and not isinstance(val, bool)
                    and math.isfinite(float(val))
                ):
                    sample_vals_list.append(float(val))
        metrics_by_citation[item.citation_id] = _MetricRef(
            citation_id=item.citation_id,
            query_id=item.query_id,
            status=item.status,
            summary_values=summ_vals,
            summary_timestamps=summ_ts,
            sample_values=tuple(sample_vals_list),
            sample_timestamps=tuple(sample_ts_list),
            has_summary=isinstance(item.summary, dict),
        )

    return _validate_proposal_common(
        raw_proposal,
        incident_id=context.incident_id,
        opening_event_id=context.opening_event_id,
        snapshot_id=context.snapshot_id,
        allowed_services=set(context.configured_topology.services),
        metrics_by_citation=metrics_by_citation,
        expected_content_digest=expected_content_digest,
        contracts_dir=contracts_dir,
    )
