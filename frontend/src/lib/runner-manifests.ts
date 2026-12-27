import "server-only";

import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const SAFE_DIR_RE = /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/;
const MAX_JSON_BYTES = 512 * 1024;

export interface RunnerManifestSummary {
  experimentId: string;
  schemaVersion: string;
  scenarioName: string;
  status: string;
  startedAt: string | null;
  updatedAt: string | null;
  gitCommit: string | null;
  expectedRules: string[];
  cleanupVerified: boolean | null;
  operatorInterventionRequired: boolean | null;
  trafficTotal: number | null;
  trafficStatusNote: string | null;
  metrics: {
    ttdMs: number | null;
    breachConfirmationMs: number | null;
    faultDurationMs: number | null;
    removalToClearanceMs: number | null;
    activeDurationMs: number | null;
  };
  error: string | null;
  source: "local_runner_dir";
}

function getRunnerRoot(): string {
  const configured = (process.env.CHAOSPILOT_RUNNER_DIR ?? "").trim();
  if (configured) return path.resolve(configured);
  return path.join(os.homedir(), "chaospilot-evidence", "runner-runs");
}

function safeReadJson(filePath: string, rootReal: string): Record<string, unknown> | null {
  try {
    const stat = fs.lstatSync(filePath);
    if (!stat.isFile() || stat.isSymbolicLink() || stat.size > MAX_JSON_BYTES) return null;
    const real = fs.realpathSync(filePath);
    if (!real.startsWith(`${rootReal}${path.sep}`)) return null;
    const parsed = JSON.parse(fs.readFileSync(real, "utf8")) as unknown;
    return parsed && typeof parsed === "object" && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : null;
  } catch {
    return null;
  }
}

function numOrNull(v: unknown): number | null {
  if (typeof v === "number" && Number.isFinite(v)) return v;
  if (v && typeof v === "object" && "value_ms" in v) {
    const inner = (v as { value_ms?: unknown }).value_ms;
    return typeof inner === "number" && Number.isFinite(inner) ? inner : null;
  }
  return null;
}

export function loadLocalRunnerManifests(): {
  available: boolean;
  rootPath: string;
  items: RunnerManifestSummary[];
} {
  const root = getRunnerRoot();
  if (!fs.existsSync(root)) {
    return { available: false, rootPath: root, items: [] };
  }

  let rootReal: string;
  try {
    rootReal = fs.realpathSync(root);
  } catch {
    return { available: false, rootPath: root, items: [] };
  }

  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(rootReal, { withFileTypes: true });
  } catch {
    return { available: false, rootPath: root, items: [] };
  }

  const items: RunnerManifestSummary[] = [];
  for (const ent of entries) {
    if (!ent.isDirectory() || ent.isSymbolicLink() || !SAFE_DIR_RE.test(ent.name)) continue;
    const dir = path.join(rootReal, ent.name);
    const manifest = safeReadJson(path.join(dir, "manifest.json"), rootReal);
    const summary = safeReadJson(path.join(dir, "summary.json"), rootReal);
    if (!manifest && !summary) continue;

    const scenarioObj = (manifest?.scenario ?? {}) as Record<string, unknown>;
    const metricsObj = (summary?.metrics ?? {}) as Record<string, unknown>;
    const trafficObj =
      (summary?.traffic as Record<string, unknown> | undefined) ??
      (((manifest?.phases as Record<string, unknown> | undefined)?.traffic as Record<string, unknown> | undefined)
        ?.summary as Record<string, unknown> | undefined);

    items.push({
      experimentId: String(summary?.experiment_id ?? manifest?.experiment_id ?? ent.name),
      schemaVersion: String(summary?.schema_version ?? manifest?.schema_version ?? "unknown"),
      scenarioName: String(scenarioObj.name ?? "latency_1000ms"),
      status: String(summary?.status ?? manifest?.status ?? "UNKNOWN"),
      startedAt: typeof manifest?.started_at === "string" ? manifest.started_at : null,
      updatedAt: typeof manifest?.updated_at === "string" ? manifest.updated_at : null,
      gitCommit: typeof manifest?.git_commit === "string" ? manifest.git_commit.slice(0, 7) : null,
      expectedRules: Array.isArray(manifest?.expected_rules)
        ? manifest.expected_rules.map((r) => String(r))
        : ["http_p95_latency"],
      cleanupVerified:
        typeof summary?.cleanup_verified === "boolean"
          ? summary.cleanup_verified
          : typeof (manifest?.phases as Record<string, unknown> | undefined)?.cleanup_verified === "boolean"
            ? Boolean((manifest?.phases as Record<string, unknown>).cleanup_verified)
            : null,
      operatorInterventionRequired:
        typeof summary?.operator_intervention_required === "boolean"
          ? summary.operator_intervention_required
          : null,
      trafficTotal: numOrNull(trafficObj?.total),
      trafficStatusNote:
        trafficObj?.available === false
          ? String(trafficObj.unavailable_reason ?? "unavailable")
          : typeof trafficObj?.provenance === "string"
            ? `${trafficObj.provenance} (${String(trafficObj.completeness ?? "unknown")})`
            : null,
      metrics: {
        ttdMs: numOrNull(metricsObj.ttd_from_inject_end_ms),
        breachConfirmationMs: numOrNull(metricsObj.first_observed_to_confirmation_ms),
        faultDurationMs: numOrNull(metricsObj.fault_duration_ms),
        removalToClearanceMs: numOrNull(metricsObj.fault_removal_to_clearance_ms),
        activeDurationMs: numOrNull(metricsObj.active_anomaly_duration_ms),
      },
      error: typeof manifest?.error === "string" ? manifest.error : typeof summary?.error === "string" ? summary.error : null,
      source: "local_runner_dir",
    });
  }

  items.sort((a, b) => (b.startedAt ?? "").localeCompare(a.startedAt ?? ""));
  return { available: true, rootPath: root, items: items.slice(0, 25) };
}
