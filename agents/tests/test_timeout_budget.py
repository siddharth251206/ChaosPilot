"""Deterministic timeout-hierarchy and validation-budget tests (Phase 9.5)."""

from __future__ import annotations

import asyncio

import pytest

from investigator.app import create_app
from investigator.config import Settings, load_settings
from investigator.gemini_provider import GeminiConfig
from investigator.graph import GraphLimits, InvestigationWorkflow
from investigator.provider import (
    ModelRequest,
    ProviderResponse,
    ProviderTimeoutError,
)


def test_long_latency_45s_profile_settings_valid() -> None:
    cfg = load_settings(
        {
            "CHAOSPILOT_GEMINI_ENABLED": "true",
            "CHAOSPILOT_GEMINI_API_KEY": "test-synthetic-key-not-real",
            "CHAOSPILOT_GEMINI_MODEL": "gemini-3.1-flash-lite",
            "CHAOSPILOT_INVESTIGATOR_HTTP_TIMEOUT_S": "5.0",
            "CHAOSPILOT_INVESTIGATOR_OP_TIMEOUT_S": "12.0",
            "CHAOSPILOT_GEMINI_TIMEOUT_S": "45.0",
            "CHAOSPILOT_INVESTIGATOR_MAX_MODEL_ATTEMPTS": "2",
            "CHAOSPILOT_INVESTIGATOR_MAX_VALIDATION_RETRIES": "1",
            "CHAOSPILOT_INVESTIGATOR_WORKFLOW_TIMEOUT_S": "95.0",
        }
    )
    assert cfg.gemini_timeout_seconds == 45.0
    assert cfg.workflow_timeout_seconds == 95.0
    assert cfg.max_model_attempts == 2
    assert cfg.max_validation_retries == 1

    # App wires configured GraphLimits rather than hardcoded 30s.
    app = create_app(cfg)
    assert app.state.settings.workflow_timeout_seconds == 95.0


@pytest.mark.parametrize(
    "overrides,match",
    [
        ({"gemini_timeout_seconds": 61.0}, "gemini_timeout_seconds"),
        ({"workflow_timeout_seconds": 121.0}, "workflow_timeout_seconds"),
        ({"workflow_timeout_seconds": 10.0}, "workflow_timeout_seconds must be >="),
        ({"max_model_attempts": 5}, "max_model_attempts"),
        ({"max_validation_retries": 2, "max_model_attempts": 2}, "max_validation_retries"),
        (
            {
                "gemini_enabled": True,
                "gemini_api_key": "test-synthetic-key",
                "gemini_model": "gemini-3.1-flash-lite",
                "gemini_timeout_seconds": 45.0,
                "max_model_attempts": 2,
                "workflow_timeout_seconds": 80.0,
            },
            "gemini_timeout_seconds \\* max_model_attempts",
        ),
    ],
)
def test_invalid_timeout_combinations_rejected(overrides: dict, match: str) -> None:
    with pytest.raises(ValueError, match=match):
        Settings(**overrides)


def test_gemini_config_rejects_above_60s() -> None:
    with pytest.raises(ValueError, match="request_timeout_seconds"):
        GeminiConfig(api_key="test-key", model="gemini-3.1-flash-lite", request_timeout_seconds=61.0)


