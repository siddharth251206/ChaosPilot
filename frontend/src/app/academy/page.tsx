import { AcademyLab } from "@/components/academy-lab";

export const dynamic = "force-dynamic";

export default async function AcademyPage({ searchParams }: { searchParams: Promise<{ lesson?: string }> }) {
  const { lesson } = await searchParams;
  return (
    <div className="space-y-5">
      <header className="border-b border-border pb-4">
        <h1 className="text-lg font-semibold tracking-tight text-slate-100">Reliability Academy</h1>
        <p className="mt-0.5 text-xs text-muted">Pick a lesson to explore a concept through code and recorded experiments.</p>
      </header>
      <AcademyLab key={lesson} initial={lesson} />
    </div>
  );
}
