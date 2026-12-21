# ChaosPilot Investigation Service (`agents/`)

Phase 8.2 delivers the deterministic, read-only Python 3.12 foundation for ChaosPilot's future AI investigation plane (`ARCHITECTURE.md`, `ADR-027`).

> **Scope Boundary:** This service does **not** run LangGraph, call external LLMs, mutate incidents, hold actuator credentials, or execute recovery commands. `POST /api/v1/investigations/prepare` only fetches, validates, strips hindsight/prior-episode data from, and digests evidence into a bounded model-facing context (`mode: "prepare_only"`).

## Modules

| Path | Responsibility |
|---|---|
| `investigator/config.py` | Immutable `Settings` with strict URL/credential/timeout/size validation (`CHAOSPILOT_GO_API_BASE_URL`, etc.). |
| `investigator/models.py` | Strict Pydantic v2 models (`extra="forbid"`, `allow_inf_nan=False`) mirroring `contracts/*.v1.schema.json`. Preserves exact UTC `RFC3339Nano` strings (never truncated to Python `datetime` microseconds). |
| `investigator/evidence_client.py` | Bounded async read-only `httpx` client (`GET /api/v1/incidents/{incident_id}/evidence`), streaming byte cap, Draft 2020-12 JSON Schema validation, identity cross-check, sanitized errors (`400`/`404`/`503`/timeout/malformed). |
| `investigator/context_builder.py` | Deterministic `build_investigation_context()` stripping `current_metadata` (hindsight) and prior closed episodes outside `[window.start, window.end]`, wrapping external text in `UntrustedText(treat_as_instructions=False)`, separating `observed_facts` vs `derived_metric_summaries` vs `missing_evidence`, and computing `evidence_content_digest` (`sha256:...`). |
| `investigator/validator.py` | Deterministic `validate_rca_proposal()` checking Draft 2020-12 schema, exact incident/episode/snapshot/digest match, citation existence/status/value consistency, closed safe action enum, and unsafe text patterns. **Limitation:** structural citation validity does not prove semantic root-cause correctness. |
| `investigator/app.py` | Minimal FastAPI app exposing `GET`/`HEAD /healthz`, `GET`/`HEAD /readyz`, and `POST /api/v1/investigations/prepare`. |

## Pinned Dependencies (`agents/.venv`, untracked)

- Runtime ([requirements.txt](requirements.txt)): `fastapi==0.168.3`, `uvicorn==0.58.0`, `pydantic==2.14.4`, `httpx==0.29.0`, `jsonschema==4.26.0`
- Dev/Test ([requirements-dev.txt](requirements-dev.txt)): `pytest==9.2.0`, `pytest-asyncio==1.5.0`, `ruff==0.17.8`

## Local Setup & Verification Commands

```bash
cd agents
python3 -m venv .venv
.venv/bin/python -m pip install -r requirements-dev.txt

# Lint, format check, and unit tests (zero LLM keys or network access required)
.venv/bin/ruff check investigator tests
.venv/bin/ruff format --check investigator tests
PYTHONPATH=. .venv/bin/pytest -v

# Optional: run local read-only FastAPI service (loopback only)
CHAOSPILOT_GO_API_BASE_URL=http://127.0.0.1:8080 \
  .venv/bin/uvicorn investigator.app:create_app --factory --host 127.0.0.1 --port 8090

# Verify endpoints (in another terminal)
curl -sS http://127.0.0.1:8090/healthz
curl -sS http://127.0.0.1:8090/readyz
curl -sS -X POST http://127.0.0.1:8090/api/v1/investigations/prepare \
  -H 'Content-Type: application/json' \
  -d '{"schema_version":"1.0","incident_id":"inc-ceecf6d702b7435874fe2769cdadbaa2","opening_event_id":"anom-c75ed54ecbdec1c887252da0d199705413dbbd8fdc06e4d618d4e7184283bec6"}'
```

## Known Limitations

- Unauthenticated loopback-only MVP (`127.0.0.1:8090`); not intended for public exposure.
- Structural citation validation verifies existence, query ID, status, timestamp, and numeric consistency only — semantic RCA accuracy awaits future offline replay evaluations.
- `evidence_content_digest` is computed over canonical sorted compact JSON of `context` with `None`/`null` fields excluded (`exclude_none=True`).
- Raw workload log retrieval remains `deferred`; no LangGraph orchestration or LLM inference is implemented yet.
