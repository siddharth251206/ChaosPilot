# ChaosPilot reliability lab

- **Learn** through the Academy. Each lesson links to an exercise or replay. Open `/academy?lesson=policy` to try the local policy exercise.
- **Experiment** in the browser. Choose a preset, change the deadline and move the time slider. Compare fixed archived trials separately.
- **Monitor** local services through Operations in Lab mode. Refresh manually or opt into a 30-second interval while the page is visible. Demo offers an archived signal-reading exercise.
- **Investigate** the recorded Exp 019 decision sequence. For local episodes open Incidents and inspect the evidence, recovery records and audit timeline.

## Architecture & Security Boundaries

- **Server-side loopback GET only:** All backend requests execute inside Next.js Server Components via [`src/lib/chaospilot-api.ts`](src/lib/chaospilot-api.ts) (`import "server-only"`).
- **Host & redirect safety:** `CHAOSPILOT_API_URL` is validated at runtime to allow `http:`/`https:` loopback origins only (`127.0.0.1`, `localhost`, `::1`), rejecting embedded credentials, paths, query strings, and fragments. Request paths are origin-checked and `fetch()` sets `redirect: "error"` to refuse unexpected 3xx redirects. `next.config.ts` disables `X-Powered-By` and sets `images: { unoptimized: true }`.
- **Zero browser secrets or mutations:** No `NEXT_PUBLIC_*` tokens, no `CHAOSPILOT_OPERATOR_TOKEN`, no database credentials, and no write/trigger/recovery buttons exist anywhere in the frontend.
- **No synthetic operational telemetry:** Unavailable telemetry, missing external TTD/TTR/MTTR, disabled HTTP `503` recovery endpoints, and unpersisted causal resolution links are rendered explicitly as `Unavailable` / `Null (not persisted)` rather than `0` or mock values.

## Routes

| Route | Purpose | Data Source |
|---|---|---|
| `/` | Operations Center (`/readyz` ≠ workload health, animated topology, live allowlisted Prometheus charts, incident counts, featured replays) | Go API + Allowlisted Prometheus (`lab` mode) / guided historical replay (`demo` mode) |
| `/incidents` | Incident explorer with `service`/`status` filters and cursor pagination | `GET /api/v1/incidents` |
| `/incidents/[incident_id]` | Incident detail, episode selector, actual executed `WorkflowStepper`, Investigation, Evidence, Recovery (`503`-safe), Timeline | Go control-plane read-only APIs |
| `/reliability` | Bounded cross-episode reliability comparison index | `GET /api/v1/incidents`, `/anomalies`, `/reliability` |
| `/monitor` | Interpret p95 across the request path | Exp 019 archived peaks, always historical |
| `/investigate` | Seven stages from detection through verification | Exp 019 walkthrough, no model calls |
| `/compare` | Compare two latency runs, optional `?run=experiment-019` | Archived single trials 019–022 |
| `/playground` | Browser simulation plus 3 allowlisted scenarios (`latency_1000ms`, `timeout_3000ms`, `disconnect`), expected vs. measured, local runner manifest feed | Browser state + curated archive + read-only `CHAOSPILOT_RUNNER_DIR` |
| `/experiments` & `/experiments/[id]` | Filterable historical Experiment Library & interactive Timeline Replay | Curated `evidence/` archive (zero backend required) |
| `/academy` | 9 interactive SRE modules (histogram lab, hysteresis simulator, policy fail-closed simulator, TTD/TTR calculator) | Pure client-side interactive labs grounded in real ChaosPilot code/data |
| `/architecture` | Interactive 10-node System Architecture Explorer with Data/Telemetry/Control/Fault overlays | Pure static architecture metadata |

See the [UX review and navigation plan](UX_REVIEW.md) for the walkthrough and follow-up checks.

## Operating Modes

- **`CHAOSPILOT_MODE=demo`** (default, fail-closed): Offline lessons, browser simulations and curated historical evidence; skips all backend/Prometheus/runner reads and displays a prominent `Demo · Offline` badge. Copy [`.env.demo.example`](.env.demo.example) for zero-secret public demo deployment.
- **`CHAOSPILOT_MODE=lab`** (explicit opt-in): Queries loopback read-only Go API (`127.0.0.1:8080`), allowlisted Prometheus (`127.0.0.1:9090`), and optional read-only `CHAOSPILOT_RUNNER_DIR` (`~/chaospilot-evidence/runner-runs`). Never substitutes replayed data for live telemetry.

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

## What the simulator represents

The [model](src/lib/simulation.ts) uses 12 equal five-second buckets, uniform requests within each bucket, a full zero-delay baseline and immediate disconnect failure. Latency uses nearest rank. A delay at or above the deadline returns 504. A disconnect returns 502. The model recalculates both rolling series and independent streaks whenever a setting changes. The error recovery threshold is half the opening threshold. A residual delay can keep the latency rule open between thresholds. The last frame is a detector observation, never proof of resolution.

This is a teaching approximation. Real histograms interpolate, traffic can vary, observations can be missing and the operational verifier has separate rules. The simulation does not create incidents, run policy, authorize execution, write manifests, or call the model. The adjacent archive always describes the original preset.

## Reading comparisons

The comparator uses curated fields from the four latency summaries. Detection starts at injection end. The AI duration excludes operator wait. The chart uses one scale per row and hides rows without measurements on both sides. A missing cell means unavailable or inapplicable. Exp 023 stopped during baseline, so it remains in the archive outside this comparison.
