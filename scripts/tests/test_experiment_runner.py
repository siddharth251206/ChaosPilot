"""Deterministic unit tests for scripts/experiment_runner.py (Phase 10.3.2).

Uses fake clocks, fake subprocesses, fake locks, and mocked HTTP responses.
Never invokes the real traffic generator, fault injector, Docker, or Gemini.
One isolated test verifies POSIX process-group cleanup using a harmless local
sleep child process inside a temp directory.
"""

from __future__ import annotations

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

# Allow importing scripts/experiment_runner.py without installing a package.
SCRIPTS_DIR = Path(__file__).resolve().parent.parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

import experiment_runner as er


def _expected_toxic(**overrides: Any) -> dict[str, Any]:
    toxic: dict[str, Any] = {
        "name": "chaospilot-latency",
        "type": "latency",
        "stream": "downstream",
        "toxicity": 1.0,
        "attributes": {"latency": 1000, "jitter": 0},
    }
    toxic.update(overrides)
    return toxic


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
        self._lines = lines
        self._summary = summary
        self._rc = exit_code
        self.terminated = False
        self.killed = False
        self._log_path.write_text("\n".join(self._lines) + "\n", encoding="utf-8")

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
        self.proxy_initial = proxy_initial or {"name": "payment-service", "enabled": True, "toxics": []}
        self.proxy_during = proxy_during or {
            "name": "payment-service",
            "enabled": True,
            "toxics": [_expected_toxic()],
        }
        self.proxy_pre_cleanup = proxy_pre_cleanup  # defaults to proxy_during if None
        self.proxy_final = proxy_final or {"name": "payment-service", "enabled": True, "toxics": []}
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
            f"2026-12-24T18:00:{i:02d}Z seq={i} req_id=cp-{i} status=201 outcome=http_201 latency_ms=2.10"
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
                # If injection succeeded, status #2 is proxy-during-fault snapshot.
                if self.inject_result.returncode == 0 and not self.inject_result.timed_out:
                    return er.CommandResult(0, json.dumps(self.proxy_during), "")
                # If injection failed/timed out, status #2 is pre-cleanup inspection.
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
            return er.CommandResult(0, "9256be8deadbeef\n", "")
        return er.CommandResult(0, "", "")

    def start_traffic(self, argv: list[str], log_path: Path) -> FakeTrafficProcess:
        self.calls.append(argv)
        self.traffic_proc = FakeTrafficProcess(log_path, self.traffic_lines, self.traffic_summary, self.traffic_exit_code)
        return self.traffic_proc


class FakeHttpClient:
    def __init__(self, delete_result: tuple[int, str] = (200, "")) -> None:
        self.requests: list[str] = []
        self.deletes: list[str] = []
        self.delete_result = delete_result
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


