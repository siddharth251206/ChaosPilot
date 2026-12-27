import type { NullableDurationMS, NullableTimestamp } from "./types";

export function formatUtcShort(iso: string | null | undefined): string {
  if (!iso) return "Unavailable";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toISOString().replace("T", " ").replace(/(\.\d{3})\d*Z$/, "$1Z");
}

export function formatTimeAxis(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toISOString().slice(11, 19);
}

export function formatDurationMs(d: NullableDurationMS | null | undefined): string {
  if (!d || d.value_ms === null || d.value_ms === undefined || !Number.isFinite(d.value_ms)) {
    return "Unavailable";
  }
  if (d.value_ms >= 10_000) {
    return `${(d.value_ms / 1000).toFixed(2)} s`;
  }
  if (d.value_ms >= 1_000) {
    return `${(d.value_ms / 1000).toFixed(3)} s`;
  }
  return `${d.value_ms.toFixed(d.value_ms < 10 ? 2 : 1)} ms`;
}

export function formatRawMs(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return "Unavailable";
  return ms >= 1000 ? `${(ms / 1000).toFixed(3)} s` : `${ms.toFixed(1)} ms`;
}

export function formatTimestampNullable(t: NullableTimestamp | null | undefined): string {
  if (!t || !t.value) return "Unavailable";
  return formatUtcShort(t.value);
}

export function formatNumber(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n)) return "Unavailable";
  return new Intl.NumberFormat("en-US").format(n);
}

export function shortenId(id: string | null | undefined, head = 12, tail = 6): string {
  if (!id) return "—";
  if (id.length <= head + tail + 3) return id;
  return `${id.slice(0, head)}…${id.slice(-tail)}`;
}

export function reasonLabel(reason: string | null | undefined): string {
  if (!reason) return "reason not recorded";
  return reason.replaceAll("_", " ");
}

export function statusTone(status: string): "emerald" | "amber" | "crimson" | "cyan" | "violet" | "slate" {
  switch (status.toUpperCase()) {
    case "RESOLVED":
    case "COMPLETED":
    case "VERIFIED_RECOVERED":
    case "ALLOW":
    case "VALID":
    case "READY":
    case "CONFIRMED_REMOVED":
      return "emerald";
    case "OPEN":
    case "INVESTIGATING":
    case "RECOVERY_PENDING":
    case "RECOVERING":
    case "VERIFYING":
    case "IN_PROGRESS":
    case "PENDING":
    case "PARTIAL":
    case "REQUIRE_APPROVAL":
      return "amber";
    case "ESCALATED":
    case "FAILED":
    case "DENY":
    case "TIMED_OUT":
    case "VERIFICATION_FAILED":
    case "UNCERTAIN":
      return "crimson";
    case "RUNNING":
    case "DISPATCHED":
    case "AUTOMATIC":
      return "cyan";
    case "MANUAL":
    case "SUPPORTED_HYPOTHESIS":
      return "violet";
    default:
      return "slate";
  }
}
