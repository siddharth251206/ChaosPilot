# Experiment 017 Runbook — Controlled End-to-End Lab Recovery & Post-Action Verification

This runbook documents the **developer-executed** live experiment for ChaosPilot Phase 9.4.
All CLI flags, environment variables, endpoint paths, and JSON payloads match the actual implemented code (`scripts/`, `deploy/compose.yaml`, `services/api/internal/server/`).

> **Important safety notes**
> - Automatic recovery invocation does **not** exist in ChaosPilot.
> - Keep `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false` during this experiment.
> - Run at most **one** explicitly initiated live investigation for the new episode. If live Gemini returns `HTTP 503` or fails, **stop safely** — never fabricate a `COMPLETED` investigation, never reuse Exp 013/014 historical investigations, and never bypass authorization checks.
> - Local MVP operator auth uses a single shared secret header (`X-ChaosPilot-Operator-Token`) sourced from environment (`CHAOSPILOT_RECOVERY_OPERATOR_TOKEN`, min 24 chars). Never commit `deploy/.env`, never paste the token inline into logs or shared terminals, and keep `chaospilot-api` bound to `127.0.0.1:8080`.
> - **Current main DB precondition:** migrations `0001`–`0004` applied; historical incident `inc-ceecf6d702b7435874fe2769cdadbaa2` is `OPEN` at `version 11`; automatic dispatch budget is `4/0/4`; restored active anomaly from Exp 016 (`anom-55cccab0...`) MUST clear naturally through healthy baseline traffic **before** injecting Experiment 017's fault. Do **not** manually delete or rewrite historical records.

---

## 0. Record Preconditions (Read-Only)

```bash
./scripts/fault-status.sh --proxy payment-service
docker compose -f deploy/compose.yaml exec -T postgres sh -eu -c \
  'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT version, applied_at FROM schema_migrations ORDER BY version; SELECT incident_id, status, version FROM incidents; SELECT opening_event_id, rule_id, cleared_at FROM incident_anomalies WHERE cleared_at IS NULL;"'
```

## 1. Apply Additive Migrations `0005`–`0007` & Refresh Grants

```bash
./deploy/postgres/migrate.sh --compose-file deploy/compose.yaml
./deploy/postgres/provision-app-role.sh --compose-file deploy/compose.yaml --grants-only
./deploy/postgres/provision-app-role.sh --compose-file deploy/compose.yaml --audit
```

Expected: `APPLY 0005`, `APPLY 0006`, `APPLY 0007`; `recovery_policy_decisions` and `recovery_verification_observations` show `sel=t, ins=t, upd=f, del=f, trunc=f`; `schema_migrations` shows all `f`; `PUBLIC` grants = `0 rows`.

## 2. Secure Local Environment Configuration (Manual Opt-In)

Generate a fresh 48-hex-character operator token directly into untracked `deploy/.env` (mode `0600`, never printed to stdout) and keep `CHAOSPILOT_AUTO_DISPATCH_ENABLED=false`:

```bash
chmod 0600 deploy/.env
python3 - <<'PY'
import secrets, pathlib
p = pathlib.Path("deploy/.env")
lines = [ln for ln in p.read_text().splitlines() if not ln.startswith((
    "CHAOSPILOT_RECOVERY_", "CHAOSPILOT_TOXIPROXY_", "CHAOSPILOT_AUTO_DISPATCH_ENABLED="
))]
lines += [
    "CHAOSPILOT_AUTO_DISPATCH_ENABLED=false",
    "CHAOSPILOT_RECOVERY_ENABLED=true",
    "CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED=true",
    "CHAOSPILOT_TOXIPROXY_BASE_URL=http://toxiproxy:8474",
    "CHAOSPILOT_TOXIPROXY_ALLOWED_PROXIES=payment-service",
    f"CHAOSPILOT_RECOVERY_OPERATOR_TOKEN={secrets.token_hex(24)}",
]
p.write_text("\n".join(lines) + "\n")
print("Updated deploy/.env (token not printed).")
PY
```

## 3. Rebuild Only Required Services (`chaospilot-api`)

Ensure `chaospilot-investigator` is healthy if using live Gemini, and rebuild/recreate only `chaospilot-api`:

