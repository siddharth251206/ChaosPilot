"""Minimal FastAPI service exposing health probes and deterministic evidence preparation.

Does NOT execute LangGraph, external LLM calls, incident mutations, or recovery actions.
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
from investigator.models import InvestigationRequest


def create_app(
    settings: Settings | None = None,
    evidence_client: EvidenceClient | None = None,
) -> FastAPI:
    cfg = settings if settings is not None else load_settings()
    logging.basicConfig(level=cfg.log_level, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    logger = logging.getLogger("chaospilot.investigator")

    owns_client = evidence_client is None

    @asynccontextmanager
    async def lifespan(app: FastAPI) -> AsyncIterator[None]:
        if owns_client:
            app.state.evidence_client = EvidenceClient(cfg)
        else:
            app.state.evidence_client = evidence_client
        try:
            yield
        finally:
            if owns_client:
                await app.state.evidence_client.aclose()

    app = FastAPI(
        title="ChaosPilot Investigation Service",
        version=__version__,
        lifespan=lifespan,
    )
    app.state.settings = cfg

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

    return app
