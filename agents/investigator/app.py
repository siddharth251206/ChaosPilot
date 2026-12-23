"""Minimal FastAPI service exposing health probes, context preparation, and bounded LangGraph execution.

Does NOT call external LLM APIs (deferred to Phase 8.4), mutate incidents, or execute recovery actions.
A missing configured ModelProvider returns an explicit HTTP 503 investigator_not_configured response.
"""

from __future__ import annotations

import logging
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from fastapi import FastAPI, HTTPException, Response
from fastapi.responses import JSONResponse

from investigator import __version__
from investigator.config import Settings, load_settings
from investigator.context_builder import InvestigationContext, build_investigation_context
from investigator.evidence_client import (
    EvidenceBadRequestError,
    EvidenceClient,
    EvidenceNotFoundError,
    EvidenceUnavailableError,
    EvidenceValidationError,
)
from investigator.gemini_provider import GeminiConfig, GeminiProvider
from investigator.graph import GraphLimits, InvestigationWorkflow
from investigator.models import (
    FrozenInvestigationExecutionRequest,
    InvestigationExecutionRequest,
    InvestigationRequest,
    InvestigationResult,
)
from investigator.provider import ModelProvider


def create_app(
    settings: Settings | None = None,
    evidence_client: EvidenceClient | None = None,
    model_provider: ModelProvider | None = None,
    graph_limits: GraphLimits | None = None,
) -> FastAPI:
    cfg = settings if settings is not None else load_settings()
    logging.basicConfig(level=cfg.log_level, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    logger = logging.getLogger("chaospilot.investigator")

    owns_client = evidence_client is None
    owns_provider = False
    active_provider: ModelProvider | None = model_provider
    if active_provider is None and cfg.gemini_enabled:
        active_provider = GeminiProvider(
            GeminiConfig(
                api_key=cfg.gemini_api_key,
                model=cfg.gemini_model,
                base_url=cfg.gemini_base_url,
                request_timeout_seconds=cfg.gemini_timeout_seconds,
                max_output_tokens=cfg.gemini_max_output_tokens,
            )
        )
        owns_provider = True

    limits = (
        graph_limits
        if graph_limits is not None
        else GraphLimits(
            max_model_attempts=cfg.max_model_attempts,
            max_validation_retries=cfg.max_validation_retries,
            overall_timeout_seconds=cfg.workflow_timeout_seconds,
            max_samples_in_context=cfg.max_samples_in_context,
        )
    )

    @asynccontextmanager
    async def lifespan(app: FastAPI) -> AsyncIterator[None]:
        if owns_client:
            app.state.evidence_client = EvidenceClient(cfg)
        else:
            app.state.evidence_client = evidence_client
        app.state.model_provider = active_provider
        app.state.workflow = InvestigationWorkflow(
            app.state.evidence_client,
            active_provider,
            limits=limits,
        )
        try:
            yield
        finally:
            if owns_provider and isinstance(active_provider, GeminiProvider):
                await active_provider.aclose()
            if owns_client:
                await app.state.evidence_client.aclose()

    app = FastAPI(
        title="ChaosPilot Investigation Service",
        version=__version__,
        lifespan=lifespan,
    )
    app.state.settings = cfg
    app.state.model_provider = active_provider

    @app.api_route("/healthz", methods=["GET", "HEAD"])
    async def healthz() -> JSONResponse:
        return JSONResponse({"status": "alive"})

    @app.api_route("/readyz", methods=["GET", "HEAD"])
    async def readyz() -> JSONResponse:
        return JSONResponse({"status": "ready"})

    @app.post("/api/v1/investigations/prepare", response_model=InvestigationContext)
    async def prepare_investigation(req: InvestigationRequest, response: Response) -> InvestigationContext:
        client: EvidenceClient = app.state.evidence_client
        try:
            snapshot = await client.fetch_evidence(req.incident_id, req.opening_event_id)
        except EvidenceBadRequestError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        except EvidenceNotFoundError as exc:
            raise HTTPException(status_code=404, detail=str(exc)) from exc
        except EvidenceUnavailableError as exc:
            logger.warning("evidence upstream unavailable: %s", exc)
            raise HTTPException(status_code=503, detail=str(exc)) from exc
        except EvidenceValidationError as exc:
            logger.error("evidence validation failed: %s", exc)
            raise HTTPException(status_code=502, detail=str(exc)) from exc

        response.headers["X-ChaosPilot-Mode"] = "prepare_only"
        return build_investigation_context(
            snapshot,
            max_samples_per_series=cfg.max_samples_in_context,
        )

    @app.post("/api/v1/investigations", response_model=InvestigationResult)
    async def run_investigation(req: InvestigationExecutionRequest, response: Response) -> JSONResponse:
        if app.state.model_provider is None:
            return JSONResponse(
                status_code=503,
                content={
                    "error": "investigator_not_configured",
                    "message": "no model provider is configured; refusing to fabricate an RCA result",
                },
            )
        workflow: InvestigationWorkflow = app.state.workflow
        result = await workflow.run(req.incident_id, req.opening_event_id)
        response.headers["X-ChaosPilot-Mode"] = "investigate"
        status_code = 200
        if result.status == "failed" and result.failure_reason in (
            "evidence_unavailable",
            "timeout",
            "provider_error",
            "investigator_not_configured",
        ):
            status_code = 503
        elif result.status == "failed" and result.failure_reason == "evidence_not_found":
            status_code = 404
        elif result.status == "failed" and result.failure_reason == "evidence_bad_request":
            status_code = 400
        return JSONResponse(
            status_code=status_code,
            content=result.model_dump(mode="json", exclude_none=True),
            headers={"X-ChaosPilot-Mode": "investigate"},
        )

    @app.post("/api/v1/investigations/execute-frozen", response_model=InvestigationResult)
    async def execute_frozen_investigation(req: FrozenInvestigationExecutionRequest) -> JSONResponse:
        provider = app.state.model_provider
        if provider is None:
            return JSONResponse(
                status_code=503,
                content={
                    "error": "investigator_not_configured",
                    "message": "no model provider is configured; refusing to fabricate an RCA result",
                },
            )
        provider_name = (
            "gemini" if isinstance(provider, GeminiProvider) else getattr(provider, "provider_name", None)
        )
        workflow: InvestigationWorkflow = app.state.workflow
        result = await workflow.run_from_frozen_context(
            req,
            expected_provider_name=provider_name
            if isinstance(provider_name, str) and provider_name
            else None,
        )
        status_code = 200
        if result.status == "failed" and result.failure_reason in (
            "evidence_bad_request",
            "evidence_validation_failed",
        ):
            status_code = 400
        elif result.status == "failed" and result.failure_reason in (
            "evidence_unavailable",
            "timeout",
            "provider_error",
            "investigator_not_configured",
        ):
            status_code = 503
        return JSONResponse(
            status_code=status_code,
            content=result.model_dump(mode="json", exclude_none=True),
            headers={"X-ChaosPilot-Mode": "execute_frozen"},
        )

    return app
