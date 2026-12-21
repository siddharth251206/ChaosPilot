"""Bounded LangGraph workflow orchestrating read-only RCA investigations.

Deterministic evidence collection, context preparation, and citation validation
are strictly separated from the injected probabilistic ModelProvider.
"""

from __future__ import annotations

import asyncio
import contextvars
import json
import time
from dataclasses import dataclass
from typing import Any, Literal, TypedDict

from langgraph.errors import GraphRecursionError
from langgraph.graph import END, START, StateGraph
from pydantic import ValidationError

from investigator.context_builder import (
    InvestigationContext,
    InvestigationContextPayload,
    build_investigation_context,
    compute_digest_from_canonical_json,
)
from investigator.evidence_client import (
    EvidenceBadRequestError,
    EvidenceClient,
    EvidenceNotFoundError,
    EvidenceUnavailableError,
    EvidenceValidationError,
)
from investigator.models import (
    EvidenceSnapshot,
    FailureReason,
    FrozenInvestigationExecutionRequest,
    InvestigationAttempts,
    InvestigationResult,
    InvestigationTelemetry,
    RCAProposal,
    UsageMetadataModel,
)
from investigator.prompts import PROMPT_VERSION
from investigator.provider import (
    ModelProvider,
    ModelRequest,
    ProviderError,
    ProviderRefusalError,
    ProviderResponse,
    ProviderTimeoutError,
    ProviderTruncatedError,
    UsageReport,
)
from investigator.validator import (
    ProposalValidationError,
    validate_rca_proposal,
    validate_rca_proposal_against_context,
)


@dataclass(frozen=True)
class GraphLimits:
    """Configurable execution safety bounds (Phase 8.3/8.4 provisional defaults)."""

    max_evidence_fetches: int = 1
    max_model_attempts: int = 2
    max_validation_retries: int = 1
    overall_timeout_seconds: float = 30.0
    recursion_limit: int = 12
    max_input_bytes: int = 256 * 1024
    max_output_bytes: int = 64 * 1024
    max_feedback_bytes: int = 2048
    max_samples_in_context: int = 25

    def __post_init__(self) -> None:
        if self.max_evidence_fetches < 1 or self.max_evidence_fetches > 2:
            raise ValueError("max_evidence_fetches must be 1..2")
        if self.max_model_attempts < 1 or self.max_model_attempts > 4:
            raise ValueError("max_model_attempts must be 1..4")
        if self.max_validation_retries < 0 or self.max_validation_retries >= self.max_model_attempts:
            raise ValueError("max_validation_retries must be in [0, max_model_attempts)")
        if self.overall_timeout_seconds <= 0 or self.overall_timeout_seconds > 120:
            raise ValueError("overall_timeout_seconds must be in (0, 120]")
        if self.recursion_limit < 2 or self.recursion_limit > 32:
            raise ValueError("recursion_limit must be in [2, 32]")


class InvestigationState(TypedDict, total=False):
    incident_id: str
    opening_event_id: str
    snapshot: EvidenceSnapshot
    context: InvestigationContext
    context_json: str
    evidence_fetches: int
    model_attempts: int
    validation_retries: int
    partial_evidence_warning: str | None
    raw_output: str | None
    validation_feedback: str | None
    proposal: RCAProposal | None
    failure_reason: FailureReason | None
    error_detail: str | None
    status: Literal["completed", "insufficient_evidence", "failed"]
    uncertainty_notes: list[str]
    provider_name: str | None
    model_version: str | None
    finish_reason: str | None
    usage: UsageReport | None
    provider_outcome: str
    validation_outcome: str


@dataclass
class _RunTracker:
    """Async-safe per-run counter preserving accurate progress across timeouts/cancellations."""

    evidence_fetches: int = 0
    model_requests_initiated: int = 0
    model_responses_completed: int = 0
    validation_retries: int = 0
    provider_name: str | None = None
    model_version: str | None = None
    finish_reason: str | None = None
    usage: UsageReport | None = None
    provider_outcome: str = "not_run"
    validation_outcome: str = "not_run"


