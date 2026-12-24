#!/usr/bin/env python3
"""ChaosPilot Reproducible Controlled Experiment Runner (Phase 10.4.1, v2.0).

Standard-library-only Python 3.12+ CLI that orchestrates exactly three
allowlisted fault-injection scenarios against the local ChaosPilot Docker
Compose + Toxiproxy stack by reusing scripts/ helpers and read-only HTTP APIs.

Allowlisted scenarios:
  - latency_1000ms  -> expected: (http_p95_latency)
  - timeout_3000ms  -> expected: (http_p95_latency, http_error_ratio_5xx)
  - disconnect      -> expected: (http_error_ratio_5xx)

Safety guarantees:
  - Safe dry-run by default; actual fault injection requires --execute.
  - Loopback-only local lab endpoints; refuses non-local hosts.
  - Never starts containers, alters budgets, enables recovery, or modifies .env.
  - Never duplicates detection or incident correlation logic.
  - Never calls broad fault-clear.sh; uses inspect-first targeted DELETE for
    latency/timeout toxics and identity-verified proxy re-enable for disconnect.
  - Refuses to overwrite existing evidence directories or follow symlinks.
  - Serializes runs via a local POSIX flock file (cannot block out-of-band edits).
  - Writes manifest.json atomically after every phase so failures stay recorded.
  - Strict per-trial metrics (schema_version 2.0): never alters archived v1.0
    summaries, never fabricates MTTD/MTTR averages, and never treats anomaly
    clearance as verified incident resolution.
"""

from __future__ import annotations

import argparse
import fcntl
import json
import math
import os
import re
import signal
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any, Protocol

RUNNER_VERSION = "2.0"
SUMMARY_SCHEMA_VERSION = "2.0"
LOCAL_HOSTS = frozenset({"127.0.0.1", "localhost", "::1"})
MANAGED_TOXIC_PREFIX = "chaospilot-"
REQUIRED_FALSE_FLAGS = (
    "CHAOSPILOT_AUTO_DISPATCH_ENABLED",
    "CHAOSPILOT_RECOVERY_ENABLED",
    "CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED",
)
OWNERSHIP_NOTE = "matching configuration alone cannot prove ownership against concurrent out-of-band modifications"
TOXIPROXY_CAS_NOTE = (
    "Toxiproxy API lacks atomic compare-and-swap (CAS); concurrent out-of-band "
    "modifications between GET inspection and DELETE/POST cannot be prevented."
)

# Exit codes (documented in scripts/README.md)
EXIT_OK = 0
EXIT_INVALID_ARGS = 2
EXIT_LOCKED = 10
EXIT_PREFLIGHT_FAILED = 11
EXIT_BASELINE_FAILED = 12
EXIT_INJECTION_FAILED = 13
EXIT_DETECTION_TIMEOUT = 14
EXIT_UNEXPECTED_ANOMALY = 15
EXIT_CLEARANCE_TIMEOUT = 16
EXIT_CLEANUP_FAILED = 17
EXIT_INTERRUPTED = 18
EXIT_INTERNAL_ERROR = 19
EXIT_OPERATOR_INTERVENTION = 20

SCENARIOS: dict[str, dict[str, Any]] = {
    "latency_1000ms": {
        "name": "latency_1000ms",
        "proxy": "payment-service",
        "mode": "latency",
        "toxic_name": "chaospilot-latency",
        "toxic_type": "latency",
        "stream": "downstream",
        "latency_ms": 1000,
        "jitter_ms": 0,
        "toxicity": "1.0",
        "expected_service": "order-service",
        "expected_rules": ["http_p95_latency"],
        "expected_fault_http_codes": [201],
    },
    "timeout_3000ms": {
        "name": "timeout_3000ms",
        "proxy": "payment-service",
        "mode": "timeout",
        "toxic_name": "chaospilot-latency",
        "toxic_type": "latency",
        "stream": "downstream",
        "latency_ms": 3000,
        "jitter_ms": 0,
        "toxicity": "1.0",
        "expected_service": "order-service",
        "expected_rules": ["http_p95_latency", "http_error_ratio_5xx"],
        "expected_fault_http_codes": [201, 504],
    },
    "disconnect": {
        "name": "disconnect",
        "proxy": "payment-service",
        "mode": "disconnect",
        "toxic_name": None,
        "toxic_type": None,
        "stream": None,
        "latency_ms": None,
        "jitter_ms": None,
        "toxicity": None,
        "expected_service": "order-service",
        "expected_rules": ["http_error_ratio_5xx"],
        "expected_fault_http_codes": [201, 502],
    },
}

PROMETHEUS_QUERIES: dict[str, str] = {
    "order_up": 'up{job="order-service"}',
    "payment_up": 'up{job="payment-service"}',
    "order_p95_latency_seconds": (
        'histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{job="order-service",route="/orders"}[1m])))'
    ),
    "payment_p95_latency_seconds": (
        'histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{job="payment-service",route="/payments"}[1m])))'
    ),
    "dependency_p95_latency_seconds": (
        'histogram_quantile(0.95, sum by (le) (rate(dependency_request_duration_seconds_bucket{job="order-service",dependency="payment-service"}[1m])))'
    ),
    "order_request_rate_rps": 'sum(rate(http_requests_total{job="order-service",route="/orders"}[1m]))',
    "order_5xx_ratio": (
        'sum(rate(http_requests_total{job="order-service",route="/orders",code=~"5.."}[1m]))'
        ' / clamp_min(sum(rate(http_requests_total{job="order-service",route="/orders"}[1m])), 1e-9)'
    ),
}

_SUMMARY_COUNTS_RE = re.compile(
    r"total=(\d+)\s+http_2xx=(\d+)\s+http_402=(\d+)\s+http_4xx_other=(\d+)\s+http_5xx=(\d+)\s+transport_errors=(\d+)"
)
_SUMMARY_TIMING_RE = re.compile(
    r"elapsed_s=([0-9.]+)\s+effective_rps=([0-9.]+)\s+latency_ms_min=(\S+)\s+latency_ms_avg=(\S+)\s+latency_ms_max=(\S+)"
)
_REQUEST_LINE_RE = re.compile(
    r"^(\S+)\s+seq=(\d+)\s+req_id=(\S+)\s+status=(\d+)\s+outcome=(\S+)\s+latency_ms=([0-9]+(?:\.[0-9]+)?)$"
)
_EXP_ID_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9._-]{2,80}$")


def get_scenario(name: str) -> dict[str, Any]:
    if name not in SCENARIOS:
        raise ValueError(f"unsupported scenario {name!r}; allowlisted scenarios: {sorted(SCENARIOS)}")
    sc = dict(SCENARIOS[name])
    sc["expected_rules"] = list(sc["expected_rules"])
    sc["expected_fault_http_codes"] = list(sc["expected_fault_http_codes"])
    return sc


def format_utc(dt: datetime) -> str:
    return dt.astimezone(UTC).isoformat().replace("+00:00", "Z")


def parse_utc(value: str | None) -> datetime | None:
    if not value:
        return None
    s = value.strip()
    if s.endswith("Z"):
        s = s[:-1] + "+00:00"
    try:
        dt = datetime.fromisoformat(s)
    except ValueError:
        return None
    if dt.tzinfo is None:
        return None
    return dt.astimezone(UTC)


def parse_utc_ns(value: str | None) -> int | None:
    """Parse RFC 3339 timestamps preserving full nanosecond precision."""
    if not value:
        return None
    s = value.strip()
    m = re.match(r"^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$", s)
    if not m:
        dt = parse_utc(value)
        if dt is None:
            return None
        return int(dt.timestamp()) * 1_000_000_000 + dt.microsecond * 1_000
    base, frac, tz = m.group(1), (m.group(2) or ""), m.group(3)
    tz_norm = "+00:00" if tz == "Z" else tz
    try:
        dt = datetime.fromisoformat(base + tz_norm)
    except ValueError:
        return None
    ns_frac = int((frac + "000000000")[:9])
    return int(dt.timestamp()) * 1_000_000_000 + ns_frac


def duration_ms(start: str | None, end: str | None, missing_reason: str) -> dict[str, Any]:
    s_ns = parse_utc_ns(start)
    e_ns = parse_utc_ns(end)
    if s_ns is None or e_ns is None:
        return {"value_ms": None, "unavailable_reason": missing_reason}
    delta_ns = e_ns - s_ns
    if delta_ns < 0:
        return {"value_ms": None, "unavailable_reason": "invalid_timestamp_ordering"}
    return {"value_ms": round(delta_ns / 1_000_000.0, 6)}


def parse_float_or_none(raw: str) -> float | None:
    if raw == "n/a":
        return None
    try:
        return float(raw)
    except ValueError:
        return None


def _parse_traffic_records(text: str) -> tuple[list[tuple[str, int, str, int, str, float]], int, int, bool]:
    valid_records: list[tuple[str, int, str, int, str, float]] = []
    seen_req_ids: set[str] = set()
    dup_req_ids = 0
    malformed_lines = 0
    terminated_seen = False
    in_summary_footer = False

    for raw_line in text.splitlines():
        line = raw_line.strip()
        if not line:
            continue
        if line == "--- Summary ---":
            in_summary_footer = True
            continue
        if in_summary_footer:
            continue
        if line == "Terminated":
            terminated_seen = True
            continue
        m = _REQUEST_LINE_RE.match(line)
        if not m:
            malformed_lines += 1
            continue
        ts_str, seq_s, req_id, code_s, outcome, lat_s = m.groups()
        if parse_utc_ns(ts_str) is None:
            malformed_lines += 1
            continue
        if req_id in seen_req_ids:
            dup_req_ids += 1
        seen_req_ids.add(req_id)
        valid_records.append((ts_str, int(seq_s), req_id, int(code_s), outcome, float(lat_s)))
    return valid_records, dup_req_ids, malformed_lines, terminated_seen


