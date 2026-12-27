import { describe, expect, it } from "vitest";
import { CHAOS_SCENARIOS, CURATED_EXPERIMENTS, getCuratedExperiment } from "./curated-experiments";

describe("curated-experiments integrity", () => {
  it("contains exactly the three allowlisted playground scenarios", () => {
    expect(CHAOS_SCENARIOS.map((s) => s.id)).toEqual(["latency_1000ms", "timeout_3000ms", "disconnect"]);
  });

  it("preserves honest failed and partial experiment labels", () => {
    const exp23 = getCuratedExperiment("exp-023-timeout-01");
    expect(exp23?.quality).toBe("failed");
    expect(exp23?.runnerStatus).toBe("BASELINE_FAILED");
    expect(exp23?.timings.faultDurationMs).toBe(0);

    const exp21 = getCuratedExperiment("experiment-021");
    expect(exp21?.quality).toBe("partial");
  });

  it("ensures every curated experiment has unique IDs and non-empty replay stages", () => {
    const ids = CURATED_EXPERIMENTS.map((e) => e.id);
    expect(new Set(ids).size).toBe(ids.length);
    for (const exp of CURATED_EXPERIMENTS) {
      expect(exp.replay.length).toBeGreaterThanOrEqual(2);
    }
  });
});
