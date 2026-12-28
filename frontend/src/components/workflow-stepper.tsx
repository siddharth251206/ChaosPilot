import Link from "next/link";
import { CheckCircle2, CircleSlash, MinusCircle, XCircle } from "lucide-react";
import type { ReliabilityReport } from "@/lib/types";

type StageState = "executed" | "failed" | "not_executed" | "pending";

function incomplete(status: string): StageState {
  return ["FAILED", "DENIED", "DENY", "REJECTED", "ESCALATED", "VERIFICATION_FAILED"].includes(status)
    ? "failed" : "pending";
}

interface StageItem {
  label: string;
  state: StageState;
  detail: string;
}

/**
 * Renders only stages actually supported by persisted episode records.
 * Never depicts hypothetical or disabled stages as executed.
 */
export function WorkflowStepper({ reliability }: { reliability: ReliabilityReport }) {
  const latestInv = reliability.investigations.at(-1);
  const latestRec = reliability.recoveries.at(-1);

  const stages: StageItem[] = [
    {
      label: "1. Detected",
      state: "executed",
      detail: `${reliability.anomaly.rule_id} confirmed`,
    },
    {
      label: "2. Evidence Frozen",
      state: latestInv ? "executed" : "not_executed",
      detail: latestInv ? `rev ${latestInv.revision} (${latestInv.dispatch_mode})` : "No investigation",
    },
    {
      label: "3. AI RCA",
      state: !latestInv
        ? "not_executed"
        : latestInv.status === "COMPLETED"
          ? "executed"
          : incomplete(latestInv.status),
      detail: latestInv ? `${latestInv.status} (${latestInv.configured_model})` : "Not executed",
    },
    {
      label: "4. Policy Check",
      state: latestRec
        ? latestRec.authorization_outcome === "ALLOW"
          ? "executed"
          : incomplete(latestRec.authorization_outcome)
        : "not_executed",
      detail: latestRec ? latestRec.authorization_outcome : "Not executed",
    },
    {
      label: "5. Execution",
      state: !latestRec
        ? "not_executed"
        : latestRec.execution_outcome === "confirmed_removed" || latestRec.status === "COMPLETED"
          ? "executed"
          : incomplete(latestRec.status),
      detail: latestRec ? (latestRec.execution_outcome ?? latestRec.status) : "Not executed",
    },
    {
      label: "6. Verification",
      state: !latestRec?.verification
        ? "not_executed"
        : latestRec.verification.status === "VERIFIED_RECOVERED"
          ? "executed"
          : incomplete(latestRec.verification.status),
      detail: latestRec?.verification ? latestRec.verification.status : "Not executed",
    },
    {
      label: "7. Resolution",
      state: reliability.incident.status === "RESOLVED" ? "executed" : "not_executed",
      detail:
        reliability.incident.status === "RESOLVED"
          ? "Incident RESOLVED"
          : `Current: ${reliability.incident.status}`,
    },
  ];

  return (
    <div className="rounded-md border border-border bg-panel p-3.5">
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-xs font-semibold text-slate-100">Recorded episode workflow</h2>
        <div className="flex flex-wrap items-center gap-3 font-mono text-[10px] text-subtle">
          <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-emerald-400" />executed</span>
          <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-rose-400" />failed/denied</span>
          <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-amber-300" />pending or uncertain</span>
          <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-slate-500" />not executed</span>
        </div>
      </div>
      <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4 2xl:grid-cols-7">
        {stages.map((s) => {
          const border =
            s.state === "executed"
              ? "border-emerald-500/35 bg-emerald-500/5"
              : s.state === "failed"
                ? "border-rose-500/35 bg-rose-500/5"
                : s.state === "pending" ? "border-amber-400/40 bg-amber-400/5" : "border-border bg-canvas/40";
          const Icon =
            s.state === "executed" ? CheckCircle2 : s.state === "failed" ? XCircle : MinusCircle;
          const iconColor =
            s.state === "executed" ? "text-emerald-400" : s.state === "failed" ? "text-rose-400" : s.state === "pending" ? "text-amber-300" : "text-slate-500";
          return (
            <div key={s.label} className={`rounded border p-2 ${border}`}>
              <div className="flex items-center justify-between gap-1">
                <span className="text-[11px] font-medium text-slate-200">{s.label}</span>
                <Icon className={`h-3.5 w-3.5 shrink-0 ${iconColor}`} aria-hidden="true" />
              </div>
              <div className="mt-1 font-mono text-[10px] text-muted" title={s.detail}>
                {s.state === "not_executed" ? (
                  <span className="inline-flex items-center gap-1 text-subtle">
                    <CircleSlash className="h-2.5 w-2.5" aria-hidden="true" />
                    {s.detail}
                  </span>
                ) : (
                  s.detail
                )}
              </div>
            </div>
          );
        })}
      </div>
      <div className="mt-3 flex flex-wrap justify-between gap-2 text-sm text-muted">
        <span>{reliability.anomaly.cleared_at ? "Anomaly cleared" : "No clearance recorded"} · Incident {reliability.incident.status}</span>
        <Link className="text-sky-300" href="/investigate">How policy, approval and verification work →</Link>
      </div>
    </div>
  );
}
