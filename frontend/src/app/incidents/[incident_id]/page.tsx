import { LabOnly } from "@/components/lab-home";
import { getOperatingMode } from "@/lib/mode";
import Link from "next/link";
import { ArrowLeft } from "lucide-react";
import {
  fetchEpisodeEvidence,
  fetchEpisodeInvestigations,
  fetchEpisodeReliability,
  fetchIncident,
  fetchIncidentAnomalies,
  fetchIncidentEvents,
  fetchIncidentRecoveryActions,
  fetchRecoveryVerification,
} from "@/lib/chaospilot-api";
import { formatUtcShort, shortenId } from "@/lib/format";
import type { RecoveryActionDTO, RecoveryVerificationDetail } from "@/lib/types";
import { EmptyState, NoticeBanner, Panel, StatusBadge } from "@/components/ui";
import { InvestigationView } from "@/components/investigation-view";
import { RecoveryReliabilityView } from "@/components/recovery-reliability-view";
import { IncidentTimeline } from "@/components/incident-timeline";
import { WorkflowStepper } from "@/components/workflow-stepper";

export const dynamic = "force-dynamic";

type TabId = "investigation" | "recovery" | "timeline";

function single(v: string | string[] | undefined): string {
  return typeof v === "string" ? v.trim() : "";
}

function normalizeTab(raw: string): TabId {
  if (raw === "recovery" || raw === "timeline") return raw;
  return "investigation";
}