def parse_traffic_summary(text: str) -> dict[str, Any]:
    """Parse traffic log with explicit provenance and completeness guarantees."""
    if not text or not text.strip():
        return {
            "available": False,
            "provenance": "unavailable",
            "completeness": "unavailable",
            "unavailable_reason": "traffic_log_empty",
            "malformed_or_ignored_lines": 0,
            "duplicate_request_ids": 0,
            "terminated_marker_seen": False,
        }

    valid_records, dup_req_ids, malformed_lines, terminated_seen = _parse_traffic_records(text)
    counts = _SUMMARY_COUNTS_RE.search(text)
    timing = _SUMMARY_TIMING_RE.search(text)
    if counts:
        has_issues = malformed_lines > 0 or dup_req_ids > 0 or timing is None
        out: dict[str, Any] = {
            "available": True,
            "provenance": "script_summary",
            "completeness": "partial" if has_issues else "complete",
            "total": int(counts.group(1)),
            "http_2xx": int(counts.group(2)),
            "http_402": int(counts.group(3)),
            "http_4xx_other": int(counts.group(4)),
            "http_5xx": int(counts.group(5)),
            "transport_errors": int(counts.group(6)),
            "malformed_or_ignored_lines": malformed_lines,
            "duplicate_request_ids": dup_req_ids,
            "terminated_marker_seen": terminated_seen,
        }
        if valid_records:
            status_dist: dict[str, int] = {}
            for _, _, _, code, outcome, _ in valid_records:
                if not outcome.startswith(("transport_error", "unexpected_http_")):
                    key = str(code)
                    status_dist[key] = status_dist.get(key, 0) + 1
            out["http_status_counts"] = status_dist
        if timing:
            out.update(
                {
                    "elapsed_s": float(timing.group(1)),
                    "effective_rps": float(timing.group(2)),
                    "latency_ms_min": parse_float_or_none(timing.group(3)),
                    "latency_ms_avg": parse_float_or_none(timing.group(4)),
                    "latency_ms_max": parse_float_or_none(timing.group(5)),
                }
            )
        else:
            out["elapsed_s"] = None
            out["elapsed_s_unavailable_reason"] = "summary_timing_line_missing"
            out["effective_rps"] = None
            out["effective_rps_unavailable_reason"] = "summary_timing_line_missing"
        return out

    if not valid_records:
        return {
            "available": False,
            "provenance": "unavailable",
            "completeness": "unavailable",
            "unavailable_reason": "no_valid_traffic_records",
            "malformed_or_ignored_lines": malformed_lines,
            "duplicate_request_ids": dup_req_ids,
            "terminated_marker_seen": terminated_seen,
        }

    c_2xx = c_402 = c_4xx_other = c_5xx = c_transport = 0
    status_counts: dict[str, int] = {}
    http_latencies: list[float] = []
    record_ns: list[int] = []
    unique_ids: set[str] = set()
    for ts_str, _, req_id, code, outcome, lat_ms in valid_records:
        unique_ids.add(req_id)
        ns = parse_utc_ns(ts_str)
        if ns is not None:
            record_ns.append(ns)
        if outcome.startswith(("transport_error", "unexpected_http_")):
            c_transport += 1
        else:
            http_latencies.append(lat_ms)
            key = str(code)
            status_counts[key] = status_counts.get(key, 0) + 1
            if 200 <= code < 300:
                c_2xx += 1
            elif code == 402:
                c_402 += 1
            elif 400 <= code < 500:
                c_4xx_other += 1
            elif 500 <= code < 600:
                c_5xx += 1
            else:
                c_transport += 1

    est_rate: dict[str, Any] = {"value_rps": None, "unavailable_reason": "insufficient_timestamp_span"}
    if len(record_ns) >= 2:
        span_s = (max(record_ns) - min(record_ns)) / 1_000_000_000.0
        if span_s > 0:
            est_rate = {
                "value_rps": round(len(valid_records) / span_s, 3),
                "interval_start": valid_records[0][0],
                "interval_end": valid_records[-1][0],
                "interval_seconds": round(span_s, 3),
                "method": "observed_records_divided_by_first_to_last_record_timestamp_span_coarse",
            }

    return {
        "available": True,
        "provenance": "derived_from_records",
        "completeness": "partial",
        "unavailable_reason": "script_summary_footer_missing",
        "total": len(valid_records),
        "unique_request_ids": len(unique_ids),
        "duplicate_request_ids": dup_req_ids,
        "malformed_or_ignored_lines": malformed_lines,
        "terminated_marker_seen": terminated_seen,
        "http_2xx": c_2xx,
        "http_402": c_402,
        "http_4xx_other": c_4xx_other,
        "http_5xx": c_5xx,
        "transport_errors": c_transport,
        "http_status_counts": status_counts,
        "elapsed_s": None,
        "elapsed_s_unavailable_reason": "script_summary_missing_not_fabricated",
        "effective_rps": None,
        "effective_rps_unavailable_reason": "script_summary_missing_not_fabricated",
        "estimated_rate_from_record_timestamps": est_rate,
        "latency_ms_min": round(min(http_latencies), 2) if http_latencies else None,
        "latency_ms_avg": round(sum(http_latencies) / len(http_latencies), 2) if http_latencies else None,
        "latency_ms_max": round(max(http_latencies), 2) if http_latencies else None,
    }


def _empty_phase_bucket() -> dict[str, Any]:
    return {
        "total": 0,
        "http_2xx": 0,
        "http_5xx": 0,
        "transport_errors": 0,
        "expected_fault_responses": 0,
        "unexpected_responses": 0,
        "http_status_counts": {},
    }


def evaluate_traffic_by_phase(
    text: str,
    *,
    inject_begin_at: str | None,
    inject_end_at: str | None,
    clear_begin_at: str | None,
    clear_end_at: str | None,
    expected_fault_http_codes: list[int],
) -> dict[str, Any]:
    """Segment traffic.log records strictly using request initiation + duration intervals.

    In generate-traffic.sh, `ts` is captured at request INITIATION with whole-second
    granularity before curl runs for `latency_ms`. Each record therefore spans:
      start_min = ts_s * 1e9
      start_max = ts_s * 1e9 + 999_999_999
      end_max   = start_max + latency_ms * 1e6

    A record is placed in baseline/fault/post_fault ONLY when its entire possible
    execution interval lies strictly within that phase; any overlap with injection
    or removal windows is classified under `ambiguous_boundary`.
    """
    if not text or not text.strip():
        return {"available": False, "unavailable_reason": "traffic_log_empty"}

    ib_ns = parse_utc_ns(inject_begin_at)
    ie_ns = parse_utc_ns(inject_end_at)
    cb_ns = parse_utc_ns(clear_begin_at)
    ce_ns = parse_utc_ns(clear_end_at)
    if ib_ns is None or ie_ns is None:
        return {"available": False, "unavailable_reason": "injection_timestamps_unavailable"}

    allowed_fault_codes = set(expected_fault_http_codes)
    valid_records, _, _, _ = _parse_traffic_records(text)
    if not valid_records:
        return {"available": False, "unavailable_reason": "no_valid_traffic_records"}

    buckets = {
        "baseline": _empty_phase_bucket(),
        "fault": _empty_phase_bucket(),
        "post_fault": _empty_phase_bucket(),
        "ambiguous_boundary": _empty_phase_bucket(),
    }

    for ts_str, _, _, code, outcome, lat_ms in valid_records:
        ts_ns = parse_utc_ns(ts_str)
        if ts_ns is None:
            continue
        start_min = (ts_ns // 1_000_000_000) * 1_000_000_000
        start_max = start_min + 999_999_999
        lat_ns = round(lat_ms * 1_000_000.0)
        end_max = start_max + max(0, lat_ns)

        if end_max < ib_ns:
            phase = "baseline"
        elif start_min > ie_ns and (cb_ns is None or end_max < cb_ns):
            phase = "fault"
        elif ce_ns is not None and start_min > ce_ns:
            phase = "post_fault"
        else:
            phase = "ambiguous_boundary"

        b = buckets[phase]
        b["total"] += 1
        is_transport = outcome.startswith(("transport_error", "unexpected_http_"))
        if is_transport:
            b["transport_errors"] += 1
            b["unexpected_responses"] += 1
        else:
            k = str(code)
            b["http_status_counts"][k] = b["http_status_counts"].get(k, 0) + 1
            if 200 <= code < 300:
                b["http_2xx"] += 1
            elif 500 <= code < 600:
                b["http_5xx"] += 1
            if phase == "fault":
                if code in allowed_fault_codes:
                    b["expected_fault_responses"] += 1
                else:
                    b["unexpected_responses"] += 1
            elif phase in ("baseline", "post_fault") and code not in (200, 201):
                b["unexpected_responses"] += 1

    return {
        "available": True,
        "timestamp_granularity": "whole_second",
        "timestamp_semantics": "request_initiation_whole_second_plus_latency_ms",
        "expected_fault_http_codes": sorted(allowed_fault_codes),
        "boundaries_utc": {
            "fault_inject_begin_at": inject_begin_at,
            "fault_inject_end_at": inject_end_at,
            "fault_clear_begin_at": clear_begin_at,
            "fault_clear_end_at": clear_end_at,
        },
        "phases": buckets,
        "note": (
            "Each request spans [ts_floor, ts_floor+999.999999ms+latency_ms]; any request "
            "whose possible interval overlaps injection or removal boundaries is placed in ambiguous_boundary."
        ),
    }


def validate_local_url(label: str, url: str) -> str:
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme not in ("http", "https"):
        raise ValueError(f"{label} must use http or https scheme (got {url!r})")
    host = (parsed.hostname or "").lower()
    if host not in LOCAL_HOSTS:
        raise ValueError(f"{label} must target a local loopback host {sorted(LOCAL_HOSTS)} (got {host!r})")
    if parsed.query or parsed.fragment:
        raise ValueError(f"{label} must not contain query or fragment components")
    return url.rstrip("/")


def atomic_write_json(path: Path, data: Any) -> None:
    tmp = path.with_suffix(path.suffix + ".tmp")
    encoded = json.dumps(data, indent=2, sort_keys=False) + "\n"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write(encoded)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)


@dataclass(frozen=True)
class CommandResult:
    returncode: int
    stdout: str
    stderr: str
    timed_out: bool = False


class Clock(Protocol):
    def now_utc(self) -> datetime: ...
    def monotonic(self) -> float: ...
    def sleep(self, seconds: float) -> None: ...


class HttpClient(Protocol):
    def get_json(self, url: str, timeout_s: float) -> tuple[int, Any]: ...
    def delete(self, url: str, timeout_s: float) -> tuple[int, str]: ...
    def post_json(self, url: str, payload: dict[str, Any], timeout_s: float) -> tuple[int, str]: ...


class TrafficProcess(Protocol):
    @property
    def pid(self) -> int: ...
    def poll(self) -> int | None: ...
    def terminate(self) -> None: ...
    def kill(self) -> None: ...
    def wait(self, timeout_s: float) -> int | None: ...


class CommandRunner(Protocol):
    def run(self, argv: list[str], timeout_s: float) -> CommandResult: ...
    def start_traffic(self, argv: list[str], log_path: Path) -> TrafficProcess: ...


class LockHandle(Protocol):
    def release(self) -> None: ...


class LockManager(Protocol):
    def acquire(self, path: Path) -> LockHandle: ...


class LockError(RuntimeError):
    pass


class SystemClock:
    def now_utc(self) -> datetime:
        return datetime.now(UTC)

    def monotonic(self) -> float:
        return time.monotonic()

    def sleep(self, seconds: float) -> None:
        if seconds > 0:
            time.sleep(seconds)


