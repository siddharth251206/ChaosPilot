"""Narrow asynchronous model-provider boundary for ChaosPilot investigations.

No external LLM API calls live here (deferred to Phase 8.4). Deterministic tests
inject scripted fake implementations conforming to ModelProvider.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Protocol, runtime_checkable


class ProviderError(Exception):
    """Raised by a ModelProvider when generation fails."""


class ProviderTimeoutError(ProviderError):
    """Raised by a ModelProvider when a model call times out."""


@dataclass(frozen=True)
class ModelRequest:
    """Bounded, immutable input handed to a ModelProvider."""

    incident_id: str
    opening_event_id: str
    snapshot_id: str
    evidence_content_digest: str
    context_json: str
    attempt: int
    validation_feedback: str | None = None
    partial_evidence_warning: str | None = None


@runtime_checkable
class ModelProvider(Protocol):
    """Async interface for structured RCA generation from prepared evidence context."""

    async def generate_rca(self, request: ModelRequest) -> str:
        """Return a raw JSON string matching contracts/rca-proposal.v1.schema.json."""
        ...
