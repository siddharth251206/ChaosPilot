import type { ReactNode } from "react";
import { AlertTriangle, WifiOff, Info } from "lucide-react";
import { statusTone } from "@/lib/format";

const TONE_CLASSES: Record<ReturnType<typeof statusTone>, string> = {
  emerald: "bg-emerald-500/10 text-emerald-300 border-emerald-500/25",
  amber: "bg-amber-500/10 text-amber-300 border-amber-500/25",
  crimson: "bg-rose-500/10 text-rose-300 border-rose-500/25",
  cyan: "bg-sky-500/10 text-sky-300 border-sky-500/25",
  violet: "bg-violet-500/10 text-violet-300 border-violet-500/25",
  slate: "bg-slate-500/10 text-slate-300 border-slate-500/25",
};

const DOT_CLASSES: Record<ReturnType<typeof statusTone>, string> = {
  emerald: "bg-emerald-400",
  amber: "bg-amber-400",
  crimson: "bg-rose-400",
  cyan: "bg-sky-400",
  violet: "bg-violet-400",
  slate: "bg-slate-400",
};

export function StatusBadge({
  label,
  toneOverride,
  dot = false,
}: {
  label: string;
  toneOverride?: ReturnType<typeof statusTone>;
  dot?: boolean;
}) {
  const tone = toneOverride ?? statusTone(label);
  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded border px-2 py-0.5 font-mono text-[11px] font-medium uppercase tracking-wide ${TONE_CLASSES[tone]}`}
    >
      {dot ? <span className={`h-1.5 w-1.5 rounded-full ${DOT_CLASSES[tone]}`} aria-hidden="true" /> : null}
      {label}
    </span>
  );
}

export function Panel({
  title,
  subtitle,
  action,
  children,
  className = "",
}: {
  title?: string;
  subtitle?: string;
  action?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={`rounded-md border border-border bg-panel ${className}`}>
      {title || action ? (
        <div className="flex flex-wrap items-start justify-between gap-4 border-b border-border px-4 py-3">
          <div>
            {title ? <h2 className="text-sm font-semibold tracking-tight text-slate-100">{title}</h2> : null}
            {subtitle ? <p className="mt-0.5 text-xs text-muted">{subtitle}</p> : null}
          </div>
          {action ? <div className="max-w-full">{action}</div> : null}
        </div>
      ) : null}
      <div className="p-4">{children}</div>
    </section>
  );
}

export function MetricTile({
  label,
  value,
  sublabel,
  tone = "slate",
}: {
  label: string;
  value: string | number;
  sublabel?: string;
  tone?: ReturnType<typeof statusTone>;
}) {
  const accent =
    tone === "emerald"
      ? "text-emerald-300"
      : tone === "amber"
        ? "text-amber-300"
        : tone === "crimson"
          ? "text-rose-300"
          : tone === "cyan"
            ? "text-sky-300"
            : tone === "violet"
              ? "text-violet-300"
              : "text-slate-100";
  return (
    <div className="rounded-md border border-border bg-panel px-4 py-3">
      <div className="text-[11px] font-medium uppercase tracking-wider text-muted">{label}</div>
      <div className={`mt-1.5 font-mono text-2xl font-semibold tabular-nums ${accent}`}>{value}</div>
      {sublabel ? <div className="mt-1 text-[11px] leading-snug text-subtle">{sublabel}</div> : null}
    </div>
  );
}

export function NoticeBanner({
  kind = "info",
  title,
  children,
}: {
  kind?: "info" | "warn" | "disconnected";
  title: string;
  children?: ReactNode;
}) {
  const styles =
    kind === "disconnected"
      ? "border-rose-500/30 bg-rose-500/10 text-rose-200"
      : kind === "warn"
        ? "border-amber-500/30 bg-amber-500/10 text-amber-200"
        : "border-sky-500/25 bg-sky-500/5 text-slate-200";
  const Icon = kind === "disconnected" ? WifiOff : kind === "warn" ? AlertTriangle : Info;
  return (
    <div className={`flex items-start gap-3 rounded-md border px-3.5 py-2.5 text-xs ${styles}`}>
      <Icon className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
      <div className="min-w-0">
        <div className="font-medium">{title}</div>
        {children ? <div className="mt-0.5 text-slate-300/90">{children}</div> : null}
      </div>
    </div>
  );
}

export function EmptyState({ title, description }: { title: string; description: string }) {
  return (
    <div className="rounded-md border border-dashed border-border bg-canvas/40 px-6 py-8 text-center">
      <div className="text-sm font-medium text-slate-200">{title}</div>
      <p className="mt-1 text-xs text-muted">{description}</p>
    </div>
  );
}
