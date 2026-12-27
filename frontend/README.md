# ChaosPilot Operational Dashboard (`frontend/`)

Read-only Next.js (App Router) SRE console for inspecting persisted incidents, episode-scoped AI investigations, retrospective Prometheus evidence snapshots, recovery verification records, and reliability reports from the ChaosPilot Go control plane.

## Architecture & Security Boundaries

- **Server-side loopback GET only:** All backend requests execute inside Next.js Server Components via [`src/lib/chaospilot-api.ts`](src/lib/chaospilot-api.ts) (`import "server-only"`).
- **Host & redirect safety:** `CHAOSPILOT_API_URL` is validated at runtime to allow `http:`/`https:` loopback origins only (`127.0.0.1`, `localhost`, `::1`), rejecting embedded credentials, paths, query strings, and fragments. Request paths are origin-checked and `fetch()` sets `redirect: "error"` to refuse unexpected 3xx redirects. `next.config.ts` disables `X-Powered-By` and sets `images: { unoptimized: true }`.
- **Zero browser secrets or mutations:** No `NEXT_PUBLIC_*` tokens, no `CHAOSPILOT_OPERATOR_TOKEN`, no database credentials, and no write/trigger/recovery buttons exist anywhere in the frontend.
- **No synthetic data:** Unavailable telemetry, missing external TTD/TTR/MTTR, disabled HTTP `503` recovery endpoints, and unpersisted causal resolution links are rendered explicitly as `Unavailable` / `Null (not persisted)` rather than `0` or mock values.

## Routes

| Route | Purpose | Data Source |
|---|---|---|
| `/` | Operations Center (`/readyz` ≠ workload health, animated topology, live allowlisted Prometheus charts, incident counts, featured replays) | Go API + Allowlisted Prometheus (`lab` mode) / guided historical replay (`demo` mode) |
| `/incidents` | Incident explorer with `service`/`status` filters and cursor pagination | `GET /api/v1/incidents` |
| `/incidents/[incident_id]` | Incident detail, episode selector, actual executed `WorkflowStepper`, Investigation, Evidence, Recovery (`503`-safe), Timeline | Go control-plane read-only APIs |
| `/reliability` | Bounded cross-episode reliability comparison index | `GET /api/v1/incidents`, `/anomalies`, `/reliability` |
| `/playground` | 3 allowlisted scenarios (`latency_1000ms`, `timeout_3000ms`, `disconnect`), expected vs. measured, local runner manifest feed | Curated archive + read-only `CHAOSPILOT_RUNNER_DIR` |
| `/experiments` & `/experiments/[id]` | Filterable historical Experiment Library & interactive Timeline Replay | Curated `evidence/` archive (zero backend required) |
| `/academy` | 9 interactive SRE modules (histogram lab, hysteresis simulator, policy fail-closed simulator, TTD/TTR calculator) | Pure client-side interactive labs grounded in real ChaosPilot code/data |
| `/architecture` | Interactive 10-node System Architecture Explorer with Data/Telemetry/Control/Fault overlays | Pure static architecture metadata |

See the [UX review and navigation plan](UX_REVIEW.md) for the walkthrough and follow-up checks.

## Operating Modes

- **`CHAOSPILOT_MODE=lab`** (default): Queries loopback read-only Go API (`127.0.0.1:8080`), allowlisted Prometheus (`127.0.0.1:9090`), and optional read-only `CHAOSPILOT_RUNNER_DIR` (`~/chaospilot-evidence/runner-runs`). Never substitutes replayed data for live telemetry.
- **`CHAOSPILOT_MODE=demo`**: Offline learning mode using curated archived evidence only; skips all backend/Prometheus/runner reads and displays a prominent `Demo · Offline` badge.

For proposed browser-triggered local experiment execution (not implemented), see [LAB_CONTROLLER_DESIGN.md](LAB_CONTROLLER_DESIGN.md).

## Prerequisites & Local Setup

Requires **native Linux Node.js 22** (installed per-user via `nvm` inside WSL2; do not use Windows `node.exe`/`npm`).

```bash
export NVM_DIR="$HOME/.nvm" && source "$NVM_DIR/nvm.sh" && nvm use 22
cd /home/shset/projects/ChaosPilot/frontend
cp .env.example .env.local   # optional; defaults to http://127.0.0.1:8080
npm ci
```

## Verification & Run Commands

```bash
# Static checks, unit/component tests, and production build
npm run typecheck
npm run lint
npm test
npm run build

# Development server (loopback only)
npm run dev

# Production server (loopback only, requires npm run build first)
npm run start
```

Open `http://127.0.0.1:3000`.

## Known Limitations

- **Live workload health / Prometheus scrape status** is not exposed by the Go control plane API; the topology diagram renders static architecture and persisted active-anomaly counts only.
- **Detailed recovery endpoints return HTTP `503`** while `CHAOSPILOT_RECOVERY_ENABLED=false`; the Recovery & Reliability tab falls back cleanly to `GET /api/v1/incidents/{id}/reliability`.
- **External ground-truth timings (`TTD`, `TTR`, `MTTD`, `MTTR`)** are not stored in the Go domain database and render as `Unavailable`.
- **Causal resolution linkage** (`verification.incident_resolved_at`) is not persisted and renders as `Null (not persisted)` rather than inferred from timestamps.
- **Security dependency status (`next@15.5.31`, `react@19.1.10`, `postcss@8.5.35`):** Direct Next.js/React critical advisories (`CVE-2025-66478`, `CVE-2025-55182`) and subsequent 2026 15.x patches are resolved (`0` critical production advisories). Remaining `npm audit --omit=dev` items are `node_modules/next/node_modules/postcss` (`high`, bundled inside `next@15.5.31`; fix requires breaking `next@16.5.3`), `next` (`moderate`, transitive from bundled `postcss`), and `sharp` (`high`, optional image dep; Image Optimization API disabled via `images: { unoptimized: true }`). Dev-only `vitest`/`tinypool`/`jsdom`/`parse5` advisories affect tests only. Keep this dashboard bound strictly to loopback (`127.0.0.1`) and evaluate Next.js 16.x + auth before any non-local deployment.
