# Phase 10.2 — Recovery Safety and Failure Evaluation

- **Date:** `2026-12-24` (UTC)
- **Starting checkpoint:** `36be63c`
- **Scope:** Fail-closed audit and targeted regression coverage across `internal/policy`, `internal/recovery`, `internal/storage/postgres`, `internal/server`, `internal/executor`, `internal/actuator`, and `internal/verifier`.
- **Main DB & stack safety:** Isolated temporary database `chaospilot_it_p102b` + least-privilege role `chaospilot_app_it102b` (dropped after; [main-db-before.txt](main-db-before.txt) and [main-db-after.txt](main-db-after.txt) are byte-identical). Zero Gemini calls, zero budget changes, zero main-stack fault injections, zero container restarts, zero `deploy/.env` edits.

## Archived Artifacts

- [migrate-temp-db.txt](migrate-temp-db.txt) — Migrations `0001`–`0007` applied cleanly to `chaospilot_it_p102b`.
- [provision-temp-role.txt](provision-temp-role.txt) & [audit-temp-role.txt](audit-temp-role.txt) — Least-privilege grants verified (`0` `PUBLIC` grants; `incident_events`, `recovery_policy_decisions`, `recovery_verification_observations` append-only; `schema_migrations` denied).
- [isolated-recovery-suites.txt](isolated-recovery-suites.txt) — `TestLivePostgresRecoveryAuthorizationSuite` (`16/16`, `0.57s`), `TestLivePostgresRecoveryExecutionSuite` (`7/7`, `0.91s`), `TestLivePostgresRecoveryVerificationSuite` (`6/6`, `1.87s`).
- [isolated-rollback-triggers.txt](isolated-rollback-triggers.txt) — Real `BEFORE INSERT` triggers on `incident_events`: `TestLivePostgresRecoveryAtomicRollback` (`0.08s`), `TestLivePostgresRecoveryExecAuditRollback` (`0.09s`), `TestLivePostgresVerificationAuditRollback` (`0.15s`).
- [main-db-before.txt](main-db-before.txt) & [main-db-after.txt](main-db-after.txt) — Byte-identical main DB budget (`6/0/5`) and table counts.

## Structured Safety Evaluation Matrix