class ExperimentRunnerTest(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)
        self.evidence_root = self.tmp / "evidence"
        self.lock_path = self.tmp / ".runner.lock"

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def _cfg(self, *, execute: bool = True, exp_id: str = "exp-test-001", **kwargs: Any) -> er.RunnerConfig:
        params: dict[str, Any] = {
            "repo_root": SCRIPTS_DIR.parent,
            "evidence_root": self.evidence_root,
            "experiment_id": exp_id,
            "execute": execute,
            "lock_path": self.lock_path,
            "baseline_duration_s": 10.0,
            "baseline_min_requests": 20,
            "detection_timeout_s": 20.0,
            "clearance_timeout_s": 20.0,
            "poll_interval_s": 5.0,
        }
        params.update(kwargs)
        return er.RunnerConfig(**params)

    def test_dry_run_performs_no_mutations(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner()
        lock = FakeLockManager()
        runner = er.ExperimentRunner(self._cfg(execute=False), er.RunnerDeps(FakeClock(), http, cmds, lock))
        rc, plan = runner.run()
        self.assertEqual(rc, er.EXIT_OK)
        self.assertEqual(plan["mode"], "dry_run")
        self.assertEqual(http.requests, [])
        self.assertEqual(http.deletes, [])
        self.assertEqual(cmds.calls, [])
        self.assertEqual(lock.acquired, 0)
        self.assertFalse((self.evidence_root / "exp-test-001").exists())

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

        # Symlink inside evidence_root pointing outside MUST be refused before acquiring lock or mutating state.
        self.evidence_root.mkdir(parents=True)
        outside = self.tmp / "outside"
        outside.mkdir()
        (self.evidence_root / "exp-symlink-01").symlink_to(outside)
        runner = er.ExperimentRunner(
            self._cfg(exp_id="exp-symlink-01"),
            er.RunnerDeps(FakeClock(), FakeHttpClient(), FakeCommandRunner(), FakeLockManager()),
        )
        with self.assertRaises(ValueError, msg="symlink escape must fail validation"):
            runner.run()

    def test_unsafe_flags_block_execution(self) -> None:
        cmds = FakeCommandRunner(safety_flags={
            "CHAOSPILOT_AUTO_DISPATCH_ENABLED": "true",
            "CHAOSPILOT_RECOVERY_ENABLED": "false",
            "CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED": "false",
        })
        runner = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), cmds, FakeLockManager()))
        rc, out = runner.run()
        self.assertEqual(rc, er.EXIT_PREFLIGHT_FAILED)
        self.assertEqual(out["status"], "PREFLIGHT_FAILED")
        self.assertFalse(any(c[0].endswith("fault-inject.sh") for c in cmds.calls))

    def test_existing_toxics_block_execution(self) -> None:
        cmds = FakeCommandRunner(proxy_initial={
            "name": "payment-service",
            "enabled": True,
            "toxics": [{"name": "other-toxic"}],
        })
        runner = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), cmds, FakeLockManager()))
        rc, out = runner.run()
        self.assertEqual(rc, er.EXIT_PREFLIGHT_FAILED)
        self.assertIn("existing toxics", out["error"])

    def test_concurrent_run_prevented_by_lock(self) -> None:
        lock = FakeLockManager(already_locked=True)
        runner = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), FakeCommandRunner(), lock))
        rc, out = runner.run()
        self.assertEqual(rc, er.EXIT_LOCKED)
        self.assertEqual(out["status"], "LOCKED")

    def test_evidence_directory_collision_refused(self) -> None:
        colliding = self.evidence_root / "exp-test-001"
        colliding.mkdir(parents=True)
        sentinel = colliding / "keep.txt"
        sentinel.write_text("do not overwrite", encoding="utf-8")
        runner = er.ExperimentRunner(self._cfg(), er.RunnerDeps(FakeClock(), FakeHttpClient(), FakeCommandRunner(), FakeLockManager()))
        rc, out = runner.run()
        self.assertEqual(rc, er.EXIT_PREFLIGHT_FAILED)
        self.assertIn("already exists", out["error"])
        self.assertEqual(sentinel.read_text(encoding="utf-8"), "do not overwrite")

    def test_baseline_failure_on_anomaly_or_errors(self) -> None:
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
        runner = er.ExperimentRunner(self._cfg(), er.RunnerDeps(clock, http, cmds, FakeLockManager()))
        rc, _out = runner.run()
        self.assertEqual(rc, er.EXIT_BASELINE_FAILED)
        self.assertFalse(any(c[0].endswith("fault-inject.sh") for c in cmds.calls))
        self.assertTrue(cmds.traffic_proc and cmds.traffic_proc.terminated)

    def test_successful_detection_and_clearance_uses_targeted_delete_only(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner(
            proxy_pre_cleanup={
                "name": "payment-service",
                "enabled": True,
                "toxics": [
                    _expected_toxic(),
                    {"name": "chaospilot-other", "type": "latency", "stream": "downstream", "toxicity": 1.0, "attributes": {"latency": 500, "jitter": 0}},
                    {"name": "external-toxic", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": {"rate": 100}},
                ],
            },
            proxy_final={
                "name": "payment-service",
                "enabled": True,
                "toxics": [
                    {"name": "chaospilot-other", "type": "latency", "stream": "downstream", "toxicity": 1.0, "attributes": {"latency": 500, "jitter": 0}},
                    {"name": "external-toxic", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": {"rate": 100}},
                ],
            },
        )
        clock = FakeClock()
        new_oid = "anom-" + "b" * 64
        clr_id = "anom-" + "c" * 64

        def timeline_hook(mono: float, _now: datetime) -> None:
            if mono >= 15.0 and not any(a["opening_event_id"] == new_oid for a in http.anomalies_by_incident["inc-hist-open"]):
                http.anomalies_by_incident["inc-hist-open"].append({
                    "incident_id": "inc-hist-open",
                    "rule_id": "http_p95_latency",
                    "opening_event_id": new_oid,
                    "opened_at": "2026-12-24T18:00:15Z",
                    "cleared_at": None,
                })
                http.reliability_reports[new_oid] = {
                    "schema_version": "1.0",
                    "anomaly": {
                        "opening_event_id": new_oid,
                        "first_observed_at": "2026-12-24T18:00:05Z",
                        "confirmed_at": "2026-12-24T18:00:15Z",
                        "breach_confirmation_ms": {"value_ms": 10000.0},
                        "cleared_at": None,
                    },
                }
            if mono >= 25.0:
                for a in http.anomalies_by_incident["inc-hist-open"]:
                    if a["opening_event_id"] == new_oid:
                        a["cleared_at"] = "2026-12-24T18:00:25Z"
                        a["clearing_event_id"] = clr_id
                http.reliability_reports[new_oid]["anomaly"]["cleared_at"] = "2026-12-24T18:00:25Z"

        clock.on_sleep = timeline_hook
        lock = FakeLockManager()
        runner = er.ExperimentRunner(self._cfg(), er.RunnerDeps(clock, http, cmds, lock))
        rc, out = runner.run()
        self.assertEqual(rc, er.EXIT_OK, out)
        self.assertTrue(out["cleanup_verified"])
        self.assertFalse(out["operator_intervention_required"])
        self.assertTrue(lock.handle and lock.handle.released)
        # Never calls broad fault-clear.sh! Issues ONLY one targeted DELETE for chaospilot-latency!
        self.assertFalse(any(c[0].endswith("fault-clear.sh") for c in cmds.calls))
        self.assertEqual(http.deletes, ["http://127.0.0.1:8474/proxies/payment-service/toxics/chaospilot-latency"])

        exp_dir = Path(out["evidence_dir"])
        manifest = json.loads((exp_dir / "manifest.json").read_text(encoding="utf-8"))
        summary = json.loads((exp_dir / "summary.json").read_text(encoding="utf-8"))
        self.assertNotIn("supersecretvalue", json.dumps(manifest))
        self.assertEqual(manifest["phases"]["cleanup"]["other_managed_prefix_toxics_preserved"], ["chaospilot-other"])
        self.assertIn("external-toxic", manifest["phases"]["cleanup"]["other_toxics_preserved"])
        self.assertIn("cannot prove ownership", manifest["phases"]["cleanup"]["ownership_note"])
        self.assertEqual(summary["metrics"]["ttd_from_inject_end_ms"]["value_ms"], 5000.0)
        self.assertEqual(summary["metrics"]["fault_duration_ms"]["value_ms"], 5000.0)
        self.assertEqual(summary["metrics"]["fault_removal_to_clearance_ms"]["value_ms"], 10000.0)
        self.assertEqual(summary["metrics"]["active_anomaly_duration_ms"]["value_ms"], 10000.0)
        self.assertEqual(summary["metrics"]["baseline_anomaly_count"], 0)
        self.assertFalse(summary["incident_resolution_claimed"])
        self.assertFalse(summary["is_statistical_average"])
        for fname in ("traffic.log", "fault-inject.txt", "fault-clear.txt", "timeline.jsonl", "proxy-initial.json", "proxy-during-fault.json", "proxy-final.json", "reliability-report.json", "prometheus-exports.json", "api.log"):
            self.assertTrue((exp_dir / fname).exists(), f"missing {fname}")

    def test_cleanup_refuses_mismatched_toxic_and_disabled_proxy(self) -> None:
        cases = [
            ("wrong_latency", _expected_toxic(attributes={"latency": 3000, "jitter": 0})),
            ("wrong_jitter", _expected_toxic(attributes={"latency": 1000, "jitter": 50})),
            ("wrong_toxicity", _expected_toxic(toxicity=0.5)),
            ("wrong_stream", _expected_toxic(stream="upstream")),
            ("wrong_type", _expected_toxic(type="bandwidth", attributes={"rate": 1000})),
            ("bool_latency", _expected_toxic(attributes={"latency": True, "jitter": 0})),
        ]
        for label, bad_toxic in cases:
            with self.subTest(label=label):
                http = FakeHttpClient()
                cmds = FakeCommandRunner(
                    proxy_pre_cleanup={"name": "payment-service", "enabled": True, "toxics": [bad_toxic]},
                )
                runner = er.ExperimentRunner(
                    self._cfg(exp_id=f"exp-mismatch-{label}"),
                    er.RunnerDeps(FakeClock(), http, cmds, FakeLockManager()),
                )
                rc, out = runner.run()
                self.assertEqual(rc, er.EXIT_OPERATOR_INTERVENTION)
                self.assertEqual(out["status"], "OPERATOR_INTERVENTION_REQUIRED")
                self.assertFalse(out["cleanup_verified"])
                self.assertTrue(out["operator_intervention_required"])
                self.assertEqual(http.deletes, [], "must NEVER delete mismatched toxic")

        # Disabled proxy during cleanup -> refuses mutation, never enables proxy.
        http = FakeHttpClient()
        cmds_dis = FakeCommandRunner(
            proxy_pre_cleanup={"name": "payment-service", "enabled": False, "toxics": [_expected_toxic()]},
        )
        runner_dis = er.ExperimentRunner(
            self._cfg(exp_id="exp-cleanup-disabled"),
            er.RunnerDeps(FakeClock(), http, cmds_dis, FakeLockManager()),
        )
        rc, out = runner_dis.run()
        self.assertEqual(rc, er.EXIT_OPERATOR_INTERVENTION)
        self.assertEqual(http.deletes, [])
        self.assertFalse(any(c[0].endswith("fault-clear.sh") for c in cmds_dis.calls))

    def test_ambiguous_injection_inspects_before_cleanup(self) -> None:
        # Case A: unreachable pre-cleanup -> refuses blind mutation, operator intervention required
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
        self.assertTrue(out_a["operator_intervention_required"])
        self.assertEqual(http_a.deletes, [])
        summary_a = json.loads((Path(out_a["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertTrue(summary_a["ambiguous_injection_outcome"])

        # Case B: ambiguous injection + target toxic absent -> zero DELETEs, preserves ambiguous flag
        http_b = FakeHttpClient()
        cmds_b = FakeCommandRunner(
            inject_result=er.CommandResult(124, "", "timed out", timed_out=True),
            proxy_pre_cleanup={"name": "payment-service", "enabled": True, "toxics": []},
        )
        rc_b, out_b = er.ExperimentRunner(
            self._cfg(exp_id="exp-ambig-absent"),
            er.RunnerDeps(FakeClock(), http_b, cmds_b, FakeLockManager()),
        ).run()
        self.assertEqual(rc_b, er.EXIT_INJECTION_FAILED)
        self.assertEqual(out_b["status"], "INJECTION_AMBIGUOUS")
        self.assertTrue(out_b["cleanup_verified"])
        self.assertEqual(http_b.deletes, [])
        summary_b = json.loads((Path(out_b["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertTrue(summary_b["ambiguous_injection_outcome"])

        # Case C: ambiguous injection + mismatched toxic -> refuses DELETE, operator intervention
        http_c = FakeHttpClient()
        cmds_c = FakeCommandRunner(
            inject_result=er.CommandResult(124, "", "timed out", timed_out=True),
            proxy_pre_cleanup={"name": "payment-service", "enabled": True, "toxics": [_expected_toxic(attributes={"latency": 2500, "jitter": 0})]},
        )
        rc_c, out_c = er.ExperimentRunner(
            self._cfg(exp_id="exp-ambig-mismatch"),
            er.RunnerDeps(FakeClock(), http_c, cmds_c, FakeLockManager()),
        ).run()
        self.assertEqual(rc_c, er.EXIT_OPERATOR_INTERVENTION)
        self.assertTrue(out_c["operator_intervention_required"])
        self.assertEqual(http_c.deletes, [])

    def test_detection_timeout_and_unexpected_anomaly_clean_up_targeted(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner()
        rc, out = er.ExperimentRunner(self._cfg(exp_id="exp-det-to"), er.RunnerDeps(FakeClock(), http, cmds, FakeLockManager())).run()
        self.assertEqual(rc, er.EXIT_DETECTION_TIMEOUT)
        self.assertTrue(out["cleanup_verified"])
        self.assertEqual(http.deletes, ["http://127.0.0.1:8474/proxies/payment-service/toxics/chaospilot-latency"])

        http2 = FakeHttpClient()
        clock = FakeClock()

        def wrong_rule(mono: float, _now: datetime) -> None:
            if mono >= 15.0:
                http2.anomalies_by_incident["inc-hist-open"].append({
                    "incident_id": "inc-hist-open",
                    "rule_id": "http_error_ratio_5xx",
                    "opening_event_id": "anom-" + "d" * 64,
                    "opened_at": "2026-12-24T18:00:15Z",
                    "cleared_at": None,
                })

        clock.on_sleep = wrong_rule
        rc2, out2 = er.ExperimentRunner(self._cfg(exp_id="exp-unexpected"), er.RunnerDeps(clock, http2, FakeCommandRunner(), FakeLockManager())).run()
        self.assertEqual(rc2, er.EXIT_UNEXPECTED_ANOMALY)
        self.assertTrue(out2["cleanup_verified"])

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
        self.assertEqual(out["status"], "INTERRUPTED")
        self.assertTrue(out["cleanup_verified"])
        self.assertEqual(http.deletes, ["http://127.0.0.1:8474/proxies/payment-service/toxics/chaospilot-latency"])
        self.assertTrue(cmds.traffic_proc and cmds.traffic_proc.terminated)

    def test_subprocess_traffic_handle_terminates_entire_process_group(self) -> None:
        # Spawn a harmless local parent+child sleep process tree (no traffic/network/faults).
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
            self.assertTrue(pid_file.exists(), "child pid file was not written")
            child_pid = int(pid_file.read_text(encoding="utf-8").strip())
            self.assertEqual(os.getpgid(handle.pid), handle.pid, "must start in its own session/process group")

            handle.terminate()
            handle.wait(3.0)
            # Wait briefly for kernel to reap child process in the killed group.
            child_alive = True
            for _ in range(20):
                try:
                    os.kill(child_pid, 0)
                    time.sleep(0.05)
                except ProcessLookupError:
                    child_alive = False
                    break
            self.assertFalse(child_alive, f"child process {child_pid} survived process-group termination")
        finally:
            if handle.poll() is None:
                handle.kill()
                handle.wait(2.0)

    def test_timestamp_arithmetic_and_missing_data(self) -> None:
        self.assertEqual(er.duration_ms(None, "2026-12-24T18:00:10Z", "missing"), {"value_ms": None, "unavailable_reason": "missing"})
        self.assertEqual(
            er.duration_ms("2026-12-24T18:00:10Z", "2026-12-24T18:00:05Z", "missing"),
            {"value_ms": None, "unavailable_reason": "invalid_timestamp_ordering"},
        )
        self.assertEqual(
            er.duration_ms("2026-12-24T18:00:05.100Z", "2026-12-24T18:00:07.600Z", "missing"),
            {"value_ms": 2500.0},
        )
        # Full nanosecond precision (no 6-digit Python datetime truncation drift)
        self.assertEqual(
            er.duration_ms("2026-12-24T17:40:09.997374692Z", "2026-12-24T17:41:19.773201Z", "missing"),
            {"value_ms": 69775.826308},
        )

    def test_traffic_parser_provenance_and_edge_cases(self) -> None:
        # 1. Complete script summary footer
        full_log = (
            "2026-12-24T18:00:00Z seq=1 req_id=r1 status=201 outcome=http_201 latency_ms=2.00\n"
            "2026-12-24T18:00:01Z seq=2 req_id=r2 status=402 outcome=http_402 latency_ms=4.00\n"
            "--- Summary ---\n"
            "total=2 http_2xx=1 http_402=1 http_4xx_other=0 http_5xx=0 transport_errors=0\n"
            "elapsed_s=1.500 effective_rps=1.333 latency_ms_min=2.00 latency_ms_avg=3.00 latency_ms_max=4.00\n"
        )
        s_full = er.parse_traffic_summary(full_log)
        self.assertTrue(s_full["available"])
        self.assertEqual(s_full["provenance"], "script_summary")
        self.assertEqual(s_full["completeness"], "complete")
        self.assertEqual(s_full["effective_rps"], 1.333)
        self.assertEqual(s_full["http_status_counts"], {"201": 1, "402": 1})

        # 2. Missing footer (SIGTERM) with valid per-request records incl. transport error
        no_footer = (
            "2026-12-24T18:00:00Z seq=1 req_id=r1 status=201 outcome=http_201 latency_ms=2.00\n"
            "2026-12-24T18:00:02Z seq=2 req_id=r2 status=504 outcome=http_504 latency_ms=2001.00\n"
            "2026-12-24T18:00:04Z seq=3 req_id=r3 status=000 outcome=transport_error(curl_rc=28) latency_ms=5000.00\n"
            "Terminated\n"
        )
        s_der = er.parse_traffic_summary(no_footer)
        self.assertTrue(s_der["available"])
        self.assertEqual(s_der["provenance"], "derived_from_records")
        self.assertEqual(s_der["completeness"], "partial")
        self.assertTrue(s_der["terminated_marker_seen"])
        self.assertEqual(s_der["malformed_or_ignored_lines"], 0)
        self.assertEqual(s_der["total"], 3)
        self.assertEqual(s_der["http_2xx"], 1)
        self.assertEqual(s_der["http_5xx"], 1)
        self.assertEqual(s_der["transport_errors"], 1)
        self.assertEqual(s_der["http_status_counts"], {"201": 1, "504": 1})
        self.assertIsNone(s_der["elapsed_s"])
        self.assertIsNone(s_der["effective_rps"])
        self.assertEqual(s_der["estimated_rate_from_record_timestamps"]["value_rps"], 0.75)
        self.assertIn("coarse", s_der["estimated_rate_from_record_timestamps"]["method"])
        # Transport error latency must NOT distort HTTP latency stats
        self.assertEqual(s_der["latency_ms_max"], 2001.0)

        # 3. Empty log
        s_empty = er.parse_traffic_summary("")
        self.assertFalse(s_empty["available"])
        self.assertEqual(s_empty["provenance"], "unavailable")
        self.assertEqual(s_empty["unavailable_reason"], "traffic_log_empty")

        # 4. Malformed / truncated lines only -> unavailable, never fabricated zeros
        s_bad = er.parse_traffic_summary("2026-12-24T18:00:00Z seq=1 req_id=cut\ngarbage\n")
        self.assertFalse(s_bad["available"])
        self.assertEqual(s_bad["provenance"], "unavailable")
        self.assertEqual(s_bad["malformed_or_ignored_lines"], 2)

        # 5. Duplicate request IDs + malformed line alongside valid records -> partial
        s_dup = er.parse_traffic_summary(
            "2026-12-24T18:00:00Z seq=1 req_id=dup1 status=201 outcome=http_201 latency_ms=2.00\n"
            "2026-12-24T18:00:01Z seq=2 req_id=dup1 status=201 outcome=http_201 latency_ms=4.00\n"
            "truncated line\n"
        )
        self.assertTrue(s_dup["available"])
        self.assertEqual(s_dup["duplicate_request_ids"], 1)
        self.assertEqual(s_dup["unique_request_ids"], 1)
        self.assertEqual(s_dup["malformed_or_ignored_lines"], 1)
        self.assertEqual(s_dup["completeness"], "partial")

    def test_completed_run_separates_execution_success_from_partial_evidence(self) -> None:
        http = FakeHttpClient()
        cmds = FakeCommandRunner(traffic_summary="Terminated")  # simulate missing summary footer
        clock = FakeClock()
        new_oid = "anom-" + "f" * 64

        def detect_and_clear(mono: float, _now: datetime) -> None:
            if mono >= 15.0 and not any(a["opening_event_id"] == new_oid for a in http.anomalies_by_incident["inc-hist-open"]):
                http.anomalies_by_incident["inc-hist-open"].append({
                    "incident_id": "inc-hist-open",
                    "rule_id": "http_p95_latency",
                    "opening_event_id": new_oid,
                    "opened_at": "2026-12-24T18:00:15Z",
                    "cleared_at": None,
                })
            if mono >= 25.0:
                for a in http.anomalies_by_incident["inc-hist-open"]:
                    if a["opening_event_id"] == new_oid:
                        a["cleared_at"] = "2026-12-24T18:00:25Z"

        clock.on_sleep = detect_and_clear
        rc, out = er.ExperimentRunner(
            self._cfg(exp_id="exp-partial-ev"),
            er.RunnerDeps(clock, http, cmds, FakeLockManager()),
        ).run()
        self.assertEqual(rc, er.EXIT_OK)
        self.assertEqual(out["status"], "COMPLETED")
        self.assertEqual(out["evidence_completeness"], "partial")
        summary = json.loads((Path(out["evidence_dir"]) / "summary.json").read_text(encoding="utf-8"))
        self.assertEqual(summary["traffic"]["provenance"], "derived_from_records")
        self.assertEqual(summary["traffic"]["total"], 25)
        self.assertIsNone(summary["traffic"]["elapsed_s"])
        self.assertEqual(summary["evidence_completeness"]["status"], "partial")


if __name__ == "__main__":
    unittest.main()
