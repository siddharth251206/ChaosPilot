"""Deterministic async HTTP tests for EvidenceClient using httpx.MockTransport."""

from __future__ import annotations

import asyncio
import json
from pathlib import Path

import httpx
import pytest

from investigator.config import Settings
from investigator.evidence_client import (
    EvidenceBadRequestError,
    EvidenceClient,
    EvidenceNotFoundError,
    EvidenceUnavailableError,
    EvidenceValidationError,
)

REPO_ROOT = Path(__file__).resolve().parents[2]
EXP013_RAW = json.loads(
    (REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp013-evidence.json").read_text(
        encoding="utf-8"
    )
)
INC_ID = EXP013_RAW["incident_id"]
OPEN_ID = EXP013_RAW["opening_event_id"]


async def test_fetch_valid_evidence_and_preserve_ns() -> None:
    seen_urls: list[str] = []

    def handler(req: httpx.Request) -> httpx.Response:
        seen_urls.append(str(req.url))
        return httpx.Response(200, json=EXP013_RAW)

    client = EvidenceClient(Settings(), transport=httpx.MockTransport(handler))
    try:
        snap = await client.fetch_evidence(INC_ID, OPEN_ID)
    finally:
        await client.aclose()

    assert snap.snapshot_id == EXP013_RAW["snapshot_id"]
    assert snap.window.end == "2026-12-20T19:12:28.366253171Z"
    assert seen_urls == [
        f"http://127.0.0.1:8080/api/v1/incidents/{INC_ID}/evidence?opening_event_id={OPEN_ID}"
    ]


async def test_rejects_bad_ids_before_network() -> None:
    called = False

    def handler(req: httpx.Request) -> httpx.Response:
        nonlocal called
        called = True
        return httpx.Response(200, json=EXP013_RAW)

    client = EvidenceClient(Settings(), transport=httpx.MockTransport(handler))
    try:
        with pytest.raises(EvidenceBadRequestError):
            await client.fetch_evidence("http://evil.local/x", OPEN_ID)
        with pytest.raises(EvidenceBadRequestError):
            await client.fetch_evidence(INC_ID, "invalid")
    finally:
        await client.aclose()
    assert not called


@pytest.mark.parametrize(
    ("status_code", "exc_cls"),
    [
        (400, EvidenceBadRequestError),
        (404, EvidenceNotFoundError),
        (503, EvidenceUnavailableError),
        (500, EvidenceUnavailableError),
    ],
)
async def test_http_error_status_mapping(status_code: int, exc_cls: type[Exception]) -> None:
    def handler(req: httpx.Request) -> httpx.Response:
        return httpx.Response(status_code, json={"error": "err", "message": "secret-dsn-do-not-leak"})

    client = EvidenceClient(Settings(), transport=httpx.MockTransport(handler))
    try:
        with pytest.raises(exc_cls) as exc_info:
            await client.fetch_evidence(INC_ID, OPEN_ID)
    finally:
        await client.aclose()
    assert "secret-dsn" not in str(exc_info.value)


async def test_oversized_response_rejected() -> None:
    big_body = b"{" + b" " * 4096 + b"}"

    def handler(req: httpx.Request) -> httpx.Response:
        return httpx.Response(200, content=big_body)

    client = EvidenceClient(Settings(max_response_bytes=1024), transport=httpx.MockTransport(handler))
    try:
        with pytest.raises(EvidenceValidationError, match="exceeded"):
            await client.fetch_evidence(INC_ID, OPEN_ID)
    finally:
        await client.aclose()


async def test_malformed_non_finite_and_mismatched_identity_rejected() -> None:
    mismatched = {**EXP013_RAW, "incident_id": "inc-0000000000000000"}
    bad_schema = {**EXP013_RAW, "unexpected_field": 123}

    for content in (
        b"{bad-json",
        b'{"value": NaN}',
        json.dumps(mismatched).encode(),
        json.dumps(bad_schema).encode(),
    ):

        def handler(req: httpx.Request, body: bytes = content) -> httpx.Response:
            return httpx.Response(200, content=body)

        client = EvidenceClient(Settings(), transport=httpx.MockTransport(handler))
        try:
            with pytest.raises(EvidenceValidationError):
                await client.fetch_evidence(INC_ID, OPEN_ID)
        finally:
            await client.aclose()


async def test_timeout_and_transport_failure() -> None:
    async def slow_handler(req: httpx.Request) -> httpx.Response:
        await asyncio.sleep(0.2)
        return httpx.Response(200, json=EXP013_RAW)

    client_slow = EvidenceClient(
        Settings(http_timeout_seconds=0.05, operation_timeout_seconds=0.1),
        transport=httpx.MockTransport(slow_handler),
    )
    try:
        with pytest.raises(EvidenceUnavailableError):
            await client_slow.fetch_evidence(INC_ID, OPEN_ID)
    finally:
        await client_slow.aclose()

    def conn_err_handler(req: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("connection refused")

    client_err = EvidenceClient(Settings(), transport=httpx.MockTransport(conn_err_handler))
    try:
        with pytest.raises(EvidenceUnavailableError, match="transport"):
            await client_err.fetch_evidence(INC_ID, OPEN_ID)
    finally:
        await client_err.aclose()
