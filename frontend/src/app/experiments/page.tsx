import { ExperimentLibrary } from "@/components/experiment-library";
import { CURATED_EXPERIMENTS } from "@/lib/curated-experiments";

export const dynamic = "force-dynamic";

export default function ExperimentsPage() {
  return (
    <div className="space-y-5">
      <header className="border-b border-border pb-4">
        <h1 className="text-lg font-semibold tracking-tight text-slate-100">Experiment Library</h1>
        <p className="mt-0.5 text-xs text-muted">Replay one run at a time. Evidence quality describes the archive, not whether recovery succeeded.</p>
      </header>

      <ExperimentLibrary experiments={CURATED_EXPERIMENTS} />
    </div>
  );
}
