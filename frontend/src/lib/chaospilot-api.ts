import "server-only";

import type {
  AnomaliesListResponse,
  ApiResult,
  EvidenceSnapshot,
  EventsListResponse,
  IncidentDetailResponse,
  IncidentsListResponse,
  InvestigationsListResponse,
  ReadyResponse,
  RecoveryActionDTO,
  RecoveryVerificationDetail,
  ReliabilityReport,
} from "./types";

const LOCAL_HOSTS = new Set(["127.0.0.1", "localhost", "::1"]);
const DEFAULT_API_URL = "http://127.0.0.1:8080";
const REQUEST_TIMEOUT_MS = 8_000;

export function getValidatedApiBaseUrl(): string {
  const raw = (process.env.CHAOSPILOT_API_URL ?? DEFAULT_API_URL).trim();
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error("Invalid CHAOSPILOT_API_URL: expected a loopback http(s) origin.");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error(`CHAOSPILOT_API_URL must use http or https (got ${parsed.protocol})`);
  }
  if (parsed.username !== "" || parsed.password !== "") {
    throw new Error("CHAOSPILOT_API_URL must not contain embedded credentials.");
  }
  if (parsed.pathname !== "/" || parsed.search !== "" || parsed.hash !== "") {
    throw new Error("CHAOSPILOT_API_URL must be an origin without path, query, or fragment.");
  }
  const host = parsed.hostname.replace(/^\[|\]$/g, "").toLowerCase();
  if (!LOCAL_HOSTS.has(host)) {
    throw new Error("CHAOSPILOT_API_URL is restricted to loopback hosts only.");
  }
  return parsed.origin;
}

function buildSafeLoopbackUrl(baseUrl: string, path: string): URL {
  if (!path.startsWith("/") || path.startsWith("//") || path.includes("\\") || /[\u0000-\u001f\u007f]/.test(path)) {
    throw new Error("Invalid control-plane API path.");
  }
  const target = new URL(path, baseUrl);
  if (target.origin !== baseUrl) {
    throw new Error("Control-plane request resolved outside the validated loopback origin.");
  }
  return target;
}

async function getJson<T>(path: string): Promise<ApiResult<T>> {
  let targetUrl: URL;
  try {
    const baseUrl = getValidatedApiBaseUrl();
    targetUrl = buildSafeLoopbackUrl(baseUrl, path);
  } catch (err) {
    return { ok: false, kind: "error", message: err instanceof Error ? err.message : "Invalid API URL" };
  }

  try {
    const res = await fetch(targetUrl, {
      method: "GET",
      cache: "no-store",
      redirect: "error",
      headers: { Accept: "application/json" },
      signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
    });

    if (res.status === 404) {
      return { ok: false, kind: "not_found", status: 404, message: "Requested resource was not found." };
    }
    if (res.status === 503) {
      let msg = "Endpoint is currently disabled or unavailable.";
      try {
        const body = (await res.json()) as { message?: string };
        if (body?.message) msg = body.message;
      } catch {
        // ignore body parse failure
      }
      return { ok: false, kind: "disabled", status: 503, message: msg };
    }
    if (!res.ok) {
      let msg = `Control plane returned HTTP ${res.status}.`;
      try {
        const body = (await res.json()) as { message?: string };
        if (body?.message) msg = body.message;
      } catch {
        // ignore
      }
      return { ok: false, kind: "error", status: res.status, message: msg };
    }

    const data = (await res.json()) as T;
    return { ok: true, data };
  } catch (err) {
    const message =
      err instanceof Error ? err.message : "Unable to connect to ChaosPilot Go control plane.";
    return { ok: false, kind: "disconnected", message };
  }
}

export async function fetchReadiness(): Promise<ApiResult<ReadyResponse>> {
  return getJson<ReadyResponse>("/readyz");
}

export async function fetchIncidents(params?: {
  service?: string;
  status?: string;
  limit?: number;
  cursor?: string;
}): Promise<ApiResult<IncidentsListResponse>> {
  const qs = new URLSearchParams();
  qs.set("limit", String(Math.min(Math.max(params?.limit ?? 50, 1), 100)));
  if (params?.service) qs.set("service", params.service);
  if (params?.status) qs.set("status", params.status);
  if (params?.cursor) qs.set("cursor", params.cursor);
  return getJson<IncidentsListResponse>(`/api/v1/incidents?${qs.toString()}`);
}

export async function fetchIncident(incidentId: string): Promise<ApiResult<IncidentDetailResponse>> {
  return getJson<IncidentDetailResponse>(`/api/v1/incidents/${encodeURIComponent(incidentId)}`);
}

export async function fetchIncidentAnomalies(
  incidentId: string,
  params?: { limit?: number; cursor?: string },
): Promise<ApiResult<AnomaliesListResponse>> {
  const qs = new URLSearchParams();
  qs.set("limit", String(Math.min(Math.max(params?.limit ?? 50, 1), 100)));
  if (params?.cursor) qs.set("cursor", params.cursor);
  return getJson<AnomaliesListResponse>(`/api/v1/incidents/${encodeURIComponent(incidentId)}/anomalies?${qs.toString()}`);
}

export async function fetchIncidentEvents(
  incidentId: string,
  params?: { limit?: number; cursor?: string },
): Promise<ApiResult<EventsListResponse>> {
  const qs = new URLSearchParams();
  qs.set("limit", String(Math.min(Math.max(params?.limit ?? 50, 1), 100)));
  if (params?.cursor) qs.set("cursor", params.cursor);
  return getJson<EventsListResponse>(`/api/v1/incidents/${encodeURIComponent(incidentId)}/events?${qs.toString()}`);
}

export async function fetchEpisodeInvestigations(
  incidentId: string,
  openingEventId: string,
): Promise<ApiResult<InvestigationsListResponse>> {
  const qs = new URLSearchParams({ opening_event_id: openingEventId, limit: "50" });
  return getJson<InvestigationsListResponse>(
    `/api/v1/incidents/${encodeURIComponent(incidentId)}/investigations?${qs.toString()}`,
  );
}

export async function fetchEpisodeReliability(
  incidentId: string,
  openingEventId: string,
): Promise<ApiResult<ReliabilityReport>> {
  const qs = new URLSearchParams({ opening_event_id: openingEventId });
  return getJson<ReliabilityReport>(
    `/api/v1/incidents/${encodeURIComponent(incidentId)}/reliability?${qs.toString()}`,
  );
}

export async function fetchEpisodeEvidence(
  incidentId: string,
  openingEventId: string,
): Promise<ApiResult<EvidenceSnapshot>> {
  const qs = new URLSearchParams({ opening_event_id: openingEventId });
  return getJson<EvidenceSnapshot>(
    `/api/v1/incidents/${encodeURIComponent(incidentId)}/evidence?${qs.toString()}`,
  );
}

export async function fetchIncidentRecoveryActions(
  incidentId: string,
): Promise<ApiResult<{ incident_id: string; recovery_actions: RecoveryActionDTO[] }>> {
  return getJson<{ incident_id: string; recovery_actions: RecoveryActionDTO[] }>(
    `/api/v1/incidents/${encodeURIComponent(incidentId)}/recovery-actions`,
  );
}

export async function fetchRecoveryVerification(actionId: string): Promise<ApiResult<RecoveryVerificationDetail>> {
  return getJson<RecoveryVerificationDetail>(`/api/v1/recovery-actions/${encodeURIComponent(actionId)}/verification`);
}
