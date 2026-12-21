"""Async read-only HTTP client for the Go control-plane evidence endpoint."""

from __future__ import annotations

import asyncio
import json
from pathlib import Path
from typing import Any

import httpx
import jsonschema
from pydantic import ValidationError

from investigator.config import Settings
from investigator.models import (
    ANOMALY_EVENT_ID_RE,
    INCIDENT_ID_RE,
    EvidenceSnapshot,
)

DEFAULT_CONTRACTS_DIR = Path(__file__).resolve().parents[2] / "contracts"


class EvidenceClientError(Exception):
    """Base class for sanitized errors raised by EvidenceClient."""


class EvidenceBadRequestError(EvidenceClientError):
    """Raised on invalid input identifiers or HTTP 400 from the Go API."""


class EvidenceNotFoundError(EvidenceClientError):
    """Raised when the incident or opening event is missing/mismatched (HTTP 404)."""


class EvidenceUnavailableError(EvidenceClientError):
    """Raised on HTTP 503, timeouts, or network transport failures."""


class EvidenceValidationError(EvidenceClientError):
    """Raised on oversized, malformed, schema-invalid, or mismatched evidence responses."""


def load_schema_validator(
    schema_filename: str, contracts_dir: Path = DEFAULT_CONTRACTS_DIR
) -> jsonschema.Draft202012Validator:
    schema_path = contracts_dir / schema_filename
    schema = json.loads(schema_path.read_text(encoding="utf-8"))
    jsonschema.Draft202012Validator.check_schema(schema)
    return jsonschema.Draft202012Validator(schema, format_checker=jsonschema.FormatChecker())


class EvidenceClient:
    """Bounded, read-only asynchronous client for GET /api/v1/incidents/{id}/evidence."""

    def __init__(
        self,
        settings: Settings,
        transport: httpx.AsyncBaseTransport | None = None,
        contracts_dir: Path = DEFAULT_CONTRACTS_DIR,
    ) -> None:
        self._settings = settings
        self._validator = load_schema_validator("evidence-snapshot.v1.schema.json", contracts_dir)
        timeout = httpx.Timeout(settings.http_timeout_seconds)
        self._client = httpx.AsyncClient(
            base_url=settings.go_api_base_url,
            timeout=timeout,
            follow_redirects=False,
            transport=transport,
            headers={"Accept": "application/json"},
        )

    async def aclose(self) -> None:
        await self._client.aclose()

    async def fetch_evidence(self, incident_id: str, opening_event_id: str) -> EvidenceSnapshot:
        if not INCIDENT_ID_RE.match(incident_id):
            raise EvidenceBadRequestError("invalid incident_id format")
        if not ANOMALY_EVENT_ID_RE.match(opening_event_id):
            raise EvidenceBadRequestError("invalid opening_event_id format")

        path = f"/api/v1/incidents/{incident_id}/evidence"
        params = {"opening_event_id": opening_event_id}

        try:
            raw_bytes, status_code = await asyncio.wait_for(
                self._read_bounded(path, params),
                timeout=self._settings.operation_timeout_seconds,
            )
        except TimeoutError as exc:
            raise EvidenceUnavailableError("evidence request exceeded overall operation timeout") from exc
        except httpx.TimeoutException as exc:
            raise EvidenceUnavailableError("evidence request timed out") from exc
        except httpx.TransportError as exc:
            raise EvidenceUnavailableError("evidence transport error") from exc

        if status_code == 400:
            raise EvidenceBadRequestError("go control plane rejected evidence request (HTTP 400)")
        if status_code == 404:
            raise EvidenceNotFoundError("incident or anomaly opening event not found (HTTP 404)")
        if status_code == 503:
            raise EvidenceUnavailableError("go control plane storage/evidence unavailable (HTTP 503)")
        if status_code < 200 or status_code >= 300:
            raise EvidenceUnavailableError(f"unexpected HTTP status {status_code} from go control plane")

        try:
            payload: Any = json.loads(
                raw_bytes.decode("utf-8"),
                parse_constant=lambda c: (_ for _ in ()).throw(ValueError(f"non-finite JSON constant {c!r}")),
            )
        except (UnicodeDecodeError, ValueError, json.JSONDecodeError) as exc:
            raise EvidenceValidationError("malformed or non-finite JSON in evidence response") from exc

        if not isinstance(payload, dict):
            raise EvidenceValidationError("evidence response root must be a JSON object")

        errors = list(self._validator.iter_errors(payload))
        if errors:
            first = errors[0]
            loc = ".".join(str(p) for p in first.path) or "<root>"
            raise EvidenceValidationError(f"evidence schema validation failed at {loc}")

        try:
            snapshot = EvidenceSnapshot.model_validate(payload)
        except ValidationError as exc:
            raise EvidenceValidationError("evidence model validation failed") from exc

        if snapshot.incident_id != incident_id or snapshot.opening_event_id != opening_event_id:
            raise EvidenceValidationError("evidence response identity mismatch")

        return snapshot

    async def _read_bounded(self, path: str, params: dict[str, str]) -> tuple[bytes, int]:
        limit = self._settings.max_response_bytes
        async with self._client.stream("GET", path, params=params) as resp:
            chunks: list[bytes] = []
            total = 0
            async for chunk in resp.aiter_bytes():
                total += len(chunk)
                if total > limit:
                    raise EvidenceValidationError(f"evidence response exceeded {limit} bytes")
                chunks.append(chunk)
            return b"".join(chunks), resp.status_code
