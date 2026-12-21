"""Narrow asynchronous model-provider boundary for ChaosPilot investigations.

Deterministic tests inject scripted fake implementations conforming to ModelProvider.
Real provider adapters (e.g. GeminiProvider) live in separate modules.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Protocol, runtime_checkable


class ProviderError(Exception):
    """Raised by a ModelProvider when generation fails."""


class ProviderTimeoutError(ProviderError):
    """Raised by a ModelProvider when a model call times out."""


class ProviderRefusalError(ProviderError):
    """Raised by a ModelProvider when safety/policy blocks or refuses generation."""


class ProviderTruncatedError(ProviderError):
    """Raised by a ModelProvider when output is truncated (e.g. MAX_TOKENS)."""


@dataclass(frozen=True)
class UsageReport:
    """Provider-reported token usage counts (None when omitted; never fabricated)."""

    prompt_tokens: int | None = None
    output_tokens: int | None = None
    thought_tokens: int | None = None
    cached_tokens: int | None = None
    total_tokens: int | None = None


@dataclass(frozen=True)
class ProviderResponse:
    """Structured return value carrying raw model text plus optional provider metadata."""

    raw_text: str
    provider_name: str = "unknown"
    model_version: str | None = None
    finish_reason: str | None = None
    usage: UsageReport | None = None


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

    async def generate_rca(self, request: ModelRequest) -> str | ProviderResponse:
        """Return a raw JSON string or ProviderResponse matching contracts/rca-proposal.v1.schema.json."""
        ...
