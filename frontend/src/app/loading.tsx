export default function Loading() {
  return (
    <div className="space-y-4 animate-pulse" aria-busy="true" aria-label="Loading view">
      <p role="status" className="text-muted">Loading view…</p>
      <div className="h-7 w-64 rounded bg-elevated" />
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {[1, 2, 3, 4].map((i) => (
          <div key={i} className="h-24 rounded-md border border-border bg-panel" />
        ))}
      </div>
      <div className="h-64 rounded-md border border-border bg-panel" />
    </div>
  );
}
