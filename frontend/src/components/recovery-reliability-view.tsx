import { Check, Minus, ShieldAlert } from "lucide-react";
import type { RecoveryActionDTO, RecoveryVerificationDetail, ReliabilityReport } from "@/lib/types";
import { formatDurationMs, formatTimestampNullable, formatUtcShort, reasonLabel, shortenId } from "@/lib/format";
import { EmptyState, NoticeBanner, Panel, StatusBadge } from "./ui";

export function RecoveryReliabilityView({
  reliability,
  reliabilityError,
  recoveryActions,
  recoveryApiDisabledNote,
  verificationByAction,
}: {
  reliability: ReliabilityReport | null;
  reliabilityError?: string | null;
  recoveryActions: RecoveryActionDTO[];
  recoveryApiDisabledNote?: string | null;
  verificationByAction: Record<string, RecoveryVerificationDetail>;
}) {
  if (reliabilityError && !reliability) {
    return (
      <NoticeBanner kind="warn" title="Reliability report unavailable">
        {reliabilityError}
      </NoticeBanner>
    );
  }
  if (!reliability) {
    return (
      <EmptyState
        title="No reliability report available"
        description="Select an anomaly episode to load its persisted reliability snapshot."
      />
    );
  }

  const actionById = new Map(recoveryActions.map((a) => [a.action_id, a]));
  const hasRecovered = reliability.recoveries.some((r) => r.verification?.status === "VERIFIED_RECOVERED");
  const hasCompletedActuator = reliability.recoveries.some((r) => r.execution_outcome === "confirmed_removed" || r.status === "COMPLETED");

  return (
    <div className="space-y-4">
      {reliability.truncated ? (
        <NoticeBanner kind="warn" title="Report truncated at 100 items per collection">
          Truncated slices:{" "}
          <span className="font-mono">
            investigations={String(reliability.truncation.investigations)}, dispatch_jobs={String(reliability.truncation.dispatch_jobs)}, recoveries={String(reliability.truncation.recoveries)}
          </span>
          . Unmatched or truncated dispatch jobs are never silently mislabeled as manual.
        </NoticeBanner>
      ) : null}

      <Panel
        title="Distinct Reliability Milestones"
        subtitle="These four states are independent and never equated."
      >
        <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
          {[
            {
              title: "1. Anomaly Cleared",
              done: Boolean(reliability.anomaly.cleared_at),
              detail: reliability.anomaly.cleared_at ? formatUtcShort(reliability.anomaly.cleared_at) : "Active / uncleared",
            },
            {
              title: "2. Actuator Completed",
              done: hasCompletedActuator,
              detail: hasCompletedActuator ? "Actuator reported completion" : "No completed actuator action",
            },
            {
              title: "3. Verified Recovery",
              done: hasRecovered,
              detail: hasRecovered ? "Post-action window healthy" : "Not verified recovered",
            },
            {
              title: "4. Incident Resolved",
              done: reliability.incident.status === "RESOLVED",
              detail:
                reliability.incident.status === "RESOLVED"
                  ? `Incident metadata: ${formatUtcShort(reliability.incident.resolved_at)}`
                  : `Current status: ${reliability.incident.status}`,
            },
          ].map((stage) => (
            <div key={stage.title} className="rounded border border-border bg-elevated/40 p-3">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-semibold text-slate-200">{stage.title}</span>
                {stage.done ? (
                  <Check className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                ) : (
                  <Minus className="h-3.5 w-3.5 text-subtle" aria-hidden="true" />
                )}
              </div>
              <div className="mt-1 font-mono text-[11px] text-muted">{stage.detail}</div>
            </div>
          ))}
        </div>
      </Panel>

      <Panel
        title="Episode & External Ground-Truth Timings"
        subtitle={`Snapshot: ${reliability.snapshot_isolation} · Generated ${formatUtcShort(reliability.generated_at)}`}
      >
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <TimingCell label="Breach Confirmation" value={formatDurationMs(reliability.anomaly.breach_confirmation_ms)} reason={reliability.anomaly.breach_confirmation_ms.unavailable_reason} note="first_observed_at → confirmed_at (NOT fault TTD)" />
          <TimingCell label="Active Anomaly Duration" value={formatDurationMs(reliability.anomaly.active_duration_ms)} reason={reliability.anomaly.active_duration_ms.unavailable_reason} note="confirmed_at → cleared_at (NOT incident TTR)" />
          <TimingCell label="External Fault Injected At" value={formatTimestampNullable(reliability.external_ground_truth.fault_injected_at)} reason={reliability.external_ground_truth.fault_injected_at.unavailable_reason} note="Not stored in domain DB" />
          <TimingCell label="External Fault TTD" value={formatDurationMs(reliability.external_ground_truth.ttd_ms)} reason={reliability.external_ground_truth.ttd_ms.unavailable_reason} note="Requires external fault timestamp" />
          <TimingCell label="External Fault TTR" value={formatDurationMs(reliability.external_ground_truth.ttr_ms)} reason={reliability.external_ground_truth.ttr_ms.unavailable_reason} note="Requires external fault timestamp" />
          <TimingCell label="Statistical MTTD / MTTR" value={`${formatDurationMs(reliability.external_ground_truth.mttd_ms)} / ${formatDurationMs(reliability.external_ground_truth.mttr_ms)}`} reason={reliability.external_ground_truth.mttr_ms.unavailable_reason} note="Single-episode report ≠ average" />
        </div>
      </Panel>

      <Panel
        title={`Recovery Actions & Verification (${reliability.recoveries.length})`}
        subtitle="Policy authorization, bounded actuator execution, and post-action verification"
      >
        {recoveryApiDisabledNote ? (
          <div className="mb-3">
            <NoticeBanner kind="info" title={recoveryApiDisabledNote.includes("503") ? "Detailed recovery endpoint disabled" : "Recovery details unavailable"}>
              {recoveryApiDisabledNote} The reliability report still provides the recorded action and verification summary.
            </NoticeBanner>
          </div>
        ) : null}

        {reliability.recoveries.length === 0 ? (
          <EmptyState
            title="No recovery actions executed for this episode"
            description="Automated recovery remains disabled by default; diagnostic-only investigations produce zero recovery records."
          />
        ) : (
          <div className="space-y-3">
            {reliability.recoveries.map((rec) => {
              const rich = actionById.get(rec.action_id);
              const verDetail = verificationByAction[rec.action_id];
              return (
                <div key={rec.action_id} className="rounded-md border border-border bg-elevated/30 p-3.5 space-y-3">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div>
                      <div className="font-mono text-xs font-semibold text-slate-100">
                        {rec.action_type} → {rec.target_component}
                      </div>
                      <div className="mt-0.5 font-mono text-[11px] text-subtle">
                        action {rec.action_id} · policy {shortenId(rec.policy_decision_id)}
                      </div>
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      <StatusBadge label={rec.authorization_outcome} />
                      <StatusBadge label={rec.status} />
                      <StatusBadge label={rec.recovery_verification_status} dot />
                    </div>
                  </div>

                  <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                    <TimingCell label="Actuator Execution" value={formatDurationMs(rec.execution_duration_ms)} reason={rec.execution_duration_ms.unavailable_reason} note={rec.execution_outcome ? `outcome: ${rec.execution_outcome}` : "execution outcome unavailable"} />
                    <TimingCell label="Verification Window" value={rec.verification ? formatDurationMs(rec.verification.duration_ms) : "Unavailable"} reason={rec.verification?.duration_ms.unavailable_reason} note={rec.verification ? `${rec.verification.total_observations} obs (${rec.verification.consecutive_healthy} healthy)` : "no verification row"} />
                    <div className="rounded border border-border bg-canvas/50 p-2.5">
                      <div className="text-[10px] uppercase tracking-wider text-muted">Operator Approval</div>
                      <div className="mt-1 font-mono text-xs text-slate-200">
                        {rich?.approved_by ? rich.approved_by : "Unavailable"}
                      </div>
                      <div className="mt-0.5 font-mono text-[10px] text-subtle">
                        {rich?.approval_id ? shortenId(rich.approval_id) : "Requires recovery read API"}
                      </div>
                    </div>
                    <div className="rounded border border-border bg-canvas/50 p-2.5">
                      <div className="text-[10px] uppercase tracking-wider text-muted">Causal Resolution Link</div>
                      <div className="mt-1 font-mono text-xs text-slate-200">
                        {rec.verification?.incident_resolved_at ? formatUtcShort(rec.verification.incident_resolved_at) : "Null (not persisted)"}
                      </div>
                      <div className="mt-0.5 text-[10px] text-subtle">
                        {reasonLabel(rec.verification?.incident_resolution_reason)}
                      </div>
                    </div>
                  </div>

                  {verDetail && verDetail.observations.length > 0 ? (
                    <div role="region" aria-label="Verification observations" tabIndex={0} className="overflow-x-auto rounded border border-border">
                      <table className="w-full text-left text-[11px] font-mono">
                        <thead className="border-b border-border bg-canvas/70 text-[10px] uppercase text-muted">
                          <tr>
                            <th className="px-2.5 py-1.5">Eval Time (UTC)</th>
                            <th className="px-2.5 py-1.5">Classification</th>
                            <th className="px-2.5 py-1.5">Reasons</th>
                          </tr>
                        </thead>
                        <tbody className="divide-y divide-border">
                          {verDetail.observations.slice(-20).map((obs) => (
                            <tr key={obs.observation_id}>
                              <td className="px-2.5 py-1.5 text-muted">{formatUtcShort(obs.eval_time)}</td>
                              <td className="px-2.5 py-1.5"><StatusBadge label={obs.classification} /></td>
                              <td className="px-2.5 py-1.5 font-sans text-slate-300">{obs.reason_codes.join(", ")}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  ) : null}
                </div>
              );
            })}
          </div>
        )}
      </Panel>

      {(reliability.unlinked_dispatch_jobs.length > 0 || reliability.unmatched_linked_dispatch_jobs.length > 0) ? (
        <Panel title="Additional Dispatch Jobs" subtitle="Unlinked (suppressed/pending) and unmatched linked jobs">
          <div className="space-y-2 font-mono text-[11px]">
            {reliability.unlinked_dispatch_jobs.map((dj) => (
              <div key={dj.job_id} className="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-elevated/40 px-3 py-2">
                <span>{dj.job_id} · <span className="text-muted">unlinked</span></span>
                <span><StatusBadge label={dj.status} /> {dj.reason ? `(${dj.reason})` : ""}</span>
              </div>
            ))}
            {reliability.unmatched_linked_dispatch_jobs.map((dj) => (
              <div key={dj.job_id} className="flex flex-wrap items-center justify-between gap-2 rounded border border-amber-500/25 bg-amber-500/5 px-3 py-2">
                <span>{dj.job_id} · <span className="text-amber-300">linked to omitted {shortenId(dj.investigation_id)}</span></span>
                <span><StatusBadge label={dj.status} /></span>
              </div>
            ))}
          </div>
        </Panel>
      ) : null}

      <div className="rounded-md border border-border bg-canvas/40 p-3 text-[11px] text-subtle">
        <div className="mb-1 flex items-center gap-1.5 font-mono text-[10px] uppercase tracking-wider text-muted">
          <ShieldAlert className="h-3.5 w-3.5" aria-hidden="true" />
          Contract Disclaimers
        </div>
        <ul className="list-disc space-y-0.5 pl-4">
          {reliability.disclaimers.map((d, i) => (
            <li key={i}>{d}</li>
          ))}
        </ul>
      </div>
    </div>
  );
}

function TimingCell({
  label,
  value,
  reason,
  note,
}: {
  label: string;
  value: string;
  reason?: string | null;
  note: string;
}) {
  return (
    <div className="rounded border border-border bg-elevated/40 p-3">
      <div className="text-[10px] uppercase tracking-wider text-muted">{label}</div>
      <div className={`mt-1 font-mono text-sm font-semibold tabular-nums ${value === "Unavailable" ? "text-subtle" : "text-slate-100"}`}>
        {value}
      </div>
      <div className="mt-0.5 text-[10px] text-subtle">
        {value === "Unavailable" && reason ? reasonLabel(reason) : note}
      </div>
    </div>
  );
}
