import Link from "next/link";
import { ChaosPlayground } from "@/components/chaos-playground";
import { CURATED_EXPERIMENTS } from "@/lib/curated-experiments";
import { loadLocalRunnerManifests } from "@/lib/runner-manifests";
import { getOperatingMode } from "@/lib/mode";
import { formatRawMs, formatUtcShort } from "@/lib/format";
import { EmptyState, Panel, StatusBadge } from "@/components/ui";

export const dynamic = "force-dynamic";

export default function PlaygroundPage() {
  const mode = getOperatingMode();
  const isDemo = mode === "demo";
  const runnerData = isDemo ? { available: false, rootPath: "", items: [] } : loadLocalRunnerManifests();

  return (
    <div className="space-y-5">
      <header className="flex flex-wrap items-end justify-between gap-3 border-b border-border pb-4">
        <div>
          <h1 className="text-lg font-semibold tracking-tight text-slate-100">Chaos Playground</h1>
          <p className="mt-0.5 text-xs text-muted">Choose a fault and step through the simulation. Real experiments run separately in the local CLI.</p>
        </div>
        <Link href="/experiments" className="text-xs text-sky-300 hover:underline">
          Open Experiment Library →
        </Link>
      </header>

      <ChaosPlayground experiments={CURATED_EXPERIMENTS} showCommand={!isDemo} />

      {!isDemo && <Panel
        title={`Local Runner Manifest Feed (${runnerData.items.length})`}
        subtitle={
          runnerData.available
              ? `Read-only scan of ${runnerData.rootPath} (max 512 KiB/file, symlink-safe)`
              : "No local runner-runs directory detected"
        }
      >
        {runnerData.items.length === 0 ? (
          <EmptyState
            title="No local runner manifests found"
            description="Run scripts/experiment_runner.py locally to populate manifest.json and summary.json records."
          />
        ) : (
          <div role="region" aria-label="Local runner records" tabIndex={0} className="overflow-x-auto rounded border border-border">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-border bg-elevated/70 text-[10px] uppercase tracking-wider text-muted">
                <tr>
                  <th className="px-3 py-2">Experiment ID</th>
                  <th className="px-3 py-2">Scenario</th>
                  <th className="px-3 py-2">Status</th>
                  <th className="px-3 py-2">Cleanup</th>
                  <th className="px-3 py-2">TTD</th>
                  <th className="px-3 py-2">Started (UTC)</th>
                  <th className="px-3 py-2">Commit</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border font-mono text-[11px]">
                {runnerData.items.map((item) => (
                  <tr key={item.experimentId} className="hover:bg-elevated/30">
                    <td className="px-3 py-2 text-sky-300">{item.experimentId}</td>
                    <td className="px-3 py-2 text-slate-200">{item.scenarioName}</td>
                    <td className="px-3 py-2">
                      <StatusBadge
                        label={item.status}
                        toneOverride={item.status === "COMPLETED" ? "emerald" : item.status.includes("FAIL") ? "crimson" : "amber"}
                        dot
                      />
                    </td>
                    <td className="px-3 py-2 text-slate-300">
                      {item.cleanupVerified === null ? "Unknown" : item.cleanupVerified ? "Verified" : "Unverified"}
                    </td>
                    <td className="px-3 py-2 tabular-nums text-slate-200">{formatRawMs(item.metrics.ttdMs)}</td>
                    <td className="px-3 py-2 whitespace-nowrap text-muted">{formatUtcShort(item.startedAt)}</td>
                    <td className="px-3 py-2 text-subtle">{item.gitCommit ?? "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>}
    </div>
  );
}
