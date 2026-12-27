"use client";

import Link from "next/link";
import { useState } from "react";
import type { ScenarioSpec } from "@/lib/curated-experiments";
import { defaults, simulate, type Settings } from "@/lib/simulation";

export function FaultSandbox({ scenario }: { scenario: ScenarioSpec["id"] }) {
  const [settings, setSettings] = useState(() => defaults(scenario));
  const [step, setStep] = useState(1);
  const frames = simulate(scenario, settings);
  const last = frames.length - 1;
  const index = Math.min(step, last);
  const now = frames[index]!;
  const wasOpen = frames.slice(0, index).some(f => f.slow.active || f.failures.active);
  const active = now.slow.active || now.failures.active;
  const disconnected = scenario === "disconnect";

  function slider(key: keyof Settings, label: string, min: number, max: number, increment: number, unit: string) {
    return <label className="block">
      <span className="flex justify-between gap-2">{label}<b className="font-mono text-sky-200">{settings[key]}{unit}</b></span>
      <input className="w-full accent-sky-400" type="range" aria-label={label} min={min} max={max} step={increment}
        value={settings[key]} onChange={e => {
          const value = Number(e.target.value);
          const next = { ...settings, [key]: value };
          next.clear = Math.min(next.clear, next.open - 50);
          next.residual = Math.min(next.residual, next.deadline - 50, next.open, next.delay);
          setSettings(next);
          setStep(Math.min(index, next.duration + 11 + next.streak));
        }} />
    </label>;
  }

  return <section className="rounded-xl border border-sky-400/30 bg-panel p-4 text-sm sm:p-6">
    <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
      <h2 className="kicker text-sky-300">Browser simulation</h2>
      <button className="text-muted underline" onClick={() => { setSettings(defaults(scenario)); setStep(1); }} aria-label="Reset simulation">Reset</button>
    </div>
    <div className="grid gap-3 lg:gap-6 lg:grid-cols-[minmax(220px,1fr)_1.6fr]">
      <div className="space-y-3">
        {disconnected ? <p>Order cannot reach Payment. A failed connection returns immediately in this model.</p> : <>
          {slider("delay", "Response delay", 0, 4000, 50, " ms")}
          {slider("deadline", "Order timeout", 250, 4000, 250, " ms")}
        </>}
        {slider("duration", "Fault length", 1, 12, 1, " ticks")}
        <details>
          <summary>Detection thresholds</summary>
          <div className="space-y-3">
            {!disconnected && <>
              {slider("open", "Latency opens above", 100, 3000, 50, " ms")}
              {slider("clear", "Latency clears at or below", 0, settings.open - 50, 50, " ms")}
              {settings.delay > 0 && slider("residual", "Delay after removal", 0, Math.min(settings.deadline - 50, settings.open, settings.delay), 50, " ms")}
              <p className="text-muted">Try 400 ms after removal with the default limits. Jump to the end and see why the alert stays open.</p>
            </>}
            {slider("error", "Errors open above", 2, 90, 2, "%")}
            <p className="text-muted">Errors clear at or below {settings.error / 2}%. Different opening and clearing limits prevent rapid toggling. This is hysteresis.</p>
            {slider("streak", "Consecutive checks", 1, 5, 1, "")}
          </div>
        </details>
        <details>
          <summary>How the model works</summary>
          <p className="text-muted">Each tick adds 5 seconds of equal traffic to a 60-second window. This runs only in your browser. The model assumes zero baseline delay, instant disconnects and uniform requests. At the deadline, timeout wins. The nearest-rank p95 is the slowest of 12 equal buckets. Real Prometheus histograms interpolate. Changes recalculate the entire simulation.</p>
        </details>
      </div>
      <div>
        <div aria-live="polite" aria-atomic="true">
          <div className="kicker">{index * 5} s · {index === 0 ? "Baseline" : now.fault ? "Fault present" : "Fault removed"}</div>
          <h3 className="my-2 text-xl font-semibold">HTTP {now.code} · {now.code === 504 ? "Order timed out" : now.code === 502 ? "Connection failed" : "Order succeeded"}</h3>
          <p className="mb-4 text-muted">{now.code === 504 ? "Order stopped waiting. Payment may still finish." : now.code === 502 ? "Errors can climb even while latency stays low." : now.fault ? "The response arrived before the deadline. Slow requests can still succeed." : index > 0 ? "New calls succeed. Earlier calls stay in the rolling window until they age out." : "Move forward to introduce the simulated fault."}</p>
          {[{label: "Order p95", value: now.p95 + " ms", rule: now.slow},
            {label: "5xx errors", value: now.errors.toFixed(1) + "%", rule: now.failures}].map(({label, value, rule}) =>
            <div key={label} className="flex flex-wrap justify-between gap-2 border-t border-border py-3">
              <span>{label} <b className="ml-1 font-mono">{value}</b></span>
              <span className={rule.active ? "text-amber-200" : "text-muted"}>
                {rule.active ? "Open" : "Inactive"} · {rule.count}/{settings.streak} to {rule.active ? "clear" : "open"}
              </span>
            </div>)}
          <p className="text-sky-200">{active && now.slow.active && now.p95 <= settings.open && now.p95 > settings.clear
            ? "Still open. Latency is within the opening limit but above the clearing limit."
            : active ? "Anomaly active" : wasOpen ? "Anomaly cleared. Incident resolution still requires verification." : "No confirmed anomaly yet."}</p>
        </div>
        <div className="mt-5 flex h-12 items-end gap-1" aria-hidden>
          {frames.map(f => <span key={f.step} className={`flex-1 rounded-sm ${f.step === index ? "outline outline-2 outline-white" : ""} ${f.slow.active || f.failures.active ? "bg-amber-300" : "bg-slate-600"}`}
            style={{height: f.fault ? "90%" : "42%"}} />)}
        </div>
        <input type="range" aria-label="Simulation time" aria-valuetext={index * 5 + " seconds"} min={0} max={last} value={index} onChange={e => setStep(Number(e.target.value))} className="w-full accent-amber-300" />
        <p className="text-xs text-muted">Tall bars show the fault. Amber marks an open anomaly.</p>
        <div className="mt-4 flex flex-wrap items-center gap-4">
          <button className="primary" onClick={() => setStep(index === last ? 0 : index + 1)}>{index === last ? "Restart" : "Next 5 seconds"}</button>
          {index < last && <button className="text-sky-300" onClick={() => setStep(index <= settings.duration ? settings.duration + 1 : last)}>
            {index <= settings.duration ? "Jump to removal" : "Skip to end"}
          </button>}
        </div>
        {wasOpen && !active && <Link className="mt-3 block text-sky-300 underline" href="/investigate">How is recovery verified?</Link>}
      </div>
    </div>
  </section>;
}
