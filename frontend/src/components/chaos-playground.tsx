"use client";

import { FaultSandbox } from "./fault-sandbox";
import { useState } from "react";
import Link from "next/link";
import { AlertTriangle, CheckCircle2, ShieldAlert, Terminal } from "lucide-react";
import { CHAOS_SCENARIOS, type CuratedExperiment } from "@/lib/curated-experiments";
import { StatusBadge } from "./ui";

const LIFECYCLE = [
  { key: "preflight", label: "Preflight", desc: "Verify safety flags == false, clean proxy, 0 active anomalies." },
  { key: "baseline", label: "Baseline", desc: "Generate healthy baseline traffic (≥70s, ≥20 requests)." },
  { key: "inject", label: "Inject Fault", desc: "Apply single allowlisted scenario via Toxiproxy REST API." },
  { key: "detect", label: "Detect", desc: "Poll until ALL expected rules confirm open (or timeout)." },
  { key: "cleanup", label: "Cleanup", desc: "Inspect-first targeted DELETE or clean-only re-enable." },
  { key: "clearance", label: "Clearance", desc: "Verify rolling 60s window drains and episodes clear." },
];

export function ChaosPlayground({ experiments, showCommand = false }: { experiments: CuratedExperiment[]; showCommand?: boolean }) {
  const [selectedId, setSelectedId] = useState(CHAOS_SCENARIOS[0]!.id);
  const scenario = CHAOS_SCENARIOS.find((s) => s.id === selectedId) ?? CHAOS_SCENARIOS[0]!;
  const related = experiments.filter((e) => scenario.measuredExampleIds.includes(e.id));

  const faultEdgeColor =
    scenario.id === "disconnect" ? "#f43f5e" : scenario.id === "timeout_3000ms" ? "#f59e0b" : "#38bdf8";

  return (
    <div className="space-y-5">
      <div className="grid grid-cols-3 gap-2">
        {CHAOS_SCENARIOS.map((s) => {
          const active = s.id === selectedId;
          return (
            <button
              key={s.id} aria-pressed={active} aria-label={s.title + " " + s.id}
              type="button"
              onClick={() => setSelectedId(s.id)}
              className={`rounded-md border p-2 lg:p-3.5 text-center lg:text-left transition-colors ${
                active
                  ? "border-sky-500/60 bg-sky-500/10"
                  : "border-border bg-panel hover:border-slate-600"
              }`}
            >
              <div className="text-sm font-semibold lg:hidden">{s.id === "disconnect" ? "Disconnect" : s.id === "timeout_3000ms" ? "Timeout" : "Latency"}</div>
              <div className="hidden lg:flex flex-wrap items-center justify-between gap-2">
                <span className="font-mono text-xs font-semibold text-slate-100">{s.id}</span>
                <StatusBadge label={s.expectedRules.length === 2 ? "2 rules" : "1 rule"} toneOverride={s.id === "disconnect" ? "crimson" : s.id === "timeout_3000ms" ? "amber" : "cyan"} />
              </div>
              <div className="mt-1.5 hidden lg:block text-xs text-muted">{s.title}</div>
              <div className="mt-2 hidden lg:block font-mono text-[10px] text-subtle">HTTP: {s.expectedHttpCodes.join(" / ")}</div>
            </button>
          );
        })}
      </div>

      <FaultSandbox key={scenario.id} scenario={scenario.id} />

      <div className="rounded-md border border-border bg-panel p-4">
        <h2 className="kicker mb-4 text-violet-300">Original scenario · archived evidence</h2>
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="text-sm font-semibold text-slate-100">{scenario.title}</h2>
            <details className="text-sm text-muted"><summary>Proxy settings</summary><code>{scenario.toxicConfig}</code></details>
          </div>
          <span className="rounded border border-amber-500/30 bg-amber-500/10 px-2 py-1 font-mono text-[10px] uppercase tracking-wider text-amber-200">
            Fixed preset
          </span>
        </div>

        {/* Animated fault-path schematic */}
        <div className="mt-4 overflow-x-auto rounded border border-border bg-canvas/60 p-4">
          <div className="text-center text-sm lg:hidden">
            Order · 2 s timeout
            <div className="my-2 text-amber-200">↓ Toxiproxy · {scenario.id === "disconnect" ? "disconnected" : scenario.id === "timeout_3000ms" ? "+3 s" : "+1 s"}</div>
            {scenario.id === "disconnect" ? "× Payment unreachable" : "↓ Payment"}
          </div>
          <svg viewBox="0 0 680 110" className="hidden lg:block mx-auto h-28 w-full max-w-2xl" role="img" aria-label={`Fault path diagram for ${scenario.id}`}>
            <rect x="10" y="25" width="160" height="58" rx="6" fill="#10161f" stroke="#222c3c" />
            <text x="90" y="49" textAnchor="middle" fill="#e2e8f0" fontSize="12" fontFamily="ui-monospace">order-service</text>
            <text x="90" y="68" textAnchor="middle" fill="#7c8aa0" fontSize="10" fontFamily="ui-monospace">2000ms timeout</text>

            <line x1="170" y1="54" x2="255" y2="54" stroke={faultEdgeColor} strokeWidth="2.5" className="flow-dash-fault" />
            <text x="212" y="44" textAnchor="middle" fill={faultEdgeColor} fontSize="10" fontFamily="ui-monospace">
              {scenario.id === "disconnect" ? "502 fast-fail" : scenario.id === "timeout_3000ms" ? "3000ms > 2000ms" : "+1000ms"}
            </text>

            <rect x="260" y="20" width="160" height="68" rx="6" fill="#1f1810" stroke={faultEdgeColor} strokeDasharray="4 3" />
            <text x="340" y="47" textAnchor="middle" fill="#fde68a" fontSize="12" fontFamily="ui-monospace">toxiproxy</text>
            <text x="340" y="66" textAnchor="middle" fill={faultEdgeColor} fontSize="10" fontFamily="ui-monospace">
              {scenario.id === "disconnect" ? "enabled=false" : scenario.id === "timeout_3000ms" ? "latency=3000ms" : "latency=1000ms"}
            </text>

            <line
              x1="420"
              y1="54"
              x2="505"
              y2="54"
              stroke={scenario.id === "disconnect" ? "#475569" : faultEdgeColor}
              strokeWidth="2.5"
              strokeDasharray={scenario.id === "disconnect" ? "2 6" : undefined}
              className={scenario.id === "disconnect" ? undefined : "flow-dash-slow"}
            />
            <text x="462" y="44" textAnchor="middle" fill="#94a3b8" fontSize="10" fontFamily="ui-monospace">
              {scenario.id === "disconnect" ? "blocked" : "delayed"}
            </text>

            <rect x="510" y="25" width="160" height="58" rx="6" fill="#10161f" stroke="#222c3c" />
            <text x="590" y="49" textAnchor="middle" fill="#e2e8f0" fontSize="12" fontFamily="ui-monospace">payment-service</text>
            <text x="590" y="68" textAnchor="middle" fill="#7c8aa0" fontSize="10" fontFamily="ui-monospace">
              {scenario.id === "disconnect" ? "counter frozen" : "internal ~1ms"}
            </text>
          </svg>
        </div>

        <div className="mt-4 grid gap-4 lg:grid-cols-2">
          <div className="rounded border border-border bg-elevated/40 p-3.5">
            <div className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-sky-200">
              <AlertTriangle className="h-3.5 w-3.5 text-sky-400" aria-hidden="true" />
              Expected Behavior (Model / Contract)
            </div>
            <ul className="space-y-1.5 text-xs text-slate-300">
              {scenario.expectedEffects.map((eff, i) => (
                <li key={i} className="flex items-start gap-2">
                  <span className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-sky-400" />
                  <span>{eff}</span>
                </li>
              ))}
            </ul>
            <p className="mt-3 border-t border-border pt-2 text-[11px] text-muted">
              Cleanup safety: {scenario.restorationNote}
            </p>
          </div>

          <div className="rounded border border-border bg-elevated/40 p-3.5">
            <div className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-emerald-200">
              <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
              Measured Archived Outcomes ({related.length})
            </div>
            <div className="space-y-2">
              {related.map((exp) => (
                <Link
                  key={exp.id}
                  href={`/experiments/${encodeURIComponent(exp.id)}`}
                  className="block rounded border border-border bg-canvas/50 p-2.5 transition-colors hover:border-sky-500/40"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="font-mono text-xs font-semibold text-sky-300">{exp.shortLabel}</span>
                    <StatusBadge
                      label={exp.quality === "failed" ? exp.runnerStatus : exp.quality}
                      toneOverride={exp.quality === "complete" ? "emerald" : exp.quality === "failed" ? "crimson" : "amber"}
                    />
                  </div>
                  <p className="mt-1 text-[11px] leading-snug text-slate-300">{exp.outcomeSummary}</p>
                </Link>
              ))}
            </div>
          </div>
        </div>

        {showCommand && <details className="mt-4 rounded border border-border bg-canvas/60 p-3">
          <summary className="text-sm"><Terminal className="inline" size={16} /> Local runner command</summary>
          <p className="flex gap-2 text-sm text-amber-200"><ShieldAlert size={18} />This command applies a real fault. Use only in your isolated local lab with a fresh experiment ID.</p>
          <pre className="mt-3 whitespace-pre-wrap break-all font-mono text-sm text-sky-200">{scenario.runnerCommand}</pre>
        </details>}
      </div>

      <div className="rounded-md border border-border bg-panel p-4">
        <h2 className="mb-3 text-xs font-semibold text-slate-100">Experiment Runner Execution Lifecycle</h2>
        <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-6">
          {LIFECYCLE.map((st, idx) => (
            <div key={st.key} className="rounded border border-border bg-elevated/40 p-2.5">
              <div className="font-mono text-[10px] text-sky-400">STAGE {idx + 1}</div>
              <div className="mt-0.5 text-xs font-semibold text-slate-100">{st.label}</div>
              <p className="mt-1 text-[11px] leading-snug text-muted">{st.desc}</p>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
