"""Bounded LangGraph workflow orchestrating read-only RCA investigations.

Deterministic evidence collection, context preparation, and citation validation
are strictly separated from the injected probabilistic ModelProvider.
"""

from __future__ import annotations

import asyncio
import json
from dataclasses import dataclass
from typing import Any, Literal, TypedDict

from langgraph.errors import GraphRecursionError
from langgraph.graph import END, START, StateGraph

from investigator.context_builder import InvestigationContext, build_investigation_context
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
    InvestigationAttempts,
    InvestigationResult,
    RCAProposal,
)
from investigator.provider import ModelProvider, ModelRequest, ProviderError, ProviderTimeoutError
from investigator.validator import ProposalValidationError, validate_rca_proposal


@dataclass(frozen=True)
class GraphLimits:
    """Configurable execution safety bounds (Phase 8.3 provisional defaults)."""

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


def _truncate_utf8(text: str, max_bytes: int) -> str:
    encoded = text.encode("utf-8")
    if len(encoded) <= max_bytes:
        return text
    return encoded[:max_bytes].decode("utf-8", errors="ignore")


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

    @property
    def limits(self) -> GraphLimits:
        return self._limits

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

    async def _node_fetch_evidence(self, state: InvestigationState) -> dict[str, Any]:
        fetches = state.get("evidence_fetches", 0)
        if fetches >= self._limits.max_evidence_fetches:
            return {"failure_reason": "budget_exhausted", "error_detail": "evidence fetch budget exhausted"}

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
                "uncertainty_notes": list(ctx.context.uncertain_observations)
                or ["Evidence snapshot is unavailable or contains zero usable metrics."],
            }
        if self._provider is None:
            return {
                "status": "failed",
                "failure_reason": "investigator_not_configured",
                "error_detail": "no model provider is configured for this service",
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
            return {"failure_reason": "budget_exhausted", "error_detail": "model attempt budget exhausted"}
        if self._provider is None:
            return {
                "failure_reason": "investigator_not_configured",
                "error_detail": "no model provider is configured",
            }

        ctx = state["context"]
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
            raw = await self._provider.generate_rca(req)
        except ProviderTimeoutError as exc:
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "timeout",
                "error_detail": _truncate_utf8(str(exc), 512),
            }
        except ProviderError as exc:
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "provider_error",
                "error_detail": _truncate_utf8(str(exc), 512),
            }

        if not isinstance(raw, str):
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "malformed_output",
                "error_detail": "model provider returned non-string output",
            }
        if len(raw.encode("utf-8")) > self._limits.max_output_bytes:
            return {
                "model_attempts": attempts + 1,
                "failure_reason": "budget_exhausted",
                "error_detail": f"model output exceeded max_output_bytes ({self._limits.max_output_bytes})",
            }

        return {
            "model_attempts": attempts + 1,
            "raw_output": raw,
            "failure_reason": None,
            "error_detail": None,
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
            proposal = validate_rca_proposal(
                parsed,
                state["snapshot"],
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
        if retries < self._limits.max_validation_retries and attempts < self._limits.max_model_attempts:
            return {
                "validation_retries": retries + 1,
                "validation_feedback": safe_detail,
                "failure_reason": reason,
                "error_detail": safe_detail,
                "proposal": None,
            }
        return {
            "validation_feedback": safe_detail,
            "failure_reason": reason,
            "error_detail": safe_detail,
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
        initial: InvestigationState = {
            "incident_id": incident_id,
            "opening_event_id": opening_event_id,
            "evidence_fetches": 0,
            "model_attempts": 0,
            "validation_retries": 0,
            "uncertainty_notes": [],
        }

        try:
            final_state: InvestigationState = await asyncio.wait_for(
                self._graph.ainvoke(initial, config={"recursion_limit": self._limits.recursion_limit}),
                timeout=self._limits.overall_timeout_seconds,
            )
        except TimeoutError:
            return InvestigationResult(
                incident_id=incident_id,
                opening_event_id=opening_event_id,
                status="failed",
                failure_reason="timeout",
                error_detail=f"investigation exceeded overall deadline ({self._limits.overall_timeout_seconds}s)",
                attempts=InvestigationAttempts(evidence_fetches=0, model_attempts=0, validation_retries=0),
                uncertainty_notes=[],
            )
        except asyncio.CancelledError:
            return InvestigationResult(
                incident_id=incident_id,
                opening_event_id=opening_event_id,
                status="failed",
                failure_reason="canceled",
                error_detail="investigation canceled by caller",
                attempts=InvestigationAttempts(evidence_fetches=0, model_attempts=0, validation_retries=0),
                uncertainty_notes=[],
            )
        except GraphRecursionError:
            return InvestigationResult(
                incident_id=incident_id,
                opening_event_id=opening_event_id,
                status="failed",
                failure_reason="budget_exhausted",
                error_detail=f"langgraph recursion limit ({self._limits.recursion_limit}) exceeded",
                attempts=InvestigationAttempts(evidence_fetches=0, model_attempts=0, validation_retries=0),
                uncertainty_notes=[],
            )

        ctx = final_state.get("context")
        attempts = InvestigationAttempts(
            evidence_fetches=final_state.get("evidence_fetches", 0),
            model_attempts=final_state.get("model_attempts", 0),
            validation_retries=final_state.get("validation_retries", 0),
        )
        status = final_state.get("status", "failed")
        return InvestigationResult(
            incident_id=incident_id,
            opening_event_id=opening_event_id,
            status=status,
            failure_reason=None
            if status == "completed"
            else (final_state.get("failure_reason") or "validation_failed"),
            error_detail=None if status == "completed" else final_state.get("error_detail"),
            snapshot_id=ctx.context.snapshot_id if ctx is not None else None,
            evidence_content_digest=ctx.evidence_content_digest if ctx is not None else None,
            coverage_status=ctx.context.coverage_status if ctx is not None else None,
            data_sufficiency=ctx.context.data_sufficiency if ctx is not None else None,
            attempts=attempts,
            proposal=final_state.get("proposal") if status == "completed" else None,
            uncertainty_notes=list(final_state.get("uncertainty_notes", [])),
        )
