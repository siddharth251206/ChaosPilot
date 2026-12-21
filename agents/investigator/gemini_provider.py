"""Google Gemini REST API adapter implementing ModelProvider over httpx.

Uses the documented generateContent REST endpoint directly (x-goog-api-key header,
never URL query parameters) so there are zero hidden SDK retries, zero extra SDK
dependencies, strict streaming response caps, and full async cancellation support.

No network request is performed on import or when Gemini is disabled.
"""

from __future__ import annotations

import asyncio
import json
import re
from dataclasses import dataclass
from typing import Any
from urllib.parse import urlparse

import httpx

from investigator.prompts import (
    GEMINI_RCA_RESPONSE_SCHEMA,
    SYSTEM_INSTRUCTION,
    build_user_prompt,
)
from investigator.provider import (
    ModelRequest,
    ProviderError,
    ProviderRefusalError,
    ProviderResponse,
    ProviderTimeoutError,
    ProviderTruncatedError,
    UsageReport,
)

DEFAULT_GEMINI_BASE_URL = "https://generativelanguage.googleapis.com"
MODEL_ID_RE = re.compile(r"^[a-zA-Z0-9._-]{1,128}$")
REFUSAL_FINISH_REASONS = frozenset(
    {
        "SAFETY",
        "RECITATION",
        "BLOCKLIST",
        "PROHIBITED_CONTENT",
        "SPII",
        "IMAGE_SAFETY",
    }
)


@dataclass(frozen=True)
class GeminiConfig:
    """Validated configuration for the Gemini REST provider (never logs api_key)."""

    api_key: str
    model: str
    base_url: str = DEFAULT_GEMINI_BASE_URL
    request_timeout_seconds: float = 15.0
    max_output_tokens: int = 2048
    max_response_bytes: int = 256 * 1024
    temperature: float = 0.0

    def __post_init__(self) -> None:
        if not self.api_key or not self.api_key.strip():
            raise ValueError("CHAOSPILOT_GEMINI_API_KEY must be set when Gemini is enabled")
        model = self.model.strip()
        if not MODEL_ID_RE.match(model):
            raise ValueError(f"invalid Gemini model identifier: {self.model!r}")
        object.__setattr__(self, "model", model)

        base = self.base_url.strip().rstrip("/")
        parsed = urlparse(base)
        if parsed.scheme not in ("https", "http") or not parsed.netloc:
            raise ValueError("Gemini base URL must be a valid http/https URL")
        if parsed.username is not None or parsed.password is not None:
            raise ValueError("Gemini base URL must not embed credentials")
        if parsed.query or parsed.fragment:
            raise ValueError("Gemini base URL must not include query or fragment")
        object.__setattr__(self, "base_url", base)

        if self.request_timeout_seconds <= 0 or self.request_timeout_seconds > 60:
            raise ValueError("Gemini request_timeout_seconds must be in (0, 60]")
        if self.max_output_tokens < 64 or self.max_output_tokens > 8192:
            raise ValueError("Gemini max_output_tokens must be in [64, 8192]")
        if self.max_response_bytes < 1024 or self.max_response_bytes > 2 * 1024 * 1024:
            raise ValueError("Gemini max_response_bytes must be in [1024, 2097152]")
        if self.temperature < 0.0 or self.temperature > 2.0:
            raise ValueError("Gemini temperature must be in [0.0, 2.0]")

    def __repr__(self) -> str:
        return (
            f"GeminiConfig(model={self.model!r}, base_url={self.base_url!r}, "
            f"request_timeout_seconds={self.request_timeout_seconds}, "
            f"max_output_tokens={self.max_output_tokens}, api_key='***REDACTED***')"
        )


def _int_or_none(mapping: dict[str, Any], key: str) -> int | None:
    val = mapping.get(key)
    if isinstance(val, int) and not isinstance(val, bool) and val >= 0:
        return val
    return None


def _parse_usage(raw_usage: Any) -> UsageReport | None:
    if not isinstance(raw_usage, dict):
        return None
    prompt_t = _int_or_none(raw_usage, "promptTokenCount")
    output_t = _int_or_none(raw_usage, "candidatesTokenCount")
    thought_t = _int_or_none(raw_usage, "thoughtsTokenCount")
    cached_t = _int_or_none(raw_usage, "cachedContentTokenCount")
    total_t = _int_or_none(raw_usage, "totalTokenCount")
    if all(v is None for v in (prompt_t, output_t, thought_t, cached_t, total_t)):
        return None
    return UsageReport(
        prompt_tokens=prompt_t,
        output_tokens=output_t,
        thought_tokens=thought_t,
        cached_tokens=cached_t,
        total_tokens=total_t,
    )


