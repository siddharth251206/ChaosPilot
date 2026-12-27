import { ArrowRight, Server, ShieldAlert } from "lucide-react";
import { StatusBadge } from "./ui";

export function ServiceTopology({
  orderActiveAnomalies,
  paymentActiveAnomalies,
  orderServiceUp = null,
  paymentServiceUp = null,
  orderRps = null,
  orderP95Seconds = null,
}: {
  orderActiveAnomalies: number | null;
  paymentActiveAnomalies: number | null;
  orderServiceUp?: boolean | null;
  paymentServiceUp?: boolean | null;
  orderRps?: number | null;
  orderP95Seconds?: number | null;
}) {
  const hasLiveScrape = orderServiceUp !== null || paymentServiceUp !== null;
  const flowColor = (orderActiveAnomalies ?? 0) > 0 ? "#f43f5e" : hasLiveScrape && orderServiceUp ? "#38bdf8" : "#475569";

  return (
    <div className="space-y-3">
      <div className="flex flex-col items-stretch gap-2 lg:flex-row lg:items-center">
        <div className="flex-1 rounded-md border border-border bg-elevated/60 p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Server className="h-4 w-4 text-sky-400" aria-hidden="true" />
              <span className="font-mono text-xs font-semibold text-slate-100">order-service</span>
            </div>
            <StatusBadge
              label={orderActiveAnomalies === null ? "Count unavailable" : `${orderActiveAnomalies} active`}
              toneOverride={(orderActiveAnomalies ?? 0) > 0 ? "crimson" : "slate"}
              dot
            />
          </div>
          <div className="mt-2 space-y-1 text-[11px] text-muted">
            <div>Role: upstream HTTP API (<span className="font-mono">POST /orders</span>)</div>
            <div>
              Live telemetry:{" "}
              {orderServiceUp === null ? (
                <span className="text-slate-300">Unavailable via current read-only API</span>
              ) : (
                <span className={orderServiceUp ? "font-mono text-emerald-300" : "font-mono text-rose-300"}>
                  scrape={orderServiceUp ? "UP" : "DOWN"}
                  {orderRps !== null ? ` · ${orderRps.toFixed(2)} req/s` : ""}
                  {orderP95Seconds !== null ? ` · p95 ${(orderP95Seconds * 1000).toFixed(1)} ms` : ""}
                </span>
              )}
            </div>
          </div>
        </div>

        <div className="flex items-center justify-center py-1 lg:w-14 lg:py-0" aria-hidden="true">
          <svg className="hidden h-4 w-14 lg:block" viewBox="0 0 56 16">
            <line x1="2" y1="8" x2="48" y2="8" stroke={flowColor} strokeWidth="2" className="flow-dash" />
            <polygon points="46,4 54,8 46,12" fill={flowColor} />
          </svg>
          <ArrowRight className="h-4 w-4 rotate-90 text-subtle lg:hidden" />
        </div>

        <div className="flex-1 rounded-md border border-dashed border-amber-500/35 bg-amber-500/5 p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <ShieldAlert className="h-4 w-4 text-amber-400" aria-hidden="true" />
              <span className="font-mono text-xs font-semibold text-slate-100">toxiproxy</span>
            </div>
            <StatusBadge label="fault gate" toneOverride="amber" />
          </div>
          <div className="mt-2 space-y-1 text-[11px] text-muted">
            <div>Proxy: <span className="font-mono">payment-service</span> (<span className="font-mono">:8666</span>)</div>
            <div>Proxy state: <span className="text-slate-300">Unavailable via Go control-plane API</span></div>
          </div>
        </div>

        <div className="flex items-center justify-center py-1 lg:w-14 lg:py-0" aria-hidden="true">
          <svg className="hidden h-4 w-14 lg:block" viewBox="0 0 56 16">
            <line x1="2" y1="8" x2="48" y2="8" stroke={flowColor} strokeWidth="2" className="flow-dash" />
            <polygon points="46,4 54,8 46,12" fill={flowColor} />
          </svg>
          <ArrowRight className="h-4 w-4 rotate-90 text-subtle lg:hidden" />
        </div>

        <div className="flex-1 rounded-md border border-border bg-elevated/60 p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Server className="h-4 w-4 text-sky-400" aria-hidden="true" />
              <span className="font-mono text-xs font-semibold text-slate-100">payment-service</span>
            </div>
            <StatusBadge
              label={paymentActiveAnomalies === null ? "Count unavailable" : `${paymentActiveAnomalies} active`}
              toneOverride={(paymentActiveAnomalies ?? 0) > 0 ? "crimson" : "slate"}
              dot
            />
          </div>
          <div className="mt-2 space-y-1 text-[11px] text-muted">
            <div>Role: downstream HTTP API (<span className="font-mono">POST /payments</span>)</div>
            <div>
              Live telemetry:{" "}
              {paymentServiceUp === null ? (
                <span className="text-slate-300">Unavailable via current read-only API</span>
              ) : (
                <span className={paymentServiceUp ? "font-mono text-emerald-300" : "font-mono text-rose-300"}>
                  scrape={paymentServiceUp ? "UP" : "DOWN"} (Prometheus)
                </span>
              )}
            </div>
          </div>
        </div>
      </div>

      <p className="text-[11px] text-subtle">
        Static configured topology (<span className="font-mono">order-service → toxiproxy → payment-service</span>).
        Active anomaly badges reflect persisted incident records only.
        {hasLiveScrape
          ? " Scrape status comes from bounded allowlisted read-only Prometheus queries (scrape UP ≠ business health)."
          : " Live workload health and Prometheus scrape status are currently unavailable."}
      </p>
    </div>
  );
}
