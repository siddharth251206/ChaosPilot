"""Deterministic LangGraph orchestration tests using scripted fake providers and archived Exp 013/014 fixtures.

These tests validate graph topology, retry/budget enforcement, and fail-closed safety handling —
NOT semantic RCA accuracy (deferred to offline LLM replay evaluations in Phase 8.4+).
"""

from __future__ import annotations

import asyncio
import json
from collections.abc import Callable
from pathlib import Path
from typing import Any

import httpx

from investigator.app import create_app
from investigator.config import Settings
from investigator.evidence_client import EvidenceClient, load_schema_validator
from investigator.graph import GraphLimits, InvestigationWorkflow
from investigator.provider import ModelRequest, ProviderError, ProviderTimeoutError

REPO_ROOT = Path(__file__).resolve().parents[2]
EXP013_RAW = json.loads(
    (REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp013-evidence.json").read_text(
        encoding="utf-8"
    )
)
EXP014_RAW = json.loads(
    (
        REPO_ROOT / "evidence" / "phase8-investigation-preparation" / "live-go-exp014-post-rebuild.json"
    ).read_text(encoding="utf-8")
)


class ScriptedProvider:
    """Deterministic test double returning queued outputs or raising scripted errors."""

    def __init__(self, handler: Callable[[ModelRequest], Any]) -> None:
        self._handler = handler
        self.requests: list[ModelRequest] = []

    async def generate_rca(self, request: ModelRequest) -> str:
        self.requests.append(request)
        res = self._handler(request)
        if asyncio.iscoroutine(res):
            return await res
        if isinstance(res, Exception):
            raise res
        return res


def _client_for(payload: dict[str, Any], status_code: int = 200) -> EvidenceClient:
    def handler(req: httpx.Request) -> httpx.Response:
        return httpx.Response(status_code, json=payload)

    return EvidenceClient(Settings(), transport=httpx.MockTransport(handler))


def _valid_proposal_json(
    req: ModelRequest, raw_snap: dict[str, Any], *, uncertainty_notes: list[str] | None = None
) -> str:
    # Pick a valid observed series dynamically (no hardcoded root cause inside production graph).
    cit = next(m for m in raw_snap["metric_evidence"] if m["status"] == "valid" and m.get("summary"))
    notes = uncertainty_notes if uncertainty_notes is not None else ["Raw workload logs are deferred."]
    obj = {
        "schema_version": "1.0",
        "incident_id": req.incident_id,
        "opening_event_id": req.opening_event_id,
        "snapshot_id": req.snapshot_id,
        "evidence_content_digest": req.evidence_content_digest,
        "assessment_status": "supported_hypothesis",
        "root_cause_summary": "Scripted test proposal referencing validated metric series.",
        "affected_component": "order-service->payment-service",
        "dependency_path": ["order-service", "payment-service"],
        "confidence": {
            "score": 0.65,
            "is_calibrated_probability": False,
            "rationale": "Scripted deterministic test output.",
        },
        "evidence_citations": [
            {
                "citation_id": cit["citation_id"],
                "query_id": cit["query_id"],
                "observation_summary": "Observed valid summary endpoint.",
                "referenced_status": "valid",
                "referenced_value": cit["summary"]["max"],
                "referenced_timestamp": cit["summary"]["last_timestamp"],
            }
        ],
        "alternative_hypotheses": [],
        "uncertainty_notes": notes,
        "recommended_action": {
            "action_type": "investigate_dependency",
            "target_component": "payment-service",
            "rationale": "Review dependency telemetry before acting.",
        },
    }
    return json.dumps(obj)


async def test_graph_success_on_exp013_and_exp014() -> None:
    result_validator = load_schema_validator("investigation-result.v1.schema.json")
    for raw in (EXP013_RAW, EXP014_RAW):
        client = _client_for(raw)
        provider = ScriptedProvider(lambda r, snap=raw: _valid_proposal_json(r, snap))
        wf = InvestigationWorkflow(client, provider)
        try:
            res = await wf.run(raw["incident_id"], raw["opening_event_id"])
        finally:
            await client.aclose()

        assert res.status == "completed"
        assert res.proposal is not None
        assert res.attempts.evidence_fetches == 1
        assert res.attempts.model_attempts == 1
        assert res.attempts.validation_retries == 0
        assert res.evidence_content_digest is not None
        assert res.snapshot_id == raw["snapshot_id"]
        assert list(result_validator.iter_errors(res.model_dump(mode="json", exclude_none=True))) == []


