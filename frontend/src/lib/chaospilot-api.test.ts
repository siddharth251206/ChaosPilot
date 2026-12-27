import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("server-only", () => ({}));

import { fetchReadiness, getValidatedApiBaseUrl } from "./chaospilot-api";

describe("chaospilot-api loopback & redirect safety", () => {
  const originalUrl = process.env.CHAOSPILOT_API_URL;
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    delete process.env.CHAOSPILOT_API_URL;
  });

  afterEach(() => {
    if (originalUrl === undefined) {
      delete process.env.CHAOSPILOT_API_URL;
    } else {
      process.env.CHAOSPILOT_API_URL = originalUrl;
    }
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it("allows loopback http(s) origins and normalizes trailing slash", () => {
    expect(getValidatedApiBaseUrl()).toBe("http://127.0.0.1:8080");

    process.env.CHAOSPILOT_API_URL = "http://localhost:8080/";
    expect(getValidatedApiBaseUrl()).toBe("http://localhost:8080");

    process.env.CHAOSPILOT_API_URL = "https://[::1]:8443";
    expect(getValidatedApiBaseUrl()).toBe("https://[::1]:8443");
  });

  it("rejects external hosts, non-http schemes, embedded credentials, paths, queries, and fragments", () => {
    const rejected: Array<[string, RegExp]> = [
      ["not-a-url", /Invalid CHAOSPILOT_API_URL/],
      ["ftp://127.0.0.1:8080", /must use http or https/],
      ["http://example.com:8080", /loopback hosts only/],
      ["http://127.0.0.2:8080", /loopback hosts only/],
      ["http://169.254.169.254", /loopback hosts only/],
      ["http://user:secret@127.0.0.1:8080", /embedded credentials/],
      ["http://127.0.0.1:8080/api", /without path, query, or fragment/],
      ["http://127.0.0.1:8080?x=1", /without path, query, or fragment/],
      ["http://127.0.0.1:8080#frag", /without path, query, or fragment/],
    ];

    for (const [candidate, pattern] of rejected) {
      process.env.CHAOSPILOT_API_URL = candidate;
      expect(() => getValidatedApiBaseUrl()).toThrow(pattern);
    }
  });

  it("does not echo raw invalid URL or secrets in error messages", () => {
    process.env.CHAOSPILOT_API_URL = "http://admin:supersecret@invalid host";
    expect(() => getValidatedApiBaseUrl()).toThrow(/^Invalid CHAOSPILOT_API_URL: expected a loopback http\(s\) origin\.$/);
  });

  it("enforces read-only GET, cache no-store, and redirect error on fetch", async () => {
    const fetchSpy = vi.fn<typeof fetch>(async () => {
      return new Response(JSON.stringify({ status: "ready" }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    });
    globalThis.fetch = fetchSpy;

    const result = await fetchReadiness();
    expect(result).toEqual({ ok: true, data: { status: "ready" } });
    expect(fetchSpy).toHaveBeenCalledTimes(1);

    const [url, init] = fetchSpy.mock.calls[0]!;
    expect(String(url)).toBe("http://127.0.0.1:8080/readyz");
    expect(init?.method).toBe("GET");
    expect(init?.cache).toBe("no-store");
    expect(init?.redirect).toBe("error");
    expect(init?.headers).toEqual({ Accept: "application/json" });
  });

  it("fails closed when fetch rejects an unexpected redirect", async () => {
    const fetchSpy = vi.fn(async () => {
      throw new TypeError("fetch failed: unexpected redirect");
    });
    globalThis.fetch = fetchSpy as typeof fetch;

    const result = await fetchReadiness();
    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(result.kind).toBe("disconnected");
      expect(result.message).toMatch(/redirect/i);
    }
  });
});
