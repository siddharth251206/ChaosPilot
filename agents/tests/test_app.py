"""FastAPI endpoint tests for health probes and deterministic /api/v1/investigations/prepare."""

from __future__ import annotations

import json
from pathlib import Path

import httpx

from investigator.app import create_app
from investigator.config import Settings
from investigator.evidence_client import EvidenceClient

REPO_ROOT = Path(__file__).resolve().parents[2]
EXP013_RAW = json.loads(
    (REPO_ROOT / "evidence" / "phase8-diagnostic-evidence" / "exp013-evidence.json").read_text(
        encoding="utf-8"
    )
)
INC_ID = EXP013_RAW["incident_id"]
OPEN_ID = EXP013_RAW["opening_event_id"]


async def test_health_ready_and_prepare_endpoint() -> None:
    def go_handler(req: httpx.Request) -> httpx.Response:
        if req.url.path == f"/api/v1/incidents/{INC_ID}/evidence":
            return httpx.Response(200, json=EXP013_RAW)
        return httpx.Response(404, json={"error": "not_found", "message": "missing"})

    client = EvidenceClient(Settings(), transport=httpx.MockTransport(go_handler))
    app = create_app(Settings(), evidence_client=client)
    async with app.router.lifespan_context(app):
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as ac:
            assert (await ac.get("/healthz")).status_code == 200
            assert (await ac.head("/healthz")).status_code == 200
            assert (await ac.get("/readyz")).status_code == 200

            resp = await ac.post(
                "/api/v1/investigations/prepare",
                json={
                    "schema_version": "1.0",
                    "incident_id": INC_ID,
                    "opening_event_id": OPEN_ID,
                },
            )
            assert resp.status_code == 200
            assert resp.headers.get("X-ChaosPilot-Mode") == "prepare_only"
            body = resp.json()
            assert body["mode"] == "prepare_only"
            assert body["evidence_content_digest"].startswith("sha256:")
            assert body["context"]["window_end"] == "2026-12-20T19:12:28.366253171Z"
            assert "current_metadata" not in json.dumps(body)

            # Malformed request rejected (422).
            bad = await ac.post(
                "/api/v1/investigations/prepare",
                json={
                    "schema_version": "1.0",
                    "incident_id": INC_ID,
                    "opening_event_id": OPEN_ID,
                    "promql": "up",
                },
            )
            assert bad.status_code == 422

            # Unknown incident maps cleanly to 404.
            nf = await ac.post(
                "/api/v1/investigations/prepare",
                json={
                    "schema_version": "1.0",
                    "incident_id": "inc-0000000000000000",
                    "opening_event_id": OPEN_ID,
                },
            )
            assert nf.status_code == 404
    await client.aclose()
