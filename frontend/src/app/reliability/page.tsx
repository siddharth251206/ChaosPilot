import { LabOnly } from "@/components/lab-home";
import { getOperatingMode } from "@/lib/mode";
import Link from "next/link";
import { fetchEpisodeReliability, fetchIncidentAnomalies, fetchIncidents } from "@/lib/chaospilot-api";
import { formatDurationMs, formatUtcShort, shortenId } from "@/lib/format";
import type { ReliabilityReport } from "@/lib/types";
import { EmptyState, NoticeBanner, Panel, StatusBadge } from "@/components/ui";

export const dynamic = "force-dynamic";

interface RowEntry {
  incidentId: string;
  service: string;
  openingEventId: string;
  ruleId: string;
  openedAt: string;
  report: ReliabilityReport;
}

export default async function ReliabilityIndexPage() {
  if (getOperatingMode() === "demo") return <LabOnly title="Reliability Reports" />;
  const incidentsRes = await fetchIncidents({ limit: 10 });

  if (!incidentsRes.ok) {
    return (
      <div className="space-y-4">
        <header className="border-b border-border pb-4">
          <h1 className="text-lg font-semibold tracking-tight text-slate-100">Reliability Reports</h1>
          <p className="mt-0.5 text-xs text-muted">Episode-scoped reliability reports across recent incidents.</p>
        </header>
        <NoticeBanner kind={incidentsRes.kind === "disconnected" ? "disconnected" : "warn"} title="Control plane unavailable">
          {incidentsRes.message} Check the local control plane and refresh.
          <Link href="/experiments" className="ml-2 underline">Compare archived runs</Link>
        </NoticeBanner>
      </div>
    );
  }

  const incidents = incidentsRes.data.items;
  const anomalyResults = await Promise.all(
    incidents.map(async (inc) => ({
      inc,
      res: await fetchIncidentAnomalies(inc.incident_id, { limit: 100 }),
    })),
  );

  const missingEpisodes = anomalyResults.filter(({ res }) => !res.ok).length;
  const targets: Array<{ incidentId: string; service: string; openingEventId: string; ruleId: string; openedAt: string }> = [];
  for (const ar of anomalyResults) {
    if (!ar.res.ok) continue;
    const recent = [...ar.res.data.items]
      .sort((a, b) => b.opened_at.localeCompare(a.opened_at))
      .slice(0, 5);
    for (const ep of recent) {
      targets.push({
        incidentId: ar.inc.incident_id,
        service: ar.inc.service,
        openingEventId: ep.opening_event_id,
        ruleId: ep.rule_id,
        openedAt: ep.opened_at,
      });
    }
  }

  const reportResults = await Promise.all(
    targets.map(async (t) => ({
      ...t,
      res: await fetchEpisodeReliability(t.incidentId, t.openingEventId),
    })),
  );

  const rows: RowEntry[] = [];
  let failedReports = 0;
  for (const rr of reportResults) {
    if (rr.res.ok) {
      rows.push({
        incidentId: rr.incidentId,
        service: rr.service,
        openingEventId: rr.openingEventId,
        ruleId: rr.ruleId,
        openedAt: rr.openedAt,
        report: rr.res.data,
      });
    } else {
      failedReports += 1;
    }
  }

  return (
    <div className="space-y-5">
      <header className="border-b border-border pb-4">
        <h1 className="text-lg font-semibold tracking-tight text-slate-100">Reliability Reports</h1>
        <p className="mt-0.5 text-xs text-muted">
          Compare up to five recent anomaly episodes per incident across ten recent incidents.
        </p>
      </header>

      <NoticeBanner kind="info" title="External ground-truth TTD, TTR, MTTD, and MTTR are not stored in the Go domain database">
        Missing timings render honestly as <span className="font-mono">Unavailable</span> and are never coerced to <span className="font-mono">0</span>. Breach confirmation time is not fault TTD.
      </NoticeBanner>

      {missingEpisodes > 0 && (
        <NoticeBanner kind="warn" title={`Could not load episodes for ${missingEpisodes} incident(s)`}>Refresh to retry missing records.</NoticeBanner>
      )}
      {failedReports > 0 ? (
        <NoticeBanner kind="warn" title={`${failedReports} episode reliability report${failedReports === 1 ? "" : "s"} failed to load`} />
      ) : null}

      <Panel
        title={`Recent Episode Reports (${rows.length})`}
        subtitle="Select an episode to inspect its investigation and recovery evidence."
      >
        {rows.length === 0 ? (
          <EmptyState
            title="No reliability reports available"
            description={failedReports || missingEpisodes ? "Some requests failed. Check the control plane and refresh." : "No anomaly episodes were found across recent incidents."}
          />
        ) : (
          <div className="overflow-x-auto rounded border border-border">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-border bg-elevated/70 text-[10px] uppercase tracking-wider text-muted">
                <tr>
                  <th className="px-3 py-2">Incident / Episode</th>
                  <th className="px-3 py-2">Rule</th>
                  <th className="px-3 py-2">Opened (UTC)</th>
                  <th className="px-3 py-2">Dispatch Mode</th>
                  <th className="px-3 py-2">Model Duration</th>
                  <th className="px-3 py-2">Queue Wait</th>
                  <th className="px-3 py-2">Actuator Exec</th>
                  <th className="px-3 py-2">Verification</th>
                  <th className="px-3 py-2">External TTD / MTTR</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border font-mono text-[11px]">
                {rows.map((row) => {
                  const latestInv = row.report.investigations.at(-1);
                  const latestRec = row.report.recoveries.at(-1);
                  return (
                    <tr key={`${row.incidentId}:${row.openingEventId}`} className="hover:bg-elevated/30">
                      <td className="px-3 py-2">
                        <Link
                          href={`/incidents/${encodeURIComponent(row.incidentId)}?episode=${encodeURIComponent(row.openingEventId)}&tab=recovery`}
                          className="text-sky-300 hover:underline"
                        >
                          {shortenId(row.incidentId, 10, 5)}
                        </Link>
                        <div className="text-[10px] text-subtle" title={row.openingEventId}>
                          {shortenId(row.openingEventId, 12, 5)}
                        </div>
                      </td>
                      <td className="px-3 py-2 text-slate-200">{row.ruleId}</td>
                      <td className="px-3 py-2 whitespace-nowrap text-muted">{formatUtcShort(row.openedAt)}</td>
                      <td className="px-3 py-2">
                        {latestInv ? <StatusBadge label={latestInv.dispatch_mode} /> : <span className="text-subtle">None</span>}
                      </td>
                      <td className="px-3 py-2 tabular-nums text-slate-200">
                        {latestInv ? formatDurationMs(latestInv.model_workflow_duration_ms) : "Unavailable"}
                      </td>
                      <td className="px-3 py-2 tabular-nums text-slate-200">
                        {latestInv?.dispatch ? formatDurationMs(latestInv.dispatch.queue_wait_ms) : "Unavailable"}
                      </td>
                      <td className="px-3 py-2 tabular-nums text-slate-200">
                        {latestRec ? formatDurationMs(latestRec.execution_duration_ms) : "Unavailable"}
                      </td>
                      <td className="px-3 py-2">
                        {latestRec?.verification ? (
                          <StatusBadge label={latestRec.verification.status} dot />
                        ) : (
                          <span className="text-subtle">None</span>
                        )}
                      </td>
                      <td className="px-3 py-2 text-subtle">
                        {formatDurationMs(row.report.external_ground_truth.ttd_ms)} /{" "}
                        {formatDurationMs(row.report.external_ground_truth.mttr_ms)}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}
