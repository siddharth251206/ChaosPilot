import Link from "next/link";
import { InvestigationGuide } from "@/components/investigation-guide";
import { getOperatingMode } from "@/lib/mode";

export default function InvestigatePage() {
  return <div className="space-y-6">
    <header>
      <div className="kicker mb-2 text-violet-300">Exp 019 · historical walkthrough</div>
      <h1>Who decides when to recover?</h1>
      <p className="mt-2 text-muted">Follow a slow order from the first alert to verified recovery. Each step answers a different question.</p>
    </header>
    <InvestigationGuide />
    <div className="flex flex-wrap gap-5 text-sm text-sky-300">
      <Link href="/experiments/experiment-019">Replay the evidence →</Link>
      <Link href="/academy?lesson=policy">Try the policy simulator →</Link>
      {getOperatingMode() === "lab" && <Link href="/incidents">Inspect local incidents →</Link>}
    </div>
  </div>;
}