| ID | Safety Property | Test Name | Verification Level | Expected Outcome | Actual Outcome | Result | Key Audit / State Guarantee |
|---|---|---|---|---|---|---|---|
| `SAF-01` | Recovery disabled by default | `TestRecoveryEndpointsDisabledByDefaultAndTokenProtected`, `TestDefaultPolicyDeniesByDefault`, `TestDefaultConfigDisabledAndNonLabActionsRejected` | Unit | `503`, `DENY`, `Supports=false` | `503`, `DENY`, `Supports=false` | PASS | Zero service/actuator calls |
| `SAF-02` | Missing/invalid operator token | `TestRecoveryEndpointsDisabledByDefaultAndTokenProtected` | Unit | `403`, `fakeSvc.called=false` | `403`, `fakeSvc.called=false` | PASS | Constant-time token check blocks call |
| `SAF-03` | Malformed / unknown-field / oversized trigger JSON | `TestLabRecoveryPayloadValidationRejectsUnsafeInputs` *(new)* | Unit | `400`, `fakeSvc.called=false` | `400`, `fakeSvc.called=false` | PASS | Strict `DisallowUnknownFields`, 8 KiB cap |
| `SAF-04` | Stale incident version | `03_stale_incident_version` | Isolated Live PG | Rejected | Rejected | PASS | No action row or blast-radius leak |
| `SAF-05` | Mismatched evidence digest / references | `07_mismatched_references`, `TestEvaluatePolicyTable/deny digest mismatch` | Isolated Live PG + Unit | Rejected / `DENY` | Rejected / `DENY` | PASS | Scope integrity enforced |
| `SAF-06` | Investigation not completed (`UNCERTAIN`) | `06_uncertain_investigation_rejected` | Isolated Live PG | Rejected | Rejected | PASS | Fail closed on incomplete RCA |
| `SAF-07` | Cleared anomaly (auth & claim) | `04_cleared_anomaly_rejected`, `stale_cleared_anomaly_rejected_on_claim` | Isolated Live PG | Rejected (`ErrInvalidActionState` on claim) | Rejected | PASS | No mutation on self-healed episode |
| `SAF-08` | Unknown / disallowed action or target | `08_unsupported_runtime_capability`, `TestExecutorRejectsNonLabActionAtRuntime`, `TestEvaluatePolicyTable` | Isolated Live PG + Unit | Rejected / `ErrCapabilityUnavailable` | Rejected | PASS | `restart_service`/`enable_circuit_breaker` denied |
| `SAF-09` | Caller proposal spoofing | `10b_caller_proposal_spoof_rejected` | Isolated Live PG | Rejected | Rejected | PASS | Authoritative DB `proposal_payload` locked |
| `SAF-10` | Expired approval & scope mismatch | `09_approval_expiration_and_scope_mismatch` | Isolated Live PG | Rejected | Rejected | PASS | DB `clock_timestamp()` enforced |
| `SAF-11` | Reused approval replay | `10_approval_replay_protection` | Isolated Live PG | Rejected | Rejected | PASS | Single-use `UNIQUE consumed_by_action_id` |
| `SAF-12` | Active cooldown & rate limit | `11_cooldown_and_rate_limit` | Isolated Live PG | Denied + decision recorded | Denied | PASS | Persistent `recovery_service_guards` |
| `SAF-13` | Global blast-radius limit | `12_global_blast_radius_limit` | Isolated Live PG | Denied | Denied | PASS | Persistent `recovery_global_guard` |
| `SAF-14` | Concurrent authorization single-flight | `01_concurrent_authorization_convergence` | Isolated Live PG | Single winner | Single winner | PASS | Canonical 6-table `FOR UPDATE` locking |
| `SAF-15` | Idempotent replay & conflict | `13_idempotent_replay_and_conflict`, `idempotent_replay_after_completed_skips_actuator` *(new)* | Isolated Live PG + Mocked Actuator | Replay returns `COMPLETED`; re-claim `ErrExecutionConflict`; `0` extra `DELETE`s | Matched (`0` extra `DELETE`s) | PASS | Stored result returned, no re-execution |
| `SAF-16` | Concurrent claim single-flight | `concurrent_claim_confirmed_removal_incident_stays_open` | Isolated Live PG + Mocked Actuator | `1` winner, `3` conflicts; incident stays `OPEN` | Matched | PASS | Execution ≠ incident resolution |
| `SAF-17` | Expired authorization on claim | `expired_authorization_rejected_on_claim` | Isolated Live PG | `ErrAuthorizationExpired` | `ErrAuthorizationExpired` | PASS | DB clock checked before claim |
| `SAF-18` | Expired execution lease & reconciliation | `expired_lease_reconcile_and_late_worker_rejected` | Isolated Live PG | Late finalize `ErrLeaseExpired`; reconcile → `UNCERTAIN` | Matched | PASS | Never auto-re-executes expired work |
| `SAF-19` | Wrong `owner_token` on active lease | `wrong_owner_token_rejected_on_finalize` *(new)* | Isolated Live PG + Mocked Actuator | `ErrStaleVersion`; stays `EXECUTING`; blast=`1`; `0` `DELETE`s | Matched | PASS | Strict ownership fencing |
| `SAF-20` | Missing managed toxic | `already_absent_sends_zero_deletes` | Mocked Actuator (`httptest`) | `already_absent`, `0` `DELETE`s | Matched | PASS | Safe no-op precheck |
| `SAF-21` | Unexpected toxic `type`/`stream`/`jitter`/`toxicity`/`name` | `toxic_config_mismatch_refuses_delete`, `unexpected_toxic_field_mismatches_refuse_delete` *(new)* | Mocked Actuator (`httptest`) | Precheck reject / unrelated ignored, `0` `DELETE`s | Matched (`5/5` subcases) | PASS | Exact spec match required before `DELETE` |
| `SAF-22` | Actuator timeout / HTTP `500` / proxy disabled during verify | `delete_timeout_classifies_uncertain_without_retry`, `delete_http_500_classifies_uncertain_without_retry` *(new)*, `proxy_disabled_during_verify_classifies_uncertain`, `timeout_uncertain_retains_blast_radius_no_retry` | Mocked Actuator + Isolated Live PG | `UNCERTAIN`, `1` `DELETE` (zero retries), blast=`1` retained | Matched | PASS | Conservative capacity retention |
| `SAF-23` | Preservation of unrelated toxics | `confirmed_removal_preserves_unrelated_toxic` | Mocked Actuator (`httptest`) | `confirmed_removed`, `1` `DELETE`, `preserved_unrelated_count=1` | Matched | PASS | Targets only `chaospilot-latency` |
| `SAF-24` | Atomic audit rollback (auth / exec / verify) | `TestLivePostgresRecoveryAtomicRollback`, `TestLivePostgresRecoveryExecAuditRollback`, `TestLivePostgresVerificationAuditRollback` | Isolated Live PG (real triggers) | Full tx rollback; no leaked blast radius or state | Matched (`3/3`) | PASS | Zero partial commits |
| `SAF-25` | Pre-window / duplicate / insufficient-volume / stale / non-finite telemetry | `TestEvaluateObservationScenarios`, `happy_path_clean_window_to_resolved`, `insufficient_volume_and_stale_telemetry_do_not_resolve` *(new)* | Unit + Isolated Live PG | Streak unchanged, stays `VERIFYING` | Matched | PASS | Clean `60s` window + fresh distinct scrapes required |
| `SAF-26` | Sustained unhealthy observations | `sustained_unhealthy_fails_verification_and_escalates` *(new)* | Isolated Live PG | `3` `BREACHED` → `VERIFICATION_FAILED` + `ESCALATED`, `resolved_at=nil` | Matched | PASS | Zero false `RESOLVED` |
| `SAF-27` | Unrelated active anomaly blocks resolution | `unrelated_active_anomaly_blocks_resolution` | Isolated Live PG | `CONFLICTING_ANOMALY` → `VERIFICATION_FAILED` + `ESCALATED` | Matched | PASS | Cannot resolve with active conflict |
| `SAF-28` | Verification deadline exceeded | `deadline_expiry_insufficient_evidence` | Isolated Live PG | `INSUFFICIENT_EVIDENCE` + `ESCALATED` | Matched | PASS | Bounded unresettable deadline |
| `SAF-29` | Anomaly clearance without verified recovery | `anomaly_clearance_alone_does_not_resolve_verifying_incident` *(new)* | Isolated Live PG | Stays `VERIFYING`, `PENDING`, `resolved_at=nil` | Matched | PASS | Clearance ≠ verified recovery |
| `SAF-30` | Previously verified main-stack happy path | Experiment 019 (`EV-046`) | **Main Stack Live (`n=1`, operator-approved)** | `OPEN→...→RESOLVED`, `12` pre-window ignored + `3` healthy | Verified (`19.847 ms` delete, `70.275 s` verify, `155.290 s` total) | PASS | Not autonomous; single trial |

## Explicit Distinction & Remaining Live Gaps

- Mocked actuator (`httptest`) tests verify HTTP client/precheck/error semantics — **not** live Toxiproxy fault removal.
- Remaining guarantees verified only offline/isolated (not yet induced on the live main stack): live `ESCALATED` path on sustained unhealthy post-action telemetry, live cooldown/blast-radius denials, live expired-lease reconciliation under crash, RBAC/OIDC auth (currently single shared operator token), and Toxiproxy concurrent out-of-band modification race (no ETag/CAS in Toxiproxy API).
- Implementation defects discovered: **none** (only one test assertion in the newly added `idempotent_replay_after_completed_skips_actuator` used `ErrInvalidActionState` instead of the actual `recovery.ErrExecutionConflict` returned by `ClaimRecoveryExecution`, corrected before final pass).