async def test_graph_retry_once_then_succeed_with_feedback() -> None:
    client = _client_for(EXP013_RAW)

    def handler(req: ModelRequest) -> str:
        if req.attempt == 1:
            bad = json.loads(_valid_proposal_json(req, EXP013_RAW))
            bad["evidence_citations"][0]["citation_id"] = "cit-" + "0" * 64
            return json.dumps(bad)
        assert req.validation_feedback is not None
        assert "fabricated" in req.validation_feedback
        return _valid_proposal_json(req, EXP013_RAW)

    provider = ScriptedProvider(handler)
    wf = InvestigationWorkflow(client, provider)
    try:
        res = await wf.run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
    finally:
        await client.aclose()

    assert res.status == "completed"
    assert res.attempts.model_attempts == 2
    assert res.attempts.validation_retries == 1
    assert res.attempts.model_requests_initiated == 2
    assert res.attempts.model_responses_completed == 2
    assert len(provider.requests) == 2


async def test_graph_repeated_invalid_hits_retry_limit_and_fails_safely() -> None:
    client = _client_for(EXP013_RAW)

    def handler(req: ModelRequest) -> str:
        bad = json.loads(_valid_proposal_json(req, EXP013_RAW))
        bad["evidence_content_digest"] = "sha256:" + "f" * 64
        return json.dumps(bad)

    provider = ScriptedProvider(handler)
    wf = InvestigationWorkflow(client, provider)
    try:
        res = await wf.run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
    finally:
        await client.aclose()

    assert res.status == "failed"
    assert res.failure_reason == "validation_failed"
    assert res.proposal is None
    assert res.attempts.model_attempts == 2
    assert res.attempts.validation_retries == 1
    assert res.attempts.model_requests_initiated == 2
    assert res.attempts.model_responses_completed == 2


async def test_graph_wrong_snapshot_and_malformed_json() -> None:
    client = _client_for(EXP013_RAW)
    provider_bad_snap = ScriptedProvider(
        lambda r: _valid_proposal_json(r, EXP013_RAW).replace(r.snapshot_id, "evid-" + "9" * 64)
    )
    wf1 = InvestigationWorkflow(client, provider_bad_snap)
    res1 = await wf1.run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
    assert res1.status == "failed" and res1.failure_reason == "validation_failed"

    provider_malformed = ScriptedProvider(lambda r: "{not-json")
    wf2 = InvestigationWorkflow(client, provider_malformed)
    res2 = await wf2.run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
    await client.aclose()
    assert res2.status == "failed" and res2.failure_reason == "malformed_output"


async def test_graph_insufficient_evidence_skips_model() -> None:
    unavail = json.loads(json.dumps(EXP013_RAW))
    unavail["coverage_status"] = "unavailable"
    unavail["metric_evidence"] = []
    client = _client_for(unavail)
    provider = ScriptedProvider(lambda r: _valid_proposal_json(r, EXP013_RAW))
    wf = InvestigationWorkflow(client, provider)
    try:
        res = await wf.run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
    finally:
        await client.aclose()

    assert res.status == "insufficient_evidence"
    assert res.failure_reason == "insufficient_evidence"
    assert res.proposal is None
    assert res.attempts.model_attempts == 0


async def test_graph_partial_evidence_requires_uncertainty_notes() -> None:
    partial = json.loads(json.dumps(EXP013_RAW))
    partial["coverage_status"] = "partial"
    partial["missing_evidence"].append(
        {
            "category": "latency_p95",
            "target": "http_p95_latency",
            "status": "query_error",
            "detail": "timeout",
        }
    )
    client = _client_for(partial)
    # First attempt omits uncertainty_notes -> rejected; second includes uncertainty_notes -> accepted.
    provider = ScriptedProvider(
        lambda r: _valid_proposal_json(
            r,
            partial,
            uncertainty_notes=[]
            if r.attempt == 1
            else ["Partial Prometheus coverage; latency query errored."],
        )
    )
    wf = InvestigationWorkflow(client, provider)
    try:
        res = await wf.run(partial["incident_id"], partial["opening_event_id"])
    finally:
        await client.aclose()

    assert res.status == "completed"
    assert res.data_sufficiency == "partial"
    assert res.attempts.validation_retries == 1
    assert provider.requests[0].partial_evidence_warning is not None
    assert len(res.uncertainty_notes) >= 1


