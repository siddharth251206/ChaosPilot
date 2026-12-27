"use client";

import Link from "next/link";
import { AlertTriangle } from "lucide-react";

export default function ErrorBoundary({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  return (
    <div className="rounded-md border border-rose-500/30 bg-rose-500/10 p-6 text-rose-100">
      <div className="flex items-center gap-2 text-sm font-semibold">
        <AlertTriangle className="h-4 w-4 text-rose-400" aria-hidden="true" />
        This view could not load
      </div>
      <p className="mt-2 text-xs text-rose-200/90">Try again or <Link className="underline" href="/">return to the overview</Link>. {error.digest && `Reference ${error.digest}`}</p>
      <button
        type="button"
        onClick={reset}
        className="mt-4 rounded border border-border bg-panel px-3 py-1.5 text-xs font-medium text-slate-100 hover:bg-elevated"
      >
        Retry
      </button>
    </div>
  );
}
