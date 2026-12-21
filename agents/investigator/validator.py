"""Deterministic RCA proposal and citation validator.

IMPORTANT LIMITATION: Structurally valid citations bound to actual evidence IDs
and values do NOT prove a root-cause hypothesis is semantically correct. Semantic
RCA accuracy must be evaluated separately via offline replay benchmarks.
"""

from __future__ import annotations

import math
import re
from pathlib import Path
from typing import Any

from pydantic import ValidationError

from investigator.evidence_client import DEFAULT_CONTRACTS_DIR, load_schema_validator
from investigator.models import EvidenceSnapshot, RCAProposal, parse_rfc3339_ns

UNSAFE_TEXT_RE = re.compile(
    r"(https?://|sudo\s|rm\s+-rf|curl\s|docker\s+exec|sh\s+-c|bash\s+-c)",
    re.IGNORECASE,
)

VALUE_TOLERANCE = 1e-6


class ProposalValidationError(Exception):
    """Raised when an RCA proposal fails schema, identity, citation, or safety validation."""


def validate_rca_proposal(
    raw_proposal: dict[str, Any],
    snapshot: EvidenceSnapshot,
    expected_content_digest: str,
    *,
    contracts_dir: Path = DEFAULT_CONTRACTS_DIR,
) -> RCAProposal:
    """Validate an untrusted RCA proposal strictly against schema, evidence citations, and safety rules."""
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

    if proposal.incident_id != snapshot.incident_id:
        raise ProposalValidationError("proposal incident_id does not match snapshot")
    if proposal.opening_event_id != snapshot.opening_event_id:
        raise ProposalValidationError("proposal opening_event_id does not match snapshot")
    if proposal.snapshot_id != snapshot.snapshot_id:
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
    allowed_targets = set(snapshot.configured_topology.services) | {"none"}
    if proposal.recommended_action.target_component not in allowed_targets:
        raise ProposalValidationError("recommended_action.target_component is not in configured topology")

    by_citation = {me.citation_id: me for me in snapshot.metric_evidence}
    has_numeric_supporting_citation = False

    for cit in proposal.evidence_citations:
        actual = by_citation.get(cit.citation_id)
        if actual is None:
            raise ProposalValidationError(f"fabricated or unknown citation_id: {cit.citation_id}")
        if cit.query_id != actual.query_id:
            raise ProposalValidationError(f"citation query_id mismatch for {cit.citation_id}")
        if cit.referenced_status != actual.status:
            raise ProposalValidationError(f"citation referenced_status mismatch for {cit.citation_id}")

        if cit.referenced_value is not None:
            if not math.isfinite(cit.referenced_value):
                raise ProposalValidationError(f"non-finite referenced_value for {cit.citation_id}")
            allowed_vals: list[float] = []
            if actual.summary is not None:
                allowed_vals.extend(
                    [
                        actual.summary.min,
                        actual.summary.max,
                        actual.summary.mean,
                        actual.summary.first_value,
                        actual.summary.last_value,
                    ]
                )
            for pt in actual.samples:
                if pt.value is not None and pt.quality == "valid":
                    allowed_vals.append(pt.value)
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
            allowed_ts = {parse_rfc3339_ns(pt.timestamp) for pt in actual.samples}
            if actual.summary is not None:
                allowed_ts.add(parse_rfc3339_ns(actual.summary.first_timestamp))
                allowed_ts.add(parse_rfc3339_ns(actual.summary.last_timestamp))
            if ref_ns not in allowed_ts:
                raise ProposalValidationError(
                    f"citation {cit.citation_id} referenced_timestamp does not match any observed sample timestamp"
                )

        if actual.status in ("valid", "partial") and actual.summary is not None:
            has_numeric_supporting_citation = True

    if proposal.assessment_status == "supported_hypothesis" and not has_numeric_supporting_citation:
        raise ProposalValidationError(
            "supported_hypothesis requires at least one citation backed by valid numeric observations"
        )

    return proposal
