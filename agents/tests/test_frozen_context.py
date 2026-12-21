"""Tests for two-stage frozen-context preparation and execution (Phase 8.5.2)."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import httpx
from fastapi.testclient import TestClient

from investigator.app import create_app
from investigator.config import Settings
from investigator.context_builder import (
    build_investigation_context,
    compute_digest_from_canonical_json,
)
from investigator.evidence_client import EvidenceClient, load_schema_validator
from investigator.models import EvidenceSnapshot
from investigator.prompts import PROMPT_VERSION
from investigator.provider import ModelRequest, ProviderResponse

REPO_ROOT = Path(__file__).resolve().parents[2]
EXP013_RAW = json.loads(
    (REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp013-evidence.json").read_text(
        encoding="utf-8"
    )
)
CANONICAL_FIXTURE = json.loads(
    (REPO_ROOT / "contracts" / "fixtures" / "canonical-context-v1.json").read_text(encoding="utf-8")
)


class _NoFetchEvidenceClient(EvidenceClient):
    """Fails immediately if execute-frozen ever attempts to re-fetch evidence."""

    def __init__(self) -> None:
        super().__init__(Settings(), transport=httpx.MockTransport(self._boom))

    def _boom(self, request: httpx.Request) -> httpx.Response:
        raise AssertionError(f"execute-frozen must NEVER re-fetch evidence: {request.url}")


class _FixedProvider:
    def __init__(
        self, raw_snap: dict[str, Any], *, provider_name: str = "fake", model_name: str = "fake-model"
    ) -> None:
        self._raw_snap = raw_snap
        self.provider_name = provider_name
        self.model_name = model_name
        self.calls: list[ModelRequest] = []

    async def generate_rca(self, request: ModelRequest) -> ProviderResponse:
        self.calls.append(request)
        cit = next(
            m for m in self._raw_snap["metric_evidence"] if m["status"] == "valid" and m.get("summary")
        )
        proposal = {
            "schema_version": "1.0",
            "incident_id": request.incident_id,
            "opening_event_id": request.opening_event_id,
            "snapshot_id": request.snapshot_id,
            "evidence_content_digest": request.evidence_content_digest,
            "assessment_status": "supported_hypothesis",
            "root_cause_summary": "Deterministic frozen-context proposal referencing observed series.",
            "affected_component": "order-service->payment-service",
            "dependency_path": ["order-service", "payment-service"],
            "confidence": {
                "score": 0.6,
                "is_calibrated_probability": False,
                "rationale": "Test provider deterministic output.",
            },
            "evidence_citations": [
                {
                    "citation_id": cit["citation_id"],
                    "query_id": cit["query_id"],
                    "observation_summary": "Observed metric series within frozen context.",
                    "referenced_status": cit["status"],
                    "referenced_value": cit["summary"]["mean"],
                    "referenced_timestamp": cit["summary"]["last_timestamp"],
                }
            ],
            "alternative_hypotheses": [
                {
                    "summary": "Transient local saturation",
                    "why_not_primary": "Frozen dependency evidence supports dependency hypothesis.",
                }
            ],
            "uncertainty_notes": ["Raw workload logs are deferred."],
            "recommended_action": {
                "action_type": "investigate_dependency",
                "target_component": "payment-service",
                "rationale": "Inspect downstream payment dependency latency and errors.",
            },
        }
        return ProviderResponse(
            raw_text=json.dumps(proposal),
            provider_name=self.provider_name,
            model_version="fake-model-001",
            finish_reason="STOP",
        )


def _frozen_req_from_snapshot(
    raw_snap: dict[str, Any], *, provider_name: str = "fake", model: str = "fake-model"
) -> dict[str, Any]:
    snap = EvidenceSnapshot.model_validate(raw_snap)
    ctx = build_investigation_context(snap)
    assert ctx.frozen_context_json is not None
    assert compute_digest_from_canonical_json(ctx.frozen_context_json) == ctx.evidence_content_digest
    req = {
        "schema_version": "1.0",
        "incident_id": ctx.context.incident_id,
        "opening_event_id": ctx.context.opening_event_id,
        "snapshot_id": ctx.context.snapshot_id,
        "evidence_content_digest": ctx.evidence_content_digest,
        "frozen_context_json": ctx.frozen_context_json,
        "prompt_version": PROMPT_VERSION,
        "provider_name": provider_name,
        "configured_model": model,
        "mode": "execute_frozen",
    }
    validator = load_schema_validator("investigation-execute-frozen-request.v1.schema.json")
    assert list(validator.iter_errors(req)) == []
    return req


def test_cross_language_canonical_digest_fixture() -> None:
    actual = compute_digest_from_canonical_json(CANONICAL_FIXTURE["canonical_json"])
    assert actual == CANONICAL_FIXTURE["expected_digest"]


def test_prepare_emits_verifiable_frozen_context_json() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json=EXP013_RAW)

    app = create_app(
        settings=Settings(),
        evidence_client=EvidenceClient(Settings(), transport=httpx.MockTransport(handler)),
    )
    with TestClient(app) as client:
        resp = client.post(
            "/api/v1/investigations/prepare",
            json={
                "schema_version": "1.0",
                "incident_id": EXP013_RAW["incident_id"],
                "opening_event_id": EXP013_RAW["opening_event_id"],
                "mode": "prepare_only",
            },
        )
    assert resp.status_code == 200
    body = resp.json()
    assert isinstance(body["frozen_context_json"], str)
    assert compute_digest_from_canonical_json(body["frozen_context_json"]) == body["evidence_content_digest"]


def test_execute_frozen_never_refetches_and_validates_result() -> None:
    provider = _FixedProvider(EXP013_RAW)
    app = create_app(
        settings=Settings(),
        evidence_client=_NoFetchEvidenceClient(),
        model_provider=provider,
    )
    req = _frozen_req_from_snapshot(EXP013_RAW)
    with TestClient(app) as client:
        resp = client.post("/api/v1/investigations/execute-frozen", json=req)

    assert resp.status_code == 200
    assert resp.headers.get("x-chaospilot-mode") == "execute_frozen"
    body = resp.json()
    assert body["status"] == "completed"
    assert body["attempts"]["evidence_fetches"] == 0
    assert body["attempts"]["model_requests_initiated"] == 1
    assert body["attempts"]["model_responses_completed"] == 1
    assert body["evidence_content_digest"] == req["evidence_content_digest"]
    assert len(provider.calls) == 1
    assert provider.calls[0].context_json == req["frozen_context_json"]

    validator = load_schema_validator("investigation-result.v1.schema.json")
    assert list(validator.iter_errors(body)) == []


def test_execute_frozen_rejects_tampered_bytes_and_mismatches_before_model() -> None:
    provider = _FixedProvider(EXP013_RAW)
    app = create_app(
        settings=Settings(),
        evidence_client=_NoFetchEvidenceClient(),
        model_provider=provider,
    )
    base = _frozen_req_from_snapshot(EXP013_RAW)
    cases: list[tuple[str, dict[str, Any]]] = [
        ("trailing whitespace tamper", {**base, "frozen_context_json": base["frozen_context_json"] + " "}),
        ("digest mismatch", {**base, "evidence_content_digest": "sha256:" + "0" * 64}),
        ("snapshot mismatch", {**base, "snapshot_id": "evid-" + "a" * 64}),
        ("prompt mismatch", {**base, "prompt_version": "rca-v9.9"}),
        ("model mismatch", {**base, "configured_model": "other-model"}),
        ("provider mismatch", {**base, "provider_name": "other-provider"}),
    ]
    with TestClient(app) as client:
        for label, payload in cases:
            resp = client.post("/api/v1/investigations/execute-frozen", json=payload)
            assert resp.status_code == 400, f"{label}: got {resp.status_code} {resp.text}"
            body = resp.json()
            assert body["status"] == "failed"
            assert body["attempts"]["model_requests_initiated"] == 0
    assert len(provider.calls) == 0


def test_execute_frozen_returns_503_when_no_provider() -> None:
    app = create_app(
        settings=Settings(),
        evidence_client=_NoFetchEvidenceClient(),
        model_provider=None,
    )
    req = _frozen_req_from_snapshot(EXP013_RAW)
    with TestClient(app) as client:
        resp = client.post("/api/v1/investigations/execute-frozen", json=req)
    assert resp.status_code == 503
    assert resp.json()["error"] == "investigator_not_configured"
