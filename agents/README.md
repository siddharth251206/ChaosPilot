# ChaosPilot Investigation Service (`agents/`)

Phase 8.3 delivers a bounded LangGraph (`langgraph==1.3.5`) investigation workflow behind a narrow async `ModelProvider` abstraction on top of the Phase 8.2 read-only foundation (`ARCHITECTURE.md`, `ADR-027`, `ADR-028`).

> **Scope Boundary:** This service does **not** call external LLM APIs yet (Phase 8.4), mutate incidents, hold actuator credentials, or execute recovery commands. `POST /api/v1/investigations/prepare` performs deterministic context preparation only (`mode: "prepare_only"`). `POST /api/v1/investigations` returns explicit HTTP `503` `investigator_not_configured` when no `ModelProvider` is configured — it never fabricates fake RCA results.

## Modules

| Path | Responsibility |
|---|---|
| `investigator/config.py` | Immutable `Settings` with strict URL/credential/timeout/size validation (`CHAOSPILOT_GO_API_BASE_URL`, etc.). |
| `investigator/models.py` | Strict Pydantic v2 models (`extra="forbid"`, `allow_inf_nan=False`) mirroring `contracts/*.v1.schema.json`. Preserves exact UTC `RFC3339Nano` strings (never truncated to Python `datetime` microseconds). |
| `investigator/evidence_client.py` | Bounded async read-only `httpx` client (`GET /api/v1/incidents/{incident_id}/evidence`), streaming byte cap, Draft 2020-12 JSON Schema validation, identity cross-check, sanitized errors (`400`/`404`/`503`/timeout/malformed). |
| `investigator/context_builder.py` | Deterministic `build_investigation_context()` stripping `current_metadata` (hindsight) and prior closed episodes outside `[window.start, window.end]`, wrapping external text in `UntrustedText(treat_as_instructions=False)`, separating `observed_facts` vs `derived_metric_summaries` vs `missing_evidence`, and computing `evidence_content_digest` (`sha256:...`). |
| `investigator/validator.py` | Deterministic `validate_rca_proposal()` checking Draft 2020-12 schema, exact incident/episode/snapshot/digest match, citation existence/status/value consistency, closed safe action enum, and unsafe text patterns. **Limitation:** structural citation validity does not prove semantic root-cause correctness. |
| `investigator/provider.py` | Narrow async `ModelProvider` Protocol and bounded `ModelRequest` (zero real LLM calls; tests inject scripted doubles). |
| `investigator/graph.py` | Compiled `langgraph.graph.StateGraph` (`fetch_evidence → prepare_context → assess_evidence → generate_proposal → validate_proposal → done/retry/finalize_failure`) enforcing `max_evidence_fetches=1`, `max_model_attempts=2`, `max_validation_retries=1`, `overall_timeout_seconds=30.0`, `recursion_limit=12`, and byte caps. |
| `investigator/prompts.py` | Versioned grounded RCA prompt template (`rca-v1.0`), untrusted-data framing delimiters, and explicit Gemini-compatible `responseJsonSchema` subset. |
| `investigator/gemini_provider.py` | Opt-in Google Gemini `generateContent` REST adapter over `httpx` (`x-goog-api-key` header, zero hidden retries, explicit refusal/truncation/timeout/usage parsing). |
| `investigator/app.py` | Minimal FastAPI app exposing `GET`/`HEAD /healthz`, `GET`/`HEAD /readyz`, `POST /api/v1/investigations/prepare` (emitting canonical `frozen_context_json`), `POST /api/v1/investigations`, and `POST /api/v1/investigations/execute-frozen` (never re-fetches evidence, `evidence_fetches=0`, `503 investigator_not_configured` if disabled/unconfigured). |

## Pinned Dependencies (`agents/.venv`, untracked)

- Runtime ([requirements.txt](requirements.txt)): `fastapi==0.168.3`, `uvicorn==0.58.0`, `pydantic==2.14.4`, `httpx==0.29.0`, `jsonschema==4.26.0`, `langgraph==1.3.5` (with `langchain-core==1.9.6`)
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

## Optional Manual Live Gemini Verification (Developer-Run Only)

No model identifier or API key is assumed or hardcoded. Supply your own untracked environment variables (`CHAOSPILOT_GEMINI_API_KEY`, `CHAOSPILOT_GEMINI_MODEL`):

```bash
cd agents
CHAOSPILOT_GO_API_BASE_URL=http://127.0.0.1:8080 \
CHAOSPILOT_GEMINI_ENABLED=true \
CHAOSPILOT_GEMINI_MODEL="<your-supported-gemini-model-id>" \
CHAOSPILOT_GEMINI_API_KEY="<your-api-key>" \
  .venv/bin/uvicorn investigator.app:create_app --factory --host 127.0.0.1 --port 8090

# Experiment 013 (timeout episode):
curl -sS -X POST http://127.0.0.1:8090/api/v1/investigations \
  -H 'Content-Type: application/json' \
  -d '{"schema_version":"1.0","incident_id":"inc-ceecf6d702b7435874fe2769cdadbaa2","opening_event_id":"anom-c75ed54ecbdec1c887252da0d199705413dbbd8fdc06e4d618d4e7184283bec6"}' | python3 -m json.tool > /tmp/chaospilot-rca-exp013.json

# Experiment 014 (latency-only episode):
curl -sS -X POST http://127.0.0.1:8090/api/v1/investigations \
  -H 'Content-Type: application/json' \
  -d '{"schema_version":"1.0","incident_id":"inc-ceecf6d702b7435874fe2769cdadbaa2","opening_event_id":"anom-5b1daa16cc40427e342ee95525e620edac264a5df1475ac34d084637e4d80e83"}' | python3 -m json.tool > /tmp/chaospilot-rca-exp014.json
```

*(Optional env vars: `CHAOSPILOT_GEMINI_MAX_OUTPUT_TOKENS=2048`, `CHAOSPILOT_GEMINI_TIMEOUT_S=15.0`, `CHAOSPILOT_GEMINI_BASE_URL=https://generativelanguage.googleapis.com`.)*

## Known Limitations

- Unauthenticated loopback-only MVP (`127.0.0.1:8090`); not intended for public exposure.
- Structural citation validation verifies existence, query ID, status, timestamp, and numeric consistency only — semantic RCA accuracy awaits future offline replay evaluations.
- `evidence_content_digest` is computed over canonical sorted compact JSON of `context` with `None`/`null` fields excluded (`exclude_none=True`).
- Raw workload log retrieval remains `deferred`; no LangGraph orchestration or LLM inference is implemented yet.
