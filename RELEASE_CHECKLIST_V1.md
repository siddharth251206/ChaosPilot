# ChaosPilot v1.0 Release-Readiness Checklist

> **Feature Scope Frozen:** No new technologies, backend mutations, or Lab Controller implementation in v1.0.
> Leave changes uncommitted until final owner review, commit, and tag approval.

---

## 1. Completed & Verified (This Release Check)

- [x] **Go control plane (`services/api/`):** `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...` — **21/21 packages PASS**.
- [x] **Go workloads (`workloads/order-service/`, `workloads/payment-service/`):** `gofmt`, `go vet`, unit + `-race` — **5/5 + 4/4 packages PASS**.
- [x] **Python investigator (`agents/`):** `.venv/bin/python -m pytest -q` — **50/50 PASS**; `.venv/bin/ruff check .` — **All checks passed**.
- [x] **Cross-language contracts (`contracts/`):** **13/13** Draft 2020-12 JSON Schemas valid.
- [x] **Experiment runner & Bash scripts (`scripts/`):** `python3 -m unittest discover -s scripts/tests -v` — **22/22 PASS**; `./scripts/test-scripts.sh` — **ALL SCRIPT TESTS PASSED**; `ruff check scripts/` (both from root and `agents/`) — **All checks passed** (`E402` resolved via stdlib `importlib.util.spec_from_file_location`).
- [x] **Archived replay integrity:** `python3 frontend/tools/check_replays.py` — **14 runs, 58 stages, 183 finite measurements, 49 unavailable** verified verbatim against `evidence/experiment-*/` JSON files.
- [x] **Frontend security & Demo isolation:**
  - `npm audit --omit=dev` — **0 vulnerabilities**.
  - `npm audit` (all deps incl. devDependencies) — **0 vulnerabilities** (`jsdom@27.4.0`, `vitest@4.1.12`, `overrides` for `next/postcss@8.5.35` and `next/sharp@0.35.6`).
  - Fail-closed `CHAOSPILOT_MODE`: defaults to `"demo"` unless explicitly `"lab"`. Every Lab route (`/`, `/incidents`, `/incidents/[incident_id]`, `/reliability`, `/playground`) guards against backend/Prometheus/runner reads in Demo mode.
  - Zero `NEXT_PUBLIC_*`, zero `dangerouslySetInnerHTML`/`innerHTML`/`eval`/`child_process`, zero mutation HTTP methods, zero leaked credentials in `frontend/src` or `.next/static`.
- [x] **Deployment config for Public Demo:** [frontend/.env.demo.example](frontend/.env.demo.example) tracked via `!frontend/.env.demo.example` in `.gitignore` (sets only `CHAOSPILOT_MODE=demo`; zero secrets).
- [x] **Safety flags confirmed `false` in `deploy/.env` AND running API container:** `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false`, `CHAOSPILOT_RECOVERY_ENABLED=false`, `CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED=false`.
- [x] **Live 7-service Docker Compose stack & Lab frontend verified (`EV-058`):** All 7 services healthy (`api`, `investigator`, `postgres`, `order-service`, `payment-service`, `toxiproxy`, `prometheus`), Prometheus `2/2 UP`, Toxiproxy `enabled: true, toxics: []`, DB invariants intact (`budget|6|0|5`, `incidents=2`, `anomalies=16`, `active_anomalies=0`, `investigations=11`, `dispatch_jobs=4`, `recovery_actions=1`, `recovery_verifications=1`). **`10/10` live Lab SSR routes HTTP `200`** (`X-Powered-By=None`) across `/`, `/incidents`, `/reliability`, Exp 019/020/023-02/024-01 details (`Recorded episode workflow`, `HTTP 503` recovery notice, `Null (not persisted)`), Timeline, and `/playground` (all 5 local manifests).
- [x] **All 3 runner v2.0 scenarios live-verified & archived (`EV-058`):**
  - `exp-023-timeout-02` archived at [evidence/experiment-023/](evidence/experiment-023/README.md) (`COMPLETED`, both rules correlated into `inc-1c47777e...`, `5001.498 ms` stagger, `242` `201` / `13` `504`, `0` transport errors; Draft 2020-12 schemas valid). Prior `exp-023-timeout-01` (`BASELINE_FAILED`) preserved untouched.
  - `exp-024-disconnect-01` archived at [evidence/experiment-024/](evidence/experiment-024/README.md) (`COMPLETED`, `http_error_ratio_5xx` TTD `21725.949 ms`, `264` `201` / `48` `502`, avg `2.51 ms`, clean-only restore verified; Draft 2020-12 schemas valid).
- [x] **Documentation updated:** Root [README.md](README.md), [RELEASE_CHECKLIST_V1.md](RELEASE_CHECKLIST_V1.md), `ENGINEERING_EVIDENCE.md`, `TESTING.md`, and `TASKS.md`.

---

## 2. Remaining Release Steps (Owner Approval Only)

- [ ] Optional manual visual inspection of live Lab mode (`CHAOSPILOT_MODE=lab npm run start`) on `http://127.0.0.1:3000`.
- [ ] Push local release commit, tag `v1.0.0`, and deploy Public Demo (`CHAOSPILOT_MODE=demo`) when ready.

---

## 3. Deferred Beyond v1.0

- Local Lab Controller service ([frontend/LAB_CONTROLLER_DESIGN.md](frontend/LAB_CONTROLLER_DESIGN.md)) — design proposal only.
- Public / multi-tenant live fault execution (requires sandbox isolation, OIDC/RBAC, quotas, and resource limits).
- Statistical multi-trial `MTTD`/`MTTR` benchmark harness.
- Autonomous (zero-approval) production recovery actions (`restart_service`, `enable_circuit_breaker`).
- OpenTelemetry tracing, Loki, Tempo, Grafana, Redis, Kafka, Temporal, and Kubernetes.
