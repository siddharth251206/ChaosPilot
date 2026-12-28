import { getOperatingMode } from "@/lib/mode";
import Link from "next/link";
import { ArrowLeft, AlertCircle } from "lucide-react";
import { getCuratedExperiment } from "@/lib/curated-experiments";
import { formatRawMs } from "@/lib/format";
import { TimelineReplay } from "@/components/timeline-replay";
import { NoticeBanner, Panel, StatusBadge } from "@/components/ui";

export const dynamic = "force-dynamic";

export default async function ExperimentReplayPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = await params;
  const exp = getCuratedExperiment(id);

  if (!exp) {
    return (
      <div className="space-y-4">
        <Link href="/experiments" className="inline-flex items-center gap-1.5 text-xs text-sky-300 hover:underline">
          <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
          Back to Experiment Library
        </Link>
        <NoticeBanner kind="warn" title="Experiment not found in curated archive">
          No archived experiment matched <span className="font-mono">{id}</span>.
        </NoticeBanner>
      </div>
    );
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Link href="/experiments" className="inline-flex items-center gap-1.5 text-xs text-sky-300 hover:underline">
          <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
          Back to Experiment Library
        </Link>
        <div className="flex flex-wrap items-center gap-2">
          <StatusBadge label={exp.scenario} />
          <StatusBadge
            label={exp.quality === "failed" ? exp.runnerStatus : exp.quality + " evidence"}
            toneOverride={exp.quality === "complete" ? "emerald" : exp.quality === "failed" ? "crimson" : "amber"}
            dot
          />
        </div>
      </div>

      <header>
        <div className="kicker mb-2 text-violet-300">Historical replay · {exp.shortLabel} · <time className="whitespace-nowrap">{exp.dateUtc}</time></div>
        <h1>{exp.id === "experiment-019" ? "From slow orders to verified recovery" : exp.title}</h1>
        {["experiment-019", "experiment-020", "experiment-021", "experiment-022"].includes(id) &&
          <Link className="my-2 inline-block text-sm text-sky-300 underline" href={`/compare?run=${id}`}>Compare this run →</Link>}
        <details className="text-sm text-muted">
          <summary>Fault and recorded outcome</summary>
          <p>{exp.faultSummary}</p>
          <p className="mt-2">{exp.outcomeSummary}</p>
        </details>
      </header>

      <TimelineReplay experiment={exp} />

      <div className="grid gap-4 lg:grid-cols-2">
        <Panel title="Measured Timings" subtitle="One run. Detection measures time from injection to confirmation.">
          <div className="grid grid-cols-2 gap-2.5 font-mono text-[11px] sm:grid-cols-3">
            <MetricBox label="Detection" value={formatRawMs(exp.timings.ttdMs)} />
            <MetricBox label="Breach Confirm" value={formatRawMs(exp.timings.breachConfirmMs)} />
            <MetricBox label="Fault Duration" value={exp.runnerStatus === "BASELINE_FAILED" ? "No injection" : formatRawMs(exp.timings.faultDurationMs)} />
            <MetricBox label="Removal → Clear" value={formatRawMs(exp.timings.removalToClearanceMs)} />
            <MetricBox label="Investigation" value={formatRawMs(exp.timings.investigationMs)} />
            <MetricBox label="Actuator Exec" value={formatRawMs(exp.timings.actuatorMs)} />
            <MetricBox label="Verification" value={formatRawMs(exp.timings.verificationMs)} />
          </div>
          {getOperatingMode() === "lab" && exp.incidentId ? (
            <div className="mt-3 pt-3 border-t border-border text-xs">
              <Link
                href={`/incidents/${encodeURIComponent(exp.incidentId)}${exp.openingEventId ? `?episode=${encodeURIComponent(exp.openingEventId)}&tab=investigation` : ""}`}
                className="text-sky-300 hover:underline"
              >
                Inspect live persisted incident ({exp.incidentId.slice(0, 14)}…) →
              </Link>
            </div>
          ) : null}
        </Panel>

        <Panel title="Limitations & Qualifications" subtitle={`Source: ${exp.evidencePath}`}>
          <ul className="space-y-1.5 text-xs text-slate-300">
            {exp.limitations.map((lim, i) => (
              <li key={i} className="flex items-start gap-2">
                <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-400" aria-hidden="true" />
                <span>{lim}</span>
              </li>
            ))}
          </ul>
          <div className="mt-3 border-t border-border pt-2 font-mono text-[10px] text-subtle">
            Traffic provenance: {exp.traffic.provenance} · total={exp.traffic.total ?? "Unavailable"}
          </div>
        </Panel>
      </div>
    </div>
  );
}

function MetricBox({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded border border-border bg-elevated/40 p-2.5">
      <div className="text-[10px] uppercase tracking-wider text-muted">{label}</div>
      <div className="mt-1 text-xs font-semibold tabular-nums text-slate-100">{value}</div>
    </div>
  );
}
