import Link from "next/link";
import { RunComparison } from "@/components/run-comparison";

export default async function ComparePage({ searchParams }: { searchParams: Promise<{ run?: string }> }) {
  const { run } = await searchParams;
  return <div className="space-y-6">
    <header>
      <div className="kicker mb-2 text-violet-300">Historical evidence · 1,000 ms delay</div>
      <h1>Compare experiments</h1>
      <p className="mt-2 text-muted">Each column is one recorded trial. Timing differences alone cannot establish a trend.</p>
    </header>
    <RunComparison initial={run} key={run} />
    <Link href="/experiments" className="inline-block text-sky-300">Browse all experiments →</Link>
  </div>;
}
