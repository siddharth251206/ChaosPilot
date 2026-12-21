"""Deterministic tests for anti-hindsight, anti-injection, and episode separation in context_builder."""

from __future__ import annotations

import json
from pathlib import Path

from investigator.context_builder import build_investigation_context
from investigator.models import EvidenceSnapshot

REPO_ROOT = Path(__file__).resolve().parents[2]
EXP013_RAW = json.loads(
    (REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp013-evidence.json").read_text(
        encoding="utf-8"
    )
)
EXP014_RAW = json.loads(
    (REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp014-evidence.json").read_text(
        encoding="utf-8"
    )
)


def test_strips_current_metadata_and_separates_episodes() -> None:
    snap13 = EvidenceSnapshot.model_validate(EXP013_RAW)
    snap14 = EvidenceSnapshot.model_validate(EXP014_RAW)

    ctx13 = build_investigation_context(snap13)
    ctx14 = build_investigation_context(snap14)

    # Hindsight current_metadata must never appear in model-facing payload.
    dumped13 = json.dumps(ctx13.context.model_dump(mode="json"))
    dumped14 = json.dumps(ctx14.context.model_dump(mode="json"))
    assert "current_metadata" not in dumped13
    assert "current_version" not in dumped13
    assert "current_metadata" not in dumped14

    # Exp 013: both opening events inside window, zero prior background omitted.
    assert len(ctx13.context.window_events) == 2
    assert ctx13.context.prior_background_omitted is False
    # Exp 014: 4 prior closed Exp 013 events stripped from window_events even on pre-fix live capture!
    assert len(ctx14.context.window_events) == 1
    assert ctx14.context.window_events[0].event_id == snap14.opening_event_id
    assert ctx14.context.prior_background_omitted is True

    # Timeout evidence vs latency-only evidence remain distinct.
    t13 = [
        m
        for m in ctx13.context.derived_metric_summaries
        if m.query_id == "dependency_outcome_rates" and m.outcome == "timeout"
    ][0]
    t14 = [
        m
        for m in ctx14.context.derived_metric_summaries
        if m.query_id == "dependency_outcome_rates" and m.outcome == "timeout"
    ][0]
    assert t13.status == "valid" and t13.summary is not None and t13.summary["max"] > 0.2
    assert t14.status == "missing" and t14.summary is None

    # Provenance separation & untrusted text wrapper.
    assert all(m.provenance == "observed_fact" for m in ctx13.context.observed_facts)
    assert all(m.provenance == "derived_metric_summary" for m in ctx13.context.derived_metric_summaries)
    assert ctx13.context.opening_event.reason.treat_as_instructions is False

    # Reproducibility digest is deterministic and changes when content changes.
    assert build_investigation_context(snap13).evidence_content_digest == ctx13.evidence_content_digest
    assert ctx13.evidence_content_digest != ctx14.evidence_content_digest

    # Same snapshot_id with altered metric content MUST change evidence_content_digest.
    altered = json.loads(json.dumps(EXP013_RAW))
    for me in altered["metric_evidence"]:
        if me["query_id"] == "availability" and me["service"] == "order-service":
            me["summary"]["min"] = 0.0
    ctx13_altered = build_investigation_context(EvidenceSnapshot.model_validate(altered))
    assert ctx13_altered.context.snapshot_id == ctx13.context.snapshot_id
    assert ctx13_altered.evidence_content_digest != ctx13.evidence_content_digest


def test_insufficient_and_partial_evidence_classification() -> None:
    unavail = json.loads(json.dumps(EXP013_RAW))
    unavail["coverage_status"] = "unavailable"
    unavail["metric_evidence"] = []
    ctx_u = build_investigation_context(EvidenceSnapshot.model_validate(unavail))
    assert ctx_u.context.data_sufficiency == "insufficient"

    partial = json.loads(json.dumps(EXP013_RAW))
    partial["coverage_status"] = "partial"
    partial["missing_evidence"].append(
        {
            "category": "latency_p95",
            "target": "http_p95_latency",
            "status": "query_error",
            "detail": "query timeout",
        }
    )
    ctx_p = build_investigation_context(EvidenceSnapshot.model_validate(partial))
    assert ctx_p.context.data_sufficiency == "partial"
