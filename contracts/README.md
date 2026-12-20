# ChaosPilot Contracts (`contracts/`)

This directory holds explicit, versioned JSON Schema (Draft 2020-12) payloads defining the boundaries between ChaosPilot components (`AGENTS.md` §3.2).

## Active Schemas (v1.0)

| Schema | Purpose | Go Implementation |
|---|---|---|
| [anomaly-event.v1.schema.json](anomaly-event.v1.schema.json) | Versioned representation of `detection.TransitionEvent` with deterministic idempotency identity (`event_id`). | `services/api/internal/incident` |
| [incident.v1.schema.json](incident.v1.schema.json) | Versioned incident lifecycle contract (strictly excludes fabricated RCA/confidence fields until Milestone 3 investigation contracts exist). | `services/api/internal/incident` |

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