class GeminiProvider:
    """Single-attempt async Gemini generateContent client with zero hidden retries."""

    def __init__(
        self,
        config: GeminiConfig,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self._config = config
        self._client = httpx.AsyncClient(
            base_url=config.base_url,
            timeout=httpx.Timeout(config.request_timeout_seconds),
            follow_redirects=False,
            transport=transport,
        )

    @property
    def model_name(self) -> str:
        return self._config.model

    async def aclose(self) -> None:
        await self._client.aclose()

    async def generate_rca(self, request: ModelRequest) -> ProviderResponse:
        path = f"/v1beta/models/{self._config.model}:generateContent"
        body = {
            "systemInstruction": {
                "parts": [{"text": SYSTEM_INSTRUCTION}],
            },
            "contents": [
                {
                    "role": "user",
                    "parts": [{"text": build_user_prompt(request)}],
                }
            ],
            "generationConfig": {
                "temperature": self._config.temperature,
                "maxOutputTokens": self._config.max_output_tokens,
                "responseMimeType": "application/json",
                "responseJsonSchema": GEMINI_RCA_RESPONSE_SCHEMA,
            },
        }
        headers = {
            "Content-Type": "application/json",
            "Accept": "application/json",
            "x-goog-api-key": self._config.api_key,
        }

        try:
            raw_bytes, status_code = await asyncio.wait_for(
                self._post_bounded(path, headers, body),
                timeout=self._config.request_timeout_seconds,
            )
        except (TimeoutError, httpx.TimeoutException) as exc:
            raise ProviderTimeoutError("gemini request timed out") from exc
        except httpx.TransportError as exc:
            raise ProviderError("gemini transport error") from exc

        # Never log or echo raw provider error bodies, keys, or request headers.
        if status_code in (401, 403):
            raise ProviderError(f"gemini authentication or permission failure (HTTP {status_code})")
        if status_code == 429:
            raise ProviderError("gemini rate limit exceeded (HTTP 429)")
        if status_code in (400, 404):
            raise ProviderError(f"gemini request rejected (HTTP {status_code})")
        if status_code < 200 or status_code >= 300:
            raise ProviderError(f"gemini upstream error (HTTP {status_code})")

        try:
            data = json.loads(raw_bytes.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise ProviderError("gemini returned malformed response envelope") from exc

        if not isinstance(data, dict):
            raise ProviderError("gemini response envelope must be a JSON object")

        prompt_feedback = data.get("promptFeedback")
        if isinstance(prompt_feedback, dict) and prompt_feedback.get("blockReason"):
            reason = str(prompt_feedback["blockReason"])[:64]
            raise ProviderRefusalError(f"gemini prompt blocked ({reason})")

        candidates = data.get("candidates")
        if not isinstance(candidates, list) or len(candidates) == 0 or not isinstance(candidates[0], dict):
            raise ProviderError("gemini returned empty candidates")

        cand = candidates[0]
        finish_reason = cand.get("finishReason")
        finish_str = str(finish_reason)[:64] if finish_reason is not None else None

        if finish_str == "MAX_TOKENS":
            raise ProviderTruncatedError("gemini output truncated (MAX_TOKENS)")
        if finish_str in REFUSAL_FINISH_REASONS:
            raise ProviderRefusalError(f"gemini response refused ({finish_str})")
        if finish_str is not None and finish_str != "STOP":
            raise ProviderError(f"gemini incomplete generation ({finish_str})")

        content = cand.get("content")
        parts = content.get("parts") if isinstance(content, dict) else None
        if not isinstance(parts, list) or len(parts) == 0:
            raise ProviderError("gemini returned empty content parts")

        text_chunks = [
            p["text"]
            for p in parts
            if isinstance(p, dict) and isinstance(p.get("text"), str) and not p.get("thought")
        ]
        raw_text = "".join(text_chunks).strip()
        if not raw_text:
            raise ProviderError("gemini returned empty text output")

        model_ver = data.get("modelVersion")
        model_ver_str = str(model_ver)[:128] if isinstance(model_ver, str) else None
        return ProviderResponse(
            raw_text=raw_text,
            provider_name="gemini",
            model_version=model_ver_str,
            finish_reason=finish_str,
            usage=_parse_usage(data.get("usageMetadata")),
        )

    async def _post_bounded(
        self,
        path: str,
        headers: dict[str, str],
        body: dict[str, Any],
    ) -> tuple[bytes, int]:
        limit = self._config.max_response_bytes
        async with self._client.stream("POST", path, headers=headers, json=body) as resp:
            chunks: list[bytes] = []
            total = 0
            async for chunk in resp.aiter_bytes():
                total += len(chunk)
                if total > limit:
                    raise ProviderError(f"gemini response exceeded {limit} bytes")
                chunks.append(chunk)
            return b"".join(chunks), resp.status_code
