import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("server-only", () => ({}));

import { ALLOWLISTED_PROMQL, fetchLivePrometheusSnapshot, getValidatedPrometheusBaseUrl } from "./prometheus-client";

describe("prometheus-client safety", () => {
  const originalUrl = process.env.CHAOSPILOT_PROMETHEUS_URL;
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    delete process.env.CHAOSPILOT_PROMETHEUS_URL;
  });

  afterEach(() => {
    if (originalUrl === undefined) {
      delete process.env.CHAOSPILOT_PROMETHEUS_URL;
    } else {
      process.env.CHAOSPILOT_PROMETHEUS_URL = originalUrl;
    }
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it("enforces loopback origins without credentials, paths, queries, or fragments", () => {
    expect(getValidatedPrometheusBaseUrl()).toBe("http://127.0.0.1:9090");
    process.env.CHAOSPILOT_PROMETHEUS_URL = "http://localhost:9090/";
    expect(getValidatedPrometheusBaseUrl()).toBe("http://localhost:9090");

    for (const bad of [
      "http://example.com:9090",
      "ftp://127.0.0.1:9090",
      "http://user:pw@127.0.0.1:9090",
      "http://127.0.0.1:9090/api",
      "http://127.0.0.1:9090?query=1",
    ]) {
      process.env.CHAOSPILOT_PROMETHEUS_URL = bad;
      expect(() => getValidatedPrometheusBaseUrl()).toThrow();
    }
  });

  it("exposes strictly fixed read-only allowlisted PromQL queries", () => {
    const keys = Object.keys(ALLOWLISTED_PROMQL);
    expect(keys.length).toBe(11);
    expect(keys).toContain("order_up");
    expect(keys).toContain("order_p95");
    expect(keys).toContain("dep_p95");
    expect(keys).toContain("order_5xx_ratio");
  });

  it("uses GET, cache no-store, and redirect error when querying Prometheus", async () => {
    const fetchSpy = vi.fn<typeof fetch>(async () => {
      return new Response(
        JSON.stringify({
          status: "success",
          data: { resultType: "vector", result: [{ metric: {}, value: [1700000000, "1"] }] },
        }),
        { status: 200, headers: { "content-type": "application/json" } },
      );
    });
    globalThis.fetch = fetchSpy;

    const res = await fetchLivePrometheusSnapshot();
    expect(res.ok).toBe(true);
    if (res.ok) {
      expect(res.data.targets.orderServiceUp).toBe(true);
      expect(res.data.targets.paymentServiceUp).toBe(true);
    }
    const [, init] = fetchSpy.mock.calls[0]!;
    expect(init?.method).toBe("GET");
    expect(init?.redirect).toBe("error");
    expect(init?.cache).toBe("no-store");
  });
});