```bash
docker compose -f deploy/compose.yaml --env-file deploy/.env up -d --build --no-deps chaospilot-api
curl -sf http://127.0.0.1:8080/readyz
```

## 4. Establish Healthy Baseline Traffic & Clear Restored Exp 016 Anomaly Naturally

`scripts/generate-traffic.sh` uses `--duration SEC` (integer seconds, no `s` suffix) and `--interval SEC` (`0.5` ≈ `2 req/s` closed-loop):

```bash
# Terminal A — run 12 minutes of continuous traffic covering baseline, fault, and verification:
./scripts/generate-traffic.sh --duration 720 --interval 0.5 | tee /tmp/chaospilot-exp017-traffic.log
```

After ~`90s` of healthy baseline traffic, confirm **zero uncleared active anomalies** remain (Exp 016's `anom-55cccab0...` cleared naturally via 3 consecutive healthy observations):

```bash
curl -sS "http://127.0.0.1:8080/api/v1/incidents/inc-ceecf6d702b7435874fe2769cdadbaa2/anomalies?limit=20" \
  | jq '[.items[] | select(.cleared_at == null)]'
```

Expected: `[]` (empty array). Do **not** proceed to Step 5 until this returns `[]`.

## 5. Inject Bounded Latency Fault & Wait for New Episode Detection

```bash
date -u +"FAULT_INJECT=%Y-%m-%dT%H:%M:%S.%NZ"
./scripts/fault-inject.sh latency --proxy payment-service --latency-ms 1000 --jitter-ms 0 --toxicity 1.0
./scripts/fault-status.sh --proxy payment-service --json
```

Wait until a **new** `anomaly_opened` episode appears (`cleared_at == null`), and capture its exact IDs and the updated incident version:

```bash
export INCIDENT_ID="inc-ceecf6d702b7435874fe2769cdadbaa2"
curl -sS "http://127.0.0.1:8080/api/v1/incidents/${INCIDENT_ID}" | jq '{incident_id, status, version}'
curl -sS "http://127.0.0.1:8080/api/v1/incidents/${INCIDENT_ID}/anomalies?limit=20" \
  | jq '[.items[] | select(.cleared_at == null) | {opening_event_id, rule_id, opened_at}]'
```

Set `OPENING_EVENT_ID` and `INCIDENT_VERSION` from the output above.

## 6. Run ONE Explicitly Initiated Current-Episode Investigation

```bash
date -u +"INVESTIGATION_TRIGGER=%Y-%m-%dT%H:%M:%S.%NZ"
curl -sS -X POST "http://127.0.0.1:8080/api/v1/incidents/${INCIDENT_ID}/investigations" \
  -H 'Content-Type: application/json' \
  -d "{\"opening_event_id\":\"${OPENING_EVENT_ID}\"}" | tee /tmp/chaospilot-exp017-investigation.json | jq '{replayed, status: .investigation.status, investigation_id: .investigation.investigation_id, evidence_content_digest: .investigation.evidence_content_digest, failure_reason: .investigation.failure_reason}'
```

- If `.investigation.status` is **not** `"COMPLETED"` (e.g., Gemini `HTTP 503` → `"UNCERTAIN"`), **STOP SAFELY** and clear the fault manually:
  `./scripts/fault-clear.sh --proxy payment-service --only-toxics`
- If `"COMPLETED"`, export:
  ```bash
  export INVESTIGATION_ID="$(jq -r '.investigation.investigation_id' /tmp/chaospilot-exp017-investigation.json)"
  export EVIDENCE_DIGEST="$(jq -r '.investigation.evidence_content_digest' /tmp/chaospilot-exp017-investigation.json)"
  ```

## 7. Execute Explicitly Approved Controlled Lab Recovery

Load the operator token without printing it, then send the exact typed, scope-bound request:

```bash
export CHAOSPILOT_RECOVERY_OPERATOR_TOKEN="$(grep '^CHAOSPILOT_RECOVERY_OPERATOR_TOKEN=' deploy/.env | cut -d= -f2-)"
date -u +"RECOVERY_TRIGGER=%Y-%m-%dT%H:%M:%S.%NZ"
curl -sS -X POST "http://127.0.0.1:8080/api/v1/incidents/${INCIDENT_ID}/lab-recoveries" \
  -H 'Content-Type: application/json' \
  -H "X-ChaosPilot-Operator-Token: ${CHAOSPILOT_RECOVERY_OPERATOR_TOKEN}" \
  -d "{
    \"opening_event_id\": \"${OPENING_EVENT_ID}\",
    \"investigation_id\": \"${INVESTIGATION_ID}\",
    \"expected_incident_version\": ${INCIDENT_VERSION},
    \"expected_evidence_digest\": \"${EVIDENCE_DIGEST}\",
    \"target_component\": \"payment-service\",
    \"expected_toxic\": {
      \"name\": \"chaospilot-latency\",
      \"type\": \"latency\",
      \"stream\": \"downstream\",
      \"latency_ms\": 1000,
      \"jitter_ms\": 0,
      \"toxicity\": 1.0
    },
    \"approved_by\": \"operator-owner\",
    \"approval_ttl_seconds\": 120
  }" | tee /tmp/chaospilot-exp017-recovery.json | jq .
unset CHAOSPILOT_RECOVERY_OPERATOR_TOKEN
```

Expected: `HTTP 202`, `action.execution_outcome: "confirmed_removed"`, `recovery_verification_status: "PENDING_VERIFICATION"`, parent incident status **`VERIFYING`** (NOT `RESOLVED` yet).

```bash
export ACTION_ID="$(jq -r '.action.action_id' /tmp/chaospilot-exp017-recovery.json)"
```

## 8. Poll Post-Action Verification (`~60s` Clean Window + `3` Fresh Scrapes)

Keep traffic running in Terminal A:

```bash
curl -sS "http://127.0.0.1:8080/api/v1/recovery-actions/${ACTION_ID}/verification" | jq '{status: .verification.status, consecutive_healthy: .verification.consecutive_healthy, measurement_starts_at: .verification.measurement_starts_at, deadline_at: .verification.deadline_at, obs_count: (.observations | length), latest_obs: (.observations[-1] // null)}'
```

## 9. Final Incident, Recovery Status & Evidence Collection

```bash
curl -sS "http://127.0.0.1:8080/api/v1/incidents/${INCIDENT_ID}" | jq . > /tmp/chaospilot-exp017-incident-final.json
curl -sS "http://127.0.0.1:8080/api/v1/recovery-actions/${ACTION_ID}" | jq . > /tmp/chaospilot-exp017-action-final.json
curl -sS "http://127.0.0.1:8080/api/v1/recovery-actions/${ACTION_ID}/verification" | jq . > /tmp/chaospilot-exp017-verification-final.json
./scripts/fault-status.sh --proxy payment-service | tee /tmp/chaospilot-exp017-proxy-final.txt
docker compose -f deploy/compose.yaml logs --no-color chaospilot-api > /tmp/chaospilot-exp017-api.log
```

## 10. Emergency Cleanup & Disable Recovery After Experiment

```bash
# Emergency manual fallback (only if managed toxic remains active):
./scripts/fault-clear.sh --proxy payment-service --only-toxics

# Disable recovery and actuator again in deploy/.env, then recreate chaospilot-api:
python3 - <<'PY'
import pathlib
p = pathlib.Path("deploy/.env")
lines = []
for ln in p.read_text().splitlines():
    if ln.startswith("CHAOSPILOT_RECOVERY_ENABLED="):
        lines.append("CHAOSPILOT_RECOVERY_ENABLED=false")
    elif ln.startswith("CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED="):
        lines.append("CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED=false")
    elif ln.startswith("CHAOSPILOT_RECOVERY_OPERATOR_TOKEN="):
        lines.append("CHAOSPILOT_RECOVERY_OPERATOR_TOKEN=")
    else:
        lines.append(ln)
p.write_text("\n".join(lines) + "\n")
print("Disabled recovery & cleared operator token in deploy/.env.")
PY
docker compose -f deploy/compose.yaml --env-file deploy/.env up -d --no-deps chaospilot-api
curl -sf http://127.0.0.1:8080/readyz
```
