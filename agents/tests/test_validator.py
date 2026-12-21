"""Deterministic tests for RCA citation validation and safety rejection rules."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from investigator.context_builder import build_investigation_context
from investigator.models import EvidenceSnapshot
from investigator.validator import ProposalValidationError, validate_rca_proposal

REPO_ROOT = Path(__file__).resolve().parents[2]
EXP013_RAW = json.loads(
    (REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp013-evidence.json").read_text(
        encoding="utf-8"
    )
)


def _valid_proposal(snap: EvidenceSnapshot, digest: str) -> dict:
    timeout_ev = [
        m for m in snap.metric_evidence if m.query_id == "dependency_outcome_rates" and m.outcome == "timeout"
    ][0]
    assert timeout_ev.summary is not None
    return {
        "schema_version": "1.0",
        "incident_id": snap.incident_id,
        "opening_event_id": snap.opening_event_id,
        "snapshot_id": snap.snapshot_id,
        "evidence_content_digest": digest,
        "assessment_status": "supported_hypothesis",
        "root_cause_summary": "Outbound dependency timeouts on order-service->payment-service coincide with elevated p95 latency and HTTP 5xx errors.",
        "affected_component": "order-service->payment-service",
        "dependency_path": ["order-service", "payment-service"],
        "confidence": {
            "score": 0.72,
            "is_calibrated_probability": False,
            "rationale": "Consistent with timeout and latency series; raw workload logs are deferred.",
        },
        "evidence_citations": [
            {
                "citation_id": timeout_ev.citation_id,
                "query_id": timeout_ev.query_id,
                "observation_summary": "Timeout outcome rate reached max value inside the investigation window.",
                "referenced_status": "valid",
                "referenced_value": timeout_ev.summary.max,
                "referenced_timestamp": timeout_ev.summary.last_timestamp,
            }
        ],
        "alternative_hypotheses": [
            {
                "summary": "Network path delay between order-service and payment-service.",
                "why_not_primary": "Metrics alone cannot distinguish network delay from stalled upstream I/O.",
            }
        ],
        "uncertainty_notes": [
            "Raw workload logs are deferred; structural citations do not prove semantic root cause."
        ],
        "recommended_action": {
            "action_type": "investigate_dependency",
            "target_component": "payment-service",
            "rationale": "Inspect downstream payment dependency health before choosing a recovery action.",
        },
    }


def test_valid_proposal_passes() -> None:
    snap = EvidenceSnapshot.model_validate(EXP013_RAW)
    ctx = build_investigation_context(snap)
    proposal = validate_rca_proposal(
        _valid_proposal(snap, ctx.evidence_content_digest), snap, ctx.evidence_content_digest
    )
    assert proposal.assessment_status == "supported_hypothesis"


def test_rejects_fabricated_citations_wrong_values_digest_and_unsafe_text() -> None:
    snap = EvidenceSnapshot.model_validate(EXP013_RAW)
    ctx = build_investigation_context(snap)
    base = _valid_proposal(snap, ctx.evidence_content_digest)

    # 1. Fabricated citation_id.
    fab = json.loads(json.dumps(base))
    fab["evidence_citations"][0]["citation_id"] = "cit-" + "0" * 64
    with pytest.raises(ProposalValidationError, match="fabricated"):
        validate_rca_proposal(fab, snap, ctx.evidence_content_digest)

    # 2. Wrong referenced_value.
    wrong_val = json.loads(json.dumps(base))
    wrong_val["evidence_citations"][0]["referenced_value"] = 0.999999
    with pytest.raises(ProposalValidationError, match="referenced_value"):
        validate_rca_proposal(wrong_val, snap, ctx.evidence_content_digest)

    # 3. Mismatched evidence_content_digest.
    wrong_digest = json.loads(json.dumps(base))
    wrong_digest["evidence_content_digest"] = "sha256:" + "f" * 64
    with pytest.raises(ProposalValidationError, match="digest"):
        validate_rca_proposal(wrong_digest, snap, ctx.evidence_content_digest)

    # 4. Shell/URL inside rationale.
    unsafe = json.loads(json.dumps(base))
    unsafe["recommended_action"]["rationale"] = "Run curl http://127.0.0.1:8474/proxies to clear."
    with pytest.raises(ProposalValidationError, match="disallowed"):
        validate_rca_proposal(unsafe, snap, ctx.evidence_content_digest)

    # 5. Wrong referenced_timestamp.
    wrong_ts = json.loads(json.dumps(base))
    wrong_ts["evidence_citations"][0]["referenced_timestamp"] = "2026-12-20T00:00:00Z"
    with pytest.raises(ProposalValidationError, match="referenced_timestamp"):
        validate_rca_proposal(wrong_ts, snap, ctx.evidence_content_digest)

    # 6. supported_hypothesis backed only by a missing citation.
    missing_ev = [m for m in snap.metric_evidence if m.status == "missing"][0]
    only_missing = json.loads(json.dumps(base))
    only_missing["evidence_citations"] = [
        {
            "citation_id": missing_ev.citation_id,
            "query_id": missing_ev.query_id,
            "observation_summary": "Outcome series absent.",
            "referenced_status": "missing",
        }
    ]
    with pytest.raises(ProposalValidationError, match="valid numeric"):
        validate_rca_proposal(only_missing, snap, ctx.evidence_content_digest)
