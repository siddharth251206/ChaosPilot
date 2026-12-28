"""Deterministic unit tests for scripts/experiment_runner.py v2.0 (Phase 10.4.1).

Uses fake clocks, fake subprocesses, fake locks, and mocked HTTP responses.
Never invokes the real traffic generator, fault injector, Docker, or Gemini.
One isolated test verifies POSIX process-group cleanup using a harmless local
sleep child process inside a temp directory.
"""

from __future__ import annotations

import importlib.util
import json
import math
import os
import signal
import sys
import tempfile
import time
import unittest
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

SCRIPTS_DIR = Path(__file__).resolve().parent.parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

_spec = importlib.util.spec_from_file_location("experiment_runner", SCRIPTS_DIR / "experiment_runner.py")
assert _spec is not None and _spec.loader is not None
er = importlib.util.module_from_spec(_spec)
sys.modules["experiment_runner"] = er
_spec.loader.exec_module(er)


def _expected_toxic(latency_ms: int = 1000, **overrides: Any) -> dict[str, Any]:
    toxic: dict[str, Any] = {
        "name": "chaospilot-latency",
        "type": "latency",
        "stream": "downstream",
        "toxicity": 1.0,
        "attributes": {"latency": latency_ms, "jitter": 0},
    }
    toxic.update(overrides)
    return toxic


def _proxy_doc(*, enabled: bool = True, toxics: list[dict[str, Any]] | None = None, listen: str = "[::]:8666", upstream: str = "payment-service:8082") -> dict[str, Any]:
    return {
        "name": "payment-service",
        "listen": listen,
        "upstream": upstream,
        "enabled": enabled,
        "toxics": toxics if toxics is not None else [],
    }


class FakeClock:
    def __init__(self, start: datetime | None = None) -> None:
        self._now = start or datetime(2026, 12, 24, 18, 0, 0, tzinfo=UTC)
        self._mono = 0.0
        self.on_sleep: Any = None

    def now_utc(self) -> datetime:
        return self._now

    def monotonic(self) -> float:
        return self._mono

    def sleep(self, seconds: float) -> None:
        self._mono += seconds
        self._now += timedelta(seconds=seconds)
        if self.on_sleep is not None:
            self.on_sleep(self._mono, self._now)


class FakeTrafficProcess:
    def __init__(self, log_path: Path, lines: list[str], summary: str, exit_code: int | None = None) -> None:
        self.pid = 4242
        self._log_path = log_path
        self._summary = summary
        self._rc = exit_code
        self.terminated = False
        self.killed = False
        self._log_path.write_text("\n".join(lines) + "\n", encoding="utf-8")

    def poll(self) -> int | None:
        return self._rc

    def terminate(self) -> None:
        self.terminated = True
        self._rc = 0
        with open(self._log_path, "a", encoding="utf-8") as f:
            f.write(self._summary + "\n")

    def kill(self) -> None:
        self.killed = True
        self._rc = -9

    def wait(self, timeout_s: float) -> int | None:
        return self._rc


class FakeLockHandle:
    def __init__(self, owner: FakeLockManager) -> None:
        self._owner = owner
        self.released = False

    def release(self) -> None:
        self.released = True
        self._owner.locked = False


class FakeLockManager:
    def __init__(self, already_locked: bool = False) -> None:
        self.locked = already_locked
        self.acquired = 0
        self.handle: FakeLockHandle | None = None

    def acquire(self, path: Path) -> FakeLockHandle:
        if self.locked:
            raise er.LockError(f"already locked: {path}")
        self.locked = True
        self.acquired += 1
        self.handle = FakeLockHandle(self)
        return self.handle


