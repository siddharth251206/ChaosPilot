"use client";

import Link from "next/link";
import { useState } from "react";
import { BookOpen, CheckCircle2, ShieldAlert, Sliders } from "lucide-react";
import { StatusBadge } from "./ui";

const LESSONS = [
  { id: "deps", num: "01", title: "Dependency Failures" },
  { id: "histograms", num: "02", title: "Prometheus Histograms" },
  { id: "thresholds", num: "03", title: "p95 & 5xx Thresholds" },
  { id: "hysteresis", num: "04", title: "Rolling Windows & Hysteresis" },
  { id: "correlation", num: "05", title: "Incident Correlation" },
  { id: "ai-rca", num: "06", title: "Evidence-Grounded AI" },
  { id: "policy", num: "07", title: "Policy-Controlled Recovery" },
  { id: "verification", num: "08", title: "Post-Action Verification" },
  { id: "slis", num: "09", title: "TTD, TTR, MTTD & MTTR" },
] as const;

type LessonId = (typeof LESSONS)[number]["id"];

const practice: Record<LessonId, [string, string]> = {
  deps: ["/playground", "Simulate a dependency failure"],
  histograms: ["/monitor", "Read Exp 019 telemetry"],
  thresholds: ["/playground", "Change detection thresholds"],
  hysteresis: ["/playground", "Step through a rolling window"],
  correlation: ["/experiments/experiment-011", "Replay the timeout"],
  "ai-rca": ["/experiments/experiment-020", "Inspect automatic investigation"],
  policy: ["/investigate", "Follow operator approval"],
  verification: ["/experiments/experiment-019", "Replay verified recovery"],
  slis: ["/compare", "Compare single trials"],
};

