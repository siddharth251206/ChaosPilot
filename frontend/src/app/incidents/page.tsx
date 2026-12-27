import { LabOnly } from "@/components/lab-home";
import { getOperatingMode } from "@/lib/mode";
import Link from "next/link";
import { fetchIncidents } from "@/lib/chaospilot-api";
import { formatUtcShort, shortenId } from "@/lib/format";
import { ALL_INCIDENT_STATUSES } from "@/lib/types";
import { EmptyState, NoticeBanner, Panel, StatusBadge } from "@/components/ui";

export const dynamic = "force-dynamic";

const ALLOWED_SERVICES = ["order-service", "payment-service"];

function single(v: string | string[] | undefined): string {
  return typeof v === "string" ? v.trim() : "";
}

export default async function IncidentsPage({
  searchParams,
}: {
  searchParams: Promise<{ service?: string | string[]; status?: string | string[]; cursor?: string | string[] }>;
}) {
  if (getOperatingMode() === "demo") return <LabOnly title="Incident Explorer" />;
  const sp = await searchParams;
  const service = single(sp.service);
  const status = single(sp.status);
  const cursor = single(sp.cursor);

  const validService = ALLOWED_SERVICES.includes(service) ? service : "";
  const validStatus = ALL_INCIDENT_STATUSES.includes(status as (typeof ALL_INCIDENT_STATUSES)[number])
    ? status
    : "";

  const res = await fetchIncidents({
    service: validService || undefined,
    status: validStatus || undefined,
    cursor: cursor || undefined,
    limit: 25,
  });

  const invalidFilterNotice =
    (service && !validService) || (status && !validStatus)
      ? "Ignored unrecognized filter parameter. Allowed services: order-service, payment-service."
      : null;

  const items = res.ok ? res.data.items : [];
  const nextCursor = res.ok ? res.data.next_cursor : undefined;

  const buildHref = (next?: string) => {
    const qs = new URLSearchParams();
    if (validService) qs.set("service", validService);
    if (validStatus) qs.set("status", validStatus);
    if (next) qs.set("cursor", next);
    const s = qs.toString();
    return s ? `/incidents?${s}` : "/incidents";
  };

  return (
    <div className="space-y-5">
      <header className="border-b border-border pb-4">
        <h1 className="text-lg font-semibold tracking-tight text-slate-100">Incident Explorer</h1>
        <p className="mt-0.5 text-xs text-muted">
          An incident can stay open after every anomaly clears.
        </p>
      </header>

      <Panel title="Filters">
        <form method="get" action="/incidents" className="flex flex-wrap items-end gap-3">
          <div className="flex flex-col gap-1">
            <label htmlFor="service" className="text-[10px] font-medium uppercase tracking-wider text-muted">
              Service
            </label>
            <select
              id="service"
              name="service"
              defaultValue={validService}
              className="rounded border border-border bg-elevated px-2.5 py-1.5 font-mono text-xs text-slate-100 focus:border-sky-500/50"
            >
              <option value="">All services</option>
              {ALLOWED_SERVICES.map((svc) => (
                <option key={svc} value={svc}>
                  {svc}
                </option>
              ))}
            </select>
          </div>

          <div className="flex flex-col gap-1">
            <label htmlFor="status" className="text-[10px] font-medium uppercase tracking-wider text-muted">
              Status
            </label>
            <select
              id="status"
              name="status"
              defaultValue={validStatus}
              className="rounded border border-border bg-elevated px-2.5 py-1.5 font-mono text-xs text-slate-100 focus:border-sky-500/50"
            >
              <option value="">All statuses</option>
              {ALL_INCIDENT_STATUSES.map((st) => (
                <option key={st} value={st}>
                  {st}
                </option>
              ))}
            </select>
          </div>

          <button
            type="submit"
            className="rounded border border-sky-500/40 bg-sky-500/15 px-3 py-1.5 text-xs font-medium text-sky-200 hover:bg-sky-500/25"
          >
            Apply Filters
          </button>

          {validService || validStatus || cursor ? (
            <Link
              href="/incidents"
              className="rounded border border-border bg-elevated px-3 py-1.5 text-xs text-muted hover:text-slate-200"
            >
              Reset
            </Link>
          ) : null}
        </form>
      </Panel>

      {invalidFilterNotice ? <NoticeBanner kind="warn" title={invalidFilterNotice} /> : null}

      {!res.ok ? (
        <NoticeBanner kind={res.kind === "disconnected" ? "disconnected" : "warn"} title="Unable to load incidents">
          {res.message} Check the local control plane, then apply the filters again.
          <Link className="ml-2 underline" href="/experiments">Browse historical replays</Link>
        </NoticeBanner>
      ) : null}

      {res.ok && <Panel
        title={`Incidents (${items.length})`}
        action={
          <div className="flex items-center gap-2">
            {cursor ? (
              <Link
                href={buildHref(undefined)}
                className="rounded border border-border bg-elevated px-2.5 py-1 text-xs text-muted hover:text-slate-200"
              >
                First page
              </Link>
            ) : null}
            {nextCursor ? (
              <Link
                href={buildHref(nextCursor)}
                className="rounded border border-border bg-elevated px-2.5 py-1 text-xs text-sky-300 hover:border-sky-500/40"
              >
                Next page →
              </Link>
            ) : null}
          </div>
        }
      >
        {items.length === 0 ? (
          <EmptyState
            title="No matching incidents"
            description="Try another service or clear the filters to see all records."
          />
        ) : (
          <div className="overflow-x-auto rounded border border-border">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-border bg-elevated/70 text-[10px] uppercase tracking-wider text-muted">
                <tr>
                  <th className="px-3 py-2">Incident ID</th>
                  <th className="px-3 py-2">Service</th>
                  <th className="px-3 py-2">Status</th>
                  <th className="px-3 py-2">Episode State</th>
                  <th className="px-3 py-2">Version</th>
                  <th className="px-3 py-2">Opened (UTC)</th>
                  <th className="px-3 py-2">Updated (UTC)</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {items.map((inc) => {
                  const active = inc.active_anomaly_count > 0;
                  const stateLabel = active
                    ? `${inc.active_anomaly_count} active`
                    : inc.status === "OPEN"
                      ? "idle / cleared"
                      : inc.status === "RESOLVED"
                        ? "resolved"
                        : "0 active";
                  return (
                    <tr key={inc.incident_id} className="hover:bg-elevated/30">
                      <td className="px-3 py-2 font-mono text-[11px] text-sky-300" title={inc.incident_id}>
                        <Link href={`/incidents/${encodeURIComponent(inc.incident_id)}`} className="hover:underline">
                          {shortenId(inc.incident_id, 16, 6)}
                        </Link>
                      </td>
                      <td className="px-3 py-2 font-mono text-[11px] text-slate-200">{inc.service}</td>
                      <td className="px-3 py-2">
                        <StatusBadge label={inc.status} dot />
                      </td>
                      <td className="px-3 py-2">
                        <StatusBadge
                          label={`${stateLabel} (${inc.total_anomaly_count} total)`}
                          toneOverride={active ? "crimson" : inc.status === "OPEN" ? "amber" : "slate"}
                        />
                      </td>
                      <td className="px-3 py-2 font-mono text-[11px] tabular-nums text-muted">v{inc.version}</td>
                      <td className="px-3 py-2 whitespace-nowrap font-mono text-[11px] text-muted">
                        {formatUtcShort(inc.opened_at)}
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
      </Panel>}
    </div>
  );
}
