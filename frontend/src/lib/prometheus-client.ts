import "server-only";

import type { ApiResult } from "./types";

const LOCAL_HOSTS = new Set(["127.0.0.1", "localhost", "::1"]);
const DEFAULT_PROMETHEUS_URL = "http://127.0.0.1:9090";
const REQUEST_TIMEOUT_MS = 5_000;
const RANGE_WINDOW_SECONDS = 15 * 60;
const RANGE_STEP_SECONDS = 30;

/**
 * Strictly allowlisted read-only PromQL catalog.
 * Clients can NEVER supply custom PromQL expressions, labels, or time windows.
 * Queries match services/api/internal/telemetry/collector.go conventions.
 */
export const ALLOWLISTED_PROMQL = {
  order_up: 'up{job="order-service"}',
  payment_up: 'up{job="payment-service"}',
  order_rps: 'sum(rate(http_requests_total{job="order-service"}[60s]))',
  payment_rps: 'sum(rate(http_requests_total{job="payment-service"}[60s]))',
  order_5xx_ratio:
    '(sum(rate(http_requests_total{job="order-service",code=~"5.."}[60s])) or vector(0)) / clamp_min(sum(rate(http_requests_total{job="order-service"}[60s])), 1e-9)',
  order_p95:
    'histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{job="order-service"}[60s])))',
  payment_p95:
    'histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{job="payment-service"}[60s])))',
  dep_p95:
    'histogram_quantile(0.95, sum by (le) (rate(dependency_request_duration_seconds_bucket{job="order-service",dependency="payment-service"}[60s])))',
  dep_success_rate:
    'sum(rate(dependency_requests_total{job="order-service",dependency="payment-service",outcome="success"}[60s]))',
  dep_timeout_rate:
    'sum(rate(dependency_requests_total{job="order-service",dependency="payment-service",outcome="timeout"}[60s]))',
  dep_transport_error_rate:
    'sum(rate(dependency_requests_total{job="order-service",dependency="payment-service",outcome="transport_error"}[60s]))',
} as const;

export type AllowlistedQueryId = keyof typeof ALLOWLISTED_PROMQL;

export interface LiveSeriesPoint {
  ts: string;
  value: number | null;
}

export interface LivePrometheusSnapshot {
  collectedAt: string;
  windowSeconds: number;
  stepSeconds: number;
  targets: {
    orderServiceUp: boolean | null;
    paymentServiceUp: boolean | null;
  };
  instant: Record<AllowlistedQueryId, number | null>;
  series: {
    orderP95: LiveSeriesPoint[];
    paymentP95: LiveSeriesPoint[];
    depP95: LiveSeriesPoint[];
    orderRps: LiveSeriesPoint[];
    order5xxPct: LiveSeriesPoint[];
  };
  queryErrors: number;
}

export function getValidatedPrometheusBaseUrl(): string {
  const raw = (process.env.CHAOSPILOT_PROMETHEUS_URL ?? DEFAULT_PROMETHEUS_URL).trim();
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error("Invalid CHAOSPILOT_PROMETHEUS_URL: expected a loopback http(s) origin.");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error(`CHAOSPILOT_PROMETHEUS_URL must use http or https (got ${parsed.protocol})`);
  }
  if (parsed.username !== "" || parsed.password !== "") {
    throw new Error("CHAOSPILOT_PROMETHEUS_URL must not contain embedded credentials.");
  }
  if (parsed.pathname !== "/" || parsed.search !== "" || parsed.hash !== "") {
    throw new Error("CHAOSPILOT_PROMETHEUS_URL must be an origin without path, query, or fragment.");
  }
  const host = parsed.hostname.replace(/^\[|\]$/g, "").toLowerCase();
  if (!LOCAL_HOSTS.has(host)) {
    throw new Error("CHAOSPILOT_PROMETHEUS_URL is restricted to loopback hosts only.");
  }
  return parsed.origin;
}

interface PromInstantResponse {
  status: "success" | "error";
  data?: {
    resultType: string;
    result: Array<{ metric: Record<string, string>; value: [number, string] }>;
  };
}

interface PromRangeResponse {
  status: "success" | "error";
  data?: {
    resultType: string;
    result: Array<{ metric: Record<string, string>; values: Array<[number, string]> }>;
  };
}

function parseFinite(raw: string | undefined): number | null {
  if (raw === undefined) return null;
  const num = Number(raw);
  return Number.isFinite(num) ? num : null;
}