class FakeCommandRunner:
    def __init__(
        self,
        *,
        proxy_initial: dict[str, Any] | None = None,
        proxy_during: dict[str, Any] | None = None,
        proxy_pre_cleanup: dict[str, Any] | None = None,
        proxy_final: dict[str, Any] | None = None,
        proxy_pre_cleanup_result: er.CommandResult | None = None,
        safety_flags: dict[str, str] | None = None,
        inject_result: er.CommandResult | None = None,
        verify_final_rc: int = 0,
        traffic_lines: list[str] | None = None,
        traffic_summary: str | None = None,
        traffic_exit_code: int | None = None,
    ) -> None:
        self.calls: list[list[str]] = []
        self.proxy_initial = proxy_initial or _proxy_doc()
        self.proxy_during = proxy_during or _proxy_doc(toxics=[_expected_toxic()])
        self.proxy_pre_cleanup = proxy_pre_cleanup
        self.proxy_final = proxy_final or _proxy_doc()
        self.proxy_pre_cleanup_result = proxy_pre_cleanup_result
        self.safety_flags = safety_flags or {
            "CHAOSPILOT_AUTO_DISPATCH_ENABLED": "false",
            "CHAOSPILOT_RECOVERY_ENABLED": "false",
            "CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED": "false",
        }
        self.inject_result = inject_result or er.CommandResult(0, "action=created\n", "")
        self.verify_final_rc = verify_final_rc
        self.status_calls = 0
        self.traffic_lines = traffic_lines if traffic_lines is not None else [
            f"2026-12-24T17:59:{i:02d}Z seq={i} req_id=cp-{i} status=201 outcome=http_201 latency_ms=2.10"
            for i in range(1, 26)
        ]
        self.traffic_summary = traffic_summary or (
            "--- Summary ---\n"
            "total=25 http_2xx=25 http_402=0 http_4xx_other=0 http_5xx=0 transport_errors=0\n"
            "elapsed_s=12.500 effective_rps=2.000 latency_ms_min=1.20 latency_ms_avg=2.10 latency_ms_max=4.50"
        )
        self.traffic_exit_code = traffic_exit_code
        self.traffic_proc: FakeTrafficProcess | None = None

    def run(self, argv: list[str], timeout_s: float) -> er.CommandResult:
        self.calls.append(argv)
        joined = " ".join(argv)
        if argv[0].endswith("fault-status.sh"):
            self.status_calls += 1
            if self.status_calls == 1:
                return er.CommandResult(0, json.dumps(self.proxy_initial), "")
            if self.status_calls == 2:
                if self.inject_result.returncode == 0 and not self.inject_result.timed_out:
                    return er.CommandResult(0, json.dumps(self.proxy_during), "")
                if self.proxy_pre_cleanup_result is not None:
                    return self.proxy_pre_cleanup_result
                pre = self.proxy_pre_cleanup if self.proxy_pre_cleanup is not None else self.proxy_during
                return er.CommandResult(0, json.dumps(pre), "")
            if self.status_calls == 3 and self.inject_result.returncode == 0 and not self.inject_result.timed_out:
                if self.proxy_pre_cleanup_result is not None:
                    return self.proxy_pre_cleanup_result
                pre = self.proxy_pre_cleanup if self.proxy_pre_cleanup is not None else self.proxy_during
                return er.CommandResult(0, json.dumps(pre), "")
            if self.verify_final_rc != 0:
                return er.CommandResult(self.verify_final_rc, "", "verify failed")
            return er.CommandResult(0, json.dumps(self.proxy_final), "")
        if argv[0].endswith("fault-inject.sh"):
            return self.inject_result
        if argv[:2] == ["docker", "exec"] and argv[-1] == "env":
            env_lines = [f"{k}={v}" for k, v in self.safety_flags.items()]
            env_lines.append("SECRET_SHOULD_NEVER_BE_LOGGED=supersecretvalue")
            return er.CommandResult(0, "\n".join(env_lines) + "\n", "")
        if argv[:2] == ["docker", "logs"]:
            return er.CommandResult(0, '{"msg":"api log line"}\n', "")
        if argv[0] == "git" and "rev-parse" in joined:
            return er.CommandResult(0, "42f90a7deadbeef\n", "")
        return er.CommandResult(0, "", "")

    def start_traffic(self, argv: list[str], log_path: Path) -> FakeTrafficProcess:
        self.calls.append(argv)
        self.traffic_proc = FakeTrafficProcess(log_path, self.traffic_lines, self.traffic_summary, self.traffic_exit_code)
        return self.traffic_proc


class FakeHttpClient:
    def __init__(self, delete_result: tuple[int, str] = (204, ""), post_result: tuple[int, str] = (200, "")) -> None:
        self.requests: list[str] = []
        self.deletes: list[str] = []
        self.posts: list[tuple[str, dict[str, Any]]] = []
        self.delete_result = delete_result
        self.post_result = post_result
        self.ready = True
        self.targets = [
            {"labels": {"job": "order-service"}, "health": "up"},
            {"labels": {"job": "payment-service"}, "health": "up"},
        ]
        self.incidents: list[dict[str, Any]] = [
            {
                "incident_id": "inc-hist-open",
                "service": "order-service",
                "status": "OPEN",
                "active_anomaly_count": 0,
                "total_anomaly_count": 1,
            }
        ]
        self.anomalies_by_incident: dict[str, list[dict[str, Any]]] = {
            "inc-hist-open": [
                {
                    "incident_id": "inc-hist-open",
                    "rule_id": "http_p95_latency",
                    "opening_event_id": "anom-" + "0" * 64,
                    "clearing_event_id": "anom-" + "1" * 64,
                    "opened_at": "2026-12-23T18:11:36Z",
                    "cleared_at": "2026-12-24T16:53:34Z",
                }
            ]
        }
        self.reliability_reports: dict[str, dict[str, Any]] = {}

    def get_json(self, url: str, timeout_s: float) -> tuple[int, Any]:
        self.requests.append(url)
        if url.endswith("/readyz"):
            return (200, {"status": "ready"}) if self.ready else (503, {"status": "not_ready"})
        if "/api/v1/targets" in url:
            return 200, {"status": "success", "data": {"activeTargets": self.targets}}
        if "/api/v1/query_range" in url:
            return 200, {"status": "success", "data": {"resultType": "matrix", "result": []}}
        if "/reliability?" in url:
            for oid, doc in self.reliability_reports.items():
                if oid in url:
                    return 200, doc
            return 404, {"error": "not_found"}
        if "/anomalies?" in url:
            for inc_id, rows in self.anomalies_by_incident.items():
                if f"/incidents/{inc_id}/anomalies" in url:
                    return 200, {"items": rows}
            return 200, {"items": []}
        if "/api/v1/incidents?" in url:
            return 200, {"items": self.incidents}
        return 404, {"error": "unknown"}

    def delete(self, url: str, timeout_s: float) -> tuple[int, str]:
        self.deletes.append(url)
        return self.delete_result

    def post_json(self, url: str, payload: dict[str, Any], timeout_s: float) -> tuple[int, str]:
        self.posts.append((url, payload))
        return self.post_result