_active_tracker: contextvars.ContextVar[_RunTracker | None] = contextvars.ContextVar(
    "_active_tracker", default=None
)


def _truncate_utf8(text: str, max_bytes: int) -> str:
    encoded = text.encode("utf-8")
    if len(encoded) <= max_bytes:
        return text
    return encoded[:max_bytes].decode("utf-8", errors="ignore")


def _add_opt(a: int | None, b: int | None) -> int | None:
    if a is None and b is None:
        return None
    return (a or 0) + (b or 0)


def _merge_usage(prev: UsageReport | None, nxt: UsageReport | None) -> UsageReport | None:
    if prev is None:
        return nxt
    if nxt is None:
        return prev
    return UsageReport(
        prompt_tokens=_add_opt(prev.prompt_tokens, nxt.prompt_tokens),
        output_tokens=_add_opt(prev.output_tokens, nxt.output_tokens),
        thought_tokens=_add_opt(prev.thought_tokens, nxt.thought_tokens),
        cached_tokens=_add_opt(prev.cached_tokens, nxt.cached_tokens),
        total_tokens=_add_opt(prev.total_tokens, nxt.total_tokens),
    )


def _usage_to_model(usage: UsageReport | None) -> UsageMetadataModel | None:
    if usage is None:
        return None
    return UsageMetadataModel(
        prompt_tokens=usage.prompt_tokens,
        output_tokens=usage.output_tokens,
        thought_tokens=usage.thought_tokens,
        cached_tokens=usage.cached_tokens,
        total_tokens=usage.total_tokens,
    )


