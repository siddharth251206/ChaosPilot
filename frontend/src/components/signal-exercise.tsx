"use client";

import { useState } from "react";

// experiment-019/summary.json · prometheus_peaks_17_56_to_18_00_30
const signals = [
  ["Order · full request", 1475],
  ["Order → Payment · dependency call", 1475],
  ["Payment · internal processing", 0.978],
] as const;

export function SignalExercise() {
  const [answer, setAnswer] = useState<number>();
  return <section className="rounded-xl border border-border bg-panel p-5 sm:p-7">
    <h2 className="text-lg font-semibold">Peak p95 · 17:56–18:00:30 UTC</h2>
    <p className="mt-1 text-sm text-muted">About 95% of requests finished within the p95 time in each measurement window. These peaks may occur at different times.</p>
    {signals.map(([name, ms]) => <div className="mt-6" key={name}>
      <div className="mb-2 flex flex-wrap justify-between gap-2 text-sm">{name}<b className="font-mono">{ms} ms</b></div>
      <div className="h-3 rounded bg-elevated" aria-hidden><div className="h-full rounded bg-sky-300" style={{width: ms / 15 + "%"}} /></div>
    </div>)}
    <fieldset className="mt-7">
      <legend className="font-semibold">Where would you look first?</legend>
      <div className="mt-3 flex flex-wrap gap-3">
        {["Payment processing", "The dependency path"].map((option, i) =>
          <button key={option} aria-pressed={answer === i} className="choice" onClick={() => setAnswer(i)}>{option}</button>)}
      </div>
      <p className="mt-4 text-sky-200" role="status">{answer === 0 ? "Look again at Payment’s internal latency. It peaked below 1 ms, even while Order waited." :
        answer === 1 ? "Yes. The dependency call includes network and proxy delays. These peaks narrow the search, but you still need evidence to identify the cause." : ""}</p>
    </fieldset>
    <details className="text-sm text-muted"><summary>Source and units</summary>Prometheus histogram estimates in evidence/experiment-019/summary.json, converted from seconds to milliseconds. The bars share a 1,500 ms scale.</details>
  </section>;
}
