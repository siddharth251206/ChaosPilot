# ChaosPilot Contracts (`contracts/`)

This directory holds explicit, versioned JSON Schema (Draft 2020-12) payloads defining the boundaries between ChaosPilot components (`AGENTS.md` §3.2).

## Active Schemas (v1.0)

| Schema | Purpose | Go Implementation |
|---|---|---|
| [anomaly-event.v1.schema.json](anomaly-event.v1.schema.json) | Versioned representation of `detection.TransitionEvent` with deterministic idempotency identity (`event_id`). | `services/api/internal/incident` |
| [incident.v1.schema.json](incident.v1.schema.json) | Versioned incident lifecycle contract (strictly excludes fabricated RCA/confidence fields until Milestone 3 investigation contracts exist). | `services/api/internal/incident` |
| [evidence-snapshot.v1.schema.json](evidence-snapshot.v1.schema.json) | Episode-scoped retrospective diagnostic evidence snapshot (bounded Prometheus range series, cutoff-filtered events, optional `prior_background_events`, static topology, explicit missing/deferred evidence). | `services/api/internal/evidence`, `agents/investigator/models.py` |
| [investigation-request.v1.schema.json](investigation-request.v1.schema.json) | Strict read-only request contract for Phase 8.2 investigation context preparation (`mode: "prepare_only"`). | `agents/investigator/models.py` |
| [rca-proposal.v1.schema.json](rca-proposal.v1.schema.json) | Structured RCA output proposal contract (bounded uncalibrated confidence, closed safe action enum, required citations for `supported_hypothesis`, `no_action_escalate` for `insufficient_evidence`). | `agents/investigator/models.py`, `agents/investigator/validator.py` |
| [investigation-execution-request.v1.schema.json](investigation-execution-request.v1.schema.json) | Execution request contract for `POST /api/v1/investigations` (`mode: "investigate"`). | `agents/investigator/models.py`, `agents/investigator/app.py` |
| [investigation-result.v1.schema.json](investigation-result.v1.schema.json) | Explicit LangGraph investigation outcome (`completed` / `insufficient_evidence` / `failed`, closed `failure_reason` enum, `attempts`, `proposal` iff `completed`). | `agents/investigator/models.py`, `agents/investigator/graph.py` |
| [investigation-record.v1.schema.json](investigation-record.v1.schema.json) | Durable Go/PostgreSQL investigation revision record (`logical_scope_key` vs `investigation_id`, frozen evidence digest, honest nullable telemetry, proposal strictly separate from `recovery_actions`). | `services/api/internal/investigation`, `services/api/internal/storage/postgres` |
| [investigation-execute-frozen-request.v1.schema.json](investigation-execute-frozen-request.v1.schema.json) | Two-stage frozen-context execution request (`mode: "execute_frozen"`) carrying exact canonical UTF-8 `frozen_context_json` so Python never re-fetches mutable evidence after digest calculation. | `agents/investigator/app.py`, `services/api/internal/investigatorclient` |
| [recovery-policy-decision.v1.schema.json](recovery-policy-decision.v1.schema.json) | Deterministic recovery policy verdict (`ALLOW` / `DENY` / `REQUIRE_APPROVAL`, `candidate_origin`, `lab_remediation` category, closed reason codes incl. `stale_telemetry`, `approval_already_consumed`, `capability_unavailable`, `invalid_lab_candidate`, `lab_fault_state_mismatch`, `is_execution_authorization: false`). | `services/api/internal/policy` |
| [recovery-action.v1.schema.json](recovery-action.v1.schema.json) | Durable transactional recovery authorization & execution record (`AUTHORIZED` / `EXECUTING` / `COMPLETED` / `FAILED` / `UNCERTAIN` / `CANCELLED` / `EXPIRED`, `candidate_origin`, `lab_expected_toxic_spec`, `execution_outcome` separated from `recovery_verification_status`, `idempotency_key`, bound `approval_id`, future lease fencing). | `services/api/internal/recovery`, `services/api/internal/executor`, `services/api/internal/storage/postgres` |
| [recovery-verification.v1.schema.json](recovery-verification.v1.schema.json) | Durable post-action recovery verification state (`PENDING` / `IN_PROGRESS` / `VERIFIED_RECOVERED` / `VERIFICATION_FAILED` / `INSUFFICIENT_EVIDENCE` / `UNCERTAIN`), clean rolling-window start (`action_completed_at + lookback`), unresettable deadline, thresholds, and consecutive healthy streak. | `services/api/internal/verifier`, `services/api/internal/storage/postgres`, `services/api/internal/server` |
| [reliability-report.v1.schema.json](reliability-report.v1.schema.json) | Deterministic, read-only per-episode reliability report (`REPEATABLE READ, READ ONLY` snapshot) keeping breach confirmation distinct from fault TTD, model duration distinct from dispatch duration, anomaly clearance distinct from incident resolution, per-collection truncation explicit (`unlinked_dispatch_jobs` vs `unmatched_linked_dispatch_jobs`, `dispatch_mode: "unknown"`), causal resolution attribution `null` without persisted ID linkage, and `fault_injected_at` / external/statistical metrics explicitly null. | `services/api/internal/reliability`, `services/api/internal/storage/postgres`, `services/api/internal/server` |

