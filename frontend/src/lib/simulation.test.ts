import { describe, expect, it } from "vitest";
import { defaults, simulate } from "./simulation";

describe("isolated teaching model", () => {
  it("allows successful slow orders and opens only after three checks", () => {
    const frames = simulate("latency_1000ms", defaults("latency_1000ms"));
    expect(frames[2]).toMatchObject({ code: 201, slow: { active: false, count: 2 } });
    expect(frames[3]?.slow.active).toBe(true);
    expect(frames[7]).toMatchObject({ fault: false, slow: { active: true } });
    expect(frames[19]?.slow).toEqual({ active: true, count: 2 });
    expect(frames[20]?.slow.active).toBe(false);
  });

  it("models both rules for timeouts and only errors for disconnect", () => {
    const timeout = simulate("timeout_3000ms", defaults("timeout_3000ms"));
    expect(timeout[3]).toMatchObject({ code: 504, p95: 2000, slow: { active: true }, failures: { active: false } });
    expect(timeout[4]?.failures.active).toBe(true);
    const down = simulate("disconnect", defaults("disconnect"));
    expect(down[4]).toMatchObject({ code: 502, p95: 0, slow: { active: false }, failures: { active: true } });
    expect(down[17]?.failures).toEqual({ active: true, count: 0 });
    expect(down.at(-1)?.failures.active).toBe(false);
  });

  it("holds in the error deadband, changes recovery with hysteresis and respects exact boundaries", () => {
    const settings = defaults("disconnect");
    const frames = simulate("disconnect", { ...settings, error: 20 });
    expect(frames[17]?.failures.count).toBe(1);
    const exact = simulate("latency_1000ms", { ...settings, open: 1000 });
    expect(exact.some(f => f.slow.active)).toBe(false);
    const deadline = simulate("latency_1000ms", { ...settings, deadline: 1000 });
    expect(deadline[1]?.code).toBe(504);
    expect(simulate("disconnect", { ...settings, duration: 1 }).some(f => f.failures.active)).toBe(false);
  });
});

it("holds latency open between limits and clears at the recovery boundary", () => {
  const settings = { ...defaults("latency_1000ms"), residual: 400 };
  expect(simulate("latency_1000ms", settings).at(-1)?.slow.active).toBe(true);
  expect(simulate("latency_1000ms", { ...settings, clear: 400 }).at(-1)?.slow.active).toBe(false);
});
