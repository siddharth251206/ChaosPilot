export type OperatingMode = "lab" | "demo";

/**
 * Resolves the explicit operating mode from server-side configuration.
 * - "demo": Public/offline learning mode backed solely by curated archived evidence.
 *   Never performs backend network requests or presents replayed data as live.
 * - "lab" (explicit opt-in): Local laboratory mode querying loopback read-only Go API,
 *   Prometheus, and optional local experiment_runner.py manifests.
 */
export function getOperatingMode(): OperatingMode {
  // A missing or mistyped hosting variable must never enable local infrastructure reads.
  return process.env.CHAOSPILOT_MODE?.trim().toLowerCase() === "lab" ? "lab" : "demo";
}