## Contract Boundaries & Versioning

- Every payload carries `schema_version: "1.0"` and rejects unknown properties (`additionalProperties: false`).
- Breaking changes (removing/renaming required fields, changing enum semantics, or altering `event_id` derivation) require a new major schema version (e.g., `*.v2.schema.json`).
- Non-breaking additions should be optional and explicitly documented.
- Go's `internal/incident` package mirrors JSON Schema validation strictly (unknown fields rejected, trailing tokens rejected, finite numeric checks, UTC timestamp ordering, UTF-8 rune bounds, `rule_id`↔`unit` coupling, and conditional `RESOLVED`/`ESCALATED` invariants). Note that Go standard-library validation does not embed a general-purpose JSON Schema validator engine, and `python3` `json.load` checks **JSON syntax only** — not full schema compliance.

## Deterministic Anomaly Event Identity & Duplicate Semantics

`event_id` is computed using unambiguous length-prefixed framing (`"<byte_len>:<value>,"`):

```text
"anom-" + hex(sha256(
  len(schema_version):schema_version,
  len(type):type,
  len(service):service,
  len(rule_id):rule_id,
  len(first_observed_at_utc_rfc3339nano):first_observed_at_utc_rfc3339nano,
  len(confirmed_at_utc_rfc3339nano):confirmed_at_utc_rfc3339nano,
))
```

- **No delimiter ambiguity:** Length-prefixing guarantees arbitrary characters (including `|`, `:`, `,`) inside fields cannot produce colliding encodings.
- **Timezone normalization:** Identical instants supplied with different timezone offsets (e.g., `+05:30` vs `Z`) produce the exact same `event_id`.
- **Reprocessing idempotency:** Re-emitting or replaying the same source transition yields the exact same `event_id`, enabling safe deduplication (`UNIQUE (event_id)`) in future PostgreSQL persistence.
- **Duplicate `event_id` with conflicting payload (storage integrity concern):** Because `observed`, `threshold`, `reason`, `consecutive_count`, and `message` are excluded from the identity hash, two payloads could theoretically share the same `event_id` while carrying conflicting values (e.g., due to a bug, tampering, or rule-config replay mismatch). Future PostgreSQL ingestion must compare incoming payloads against any existing row with the same `event_id` and **reject/alert on conflicts** rather than silently ignoring them.
- **Episode separation:** Two distinct anomaly episodes on the same `(service, rule_id)` differ in `first_observed_at` and/or `confirmed_at` and therefore produce distinct `event_id`s.

## Incident Lifecycle vs. Rule Transitions

Telemetry rule transitions (`anomaly_opened`, `anomaly_cleared`) are **distinct** from incident lifecycle transitions (`OPEN` → `INVESTIGATING` → `RECOVERY_PENDING` → `RECOVERING` → `VERIFYING` → `RESOLVED`, or `ESCALATED`).

- Only an `anomaly_opened` event can open an incident.
- An `anomaly_cleared` event must **never** directly mark an incident `RESOLVED`; resolution requires the future post-action verification workflow. Legal transitions enforce **ordering only** — reaching `RESOLVED` via the state machine does not by itself prove verification actually occurred unless the orchestrator enforces real verification checks first.
- `ESCALATED` halts automation for human review and does **not** prove the incident is resolved.

## Provisional Future Correlation Strategy (Not Yet Implemented)

In our single-target MVP, a future incident manager (PostgreSQL phase) will correlate contemporaneous `anomaly_opened` events affecting the **same service** into an existing unresolved incident (`OPEN`..`VERIFYING`).

- **Correlation means related symptoms, not confirmed common root cause.** Two simultaneous breaches on one service might stem from one shared dependency fault or two coincident faults; confirming root cause belongs to investigation.
- **Motivating Example — Experiment 011 (`EV-020`):** A single `3000 ms` downstream delay on `payment-service` triggered two independent rule openings on `order-service` `5.002 s` apart:
  - `http_p95_latency` opened at `2026-12-20T17:26:47.681619436Z`
  - `http_error_ratio_5xx` opened at `2026-12-20T17:26:52.683511726Z`
  Both cleared simultaneously at `2026-12-20T17:29:02.156892377Z`. Without same-service correlation, future incident management would open two duplicate incidents, trigger two redundant investigations, and risk conflicting recovery actions for one underlying fault.
