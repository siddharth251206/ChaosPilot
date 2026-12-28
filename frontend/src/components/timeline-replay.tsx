"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { Pause, Play, RotateCcw, SkipBack, SkipForward } from "lucide-react";
import {
  CartesianGrid,
  Line,
  LineChart,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type { CuratedExperiment } from "@/lib/curated-experiments";
import { formatUtcShort } from "@/lib/format";
import { StatusBadge } from "./ui";

const PHASE_COLORS: Record<string, "emerald" | "amber" | "crimson" | "cyan" | "violet" | "slate"> = {
  baseline: "slate",
  inject: "amber",
  detect: "crimson",
  investigate: "violet",
  recover: "cyan",
  cleanup: "amber",
  clearance: "emerald",
  failed: "crimson",
};

const recoveryGuide: Record<string, string> = {
  inject: "Compare Order with Payment. The proxy delayed the response while Payment itself stayed fast. Successful requests can still be slow.",
  detect: "The detector waits for repeated breaches before opening an anomaly. This filters out brief spikes.",
  investigate: "AI investigated the likely cause in 3.64 seconds. The model could propose a fix, but only the control plane could authorize it.",
  recover: "An operator approved removal of the delay. The incident still needed verification. Would one fast request be enough?",
  clearance: "The verifier ignored 12 early observations and required three healthy ones. Only then did this incident resolve, 155.3 seconds after injection.",
};

// evidence/experiment-019/summary.json → recovered_service_logs
const orderWindows = [
  ["Before fault", 224, 1.11],
  ["During fault", 55, 997.55],
  ["After action to resolution", 129, 1.09],
] as const;

function OrderWindows() {
  return (
    <figure className="mt-5 border-t border-border pt-4 text-sm">
      <figcaption className="mb-3 font-medium">Average order latency · recovered logs</figcaption>
      {orderWindows.map(([label, count, ms]) => (
        <div key={label} className="mb-3">
          <div className="flex flex-wrap justify-between gap-1">
            <span className="text-muted">{label} ({count} orders)</span>
            <strong className="font-mono">{ms} ms</strong>
          </div>
          <div className="mt-1 h-2 rounded bg-elevated" aria-hidden>
            <div className="h-full rounded bg-sky-300" style={{ width: `${ms / 10}%` }} />
          </div>
        </div>
      ))}
      <p className="text-muted">Payment processing took at most 2 ms across all 685 requests.</p>
    </figure>
  );
}

export function TimelineReplay({ experiment }: { experiment: CuratedExperiment }) {
  const [idx, setIdx] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [speedMs, setSpeedMs] = useState(1400);

  const guided = experiment.id === "experiment-019";
  const stages = experiment.replay;
  const current = stages[idx] ?? stages[0]!;

  useEffect(() => {
    if (!playing) return;
    if (idx >= stages.length - 1) {
      setPlaying(false);
      return;
    }
    const timer = window.setTimeout(() => setIdx((n) => Math.min(n + 1, stages.length - 1)), speedMs);
    return () => window.clearTimeout(timer);
  }, [playing, idx, stages.length, speedMs]);

  const hasSamples = stages.some(st => Object.values(st.metrics).some(value => value !== null));
  const hasErrors = stages.some(st => st.metrics.errorRatePct !== null);
  const chartData = stages.map((st, i) => ({
    name: `Step ${i + 1}`,
    label: st.label,
    orderP95Ms: st.metrics.orderP95Ms,
    paymentP95Ms: st.metrics.paymentP95Ms,
    errorRatePct: st.metrics.errorRatePct,
    active: i <= idx,
  }));

  return (
    <div className="space-y-4">
      {/* Controls */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-panel p-3">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => { setPlaying(false); setIdx(0); }}
            className="rounded border border-border bg-elevated p-1.5 text-slate-200 hover:border-sky-500/40"
            aria-label="Reset replay"
          >
            <RotateCcw className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={() => { setPlaying(false); setIdx((n) => Math.max(0, n - 1)); }}
            disabled={idx === 0}
            className="rounded border border-border bg-elevated p-1.5 text-slate-200 hover:border-sky-500/40 disabled:opacity-40"
            aria-label="Previous stage"
          >
            <SkipBack className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={() => {
              if (idx >= stages.length - 1) setIdx(0);
              setPlaying((p) => !p);
            }}
            className="inline-flex items-center gap-1.5 rounded border border-sky-500/40 bg-sky-500/15 px-3 py-1.5 text-xs font-medium text-sky-200 hover:bg-sky-500/25"
          >
            {playing ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
            {playing ? "Pause" : idx >= stages.length - 1 ? "Replay" : "Play"}
          </button>
          <button
            type="button"
            onClick={() => { setPlaying(false); setIdx((n) => Math.min(stages.length - 1, n + 1)); }}
            disabled={idx >= stages.length - 1}
            className="rounded border border-border bg-elevated p-1.5 text-slate-200 hover:border-sky-500/40 disabled:opacity-40"
            aria-label="Next stage"
          >
            <SkipForward className="h-3.5 w-3.5" />
          </button>
        </div>

        <div className="order-last flex w-full items-center gap-3 lg:order-none lg:w-auto lg:flex-1">
          <input
            type="range"
            min={0}
            max={stages.length - 1}
            value={idx}
            onChange={(e) => { setPlaying(false); setIdx(Number(e.target.value)); }}
            aria-label="Timeline scrubber"
            className="w-full accent-sky-400"
          />
          <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted">
            {idx + 1}/{stages.length}
          </span>
        </div>

        <select
          value={speedMs}
          onChange={(e) => setSpeedMs(Number(e.target.value))}
          aria-label="Replay speed"
          className="rounded border border-border bg-elevated px-2 py-1 font-mono text-[11px] text-slate-200"
        >
          <option value={2200}>2.2 s / step</option>
          <option value={1400}>1.4 s / step</option>
          <option value={700}>0.7 s / step</option>
        </select>
      </div>

      {/* Current Stage Spotlight */}
      <div className="grid gap-4 xl:grid-cols-3">
        <div className="xl:col-span-2 rounded-md border border-border bg-panel p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <StatusBadge label={current.phase} toneOverride={PHASE_COLORS[current.phase] ?? "slate"} dot />
              <h3 className="text-sm font-semibold text-slate-100">{current.label}</h3>
            </div>
            <span className="font-mono text-[11px] text-muted">
              +{current.offsetSec.toFixed(1)}s · {formatUtcShort(current.timestamp)}
            </span>
          </div>
          <div aria-live={playing ? "off" : "polite"} aria-atomic="true" className="mt-4">
            <div className="kicker text-amber-300">Step {idx + 1} of {stages.length}<span className="sr-only"> {current.label}</span></div>
            {guided && <p className="mt-2 max-w-prose text-lg leading-relaxed">{recoveryGuide[current.phase]}</p>}
            {!guided && current.phase === "clearance" && (
              <p className="mt-2 text-sm">An anomaly can clear while an incident remains open. Resolution requires separate evidence.</p>
            )}
          </div>
          <p className="mt-2.5 text-xs leading-relaxed text-slate-200">{current.summary}</p>

          {guided ? <OrderWindows /> : !hasSamples ?
            <p className="mt-4 text-sm text-muted">No stage telemetry was archived. The baseline ended before fault injection.</p> : <>
          <p className="mt-4 text-sm text-muted">Last archived sample at or before this step (within 5 s). Window summaries may differ.</p>
          <div className="mt-4 grid grid-cols-2 gap-2.5 xl:grid-cols-4">
            <div className="rounded border border-border bg-elevated/40 p-2.5">
              <div className="text-[10px] uppercase tracking-wider text-muted">Order p95</div>
              <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-sky-300">
                {current.metrics.orderP95Ms !== null ? `${current.metrics.orderP95Ms.toFixed(1)} ms` : "Unavailable"}
              </div>
            </div>
            <div className="rounded border border-border bg-elevated/40 p-2.5">
              <div className="text-[10px] uppercase tracking-wider text-muted">Payment p95</div>
              <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-emerald-300">
                {current.metrics.paymentP95Ms !== null ? `${current.metrics.paymentP95Ms.toFixed(2)} ms` : "Unavailable"}
              </div>
            </div>
            <div className="rounded border border-border bg-elevated/40 p-2.5">
              <div className="text-[10px] uppercase tracking-wider text-muted">5xx Ratio</div>
              <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-rose-300">
                {current.metrics.errorRatePct !== null ? `${current.metrics.errorRatePct.toFixed(1)}%` : "Unavailable"}
              </div>
            </div>
            <div className="rounded border border-border bg-elevated/40 p-2.5">
              <div className="text-[10px] uppercase tracking-wider text-muted">Throughput</div>
              <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-violet-300">
                {current.metrics.rps !== null ? `${current.metrics.rps.toFixed(2)} req/s` : "Unavailable"}
              </div>
            </div>
          </div>
          </>}
          <div className="mt-5 flex flex-wrap items-center gap-4">
            {idx < stages.length - 1 ? (
              <button className="primary" type="button" onClick={() => { setPlaying(false); setIdx(idx + 1); }}>Next step →</button>
            ) : guided ? (
              <Link className="primary" href="/experiments/experiment-022">Compare with anomaly clearance →</Link>
            ) : <Link className="primary" href="/experiments">Explore more replays →</Link>}
            <Link href="/academy" className="text-sm text-sky-300 hover:underline">Try the Academy</Link>
          </div>
          {!guided && <details className="mt-3 text-sm text-muted">
            <summary>What do p95 and 5xx mean?</summary>
            About 95% of requests finished within the p95 time. The 5xx ratio is the share of responses with server errors.
          </details>}
        </div>

        <div className="rounded-md border border-border bg-panel p-4">
          <h3 className="mb-2 text-xs font-semibold text-slate-200">Stage Sequence</h3>
          {guided && <p className="mb-3 text-sm text-muted">Offsets start when injection finished. Total resolution time starts when injection began.</p>}
          <ol className="space-y-1.5">
            {stages.map((st, i) => (
              <li key={st.label}>
                <button
                  type="button"
                  aria-current={i === idx ? "step" : undefined}
                  onClick={() => { setPlaying(false); setIdx(i); }}
                  className={`flex w-full items-center justify-between gap-2 rounded border px-2.5 py-1.5 text-left text-[11px] transition-colors ${
                    i === idx
                      ? "border-sky-500/60 bg-sky-500/10 text-slate-100"
                      : "border-transparent bg-elevated/25 text-muted hover:text-slate-200"
                  }`}
                >
                  <span className="min-w-0">{i + 1}. {st.label}</span>
                  <span className="shrink-0 font-mono text-[10px] text-subtle">+{st.offsetSec.toFixed(1)}s</span>
                </button>
              </li>
            ))}
          </ol>
        </div>
      </div>

      {!guided && hasSamples && (
      <div className="rounded-md border border-border bg-panel p-4">
        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-slate-200">Order p95 (ms){hasErrors ? " · 5xx (%, right)" : " · 5xx unavailable"} by stage</h3>
          <span className="font-mono text-[10px] text-subtle">Active marker: {current.label}</span>
        </div>
        <div className="h-56 w-full">
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={chartData} margin={{ top: 6, right: 12, left: -8, bottom: 0 }}>
              <CartesianGrid stroke="#1e293b" strokeDasharray="3 3" />
              <XAxis dataKey="name" tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              <YAxis tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              {hasErrors && <YAxis yAxisId="errors" orientation="right" width={36} domain={[0, 100]} tick={{ fontSize: 11, fill: "#fda4af" }} />}
              <Tooltip contentStyle={{ backgroundColor: "#10161f", borderColor: "#222c3c", fontSize: "11px" }} />
              <ReferenceLine x={chartData[idx]?.name} stroke="#38bdf8" strokeDasharray="3 3" />
              <Line isAnimationActive={false} type="linear" dataKey="orderP95Ms" name="Order p95 (ms)" stroke="#38bdf8" strokeWidth={2} connectNulls={false} />
              {hasErrors && <Line isAnimationActive={false} type="linear" yAxisId="errors" dataKey="errorRatePct" name="5xx (%)" stroke="#f43f5e" strokeWidth={2} connectNulls={false} />}
            </LineChart>
          </ResponsiveContainer>
        </div>
      </div>
      )}
    </div>
  );
}
