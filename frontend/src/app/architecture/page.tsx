import { ArchitectureExplorer } from "@/components/architecture-explorer";

export const dynamic = "force-dynamic";

export default function ArchitecturePage() {
  return (
    <div className="space-y-5">
      <header className="border-b border-border pb-4">
        <h1 className="text-lg font-semibold tracking-tight text-slate-100">System Architecture Explorer</h1>
        <p className="mt-0.5 text-xs text-muted">Select a component to inspect its role, connections and failure modes.</p>
      </header>
      <ArchitectureExplorer />
    </div>
  );
}