class ExperimentRunnerTest(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)
        self.evidence_root = self.tmp / "evidence"
        self.lock_path = self.tmp / ".runner.lock"

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def _cfg(
        self,
        *,
        scenario_name: str = "latency_1000ms",
        execute: bool = True,
        exp_id: str = "exp-test-001",
        **kwargs: Any,
    ) -> er.RunnerConfig:
        params: dict[str, Any] = {
            "repo_root": SCRIPTS_DIR.parent,
            "evidence_root": self.evidence_root,
            "scenario_name": scenario_name,
            "experiment_id": exp_id,
            "execute": execute,
            "lock_path": self.lock_path,
            "baseline_duration_s": 10.0,
            "baseline_min_requests": 20,
            "detection_timeout_s": 30.0,
            "clearance_timeout_s": 30.0,
            "poll_interval_s": 5.0,
        }
        params.update(kwargs)
        return er.RunnerConfig(**params)

    def test_scenario_allowlist_and_tamper_rejection(self) -> None:
        for name in ("latency_1000ms", "timeout_3000ms", "disconnect"):
            rc, plan = er.ExperimentRunner(
                self._cfg(scenario_name=name, execute=False, exp_id=f"dry-{name}"),
                er.RunnerDeps(FakeClock(), FakeHttpClient(), FakeCommandRunner(), FakeLockManager()),
            ).run()
            self.assertEqual(rc, er.EXIT_OK)
            self.assertEqual(plan["mode"], "dry_run")
            self.assertEqual(plan["summary_schema_version"], "2.0")
            self.assertEqual(plan["scenario"]["name"], name)
        with self.assertRaises(ValueError):
            self._cfg(scenario_name="arbitrary_fault").validate()
        tampered = er.get_scenario("latency_1000ms")
        tampered["proxy"] = "other-service"
        with self.assertRaises(ValueError):
            er.RunnerConfig(repo_root=SCRIPTS_DIR.parent, evidence_root=self.evidence_root, scenario=tampered).validate()

    def test_dry_run_performs_no_mutations(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner()
        lock = FakeLockManager()
        rc, plan = er.ExperimentRunner(self._cfg(execute=False), er.RunnerDeps(FakeClock(), http, cmds, lock)).run()
        self.assertEqual(rc, er.EXIT_OK)
        self.assertEqual(plan["mode"], "dry_run")
        self.assertEqual(http.requests, [])
        self.assertEqual(http.deletes, [])
        self.assertEqual(http.posts, [])
        self.assertEqual(cmds.calls, [])
        self.assertEqual(lock.acquired, 0)

    def test_non_local_endpoint_and_non_finite_timings_rejected(self) -> None:
        with self.assertRaises(ValueError):
            self._cfg(toxiproxy_url="http://example.com:8474").validate()
        with self.assertRaises(ValueError):
            self._cfg(api_url="http://10.0.0.5:8080").validate()
        with self.assertRaises(ValueError):
            self._cfg(detection_timeout_s=math.inf).validate()
        with self.assertRaises(ValueError):
            self._cfg(poll_interval_s=math.nan).validate()

    def test_experiment_id_path_traversal_and_symlink_escape_rejected(self) -> None:
        for bad_id in ("../escape", "a..b", "foo/bar", "foo\\bar", "exp.", ".hidden", "x"):
            with self.assertRaises(ValueError, msg=f"should reject {bad_id!r}"):
                self._cfg(exp_id=bad_id).validate()
        self.evidence_root.mkdir(parents=True)
        outside = self.tmp / "outside"
        outside.mkdir()
        (self.evidence_root / "exp-symlink-01").symlink_to(outside)
        with self.assertRaises(ValueError):
            er.ExperimentRunner(
                self._cfg(exp_id="exp-symlink-01"),
                er.RunnerDeps(FakeClock(), FakeHttpClient(), FakeCommandRunner(), FakeLockManager()),
            ).run()

    def test_unsafe_flags_block_execution(self) -> None:
        cmds = FakeCommandRunner(safety_flags={
            "CHAOSPILOT_AUTO_DISPATCH_ENABLED": "true",
            "CHAOSPILOT_RECOVERY_ENABLED": "false",
            "CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED": "false",
        })
        rc, out = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), cmds, FakeLockManager())).run()
        self.assertEqual(rc, er.EXIT_PREFLIGHT_FAILED)
        self.assertEqual(out["status"], "PREFLIGHT_FAILED")
        self.assertFalse(any(c[0].endswith("fault-inject.sh") for c in cmds.calls))

    def test_existing_toxics_block_execution(self) -> None:
        cmds = FakeCommandRunner(proxy_initial=_proxy_doc(toxics=[{"name": "other-toxic"}]))
        rc, out = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), cmds, FakeLockManager())).run()
        self.assertEqual(rc, er.EXIT_PREFLIGHT_FAILED)
        self.assertIn("existing toxics", out["error"])

    def test_concurrent_run_prevented_by_lock(self) -> None:
        rc, out = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), FakeCommandRunner(), FakeLockManager(already_locked=True))).run()
        self.assertEqual(rc, er.EXIT_LOCKED)
        self.assertEqual(out["status"], "LOCKED")

    def test_evidence_directory_collision_refused(self) -> None:
        colliding = self.evidence_root / "exp-test-001"
        colliding.mkdir(parents=True)
        sentinel = colliding / "keep.txt"
        sentinel.write_text("do not overwrite", encoding="utf-8")
        rc, out = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), FakeCommandRunner(), FakeLockManager())).run()
        self.assertEqual(rc, er.EXIT_PREFLIGHT_FAILED)
        self.assertIn("already exists", out["error"])
        self.assertEqual(sentinel.read_text(encoding="utf-8"), "do not overwrite")

    def test_baseline_failure_on_anomaly_and_errors(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner()
        clock = FakeClock()

        def inject_baseline_anomaly(mono: float, _now: datetime) -> None:
            if mono >= 5.0:
                http.anomalies_by_incident["inc-hist-open"].append({
                    "incident_id": "inc-hist-open",
                    "rule_id": "http_p95_latency",
                    "opening_event_id": "anom-" + "a" * 64,
                    "opened_at": "2026-12-24T18:00:05Z",
                    "cleared_at": None,
                })

        clock.on_sleep = inject_baseline_anomaly
        rc, _ = er.ExperimentRunner(self._cfg(exp_id="exp-base-anom"), er.RunnerDeps(clock, http, cmds, FakeLockManager())).run()
        self.assertEqual(rc, er.EXIT_BASELINE_FAILED)
        self.assertFalse(any(c[0].endswith("fault-inject.sh") for c in cmds.calls))
        self.assertTrue(cmds.traffic_proc and cmds.traffic_proc.terminated)

        # Non-2xx baseline error aborts before fault injection
        cmds_err = FakeCommandRunner(traffic_lines=[
            "2026-12-24T17:59:01Z seq=1 req_id=cp-1 status=500 outcome=http_500 latency_ms=2.10"
        ])
        rc_err, _ = er.ExperimentRunner(self._cfg(exp_id="exp-base-err"), er.RunnerDeps(FakeClock(), FakeHttpClient(), cmds_err, FakeLockManager())).run()
        self.assertEqual(rc_err, er.EXIT_BASELINE_FAILED)
        self.assertFalse(any(c[0].endswith("fault-inject.sh") for c in cmds_err.calls))

    def test_latency_preserves_unrelated_managed_prefix_toxic(self) -> None:
        http = FakeHttpClient()
        other_managed = _expected_toxic(latency_ms=500, name="chaospilot-other")
        external = {"name": "external-toxic", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": {"rate": 100}}
        cmds = FakeCommandRunner(
            proxy_pre_cleanup=_proxy_doc(toxics=[_expected_toxic(), other_managed, external]),
            proxy_final=_proxy_doc(toxics=[other_managed, external]),
        )
        clock = FakeClock()
        new_oid = "anom-" + "b" * 64

        def hook(mono: float, _now: datetime) -> None:
            rows = http.anomalies_by_incident["inc-hist-open"]
            if mono >= 15.0 and not any(a["opening_event_id"] == new_oid for a in rows):
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_p95_latency", "opening_event_id": new_oid, "opened_at": "2026-12-24T18:00:15Z", "cleared_at": None})
                http.reliability_reports[new_oid] = {"schema_version": "1.0", "anomaly": {"opening_event_id": new_oid, "first_observed_at": "2026-12-24T18:00:05Z", "confirmed_at": "2026-12-24T18:00:15Z", "breach_confirmation_ms": {"value_ms": 10000.0}}}
            if mono >= 25.0:
                for a in rows:
                    if a["opening_event_id"] == new_oid:
                        a["cleared_at"] = "2026-12-24T18:00:25Z"
                        a["clearing_event_id"] = "anom-" + "c" * 64
                        http.reliability_reports[new_oid]["anomaly"]["cleared_at"] = "2026-12-24T18:00:25Z"

        clock.on_sleep = hook
        rc, out = er.ExperimentRunner(self._cfg(exp_id="exp-lat-preserve"), er.RunnerDeps(clock, http, cmds, FakeLockManager())).run()
        self.assertEqual(rc, er.EXIT_OK, out)
        self.assertFalse(any(c[0].endswith("fault-clear.sh") for c in cmds.calls))
        self.assertEqual(http.deletes, ["http://127.0.0.1:8474/proxies/payment-service/toxics/chaospilot-latency"])
        manifest = json.loads((Path(out["evidence_dir"]) / "manifest.json").read_text(encoding="utf-8"))
        self.assertNotIn("supersecretvalue", json.dumps(manifest))
        self.assertEqual(manifest["phases"]["cleanup"]["other_managed_prefix_toxics_preserved"], ["chaospilot-other"])
        self.assertIn("external-toxic", manifest["phases"]["cleanup"]["other_toxics_preserved"])

    def test_timeout_3000ms_both_rules_stagger_and_independent_clearance(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner(proxy_during=_proxy_doc(toxics=[_expected_toxic(latency_ms=3000)]))
        clock = FakeClock()
        lat_oid = "anom-" + "a" * 64
        err_oid = "anom-" + "b" * 64
        delete_seen_at: list[float] = []
        orig_delete = http.delete

        def tracking_delete(url: str, timeout_s: float) -> tuple[int, str]:
            delete_seen_at.append(clock.monotonic())
            return orig_delete(url, timeout_s)

        http.delete = tracking_delete  # type: ignore[method-assign]

        def hook(mono: float, _now: datetime) -> None:
            rows = http.anomalies_by_incident["inc-hist-open"]
            if mono >= 15.0 and not any(a["opening_event_id"] == lat_oid for a in rows):
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_p95_latency", "opening_event_id": lat_oid, "opened_at": "2026-12-24T18:00:15Z", "cleared_at": None})
                http.reliability_reports[lat_oid] = {"schema_version": "1.0", "anomaly": {"opening_event_id": lat_oid, "first_observed_at": "2026-12-24T18:00:05Z", "confirmed_at": "2026-12-24T18:00:15Z", "breach_confirmation_ms": {"value_ms": 10000.0}}}
            if mono >= 25.0 and not any(a["opening_event_id"] == err_oid for a in rows):
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_error_ratio_5xx", "opening_event_id": err_oid, "opened_at": "2026-12-24T18:00:25Z", "cleared_at": None})
                http.reliability_reports[err_oid] = {"schema_version": "1.0", "anomaly": {"opening_event_id": err_oid, "first_observed_at": "2026-12-24T18:00:15Z", "confirmed_at": "2026-12-24T18:00:25Z", "breach_confirmation_ms": {"value_ms": 10000.0}}}
            if mono >= 35.0:
                for a in rows:
                    if a["opening_event_id"] == err_oid:
                        a["cleared_at"] = "2026-12-24T18:00:35Z"
                        a["clearing_event_id"] = "anom-" + "c" * 64
                        http.reliability_reports[err_oid]["anomaly"]["cleared_at"] = "2026-12-24T18:00:35Z"
            if mono >= 45.0:
                for a in rows:
                    if a["opening_event_id"] == lat_oid:
                        a["cleared_at"] = "2026-12-24T18:00:45Z"
                        a["clearing_event_id"] = "anom-" + "d" * 64
                        http.reliability_reports[lat_oid]["anomaly"]["cleared_at"] = "2026-12-24T18:00:45Z"

        clock.on_sleep = hook
        rc, out = er.ExperimentRunner(
            self._cfg(scenario_name="timeout_3000ms", exp_id="exp-timeout-both"),
            er.RunnerDeps(clock, http, cmds, FakeLockManager()),
        ).run()
        self.assertEqual(rc, er.EXIT_OK, out)
        self.assertEqual(delete_seen_at, [25.0])
        summary = json.loads((Path(out["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertEqual(summary["schema_version"], "2.0")
        self.assertTrue(summary["correlated_into_single_incident"])
        self.assertEqual(summary["opening_stagger_ms"]["value_ms"], 10000.0)
        self.assertEqual(len(summary["episodes"]), 2)
        self.assertEqual(summary["evidence_completeness"]["status"], "complete")

    def test_timeout_3000ms_only_one_rule_opens_times_out_and_preserves_missing(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner(proxy_during=_proxy_doc(toxics=[_expected_toxic(latency_ms=3000)]))
        clock = FakeClock()
        lat_oid = "anom-" + "e" * 64

        def hook(mono: float, _now: datetime) -> None:
            rows = http.anomalies_by_incident["inc-hist-open"]
            if mono >= 15.0 and not any(a["opening_event_id"] == lat_oid for a in rows):
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_p95_latency", "opening_event_id": lat_oid, "opened_at": "2026-12-24T18:00:15Z", "cleared_at": None})

        clock.on_sleep = hook
        rc, out = er.ExperimentRunner(
            self._cfg(scenario_name="timeout_3000ms", exp_id="exp-timeout-one"),
            er.RunnerDeps(clock, http, cmds, FakeLockManager()),
        ).run()
        self.assertEqual(rc, er.EXIT_DETECTION_TIMEOUT)
        self.assertTrue(out["cleanup_verified"])
        summary = json.loads((Path(out["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertEqual(summary["missing_expected_rules"], ["http_error_ratio_5xx"])
        self.assertEqual(len(summary["episodes"]), 1)

    def test_unexpected_and_duplicate_anomalies_recorded(self) -> None:
        # Unexpected rule
        http1 = FakeHttpClient()
        clock1 = FakeClock()

        def wrong_rule(mono: float, _now: datetime) -> None:
            if mono >= 15.0:
                http1.anomalies_by_incident["inc-hist-open"].append({
                    "incident_id": "inc-hist-open",
                    "rule_id": "http_error_ratio_5xx",
                    "opening_event_id": "anom-" + "9" * 64,
                    "opened_at": "2026-12-24T18:00:15Z",
                    "cleared_at": None,
                })

        clock1.on_sleep = wrong_rule
        rc1, out1 = er.ExperimentRunner(self._cfg(exp_id="exp-unexpected"), er.RunnerDeps(clock1, http1, FakeCommandRunner(), FakeLockManager())).run()
        self.assertEqual(rc1, er.EXIT_UNEXPECTED_ANOMALY)
        s1 = json.loads((Path(out1["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertEqual(len(s1["unexpected_anomalies"]), 1)

        # Duplicate opening for same rule in timeout_3000ms before second rule arrives
        http2 = FakeHttpClient()
        clock2 = FakeClock()

        def dup_rule(mono: float, _now: datetime) -> None:
            rows = http2.anomalies_by_incident["inc-hist-open"]
            if mono >= 15.0 and len(rows) == 1:
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_p95_latency", "opening_event_id": "anom-" + "4" * 64, "opened_at": "2026-12-24T18:00:15Z", "cleared_at": None})
            if mono >= 20.0 and len(rows) == 2:
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_p95_latency", "opening_event_id": "anom-" + "5" * 64, "opened_at": "2026-12-24T18:00:20Z", "cleared_at": None})

        clock2.on_sleep = dup_rule
        cmds2 = FakeCommandRunner(proxy_during=_proxy_doc(toxics=[_expected_toxic(latency_ms=3000)]))
        rc2, out2 = er.ExperimentRunner(self._cfg(scenario_name="timeout_3000ms", exp_id="exp-duplicate"), er.RunnerDeps(clock2, http2, cmds2, FakeLockManager())).run()
        self.assertEqual(rc2, er.EXIT_UNEXPECTED_ANOMALY)
        s2 = json.loads((Path(out2["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertEqual(len(s2["duplicate_anomalies"]), 1)
        self.assertTrue(out2["cleanup_verified"])

    def test_disconnect_injection_safe_restore_requires_clean_proxy(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner(
            proxy_initial=_proxy_doc(enabled=True, toxics=[]),
            proxy_during=_proxy_doc(enabled=False, toxics=[]),
            proxy_pre_cleanup=_proxy_doc(enabled=False, toxics=[]),
            proxy_final=_proxy_doc(enabled=True, toxics=[]),
        )
        clock = FakeClock()
        err_oid = "anom-" + "7" * 64

        def hook(mono: float, _now: datetime) -> None:
            rows = http.anomalies_by_incident["inc-hist-open"]
            if mono >= 15.0 and not any(a["opening_event_id"] == err_oid for a in rows):
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_error_ratio_5xx", "opening_event_id": err_oid, "opened_at": "2026-12-24T18:00:15Z", "cleared_at": None})
                http.reliability_reports[err_oid] = {"schema_version": "1.0", "anomaly": {"opening_event_id": err_oid, "first_observed_at": "2026-12-24T18:00:05Z", "confirmed_at": "2026-12-24T18:00:15Z", "breach_confirmation_ms": {"value_ms": 10000.0}}}
            if mono >= 25.0:
                for a in rows:
                    if a["opening_event_id"] == err_oid:
                        a["cleared_at"] = "2026-12-24T18:00:25Z"
                        a["clearing_event_id"] = "anom-" + "8" * 64
                        http.reliability_reports[err_oid]["anomaly"]["cleared_at"] = "2026-12-24T18:00:25Z"

        clock.on_sleep = hook
        rc, out = er.ExperimentRunner(
            self._cfg(scenario_name="disconnect", exp_id="exp-disconnect-ok"),
            er.RunnerDeps(clock, http, cmds, FakeLockManager()),
        ).run()
        self.assertEqual(rc, er.EXIT_OK, out)
        self.assertEqual(http.deletes, [])
        self.assertEqual(http.posts, [("http://127.0.0.1:8474/proxies/payment-service", {"enabled": True})])
        self.assertFalse(any(c[0].endswith("fault-clear.sh") for c in cmds.calls))
        manifest = json.loads((Path(out["evidence_dir"]) / "manifest.json").read_text(encoding="utf-8"))
        self.assertIn("compare-and-swap", manifest["phases"]["cleanup"]["cas_limitation"])

    def test_disconnect_refuses_restore_on_identity_change_or_any_unexpected_toxic(self) -> None:
        unrelated = {"name": "external-bw", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": {"rate": 50}}
        cases = [
            ("upstream_changed", _proxy_doc(enabled=False, upstream="other-service:9999")),
            ("listen_changed", _proxy_doc(enabled=False, listen="[::]:9999")),
            ("unexpected_managed_toxic", _proxy_doc(enabled=False, toxics=[_expected_toxic()])),
            ("unexpected_unrelated_toxic", _proxy_doc(enabled=False, toxics=[unrelated])),
        ]
        for label, bad_state in cases:
            with self.subTest(label=label):
                http = FakeHttpClient()
                cmds = FakeCommandRunner(proxy_initial=_proxy_doc(enabled=True), proxy_during=bad_state)
                rc, out = er.ExperimentRunner(
                    self._cfg(scenario_name="disconnect", exp_id=f"exp-disc-{label}"),
                    er.RunnerDeps(FakeClock(), http, cmds, FakeLockManager()),
                ).run()
                self.assertEqual(rc, er.EXIT_OPERATOR_INTERVENTION)
                self.assertTrue(out["operator_intervention_required"])
                self.assertEqual(http.posts, [], "must never re-enable proxy on unexpected state")
                self.assertEqual(http.deletes, [], "must preserve observed toxics")

    def test_targeted_latency_cleanup_refuses_all_mismatches_and_disabled_proxy(self) -> None:
        cases = [
            ("wrong_latency", _expected_toxic(latency_ms=3000)),
            ("wrong_jitter", _expected_toxic(attributes={"latency": 1000, "jitter": 50})),
            ("wrong_toxicity", _expected_toxic(toxicity=0.5)),
            ("wrong_stream", _expected_toxic(stream="upstream")),
            ("wrong_type", _expected_toxic(type="bandwidth", attributes={"rate": 1000})),
            ("bool_latency", _expected_toxic(attributes={"latency": True, "jitter": 0})),
        ]
        for label, bad_toxic in cases:
            with self.subTest(label=label):
                http = FakeHttpClient()
                cmds = FakeCommandRunner(proxy_pre_cleanup=_proxy_doc(enabled=True, toxics=[bad_toxic]))
                rc, out = er.ExperimentRunner(
                    self._cfg(exp_id=f"exp-mm-{label}"),
                    er.RunnerDeps(FakeClock(), http, cmds, FakeLockManager()),
                ).run()
                self.assertEqual(rc, er.EXIT_OPERATOR_INTERVENTION)
                self.assertTrue(out["operator_intervention_required"])
                self.assertEqual(http.deletes, [])

        http_d = FakeHttpClient()
        cmds_d = FakeCommandRunner(proxy_pre_cleanup=_proxy_doc(enabled=False, toxics=[_expected_toxic()]))
        rc_d, _ = er.ExperimentRunner(self._cfg(exp_id="exp-disabled"), er.RunnerDeps(FakeClock(), http_d, cmds_d, FakeLockManager())).run()
        self.assertEqual(rc_d, er.EXIT_OPERATOR_INTERVENTION)
        self.assertEqual(http_d.deletes, [])

    def test_ambiguous_injection_inspects_before_cleanup(self) -> None:
        # Unreachable pre-cleanup -> refuses blind mutation
        http_a = FakeHttpClient()
        cmds_a = FakeCommandRunner(
            inject_result=er.CommandResult(124, "", "timed out", timed_out=True),
            proxy_pre_cleanup_result=er.CommandResult(1, "", "connection refused"),
        )
        rc_a, out_a = er.ExperimentRunner(
            self._cfg(exp_id="exp-ambig-unreach"),
            er.RunnerDeps(FakeClock(), http_a, cmds_a, FakeLockManager()),
        ).run()
        self.assertEqual(rc_a, er.EXIT_OPERATOR_INTERVENTION)
        self.assertEqual(http_a.deletes, [])
        self.assertTrue(json.loads((Path(out_a["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))["ambiguous_injection_outcome"])

        # Absent target toxic -> zero DELETEs, preserves ambiguous flag
        http_b = FakeHttpClient()
        cmds_b = FakeCommandRunner(
            inject_result=er.CommandResult(124, "", "timed out", timed_out=True),
            proxy_pre_cleanup=_proxy_doc(enabled=True, toxics=[]),
        )
        rc_b, out_b = er.ExperimentRunner(
            self._cfg(exp_id="exp-ambig-absent"),
            er.RunnerDeps(FakeClock(), http_b, cmds_b, FakeLockManager()),
        ).run()
        self.assertEqual(rc_b, er.EXIT_INJECTION_FAILED)
        self.assertEqual(out_b["status"], "INJECTION_AMBIGUOUS")
        self.assertEqual(http_b.deletes, [])

        # Mismatched target toxic -> refuses DELETE, operator intervention
        http_c = FakeHttpClient()
        cmds_c = FakeCommandRunner(
            inject_result=er.CommandResult(124, "", "timed out", timed_out=True),
            proxy_pre_cleanup=_proxy_doc(enabled=True, toxics=[_expected_toxic(latency_ms=2500)]),
        )
        rc_c, out_c = er.ExperimentRunner(
            self._cfg(exp_id="exp-ambig-mismatch"),
            er.RunnerDeps(FakeClock(), http_c, cmds_c, FakeLockManager()),
        ).run()
        self.assertEqual(rc_c, er.EXIT_OPERATOR_INTERVENTION)
        self.assertTrue(out_c["operator_intervention_required"])
        self.assertEqual(http_c.deletes, [])

    def test_phase_traffic_evaluation_handles_duration_overlap_and_expected_504_502(self) -> None:
        log = (
            "2026-12-24T18:00:05Z seq=1 req_id=r1 status=201 outcome=http_201 latency_ms=2.0\n"  # strictly baseline
            "2026-12-24T18:00:09Z seq=2 req_id=r2 status=201 outcome=http_201 latency_ms=2000.0\n"  # initiated 09Z, spans past 10.1Z -> ambiguous!
            "2026-12-24T18:00:15Z seq=3 req_id=r3 status=504 outcome=http_504 latency_ms=2001.0\n"  # strictly fault (expected 504)
            "2026-12-24T18:00:16Z seq=4 req_id=r4 status=201 outcome=http_201 latency_ms=200.0\n"  # strictly fault (expected 201)
            "2026-12-24T18:00:24Z seq=5 req_id=r5 status=504 outcome=http_504 latency_ms=2000.0\n"  # initiated 24Z, spans past 25.1Z -> ambiguous!
            "2026-12-24T18:00:30Z seq=6 req_id=r6 status=201 outcome=http_201 latency_ms=2.0\n"  # strictly post_fault
        )
        res = er.evaluate_traffic_by_phase(
            log,
            inject_begin_at="2026-12-24T18:00:10.100Z",
            inject_end_at="2026-12-24T18:00:10.200Z",
            clear_begin_at="2026-12-24T18:00:25.100Z",
            clear_end_at="2026-12-24T18:00:25.200Z",
            expected_fault_http_codes=[201, 504],
        )
        self.assertTrue(res["available"])
        self.assertEqual(res["timestamp_semantics"], "request_initiation_whole_second_plus_latency_ms")
        self.assertEqual(res["phases"]["baseline"]["total"], 1)
        self.assertEqual(res["phases"]["ambiguous_boundary"]["total"], 2)
        self.assertEqual(res["phases"]["fault"]["total"], 2)
        self.assertEqual(res["phases"]["fault"]["expected_fault_responses"], 2)
        self.assertEqual(res["phases"]["fault"]["unexpected_responses"], 0)
        self.assertEqual(res["phases"]["post_fault"]["total"], 1)
        self.assertEqual(res["phases"]["post_fault"]["unexpected_responses"], 0)

    def test_completed_run_separates_execution_success_from_partial_evidence(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner(traffic_summary="Terminated")
        clock = FakeClock()
        new_oid = "anom-" + "f" * 64

        def detect_and_clear(mono: float, _now: datetime) -> None:
            rows = http.anomalies_by_incident["inc-hist-open"]
            if mono >= 15.0 and not any(a["opening_event_id"] == new_oid for a in rows):
                rows.append({"incident_id": "inc-hist-open", "rule_id": "http_p95_latency", "opening_event_id": new_oid, "opened_at": "2026-12-24T18:00:15Z", "cleared_at": None})
            if mono >= 25.0:
                for a in rows:
                    if a["opening_event_id"] == new_oid:
                        a["cleared_at"] = "2026-12-24T18:00:25Z"

        clock.on_sleep = detect_and_clear
        rc, out = er.ExperimentRunner(self._cfg(exp_id="exp-partial-ev"), er.RunnerDeps(clock, http, cmds, FakeLockManager())).run()
        self.assertEqual(rc, er.EXIT_OK)
        self.assertEqual(out["evidence_completeness"], "partial")
        summary = json.loads((Path(out["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertEqual(summary["traffic"]["provenance"], "derived_from_records")
        self.assertIsNone(summary["traffic"]["elapsed_s"])

    def test_interrupted_execution_runs_targeted_cleanup(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner()
        clock = FakeClock()
        runner = er.ExperimentRunner(self._cfg(), er.RunnerDeps(clock, http, cmds, FakeLockManager()))

        def send_sigterm(mono: float, _now: datetime) -> None:
            if mono >= 15.0:
                runner.request_stop(signal.SIGTERM)

        clock.on_sleep = send_sigterm
        rc, out = runner.run()
        self.assertEqual(rc, er.EXIT_INTERRUPTED)
        self.assertTrue(out["cleanup_verified"])
        self.assertEqual(http.deletes, ["http://127.0.0.1:8474/proxies/payment-service/toxics/chaospilot-latency"])

    def test_subprocess_traffic_handle_terminates_entire_process_group(self) -> None:
        pid_file = self.tmp / "child.pid"
        log_path = self.tmp / "pg.log"
        code = (
            f"import subprocess, time; "
            f"c = subprocess.Popen(['sleep', '30']); "
            f"open({str(pid_file)!r}, 'w').write(str(c.pid)); "
            f"time.sleep(30)"
        )
        handle = er.SubprocessCommandRunner().start_traffic([sys.executable, "-c", code], log_path)
        try:
            deadline = time.monotonic() + 3.0
            while not pid_file.exists() and time.monotonic() < deadline:
                time.sleep(0.05)
            child_pid = int(pid_file.read_text(encoding="utf-8").strip())
            self.assertEqual(os.getpgid(handle.pid), handle.pid)
            handle.terminate()
            handle.wait(3.0)
            child_alive = True
            for _ in range(20):
                try:
                    os.kill(child_pid, 0)
                    time.sleep(0.05)
                except ProcessLookupError:
                    child_alive = False
                    break
            self.assertFalse(child_alive)
        finally:
            if handle.poll() is None:
                handle.kill()
                handle.wait(2.0)

    def test_traffic_parser_provenance_and_edge_cases(self) -> None:
        self.assertEqual(
            er.duration_ms("2026-12-24T17:40:09.997374692Z", "2026-12-24T17:41:19.773201Z", "missing"),
            {"value_ms": 69775.826308},
        )
        full_log = (
            "2026-12-24T18:00:00Z seq=1 req_id=r1 status=201 outcome=http_201 latency_ms=2.00\n"
            "--- Summary ---\n"
            "total=1 http_2xx=1 http_402=0 http_4xx_other=0 http_5xx=0 transport_errors=0\n"
            "elapsed_s=0.500 effective_rps=2.000 latency_ms_min=2.00 latency_ms_avg=2.00 latency_ms_max=2.00\n"
        )
        s_full = er.parse_traffic_summary(full_log)
        self.assertEqual(s_full["provenance"], "script_summary")
        self.assertEqual(s_full["completeness"], "complete")

        no_footer = (
            "2026-12-24T18:00:00Z seq=1 req_id=r1 status=201 outcome=http_201 latency_ms=2.0\n"
            "2026-12-24T18:00:02Z seq=2 req_id=r2 status=502 outcome=http_502 latency_ms=3.0\n"
            "2026-12-24T18:00:04Z seq=3 req_id=r3 status=000 outcome=transport_error(curl_rc=28) latency_ms=5000.0\n"
            "Terminated\n"
        )
        parsed = er.parse_traffic_summary(no_footer)
        self.assertEqual(parsed["provenance"], "derived_from_records")
        self.assertEqual(parsed["completeness"], "partial")
        self.assertIsNone(parsed["elapsed_s"])
        self.assertEqual(parsed["http_status_counts"], {"201": 1, "502": 1})
        self.assertEqual(parsed["latency_ms_max"], 3.0)

        self.assertEqual(er.parse_traffic_summary("")["provenance"], "unavailable")
        self.assertEqual(er.parse_traffic_summary("truncated\ngarbage\n")["malformed_or_ignored_lines"], 2)
        s_dup = er.parse_traffic_summary(
            "2026-12-24T18:00:00Z seq=1 req_id=dup1 status=201 outcome=http_201 latency_ms=2.0\n"
            "2026-12-24T18:00:01Z seq=2 req_id=dup1 status=201 outcome=http_201 latency_ms=4.0\n"
        )
        self.assertEqual(s_dup["duplicate_request_ids"], 1)
        self.assertEqual(s_dup["completeness"], "partial")


if __name__ == "__main__":
    unittest.main()