async function promGet<T>(baseUrl: string, pathname: string, params: URLSearchParams): Promise<ApiResult<T>> {
  const target = new URL(`${pathname}?${params.toString()}`, baseUrl);
  if (target.origin !== baseUrl) {
    return { ok: false, kind: "error", message: "Prometheus request resolved outside loopback origin." };
  }
  try {
    const res = await fetch(target, {
      method: "GET",
      cache: "no-store",
      redirect: "error",
      headers: { Accept: "application/json" },
      signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
    });
    if (!res.ok) {
      return { ok: false, kind: "error", status: res.status, message: `Prometheus returned HTTP ${res.status}.` };
    }
    const body = (await res.json()) as T;
    return { ok: true, data: body };
  } catch (err) {
    return {
      ok: false,
      kind: "disconnected",
      message: err instanceof Error ? err.message : "Unable to reach local Prometheus.",
    };
  }
}

async function queryInstant(baseUrl: string, id: AllowlistedQueryId): Promise<number | null> {
  const params = new URLSearchParams({ query: ALLOWLISTED_PROMQL[id] });
  const res = await promGet<PromInstantResponse>(baseUrl, "/api/v1/query", params);
  if (!res.ok || res.data.status !== "success" || !res.data.data?.result?.length) {
    return null;
  }
  return parseFinite(res.data.data.result[0]?.value?.[1]);
}

async function queryRange(
  baseUrl: string,
  id: AllowlistedQueryId,
  startSec: number,
  endSec: number,
): Promise<{ ok: boolean; points: LiveSeriesPoint[] }> {
  const params = new URLSearchParams({
    query: ALLOWLISTED_PROMQL[id],
    start: String(startSec),
    end: String(endSec),
    step: `${RANGE_STEP_SECONDS}s`,
  });
  const res = await promGet<PromRangeResponse>(baseUrl, "/api/v1/query_range", params);
  if (!res.ok || res.data.status !== "success") {
    return { ok: false, points: [] };
  }
  const values = res.data.data?.result?.[0]?.values ?? [];
  return {
    ok: true,
    points: values.map(([ts, raw]) => ({
      ts: new Date(ts * 1000).toISOString(),
      value: parseFinite(raw),
    })),
  };
}

export async function fetchLivePrometheusSnapshot(): Promise<ApiResult<LivePrometheusSnapshot>> {
  let baseUrl: string;
  try {
    baseUrl = getValidatedPrometheusBaseUrl();
  } catch (err) {
    return { ok: false, kind: "error", message: err instanceof Error ? err.message : "Invalid Prometheus URL." };
  }

  // Probe reachability with the allowlisted order_up query first so offline stacks fail fast.
  const probeParams = new URLSearchParams({ query: ALLOWLISTED_PROMQL.order_up });
  const probe = await promGet<PromInstantResponse>(baseUrl, "/api/v1/query", probeParams);
  if (!probe.ok) {
    return probe;
  }

  const endSec = Math.floor(Date.now() / 1000);
  const startSec = endSec - RANGE_WINDOW_SECONDS;
  const ids = Object.keys(ALLOWLISTED_PROMQL) as AllowlistedQueryId[];

  const [instantEntries, orderP95Range, paymentP95Range, depP95Range, orderRpsRange, order5xxRange] =
    await Promise.all([
      Promise.all(ids.map(async (id) => [id, await queryInstant(baseUrl, id)] as const)),
      queryRange(baseUrl, "order_p95", startSec, endSec),
      queryRange(baseUrl, "payment_p95", startSec, endSec),
      queryRange(baseUrl, "dep_p95", startSec, endSec),
      queryRange(baseUrl, "order_rps", startSec, endSec),
      queryRange(baseUrl, "order_5xx_ratio", startSec, endSec),
    ]);

  const instant = Object.fromEntries(instantEntries) as Record<AllowlistedQueryId, number | null>;
  const rangeOkFlags = [orderP95Range.ok, paymentP95Range.ok, depP95Range.ok, orderRpsRange.ok, order5xxRange.ok];
  const queryErrors = rangeOkFlags.filter((ok) => !ok).length;

  return {
    ok: true,
    data: {
      collectedAt: new Date(endSec * 1000).toISOString(),
      windowSeconds: RANGE_WINDOW_SECONDS,
      stepSeconds: RANGE_STEP_SECONDS,
      targets: {
        orderServiceUp: instant.order_up === null ? null : instant.order_up === 1,
        paymentServiceUp: instant.payment_up === null ? null : instant.payment_up === 1,
      },
      instant,
      series: {
        orderP95: orderP95Range.points,
        paymentP95: paymentP95Range.points,
        depP95: depP95Range.points,
        orderRps: orderRpsRange.points,
        order5xxPct: order5xxRange.points.map((pt) => ({
          ts: pt.ts,
          value: pt.value !== null ? pt.value * 100 : null,
        })),
      },
      queryErrors,
    },
  };
}
