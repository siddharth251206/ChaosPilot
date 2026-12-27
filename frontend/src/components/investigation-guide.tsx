"use client";

import { useState } from "react";
import Link from "next/link";

const stages = [
  ["Detection", "Did a slow request become a pattern?", "54 of 55 orders during the delay took at least a second. Detection took 24.8 seconds from the end of injection.", "The detector checks repeated threshold breaches. A successful HTTP status can still hide a latency problem."],
  ["Evidence", "Where did the time go?", "Order waited on its dependency. Payment itself took at most 2 ms to process a request across the recovered logs.", "The investigator receives a bounded snapshot. The system checks its digest, the response schema and citation IDs. These checks cannot prove a diagnosis is correct."],
  ["AI investigation", "Can the model authorize a repair?", "No. The investigation took 3.64 seconds. Its output is a hypothesis that the control plane must evaluate.", "A model score is not a calibrated probability. In Exp 020 the model partly confused dependency latency with Payment processing time."],
  ["Policy", "Is this action permitted?", "The Go policy allowed the targeted action in this run. A proposal alone cannot change the proxy.", "The control plane checks the target, allowed action, cooldown and capacity limits. An ALLOW decision alone does not authorize execution."],
  ["Operator approval", "Who accepted the change?", "A human operator approved the action. The recorded resolution time includes time waiting for the operator.", "This was an operator-approved run. Automatic investigation in Exp 020 produced no recovery actions."],
  ["Execution", "Was the delay removed?", "The actuator removed the delay in 19.847 ms. That confirms the change, while the incident still needs verification.", "An actuator performs a limited change against a specific target. The AI has no actuator credentials."],
  ["Verification", "When could the incident close?", "The verifier ignored 12 early observations and counted three healthy observations. Verification took 70.3 seconds. The incident resolved 155.3 seconds after injection began.", "The rolling window can contain pre-action samples. An anomaly clearing is a separate event from verified incident resolution."],
] as const;

export function InvestigationGuide() {
  const [step, setStep] = useState(0);
  const [title, question, answer, detail] = stages[step]!;
  return <div className="grid gap-5 lg:grid-cols-[16rem_1fr]">
    <nav aria-label="Investigation stages" className="hidden lg:block">
      {stages.map(([name], i) => <button className="stage" key={name} aria-current={step === i ? "step" : undefined} onClick={() => setStep(i)}>
        <span className="font-mono">0{i+1}</span>{name}
      </button>)}
    </nav>
    <select className="rounded-lg border border-border bg-panel p-3 lg:hidden" aria-label="Investigation stage" value={step} onChange={e => setStep(Number(e.target.value))}>
      {stages.map(([name], i) => <option key={name} value={i}>{i+1}. {name}</option>)}
    </select>
    <section className="rounded-xl border border-border bg-panel p-5 sm:p-8">
      <div className="mb-6 flex gap-1" aria-hidden>{stages.map(([name], i) =>
        <span key={name} className={`h-1 flex-1 rounded ${i <= step ? "bg-amber-300" : "bg-slate-700"}`} />)}</div>
      <div aria-live="polite" aria-atomic="true">
        <div className="kicker text-amber-300">{step + 1} / 7 · {title}</div>
        <h2 className="my-4 text-2xl font-semibold tracking-tight">{question}</h2>
        <p className="max-w-prose text-lg leading-relaxed">{answer}</p>
      </div>
      <details key={step} className="my-5 border-y border-border py-2 text-sm text-muted"><summary>How it works</summary>{detail}</details>
      <div className="flex flex-wrap items-center gap-4">
        <button disabled={!step} className="text-sm text-muted disabled:opacity-50" onClick={() => setStep(step - 1)}>← Previous</button>
        {step < stages.length - 1 ? <button className="primary" onClick={() => setStep(step + 1)}>Next · {stages[step + 1]![0]} →</button>
          : <Link className="primary" href="/compare?run=experiment-019">Compare with runner cleanup →</Link>}
      </div>
    </section>
  </div>;
}
