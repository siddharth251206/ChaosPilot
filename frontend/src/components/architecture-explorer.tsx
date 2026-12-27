"use client";

import { useState } from "react";
import { ARCH_EDGES, ARCH_NODES, type ArchEdge } from "@/lib/architecture-data";
import { StatusBadge } from "./ui";

const EDGE_FILTERS: Array<{ id: "all" | ArchEdge["kind"]; label: string; color: string }> = [
  { id: "all", label: "All Flows", color: "#94a3b8" },
  { id: "data", label: "Data", color: "#38bdf8" },
  { id: "telemetry", label: "Telemetry", color: "#22c55e" },
  { id: "control", label: "Control", color: "#a78bfa" },
  { id: "fault", label: "Fault / Actuator", color: "#f59e0b" },
];

const KIND_COLOR: Record<ArchEdge["kind"], string> = {
  data: "#38bdf8",
  telemetry: "#22c55e",
  control: "#a78bfa",
  fault: "#f59e0b",
};

const NODE_W = 166;
const NODE_H = 62;

export function ArchitectureExplorer() {
  const [selectedId, setSelectedId] = useState("go-api");
  const [filter, setFilter] = useState<"all" | ArchEdge["kind"]>("all");

  const nodeMap = new Map(ARCH_NODES.map((n) => [n.id, n]));
  const selected = nodeMap.get(selectedId) ?? ARCH_NODES[0]!;
  const visibleEdges = ARCH_EDGES.filter((e) => filter === "all" || e.kind === filter);

  const connected = visibleEdges.filter(e => e.from === selectedId || e.to === selectedId);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        {EDGE_FILTERS.map((f) => (
          <button
            key={f.id} aria-pressed={filter === f.id}
            type="button"
            onClick={() => setFilter(f.id)}
            className={`inline-flex items-center gap-1.5 rounded border px-2.5 py-1 text-xs transition-colors ${
              filter === f.id
                ? "border-sky-500/50 bg-sky-500/15 text-slate-100"
                : "border-border bg-panel text-muted hover:text-slate-200"
            }`}
          >
            <span className="h-2 w-2 rounded-full" style={{ backgroundColor: f.color }} aria-hidden="true" />
            {f.label}
          </button>
        ))}
      </div>

      <select className="w-full rounded-lg border border-border bg-panel p-3 xl:hidden" aria-label="Inspect component"
        value={selectedId} onChange={e => setSelectedId(e.target.value)}>
        {ARCH_NODES.map(n => <option key={n.id} value={n.id}>{n.label}</option>)}
      </select>
      <div className="grid gap-4 xl:grid-cols-[1fr_340px]">
        <div className="order-last xl:order-first overflow-x-auto rounded-md border border-border bg-panel p-3">
          <svg viewBox="0 0 840 660" className="w-full min-w-[680px]" role="group" aria-label="ChaosPilot 10-component system architecture">
            <defs>
              {Object.entries(KIND_COLOR).map(([k, color]) => (
                <marker key={k} id={`arrow-${k}`} viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                  <path d="M 0 0 L 10 5 L 0 10 z" fill={color} />
                </marker>
              ))}
            </defs>

            {visibleEdges.map((edge) => {
              const a = nodeMap.get(edge.from);
              const b = nodeMap.get(edge.to);
              if (!a || !b) return null;
              const x1 = a.x + NODE_W / 2;
              const y1 = a.y + NODE_H / 2;
              const x2 = b.x + NODE_W / 2;
              const y2 = b.y + NODE_H / 2;
              const highlighted = edge.from === selectedId || edge.to === selectedId;
              return (
                <g key={edge.id} opacity={highlighted ? 1 : 0.42}>
                  <line
                    x1={x1}
                    y1={y1}
                    x2={x2}
                    y2={y2}
                    stroke={KIND_COLOR[edge.kind]}
                    strokeWidth={highlighted ? 2.4 : 1.5}
                    markerEnd={`url(#arrow-${edge.kind})`}
                    className={highlighted ? "flow-dash" : undefined}
                  />
                </g>
              );
            })}

            {ARCH_NODES.map((node) => {
              const isSelected = node.id === selectedId;
              return (
                <g
                  key={node.id}
                  onClick={() => setSelectedId(node.id)}
                  style={{ cursor: "pointer" }}
                  role="button" aria-pressed={isSelected} aria-label={node.label}
                  tabIndex={0}
                  onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); setSelectedId(node.id); } }}
                >
                  <rect
                    x={node.x}
                    y={node.y}
                    width={NODE_W}
                    height={NODE_H}
                    rx="7"
                    fill={isSelected ? "#162235" : "#10161f"}
                    stroke={isSelected ? "#38bdf8" : "#222c3c"}
                    strokeWidth={isSelected ? 2 : 1.25}
                  />
                  <text x={node.x + NODE_W / 2} y={node.y + 25} textAnchor="middle" fill="#f1f5f9" fontSize="11.5" fontWeight="600">
                    {node.label}
                  </text>
                  <text x={node.x + NODE_W / 2} y={node.y + 42} textAnchor="middle" fill="#94a3b8" fontSize="9.5" fontFamily="ui-monospace">
                    {node.shortRole}
                  </text>
                  {node.port ? (
                    <text x={node.x + NODE_W / 2} y={node.y + 55} textAnchor="middle" fill="#38bdf8" fontSize="9" fontFamily="ui-monospace">
                      {node.port}
                    </text>
                  ) : null}
                </g>
              );
            })}
          </svg>
        </div>

        <aside className="rounded-md border border-border bg-panel p-4 space-y-3 h-fit">
          <div>
            <div className="flex items-center justify-between gap-2">
              <span className="font-mono text-[10px] uppercase tracking-wider text-sky-400">{selected.layer}</span>
              {selected.port ? <StatusBadge label={selected.port} /> : null}
            </div>
            <h2 className="mt-1 text-base font-semibold text-slate-100">{selected.label}</h2>
            <p className="mt-1 text-xs leading-relaxed text-slate-300">{selected.description}</p>
          </div>

          <div className="space-y-2 border-t border-border pt-3 text-[11px]">
            <div>
              <div className="text-muted">Repository Path</div>
              <div className="font-mono text-sky-300">{selected.repoPath}</div>
            </div>
            <div>
              <div className="text-muted">Protocol</div>
              <div className="font-mono text-slate-200">{selected.protocol}</div>
            </div>
            <div>
              <div className="text-muted">Security Boundary</div>
              <div className="text-slate-300">{selected.securityBoundary}</div>
            </div>
            <div>
              <div className="text-muted">Failure Semantics</div>
              <div className="text-amber-200/90">{selected.failureSemantics}</div>
            </div>
          </div>

          <div className="border-t border-border pt-3">
            <div className="mb-1.5 text-[10px] font-medium uppercase tracking-wider text-muted">Connected Flows</div>
            <ul className="space-y-1 font-mono text-[10px]">
              {!connected.length && <li>No connections in this filter. Select All Flows to see every connection.</li>}
              {connected.map((e) => (
                <li key={e.id} className="rounded border border-border bg-elevated/40 px-2 py-1 text-slate-300">
                  <span style={{ color: KIND_COLOR[e.kind] }}>●</span> {e.from} → {e.to}: {e.label}
                </li>
              ))}
            </ul>
          </div>
        </aside>
      </div>
    </div>
  );
}