class UrllibHttpClient:
    def get_json(self, url: str, timeout_s: float) -> tuple[int, Any]:
        req = urllib.request.Request(url, method="GET")
        try:
            with urllib.request.urlopen(req, timeout=timeout_s) as resp:
                raw = resp.read().decode("utf-8", errors="replace")
                return resp.status, json.loads(raw) if raw else None
        except urllib.error.HTTPError as exc:
            raw = exc.read().decode("utf-8", errors="replace")
            try:
                body = json.loads(raw) if raw else None
            except json.JSONDecodeError:
                body = {"raw": raw}
            return exc.code, body

    def delete(self, url: str, timeout_s: float) -> tuple[int, str]:
        req = urllib.request.Request(url, method="DELETE")
        try:
            with urllib.request.urlopen(req, timeout=timeout_s) as resp:
                return resp.status, resp.read().decode("utf-8", errors="replace")
        except urllib.error.HTTPError as exc:
            return exc.code, exc.read().decode("utf-8", errors="replace")

    def post_json(self, url: str, payload: dict[str, Any], timeout_s: float) -> tuple[int, str]:
        body = json.dumps(payload).encode("utf-8")
        req = urllib.request.Request(url, data=body, method="POST", headers={"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=timeout_s) as resp:
                return resp.status, resp.read().decode("utf-8", errors="replace")
        except urllib.error.HTTPError as exc:
            return exc.code, exc.read().decode("utf-8", errors="replace")


class _SubprocessTrafficHandle:
    """Manages a traffic generator in its own POSIX process group (start_new_session=True)."""

    def __init__(self, proc: subprocess.Popen[bytes], log_file: Any) -> None:
        self._proc = proc
        self._log_file = log_file

    @property
    def pid(self) -> int:
        return self._proc.pid

    def poll(self) -> int | None:
        return self._proc.poll()

    def terminate(self) -> None:
        if self._proc.poll() is None:
            try:
                os.killpg(self._proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass

    def kill(self) -> None:
        if self._proc.poll() is None:
            try:
                os.killpg(self._proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass

    def wait(self, timeout_s: float) -> int | None:
        try:
            return self._proc.wait(timeout=timeout_s)
        except subprocess.TimeoutExpired:
            return None
        finally:
            if self._proc.poll() is not None and not self._log_file.closed:
                self._log_file.flush()
                self._log_file.close()


class SubprocessCommandRunner:
    def run(self, argv: list[str], timeout_s: float) -> CommandResult:
        try:
            proc = subprocess.run(argv, capture_output=True, text=True, timeout=timeout_s, check=False)
            return CommandResult(proc.returncode, proc.stdout, proc.stderr, timed_out=False)
        except subprocess.TimeoutExpired as exc:
            out = exc.stdout.decode("utf-8", errors="replace") if isinstance(exc.stdout, bytes) else (exc.stdout or "")
            err = exc.stderr.decode("utf-8", errors="replace") if isinstance(exc.stderr, bytes) else (exc.stderr or "")
            return CommandResult(124, out, err + "\ncommand timed out", timed_out=True)

    def start_traffic(self, argv: list[str], log_path: Path) -> TrafficProcess:
        log_file = open(log_path, "w", encoding="utf-8", buffering=1)  # noqa: SIM115
        try:
            proc = subprocess.Popen(argv, stdout=log_file, stderr=subprocess.STDOUT, start_new_session=True)
        except Exception:
            log_file.close()
            raise
        return _SubprocessTrafficHandle(proc, log_file)


class _FlockHandle:
    def __init__(self, fd: int) -> None:
        self._fd = fd
        self._closed = False

    def release(self) -> None:
        if not self._closed:
            self._closed = True
            try:
                fcntl.flock(self._fd, fcntl.LOCK_UN)
            finally:
                os.close(self._fd)


class FlockLockManager:
    def acquire(self, path: Path) -> LockHandle:
        path.parent.mkdir(parents=True, exist_ok=True)
        fd = os.open(str(path), os.O_CREAT | os.O_RDWR, 0o600)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as exc:
            os.close(fd)
            raise LockError(f"another experiment runner holds lock {path}") from exc
        os.ftruncate(fd, 0)
        os.write(fd, f"{os.getpid()}\n".encode("ascii"))
        return _FlockHandle(fd)


@dataclass
class RunnerConfig:
    repo_root: Path
    evidence_root: Path
    scenario_name: str = "latency_1000ms"
    experiment_id: str | None = None
    execute: bool = False
    api_url: str = "http://127.0.0.1:8080"
    prometheus_url: str = "http://127.0.0.1:9090"
    toxiproxy_url: str = "http://127.0.0.1:8474"
    order_url: str = "http://127.0.0.1:8081/orders"
    api_container: str = "chaospilot-chaospilot-api-1"
    lock_path: Path = field(default_factory=lambda: Path.home() / "chaospilot-evidence" / ".experiment-runner.lock")
    baseline_duration_s: float = 70.0
    baseline_min_requests: int = 20
    detection_timeout_s: float = 90.0
    clearance_timeout_s: float = 120.0
    poll_interval_s: float = 5.0
    traffic_interval_s: float = 0.5
    traffic_max_duration_s: int = 600
    http_timeout_s: float = 5.0
    command_timeout_s: float = 15.0
    scenario: dict[str, Any] = field(default_factory=dict)

    def __post_init__(self) -> None:
        if not self.scenario:
            self.scenario = get_scenario(self.scenario_name)
        else:
            self.scenario_name = str(self.scenario.get("name", self.scenario_name))

    def validate(self) -> None:
        self.api_url = validate_local_url("api_url", self.api_url)
        self.prometheus_url = validate_local_url("prometheus_url", self.prometheus_url)
        self.toxiproxy_url = validate_local_url("toxiproxy_url", self.toxiproxy_url)
        self.order_url = validate_local_url("order_url", self.order_url)
        if self.experiment_id is not None:
            if (
                not _EXP_ID_RE.match(self.experiment_id)
                or ".." in self.experiment_id
                or self.experiment_id.endswith(".")
                or "/" in self.experiment_id
                or "\\" in self.experiment_id
                or "\x00" in self.experiment_id
            ):
                raise ValueError(f"invalid experiment_id {self.experiment_id!r}")
            root_resolved = self.evidence_root.resolve()
            candidate = (root_resolved / self.experiment_id).resolve()
            if candidate.parent != root_resolved or candidate == root_resolved:
                raise ValueError(f"experiment_id {self.experiment_id!r} escapes evidence_root")
        expected = get_scenario(self.scenario_name)
        if self.scenario != expected:
            raise ValueError(f"scenario config for {self.scenario_name!r} does not match allowlisted definition")
        for label, val in (
            ("baseline_duration_s", self.baseline_duration_s),
            ("detection_timeout_s", self.detection_timeout_s),
            ("clearance_timeout_s", self.clearance_timeout_s),
            ("poll_interval_s", self.poll_interval_s),
            ("http_timeout_s", self.http_timeout_s),
            ("command_timeout_s", self.command_timeout_s),
        ):
            if not math.isfinite(val) or val <= 0:
                raise ValueError(f"{label} must be finite and positive")
        if self.baseline_min_requests < 1:
            raise ValueError("baseline_min_requests must be >= 1")
        if self.traffic_max_duration_s < 1 or self.traffic_max_duration_s > 3600:
            raise ValueError("traffic_max_duration_s must be in [1, 3600]")


@dataclass
class RunnerDeps:
    clock: Clock = field(default_factory=SystemClock)
    http: HttpClient = field(default_factory=UrllibHttpClient)
    commands: CommandRunner = field(default_factory=SubprocessCommandRunner)
    lock: LockManager = field(default_factory=FlockLockManager)


class ExperimentRunnerError(RuntimeError):
    def __init__(self, exit_code: int, classification: str, message: str) -> None:
        super().__init__(message)
        self.exit_code = exit_code
        self.classification = classification


class ExperimentRunner:
    def __init__(self, cfg: RunnerConfig, deps: RunnerDeps | None = None) -> None:
        self.cfg = cfg
        self.deps = deps or RunnerDeps()
        self.interrupted_signal: str | None = None
        self._manifest: dict[str, Any] = {}
        self._exp_dir: Path | None = None
        self._timeline_path: Path | None = None
        self._traffic_proc: TrafficProcess | None = None
        self._traffic_log_path: Path | None = None
        self._initial_proxy: dict[str, Any] | None = None
        self._injection_attempted = False
        self._injection_confirmed = False
        self._injection_ambiguous = False
        self._cleanup_completed = False
        self._fault_clear_end_at: str | None = None
        self._detected_episodes: dict[str, dict[str, Any]] = {}
        self._missing_expected_rules: list[str] = list(cfg.scenario.get("expected_rules", []))
        self._unexpected_anomalies: list[dict[str, Any]] = []
        self._duplicate_anomalies: list[dict[str, Any]] = []

    def request_stop(self, signum: int) -> None:
        try:
            name = signal.Signals(signum).name
        except ValueError:
            name = f"SIG{signum}"
        self.interrupted_signal = name

    def _scripts_dir(self) -> Path:
        return self.cfg.repo_root / "scripts"

    def _now_iso(self) -> str:
        return format_utc(self.deps.clock.now_utc())

    def _event(self, phase: str, event: str, **details: Any) -> None:
        entry = {"ts": self._now_iso(), "phase": phase, "event": event, **details}
        if self._timeline_path is not None:
            with open(self._timeline_path, "a", encoding="utf-8") as f:
                f.write(json.dumps(entry) + "\n")

    def _save_manifest(self) -> None:
        if self._exp_dir is not None:
            self._manifest["updated_at"] = self._now_iso()
            atomic_write_json(self._exp_dir / "manifest.json", self._manifest)

    def _check_interrupted(self) -> None:
        if self.interrupted_signal is not None:
            raise ExperimentRunnerError(
                EXIT_INTERRUPTED,
                "INTERRUPTED",
                f"received {self.interrupted_signal}; running best-effort cleanup",
            )

    def _default_exp_id(self) -> str:
        slug = self.cfg.scenario["name"].replace("_", "-")
        return f"exp-{slug}-{self.deps.clock.now_utc().strftime('%Y%m%dT%H%M%SZ')}"

    def build_plan(self) -> dict[str, Any]:
        exp_id = self.cfg.experiment_id or self._default_exp_id()
        sc = self.cfg.scenario
        cleanup_step = (
            "restore_proxy_and_verify (inspect state, verify exact name/listen/upstream & zero toxics of any kind, POST enabled=true; never broad fault-clear.sh)"
            if sc["mode"] == "disconnect"
            else f"remove_fault_and_verify (inspect state, validate exact {sc['toxic_name']} spec, DELETE only {sc['toxic_name']}; never broad fault-clear.sh or --enable-proxy)"
        )
        return {
            "mode": "dry_run",
            "runner_version": RUNNER_VERSION,
            "summary_schema_version": SUMMARY_SCHEMA_VERSION,
            "experiment_id": exp_id,
            "evidence_dir": str(self.cfg.evidence_root / exp_id),
            "lock_path": str(self.cfg.lock_path),
            "scenario": sc,
            "endpoints": {
                "api_url": self.cfg.api_url,
                "prometheus_url": self.cfg.prometheus_url,
                "toxiproxy_url": self.cfg.toxiproxy_url,
                "order_url": self.cfg.order_url,
            },
            "timings": {
                "baseline_duration_s": self.cfg.baseline_duration_s,
                "baseline_min_requests": self.cfg.baseline_min_requests,
                "detection_timeout_s": self.cfg.detection_timeout_s,
                "clearance_timeout_s": self.cfg.clearance_timeout_s,
                "poll_interval_s": self.cfg.poll_interval_s,
                "traffic_interval_s": self.cfg.traffic_interval_s,
                "traffic_max_duration_s": self.cfg.traffic_max_duration_s,
            },
            "steps": [
                "acquire_flock",
                "preflight (readyz, prometheus targets, capture initial proxy identity & verify enabled/clean, safety flags false, 0 active anomalies)",
                "init_evidence_dir (exclusive mkdir, git commit, initial manifest)",
                "healthy_baseline (start generate-traffic.sh, require healthy traffic & 0 new anomalies)",
                f"inject_fault (fault-inject.sh {sc['mode']})",
                f"await_detection (keep fault active until ALL expected rules open: {sc['expected_rules']})",
                cleanup_step,
                "await_clearance (track clearance independently for each detected episode)",
                "stop_owned_traffic_and_capture_evidence (per-episode reliability reports, prometheus range exports, bounded API logs, phase traffic analysis, v2.0 summary.json)",
            ],
            "note": "Dry-run performs zero mutations, creates no directories, and sends no traffic. Pass --execute to run.",
        }

    def run(self) -> tuple[int, dict[str, Any]]:
        self.cfg.validate()
        if not self.cfg.execute:
            return EXIT_OK, self.build_plan()

        try:
            lock_handle = self.deps.lock.acquire(self.cfg.lock_path)
        except LockError as exc:
            return EXIT_LOCKED, {"status": "LOCKED", "error": str(exc)}

        exit_code = EXIT_OK
        classification = "COMPLETED"
        error_msg: str | None = None
        exp_id = self.cfg.experiment_id or self._default_exp_id()

        try:
            preflight = self._preflight()
            self._initial_proxy = preflight["proxy_initial"]
            self._init_evidence(exp_id, preflight)

            known_openings: set[str] = set(preflight["known_opening_event_ids"])
            self._manifest["baseline_known_opening_count"] = len(known_openings)
            self._save_manifest()

            baseline_info = self._run_baseline(known_openings)
            self._manifest["phases"]["baseline"] = baseline_info
            self._save_manifest()

            fault_info = self._inject_fault()
            self._manifest["phases"]["injection"] = fault_info
            self._save_manifest()

            detection_info = self._await_detection(known_openings)
            self._manifest["phases"]["detection"] = detection_info
            self._sync_episode_fields()
            self._save_manifest()

            for ep in self._detected_episodes.values():
                self._capture_reliability_report(
                    ep["incident_id"], ep["opening_event_id"], f"reliability-at-detection-{ep['rule_id']}.json"
                )

            cleanup_info = self._cleanup_fault(phase_label="fault_removal")
            self._manifest["phases"]["cleanup"] = cleanup_info
            self._save_manifest()
            if not cleanup_info["verified_clean"]:
                if cleanup_info.get("operator_intervention_required"):
                    raise ExperimentRunnerError(
                        EXIT_OPERATOR_INTERVENTION,
                        "OPERATOR_INTERVENTION_REQUIRED",
                        cleanup_info.get("reason") or "cleanup refused or unverified; operator intervention required",
                    )
                raise ExperimentRunnerError(
                    EXIT_CLEANUP_FAILED,
                    "CLEANUP_FAILED",
                    "managed fault cleanup could not be verified clean; do not assume environment is safe",
                )

            all_seen = known_openings | {ep["opening_event_id"] for ep in self._detected_episodes.values()}
            all_seen |= {a["opening_event_id"] for a in self._unexpected_anomalies if a.get("opening_event_id")}
            all_seen |= {a["opening_event_id"] for a in self._duplicate_anomalies if a.get("opening_event_id")}
            clearance_info = self._await_clearance(all_seen)
            self._manifest["phases"]["clearance"] = clearance_info
            self._sync_episode_fields()
            self._save_manifest()

        except ExperimentRunnerError as exc:
            exit_code = exc.exit_code
            classification = exc.classification
            error_msg = str(exc)
            if self._exp_dir is not None:
                self._sync_episode_fields()
                self._event("error", classification, message=error_msg, exit_code=exit_code)
        except Exception as exc:  # noqa: BLE001
            exit_code = EXIT_INTERNAL_ERROR
            classification = "INTERNAL_ERROR"
            error_msg = f"{type(exc).__name__}: {exc}"
            if self._exp_dir is not None:
                self._sync_episode_fields()
                self._event("error", classification, message=error_msg, exit_code=exit_code)
        finally:
            try:
                if self._injection_attempted and not self._cleanup_completed:
                    try:
                        cinfo = self._cleanup_fault(phase_label="finally_cleanup")
                        if self._exp_dir is not None:
                            self._manifest.setdefault("phases", {})["cleanup"] = cinfo
                        if not cinfo["verified_clean"]:
                            self._manifest["cleanup_warning"] = (
                                cinfo.get("reason") or "managed fault state is NOT verified clean; inspect Toxiproxy manually"
                            )
                            if cinfo.get("operator_intervention_required"):
                                self._manifest["operator_intervention_required"] = True
                                exit_code = EXIT_OPERATOR_INTERVENTION
                                classification = "OPERATOR_INTERVENTION_REQUIRED"
                                error_msg = cinfo.get("reason") or error_msg or "operator intervention required"
                            elif exit_code == EXIT_OK:
                                exit_code = EXIT_CLEANUP_FAILED
                                classification = "CLEANUP_FAILED"
                                error_msg = "cleanup verification failed during shutdown"
                    except Exception as cexc:  # noqa: BLE001
                        self._manifest.setdefault("phases", {})["cleanup"] = {
                            "verified_clean": False,
                            "operator_intervention_required": True,
                            "ambiguous_ownership": self._injection_ambiguous,
                            "error": str(cexc),
                        }
                        self._manifest["cleanup_warning"] = "cleanup raised an exception; do not assume Toxiproxy is clean"
                        self._manifest["operator_intervention_required"] = True
                        exit_code = EXIT_OPERATOR_INTERVENTION
                        classification = "OPERATOR_INTERVENTION_REQUIRED"
                        error_msg = f"cleanup exception: {cexc}"

                traffic_stop = self._stop_traffic()
                if self._exp_dir is not None:
                    self._manifest.setdefault("phases", {})["traffic"] = traffic_stop
                    self._manifest["status"] = classification
                    self._manifest["exit_code"] = exit_code
                    if error_msg:
                        self._manifest["error"] = error_msg
                    self._manifest["finished_at"] = self._now_iso()
                    self._capture_post_evidence()
                    summary = self._build_summary(classification, exit_code, error_msg)
                    self._manifest["evidence_completeness"] = summary["evidence_completeness"]
                    atomic_write_json(self._exp_dir / "summary.json", summary)
                    self._save_manifest()
            finally:
                lock_handle.release()

        if self._exp_dir is not None:
            return exit_code, {
                "experiment_id": exp_id,
                "scenario": self.cfg.scenario["name"],
                "status": classification,
                "exit_code": exit_code,
                "error": error_msg,
                "evidence_dir": str(self._exp_dir),
                "cleanup_verified": bool(self._manifest.get("phases", {}).get("cleanup", {}).get("verified_clean", not self._injection_attempted)),
                "operator_intervention_required": bool(self._manifest.get("operator_intervention_required", False)),
                "evidence_completeness": self._manifest.get("evidence_completeness", {}).get("status", "unknown"),
            }
        return exit_code, {
            "experiment_id": exp_id,
            "scenario": self.cfg.scenario["name"],
            "status": classification,
            "exit_code": exit_code,
            "error": error_msg,
        }

    def _sync_episode_fields(self) -> None:
        ordered = sorted(self._detected_episodes.values(), key=lambda e: (e.get("opened_at") or "", e.get("rule_id") or ""))
        self._manifest["episodes"] = ordered
        self._manifest["missing_expected_rules"] = list(self._missing_expected_rules)
        self._manifest["unexpected_anomalies"] = list(self._unexpected_anomalies)
        self._manifest["duplicate_anomalies"] = list(self._duplicate_anomalies)
        inc_ids = sorted({e["incident_id"] for e in ordered if e.get("incident_id")})
        self._manifest["incident_ids"] = inc_ids
        self._manifest["correlated_into_single_incident"] = (len(inc_ids) == 1) if ordered else None
        if len(inc_ids) == 1:
            self._manifest["incident_id"] = inc_ids[0]
        if ordered:
            self._manifest["opening_event_id"] = ordered[0]["opening_event_id"]

    # --- Phase A: Preflight ---
    def _preflight(self) -> dict[str, Any]:
        code, ready_body = self.deps.http.get_json(f"{self.cfg.api_url}/readyz", self.cfg.http_timeout_s)
        if code != 200 or not isinstance(ready_body, dict) or ready_body.get("status") != "ready":
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"API /readyz not ready (HTTP {code}: {ready_body})")

        code, tgt_body = self.deps.http.get_json(f"{self.cfg.prometheus_url}/api/v1/targets", self.cfg.http_timeout_s)
        if code != 200 or not isinstance(tgt_body, dict) or tgt_body.get("status") != "success":
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"Prometheus targets check failed (HTTP {code})")
        targets = tgt_body.get("data", {}).get("activeTargets", [])
        target_health = {t.get("labels", {}).get("job"): t.get("health") for t in targets if isinstance(t, dict)}
        for job in ("order-service", "payment-service"):
            if target_health.get(job) != "up":
                raise ExperimentRunnerError(
                    EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"Prometheus target {job!r} is not up (state={target_health.get(job)!r})"
                )

        proxy = self.cfg.scenario["proxy"]
        status_res = self.deps.commands.run(
            [str(self._scripts_dir() / "fault-status.sh"), "--url", self.cfg.toxiproxy_url, "--proxy", proxy, "--json"],
            self.cfg.command_timeout_s,
        )
        if status_res.returncode != 0:
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"fault-status.sh failed: {status_res.stderr.strip()}")
        try:
            proxy_state = json.loads(status_res.stdout)
        except json.JSONDecodeError as exc:
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"invalid JSON from fault-status.sh: {exc}") from exc
        if proxy_state.get("enabled") is not True:
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"Toxiproxy proxy {proxy!r} is disabled")
        toxics = proxy_state.get("toxics") or []
        if len(toxics) > 0:
            names = [t.get("name", "<unknown>") for t in toxics if isinstance(t, dict)]
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"Toxiproxy proxy {proxy!r} has existing toxics: {names}")

        env_res = self.deps.commands.run(["docker", "exec", self.cfg.api_container, "env"], self.cfg.command_timeout_s)
        if env_res.returncode != 0:
            raise ExperimentRunnerError(
                EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"failed to inspect running API safety flags: {env_res.stderr.strip()}"
            )
        flags: dict[str, str] = {}
        for line in env_res.stdout.splitlines():
            if "=" not in line:
                continue
            k, v = line.split("=", 1)
            if k in REQUIRED_FALSE_FLAGS:
                flags[k] = v.strip().lower()
        for key in REQUIRED_FALSE_FLAGS:
            if flags.get(key) != "false":
                raise ExperimentRunnerError(
                    EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"unsafe or missing runtime flag {key}={flags.get(key)!r} (must be 'false')"
                )

        incidents = self._list_all_incidents()
        active_episodes = [inc for inc in incidents if int(inc.get("active_anomaly_count", 0)) > 0]
        if active_episodes:
            ids = [inc.get("incident_id") for inc in active_episodes]
            raise ExperimentRunnerError(
                EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"active unresolved anomaly episodes exist on incidents: {ids}"
            )

        known_ids: list[str] = []
        for inc in incidents:
            inc_id = inc.get("incident_id")
            if inc_id:
                for anom in self._list_all_anomalies(inc_id):
                    oid = anom.get("opening_event_id")
                    if oid:
                        known_ids.append(oid)

        git_res = self.deps.commands.run(["git", "-C", str(self.cfg.repo_root), "rev-parse", "HEAD"], self.cfg.command_timeout_s)
        git_commit = git_res.stdout.strip() if git_res.returncode == 0 else "unknown"
        return {
            "checked_at": self._now_iso(),
            "api_ready": True,
            "prometheus_targets": target_health,
            "proxy_initial": proxy_state,
            "proxy_identity": {
                "name": proxy_state.get("name"),
                "listen": proxy_state.get("listen"),
                "upstream": proxy_state.get("upstream"),
                "enabled": proxy_state.get("enabled"),
            },
            "safety_flags": flags,
            "incident_count": len(incidents),
            "active_anomaly_count": 0,
            "known_opening_event_ids": sorted(set(known_ids)),
            "git_commit": git_commit,
        }

    # --- Phase B: Evidence initialization ---
    def _init_evidence(self, exp_id: str, preflight: dict[str, Any]) -> None:
        root_resolved = self.cfg.evidence_root.resolve()
        raw_target = root_resolved / exp_id
        if raw_target.is_symlink():
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"evidence path must not be a symlink: {raw_target}")
        exp_dir = raw_target.resolve()
        if exp_dir.parent != root_resolved or exp_dir == root_resolved:
            raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"experiment_id {exp_id!r} escapes evidence_root")
        try:
            exp_dir.mkdir(parents=True, exist_ok=False)
        except FileExistsError as exc:
            raise ExperimentRunnerError(
                EXIT_PREFLIGHT_FAILED, "PREFLIGHT_FAILED", f"evidence directory already exists (refusing overwrite): {exp_dir}"
            ) from exc
        self._exp_dir = exp_dir
        self._timeline_path = exp_dir / "timeline.jsonl"
        self._traffic_log_path = exp_dir / "traffic.log"
        atomic_write_json(exp_dir / "proxy-initial.json", preflight["proxy_initial"])

        started = self._now_iso()
        self._manifest = {
            "schema_version": SUMMARY_SCHEMA_VERSION,
            "runner_version": RUNNER_VERSION,
            "experiment_id": exp_id,
            "status": "RUNNING",
            "started_at": started,
            "updated_at": started,
            "git_commit": preflight["git_commit"],
            "scenario": self.cfg.scenario,
            "expected_rules": list(self.cfg.scenario["expected_rules"]),
            "endpoints": {
                "api_url": self.cfg.api_url,
                "prometheus_url": self.cfg.prometheus_url,
                "toxiproxy_url": self.cfg.toxiproxy_url,
                "order_url": self.cfg.order_url,
            },
            "timings": {
                "baseline_duration_s": self.cfg.baseline_duration_s,
                "baseline_min_requests": self.cfg.baseline_min_requests,
                "detection_timeout_s": self.cfg.detection_timeout_s,
                "clearance_timeout_s": self.cfg.clearance_timeout_s,
                "poll_interval_s": self.cfg.poll_interval_s,
            },
            "preflight": {k: v for k, v in preflight.items() if k not in ("proxy_initial", "known_opening_event_ids")},
            "phases": {},
            "limitations": [
                "Best-effort cleanup cannot run after SIGKILL, OOM kill, or host power loss.",
                "Local flock serializes runner instances only; it cannot prevent out-of-band Toxiproxy modifications.",
                OWNERSHIP_NOTE,
                TOXIPROXY_CAS_NOTE,
                "Ground-truth fault timestamps live in this manifest only, never fabricated in the reliability API.",
            ],
        }
        self._save_manifest()
        self._event("init", "evidence_initialized", experiment_id=exp_id, scenario=self.cfg.scenario["name"], git_commit=preflight["git_commit"])

    # --- Phase C: Healthy baseline ---
    def _run_baseline(self, known_openings: set[str]) -> dict[str, Any]:
        assert self._traffic_log_path is not None
        started_at = self._now_iso()
        traffic_cmd = [
            str(self._scripts_dir() / "generate-traffic.sh"),
            "--url",
            self.cfg.order_url,
            "--duration",
            str(self.cfg.traffic_max_duration_s),
            "--interval",
            str(self.cfg.traffic_interval_s),
        ]
        self._traffic_proc = self.deps.commands.start_traffic(traffic_cmd, self._traffic_log_path)
        self._event("baseline", "traffic_started", pid=self._traffic_proc.pid, cmd=traffic_cmd)

        start_mono = self.deps.clock.monotonic()
        deadline_mono = start_mono + self.cfg.baseline_duration_s
        while True:
            self._check_interrupted()
            if self._traffic_proc.poll() is not None:
                raise ExperimentRunnerError(
                    EXIT_BASELINE_FAILED, "BASELINE_FAILED", f"traffic generator exited prematurely with code {self._traffic_proc.poll()}"
                )
            new_anoms = self._find_new_anomalies(known_openings)
            if new_anoms:
                self._event("baseline", "unexpected_baseline_anomaly", count=len(new_anoms))
                raise ExperimentRunnerError(
                    EXIT_BASELINE_FAILED, "BASELINE_FAILED", f"{len(new_anoms)} anomaly opening(s) occurred during healthy baseline"
                )
            _, cur_errs = self._inspect_traffic_log()
            if cur_errs > 0:
                raise ExperimentRunnerError(EXIT_BASELINE_FAILED, "BASELINE_FAILED", f"baseline recorded {cur_errs} failed/non-2xx request(s)")
            if self.deps.clock.monotonic() - start_mono >= self.cfg.baseline_duration_s:
                break
            remaining = deadline_mono - self.deps.clock.monotonic()
            self.deps.clock.sleep(min(self.cfg.poll_interval_s, max(0.0, remaining)))

        req_count, err_count = self._inspect_traffic_log()
        if req_count < self.cfg.baseline_min_requests:
            raise ExperimentRunnerError(
                EXIT_BASELINE_FAILED, "BASELINE_FAILED", f"insufficient baseline traffic: {req_count} < {self.cfg.baseline_min_requests}"
            )
        if err_count > 0:
            raise ExperimentRunnerError(EXIT_BASELINE_FAILED, "BASELINE_FAILED", f"baseline recorded {err_count} failed/non-2xx request(s)")

        finished_at = self._now_iso()
        self._event("baseline", "baseline_healthy", requests=req_count, errors=err_count)
        return {
            "started_at": started_at,
            "finished_at": finished_at,
            "requests_observed": req_count,
            "errors_observed": err_count,
            "baseline_anomaly_count": 0,
        }

    # --- Phase D: Fault injection & multi-rule detection ---
    def _inject_fault(self) -> dict[str, Any]:
        assert self._exp_dir is not None
        self._check_interrupted()
        sc = self.cfg.scenario
        cmd = [str(self._scripts_dir() / "fault-inject.sh"), "--url", self.cfg.toxiproxy_url, "--proxy", sc["proxy"], sc["mode"]]
        if sc["mode"] != "disconnect":
            cmd.extend(["--latency-ms", str(sc["latency_ms"]), "--jitter-ms", str(sc["jitter_ms"]), "--toxicity", str(sc["toxicity"])])

        begin_at = self._now_iso()
        self._injection_attempted = True
        self._event("injection", "fault_inject_begin", cmd=cmd)
        res = self.deps.commands.run(cmd, self.cfg.command_timeout_s)
        end_at = self._now_iso()

        (self._exp_dir / "fault-inject.txt").write_text(
            f"cmd={' '.join(cmd)}\nbegin={begin_at}\nend={end_at}\nrc={res.returncode}\ntimed_out={res.timed_out}\n"
            f"---stdout---\n{res.stdout}\n---stderr---\n{res.stderr}\n",
            encoding="utf-8",
        )
        if res.returncode != 0 or res.timed_out:
            self._injection_ambiguous = True
            self._event("injection", "fault_inject_ambiguous_or_failed", rc=res.returncode, timed_out=res.timed_out)
            raise ExperimentRunnerError(
                EXIT_INJECTION_FAILED,
                "INJECTION_AMBIGUOUS" if res.timed_out else "INJECTION_FAILED",
                f"fault-inject.sh failed (rc={res.returncode}, timed_out={res.timed_out}); mutation outcome may be ambiguous",
            )

        self._injection_confirmed = True
        self._event("injection", "fault_inject_end", rc=res.returncode)
        st_res = self.deps.commands.run(
            [str(self._scripts_dir() / "fault-status.sh"), "--url", self.cfg.toxiproxy_url, "--proxy", sc["proxy"], "--json"],
            self.cfg.command_timeout_s,
        )
        if st_res.returncode == 0:
            try:
                atomic_write_json(self._exp_dir / "proxy-during-fault.json", json.loads(st_res.stdout))
            except json.JSONDecodeError:
                pass
        return {
            "fault_inject_begin_at": begin_at,
            "fault_inject_end_at": end_at,
            "command_rc": res.returncode,
            "confirmed": True,
            "ambiguous": False,
        }

    def _await_detection(self, known_openings: set[str]) -> dict[str, Any]:
        started_at = self._now_iso()
        deadline = self.deps.clock.monotonic() + self.cfg.detection_timeout_s
        exp_service = self.cfg.scenario["expected_service"]
        expected_rules = set(self.cfg.scenario["expected_rules"])
        seen_openings: set[str] = set()

        while True:
            self._check_interrupted()
            new_anoms = self._find_new_anomalies(known_openings | seen_openings)
            for a in sorted(new_anoms, key=lambda x: (x.get("opened_at") or "", x.get("opening_event_id") or "")):
                oid = a.get("opening_event_id")
                if not oid:
                    continue
                seen_openings.add(oid)
                svc = a.get("service")
                rule = a.get("rule_id")
                if svc != exp_service or rule not in expected_rules:
                    rec = {
                        "incident_id": a.get("incident_id"),
                        "opening_event_id": oid,
                        "service": svc,
                        "rule_id": rule,
                        "opened_at": a.get("opened_at"),
                    }
                    self._unexpected_anomalies.append(rec)
                    self._event("detection", "unexpected_anomaly", **rec)
                    self._missing_expected_rules = sorted(expected_rules - set(self._detected_episodes))
                    raise ExperimentRunnerError(
                        EXIT_UNEXPECTED_ANOMALY,
                        "UNEXPECTED_ANOMALY",
                        f"unexpected anomaly ({svc}, {rule}); expected service={exp_service} rules={sorted(expected_rules)}",
                    )
                if rule in self._detected_episodes:
                    rec = {
                        "incident_id": a.get("incident_id"),
                        "opening_event_id": oid,
                        "service": svc,
                        "rule_id": rule,
                        "opened_at": a.get("opened_at"),
                    }
                    self._duplicate_anomalies.append(rec)
                    self._event("detection", "duplicate_anomaly", **rec)
                    self._missing_expected_rules = sorted(expected_rules - set(self._detected_episodes))
                    raise ExperimentRunnerError(
                        EXIT_UNEXPECTED_ANOMALY,
                        "UNEXPECTED_ANOMALY",
                        f"duplicate anomaly opening for rule {rule!r}: {oid}",
                    )
                det_at = self._now_iso()
                ep = {
                    "incident_id": a["incident_id"],
                    "opening_event_id": oid,
                    "service": svc,
                    "rule_id": rule,
                    "opened_at": a.get("opened_at"),
                    "detected_at": det_at,
                }
                self._detected_episodes[rule] = ep
                self._missing_expected_rules = sorted(expected_rules - set(self._detected_episodes))
                self._sync_episode_fields()
                self._save_manifest()
                self._event("detection", "anomaly_detected", **ep, remaining_expected_rules=self._missing_expected_rules)

            if not self._missing_expected_rules:
                inc_ids = sorted({e["incident_id"] for e in self._detected_episodes.values()})
                return {
                    "started_at": started_at,
                    "completed_at": self._now_iso(),
                    "expected_rules": sorted(expected_rules),
                    "detected_rules": sorted(self._detected_episodes),
                    "missing_expected_rules": [],
                    "correlated_into_single_incident": len(inc_ids) == 1,
                    "incident_ids": inc_ids,
                }

            if self.deps.clock.monotonic() >= deadline:
                raise ExperimentRunnerError(
                    EXIT_DETECTION_TIMEOUT,
                    "DETECTION_TIMEOUT",
                    f"missing expected rule(s) {self._missing_expected_rules} after {self.cfg.detection_timeout_s}s",
                )
            remaining = deadline - self.deps.clock.monotonic()
            self.deps.clock.sleep(min(self.cfg.poll_interval_s, max(0.0, remaining)))

    # --- Phase E: Targeted inspect-first cleanup (latency/timeout DELETE, disconnect safe re-enable) ---
    def _validate_expected_toxic(self, toxic: dict[str, Any]) -> list[str]:
        sc = self.cfg.scenario
        mismatches: list[str] = []
        if toxic.get("name") != sc["toxic_name"]:
            mismatches.append(f"name={toxic.get('name')!r}!={sc['toxic_name']!r}")
        if toxic.get("type") != sc["toxic_type"]:
            mismatches.append(f"type={toxic.get('type')!r}!={sc['toxic_type']!r}")
        if toxic.get("stream") != sc["stream"]:
            mismatches.append(f"stream={toxic.get('stream')!r}!={sc['stream']!r}")
        raw_tox = toxic.get("toxicity")
        exp_tox = float(sc["toxicity"])
        if isinstance(raw_tox, bool) or not isinstance(raw_tox, (int, float)) or not math.isclose(float(raw_tox), exp_tox, rel_tol=0.0, abs_tol=1e-9):
            mismatches.append(f"toxicity={raw_tox!r}!={exp_tox!r}")
        attrs = toxic.get("attributes")
        if not isinstance(attrs, dict):
            mismatches.append("attributes_not_object")
        else:
            lat = attrs.get("latency")
            jit = attrs.get("jitter")
            if isinstance(lat, bool) or not isinstance(lat, int) or lat != sc["latency_ms"]:
                mismatches.append(f"latency={lat!r}!={sc['latency_ms']!r}")
            if isinstance(jit, bool) or not isinstance(jit, int) or jit != sc["jitter_ms"]:
                mismatches.append(f"jitter={jit!r}!={sc['jitter_ms']!r}")
        return mismatches

    def _cleanup_fault(self, phase_label: str) -> dict[str, Any]:
        if self.cfg.scenario["mode"] == "disconnect":
            return self._restore_disabled_proxy(phase_label)
        return self._remove_targeted_toxic(phase_label)

    def _inspect_proxy_for_cleanup(self, phase_label: str, begin_at: str) -> tuple[dict[str, Any] | None, dict[str, Any] | None]:
        proxy = self.cfg.scenario["proxy"]
        pre_res = self.deps.commands.run(
            [str(self._scripts_dir() / "fault-status.sh"), "--url", self.cfg.toxiproxy_url, "--proxy", proxy, "--json"],
            self.cfg.command_timeout_s,
        )
        if pre_res.returncode != 0 or pre_res.timed_out:
            reason = f"cannot inspect Toxiproxy state before cleanup (rc={pre_res.returncode}, timed_out={pre_res.timed_out}); refusing blind mutation"
            self._event(phase_label, "cleanup_refused_unreachable", reason=reason, ambiguous_ownership=self._injection_ambiguous)
            self._write_clear_log([f"begin={begin_at}", "action=refused_unreachable", f"reason={reason}", pre_res.stderr])
            return None, {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": self._now_iso(),
                "action": "refused_unreachable",
                "verified_clean": False,
                "operator_intervention_required": True,
                "ambiguous_ownership": self._injection_ambiguous,
                "reason": reason,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }
        try:
            return json.loads(pre_res.stdout), None
        except json.JSONDecodeError as exc:
            reason = f"invalid JSON from fault-status.sh before cleanup: {exc}; refusing blind mutation"
            self._event(phase_label, "cleanup_refused_invalid_state", reason=reason)
            self._write_clear_log([f"begin={begin_at}", "action=refused_invalid_state", f"reason={reason}"])
            return None, {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": self._now_iso(),
                "action": "refused_invalid_state",
                "verified_clean": False,
                "operator_intervention_required": True,
                "ambiguous_ownership": self._injection_ambiguous,
                "reason": reason,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }

    def _write_clear_log(self, lines: list[str]) -> None:
        if self._exp_dir is not None:
            (self._exp_dir / "fault-clear.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")

    def _restore_disabled_proxy(self, phase_label: str) -> dict[str, Any]:
        proxy = self.cfg.scenario["proxy"]
        begin_at = self._now_iso()
        proxy_before, err = self._inspect_proxy_for_cleanup(phase_label, begin_at)
        if err is not None or proxy_before is None:
            return err or {}

        raw_toxics = proxy_before.get("toxics") or []
        other_toxics = [t.get("name", "<unknown>") for t in raw_toxics if isinstance(t, dict)]

        # Validate exact proxy identity (name, listen, upstream) AND clean toxic config
        # (zero toxics of any kind, managed or unrelated) against initial preflight snapshot.
        init = self._initial_proxy or {}
        id_mismatches: list[str] = []
        for field_name in ("name", "listen", "upstream"):
            if init.get(field_name) is not None and proxy_before.get(field_name) != init.get(field_name):
                id_mismatches.append(f"{field_name}={proxy_before.get(field_name)!r}!={init.get(field_name)!r}")
        if raw_toxics:
            id_mismatches.append(f"unexpected_toxics={other_toxics}")

        if id_mismatches:
            reason = (
                f"proxy {proxy!r} identity/config changed ({', '.join(id_mismatches)}); "
                "refusing automatic re-enable and preserving observed toxics — operator intervention required"
            )
            if self._exp_dir is not None:
                atomic_write_json(self._exp_dir / "proxy-final.json", proxy_before)
            self._event(phase_label, "restore_refused_identity_or_toxic_mismatch", mismatches=id_mismatches, reason=reason)
            self._write_clear_log([
                f"begin={begin_at}",
                "action=refused_identity_or_toxic_mismatch",
                f"mismatches={','.join(id_mismatches)}",
                f"toxics_preserved={','.join(other_toxics) or 'none'}",
                f"reason={reason}",
            ])
            return {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": self._now_iso(),
                "action": "refused_identity_or_toxic_mismatch",
                "verified_clean": False,
                "operator_intervention_required": True,
                "mismatches": id_mismatches,
                "other_toxics_preserved": other_toxics,
                "ambiguous_ownership": True,
                "reason": reason,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }

        if proxy_before.get("enabled") is True:
            end_at = self._now_iso()
            self._fault_clear_end_at = end_at
            self._cleanup_completed = True
            if self._exp_dir is not None:
                atomic_write_json(self._exp_dir / "proxy-final.json", proxy_before)
            self._write_clear_log([
                f"begin={begin_at}",
                f"end={end_at}",
                "action=none_already_enabled",
                f"other_toxics_preserved={','.join(other_toxics) or 'none'}",
                f"cas_limitation={TOXIPROXY_CAS_NOTE}",
            ])
            self._event(phase_label, "restore_already_enabled", other_toxics_preserved=other_toxics, ambiguous_ownership=self._injection_ambiguous)
            return {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": end_at,
                "action": "none_already_enabled",
                "verified_clean": True,
                "operator_intervention_required": False,
                "other_toxics_preserved": other_toxics,
                "ambiguous_ownership": self._injection_ambiguous,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }

        if proxy_before.get("enabled") is not False:
            reason = f"proxy {proxy!r} enabled field is invalid ({proxy_before.get('enabled')!r}); refusing mutation"
            return {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": self._now_iso(),
                "action": "refused_invalid_state",
                "verified_clean": False,
                "operator_intervention_required": True,
                "ambiguous_ownership": True,
                "reason": reason,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }

        post_url = f"{self.cfg.toxiproxy_url}/proxies/{urllib.parse.quote(proxy, safe='')}"
        self._event(phase_label, "proxy_restore_begin", method="POST", url=post_url, cas_limitation=TOXIPROXY_CAS_NOTE)
        post_status, post_body = self.deps.http.post_json(post_url, {"enabled": True}, self.cfg.http_timeout_s)
        end_at = self._now_iso()
        self._fault_clear_end_at = end_at
        post_ok = 200 <= post_status < 300

        verify_res = self.deps.commands.run(
            [str(self._scripts_dir() / "fault-status.sh"), "--url", self.cfg.toxiproxy_url, "--proxy", proxy, "--json"],
            self.cfg.command_timeout_s,
        )
        verified_clean = False
        final_other: list[str] = []
        if verify_res.returncode == 0 and not verify_res.timed_out:
            try:
                proxy_final = json.loads(verify_res.stdout)
                if self._exp_dir is not None:
                    atomic_write_json(self._exp_dir / "proxy-final.json", proxy_final)
                final_other = [t.get("name", "") for t in (proxy_final.get("toxics") or []) if isinstance(t, dict)]
                id_ok = all(
                    proxy_final.get(k) == init.get(k) for k in ("name", "listen", "upstream") if init.get(k) is not None
                )
                verified_clean = post_ok and proxy_final.get("enabled") is True and id_ok
            except json.JSONDecodeError:
                verified_clean = False

        self._write_clear_log([
            f"begin={begin_at}",
            f"end={end_at}",
            f"method=POST url={post_url} body={{\"enabled\":true}}",
            f"http_status={post_status}",
            f"verify_rc={verify_res.returncode}",
            f"verified_clean={verified_clean}",
            f"other_toxics_preserved={','.join(final_other) or 'none'}",
            f"cas_limitation={TOXIPROXY_CAS_NOTE}",
            f"body={post_body}",
        ])
        self._cleanup_completed = verified_clean
        self._event(
            phase_label,
            "proxy_restore_verified" if verified_clean else "proxy_restore_failed",
            http_status=post_status,
            verified_clean=verified_clean,
            other_toxics_preserved=final_other,
            ambiguous_ownership=self._injection_ambiguous,
        )
        return {
            "fault_clear_begin_at": begin_at,
            "fault_clear_end_at": end_at,
            "action": "restored_proxy_enabled" if post_ok else "restore_failed",
            "restore_http_status": post_status,
            "verify_rc": verify_res.returncode,
            "verified_clean": verified_clean,
            "operator_intervention_required": not verified_clean,
            "other_toxics_preserved": final_other,
            "ambiguous_ownership": self._injection_ambiguous,
            "reason": None if verified_clean else f"proxy restore or verification failed (http={post_status}, verify_rc={verify_res.returncode})",
            "ownership_note": OWNERSHIP_NOTE,
            "cas_limitation": TOXIPROXY_CAS_NOTE,
        }

    def _remove_targeted_toxic(self, phase_label: str) -> dict[str, Any]:
        sc = self.cfg.scenario
        proxy = sc["proxy"]
        target_name = sc["toxic_name"]
        begin_at = self._now_iso()
        proxy_before, err = self._inspect_proxy_for_cleanup(phase_label, begin_at)
        if err is not None or proxy_before is None:
            return err or {}

        if proxy_before.get("enabled") is not True:
            reason = f"proxy {proxy!r} is disabled; runner refuses to enable a disabled proxy automatically"
            if self._exp_dir is not None:
                atomic_write_json(self._exp_dir / "proxy-final.json", proxy_before)
            self._event(phase_label, "cleanup_refused_proxy_disabled", reason=reason)
            self._write_clear_log([f"begin={begin_at}", "action=refused_proxy_disabled", f"reason={reason}"])
            return {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": self._now_iso(),
                "action": "refused_proxy_disabled",
                "verified_clean": False,
                "operator_intervention_required": True,
                "ambiguous_ownership": self._injection_ambiguous,
                "reason": reason,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }

        raw_toxics = proxy_before.get("toxics") or []
        matching = [t for t in raw_toxics if isinstance(t, dict) and t.get("name") == target_name]
        other_toxics = [t.get("name", "<unknown>") for t in raw_toxics if isinstance(t, dict) and t.get("name") != target_name]
        other_managed_prefix = [n for n in other_toxics if isinstance(n, str) and n.startswith(MANAGED_TOXIC_PREFIX)]

        if len(matching) == 0:
            end_at = self._now_iso()
            self._fault_clear_end_at = end_at
            self._cleanup_completed = True
            if self._exp_dir is not None:
                atomic_write_json(self._exp_dir / "proxy-final.json", proxy_before)
            self._write_clear_log([
                f"begin={begin_at}",
                f"end={end_at}",
                "action=none_target_absent",
                f"other_toxics_preserved={','.join(other_toxics) or 'none'}",
                f"ownership_note={OWNERSHIP_NOTE}",
            ])
            self._event(phase_label, "cleanup_target_absent", other_toxics_preserved=other_toxics, ambiguous_ownership=self._injection_ambiguous)
            return {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": end_at,
                "action": "none_target_absent",
                "verified_clean": True,
                "operator_intervention_required": False,
                "target_toxic_removed": False,
                "other_toxics_preserved": other_toxics,
                "other_managed_prefix_toxics_preserved": other_managed_prefix,
                "ambiguous_ownership": self._injection_ambiguous,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }

        mismatches = [f"duplicate_toxic_name_count={len(matching)}"] if len(matching) > 1 else self._validate_expected_toxic(matching[0])
        if mismatches:
            reason = (
                f"observed toxic {target_name!r} does not match expected trial spec ({', '.join(mismatches)}); "
                "refusing deletion — operator intervention required"
            )
            if self._exp_dir is not None:
                atomic_write_json(self._exp_dir / "proxy-final.json", proxy_before)
            self._write_clear_log([
                f"begin={begin_at}",
                "action=refused_config_mismatch",
                f"mismatches={','.join(mismatches)}",
                f"other_toxics_preserved={','.join(other_toxics) or 'none'}",
                f"reason={reason}",
            ])
            self._event(phase_label, "cleanup_refused_config_mismatch", mismatches=mismatches, reason=reason)
            return {
                "fault_clear_begin_at": begin_at,
                "fault_clear_end_at": self._now_iso(),
                "action": "refused_config_mismatch",
                "verified_clean": False,
                "operator_intervention_required": True,
                "mismatches": mismatches,
                "other_toxics_preserved": other_toxics,
                "other_managed_prefix_toxics_preserved": other_managed_prefix,
                "ambiguous_ownership": True,
                "reason": reason,
                "ownership_note": OWNERSHIP_NOTE,
                "cas_limitation": TOXIPROXY_CAS_NOTE,
            }

        delete_url = f"{self.cfg.toxiproxy_url}/proxies/{urllib.parse.quote(proxy, safe='')}/toxics/{urllib.parse.quote(target_name, safe='')}"
        self._event(phase_label, "fault_clear_begin", method="DELETE", url=delete_url, ownership_note=OWNERSHIP_NOTE)
        del_status, del_body = self.deps.http.delete(delete_url, self.cfg.http_timeout_s)
        end_at = self._now_iso()
        self._fault_clear_end_at = end_at
        delete_ok = 200 <= del_status < 300

        verify_res = self.deps.commands.run(
            [str(self._scripts_dir() / "fault-status.sh"), "--url", self.cfg.toxiproxy_url, "--proxy", proxy, "--json"],
            self.cfg.command_timeout_s,
        )
        verified_clean = False
        remaining_target = False
        final_other: list[str] = []
        final_other_managed: list[str] = []
        if verify_res.returncode == 0 and not verify_res.timed_out:
            try:
                proxy_final = json.loads(verify_res.stdout)
                if self._exp_dir is not None:
                    atomic_write_json(self._exp_dir / "proxy-final.json", proxy_final)
                for t in proxy_final.get("toxics") or []:
                    name = t.get("name", "") if isinstance(t, dict) else ""
                    if name == target_name:
                        remaining_target = True
                    else:
                        final_other.append(name)
                        if name.startswith(MANAGED_TOXIC_PREFIX):
                            final_other_managed.append(name)
                verified_clean = delete_ok and proxy_final.get("enabled") is True and not remaining_target
            except json.JSONDecodeError:
                verified_clean = False

        self._write_clear_log([
            f"begin={begin_at}",
            f"end={end_at}",
            f"method=DELETE url={delete_url}",
            f"http_status={del_status}",
            f"verify_rc={verify_res.returncode}",
            f"verified_clean={verified_clean}",
            f"remaining_target={remaining_target}",
            f"other_toxics_preserved={','.join(final_other) or 'none'}",
            f"other_managed_prefix_preserved={','.join(final_other_managed) or 'none'}",
            f"ownership_note={OWNERSHIP_NOTE}",
            f"cas_limitation={TOXIPROXY_CAS_NOTE}",
            f"body={del_body}",
        ])
        self._cleanup_completed = verified_clean
        self._event(
            phase_label,
            "fault_clear_verified" if verified_clean else "fault_clear_failed",
            http_status=del_status,
            verified_clean=verified_clean,
            remaining_target=remaining_target,
            other_toxics_preserved=final_other,
            other_managed_prefix_preserved=final_other_managed,
            ambiguous_ownership=self._injection_ambiguous,
        )
        return {
            "fault_clear_begin_at": begin_at,
            "fault_clear_end_at": end_at,
            "action": "deleted_target_toxic" if delete_ok else "delete_failed",
            "delete_http_status": del_status,
            "verify_rc": verify_res.returncode,
            "verified_clean": verified_clean,
            "operator_intervention_required": not verified_clean,
            "target_toxic_removed": delete_ok and not remaining_target,
            "other_toxics_preserved": final_other,
            "other_managed_prefix_toxics_preserved": final_other_managed,
            "ambiguous_ownership": self._injection_ambiguous,
            "reason": None if verified_clean else f"targeted DELETE or verification failed (http={del_status}, verify_rc={verify_res.returncode})",
            "ownership_note": OWNERSHIP_NOTE,
            "cas_limitation": TOXIPROXY_CAS_NOTE,
        }

    def _await_clearance(self, known_openings: set[str]) -> dict[str, Any]:
        started_at = self._now_iso()
        deadline = self.deps.clock.monotonic() + self.cfg.clearance_timeout_s
        tracked = list(self._detected_episodes.values())

        while True:
            self._check_interrupted()
            extra = self._find_new_anomalies(known_openings)
            if extra:
                for a in extra:
                    self._unexpected_anomalies.append(
                        {
                            "incident_id": a.get("incident_id"),
                            "opening_event_id": a.get("opening_event_id"),
                            "service": a.get("service"),
                            "rule_id": a.get("rule_id"),
                            "opened_at": a.get("opened_at"),
                        }
                    )
                raise ExperimentRunnerError(
                    EXIT_UNEXPECTED_ANOMALY,
                    "UNEXPECTED_ANOMALY",
                    f"unexpected anomaly during clearance observation: {[a.get('opening_event_id') for a in extra]}",
                )

            anoms_cache: dict[str, list[dict[str, Any]]] = {}
            uncleared: list[str] = []
            for ep in tracked:
                if ep.get("cleared_at"):
                    continue
                inc_id = ep["incident_id"]
                if inc_id not in anoms_cache:
                    anoms_cache[inc_id] = self._list_all_anomalies(inc_id)
                match = next((a for a in anoms_cache[inc_id] if a.get("opening_event_id") == ep["opening_event_id"]), None)
                if match and match.get("cleared_at"):
                    ep["cleared_at"] = match["cleared_at"]
                    ep["clearing_event_id"] = match.get("clearing_event_id")
                    ep["clearance_observed_at"] = self._now_iso()
                    self._event(
                        "clearance",
                        "anomaly_cleared",
                        rule_id=ep["rule_id"],
                        opening_event_id=ep["opening_event_id"],
                        cleared_at=match["cleared_at"],
                        clearing_event_id=match.get("clearing_event_id"),
                    )
                    self._sync_episode_fields()
                    self._save_manifest()
                else:
                    uncleared.append(ep["rule_id"])

            if not uncleared:
                return {
                    "started_at": started_at,
                    "completed_at": self._now_iso(),
                    "cleared_rules": sorted(ep["rule_id"] for ep in tracked),
                    "uncleared_rules": [],
                }

            if self.deps.clock.monotonic() >= deadline:
                raise ExperimentRunnerError(
                    EXIT_CLEARANCE_TIMEOUT,
                    "CLEARANCE_TIMEOUT",
                    f"expected rule(s) did not clear within {self.cfg.clearance_timeout_s}s: {uncleared}",
                )
            remaining = deadline - self.deps.clock.monotonic()
            self.deps.clock.sleep(min(self.cfg.poll_interval_s, max(0.0, remaining)))

    def _stop_traffic(self) -> dict[str, Any]:
        proc = self._traffic_proc
        self._traffic_proc = None
        if proc is None:
            return {"started": False}
        pid = proc.pid
        rc = proc.poll()
        forced = False
        if rc is None:
            proc.terminate()
            rc = proc.wait(5.0)
            if rc is None:
                forced = True
                proc.kill()
                rc = proc.wait(5.0)
        summary = {"available": False, "provenance": "unavailable", "completeness": "unavailable", "unavailable_reason": "traffic_log_missing"}
        if self._traffic_log_path is not None and self._traffic_log_path.exists():
            summary = parse_traffic_summary(self._traffic_log_path.read_text(encoding="utf-8", errors="replace"))
        if self._exp_dir is not None:
            self._event("traffic", "traffic_stopped", pid=pid, rc=rc, forced_kill=forced)
        return {"started": True, "pid": pid, "rc": rc, "forced_kill": forced, "summary": summary}

    # --- Phase F: Evidence capture & v2.0 summary ---
    def _capture_reliability_report(self, incident_id: str, opening_event_id: str, filename: str) -> dict[str, Any] | None:
        if self._exp_dir is None:
            return None
        q = urllib.parse.urlencode({"opening_event_id": opening_event_id})
        url = f"{self.cfg.api_url}/api/v1/incidents/{incident_id}/reliability?{q}"
        try:
            code, body = self.deps.http.get_json(url, self.cfg.http_timeout_s)
        except Exception as exc:  # noqa: BLE001
            self._event("evidence", "reliability_fetch_failed", file=filename, error=str(exc))
            return None
        if code == 200 and isinstance(body, dict):
            atomic_write_json(self._exp_dir / filename, body)
            return body
        self._event("evidence", "reliability_fetch_non_200", file=filename, http_code=code)
        return None

    def _capture_post_evidence(self) -> None:
        assert self._exp_dir is not None
        captured_reports: dict[str, str] = {}
        ordered = sorted(self._detected_episodes.values(), key=lambda e: (e.get("opened_at") or "", e.get("rule_id") or ""))
        for ep in ordered:
            fname = f"reliability-report-{ep['rule_id']}.json"
            rel = self._capture_reliability_report(ep["incident_id"], ep["opening_event_id"], fname)
            if rel is not None:
                captured_reports[ep["rule_id"]] = fname
                rel_anom = rel.get("anomaly", {})
                ep["first_observed_at"] = rel_anom.get("first_observed_at")
                ep["confirmed_at"] = rel_anom.get("confirmed_at") or ep.get("opened_at")
                if rel_anom.get("cleared_at"):
                    ep["cleared_at"] = rel_anom["cleared_at"]
                if rel_anom.get("breach_confirmation_ms"):
                    ep["breach_confirmation_ms"] = rel_anom["breach_confirmation_ms"]
        if len(ordered) == 1 and ordered[0]["rule_id"] in captured_reports:
            # Also save convenience single-episode reliability-report.json.
            src = self._exp_dir / captured_reports[ordered[0]["rule_id"]]
            (self._exp_dir / "reliability-report.json").write_text(src.read_text(encoding="utf-8"), encoding="utf-8")
        self._manifest["reliability_reports_captured"] = captured_reports
        self._manifest["reliability_report_captured"] = len(captured_reports) == len(ordered) and len(ordered) > 0
        self._sync_episode_fields()

        s_dt = parse_utc(self._manifest.get("started_at"))
        e_dt = parse_utc(self._manifest.get("finished_at"))
        if s_dt and e_dt:
            prom_start = format_utc(s_dt - timedelta(seconds=15))
            prom_end = format_utc(e_dt + timedelta(seconds=15))
            exports: dict[str, Any] = {"start": prom_start, "end": prom_end, "step": "5s", "queries": {}}
            for name, expr in PROMETHEUS_QUERIES.items():
                params = urllib.parse.urlencode({"query": expr, "start": prom_start, "end": prom_end, "step": "5s"})
                try:
                    code, body = self.deps.http.get_json(f"{self.cfg.prometheus_url}/api/v1/query_range?{params}", self.cfg.http_timeout_s)
                    exports["queries"][name] = {"http_code": code, "expr": expr, "response": body}
                except Exception as exc:  # noqa: BLE001
                    exports["queries"][name] = {"error": str(exc), "expr": expr}
            atomic_write_json(self._exp_dir / "prometheus-exports.json", exports)

            log_res = self.deps.commands.run(
                ["docker", "logs", "--since", prom_start, "--until", prom_end, self.cfg.api_container],
                self.cfg.command_timeout_s,
            )
            (self._exp_dir / "api.log").write_text(log_res.stdout + log_res.stderr, encoding="utf-8")

    def _build_summary(self, status: str, exit_code: int, error_msg: str | None) -> dict[str, Any]:
        phases = self._manifest.get("phases", {})
        inj = phases.get("injection", {})
        cln = phases.get("cleanup", {})
        traf = phases.get("traffic", {})
        inj_begin = inj.get("fault_inject_begin_at")
        inj_end = inj.get("fault_inject_end_at")
        clear_begin = cln.get("fault_clear_begin_at")
        clear_end = cln.get("fault_clear_end_at") or self._fault_clear_end_at

        episode_summaries: list[dict[str, Any]] = []
        confirmed_ns_list: list[tuple[int, str]] = []
        for ep in sorted(self._detected_episodes.values(), key=lambda e: (e.get("opened_at") or "", e.get("rule_id") or "")):
            first_obs = ep.get("first_observed_at")
            confirmed_at = ep.get("confirmed_at") or ep.get("opened_at")
            cleared_at = ep.get("cleared_at")
            c_ns = parse_utc_ns(confirmed_at)
            if c_ns is not None and confirmed_at:
                confirmed_ns_list.append((c_ns, confirmed_at))
            episode_summaries.append(
                {
                    "incident_id": ep.get("incident_id"),
                    "opening_event_id": ep.get("opening_event_id"),
                    "clearing_event_id": ep.get("clearing_event_id"),
                    "service": ep.get("service"),
                    "rule_id": ep.get("rule_id"),
                    "first_observed_at": first_obs,
                    "confirmed_at": confirmed_at,
                    "cleared_at": cleared_at,
                    "ttd_from_inject_end_ms": duration_ms(inj_end, confirmed_at, "injection_end_or_confirmation_missing"),
                    "ttd_from_inject_begin_ms": duration_ms(inj_begin, confirmed_at, "injection_begin_or_confirmation_missing"),
                    "first_observed_to_confirmation_ms": (
                        ep.get("breach_confirmation_ms")
                        if isinstance(ep.get("breach_confirmation_ms"), dict)
                        else duration_ms(first_obs, confirmed_at, "first_observed_or_confirmation_missing")
                    ),
                    "fault_removal_to_clearance_ms": duration_ms(clear_end, cleared_at, "clear_or_anomaly_clearance_missing"),
                    "active_anomaly_duration_ms": duration_ms(confirmed_at, cleared_at, "anomaly_not_confirmed_or_cleared"),
                }
            )

        expected_rules = list(self.cfg.scenario["expected_rules"])
        if len(expected_rules) < 2:
            opening_stagger: dict[str, Any] = {"value_ms": None, "unavailable_reason": "single_rule_scenario"}
        elif len(confirmed_ns_list) < 2:
            opening_stagger = {"value_ms": None, "unavailable_reason": "fewer_than_two_confirmed_rules"}
        else:
            confirmed_ns_list.sort(key=lambda x: x[0])
            opening_stagger = duration_ms(confirmed_ns_list[0][1], confirmed_ns_list[-1][1], "missing_confirmation")

        traffic_summary = traf.get(
            "summary",
            {"available": False, "provenance": "unavailable", "completeness": "unavailable", "unavailable_reason": "traffic_not_run"},
        )
        raw_traffic = (
            self._traffic_log_path.read_text(encoding="utf-8", errors="replace")
            if self._traffic_log_path is not None and self._traffic_log_path.exists()
            else ""
        )
        traffic_by_phase = evaluate_traffic_by_phase(
            raw_traffic,
            inject_begin_at=inj_begin,
            inject_end_at=inj_end,
            clear_begin_at=clear_begin,
            clear_end_at=clear_end,
            expected_fault_http_codes=self.cfg.scenario["expected_fault_http_codes"],
        )

        captured_map = self._manifest.get("reliability_reports_captured", {})
        all_rel_captured = (len(captured_map) == len(episode_summaries)) if episode_summaries else False
        prom_captured = bool(self._exp_dir is not None and (self._exp_dir / "prometheus-exports.json").exists())
        api_log_captured = bool(self._exp_dir is not None and (self._exp_dir / "api.log").exists())
        ev_notes: list[str] = []
        if traffic_summary.get("completeness") != "complete":
            ev_notes.append(
                f"traffic evidence is {traffic_summary.get('completeness')} "
                f"(provenance={traffic_summary.get('provenance')}, reason={traffic_summary.get('unavailable_reason')})"
            )
        if episode_summaries and not all_rel_captured:
            ev_notes.append("one or more per-episode reliability reports unavailable")
        if not prom_captured:
            ev_notes.append("prometheus-exports.json unavailable")
        if not api_log_captured:
            ev_notes.append("api.log unavailable")
        evidence_completeness = {
            "status": "complete" if not ev_notes else "partial",
            "traffic_provenance": traffic_summary.get("provenance", "unavailable"),
            "traffic_completeness": traffic_summary.get("completeness", "unavailable"),
            "reliability_reports_captured": captured_map,
            "prometheus_exports_captured": prom_captured,
            "api_log_captured": api_log_captured,
            "notes": ev_notes,
        }

        inc_ids = sorted({e["incident_id"] for e in episode_summaries if e.get("incident_id")})
        first_ep = episode_summaries[0] if episode_summaries else None
        return {
            "schema_version": SUMMARY_SCHEMA_VERSION,
            "runner_version": RUNNER_VERSION,
            "experiment_id": self._manifest.get("experiment_id"),
            "scenario": self.cfg.scenario["name"],
            "status": status,
            "exit_code": exit_code,
            "error": error_msg,
            "incident_id": inc_ids[0] if len(inc_ids) == 1 else None,
            "incident_ids": inc_ids,
            "opening_event_id": first_ep["opening_event_id"] if first_ep else None,
            "expected_rules": expected_rules,
            "missing_expected_rules": list(self._missing_expected_rules),
            "unexpected_anomalies": list(self._unexpected_anomalies),
            "duplicate_anomalies": list(self._duplicate_anomalies),
            "correlated_into_single_incident": (len(inc_ids) == 1) if episode_summaries else None,
            "opening_stagger_ms": opening_stagger,
            "episodes": episode_summaries,
            "ground_truth_timestamps": {
                "fault_inject_begin_at": inj_begin,
                "fault_inject_end_at": inj_end,
                "fault_clear_begin_at": clear_begin,
                "fault_clear_end_at": clear_end,
            },
            "metrics": {
                "fault_duration_ms": duration_ms(inj_end, clear_end, "fault_inject_or_clear_timestamp_missing"),
                "baseline_anomaly_count": phases.get("baseline", {}).get("baseline_anomaly_count"),
            },
            "traffic": traffic_summary,
            "traffic_by_phase": traffic_by_phase,
            "evidence_completeness": evidence_completeness,
            "cleanup_verified": bool(cln.get("verified_clean", not self._injection_attempted)),
            "operator_intervention_required": bool(cln.get("operator_intervention_required", False)),
            "ambiguous_injection_outcome": bool(self._injection_ambiguous),
            "incident_resolution_claimed": False,
            "is_statistical_average": False,
            "disclaimers": [
                "Single-trial timings are NOT statistical MTTD or MTTR.",
                "fault_removal_to_clearance_ms measures manual/runner fault removal to anomaly clearance, NOT autonomous MTTR.",
                "Anomaly clearance does NOT constitute verified incident resolution.",
                "Ground-truth timestamps are stored here and in manifest.json, not fabricated in the reliability API.",
                TOXIPROXY_CAS_NOTE,
            ],
        }

    # --- Paginated read-only API helpers ---
    def _list_all_incidents(self, max_pages: int = 20) -> list[dict[str, Any]]:
        items: list[dict[str, Any]] = []
        cursor: str | None = None
        for _ in range(max_pages):
            params: dict[str, Any] = {"limit": 100}
            if cursor:
                params["cursor"] = cursor
            url = f"{self.cfg.api_url}/api/v1/incidents?{urllib.parse.urlencode(params)}"
            code, body = self.deps.http.get_json(url, self.cfg.http_timeout_s)
            if code != 200 or not isinstance(body, dict):
                raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "API_ERROR", f"GET /api/v1/incidents failed (HTTP {code})")
            items.extend(body.get("items") or [])
            cursor = body.get("next_cursor")
            if not cursor:
                return items
        raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "API_ERROR", "incident pagination exceeded max_pages")

    def _list_all_anomalies(self, incident_id: str, max_pages: int = 20) -> list[dict[str, Any]]:
        items: list[dict[str, Any]] = []
        cursor: str | None = None
        for _ in range(max_pages):
            params: dict[str, Any] = {"limit": 100}
            if cursor:
                params["cursor"] = cursor
            url = f"{self.cfg.api_url}/api/v1/incidents/{incident_id}/anomalies?{urllib.parse.urlencode(params)}"
            code, body = self.deps.http.get_json(url, self.cfg.http_timeout_s)
            if code != 200 or not isinstance(body, dict):
                raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "API_ERROR", f"GET anomalies for {incident_id} failed (HTTP {code})")
            items.extend(body.get("items") or [])
            cursor = body.get("next_cursor")
            if not cursor:
                return items
        raise ExperimentRunnerError(EXIT_PREFLIGHT_FAILED, "API_ERROR", f"anomaly pagination exceeded max_pages for {incident_id}")

    def _find_new_anomalies(self, known_openings: set[str]) -> list[dict[str, Any]]:
        found: list[dict[str, Any]] = []
        for inc in self._list_all_incidents():
            inc_id = inc.get("incident_id")
            svc = inc.get("service")
            if not inc_id:
                continue
            for anom in self._list_all_anomalies(inc_id):
                oid = anom.get("opening_event_id")
                if oid and oid not in known_openings:
                    enriched = dict(anom)
                    enriched["service"] = svc
                    found.append(enriched)
        return found

    def _inspect_traffic_log(self) -> tuple[int, int]:
        if self._traffic_log_path is None or not self._traffic_log_path.exists():
            return 0, 0
        reqs = 0
        errs = 0
        for line in self._traffic_log_path.read_text(encoding="utf-8", errors="replace").splitlines():
            if " seq=" not in line or " outcome=" not in line:
                continue
            reqs += 1
            if " outcome=http_201 " not in line and " outcome=http_200 " not in line:
                errs += 1
        return reqs, errs


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description="ChaosPilot Phase 10.4.1 multi-scenario controlled experiment runner (dry-run by default).",
    )
    parser.add_argument(
        "--scenario",
        default="latency_1000ms",
        choices=sorted(SCENARIOS),
        help="Allowlisted fault scenario (default: latency_1000ms).",
    )
    parser.add_argument("--execute", action="store_true", help="Actually execute fault injection and traffic (default: dry-run).")
    parser.add_argument("--experiment-id", default=None, help="Explicit unique experiment identifier (default: UTC timestamped).")
    parser.add_argument(
        "--evidence-root",
        default=str(Path.home() / "chaospilot-evidence" / "runner-runs"),
        help="Base directory for persistent experiment evidence (never overwrites existing run dir).",
    )
    parser.add_argument(
        "--repo-root",
        default=str(Path(__file__).resolve().parent.parent),
        help="ChaosPilot repository root containing scripts/.",
    )
    parser.add_argument("--api-url", default="http://127.0.0.1:8080")
    parser.add_argument("--prometheus-url", default="http://127.0.0.1:9090")
    parser.add_argument("--toxiproxy-url", default="http://127.0.0.1:8474")
    parser.add_argument("--order-url", default="http://127.0.0.1:8081/orders")
    parser.add_argument("--api-container", default="chaospilot-chaospilot-api-1")
    parser.add_argument("--baseline-duration-s", type=float, default=70.0)
    parser.add_argument("--baseline-min-requests", type=int, default=20)
    parser.add_argument("--detection-timeout-s", type=float, default=90.0)
    parser.add_argument("--clearance-timeout-s", type=float, default=120.0)
    parser.add_argument("--poll-interval-s", type=float, default=5.0)
    parser.add_argument("--traffic-interval-s", type=float, default=0.5)
    parser.add_argument("--traffic-max-duration-s", type=int, default=600)
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    cfg = RunnerConfig(
        repo_root=Path(args.repo_root),
        evidence_root=Path(args.evidence_root),
        scenario_name=args.scenario,
        experiment_id=args.experiment_id,
        execute=args.execute,
        api_url=args.api_url,
        prometheus_url=args.prometheus_url,
        toxiproxy_url=args.toxiproxy_url,
        order_url=args.order_url,
        api_container=args.api_container,
        baseline_duration_s=args.baseline_duration_s,
        baseline_min_requests=args.baseline_min_requests,
        detection_timeout_s=args.detection_timeout_s,
        clearance_timeout_s=args.clearance_timeout_s,
        poll_interval_s=args.poll_interval_s,
        traffic_interval_s=args.traffic_interval_s,
        traffic_max_duration_s=args.traffic_max_duration_s,
    )
    runner = ExperimentRunner(cfg)
    for sig in (signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, lambda signum, _frame: runner.request_stop(signum))
    try:
        rc, output = runner.run()
    except ValueError as exc:
        print(json.dumps({"status": "INVALID_ARGS", "error": str(exc)}, indent=2), file=sys.stderr)
        return EXIT_INVALID_ARGS
    print(json.dumps(output, indent=2))
    return rc


if __name__ == "__main__":
    raise SystemExit(main())