export function AcademyLab({ initial }: { initial?: string }) {
  const [active, setActive] = useState<LessonId>(LESSONS.find(l => l.id === initial)?.id ?? "histograms");
  const next = LESSONS[LESSONS.findIndex(l => l.id === active) + 1];

  // Interactive Lab 2: Histogram resolution
  const [bucketMode, setBucketMode] = useState<"coarse" | "refined">("refined");
  const coarseBuckets = [0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10];
  const refinedBuckets = [0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10];
  const interpP95 = bucketMode === "coarse" ? 2.95 : 2.095;
  const trueMean = bucketMode === "coarse" ? 2.001118 : 1.990924;

  // Interactive Lab 4: Hysteresis simulator
  const [obsValue, setObsValue] = useState(0.6);
  const [streakMode, setStreakMode] = useState<"healthy" | "open">("healthy");
  const openThresh = 0.5;
  const recoverThresh = 0.3;
  const hysteresisVerdict =
    streakMode === "healthy"
      ? obsValue > openThresh
        ? `BREACH (+1 toward 3/3 OPEN)`
        : "HEALTHY (streak resets)"
      : obsValue <= recoverThresh
        ? `RECOVERY (+1 toward 3/3 CLEAR)`
        : obsValue <= openThresh
          ? "OPEN · between thresholds, recovery streak resets"
          : "STILL BREACHING (recovery streak reset to 0)";

  // Interactive Lab 7: Policy fail-closed simulator
  const [flagEnabled, setFlagEnabled] = useState(false);
  const [knownTarget, setKnownTarget] = useState(true);
  const [cooldownActive, setCooldownActive] = useState(false);
  const [approved, setApproved] = useState(true);
  const policyOutcome = !flagEnabled
    ? { decision: "DENY", reason: "recovery_disabled_by_default" }
    : !knownTarget
      ? { decision: "DENY", reason: "unknown_target_component" }
      : cooldownActive
        ? { decision: "DENY", reason: "service_cooldown_active" }
        : !approved
          ? { decision: "REQUIRE_APPROVAL", reason: "operator_approval_required" }
          : { decision: "ALLOW", reason: "all_deterministic_checks_passed" };

  // Interactive Lab 9: TTD / TTR calculator
  const [injectSec, setInjectSec] = useState(0);
  const [confirmSec, setConfirmSec] = useState(25);
  const [resolvedSec, setResolvedSec] = useState(155);

  return (
    <div className="grid gap-5 lg:grid-cols-[240px_1fr]">
      <select aria-label="Choose a lesson" className="w-full rounded-lg border border-border bg-panel p-3 lg:hidden"
        value={active} onChange={e => setActive(e.target.value as LessonId)}>
        {LESSONS.map(l => <option key={l.id} value={l.id}>{l.num} · {l.title}</option>)}
      </select>
      <div className="hidden lg:block rounded-md border border-border bg-panel p-2.5 h-fit">
        <div className="mb-2 flex items-center gap-1.5 px-2 pt-1 font-mono text-[10px] uppercase tracking-wider text-muted">
          <BookOpen className="h-3.5 w-3.5 text-sky-400" aria-hidden="true" />
          9 Interactive Modules
        </div>
        <div className="space-y-1">
          {LESSONS.map((l) => (
            <button
              key={l.id}
              aria-pressed={active === l.id}
              type="button"
              onClick={() => setActive(l.id)}
              className={`flex w-full items-center gap-2 rounded px-2.5 py-2 text-left text-xs transition-colors ${
                active === l.id
                  ? "border border-sky-500/40 bg-sky-500/10 text-slate-100"
                  : "border border-transparent text-muted hover:bg-elevated/50 hover:text-slate-200"
              }`}
            >
              <span className="font-mono text-[10px] text-sky-400">{l.num}</span>
              <span>{l.title}</span>
            </button>
          ))}
        </div>
      </div>

      <div className="rounded-md border border-border bg-panel p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2 text-sm text-sky-300">
          <Link href={practice[active][0]}>{practice[active][1]} →</Link>
          {next && <button onClick={() => setActive(next.id)}>Next lesson · {next.num} →</button>}
        </div>
        {active === "deps" ? (
          <>
            <LessonHeader num="01" title="Distributed Systems & Dependency Failures" refPath="workloads/order-service/" />
            <p className="text-xs leading-relaxed text-slate-300">
              In ChaosPilot, <strong>Order Service</strong> calls <strong>Payment Service</strong> over HTTP through Toxiproxy with a{" "}
              <span className="font-mono">2000 ms</span> timeout and zero retries. Three failure modes produce completely distinct telemetry signatures:
            </p>
            <div className="grid gap-3 md:grid-cols-3">
              <SignatureCard title="Slow (1000 ms)" code="HTTP 201" desc="Stays under 2000 ms timeout. High tail latency even when orders succeed. Throughput drops on closed-loop workers." refExp="Exp 007 / 010 / 022" />
              <SignatureCard title="Timeout (3000 ms)" code="HTTP 504" desc="Exceeds 2000 ms deadline. Both p95 AND 5xx breach. Payment may still finish approving — ambiguous outcome!" refExp="Exp 008 / 011 / 013" />
              <SignatureCard title="Disconnect" code="HTTP 502" desc="Proxy disabled. Fast-fail in ~3 ms (transport_error). Latency stays flat while 5xx spikes & Payment counter freezes." refExp="Exp 009 / 012" />
            </div>
          </>
        ) : null}

        {active === "histograms" ? (
          <>
            <LessonHeader num="02" title="Prometheus Metrics & Latency Histograms" refPath="workloads/order-service/internal/metrics/metrics.go" />
            <p className="text-xs leading-relaxed text-slate-300">
              The p95 is the time within which roughly 95% of requests finish. Prometheus estimates it from groups of requests called buckets.
              Compare ChaosPilot&apos;s real <strong>Exp 005</strong> (coarse) vs <strong>Exp 006</strong> (19 refined buckets around <span className="font-mono">2.0 s</span>):
            </p>
            <div className="flex gap-2">
              <button
                type="button"
                aria-pressed={bucketMode === "coarse"} onClick={() => setBucketMode("coarse")}
                className={`rounded border px-3 py-1.5 font-mono text-xs ${bucketMode === "coarse" ? "border-amber-500/50 bg-amber-500/15 text-amber-200" : "border-border bg-elevated text-muted"}`}
              >
                Exp 005 Coarse (11 buckets)
              </button>
              <button
                type="button"
                aria-pressed={bucketMode === "refined"} onClick={() => setBucketMode("refined")}
                className={`rounded border px-3 py-1.5 font-mono text-xs ${bucketMode === "refined" ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-200" : "border-border bg-elevated text-muted"}`}
              >
                Exp 006 Refined (19 buckets)
              </button>
            </div>
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="rounded border border-border bg-elevated/40 p-3">
                <div className="text-[10px] uppercase tracking-wider text-muted">Observed Mean</div>
                <div className="mt-1 font-mono text-xl font-semibold text-slate-100">{trueMean.toFixed(3)} s</div>
              </div>
              <div className="rounded border border-border bg-elevated/40 p-3">
                <div className="text-[10px] uppercase tracking-wider text-muted">Interpolated p95</div>
                <div className={`mt-1 font-mono text-xl font-semibold ${bucketMode === "coarse" ? "text-amber-300" : "text-emerald-300"}`}>
                  {interpP95.toFixed(3)} s
                </div>
              </div>
              <div className="rounded border border-border bg-elevated/40 p-3">
                <div className="text-[10px] uppercase tracking-wider text-muted">p95 − Mean Discrepancy</div>
                <div className="mt-1 font-mono text-xl font-semibold text-sky-300">
                  {(interpP95 - trueMean).toFixed(3)} s
                </div>
              </div>
            </div>
            <div className="rounded border border-border bg-canvas/60 p-3">
              <div className="mb-1.5 font-mono text-[10px] uppercase tracking-wider text-muted">Bucket Boundaries (seconds)</div>
              <div className="flex flex-wrap gap-1.5 font-mono text-[11px]">
                {(bucketMode === "coarse" ? coarseBuckets : refinedBuckets).map((b) => (
                  <span
                    key={b}
                    className={`rounded border px-2 py-0.5 ${b >= 1.9 && b <= 2.1 ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-200" : "border-border bg-elevated text-slate-300"}`}
                  >
                    {b}s
                  </span>
                ))}
                <span className="rounded border border-border bg-elevated px-2 py-0.5 text-subtle">+Inf</span>
              </div>
            </div>
            <p className="text-[11px] text-muted">
              Between these runs, the gap between estimated p95 and mean latency shrank by <strong>89.03%</strong> (0.949 s → 0.104 s). The mean is a reference point, not the true p95.
            </p>
          </>
        ) : null}

        {active === "thresholds" ? (
          <>
            <LessonHeader num="03" title="p95 & Error-Rate Thresholds" refPath="services/api/internal/detection/types.go" />
            <p className="text-xs leading-relaxed text-slate-300">
              ChaosPilot evaluates two pure deterministic rules per service on every 60 s window snapshot. Defaults are explicitly provisional experimental values:
            </p>
            <div role="region" aria-label="Detector rules" tabIndex={0} className="overflow-x-auto rounded border border-border">
              <table className="w-full text-left font-mono text-xs">
                <thead className="border-b border-border bg-elevated/70 text-[10px] uppercase text-muted">
                  <tr>
                    <th className="px-3 py-2">Rule ID</th>
                    <th className="px-3 py-2">Open Threshold</th>
                    <th className="px-3 py-2">Recovery Threshold</th>
                    <th className="px-3 py-2">Triggered By</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border text-[11px]">
                  <tr>
                    <td className="px-3 py-2 text-sky-300">http_p95_latency</td>
                    <td className="px-3 py-2 text-rose-300">&gt; 0.50 s</td>
                    <td className="px-3 py-2 text-emerald-300">&le; 0.30 s</td>
                    <td className="px-3 py-2 font-sans text-slate-300">latency_1000ms (~1.35 s), timeout_3000ms (~2.07 s)</td>
                  </tr>
                  <tr>
                    <td className="px-3 py-2 text-sky-300">http_error_ratio_5xx</td>
                    <td className="px-3 py-2 text-rose-300">&gt; 0.10 (10%)</td>
                    <td className="px-3 py-2 text-emerald-300">&le; 0.05 (5%)</td>
                    <td className="px-3 py-2 font-sans text-slate-300">timeout_3000ms (504), disconnect (502)</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </>
        ) : null}

        {active === "hysteresis" ? (
          <>
            <LessonHeader num="04" title="Rolling Windows & Hysteresis Simulator" refPath="services/api/internal/detection/stateful.go" />
            <p className="text-xs leading-relaxed text-slate-300">
              Single-sample spikes cause alert flapping. ChaosPilot requires <strong>3 consecutive breaches</strong> to open, <strong>3 consecutive recoveries</strong> at or below the lower threshold to clear, and resets pending streaks if evaluation gaps exceed <span className="font-mono">15 s</span>.
            </p>
            <div className="rounded border border-border bg-elevated/40 p-4 space-y-3">
              <div className="flex flex-wrap items-center gap-3">
                <Sliders className="h-4 w-4 text-sky-400" aria-hidden="true" />
                <span className="text-xs text-slate-200">Current State:</span>
                <button type="button" aria-pressed={streakMode === "healthy"} onClick={() => setStreakMode("healthy")} className={`rounded border px-2.5 py-1 font-mono text-[11px] ${streakMode === "healthy" ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-200" : "border-border text-muted"}`}>HEALTHY</button>
                <button type="button" aria-pressed={streakMode === "open"} onClick={() => setStreakMode("open")} className={`rounded border px-2.5 py-1 font-mono text-[11px] ${streakMode === "open" ? "border-rose-500/50 bg-rose-500/15 text-rose-200" : "border-border text-muted"}`}>OPEN</button>
              </div>
              <div>
                <div className="flex justify-between font-mono text-xs">
                  <span className="text-muted">Observed http_p95_latency</span>
                  <span className="text-sky-300">{obsValue.toFixed(2)} s</span>
                </div>
                <input aria-label="Observed latency in seconds" type="range" min={0} max={2.2} step={0.05} value={obsValue} onChange={(e) => setObsValue(Number(e.target.value))} className="mt-1 w-full accent-sky-400" />
                <div className="flex justify-between font-mono text-[10px] text-subtle">
                  <span>0.0 s</span><span>0.3 s recover</span><span>0.5 s open</span><span>2.2 s</span>
                </div>
              </div>
              <div className="rounded border border-border bg-canvas/60 px-3 py-2 font-mono text-xs text-amber-200">
                Detector outcome: {hysteresisVerdict}
              </div>
            </div>
          </>
        ) : null}

        {active === "correlation" ? (
          <>
            <LessonHeader num="05" title="Incident Correlation & Deduplication" refPath="services/api/migrations/" />
            <p className="text-xs leading-relaxed text-slate-300">
              In <strong>Exp 013</strong>, latency opened first and 5xx opened <span className="font-mono">10.0 s</span> later. Instead of paging twice, PostgreSQL enforces <strong>at most one unresolved incident per service</strong> (partial unique index) and deterministic SHA-256 event IDs so replaying identical events on restart (<strong>Exp 014</strong>) is strictly idempotent.
            </p>
            <div className="rounded border border-border bg-canvas/60 p-3 font-mono text-[11px] text-slate-300 space-y-1">
              <div><span className="text-emerald-400">19:12:18.365Z</span> anomaly_opened (http_p95_latency) → CREATED <span className="text-sky-300">inc-ceecf6d7...</span> (v1)</div>
              <div><span className="text-emerald-400">19:12:28.366Z</span> anomaly_opened (http_error_ratio_5xx) → ATTACHED <span className="text-sky-300">inc-ceecf6d7...</span> (v2)</div>
              <div><span className="text-sky-400">Restart (Exp 014)</span> active_episodes_restored=1 → ZERO duplicate opening IDs</div>
            </div>
          </>
        ) : null}

        {active === "ai-rca" ? (
          <>
            <LessonHeader num="06" title="Evidence-Grounded AI Investigation" refPath="agents/investigator/" />
            <p className="text-xs leading-relaxed text-slate-300">
              ChaosPilot freezes a bounded, anti-hindsight evidence snapshot with a SHA-256 digest before calling Gemini. Outputs are treated as <strong>untrusted input</strong> and validated against Draft 2020-12 JSON Schema, exact citation IDs, and digest matching.
            </p>
            <ul className="space-y-2 text-xs text-slate-300">
              <li className="flex items-start gap-2"><CheckCircle2 className="mt-0.5 h-3.5 w-3.5 text-emerald-400" /><span><strong>Exp 015 (Fail-closed):</strong> Gemini HTTP 503 settled as <span className="font-mono">UNCERTAIN</span>, 0 blind retries, budget retained.</span></li>
              <li className="flex items-start gap-2"><CheckCircle2 className="mt-0.5 h-3.5 w-3.5 text-emerald-400" /><span><strong>Exp 020 (Auto-dispatch):</strong> <span className="font-mono">5.96 s</span>, 23,391 tokens, 0 execution-phase evidence fetches. Note: LLM score <span className="font-mono">0.85</span> is <em>uncalibrated</em>, and semantic review caught partial conflation of dependency vs. Payment internal p95.</span></li>
            </ul>
          </>
        ) : null}

        {active === "policy" ? (
          <>
            <LessonHeader num="07" title="Policy-Controlled Recovery (Fail-Closed Simulator)" refPath="services/api/internal/policy/" />
            <p className="text-xs leading-relaxed text-slate-300">
              AI agents hold zero actuator credentials. Every proposal passes deterministic Go checks where ambiguity or missing evidence always fails closed:
            </p>
            <div className="rounded border border-border bg-elevated/40 p-4 space-y-2.5 text-xs">
              <label className="flex items-center gap-2"><input type="checkbox" checked={flagEnabled} onChange={(e) => setFlagEnabled(e.target.checked)} /> <span className="font-mono">CHAOSPILOT_RECOVERY_ENABLED=true</span></label>
              <label className="flex items-center gap-2"><input type="checkbox" checked={knownTarget} onChange={(e) => setKnownTarget(e.target.checked)} /> Target is allowlisted (<span className="font-mono">payment-service</span>)</label>
              <label className="flex items-center gap-2"><input type="checkbox" checked={cooldownActive} onChange={(e) => setCooldownActive(e.target.checked)} /> Service cooldown currently active</label>
              <label className="flex items-center gap-2"><input type="checkbox" checked={approved} onChange={(e) => setApproved(e.target.checked)} /> Explicit operator approval present</label>
              <div className="mt-3 flex items-center justify-between rounded border border-border bg-canvas/60 px-3 py-2.5">
                <span className="font-mono text-xs text-muted">Deterministic Decision</span>
                <div className="flex items-center gap-2">
                  <StatusBadge label={policyOutcome.decision} toneOverride={policyOutcome.decision === "ALLOW" ? "emerald" : policyOutcome.decision === "REQUIRE_APPROVAL" ? "amber" : "crimson"} />
                  <span className="font-mono text-[11px] text-subtle">{policyOutcome.reason}</span>
                </div>
              </div>
            </div>
          </>
        ) : null}

        {active === "verification" ? (
          <>
            <LessonHeader num="08" title="Post-Action Recovery Verification" refPath="services/api/internal/recovery/" />
            <p className="text-xs leading-relaxed text-slate-300">
              Actuator completion (<span className="font-mono">19.847 ms</span> in Exp 019) does <strong>not</strong> resolve an incident. Because Prometheus evaluates a 60 s rolling window, stale pre-action samples must be ignored before counting healthy observations:
            </p>
            <div className="flex flex-wrap gap-1.5 font-mono text-[10px]">
              {Array.from({ length: 12 }).map((_, i) => (
                <span key={`p-${i}`} className="rounded border border-slate-600 bg-elevated px-2 py-1 text-subtle">PRE #{i + 1}</span>
              ))}
              {Array.from({ length: 3 }).map((_, i) => (
                <span key={`h-${i}`} className="rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-1 text-emerald-200">HEALTHY #{i + 1}</span>
              ))}
            </div>
            <p className="text-[11px] text-muted">
              Actual <strong>Exp 019</strong> sequence: <strong>12 PRE_WINDOW_IGNORED</strong> followed by <strong>3 QUALIFYING_HEALTHY</strong> over <span className="font-mono">70.275 s</span> → <span className="font-mono">VERIFIED_RECOVERED</span>.
            </p>
          </>
        ) : null}

        {active === "slis" ? (
          <>
            <LessonHeader num="09" title="TTD, TTR, MTTD & MTTR" refPath="services/api/internal/reliability/" />
            <p className="text-xs leading-relaxed text-slate-300">
              ChaosPilot refuses to conflate single-trial timings with statistical averages, or breach-confirmation duration with external fault TTD:
            </p>
            <div className="rounded border border-border bg-elevated/40 p-4 space-y-3 text-xs">
              <div className="grid gap-3 sm:grid-cols-3">
                <label className="block"><span className="text-muted">Inject (s)</span><input type="number" value={injectSec} onChange={(e) => setInjectSec(Number(e.target.value))} className="mt-1 w-full rounded border border-border bg-canvas px-2 py-1 font-mono" /></label>
                <label className="block"><span className="text-muted">Confirmed (s)</span><input type="number" value={confirmSec} onChange={(e) => setConfirmSec(Number(e.target.value))} className="mt-1 w-full rounded border border-border bg-canvas px-2 py-1 font-mono" /></label>
                <label className="block"><span className="text-muted">Resolved (s)</span><input type="number" value={resolvedSec} onChange={(e) => setResolvedSec(Number(e.target.value))} className="mt-1 w-full rounded border border-border bg-canvas px-2 py-1 font-mono" /></label>
              </div>
              {injectSec < 0 || confirmSec < injectSec || resolvedSec < confirmSec ?
                <p role="alert">Use nonnegative times in order of injection, confirmation and resolution.</p> :
              <div className="grid gap-3 sm:grid-cols-2 font-mono">
                <div className="rounded border border-border bg-canvas/60 p-2.5">Single-trial TTD: <strong className="text-sky-300">{(confirmSec - injectSec).toFixed(1)} s</strong></div>
                <div className="rounded border border-border bg-canvas/60 p-2.5">Single-trial TTR: <strong className="text-emerald-300">{(resolvedSec - injectSec).toFixed(1)} s</strong></div>
              </div>}
              <p className="flex items-start gap-1.5 text-[11px] text-amber-200/90">
                <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <span><strong>n=1 ≠ MTTD/MTTR.</strong> This exercise uses rounded Exp 019 defaults. Edits are hypothetical. Multiple independent runs are required before claiming mean reliability metrics.</span>
              </p>
            </div>
          </>
        ) : null}
      </div>
    </div>
  );
}

function LessonHeader({ num, title, refPath }: { num: string; title: string; refPath: string }) {
  return (
    <div className="border-b border-border pb-3">
      <div className="font-mono text-[10px] uppercase tracking-wider text-sky-400">Module {num}</div>
      <h2 className="mt-0.5 text-lg font-semibold text-slate-100">{title}</h2>
      <details className="text-sm text-muted"><summary>Source code</summary><code>{refPath}</code></details>
    </div>
  );
}

function SignatureCard({ title, code, desc, refExp }: { title: string; code: string; desc: string; refExp: string }) {
  return (
    <div className="rounded border border-border bg-elevated/40 p-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-semibold text-slate-100">{title}</span>
        <StatusBadge label={code} />
      </div>
      <p className="mt-1.5 text-[11px] leading-relaxed text-muted">{desc}</p>
      <div className="mt-2 font-mono text-[10px] text-sky-300">{refExp}</div>
    </div>
  );
}