- Persistence and correlation execution are intentionally **deferred** from Phase 7.1.

## Read-Only Incident HTTP API Envelopes (Phase 7.5, `ADR-025`)

All read endpoints (`GET`/`HEAD`) return `schema_version: "1.0"` envelopes and omit `next_cursor` when no further page exists (default `limit=20`, max `limit=100`; empty lists serialize as `"items": []`):

- `GET /api/v1/incidents` → `{schema_version, items: IncidentSummary[], limit, next_cursor?}` (counts instead of inline `trigger_event_ids`; `DESC` by `(opened_at, incident_id)`).
- `GET /api/v1/incidents/{incident_id}` → `{schema_version, incident: Incident}` (known limitation: `trigger_event_ids` returned inline).
- `GET /api/v1/incidents/{incident_id}/anomalies` → `{schema_version, incident_id, items: AnomalyEpisode[], limit, next_cursor?}` (`ASC` by `(opened_at, opening_event_id)`).
- `GET /api/v1/incidents/{incident_id}/events` → `{schema_version, incident_id, items: AuditEvent[], limit, next_cursor?}` (`ASC` by `(recorded_at, event_id)`; payload sanitized via field allowlist). Tie-breaking guarantees deterministic pagination on equal timestamps — **not** transaction commit ordering.

Standardized error payload: `{"error":"<code_slug>","message":"<sanitized_message>"}` (`400`, `404`, `405`, `503`, `500`).

## Diagnostic Evidence Snapshot Contract (Phase 8.1, `ADR-026`)

- `GET /api/v1/incidents/{incident_id}/evidence?opening_event_id=anom-...` returns a `schema_version: "1.0"` snapshot anchored strictly at `opening_event.confirmed_at` (`[anchor - 120s, anchor]`, `5s` step, `60s` rate window).
- `snapshot_id` (`evid-<64 hex>`) and per-series `citation_id` (`cit-<64 hex>`) use canonical length-prefixed SHA-256 framing matching `event_id` conventions.
- Missing, empty, non-finite, or invalid-domain series are never coerced to zero or healthy; `coverage_status: "complete"` means all predefined queries executed without error, not that every series had finite values.
- `incident_context.current_metadata` is explicitly flagged `is_historical_snapshot: false`. Audit events and metric samples strictly after `window.end` are excluded without exposing post-cutoff event counts.
- `configured_topology` reflects static service dependencies only — no Toxiproxy state, fault-injection commands, or ground-truth labels are exposed. Raw workload logs are marked `status: "deferred"`.

## Investigation & RCA Contracts (Phase 8.2, `ADR-027`)

- `evidence_content_digest` (`sha256:<64 hex>`) hashes the canonical serialized model-facing context payload (stripped of `current_metadata` and prior closed episodes). `snapshot_id` alone identifies episode scope/window — **not** identical contents.
- `confidence.is_calibrated_probability` is strictly `false` (bounded heuristic score, not statistical probability).
- `recommended_action` uses a closed action/target enum with zero shell commands, executable arguments, credentials, or URLs.
- Structurally valid citations verify existence, `query_id`, status, and numeric consistency against actual snapshot observations; they do **not** prove semantic root-cause correctness.

## Durable Investigation Records & Cross-Language Digest Rules (Phases 8.5.1–8.5.2, `ADR-030`, `ADR-031`)

- **Pre-execution preparation vs. paid model execution:** Python's `/prepare` returns exact UTF-8 canonical `frozen_context_json`; Go verifies `evidence_content_digest` verbatim over those raw bytes (`investigation.VerifyFrozenContextDigest`) and sends those exact bytes to Python's `/api/v1/investigations/execute-frozen` so Python never re-fetches mutable evidence (`evidence_fetches=0`).
- **Cross-language canonical digest fixture:** [fixtures/canonical-context-v1.json](fixtures/canonical-context-v1.json) exercises floats (`1.351923076923077`, `0.0009499999999999999`, `0.0`), nested sorted keys, and non-ASCII UTF-8 characters (`→`, `µs`); verified identically in both Python (`pytest`) and Go (`go test`).
- **Logical scope key vs. execution attempt:** `logical_scope_key` (`lsk-<64 hex>`) identifies `(schema_version, incident_id, opening_event_id, evidence_content_digest, prompt_version, provider_name, configured_model, execution_config_digest)`; `investigation_id` (`inv-<32 hex>`) identifies one individual execution attempt/revision.
- **Not exactly-once LLM execution:** A Go-to-Python timeout or expired lease marks the record `UNCERTAIN` — it does **not** prove the remote model was never invoked.
