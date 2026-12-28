"use client";

import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type { LivePrometheusSnapshot } from "@/lib/prometheus-client";
import { formatTimeAxis } from "@/lib/format";

export function LiveMetricsPanel({ snapshot }: { snapshot: LivePrometheusSnapshot }) {
  const merged = new Map<
    string,
    { time: string; ts: string; orderP95?: number | null; depP95?: number | null; paymentP95?: number | null; rps?: number | null; errPct?: number | null }
  >();

  const touch = (ts: string) => {
    let row = merged.get(ts);
    if (!row) {
      row = { ts, time: formatTimeAxis(ts) };
      merged.set(ts, row);
    }
    return row;
  };

  for (const pt of snapshot.series.orderP95) touch(pt.ts).orderP95 = pt.value;
  for (const pt of snapshot.series.depP95) touch(pt.ts).depP95 = pt.value;
  for (const pt of snapshot.series.paymentP95) touch(pt.ts).paymentP95 = pt.value;
  for (const pt of snapshot.series.orderRps) touch(pt.ts).rps = pt.value;
  for (const pt of snapshot.series.order5xxPct) touch(pt.ts).errPct = pt.value;

  const data = Array.from(merged.values()).sort((a, b) => a.ts.localeCompare(b.ts));

  if (!data.some(row => [row.orderP95, row.paymentP95, row.depP95, row.rps, row.errPct].some(Number.isFinite))) {
    return (
      <div className="rounded border border-dashed border-border px-4 py-6 text-center text-xs text-muted">
        {snapshot.queryErrors ? "Range queries failed. Check Prometheus and refresh." : "No usable workload samples in the last 15 minutes. Scrapes can succeed while services are idle."}
      </div>
    );
  }

  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <div className="rounded-md border border-border bg-elevated/40 p-3">
        <div className="mb-2 flex flex-wrap gap-2 items-center justify-between">
          <h3 className="text-xs font-semibold text-slate-200">Live p95 Latency (s, 15m window)</h3>
          <div className="flex items-center gap-3 font-mono text-[10px] text-muted">
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-sky-400" />order</span>
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-amber-400" />dep</span>
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-emerald-400" />payment</span>
          </div>
        </div>
        <div className="h-52 w-full">
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={data} margin={{ top: 4, right: 8, left: -12, bottom: 0 }}>
              <CartesianGrid stroke="#1e293b" strokeDasharray="3 3" />
              <XAxis dataKey="time" tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              <YAxis tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              <Tooltip contentStyle={{ backgroundColor: "#10161f", borderColor: "#222c3c", fontSize: "11px" }} />
              <Line isAnimationActive={false} type="linear" dataKey="orderP95" name="order p95 (s)" stroke="#38bdf8" strokeWidth={1.75} dot={false} connectNulls={false} />
              <Line isAnimationActive={false} type="linear" dataKey="depP95" name="dep p95 (s)" stroke="#f59e0b" strokeWidth={1.5} strokeDasharray="4 2" dot={false} connectNulls={false} />
              <Line isAnimationActive={false} type="linear" dataKey="paymentP95" name="payment p95 (s)" stroke="#22c55e" strokeWidth={1.5} dot={false} connectNulls={false} />
            </LineChart>
          </ResponsiveContainer>
        </div>
      </div>

      <div className="rounded-md border border-border bg-elevated/40 p-3">
        <div className="mb-2 flex flex-wrap gap-2 items-center justify-between">
          <h3 className="text-xs font-semibold text-slate-200">Live Throughput (req/s) &amp; 5xx (%)</h3>
          <div className="flex items-center gap-3 font-mono text-[10px] text-muted">
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-violet-400" />req/s</span>
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-rose-400" />5xx %</span>
          </div>
        </div>
        <div className="h-52 w-full">
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={data} margin={{ top: 4, right: 8, left: -12, bottom: 0 }}>
              <CartesianGrid stroke="#1e293b" strokeDasharray="3 3" />
              <XAxis dataKey="time" tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              <YAxis tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              <YAxis yAxisId="errors" orientation="right" domain={[0, 100]} width={36} tick={{ fontSize: 11, fill: "#fda4af" }} />
              <Tooltip contentStyle={{ backgroundColor: "#10161f", borderColor: "#222c3c", fontSize: "11px" }} />
              <Line isAnimationActive={false} type="linear" dataKey="rps" name="order req/s" stroke="#a78bfa" strokeWidth={1.75} dot={false} connectNulls={false} />
              <Line isAnimationActive={false} type="linear" yAxisId="errors" dataKey="errPct" name="order 5xx (%)" stroke="#f43f5e" strokeWidth={1.75} dot={false} connectNulls={false} />
            </LineChart>
          </ResponsiveContainer>
        </div>
      </div>
    </div>
  );
}
