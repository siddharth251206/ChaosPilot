"use client";

import Link from "next/link";
import { useState } from "react";
import { getCuratedExperiment, type CuratedExperiment } from "@/lib/curated-experiments";

const runs = [
  ["experiment-019", "Approved recovery", "Operator approved removal. The verifier confirmed recovery."],
  ["experiment-020", "Automatic investigation", "Investigation completed. No recovery action was executed."],
  ["experiment-021", "Runner · partial", "The anomaly cleared. The traffic footer was missing."],
  ["experiment-022", "Runner · complete", "The anomaly cleared after runner cleanup."],
].map(([id, title, note]) => ({ ...getCuratedExperiment(id!)!, title, note }));

const measures: [keyof CuratedExperiment["timings"], string][] = [
  ["ttdMs", "Injection end → detection"],
  ["investigationMs", "AI investigation"],
  ["actuatorMs", "Actuator execution"],
  ["removalToClearanceMs", "Removal → anomaly clearance"],
  ["verificationMs", "Post-action verification"],
];

export function RunComparison({ initial }: { initial?: string }) {
  const first = runs.findIndex(r => r.id === initial);
  const [pair, setPair] = useState(first < 0 ? [2, 3] : [first, first === 3 ? 0 : 3]);
  const selected = pair.map(i => runs[i]!);
  return <section className="rounded-xl border border-border bg-panel p-4 sm:p-6">
    <div className="grid grid-cols-2 gap-4">
      {selected.map((run, i) => <div key={i}>
        <label className="block text-sm text-muted">Run {i ? "B" : "A"}
          <select className="my-2 block w-full rounded-lg border border-border bg-elevated p-2 text-slate-100" value={pair[i]}
            onChange={e => setPair(pair.map((n, j) => i === j ? Number(e.target.value) : n))}>
            {runs.map((r, k) => <option key={r.id} value={k} disabled={k === pair[1 - i]}>{r.shortLabel}</option>)}
          </select>
        </label>
        <h2 className="font-semibold">{run.title}</h2>
        <p className="mt-1 text-sm text-muted">{run.note}</p>
        <Link className="my-3 inline-block text-sm text-sky-300" href={`/experiments/${run.id}`}>Replay {run.shortLabel} →</Link>
      </div>)}
    </div>
    <div aria-live="polite">
      {measures.map(([key, label]) => {
        const values = selected.map(run => run.timings[key]);
        const max = Math.max(...values.map(v => v ?? 0));
        if (values.every(v => v === null)) return null;
        return <section key={key} className="border-t border-border py-4">
          <h3 className="mb-2 text-sm text-muted">{label}</h3>
          <div className="grid grid-cols-2 gap-4">
            {values.map((value, i) => <div key={i} className="font-mono">
              <span className="sr-only">{selected[i]!.shortLabel} </span>
              {value === null ? <span className="text-sm text-muted">Unavailable</span> :
                <>{value < 1000 ? value + " ms" : (value / 1000).toFixed(3) + " s"}
                  <div aria-hidden className="mt-2 h-2 rounded bg-elevated">
                    <div className={`h-full rounded ${i ? "bg-amber-300" : "bg-sky-300"}`} style={{width: max ? `${value / max * 100}%` : 0}} />
                  </div>
                </>}
            </div>)}
          </div>
        </section>;
      })}
    </div>
    <p className="text-sm text-muted">Each row has its own scale. Anomaly clearance alone does not prove incident resolution.</p>
    <details className="mt-2 text-sm text-muted"><summary>Evidence and limitations</summary>
      <p>These four runs share a delay preset and a detection clock. Operator waits and runner cleanup differ. Unavailable means absent or inapplicable.</p>
      {selected.map(run => <div key={run.id} className="mt-4">
        <code>{run.evidencePath} · {run.quality}</code>
        <ul className="list-disc pl-5">{run.limitations.map(item => <li key={item}>{item}</li>)}</ul>
      </div>)}
    </details>
  </section>;
}