export default async function IncidentDetailPage({
  params,
  searchParams,
}: {
  params: Promise<{ incident_id: string }>;
  searchParams: Promise<{
    episode?: string | string[];
    tab?: string | string[];
    anomalies_cursor?: string | string[];
    events_cursor?: string | string[];
  }>;
}) {
  if (getOperatingMode() === "demo") return <LabOnly title="Incident detail" />;
  const { incident_id: incidentId } = await params;
  const sp = await searchParams;
  const requestedEpisode = single(sp.episode);
  const tab = normalizeTab(single(sp.tab));
  const anomaliesCursor = single(sp.anomalies_cursor);
  const eventsCursor = single(sp.events_cursor);

  const [incidentRes, anomaliesRes] = await Promise.all([
    fetchIncident(incidentId),
    fetchIncidentAnomalies(incidentId, { limit: 100, cursor: anomaliesCursor || undefined }),
  ]);

  if (!incidentRes.ok) {
    return (
      <div className="space-y-4">
        <Link href="/incidents" className="inline-flex items-center gap-1.5 text-xs text-sky-300 hover:underline">
          <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
          Back to Incidents
        </Link>
        <NoticeBanner
          kind={incidentRes.kind === "disconnected" ? "disconnected" : "warn"}
          title={incidentRes.kind === "not_found" ? "Incident not found" : "Unable to load incident"}
        >
          <h1 className="sr-only">Incident details unavailable</h1>
          {incidentRes.message} (<span className="font-mono">{incidentId}</span>)
        </NoticeBanner>
      </div>
    );
  }

  const incident = incidentRes.data.incident;
  const rawEpisodes = anomaliesRes.ok ? anomaliesRes.data.items : [];
  const episodes = [...rawEpisodes].sort((a, b) => b.opened_at.localeCompare(a.opened_at));
  const activeCountOnPage = episodes.filter((e) => !e.cleared_at).length;

  const selectedEpisodeId = requestedEpisode || episodes[0]?.opening_event_id || "";
  const selectedEpisode = episodes.find((e) => e.opening_event_id === selectedEpisodeId) ?? null;

  const buildUrl = (overrides: { episode?: string; tab?: TabId; anomalies_cursor?: string; events_cursor?: string }) => {
    const qs = new URLSearchParams();
    const ep = overrides.episode ?? selectedEpisodeId;
    const t = overrides.tab ?? tab;
    if (ep) qs.set("episode", ep);
    qs.set("tab", t);
    if (overrides.anomalies_cursor) qs.set("anomalies_cursor", overrides.anomalies_cursor);
    if (overrides.events_cursor) qs.set("events_cursor", overrides.events_cursor);
    return `/incidents/${encodeURIComponent(incidentId)}?${qs.toString()}`;
  };

  let investigationContent: React.ReactNode = null;
  let recoveryContent: React.ReactNode = null;
  let timelineContent: React.ReactNode = null;

  if (tab === "investigation" && selectedEpisodeId) {
    const [invRes, relRes, evRes] = await Promise.all([
      fetchEpisodeInvestigations(incidentId, selectedEpisodeId),
      fetchEpisodeReliability(incidentId, selectedEpisodeId),
      fetchEpisodeEvidence(incidentId, selectedEpisodeId),
    ]);
    investigationContent = (
      <div className="space-y-4">
        {relRes.ok ? <WorkflowStepper reliability={relRes.data} /> : null}
        <InvestigationView
          investigations={invRes.ok ? invRes.data.items : null}
          reliability={relRes.ok ? relRes.data : null}
          evidence={evRes.ok ? evRes.data : null}
          investigationsError={!invRes.ok ? invRes.message : null}
          evidenceError={!evRes.ok ? evRes.message : null}
        />
      </div>
    );
  } else if (tab === "recovery" && selectedEpisodeId) {
    const [relRes, actionsRes] = await Promise.all([
      fetchEpisodeReliability(incidentId, selectedEpisodeId),
      fetchIncidentRecoveryActions(incidentId),
    ]);

    let recoveryActions: RecoveryActionDTO[] = [];
    let recoveryApiDisabledNote: string | null = null;
    const verificationByAction: Record<string, RecoveryVerificationDetail> = {};

    if (actionsRes.ok) {
      recoveryActions = actionsRes.data.recovery_actions.filter((a) => a.opening_event_id === selectedEpisodeId);
      const verResults = await Promise.all(
        recoveryActions.map(async (action) => ({
          actionId: action.action_id,
          res: await fetchRecoveryVerification(action.action_id),
        })),
      );
      for (const vr of verResults) {
        if (vr.res.ok) verificationByAction[vr.actionId] = vr.res.data;
      }
    } else if (actionsRes.kind === "disabled") {
      recoveryApiDisabledNote = `${actionsRes.message} (HTTP 503).`;
    } else {
      recoveryApiDisabledNote = `Detailed recovery endpoint unavailable: ${actionsRes.message}.`;
    }

    recoveryContent = (
      <div className="space-y-4">
        {relRes.ok ? <WorkflowStepper reliability={relRes.data} /> : null}
        <RecoveryReliabilityView
          reliability={relRes.ok ? relRes.data : null}
          reliabilityError={!relRes.ok ? relRes.message : null}
          recoveryActions={recoveryActions}
          recoveryApiDisabledNote={recoveryApiDisabledNote}
          verificationByAction={verificationByAction}
        />
      </div>
    );
  } else if (tab === "timeline") {
    const eventsRes = await fetchIncidentEvents(incidentId, {
      limit: 50,
      cursor: eventsCursor || undefined,
    });
    timelineContent = eventsRes.ok ? (
      <IncidentTimeline
        events={eventsRes.data.items}
        incidentId={incidentId}
        selectedEpisode={selectedEpisodeId || undefined}
        nextCursor={eventsRes.data.next_cursor}
      />
    ) : (
      <NoticeBanner kind="warn" title="Unable to load audit timeline">
        {eventsRes.message}
      </NoticeBanner>
    );
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Link href="/incidents" className="inline-flex items-center gap-1.5 text-xs text-sky-300 hover:underline">
          <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
          Back to Incidents
        </Link>
        <div className="flex items-center gap-2">
          <StatusBadge label={incident.status} dot />
          <span className="rounded border border-border bg-elevated px-2 py-0.5 font-mono text-[11px] text-muted">
            v{incident.version}
          </span>
        </div>
      </div>

      <header className="rounded-md border border-border bg-panel p-4">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <div className="font-mono text-[11px] uppercase tracking-wider text-muted">{incident.service}</div>
            <h1 className="mt-0.5 break-all font-mono text-base font-semibold text-slate-100">{incident.incident_id}</h1>
          </div>
          <div className="grid grid-cols-2 gap-x-6 gap-y-2 text-[11px] sm:grid-cols-3">
            <div>
              <div className="text-muted">Opened (UTC)</div>
              <div className="font-mono text-slate-200">{formatUtcShort(incident.opened_at)}</div>
            </div>
            <div>
              <div className="text-muted">Updated (UTC)</div>
              <div className="font-mono text-slate-200">{formatUtcShort(incident.updated_at)}</div>
            </div>
            <div>
              <div className="text-muted">Resolved (UTC)</div>
              <div className="font-mono text-slate-200">{incident.resolved_at ? formatUtcShort(incident.resolved_at) : "Unresolved"}</div>
            </div>
          </div>
        </div>

        {incident.escalation_reason ? (
          <div className="mt-3">
            <NoticeBanner kind="warn" title="Escalation Reason">
              {incident.escalation_reason}
              {incident.escalated_at ? ` (${formatUtcShort(incident.escalated_at)})` : ""}
            </NoticeBanner>
          </div>
        ) : null}

        {incident.status === "OPEN" && activeCountOnPage === 0 && anomaliesRes.ok ? (
          <div className="mt-3">
            <NoticeBanner kind="info" title="OPEN incident with 0 active anomaly episodes on this page">
              All loaded episodes have cleared timestamps. Persisted <span className="font-mono">OPEN</span> status does not indicate an active fault.
            </NoticeBanner>
          </div>
        ) : null}
      </header>

      <Panel
        title={anomaliesRes.ok ? `Anomaly Episodes (${episodes.length})` : "Anomaly Episodes"}
        subtitle="An episode tracks one rule from detection to clearance. The audit timeline covers the whole incident."
        action={
          anomaliesRes.ok && anomaliesRes.data.next_cursor ? (
            <Link
              href={buildUrl({ episode: "", anomalies_cursor: anomaliesRes.data.next_cursor })}
              className="rounded border border-border bg-elevated px-2.5 py-1 text-xs text-sky-300 hover:border-sky-500/40"
            >
              Next episodes page →
            </Link>
          ) : undefined
        }
      >
        {!anomaliesRes.ok ? (
          <NoticeBanner kind="warn" title="Unable to load anomaly episodes">
            {anomaliesRes.message}
          </NoticeBanner>
        ) : episodes.length === 0 ? (
          <EmptyState title="No anomaly episodes recorded" description="No anomaly opening events were returned for this incident." />
        ) : (
          <div className="space-y-3">
            <details>
              <summary className="text-sm">Choose an episode · {selectedEpisode ? formatUtcShort(selectedEpisode.opened_at) : "View list"}</summary>
              <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-3">
              {episodes.map((ep) => {
                const isSelected = ep.opening_event_id === selectedEpisodeId;
                const isActive = !ep.cleared_at;
                return (
                  <Link
                    key={ep.opening_event_id}
                    aria-current={isSelected ? "true" : undefined}
                    href={buildUrl({ episode: ep.opening_event_id, anomalies_cursor: anomaliesCursor })}
                    className={`rounded border p-2.5 text-left transition-colors ${
                      isSelected
                        ? "border-sky-500/60 bg-sky-500/10"
                        : "border-border bg-elevated/30 hover:border-slate-600"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono text-xs font-semibold text-slate-100">{ep.rule_id}</span>
                      <StatusBadge
                        label={isActive ? "active" : "cleared"}
                        toneOverride={isActive ? "crimson" : "emerald"}
                        dot
                      />
                    </div>
                    <div className="mt-1 font-mono text-[10px] text-subtle" title={ep.opening_event_id}>
                      {shortenId(ep.opening_event_id, 14, 6)}
                    </div>
                    <div className="mt-1 font-mono text-[10px] text-muted">
                      {formatUtcShort(ep.opened_at)}
                    </div>
                  </Link>
                );
              })}
              </div>
            </details>

            {selectedEpisodeId ? (
              <div className="rounded border border-border bg-canvas/50 px-3 py-2 font-mono text-[11px] text-muted">
                Selected episode · <span className="text-sky-300" title={selectedEpisodeId}>{selectedEpisodeId.slice(0, 16)}…</span>
                {selectedEpisode ? (
                  <>
                    {" "}· <span className="text-slate-200">{selectedEpisode.rule_id}</span>
                    {" "}· Opened <span className="text-slate-200">{formatUtcShort(selectedEpisode.opened_at)}</span>
                    {" "}· <span className="text-slate-200">{selectedEpisode.cleared_at ? `Cleared ${formatUtcShort(selectedEpisode.cleared_at)}` : "ACTIVE"}</span>
                  </>
                ) : (
                  <span className="text-amber-300"> (deep-linked episode not in current anomalies page)</span>
                )}
              </div>
            ) : null}
          </div>
        )}
      </Panel>

      <nav className="flex flex-wrap items-center gap-1 border-b border-border" aria-label="Incident detail sections">
        {(
          [
            { id: "investigation", label: "Investigation & Evidence" },
            { id: "recovery", label: "Recovery & Reliability" },
            { id: "timeline", label: "Audit Timeline" },
          ] as Array<{ id: TabId; label: string }>
        ).map((t) => {
          const active = tab === t.id;
          return (
            <Link
              key={t.id}
              aria-current={active ? "page" : undefined}
              href={buildUrl({ tab: t.id, anomalies_cursor: anomaliesCursor })}
              className={`border-b-2 px-4 py-2 text-xs font-medium transition-colors ${
                active
                  ? "border-sky-400 text-slate-100"
                  : "border-transparent text-muted hover:text-slate-200"
              }`}
            >
              {t.label}
            </Link>
          );
        })}
      </nav>

      {tab === "timeline"
        ? timelineContent
        : !selectedEpisodeId
          ? (
            <EmptyState
              title="No episode selected"
              description="Select an anomaly opening event above to inspect its investigation, evidence, and reliability report."
            />
          )
          : tab === "investigation"
            ? investigationContent
            : recoveryContent}
    </div>
  );
}
