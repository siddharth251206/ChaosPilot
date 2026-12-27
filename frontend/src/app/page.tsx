import { MonitorRefresh } from "@/components/monitor-refresh";
import { LabHome } from "@/components/lab-home";
import Link from "next/link";
import { ArrowUpRight, AlertTriangle, BookOpen, FlaskConical, Play } from "lucide-react";
import { fetchIncidents, fetchReadiness } from "@/lib/chaospilot-api";
import { fetchLivePrometheusSnapshot } from "@/lib/prometheus-client";
import { getOperatingMode } from "@/lib/mode";
import { CURATED_EXPERIMENTS } from "@/lib/curated-experiments";
import { formatUtcShort, shortenId } from "@/lib/format";
import { ALL_INCIDENT_STATUSES, type IncidentStatus } from "@/lib/types";
import { EmptyState, MetricTile, NoticeBanner, Panel, StatusBadge } from "@/components/ui";
import { ServiceTopology } from "@/components/service-topology";
import { LiveMetricsPanel } from "@/components/live-metrics-panel";

export const dynamic = "force-dynamic";

export default async function OverviewPage() {
  if (getOperatingMode() === "demo") return <LabHome />;

  const [readyRes, incidentsRes, promRes] = await Promise.all([
    fetchReadiness(),
    fetchIncidents({ limit: 100 }),
    fetchLivePrometheusSnapshot(),
  ]);
  if (!readyRes.ok && !incidentsRes.ok && !promRes.ok) {
    return <LabHome offline />;
  }

  const disconnected = !readyRes.ok && readyRes.kind === "disconnected";
  const incidents = incidentsRes.ok ? incidentsRes.data.items : [];
  const hasMoreIncidents = incidentsRes.ok ? Boolean(incidentsRes.data.next_cursor) : false;

  const statusCounts = new Map<IncidentStatus, number>();
  for (const s of ALL_INCIDENT_STATUSES) statusCounts.set(s, 0);

  let activeAnomaliesTotal = 0;
  let openIdleCount = 0;
  let orderActiveAnomalies = 0;
  let paymentActiveAnomalies = 0;

  for (const inc of incidents) {
    statusCounts.set(inc.status, (statusCounts.get(inc.status) ?? 0) + 1);
    activeAnomaliesTotal += inc.active_anomaly_count;
    if (inc.status === "OPEN" && inc.active_anomaly_count === 0) openIdleCount += 1;
    if (inc.service === "order-service") orderActiveAnomalies += inc.active_anomaly_count;
    if (inc.service === "payment-service") paymentActiveAnomalies += inc.active_anomaly_count;
  }

  const prom = promRes.ok ? promRes.data : null;
  const targetsKnown = prom && prom.targets.orderServiceUp !== null && prom.targets.paymentServiceUp !== null;
  const readinessLabel = readyRes.ok
      ? readyRes.data.status.toUpperCase()
      : readyRes.kind === "disconnected"
        ? "UNREACHABLE"
        : "ERROR";
  const readinessTone = readyRes.ok && readyRes.data.status === "ready" ? "emerald" : "crimson";

  return (
    <div className="space-y-5">
      <header className="flex flex-wrap items-end justify-between gap-3 border-b border-border pb-4">
        <div>
          <h1 className="text-lg font-semibold tracking-tight text-slate-100">Operations Center</h1>
          <p className="mt-0.5 text-xs text-muted">
            Read-only local snapshot · {formatUtcShort(new Date().toISOString())}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Link
            href="/playground"
            className="inline-flex items-center gap-1.5 rounded border border-border bg-elevated px-3 py-1.5 text-xs font-medium text-amber-200 hover:border-amber-500/40"
          >
            <FlaskConical className="h-3.5 w-3.5" aria-hidden="true" />
            Chaos Playground
          </Link>
          <Link
            href="/academy"
            className="inline-flex items-center gap-1.5 rounded border border-border bg-elevated px-3 py-1.5 text-xs font-medium text-sky-300 hover:border-sky-500/40"
          >
            <BookOpen className="h-3.5 w-3.5" aria-hidden="true" />
            Academy
          </Link>
        </div>
      </header>

      <div className="flex flex-wrap items-center justify-between gap-4">
        <MonitorRefresh />
        <Link href="/monitor" className="text-sm text-sky-300">Learn to read these signals →</Link>
      </div>
      {incidentsRes.ok && incidents.some(inc => inc.active_anomaly_count > 0) && (
        <section className="rounded-xl border border-amber-400/30 bg-amber-400/5 p-4">
          <h2 className="font-semibold text-amber-200">Incidents with active anomalies</h2>
          <ul className="mt-2 divide-y divide-border text-sm">
            {incidents.filter(inc => inc.active_anomaly_count > 0).slice(0, 5).map(inc =>
              <li key={inc.incident_id} className="flex flex-wrap items-center gap-3 py-3">
                <Link className="text-sky-300" href={`/incidents/${encodeURIComponent(inc.incident_id)}`}>{inc.service} · {shortenId(inc.incident_id, 10, 4)}</Link>
                <StatusBadge label={inc.status} /> {inc.active_anomaly_count} active
                <Link className="ml-auto text-sky-300" href={`/incidents/${encodeURIComponent(inc.incident_id)}?tab=timeline`}>Audit timeline →</Link>
              </li>)}
          </ul>
          <Link className="text-sm text-sky-300" href="/incidents">All incident records →</Link>
        </section>
      )}

      {disconnected ? (
        <NoticeBanner kind="disconnected" title="Local control plane unreachable">
          Live laboratory sections degrade honestly to <span className="font-mono">Unavailable</span>. Start Docker Desktop / Compose to restore live telemetry, or explore offline verified archives in{" "}
          <Link href="/experiments" className="underline text-sky-300">Experiment Library</Link> and{" "}
          <Link href="/academy" className="underline text-sky-300">Academy</Link>.
        </NoticeBanner>
      ) : null}

      {openIdleCount > 0 ? (
        <NoticeBanner kind="info" title={`${openIdleCount} OPEN incident${openIdleCount === 1 ? "" : "s"} currently have 0 active anomalies`}>
          <span className="font-mono">OPEN</span> means unresolved lifecycle status — it does <strong>not</strong> imply an active outage when active anomaly count is 0.
        </NoticeBanner>
      ) : null}

      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <MetricTile
          label="Control-Plane /readyz"
          value={readinessLabel}
          sublabel="API process readiness only — NOT workload health"
          tone={readinessTone}
        />
        <MetricTile
          label="Prometheus Scrape Targets"
          value={
            prom && targetsKnown
              ? `${Number(Boolean(prom.targets.orderServiceUp)) + Number(Boolean(prom.targets.paymentServiceUp))}/2 UP`
              : "Unavailable"
          }
          sublabel="Allowlisted up{job=...} — scrape UP ≠ business health"
          tone={prom && targetsKnown ? (prom.targets.orderServiceUp && prom.targets.paymentServiceUp ? "emerald" : "crimson") : "slate"}
        />
        <MetricTile
          label="Active Anomalies"
          value={incidentsRes.ok ? activeAnomaliesTotal : "Unavailable"}
          sublabel={hasMoreIncidents ? "First 100 incidents loaded" : "Uncleared persisted anomaly episodes"}
          tone={activeAnomaliesTotal > 0 ? "crimson" : "slate"}
        />
        <MetricTile
          label="Order p95 / 5xx (Live 60s)"
          value={
            prom && prom.instant.order_p95 !== null
              ? `${(prom.instant.order_p95 * 1000).toFixed(1)} ms`
              : "Unavailable"
          }
          sublabel={
            prom && prom.instant.order_5xx_ratio !== null
              ? `5xx ratio: ${(prom.instant.order_5xx_ratio * 100).toFixed(2)}% · ${prom.instant.order_rps?.toFixed(2) ?? "—"} req/s`
              : "No active live Prometheus samples"
          }
          tone={prom && (prom.instant.order_p95 ?? 0) > 0.5 ? "amber" : "cyan"}
        />
      </div>

      <Panel
        title="Live Service Topology"
        subtitle="Scrape status shows whether Prometheus can collect metrics."
        action={
          <Link href="/architecture" className="text-xs text-sky-300 hover:underline">
            Full 10-node architecture →
          </Link>
        }
      >
        <ServiceTopology
          orderActiveAnomalies={incidentsRes.ok ? orderActiveAnomalies : null}
          paymentActiveAnomalies={incidentsRes.ok ? paymentActiveAnomalies : null}
          orderServiceUp={prom?.targets.orderServiceUp ?? null}
          paymentServiceUp={prom?.targets.paymentServiceUp ?? null}
          orderRps={prom?.instant.order_rps ?? null}
          orderP95Seconds={prom?.instant.order_p95 ?? null}
        />
      </Panel>

      <Panel
        title="Workload telemetry"
        subtitle={
          prom
            ? `15m range window (step ${prom.stepSeconds}s) collected ${formatUtcShort(prom.collectedAt)} · query errors: ${prom.queryErrors}`
            : "Server-side loopback Prometheus query_range (no arbitrary client PromQL)"
        }
      >
        {prom ? (
          <LiveMetricsPanel snapshot={prom} />
        ) : (
          <EmptyState
            title="Prometheus unavailable"
            description="Check the local Prometheus service and refresh to try again."
          />
        )}
      </Panel>

      <div className="grid gap-4 lg:grid-cols-2">
        <Panel
          title="Incident Counts by Status"
          subtitle="Lifecycle states across up to 100 recent incidents"
          action={<Link href="/incidents" className="text-xs text-sky-300 hover:underline">Explorer →</Link>}
        >
          {incidentsRes.ok ? (
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
              {ALL_INCIDENT_STATUSES.map((status) => (
                <Link
                  key={status}
                  href={`/incidents?status=${encodeURIComponent(status)}`}
                  className="rounded border border-border bg-elevated/40 px-2.5 py-2 hover:border-sky-500/40"
                >
                  <div className="font-mono text-[10px] uppercase tracking-wider text-muted">{status}</div>
                  <div className="mt-0.5 font-mono text-base font-semibold tabular-nums text-slate-100">
                    {statusCounts.get(status) ?? 0}
                  </div>
                </Link>
              ))}
            </div>
          ) : (
            <EmptyState title="Incident counts unavailable" description="Connect to the Go control plane to inspect live incident counts." />
          )}
        </Panel>

        <Panel
          title="Featured Historical Replays"
          subtitle="Curated, verified archived runs (never labeled live)"
          action={<Link href="/experiments" className="text-xs text-sky-300 hover:underline">All {CURATED_EXPERIMENTS.length} →</Link>}
        >
          <div className="space-y-2">
            {CURATED_EXPERIMENTS.filter((e) =>
              ["experiment-019", "experiment-020", "experiment-022", "exp-023-timeout-01"].includes(e.id),
            ).map((exp) => (
              <Link
                key={exp.id}
                href={`/experiments/${encodeURIComponent(exp.id)}`}
                className="flex items-center justify-between gap-3 rounded border border-border bg-elevated/30 px-3 py-2 hover:border-sky-500/40"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="font-mono text-xs font-semibold text-sky-300">{exp.shortLabel}</span>
                    <StatusBadge
                      label={exp.quality === "failed" ? exp.runnerStatus : exp.quality}
                      toneOverride={exp.quality === "complete" ? "emerald" : exp.quality === "failed" ? "crimson" : "amber"}
                    />
                  </div>
                  <div className="mt-0.5 truncate text-[11px] text-muted">{exp.title}</div>
                </div>
                <Play className="h-3.5 w-3.5 shrink-0 text-sky-400" aria-hidden="true" />
              </Link>
            ))}
          </div>
        </Panel>
      </div>

      <Panel
        title="Recent Persisted Incidents"
        subtitle={
          incidentsRes.ok
            ? `Showing ${Math.min(incidents.length, 10)} of ${incidents.length}${hasMoreIncidents ? "+" : ""} persisted incidents`
            : "Live incident API unavailable"
        }
        action={
          <Link href="/incidents" className="inline-flex items-center gap-1 text-xs text-sky-300 hover:underline">
            View all <ArrowUpRight className="h-3 w-3" aria-hidden="true" />
          </Link>
        }
      >
        {incidents.length === 0 ? (
          <EmptyState
            title="No live incidents loaded"
            description={incidentsRes.ok ? "The database contains zero incidents." : "Start the local stack to inspect live incidents."}
          />
        ) : (
          <div className="overflow-x-auto rounded border border-border">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-border bg-elevated/70 text-[10px] uppercase tracking-wider text-muted">
                <tr>
                  <th className="px-3 py-2">Incident</th>
                  <th className="px-3 py-2">Service</th>
                  <th className="px-3 py-2">Status</th>
                  <th className="px-3 py-2">Active / Total</th>
                  <th className="px-3 py-2">Updated (UTC)</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {incidents.slice(0, 10).map((inc) => {
                  const isIdleOpen = inc.status === "OPEN" && inc.active_anomaly_count === 0;
                  return (
                    <tr key={inc.incident_id} className="hover:bg-elevated/30">
                      <td className="px-3 py-2 font-mono text-[11px] text-sky-300">
                        <Link href={`/incidents/${encodeURIComponent(inc.incident_id)}`} className="hover:underline">
                          {shortenId(inc.incident_id, 14, 6)}
                        </Link>
                      </td>
                      <td className="px-3 py-2 font-mono text-[11px] text-slate-200">{inc.service}</td>
                      <td className="px-3 py-2">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <StatusBadge label={inc.status} dot />
                          {isIdleOpen ? (
                            <span className="inline-flex items-center gap-1 rounded border border-border bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-muted">
                              <AlertTriangle className="h-2.5 w-2.5 text-amber-400" aria-hidden="true" />
                              0 active
                            </span>
                          ) : null}
                        </div>
                      </td>
                      <td className="px-3 py-2 font-mono text-[11px] tabular-nums">
                        <span className={inc.active_anomaly_count > 0 ? "text-rose-300 font-semibold" : "text-slate-300"}>
                          {inc.active_anomaly_count}
                        </span>
                        <span className="text-subtle"> / {inc.total_anomaly_count}</span>
                      </td>
                      <td className="px-3 py-2 whitespace-nowrap font-mono text-[11px] text-muted">
                        {formatUtcShort(inc.updated_at)}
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
