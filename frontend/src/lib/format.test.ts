import { describe, expect, it } from "vitest";
import { formatDurationMs, formatNumber, formatRawMs, formatUtcShort, statusTone } from "./format";

describe("format helpers", () => {
  it("never coerces missing or null durations to zero", () => {
    expect(formatDurationMs(null)).toBe("Unavailable");
    expect(formatDurationMs(undefined)).toBe("Unavailable");
    expect(formatDurationMs({ value_ms: null, unavailable_reason: "missing" })).toBe("Unavailable");
    expect(formatDurationMs({ value_ms: Number.NaN })).toBe("Unavailable");
    expect(formatRawMs(null)).toBe("Unavailable");
    expect(formatNumber(null)).toBe("Unavailable");
  });

  it("formats finite millisecond durations with sensible units", () => {
    expect(formatDurationMs({ value_ms: 0 })).toBe("0.00 ms");
    expect(formatDurationMs({ value_ms: 19.847 })).toBe("19.8 ms");
    expect(formatDurationMs({ value_ms: 3639.925 })).toBe("3.640 s");
    expect(formatDurationMs({ value_ms: 70274.838 })).toBe("70.27 s");
  });

  it("formats ISO timestamps concisely and handles missing input", () => {
    expect(formatUtcShort(null)).toBe("Unavailable");
    expect(formatUtcShort("2026-12-23T17:58:18.856931Z")).toBe("2026-12-23 17:58:18.856Z");
  });

  it("maps statuses to expected visual tones", () => {
    expect(statusTone("VERIFIED_RECOVERED")).toBe("emerald");
    expect(statusTone("OPEN")).toBe("amber");
    expect(statusTone("ESCALATED")).toBe("crimson");
    expect(statusTone("AUTOMATIC")).toBe("cyan");
    expect(statusTone("MANUAL")).toBe("violet");
  });
});
