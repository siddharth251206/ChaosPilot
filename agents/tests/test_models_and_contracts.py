"""Contract and Pydantic model tests using live validated Exp 013/014 fixtures."""

from __future__ import annotations

import json
from pathlib import Path

import jsonschema
import pytest
from pydantic import ValidationError

from investigator.config import Settings
from investigator.evidence_client import load_schema_validator
from investigator.models import (
    EvidenceSnapshot,
    InvestigationRequest,
    RCAProposal,
    parse_rfc3339_ns,
)

REPO_ROOT = Path(__file__).resolve().parents[2]
EXP013_PATH = REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp013-evidence.json"
EXP014_PATH = REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp014-evidence.json"


def test_config_rejects_bad_urls_and_credentials() -> None:
    for bad_url in (
        "",
        "ftp://127.0.0.1:8080",
        "http://user:pass@127.0.0.1:8080",
        "http://127.0.0.1:8080?promql=up",
        "http://127.0.0.1:8080#frag",
    ):
        with pytest.raises(ValueError):
            Settings(go_api_base_url=bad_url)

    with pytest.raises(ValueError):
        Settings(http_timeout_seconds=10.0, operation_timeout_seconds=5.0)


def test_real_live_snapshots_validate_against_schema_and_preserve_ns() -> None:
    validator = load_schema_validator("evidence-snapshot.v1.schema.json")
    for path, expected_end in (
        (EXP013_PATH, "2026-12-20T19:12:28.366253171Z"),
        (EXP014_PATH, "2026-12-21T11:03:39.629735974Z"),
    ):
        raw = json.loads(path.read_text(encoding="utf-8"))
        assert list(validator.iter_errors(raw)) == []
        snap = EvidenceSnapshot.model_validate(raw)
        # Exact nanosecond string preserved (not truncated to microseconds!).
        assert snap.window.end == expected_end
        assert snap.incident_context.historical_opening_event.confirmed_at == expected_end


def test_nanosecond_timestamp_comparison_precision() -> None:
    a = "2026-12-21T11:03:39.629735974Z"
    b = "2026-12-21T11:03:39.629735975Z"
    assert parse_rfc3339_ns(b) - parse_rfc3339_ns(a) == 1
    with pytest.raises(ValueError):
        parse_rfc3339_ns("2026-12-21T11:03:39+05:30")  # must be UTC Z


def test_investigation_request_schema_and_model() -> None:
    validator = load_schema_validator("investigation-request.v1.schema.json")
    valid = {
        "schema_version": "1.0",
        "incident_id": "inc-ceecf6d702b7435874fe2769cdadbaa2",
        "opening_event_id": "anom-" + "a" * 64,
        "mode": "prepare_only",
    }
    assert list(validator.iter_errors(valid)) == []
    req = InvestigationRequest.model_validate(valid)
    assert req.mode == "prepare_only"

    bad_cases = [
        {**valid, "promql": "up"},
        {**valid, "mode": "auto_execute"},
        {**valid, "incident_id": "bad"},
        {**valid, "opening_event_id": "anom-xyz"},
    ]
    for bad in bad_cases:
        assert list(validator.iter_errors(bad)) != []
        with pytest.raises(ValidationError):
            InvestigationRequest.model_validate(bad)


def test_rca_proposal_schema_invariants() -> None:
    validator = load_schema_validator("rca-proposal.v1.schema.json")
    base = {
        "schema_version": "1.0",
        "incident_id": "inc-ceecf6d702b7435874fe2769cdadbaa2",
        "opening_event_id": "anom-" + "a" * 64,
        "snapshot_id": "evid-" + "b" * 64,
        "evidence_content_digest": "sha256:" + "c" * 64,
        "assessment_status": "insufficient_evidence",
        "root_cause_summary": "Insufficient metric evidence to form a root-cause hypothesis.",
        "affected_component": "unknown",
        "dependency_path": [],
        "confidence": {
            "score": 0.0,
            "is_calibrated_probability": False,
            "rationale": "No valid metrics available.",
        },
        "evidence_citations": [],
        "alternative_hypotheses": [],
        "uncertainty_notes": ["Prometheus unavailable."],
        "recommended_action": {
            "action_type": "no_action_escalate",
            "target_component": "none",
            "rationale": "Escalate for manual review due to insufficient evidence.",
        },
    }
    assert list(validator.iter_errors(base)) == []
    RCAProposal.model_validate(base)

    # Reject out-of-range confidence, calibrated probability=true, shell action, missing citation on supported_hypothesis.
    invalid_variants = [
        {**base, "confidence": {**base["confidence"], "score": 1.2}},
        {**base, "confidence": {**base["confidence"], "is_calibrated_probability": True}},
        {**base, "recommended_action": {**base["recommended_action"], "action_type": "run_shell_command"}},
        {**base, "recommended_action": {**base["recommended_action"], "command": "rm -rf /"}},
        {**base, "assessment_status": "supported_hypothesis"},
        {**base, "recommended_action": {**base["recommended_action"], "action_type": "restart_service"}},
    ]
    for bad in invalid_variants:
        assert list(validator.iter_errors(bad)) != []
        with pytest.raises((ValidationError, jsonschema.ValidationError)):
            RCAProposal.model_validate(bad)