class InvestigationWorkflow:
    """Compiled LangGraph investigation runner with strict budgets and fail-closed exits."""

    def __init__(
        self,
        evidence_client: EvidenceClient,
        model_provider: ModelProvider | None,
        limits: GraphLimits | None = None,
    ) -> None:
        self._evidence_client = evidence_client
        self._provider = model_provider
        self._limits = limits if limits is not None else GraphLimits()
        self._graph = self._build_graph()
        self._frozen_graph = self._build_frozen_graph()

    @property
    def limits(self) -> GraphLimits:
        return self._limits

    def _configured_model_name(self) -> str | None:
        name = getattr(self._provider, "model_name", None)
        return name if isinstance(name, str) and name else None

    def _build_graph(self) -> Any:
        builder: StateGraph[InvestigationState] = StateGraph(InvestigationState)
        builder.add_node("fetch_evidence", self._node_fetch_evidence)
        builder.add_node("prepare_context", self._node_prepare_context)
        builder.add_node("assess_evidence", self._node_assess_evidence)
        builder.add_node("generate_proposal", self._node_generate_proposal)
        builder.add_node("validate_proposal", self._node_validate_proposal)
        builder.add_node("finalize_failure", self._node_finalize_failure)

        builder.add_edge(START, "fetch_evidence")
        builder.add_conditional_edges(
            "fetch_evidence",
            self._route_after_fetch,
            {"prepare": "prepare_context", "fail": "finalize_failure"},
        )
        builder.add_edge("prepare_context", "assess_evidence")
        builder.add_conditional_edges(
            "assess_evidence",
            self._route_after_assess,
            {"generate": "generate_proposal", "fail": "finalize_failure"},
        )
        builder.add_conditional_edges(
            "generate_proposal",
            self._route_after_generate,
            {"validate": "validate_proposal", "fail": "finalize_failure"},
        )
        builder.add_conditional_edges(
            "validate_proposal",
            self._route_after_validate,
            {"done": END, "retry": "generate_proposal", "fail": "finalize_failure"},
        )
        builder.add_edge("finalize_failure", END)
        return builder.compile()

    def _build_frozen_graph(self) -> Any:
        """Compiled graph entering directly at assess_evidence so fetch_evidence is unreachable."""
        builder: StateGraph[InvestigationState] = StateGraph(InvestigationState)
        builder.add_node("assess_evidence", self._node_assess_evidence)
        builder.add_node("generate_proposal", self._node_generate_proposal)
        builder.add_node("validate_proposal", self._node_validate_proposal)
        builder.add_node("finalize_failure", self._node_finalize_failure)

        builder.add_edge(START, "assess_evidence")
        builder.add_conditional_edges(
            "assess_evidence",
            self._route_after_assess,
            {"generate": "generate_proposal", "fail": "finalize_failure"},
        )
        builder.add_conditional_edges(
            "generate_proposal",
            self._route_after_generate,
            {"validate": "validate_proposal", "fail": "finalize_failure"},
        )
        builder.add_conditional_edges(
            "validate_proposal",
            self._route_after_validate,
            {"done": END, "retry": "generate_proposal", "fail": "finalize_failure"},
        )
        builder.add_edge("finalize_failure", END)
        return builder.compile()

    async def _node_fetch_evidence(self, state: InvestigationState) -> dict[str, Any]:
        fetches = state.get("evidence_fetches", 0)
        if fetches >= self._limits.max_evidence_fetches:
            return {"failure_reason": "budget_exhausted", "error_detail": "evidence fetch budget exhausted"}

        tracker = _active_tracker.get()
        if tracker is not None:
            tracker.evidence_fetches = fetches + 1

        try:
            snap = await self._evidence_client.fetch_evidence(state["incident_id"], state["opening_event_id"])
        except EvidenceBadRequestError as exc:
            return {
                "evidence_fetches": fetches + 1,
                "failure_reason": "evidence_bad_request",
                "error_detail": _truncate_utf8(str(exc), 512),
            }
        except EvidenceNotFoundError as exc:
            return {
                "evidence_fetches": fetches + 1,
                "failure_reason": "evidence_not_found",
                "error_detail": _truncate_utf8(str(exc), 512),
            }
        except EvidenceValidationError as exc:
            return {
                "evidence_fetches": fetches + 1,
                "failure_reason": "evidence_validation_failed",
                "error_detail": _truncate_utf8(str(exc), 512),
            }
        except EvidenceUnavailableError as exc:
            return {
                "evidence_fetches": fetches + 1,
                "failure_reason": "evidence_unavailable",
                "error_detail": _truncate_utf8(str(exc), 512),
            }

        return {"evidence_fetches": fetches + 1, "snapshot": snap}

    async def _node_prepare_context(self, state: InvestigationState) -> dict[str, Any]:
        ctx = build_investigation_context(
            state["snapshot"],
            max_samples_per_series=self._limits.max_samples_in_context,
        )
        context_json = json.dumps(
            ctx.context.model_dump(mode="json", exclude_none=True),
            sort_keys=True,
            separators=(",", ":"),
            ensure_ascii=False,
        )
        if len(context_json.encode("utf-8")) > self._limits.max_input_bytes:
            return {
                "context": ctx,
                "failure_reason": "budget_exhausted",
                "error_detail": f"prepared context exceeded max_input_bytes ({self._limits.max_input_bytes})",
            }
        return {"context": ctx, "context_json": context_json}

    async def _node_assess_evidence(self, state: InvestigationState) -> dict[str, Any]:
        if state.get("failure_reason") is not None:
            return {}
        ctx = state["context"]
        if ctx.context.data_sufficiency == "insufficient":
            return {
                "status": "insufficient_evidence",
                "failure_reason": "insufficient_evidence",
                "error_detail": "evidence snapshot lacks sufficient usable metrics for RCA generation",
                "provider_outcome": "skipped_insufficient_evidence",
                "uncertainty_notes": list(ctx.context.uncertain_observations)
                or ["Evidence snapshot is unavailable or contains zero usable metrics."],
            }
        if self._provider is None:
            return {
                "status": "failed",
                "failure_reason": "investigator_not_configured",
                "error_detail": "no model provider is configured for this service",
                "provider_outcome": "not_configured",
                "uncertainty_notes": list(ctx.context.uncertain_observations),
            }
        partial_warning = None
        if ctx.context.data_sufficiency == "partial":
            partial_warning = (
                "Evidence coverage is partial; any RCA proposal MUST populate uncertainty_notes "
                "explicitly describing missing or failed diagnostic signals."
            )
        return {
            "partial_evidence_warning": partial_warning,
            "uncertainty_notes": list(ctx.context.uncertain_observations),
        }

    async def _node_generate_proposal(self, state: InvestigationState) -> dict[str, Any]:
        attempts = state.get("model_attempts", 0)
        if attempts >= self._limits.max_model_attempts:
            return {
                "failure_reason": "budget_exhausted",
                "error_detail": "model attempt budget exhausted",
                "provider_outcome": "budget_exhausted",
            }
        if self._provider is None:
            return {
                "failure_reason": "investigator_not_configured",
                "error_detail": "no model provider is configured",
                "provider_outcome": "not_configured",
            }

        ctx = state["context"]
        tracker = _active_tracker.get()
        if tracker is not None:
            tracker.model_requests_initiated = attempts + 1
            tracker.provider_outcome = "in_flight"

        req = ModelRequest(
            incident_id=state["incident_id"],
            opening_event_id=state["opening_event_id"],
            snapshot_id=ctx.context.snapshot_id,
            evidence_content_digest=ctx.evidence_content_digest,
            context_json=state["context_json"],
            attempt=attempts + 1,
            validation_feedback=state.get("validation_feedback"),
            partial_evidence_warning=state.get("partial_evidence_warning"),
        )
        try:
            resp = await self._provider.generate_rca(req)
        except ProviderTimeoutError as exc:
            if tracker is not None:
                tracker.provider_outcome = "timeout"
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "timeout",
                "error_detail": _truncate_utf8(str(exc), 512),
                "provider_outcome": "timeout",
            }
        except ProviderRefusalError as exc:
            if tracker is not None:
                tracker.model_responses_completed += 1
                tracker.provider_outcome = "refused"
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "provider_refusal",
                "error_detail": _truncate_utf8(str(exc), 512),
                "provider_outcome": "refused",
            }
        except ProviderTruncatedError as exc:
            if tracker is not None:
                tracker.model_responses_completed += 1
                tracker.provider_outcome = "truncated"
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "output_truncated",
                "error_detail": _truncate_utf8(str(exc), 512),
                "provider_outcome": "truncated",
            }
        except ProviderError as exc:
            if tracker is not None:
                tracker.provider_outcome = "error"
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "provider_error",
                "error_detail": _truncate_utf8(str(exc), 512),
                "provider_outcome": "error",
            }

        if tracker is not None:
            tracker.model_responses_completed += 1

        if isinstance(resp, ProviderResponse):
            raw = resp.raw_text
            provider_name = resp.provider_name
            model_ver = resp.model_version
            finish_reason = resp.finish_reason
            merged_usage = _merge_usage(state.get("usage"), resp.usage)
            if tracker is not None:
                tracker.provider_name = provider_name
                tracker.model_version = model_ver
                tracker.finish_reason = finish_reason
                tracker.usage = merged_usage
                tracker.provider_outcome = "ok"
        elif isinstance(resp, str):
            raw = resp
            provider_name = state.get("provider_name") or "scripted"
            model_ver = state.get("model_version")
            finish_reason = state.get("finish_reason")
            merged_usage = state.get("usage")
            if tracker is not None:
                tracker.provider_name = provider_name
                tracker.provider_outcome = "ok"
        else:
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "malformed_output",
                "error_detail": "model provider returned unsupported output type",
                "provider_outcome": "malformed",
            }

        if len(raw.encode("utf-8")) > self._limits.max_output_bytes:
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "budget_exhausted",
                "error_detail": f"model output exceeded max_output_bytes ({self._limits.max_output_bytes})",
                "provider_name": provider_name,
                "model_version": model_ver,
                "finish_reason": finish_reason,
                "usage": merged_usage,
                "provider_outcome": "oversized_output",
            }

        return {
            "model_attempts": attempts + 1,
            "raw_output": raw,
            "failure_reason": None,
            "error_detail": None,
            "provider_name": provider_name,
            "model_version": model_ver,
            "finish_reason": finish_reason,
            "usage": merged_usage,
            "provider_outcome": "ok",
        }

    async def _node_validate_proposal(self, state: InvestigationState) -> dict[str, Any]:
        raw = state.get("raw_output") or ""
        try:
            parsed = json.loads(
                raw,
                parse_constant=lambda c: (_ for _ in ()).throw(ValueError(f"non-finite constant {c!r}")),
            )
        except (ValueError, json.JSONDecodeError) as exc:
            return self._record_validation_error("malformed_output", f"invalid JSON from model: {exc}", state)

        try:
            if "snapshot" in state and state["snapshot"] is not None:
                proposal = validate_rca_proposal(
                    parsed,
                    state["snapshot"],
                    state["context"].evidence_content_digest,
                )
            else:
                proposal = validate_rca_proposal_against_context(
                    parsed,
                    state["context"].context,
                    state["context"].evidence_content_digest,
                )
        except ProposalValidationError as exc:
            return self._record_validation_error("validation_failed", str(exc), state)

        # Require explicit uncertainty notes when evidence coverage is partial.
        if state["context"].context.data_sufficiency == "partial" and len(proposal.uncertainty_notes) == 0:
            return self._record_validation_error(
                "validation_failed",
                "partial evidence requires non-empty uncertainty_notes in proposal",
                state,
            )

        return {
            "status": "completed",
            "proposal": proposal,
            "failure_reason": None,
            "error_detail": None,
            "validation_feedback": None,
            "validation_outcome": "valid",
            "uncertainty_notes": list(proposal.uncertainty_notes),
        }

    def _record_validation_error(
        self,
        reason: FailureReason,
        detail: str,
        state: InvestigationState,
    ) -> dict[str, Any]:
        safe_detail = _truncate_utf8(detail, self._limits.max_feedback_bytes)
        retries = state.get("validation_retries", 0)
        attempts = state.get("model_attempts", 0)
        tracker = _active_tracker.get()
        if retries < self._limits.max_validation_retries and attempts < self._limits.max_model_attempts:
            if tracker is not None:
                tracker.validation_retries = retries + 1
                tracker.validation_outcome = reason
            return {
                "validation_retries": retries + 1,
                "validation_feedback": safe_detail,
                "failure_reason": reason,
                "error_detail": safe_detail,
                "validation_outcome": reason,
                "proposal": None,
            }
        if tracker is not None:
            tracker.validation_outcome = reason
        return {
            "validation_feedback": safe_detail,
            "failure_reason": reason,
            "error_detail": safe_detail,
            "validation_outcome": reason,
            "proposal": None,
        }

    async def _node_finalize_failure(self, state: InvestigationState) -> dict[str, Any]:
        reason = state.get("failure_reason") or "validation_failed"
        status: Literal["insufficient_evidence", "failed"] = (
            "insufficient_evidence" if reason == "insufficient_evidence" else "failed"
        )
        return {
            "status": status,
            "proposal": None,
            "failure_reason": reason,
            "error_detail": state.get("error_detail") or reason,
        }

    def _route_after_fetch(self, state: InvestigationState) -> str:
        return "fail" if state.get("failure_reason") is not None else "prepare"

    def _route_after_assess(self, state: InvestigationState) -> str:
        return "fail" if state.get("failure_reason") is not None else "generate"

    def _route_after_generate(self, state: InvestigationState) -> str:
        return "fail" if state.get("failure_reason") is not None else "validate"

    def _route_after_validate(self, state: InvestigationState) -> str:
        if state.get("proposal") is not None:
            return "done"
        if (
            state.get("validation_retries", 0) <= self._limits.max_validation_retries
            and state.get("model_attempts", 0) < self._limits.max_model_attempts
            and state.get("validation_feedback") is not None
        ):
            return "retry"
        return "fail"

    async def run(self, incident_id: str, opening_event_id: str) -> InvestigationResult:
        started = time.monotonic()
        tracker = _RunTracker()
        token = _active_tracker.set(tracker)
        initial: InvestigationState = {
            "incident_id": incident_id,
            "opening_event_id": opening_event_id,
            "evidence_fetches": 0,
            "model_attempts": 0,
            "validation_retries": 0,
            "uncertainty_notes": [],
            "provider_outcome": "not_run",
            "validation_outcome": "not_run",
        }

        def _duration_ms() -> float:
            return round((time.monotonic() - started) * 1000.0, 3)

        def _interrupted_result(reason: FailureReason, detail: str, outcome: str) -> InvestigationResult:
            return InvestigationResult(
                incident_id=incident_id,
                opening_event_id=opening_event_id,
                status="failed",
                failure_reason=reason,
                error_detail=detail,
                attempts=InvestigationAttempts(
                    evidence_fetches=tracker.evidence_fetches,
                    model_attempts=tracker.model_requests_initiated,
                    validation_retries=tracker.validation_retries,
                    model_requests_initiated=tracker.model_requests_initiated,
                    model_responses_completed=tracker.model_responses_completed,
                ),
                uncertainty_notes=[],
                telemetry=InvestigationTelemetry(
                    prompt_version=PROMPT_VERSION,
                    provider_name=tracker.provider_name,
                    configured_model=self._configured_model_name(),
                    model_version=tracker.model_version,
                    finish_reason=tracker.finish_reason,
                    duration_ms=_duration_ms(),
                    provider_outcome=outcome,
                    validation_outcome=tracker.validation_outcome,
                    usage=_usage_to_model(tracker.usage),
                ),
            )

        try:
            final_state: InvestigationState = await asyncio.wait_for(
                self._graph.ainvoke(initial, config={"recursion_limit": self._limits.recursion_limit}),
                timeout=self._limits.overall_timeout_seconds,
            )
        except TimeoutError:
            return _interrupted_result(
                "timeout",
                f"investigation exceeded overall deadline ({self._limits.overall_timeout_seconds}s)",
                "timeout",
            )
        except asyncio.CancelledError:
            return _interrupted_result("canceled", "investigation canceled by caller", "canceled")
        except GraphRecursionError:
            return _interrupted_result(
                "budget_exhausted",
                f"langgraph recursion limit ({self._limits.recursion_limit}) exceeded",
                "budget_exhausted",
            )
        finally:
            _active_tracker.reset(token)

        ctx = final_state.get("context")
        attempts = InvestigationAttempts(
            evidence_fetches=final_state.get("evidence_fetches", 0),
            model_attempts=final_state.get("model_attempts", 0),
            validation_retries=final_state.get("validation_retries", 0),
            model_requests_initiated=tracker.model_requests_initiated,
            model_responses_completed=tracker.model_responses_completed,
        )
        status = final_state.get("status", "failed")
        telemetry = InvestigationTelemetry(
            prompt_version=PROMPT_VERSION,
            provider_name=final_state.get("provider_name"),
            configured_model=self._configured_model_name(),
            model_version=final_state.get("model_version"),
            finish_reason=final_state.get("finish_reason"),
            duration_ms=_duration_ms(),
            provider_outcome=final_state.get("provider_outcome", "not_run"),
            validation_outcome=final_state.get("validation_outcome", "not_run"),
            usage=_usage_to_model(final_state.get("usage")),
        )
        return InvestigationResult(
            incident_id=incident_id,
            opening_event_id=opening_event_id,
            status=status,
            failure_reason=(
                None if status == "completed" else (final_state.get("failure_reason") or "validation_failed")
            ),
            error_detail=None if status == "completed" else final_state.get("error_detail"),
            snapshot_id=ctx.context.snapshot_id if ctx is not None else None,
            evidence_content_digest=ctx.evidence_content_digest if ctx is not None else None,
            coverage_status=ctx.context.coverage_status if ctx is not None else None,
            data_sufficiency=ctx.context.data_sufficiency if ctx is not None else None,
            attempts=attempts,
            proposal=final_state.get("proposal") if status == "completed" else None,
            uncertainty_notes=list(final_state.get("uncertainty_notes", [])),
            telemetry=telemetry,
        )

    async def run_from_frozen_context(
        self,
        req: FrozenInvestigationExecutionRequest,
        *,
        expected_provider_name: str | None = None,
    ) -> InvestigationResult:
        """Execute bounded RCA strictly over pre-prepared canonical frozen context bytes.

        NEVER calls evidence_client.fetch_evidence; evidence_fetches is always 0.
        """
        started = time.monotonic()

        def _pre_model_error(reason: FailureReason, detail: str) -> InvestigationResult:
            return InvestigationResult(
                incident_id=req.incident_id,
                opening_event_id=req.opening_event_id,
                status="failed",
                failure_reason=reason,
                error_detail=_truncate_utf8(detail, 512),
                snapshot_id=req.snapshot_id,
                evidence_content_digest=req.evidence_content_digest,
                attempts=InvestigationAttempts(
                    evidence_fetches=0,
                    model_attempts=0,
                    validation_retries=0,
                    model_requests_initiated=0,
                    model_responses_completed=0,
                ),
                uncertainty_notes=[],
                telemetry=InvestigationTelemetry(
                    prompt_version=PROMPT_VERSION,
                    provider_name=expected_provider_name,
                    configured_model=self._configured_model_name(),
                    duration_ms=round((time.monotonic() - started) * 1000.0, 3),
                    provider_outcome="not_run",
                    validation_outcome="pre_model_rejected",
                ),
            )

        raw_bytes = req.frozen_context_json.encode("utf-8")
        if len(raw_bytes) > self._limits.max_input_bytes:
            return _pre_model_error(
                "evidence_bad_request",
                f"frozen_context_json exceeded max_input_bytes ({self._limits.max_input_bytes})",
            )

        actual_digest = compute_digest_from_canonical_json(req.frozen_context_json)
        if actual_digest != req.evidence_content_digest:
            return _pre_model_error(
                "evidence_validation_failed",
                "frozen_context_json SHA-256 digest does not match evidence_content_digest",
            )

        try:
            parsed = json.loads(
                req.frozen_context_json,
                parse_constant=lambda c: (_ for _ in ()).throw(ValueError(f"non-finite constant {c!r}")),
            )
            if not isinstance(parsed, dict):
                return _pre_model_error("evidence_validation_failed", "frozen context must be a JSON object")
            payload = InvestigationContextPayload.model_validate(parsed)
        except (ValueError, json.JSONDecodeError, ValidationError) as exc:
            return _pre_model_error("evidence_validation_failed", f"invalid frozen context payload: {exc}")

        if payload.incident_id != req.incident_id:
            return _pre_model_error("evidence_validation_failed", "frozen context incident_id mismatch")
        if payload.opening_event_id != req.opening_event_id:
            return _pre_model_error("evidence_validation_failed", "frozen context opening_event_id mismatch")
        if payload.snapshot_id != req.snapshot_id:
            return _pre_model_error("evidence_validation_failed", "frozen context snapshot_id mismatch")

        if req.prompt_version != PROMPT_VERSION:
            return _pre_model_error(
                "evidence_bad_request",
                f"prompt_version mismatch (requested={req.prompt_version}, active={PROMPT_VERSION})",
            )
        active_model = self._configured_model_name()
        if active_model is not None and req.configured_model != active_model:
            return _pre_model_error(
                "evidence_bad_request",
                f"configured_model mismatch (requested={req.configured_model}, active={active_model})",
            )
        if expected_provider_name is not None and req.provider_name != expected_provider_name:
            return _pre_model_error(
                "evidence_bad_request",
                f"provider_name mismatch (requested={req.provider_name}, active={expected_provider_name})",
            )

        ctx = InvestigationContext(
            evidence_content_digest=actual_digest,
            frozen_context_json=req.frozen_context_json,
            context=payload,
        )

        tracker = _RunTracker()
        token = _active_tracker.set(tracker)
        initial: InvestigationState = {
            "incident_id": req.incident_id,
            "opening_event_id": req.opening_event_id,
            "context": ctx,
            "context_json": req.frozen_context_json,
            "evidence_fetches": 0,
            "model_attempts": 0,
            "validation_retries": 0,
            "uncertainty_notes": [],
            "provider_outcome": "not_run",
            "validation_outcome": "not_run",
        }

        def _duration_ms() -> float:
            return round((time.monotonic() - started) * 1000.0, 3)

        def _interrupted_result(reason: FailureReason, detail: str, outcome: str) -> InvestigationResult:
            return InvestigationResult(
                incident_id=req.incident_id,
                opening_event_id=req.opening_event_id,
                status="failed",
                failure_reason=reason,
                error_detail=detail,
                snapshot_id=req.snapshot_id,
                evidence_content_digest=actual_digest,
                coverage_status=payload.coverage_status,
                data_sufficiency=payload.data_sufficiency,
                attempts=InvestigationAttempts(
                    evidence_fetches=0,
                    model_attempts=tracker.model_requests_initiated,
                    validation_retries=tracker.validation_retries,
                    model_requests_initiated=tracker.model_requests_initiated,
                    model_responses_completed=tracker.model_responses_completed,
                ),
                uncertainty_notes=[],
                telemetry=InvestigationTelemetry(
                    prompt_version=PROMPT_VERSION,
                    provider_name=tracker.provider_name or expected_provider_name,
                    configured_model=active_model,
                    model_version=tracker.model_version,
                    finish_reason=tracker.finish_reason,
                    duration_ms=_duration_ms(),
                    provider_outcome=outcome,
                    validation_outcome=tracker.validation_outcome,
                    usage=_usage_to_model(tracker.usage),
                ),
            )

        try:
            final_state: InvestigationState = await asyncio.wait_for(
                self._frozen_graph.ainvoke(
                    initial,
                    config={"recursion_limit": self._limits.recursion_limit},
                ),
                timeout=self._limits.overall_timeout_seconds,
            )
        except TimeoutError:
            return _interrupted_result(
                "timeout",
                f"frozen investigation exceeded overall deadline ({self._limits.overall_timeout_seconds}s)",
                "timeout",
            )
        except asyncio.CancelledError:
            return _interrupted_result("canceled", "frozen investigation canceled by caller", "canceled")
        except GraphRecursionError:
            return _interrupted_result(
                "budget_exhausted",
                f"langgraph recursion limit ({self._limits.recursion_limit}) exceeded",
                "budget_exhausted",
            )
        finally:
            _active_tracker.reset(token)

        attempts = InvestigationAttempts(
            evidence_fetches=0,
            model_attempts=final_state.get("model_attempts", 0),
            validation_retries=final_state.get("validation_retries", 0),
            model_requests_initiated=tracker.model_requests_initiated,
            model_responses_completed=tracker.model_responses_completed,
        )
        status = final_state.get("status", "failed")
        telemetry = InvestigationTelemetry(
            prompt_version=PROMPT_VERSION,
            provider_name=final_state.get("provider_name") or expected_provider_name,
            configured_model=active_model,
            model_version=final_state.get("model_version"),
            finish_reason=final_state.get("finish_reason"),
            duration_ms=_duration_ms(),
            provider_outcome=final_state.get("provider_outcome", "not_run"),
            validation_outcome=final_state.get("validation_outcome", "not_run"),
            usage=_usage_to_model(final_state.get("usage")),
        )
        return InvestigationResult(
            incident_id=req.incident_id,
            opening_event_id=req.opening_event_id,
            status=status,
            failure_reason=(
                None if status == "completed" else (final_state.get("failure_reason") or "validation_failed")
            ),
            error_detail=None if status == "completed" else final_state.get("error_detail"),
            snapshot_id=req.snapshot_id,
            evidence_content_digest=actual_digest,
            coverage_status=payload.coverage_status,
            data_sufficiency=payload.data_sufficiency,
            attempts=attempts,
            proposal=final_state.get("proposal") if status == "completed" else None,
            uncertainty_notes=list(final_state.get("uncertainty_notes", [])),
            telemetry=telemetry,
        )