async def test_graph_provider_error_timeout_oversized_and_recursion_budget() -> None:
    client = _client_for(EXP013_RAW)
    try:
        # Provider error.
        res_err = await InvestigationWorkflow(
            client, ScriptedProvider(lambda r: ProviderError("upstream down"))
        ).run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
        assert res_err.status == "failed" and res_err.failure_reason == "provider_error"
        assert res_err.attempts.evidence_fetches == 1
        assert res_err.attempts.model_requests_initiated == 1
        assert res_err.attempts.model_responses_completed == 0

        # Provider timeout.
        res_to = await InvestigationWorkflow(
            client, ScriptedProvider(lambda r: ProviderTimeoutError("timed out"))
        ).run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
        assert res_to.status == "failed" and res_to.failure_reason == "timeout"

        # Overall deadline timeout (generous 0.25s window so fetch+prepare reliably complete
        # even under heavy parallel CPU load before the 5s provider sleep hits the graph deadline).
        entered = asyncio.Event()

        async def slow(r: ModelRequest) -> str:
            entered.set()
            await asyncio.sleep(5.0)
            return _valid_proposal_json(r, EXP013_RAW)

        res_dead = await InvestigationWorkflow(
            client, ScriptedProvider(slow), limits=GraphLimits(overall_timeout_seconds=0.25)
        ).run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
        assert entered.is_set(), "graph deadline fired before entering generate_proposal"
        assert res_dead.status == "failed" and res_dead.failure_reason == "timeout"
        assert res_dead.attempts.evidence_fetches == 1
        assert res_dead.attempts.model_attempts == 1
        assert res_dead.attempts.model_requests_initiated == 1
        assert res_dead.attempts.model_responses_completed == 0

        # Oversized model output.
        res_big = await InvestigationWorkflow(
            client,
            ScriptedProvider(lambda r: "x" * 2048),
            limits=GraphLimits(max_output_bytes=256),
        ).run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
        assert res_big.status == "failed" and res_big.failure_reason == "budget_exhausted"

        # LangGraph recursion budget hit (needs >= 5 steps for happy path; limit=2 triggers GraphRecursionError).
        res_rec = await InvestigationWorkflow(
            client,
            ScriptedProvider(lambda r: _valid_proposal_json(r, EXP013_RAW)),
            limits=GraphLimits(recursion_limit=2),
        ).run(EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"])
        assert res_rec.status == "failed" and res_rec.failure_reason == "budget_exhausted"
        assert res_rec.attempts.evidence_fetches == 1

        # External task cancellation.
        async def block(r: ModelRequest) -> str:
            await asyncio.sleep(5)
            return _valid_proposal_json(r, EXP013_RAW)

        task = asyncio.create_task(
            InvestigationWorkflow(client, ScriptedProvider(block)).run(
                EXP013_RAW["incident_id"], EXP013_RAW["opening_event_id"]
            )
        )
        await asyncio.sleep(0.05)
        task.cancel()
        res_cancel = await task
        assert res_cancel.status == "failed" and res_cancel.failure_reason == "canceled"
        assert res_cancel.attempts.evidence_fetches == 1
        assert res_cancel.attempts.model_attempts == 1
        assert res_cancel.attempts.model_requests_initiated == 1
        assert res_cancel.attempts.model_responses_completed == 0
    finally:
        await client.aclose()


async def test_api_not_configured_returns_explicit_503_and_never_fabricates() -> None:
    client = _client_for(EXP013_RAW)
    app = create_app(Settings(), evidence_client=client, model_provider=None)
    async with app.router.lifespan_context(app):
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as ac:
            resp = await ac.post(
                "/api/v1/investigations",
                json={
                    "schema_version": "1.0",
                    "incident_id": EXP013_RAW["incident_id"],
                    "opening_event_id": EXP013_RAW["opening_event_id"],
                },
            )
            assert resp.status_code == 503
            assert resp.json()["error"] == "investigator_not_configured"
    await client.aclose()


async def test_api_execute_endpoint_with_injected_provider() -> None:
    client = _client_for(EXP013_RAW)
    provider = ScriptedProvider(lambda r: _valid_proposal_json(r, EXP013_RAW))
    app = create_app(Settings(), evidence_client=client, model_provider=provider)
    async with app.router.lifespan_context(app):
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as ac:
            resp = await ac.post(
                "/api/v1/investigations",
                json={
                    "schema_version": "1.0",
                    "incident_id": EXP013_RAW["incident_id"],
                    "opening_event_id": EXP013_RAW["opening_event_id"],
                },
            )
            assert resp.status_code == 200
            assert resp.headers.get("X-ChaosPilot-Mode") == "investigate"
            body = resp.json()
            assert body["status"] == "completed"
            assert body["proposal"]["incident_id"] == EXP013_RAW["incident_id"]
    await client.aclose()
