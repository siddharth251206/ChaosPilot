-- ChaosPilot Migration 0006: Bounded Recovery Execution & Controlled Lab Action (Phase 9.3)
--
-- Purely additive (does NOT modify 0001 through 0005, and does NOT alter historical rows).
-- Wrapped in an explicit transaction by deploy/postgres/migrate.sh; do NOT add
-- top-level BEGIN; or COMMIT; statements to this file.
--
-- Corresponds to:
--   contracts/recovery-policy-decision.v1.schema.json (v1.0, additive fields)
--   contracts/recovery-action.v1.schema.json (v1.0, additive fields)
--   services/api/internal/actuator, services/api/internal/executor (ADR-035)
--
-- Design invariants:
--   1. Action candidate origin explicitly separates ai_proposal from lab_operator_candidate.
--      AI diagnostic recommendations (e.g., investigate_dependency) are NEVER rewritten or
--      silently promoted to remove_managed_latency_toxic.
--   2. Execution outcome (confirmed_removed, already_absent, failed, uncertain, rejected_precheck)
--      is persisted SEPARATELY from recovery_verification_status. Completing an actuator call
--      NEVER marks an incident RESOLVED (verification belongs to Phase 9.4).
--   3. Expired EXECUTING leases are indexed for fail-closed reconciliation to UNCERTAIN without
--      automatic re-execution.

-- Extend policy decision action categories and add provenance metadata.
ALTER TABLE recovery_policy_decisions
    DROP CONSTRAINT recovery_policy_decisions_action_cat_chk;

ALTER TABLE recovery_policy_decisions
    ADD CONSTRAINT recovery_policy_decisions_action_cat_chk
    CHECK (action_category IN ('diagnostic_only', 'executable_recovery', 'lab_remediation', 'unknown'));

ALTER TABLE recovery_policy_decisions
    ADD COLUMN candidate_origin TEXT NOT NULL DEFAULT 'ai_proposal',
    ADD COLUMN lab_expected_toxic_spec JSONB,
    ADD CONSTRAINT recovery_policy_decisions_origin_chk
        CHECK (candidate_origin IN ('ai_proposal', 'lab_operator_candidate')),
    ADD CONSTRAINT recovery_policy_decisions_lab_spec_obj_chk
        CHECK (lab_expected_toxic_spec IS NULL OR jsonb_typeof(lab_expected_toxic_spec) = 'object');

-- Allow typed lab remediation action on scope-bound approvals.
ALTER TABLE recovery_approvals
    DROP CONSTRAINT recovery_approvals_action_type_chk;

ALTER TABLE recovery_approvals
    ADD CONSTRAINT recovery_approvals_action_type_chk
    CHECK (action_type IN ('restart_service', 'enable_circuit_breaker', 'remove_managed_latency_toxic'));

-- Extend recovery_actions with provenance, execution outcome, and separate verification state.
ALTER TABLE recovery_actions
    DROP CONSTRAINT recovery_actions_action_type_chk;

ALTER TABLE recovery_actions
    ADD CONSTRAINT recovery_actions_action_type_chk
    CHECK (action_type IN ('restart_service', 'enable_circuit_breaker', 'remove_managed_latency_toxic'));

ALTER TABLE recovery_actions
    ADD COLUMN candidate_origin TEXT NOT NULL DEFAULT 'ai_proposal',
    ADD COLUMN lab_expected_toxic_spec JSONB,
    ADD COLUMN execution_outcome TEXT,
    ADD COLUMN execution_detail JSONB,
    ADD COLUMN recovery_verification_status TEXT NOT NULL DEFAULT 'PENDING_VERIFICATION',
    ADD CONSTRAINT recovery_actions_origin_chk
        CHECK (candidate_origin IN ('ai_proposal', 'lab_operator_candidate')),
    ADD CONSTRAINT recovery_actions_lab_spec_obj_chk
        CHECK (lab_expected_toxic_spec IS NULL OR jsonb_typeof(lab_expected_toxic_spec) = 'object'),
    ADD CONSTRAINT recovery_actions_exec_outcome_chk
        CHECK (execution_outcome IS NULL OR execution_outcome IN (
            'confirmed_removed',
            'already_absent',
            'failed',
            'uncertain',
            'rejected_precheck'
        )),
    ADD CONSTRAINT recovery_actions_exec_detail_obj_chk
        CHECK (execution_detail IS NULL OR jsonb_typeof(execution_detail) = 'object'),
    ADD CONSTRAINT recovery_actions_verification_status_chk
        CHECK (recovery_verification_status IN (
            'NOT_APPLICABLE',
            'PENDING_VERIFICATION',
            'VERIFIED_RECOVERED',
            'VERIFICATION_FAILED'
        ));

-- Index for bounded expired-lease reconciliation sweep on EXECUTING actions.
CREATE INDEX recovery_actions_executing_lease_idx
    ON recovery_actions (lease_expires_at ASC, action_id ASC)
    WHERE status = 'EXECUTING';
