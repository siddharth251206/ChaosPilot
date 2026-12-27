import Link from "next/link";
import { ExperimentLibrary } from "@/components/experiment-library";
import { CURATED_EXPERIMENTS } from "@/lib/curated-experiments";

export const dynamic = "force-dynamic";

export default function ExperimentsPage() {
  return (
    <div className="space-y-5">
      <header className="border-b border-border pb-4">
        <h1 className="text-lg font-semibold tracking-tight text-slate-100">Experiment Library</h1>
        <p className="mt-0.5 text-xs text-muted">Evidence quality describes the archive. Check the outcome separately for recovery.</p>
        <Link className="mt-3 inline-block text-sm text-sky-300 underline" href="/compare">Compare measured runs →</Link>
      </header>

      <ExperimentLibrary experiments={CURATED_EXPERIMENTS} />
    </div>
  );
}
