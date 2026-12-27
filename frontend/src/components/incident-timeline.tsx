import Link from "next/link";
import type { AuditEvent } from "@/lib/types";
import { formatUtcShort, shortenId } from "@/lib/format";
import { EmptyState, Panel, StatusBadge } from "./ui";

function eventTone(eventType: string): "emerald" | "amber" | "crimson" | "cyan" | "violet" | "slate" {
  if (eventType.includes("cleared") || eventType.includes("completed") || eventType.includes("verified")) return "emerald";
  if (eventType.includes("opened") || eventType.includes("failed") || eventType.includes("escalated")) return "crimson";
  if (eventType.includes("investigation") || eventType.includes("dispatch")) return "violet";
  if (eventType.includes("recovery")) return "cyan";
  if (eventType.includes("lifecycle")) return "amber";
  return "slate";
}

function summarizePayload(ev: AuditEvent): string {
  const p = ev.payload;
  if (ev.event_type === "lifecycle_transition") {
    return `${String(p.from_status ?? "?")} → ${String(p.to_status ?? "?")} (${String(p.reason ?? "no reason")})`;
  }
  if (ev.event_type.startsWith("anomaly_")) {
    return `${String(p.rule_id ?? "?")} on ${String(p.service ?? "?")} · observed=${String(p.observed ?? "—")} threshold=${String(p.threshold ?? "—")}`;
  }
  if (ev.event_type.startsWith("investigation_")) {
    return `${shortenId(String(p.investigation_id ?? ""))} rev=${String(p.revision ?? "?")} status=${String(p.status ?? "?")}`;
  }
  if (ev.event_type.startsWith("recovery_")) {
    return `${shortenId(String(p.action_id ?? ""))} ${String(p.action_type ?? "")} status=${String(p.status ?? p.verification_status ?? "?")}`;
  }
  return Object.keys(p).slice(0, 4).join(", ") || "empty payload";
}

export function IncidentTimeline({
  events,
  incidentId,
  selectedEpisode,
  nextCursor,
}: {
  events: AuditEvent[];
  incidentId: string;
  selectedEpisode?: string;
  nextCursor?: string;
}) {
  return (
    <Panel
      title="Chronological Audit Timeline"
      subtitle="Append-only incident_events (equal timestamps use deterministic ID tie-breaker)"
      action={
        nextCursor ? (
          <Link
            href={`/incidents/${encodeURIComponent(incidentId)}?${new URLSearchParams({
              ...(selectedEpisode ? { episode: selectedEpisode } : {}),
              tab: "timeline",
              events_cursor: nextCursor,
            }).toString()}`}
            className="rounded border border-border bg-elevated px-2.5 py-1 text-xs text-sky-300 hover:border-sky-500/40"
          >
            Next page →
          </Link>
        ) : undefined
      }
    >
      {events.length === 0 ? (
        <EmptyState title="No audit events returned" description="No persisted incident_events matched this page." />
      ) : (
        <ol className="space-y-2 border-l border-border pl-4">
          {events.map((ev) => (
            <li key={ev.event_id} className="relative rounded border border-border bg-elevated/30 px-3 py-2">
              <span
                className="absolute -left-[21px] top-3 h-2 w-2 rounded-full border border-panel bg-slate-400"
                aria-hidden="true"
              />
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <StatusBadge label={ev.event_type} toneOverride={eventTone(ev.event_type)} />
                  <span className="font-mono text-[10px] text-subtle" title={ev.event_id}>
                    {shortenId(ev.event_id, 14, 6)}
                  </span>
                </div>
                <span className="font-mono text-[11px] tabular-nums text-muted">{formatUtcShort(ev.recorded_at)}</span>
              </div>
              <p className="mt-1 font-mono text-[11px] text-slate-300">{summarizePayload(ev)}</p>
            </li>
          ))}
        </ol>
      )}
    </Panel>
  );
}
