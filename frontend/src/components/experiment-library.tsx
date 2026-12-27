"use client";

import { useState } from "react";
import Link from "next/link";
import { Play } from "lucide-react";
import type { CuratedExperiment, EvidenceQuality, ScenarioId } from "@/lib/curated-experiments";
import { formatRawMs } from "@/lib/format";
import { StatusBadge } from "./ui";

const SCENARIO_OPTIONS: Array<{ id: "all" | ScenarioId; label: string }> = [
  { id: "all", label: "All scenarios" },
  { id: "latency_1000ms", label: "Latency · 1 s" },
  { id: "timeout_3000ms", label: "Timeout · 3 s" },
  { id: "disconnect", label: "Disconnect" },
  { id: "outage_stop", label: "Service outage" },
];

const QUALITY_OPTIONS: Array<{ id: "all" | EvidenceQuality; label: string }> = [
  { id: "all", label: "All evidence" },
  { id: "complete", label: "COMPLETE" },
  { id: "partial", label: "PARTIAL" },
  { id: "failed", label: "FAILED" },
];

export function ExperimentLibrary({ experiments }: { experiments: CuratedExperiment[] }) {
  const [scenario, setScenario] = useState<"all" | ScenarioId>("all");
  const [quality, setQuality] = useState<"all" | EvidenceQuality>("all");

  const filtered = experiments.filter(
    (e) => (scenario === "all" || e.scenario === scenario) && (quality === "all" || e.quality === quality),
  );

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-3 rounded-md border border-border bg-panel p-3">
        <select
          value={scenario}
          onChange={(e) => setScenario(e.target.value as "all" | ScenarioId)}
          aria-label="Filter by scenario"
          className="rounded border border-border bg-elevated px-2.5 py-1.5 font-mono text-xs text-slate-100"
        >
          {SCENARIO_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
        </select>
        <select
          value={quality}
          onChange={(e) => setQuality(e.target.value as "all" | EvidenceQuality)}
          aria-label="Filter by evidence quality"
          className="rounded border border-border bg-elevated px-2.5 py-1.5 font-mono text-xs text-slate-100"
        >
          {QUALITY_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
        </select>
        <span className="font-mono text-[11px] text-muted">
          Showing {filtered.length} of {experiments.length} archived records
        </span>
      </div>

      {!filtered.length && <div role="status" className="rounded-lg border border-border p-5">
        No experiments match these filters.
        <button className="ml-3 text-sky-300 underline" onClick={() => { setQuality("all"); setScenario("all"); }}>Clear filters</button>
      </div>}
      <ul className="divide-y divide-border xl:hidden">
        {filtered.map(exp => (
          <li key={exp.id}>
            <Link className="block py-4" href={`/experiments/${exp.id}`}>
              <div className="mb-2 flex flex-wrap items-center justify-between gap-1 text-sm text-muted">
                {exp.shortLabel} · {exp.dateUtc}<StatusBadge label={exp.quality === "failed" ? exp.runnerStatus : exp.quality + " evidence"} />
              </div>
              <span className="text-sky-300">{exp.title} →</span>
              <div className="mt-2 text-sm text-muted">{exp.scenario} · Detection {formatRawMs(exp.timings.ttdMs)}</div>
            </Link>
          </li>
        ))}
      </ul>
      <div className="hidden xl:block overflow-x-auto rounded-md border border-border bg-panel">
        <table className="w-full text-left text-xs">
          <thead className="border-b border-border bg-elevated/70 text-[10px] uppercase tracking-wider text-muted">
            <tr>
              <th className="px-3 py-2.5">Experiment</th>
              <th className="px-3 py-2.5">Scenario</th>
              <th className="px-3 py-2.5">Evidence</th>
              <th className="px-3 py-2.5">Detection</th>
              <th className="px-3 py-2.5">Removal → Clear</th>
              <th className="px-3 py-2.5">HTTP 2xx / 502 / 504</th>
              <th className="px-3 py-2.5">Replay</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {filtered.map((exp) => (
              <tr key={exp.id} className="hover:bg-elevated/30">
                <td className="px-3 py-2.5">
                  <Link href={`/experiments/${encodeURIComponent(exp.id)}`} className="font-medium text-sky-300 hover:underline">
                    {exp.shortLabel} — {exp.title}
                  </Link>
                  <div className="mt-0.5 font-mono text-[10px] text-subtle">{exp.dateUtc}</div>
                </td>
                <td className="px-3 py-2.5 font-mono text-[11px] text-slate-200">{exp.scenario}</td>
                <td className="px-3 py-2.5">
                  <StatusBadge
                    label={exp.quality === "failed" ? exp.runnerStatus : exp.quality}
                    toneOverride={exp.quality === "complete" ? "emerald" : exp.quality === "failed" ? "crimson" : "amber"}
                    dot
                  />
                </td>
                <td className="px-3 py-2.5 font-mono text-[11px] tabular-nums text-slate-200">
                  {formatRawMs(exp.timings.ttdMs)}
                </td>
                <td className="px-3 py-2.5 font-mono text-[11px] tabular-nums text-slate-200">
                  {formatRawMs(exp.timings.removalToClearanceMs)}
                </td>
                <td className="px-3 py-2.5 font-mono text-[11px] tabular-nums text-muted">
                  {exp.traffic.http2xx ?? "—"} / {exp.traffic.http502 ?? "—"} / {exp.traffic.http504 ?? "—"}
                </td>
                <td className="px-3 py-2.5">
                  <Link
                    href={`/experiments/${encodeURIComponent(exp.id)}`}
                    className="inline-flex items-center gap-1 rounded border border-sky-500/35 bg-sky-500/10 px-2 py-1 text-[11px] font-medium text-sky-200 hover:bg-sky-500/20"
                  >
                    <Play className="h-3 w-3" aria-hidden="true" />
                    Replay
                  </Link>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
