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
import type { EvidenceMetricSeries } from "@/lib/types";
import { formatTimeAxis } from "@/lib/format";

interface ChartPoint {
  time: string;
  ts: string;
  orderP95?: number | null;
  depP95?: number | null;
  paymentP95?: number | null;
  errorRatio?: number | null;
  orderRps?: number | null;
}

function mergeSeries(series: EvidenceMetricSeries[]): ChartPoint[] {
  const map = new Map<string, ChartPoint>();
  const touch = (ts: string): ChartPoint => {
    let row = map.get(ts);
    if (!row) {
      row = { ts, time: formatTimeAxis(ts) };
      map.set(ts, row);
    }
    return row;
  };

  for (const s of series) {
    if (!s.samples || s.samples.length === 0) continue;
    for (const pt of s.samples) {
      const row = touch(pt.timestamp);
      const val = typeof pt.value === "number" && Number.isFinite(pt.value) ? pt.value : null;
      if (s.query_id === "http_p95_latency" && s.service === "order-service") row.orderP95 = val;
      if (s.query_id === "http_p95_latency" && s.service === "payment-service") row.paymentP95 = val;
      if (s.query_id === "dependency_p95_latency") row.depP95 = val;
      if (s.query_id === "error_ratio_5xx" && s.service === "order-service") row.errorRatio = val !== null ? val * 100 : null;
      if (s.query_id === "request_rate" && s.service === "order-service") row.orderRps = val;
    }
  }

  return Array.from(map.values()).sort((a, b) => a.ts.localeCompare(b.ts));
}

export function EvidenceCharts({ metricEvidence }: { metricEvidence: EvidenceMetricSeries[] }) {
  const data = mergeSeries(metricEvidence);
  if (data.length === 0) {
    return (
      <div className="rounded border border-dashed border-border px-4 py-6 text-center text-xs text-muted">
        No valid time-series samples were present in this episode&apos;s evidence snapshot.
      </div>
    );
  }

  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <div className="rounded-md border border-border bg-elevated/40 p-3">
        <div className="mb-2 flex flex-wrap gap-2 items-center justify-between">
          <h3 className="text-xs font-semibold text-slate-200">p95 Latency (seconds)</h3>
          <div className="flex items-center gap-3 text-[10px] font-mono text-muted">
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-sky-400" />order</span>
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-amber-400" />dependency</span>
            <span className="flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-emerald-400" />payment</span>
          </div>
        </div>
        <div className="h-52 w-full">
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={data} margin={{ top: 4, right: 8, left: -12, bottom: 0 }}>
              <CartesianGrid stroke="#1e293b" strokeDasharray="3 3" />
              <XAxis dataKey="time" tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              <YAxis tick={{ fontSize: 10, fill: "#adbbcd" }} stroke="#222c3c" />
              <Tooltip
                contentStyle={{ backgroundColor: "#10161f", borderColor: "#222c3c", fontSize: "11px" }}
                labelStyle={{ color: "#cbd5e1", fontFamily: "ui-monospace" }}
              />
              <Line isAnimationActive={false} type="linear" dataKey="orderP95" name="order-service p95 (s)" stroke="#38bdf8" strokeWidth={1.75} dot={false} connectNulls={false} />
              <Line isAnimationActive={false} type="linear" dataKey="depP95" name="dependency p95 (s)" stroke="#f59e0b" strokeWidth={1.75} strokeDasharray="4 2" dot={false} connectNulls={false} />
              <Line isAnimationActive={false} type="linear" dataKey="paymentP95" name="payment-service p95 (s)" stroke="#22c55e" strokeWidth={1.5} dot={false} connectNulls={false} />
            </LineChart>
          </ResponsiveContainer>
        </div>
      </div>

      <div className="rounded-md border border-border bg-elevated/40 p-3">
        <div className="mb-2 flex flex-wrap gap-2 items-center justify-between">
          <h3 className="text-xs font-semibold text-slate-200">Order Throughput (req/s) &amp; 5xx (%)</h3>
          <div className="flex items-center gap-3 text-[10px] font-mono text-muted">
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
              <Tooltip
                contentStyle={{ backgroundColor: "#10161f", borderColor: "#222c3c", fontSize: "11px" }}
                labelStyle={{ color: "#cbd5e1", fontFamily: "ui-monospace" }}
              />
              <Line isAnimationActive={false} type="linear" dataKey="orderRps" name="order req/s" stroke="#a78bfa" strokeWidth={1.75} dot={false} connectNulls={false} />
              <Line isAnimationActive={false} type="linear" yAxisId="errors" dataKey="errorRatio" name="order 5xx (%)" stroke="#f43f5e" strokeWidth={1.75} dot={false} connectNulls={false} />
            </LineChart>
          </ResponsiveContainer>
        </div>
      </div>
    </div>
  );
}
