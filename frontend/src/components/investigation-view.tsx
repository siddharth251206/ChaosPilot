import { AlertCircle, CheckCircle2, FileSearch, GitBranch } from "lucide-react";
import type { EvidenceSnapshot, InvestigationDTO, ReliabilityReport } from "@/lib/types";
import { formatDurationMs, formatNumber, formatRawMs, formatUtcShort, reasonLabel, shortenId } from "@/lib/format";
import { EmptyState, NoticeBanner, Panel, StatusBadge } from "./ui";
import { EvidenceCharts } from "./evidence-charts";

export function InvestigationView({
  investigations,
  reliability,
  evidence,
  investigationsError,
  evidenceError,
}: {
  investigations: InvestigationDTO[] | null;
  reliability: ReliabilityReport | null;
  evidence: EvidenceSnapshot | null;
  investigationsError?: string | null;
  evidenceError?: string | null;
}) {
  const relById = new Map((reliability?.investigations ?? []).map((i) => [i.investigation_id, i]));

  return (
    <div className="space-y-4">
      {investigationsError ? (
        <NoticeBanner kind="warn" title="Investigation records unavailable">
          {investigationsError}
        </NoticeBanner>
      ) : null}

      {investigationsError && !investigations ? null : !investigations || investigations.length === 0 ? (
        <EmptyState
          title="No investigation revisions for this episode"
          description="No AI root-cause investigation has been recorded for the selected anomaly opening event."
        />
      ) : (
        investigations.map((inv) => {
          const relInv = relById.get(inv.investigation_id);
          const prop = inv.proposal_payload;
          return (
            <Panel
              key={inv.investigation_id}
              title={`Investigation Revision ${inv.revision}`}
              subtitle={`${inv.investigation_id} · Model: ${inv.model_version ?? inv.configured_model}`}
              action={
                <div className="flex flex-wrap items-center gap-1.5">
                  <StatusBadge label={inv.status} dot />
                  <StatusBadge label={relInv?.dispatch_mode ?? "unknown"} />
                </div>
              }
            >
              <div className="space-y-4">
                <details className="text-sm">
                  <summary>Workflow timing, tokens and revision history</summary>
                  <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                  <div className="rounded border border-border bg-elevated/40 p-3">
                    <div className="text-[10px] uppercase tracking-wider text-muted">Workflow Duration</div>
                    <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-slate-100">
                      {relInv ? formatDurationMs(relInv.model_workflow_duration_ms) : formatRawMs(inv.telemetry.duration_ms)}
                    </div>
                    <div className="mt-0.5 text-[10px] text-subtle">model/workflow only</div>
                  </div>
                  <div className="rounded border border-border bg-elevated/40 p-3">
                    <div className="text-[10px] uppercase tracking-wider text-muted">Dispatch Queue / Total</div>
                    <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-slate-100">
                      {relInv?.dispatch
                        ? `${formatDurationMs(relInv.dispatch.queue_wait_ms)} / ${formatDurationMs(relInv.dispatch.total_dispatch_ms)}`
                        : "Unavailable"}
                    </div>
                    <div className="mt-0.5 text-[10px] text-subtle">
                      {relInv?.dispatch ? `job ${shortenId(relInv.dispatch.job_id)}` : "manual or unlinked"}
                    </div>
                  </div>
                  <div className="rounded border border-border bg-elevated/40 p-3">
                    <div className="text-[10px] uppercase tracking-wider text-muted">Tokens (In / Out / Total)</div>
                    <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-slate-100">
                      {inv.telemetry.total_tokens !== null
                        ? `${formatNumber(inv.telemetry.prompt_tokens)} / ${formatNumber(inv.telemetry.output_tokens)} / ${formatNumber(inv.telemetry.total_tokens)}`
                        : "Unavailable"}
                    </div>
                    <div className="mt-0.5 text-[10px] text-subtle">
                      retries: {inv.telemetry.validation_retries ?? "—"} · fetches: {inv.telemetry.evidence_fetches ?? "—"}
                    </div>
                  </div>
                  <div className="rounded border border-border bg-elevated/40 p-3">
                    <div className="text-[10px] uppercase tracking-wider text-muted">Lineage / Completed</div>
                    <div className="mt-1 font-mono text-xs text-slate-200">
                      rev {inv.revision} {inv.previous_investigation_id ? `← ${shortenId(inv.previous_investigation_id)}` : "(initial)"}
                    </div>
                    <div className="mt-0.5 font-mono text-[10px] text-subtle">{formatUtcShort(inv.completed_at)}</div>
                  </div>
                  </div>
                </details>

                {inv.failure_reason ? (
                  <NoticeBanner kind="warn" title={`Investigation ended with ${inv.status}`}>
                    Reason: <span className="font-mono">{reasonLabel(inv.failure_reason)}</span>
                    {inv.error_detail ? ` — ${inv.error_detail}` : ""}
                  </NoticeBanner>
                ) : null}

                {prop ? (
                  <div className="space-y-4">
                    <div className="rounded-md border border-border bg-elevated/30 p-3.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex items-center gap-2 text-xs font-semibold text-slate-100">
                          <FileSearch className="h-3.5 w-3.5 text-violet-400" aria-hidden="true" />
                          AI root cause hypothesis
                        </div>
                        <div className="flex flex-wrap items-center gap-2">
                          <StatusBadge label={prop.assessment_status} toneOverride="violet" />
                          <span className="rounded border border-amber-500/25 bg-amber-500/10 px-2 py-0.5 font-mono text-[11px] text-amber-200">
                            LLM Score: {(prop.confidence.score * 100).toFixed(0)}% (uncalibrated)
                          </span>
                        </div>
                      </div>
                      <p className="mt-2.5 text-xs leading-relaxed text-slate-200">{prop.root_cause_summary}</p>
                      <p className="mt-2 text-[11px] text-muted">
                        Confidence rationale: {prop.confidence.rationale}{" "}
                        <span className="font-mono text-subtle">
                          (is_calibrated_probability={String(prop.confidence.is_calibrated_probability)})
                        </span>
                      </p>
                      <div className="mt-3 rounded border border-border/80 bg-canvas/50 px-2.5 py-1.5 text-[11px] text-amber-200/90">
                        Supported hypotheses are AI-generated diagnostic proposals — <strong>not</strong> confirmed root causes.
                      </div>
                    </div>

                    <div className="grid gap-3 md:grid-cols-2">
                      <div className="rounded-md border border-border bg-elevated/30 p-3">
                        <div className="flex items-center gap-1.5 text-xs font-semibold text-slate-200">
                          <GitBranch className="h-3.5 w-3.5 text-sky-400" aria-hidden="true" />
                          Affected Component &amp; Dependency Path
                        </div>
                        <div className="mt-2 font-mono text-xs text-slate-100">{prop.affected_component}</div>
                        <div className="mt-2 flex flex-wrap items-center gap-1.5">
                          {prop.dependency_path.map((hop, idx) => (
                            <span key={`${hop}-${idx}`} className="flex items-center gap-1.5 font-mono text-[11px]">
                              <span className="rounded border border-border bg-canvas px-2 py-0.5 text-sky-200">{hop}</span>
                              {idx < prop.dependency_path.length - 1 ? <span className="text-subtle">→</span> : null}
                            </span>
                          ))}
                        </div>
                      </div>

                      <div className="rounded-md border border-border bg-elevated/30 p-3">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-xs font-semibold text-slate-200">Recommended Diagnostic Action</span>
                          <StatusBadge label="advisory only" toneOverride="slate" />
                        </div>
                        <div className="mt-2 font-mono text-xs text-sky-300">
                          {prop.recommended_action.action_type} → {prop.recommended_action.target_component}
                        </div>
                        <p className="mt-1.5 text-[11px] leading-relaxed text-muted">{prop.recommended_action.rationale}</p>
                      </div>
                    </div>

                    <div>
                      <h3 className="mb-2 text-xs font-semibold text-slate-200">
                        Evidence Citations ({prop.evidence_citations.length})
                      </h3>
                      <div role="region" aria-label="Evidence citations" tabIndex={0} className="overflow-x-auto rounded border border-border">
                        <table className="w-full text-left text-xs">
                          <thead className="border-b border-border bg-elevated/70 text-[10px] uppercase tracking-wider text-muted">
                            <tr>
                              <th className="px-3 py-2">Query</th>
                              <th className="px-3 py-2">Value</th>
                              <th className="px-3 py-2">Status</th>
                              <th className="px-3 py-2">Timestamp (UTC)</th>
                              <th className="px-3 py-2">Observation</th>
                              <th className="px-3 py-2">Citation ID</th>
                            </tr>
                          </thead>
                          <tbody className="divide-y divide-border font-mono text-[11px]">
                            {prop.evidence_citations.map((cit) => (
                              <tr key={cit.citation_id} className="hover:bg-elevated/30">
                                <td className="px-3 py-2 text-sky-300">{cit.query_id}</td>
                                <td className="px-3 py-2 tabular-nums text-slate-100">
                                  {cit.referenced_value !== null ? cit.referenced_value.toFixed(4) : "Unavailable"}
                                </td>
                                <td className="px-3 py-2">
                                  <StatusBadge label={cit.referenced_status} />
                                </td>
                                <td className="px-3 py-2 whitespace-nowrap text-muted">{formatUtcShort(cit.referenced_timestamp)}</td>
                                <td className="px-3 py-2 font-sans text-slate-300">{cit.observation_summary}</td>
                                <td className="px-3 py-2 text-subtle" title={cit.citation_id}>{shortenId(cit.citation_id, 10, 6)}</td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    </div>

                    <div className="grid gap-3 md:grid-cols-2">
                      <div className="rounded-md border border-border bg-elevated/30 p-3">
                        <h3 className="text-xs font-semibold text-slate-200">Alternative Hypotheses</h3>
                        {prop.alternative_hypotheses.length === 0 ? (
                          <p className="mt-1.5 text-[11px] text-muted">None recorded.</p>
                        ) : (
                          <ul className="mt-2 space-y-2 text-[11px]">
                            {prop.alternative_hypotheses.map((alt, i) => (
                              <li key={i} className="rounded border border-border bg-canvas/50 p-2">
                                <div className="font-medium text-slate-200">{alt.summary}</div>
                                <div className="mt-0.5 text-muted">Why not primary: {alt.why_not_primary}</div>
                              </li>
                            ))}
                          </ul>
                        )}
                      </div>

                      <div className="rounded-md border border-border bg-elevated/30 p-3">
                        <h3 className="text-xs font-semibold text-slate-200">Uncertainty Notes</h3>
                        {prop.uncertainty_notes.length === 0 ? (
                          <p className="mt-1.5 text-[11px] text-muted">None recorded.</p>
                        ) : (
                          <ul className="mt-2 space-y-1.5 text-[11px] text-slate-300">
                            {prop.uncertainty_notes.map((note, i) => (
                              <li key={i} className="flex items-start gap-1.5">
                                <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-400" aria-hidden="true" />
                                <span>{note}</span>
                              </li>
                            ))}
                          </ul>
                        )}
                      </div>
                    </div>
                  </div>
                ) : null}
              </div>
            </Panel>
          );
        })
      )}

      <Panel
        title="Episode Evidence Snapshot Metrics"
        subtitle={
          evidence
            ? `${evidence.snapshot_id} · Window ${formatUtcShort(evidence.window.start)} → ${formatUtcShort(evidence.window.end)} (${evidence.window.duration_seconds}s, step ${evidence.window.step_seconds}s)`
            : "Prometheus range samples captured at anomaly confirmation time"
        }
        action={evidence ? <StatusBadge label={evidence.coverage_status} dot /> : undefined}
      >
        {evidenceError ? (
          <NoticeBanner kind="warn" title="Evidence snapshot unavailable">{evidenceError}</NoticeBanner>
        ) : evidence ? (
          <div className="space-y-4">
            <EvidenceCharts metricEvidence={evidence.metric_evidence} />
            {evidence.missing_evidence.length > 0 ? (
              <div>
                <h3 className="mb-2 text-xs font-semibold text-slate-200">
                  Missing / Deferred Evidence ({evidence.missing_evidence.length})
                </h3>
                <ul className="grid gap-1.5 md:grid-cols-2">
                  {evidence.missing_evidence.map((m, i) => (
                    <li key={`${m.category}-${m.target}-${i}`} className="flex items-start gap-2 rounded border border-border bg-canvas/50 px-3 py-2 text-[11px]">
                      <CheckCircle2 className="mt-0.5 h-3 w-3 shrink-0 text-subtle" aria-hidden="true" />
                      <div>
                        <span className="font-mono text-slate-300">{m.target}</span>{" "}
                        <span className="font-mono text-[10px] uppercase text-amber-300/90">[{m.status}]</span>
                        <div className="text-muted">{m.detail}</div>
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </div>
        ) : (
          <EmptyState title="No evidence snapshot loaded" description="Select an anomaly opening event to load its retrospective metric window." />
        )}
      </Panel>
    </div>
  );
}
