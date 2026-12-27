export type OperatingMode = "lab" | "demo";

/**
 * Resolves the explicit operating mode from server-side configuration.
 * - "demo": Public/offline learning mode backed solely by curated archived evidence.
 *   Never performs backend network requests or presents replayed data as live.
 * - "lab" (default): Local laboratory mode querying loopback read-only Go API,
 *   Prometheus, and optional local experiment_runner.py manifests.
 */
export function getOperatingMode(): OperatingMode {
  const raw = (process.env.CHAOSPILOT_MODE ?? "lab").trim().toLowerCase();
  return raw === "demo" ? "demo" : "lab";
}
