import Link from "next/link";
import { getOperatingMode } from "@/lib/mode";
import { SignalExercise } from "@/components/signal-exercise";

export default function MonitorGuide() {
  return <div className="space-y-6">
    <header>
      <div className="kicker mb-2 text-violet-300">Exp 019 · historical telemetry</div>
      <h1>Read the payment path</h1>
      <p className="mt-2 text-muted">Order calls Payment through a proxy. Compare peak p95 latency at three points along the path.</p>
    </header>
    <SignalExercise />
    <div className="flex flex-wrap items-center gap-4 text-sm text-sky-300">
      <Link href="/architecture">Explore the architecture →</Link>
      <Link href="/investigate">Follow the investigation →</Link>
    </div>
    <section className="border-t border-border pt-4 text-sm text-muted">
      {getOperatingMode() === "lab" ? <Link className="text-sky-300" href="/">Open local Operations Center →</Link> :
        <details><summary>How do I monitor local services?</summary>
          Demo is offline. Start your local stack and serve the frontend with <code>CHAOSPILOT_MODE=lab</code> to inspect read-only Prometheus charts and incidents in Operations.
        </details>}
    </section>
  </div>;
}