async def test_slow_provider_succeeds_within_budget_and_timeout_fails_cleanly() -> None:
    import json
    from pathlib import Path

    from investigator.context_builder import build_investigation_context
    from investigator.models import EvidenceSnapshot, FrozenInvestigationExecutionRequest

    raw = json.loads(
        (
            Path(__file__).resolve().parents[2]
            / "evidence"
            / "phase8-diagnostic-evidence"
            / "exp013-evidence.json"
        ).read_text(encoding="utf-8")
    )
    ctx_obj = build_investigation_context(EvidenceSnapshot.model_validate(raw))
    assert ctx_obj.frozen_context_json is not None
    cit = next(m for m in raw["metric_evidence"] if m["status"] == "valid" and m.get("summary"))

    valid_proposal = json.dumps(
        {
            "schema_version": "1.0",
            "incident_id": ctx_obj.context.incident_id,
            "opening_event_id": ctx_obj.context.opening_event_id,
            "snapshot_id": ctx_obj.context.snapshot_id,
            "evidence_content_digest": ctx_obj.evidence_content_digest,
            "assessment_status": "supported_hypothesis",
            "root_cause_summary": "Slow provider synthetic probe test.",
            "affected_component": "order-service->payment-service",
            "dependency_path": ["order-service", "payment-service"],
            "confidence": {
                "score": 0.4,
                "is_calibrated_probability": False,
                "rationale": "Synthetic test.",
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
            "alternative_hypotheses": [],
            "uncertainty_notes": ["Synthetic test."],
            "recommended_action": {
                "action_type": "investigate_dependency",
                "target_component": "payment-service",
                "rationale": "Synthetic observation only.",
            },
        }
    )

    class DelayedProvider:
        def __init__(
            self,
            delay_s: float,
            *,
            timeout_exc: bool = False,
            responses: list[str] | None = None,
            started_event: asyncio.Event | None = None,
        ) -> None:
            self.delay_s = delay_s
            self.timeout_exc = timeout_exc
            self.responses = responses
            self.started_event = started_event
            self.calls = 0

        async def generate_rca(self, _req: ModelRequest) -> ProviderResponse:
            idx = self.calls
            self.calls += 1
            if self.started_event is not None:
                self.started_event.set()
            await asyncio.sleep(self.delay_s)
            if self.timeout_exc:
                raise ProviderTimeoutError("simulated provider timeout")
            raw_text = self.responses[idx] if self.responses is not None else valid_proposal
            return ProviderResponse(
                raw_text=raw_text,
                provider_name="gemini",
                model_version="gemini-3.1-flash-lite",
                finish_reason="STOP",
            )

    req = FrozenInvestigationExecutionRequest(
        schema_version="1.0",
        mode="execute_frozen",
        incident_id=ctx_obj.context.incident_id,
        opening_event_id=ctx_obj.context.opening_event_id,
        snapshot_id=ctx_obj.context.snapshot_id,
        evidence_content_digest=ctx_obj.evidence_content_digest,
        frozen_context_json=ctx_obj.frozen_context_json,
        prompt_version="rca-v1.0",
        provider_name="gemini",
        configured_model="gemini-3.1-flash-lite",
    )

    # 1. Slow response completing inside budget succeeds.
    slow_ok = DelayedProvider(delay_s=0.12)
    wf_ok = InvestigationWorkflow(
        evidence_client=None,  # type: ignore[arg-type]
        model_provider=slow_ok,
        limits=GraphLimits(overall_timeout_seconds=0.8, max_model_attempts=2, max_validation_retries=1),
    )
    res_ok = await wf_ok.run_from_frozen_context(req, expected_provider_name="gemini")
    assert res_ok.status == "completed"
    assert res_ok.failure_reason is None
    assert slow_ok.calls == 1
    assert res_ok.attempts.evidence_fetches == 0

    # 2. Provider exceeding overall budget terminates with timeout and zero retry storm.
    too_slow = DelayedProvider(delay_s=5.0)
    wf_to = InvestigationWorkflow(
        evidence_client=None,  # type: ignore[arg-type]
        model_provider=too_slow,
        limits=GraphLimits(overall_timeout_seconds=0.15, max_model_attempts=2, max_validation_retries=1),
    )
    res_to = await wf_to.run_from_frozen_context(req, expected_provider_name="gemini")
    assert res_to.status == "failed"
    assert res_to.failure_reason == "timeout"
    assert too_slow.calls == 1

    # 3. ProviderTimeoutError does NOT trigger blind retry.
    prov_to = DelayedProvider(delay_s=0.01, timeout_exc=True)
    wf_pto = InvestigationWorkflow(
        evidence_client=None,  # type: ignore[arg-type]
        model_provider=prov_to,
        limits=GraphLimits(overall_timeout_seconds=0.8, max_model_attempts=2, max_validation_retries=1),
    )
    res_pto = await wf_pto.run_from_frozen_context(req, expected_provider_name="gemini")
    assert res_pto.status == "failed"
    assert res_pto.failure_reason == "timeout"
    assert prov_to.calls == 1

    # 4. Bounded validation retry succeeds on attempt 2 within budget.
    retry_prov = DelayedProvider(delay_s=0.01, responses=["{not-valid-json", valid_proposal])
    wf_retry = InvestigationWorkflow(
        evidence_client=None,  # type: ignore[arg-type]
        model_provider=retry_prov,
        limits=GraphLimits(overall_timeout_seconds=1.0, max_model_attempts=2, max_validation_retries=1),
    )
    res_retry = await wf_retry.run_from_frozen_context(req, expected_provider_name="gemini")
    assert res_retry.status == "completed"
    assert retry_prov.calls == 2
    assert res_retry.attempts.validation_retries == 1

    # 5. Caller cancellation terminates cleanly with failure_reason="canceled" and no retry.
    started = asyncio.Event()
    cancel_prov = DelayedProvider(delay_s=5.0, started_event=started)
    wf_cancel = InvestigationWorkflow(
        evidence_client=None,  # type: ignore[arg-type]
        model_provider=cancel_prov,
        limits=GraphLimits(overall_timeout_seconds=5.0, max_model_attempts=2, max_validation_retries=1),
    )
    task = asyncio.create_task(wf_cancel.run_from_frozen_context(req, expected_provider_name="gemini"))
    await asyncio.wait_for(started.wait(), timeout=1.0)
    task.cancel()
    res_cancel = await task
    assert res_cancel.status == "failed"
    assert res_cancel.failure_reason == "canceled"
    assert cancel_prov.calls == 1
