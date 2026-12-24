#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

chmod +x "${ROOT_DIR}/fault-status.sh" \
         "${ROOT_DIR}/fault-inject.sh" \
         "${ROOT_DIR}/fault-clear.sh" \
         "${ROOT_DIR}/generate-traffic.sh"

echo "=== 1. bash -n syntax checks ==="
for s in "${ROOT_DIR}"/*.sh; do
  bash -n "$s"
  echo "OK: $(basename "$s")"
done

echo "=== 2. --help output checks ==="
for s in fault-status.sh fault-inject.sh fault-clear.sh generate-traffic.sh; do
  out="$("${ROOT_DIR}/${s}" --help)"
  grep -q "Usage:" <<< "$out"
  echo "OK: ${s} --help"
done

echo "=== 3. Invalid argument validation ==="
expect_fail_2() {
  local desc="$1"; shift
  set +e
  "$@" >/dev/null 2>&1
  local rc=$?
  set -e
  if [[ "$rc" -ne 2 ]]; then
    echo "FAIL: ${desc} (expected rc=2, got rc=${rc})" >&2
    exit 1
  fi
  echo "OK: ${desc} (rc=2)"
}

expect_fail_2 "fault-inject missing mode" "${ROOT_DIR}/fault-inject.sh"
expect_fail_2 "fault-inject bad latency bound" "${ROOT_DIR}/fault-inject.sh" latency --latency-ms 99999
expect_fail_2 "fault-inject latency zero" "${ROOT_DIR}/fault-inject.sh" latency --latency-ms 0
expect_fail_2 "fault-inject bad toxicity" "${ROOT_DIR}/fault-inject.sh" latency --toxicity 1.5
expect_fail_2 "fault-inject disconnect with latency-ms" "${ROOT_DIR}/fault-inject.sh" disconnect --latency-ms 100
expect_fail_2 "fault-inject bad proxy name" "${ROOT_DIR}/fault-inject.sh" --proxy "bad/name" disconnect
expect_fail_2 "fault-clear conflicting flags (only-toxics+only-enable)" "${ROOT_DIR}/fault-clear.sh" --only-toxics --only-enable
expect_fail_2 "fault-clear conflicting flags (only-toxics+enable-proxy)" "${ROOT_DIR}/fault-clear.sh" --only-toxics --enable-proxy
expect_fail_2 "fault-clear conflicting flags (only-enable+enable-proxy)" "${ROOT_DIR}/fault-clear.sh" --only-enable --enable-proxy
expect_fail_2 "generate-traffic count+duration" "${ROOT_DIR}/generate-traffic.sh" --count 1 --duration 1
expect_fail_2 "generate-traffic bad currency" "${ROOT_DIR}/generate-traffic.sh" --currency usd

echo "=== 4. Mock Toxiproxy + Order Service integration tests ==="
python3 - "$ROOT_DIR" <<'PY'
import http.server, json, subprocess, sys, threading, socket

root = sys.argv[1]

state = {
    "fail_mode": False,
    "fail_delete": False,
    "mutations": 0,
    "proxies": {
        "payment-service": {
            "name": "payment-service",
            "listen": "[::]:8666",
            "upstream": "payment-service:8082",
            "enabled": True,
            "toxics": [
                {"name": "user-unrelated", "type": "bandwidth", "stream": "downstream", "toxicity": 1.0, "attributes": {"rate": 500}}
            ],
        }
    },
}

class ToxiHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args): pass
    def _send(self, code, obj=None):
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        if obj is not None:
            self.wfile.write(json.dumps(obj).encode())
    def do_GET(self):
        if state["fail_mode"]: return self._send(500, {"error": "boom"})
        parts = self.path.strip("/").split("/")
        if len(parts) == 2 and parts[0] == "proxies" and parts[1] in state["proxies"]:
            return self._send(200, state["proxies"][parts[1]])
        return self._send(404, {"error": "not found"})
    def do_POST(self):
        state["mutations"] += 1
        if state["fail_mode"]: return self._send(500, {"error": "boom"})
        length = int(self.headers.get("Content-Length", "0"))
        body = json.loads(self.rfile.read(length)) if length else {}
        parts = self.path.strip("/").split("/")
        if len(parts) == 2 and parts[0] == "proxies" and parts[1] in state["proxies"]:
            state["proxies"][parts[1]].update(body)
            return self._send(200, state["proxies"][parts[1]])
        if len(parts) == 3 and parts[0] == "proxies" and parts[2] == "toxics":
            p = state["proxies"][parts[1]]
            if any(t["name"] == body["name"] for t in p["toxics"]):
                return self._send(409, {"error": "toxic already exists"})
            p["toxics"].append(body)
            return self._send(200, body)
        if len(parts) == 4 and parts[0] == "proxies" and parts[2] == "toxics":
            p = state["proxies"][parts[1]]
            for t in p["toxics"]:
                if t["name"] == parts[3]:
                    t.update(body)
                    return self._send(200, t)
            return self._send(404, {"error": "not found"})
        return self._send(404, {"error": "not found"})
    def do_DELETE(self):
        state["mutations"] += 1
        if state["fail_mode"] or state["fail_delete"]: return self._send(500, {"error": "delete boom"})
        parts = self.path.strip("/").split("/")
        if len(parts) == 4 and parts[0] == "proxies" and parts[2] == "toxics":
            p = state["proxies"][parts[1]]
            before = len(p["toxics"])
            p["toxics"] = [t for t in p["toxics"] if t["name"] != parts[3]]
            if len(p["toxics"]) == before:
                return self._send(404, {"error": "not found"})
            return self._send(204)
        return self._send(404, {"error": "not found"})

order_seq = {"n": 0, "req_ids": []}
STATUS_PLAN = [201, 402, 504, 502]

class OrderHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args): pass
    def do_POST(self):
        order_seq["req_ids"].append(self.headers.get("X-Request-ID"))
        code = STATUS_PLAN[order_seq["n"] % len(STATUS_PLAN)]
        order_seq["n"] += 1
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"status":"mock"}')

toxi_srv = http.server.HTTPServer(("127.0.0.1", 0), ToxiHandler)
order_srv = http.server.HTTPServer(("127.0.0.1", 0), OrderHandler)
toxi_url = f"http://127.0.0.1:{toxi_srv.server_address[1]}"
order_url = f"http://127.0.0.1:{order_srv.server_address[1]}/orders"

for srv in (toxi_srv, order_srv):
    threading.Thread(target=srv.serve_forever, daemon=True).start()

def run(cmd):
    return subprocess.run(cmd, capture_output=True, text=True)

# 4a. fault-status read-only & unrelated toxic visible
r = run([f"{root}/fault-status.sh", "--url", toxi_url])
assert r.returncode == 0 and state["mutations"] == 0, r.stderr
assert "user-unrelated [unrelated]" in r.stdout, r.stdout
print("OK: fault-status read-only & unrelated toxic detected")

# 4b. inject latency -> update to timeout (idempotent) -> reject disconnect
r = run([f"{root}/fault-inject.sh", "--url", toxi_url, "latency", "--latency-ms", "1000"])
assert r.returncode == 0 and "action=created" in r.stdout, r.stdout + r.stderr
r = run([f"{root}/fault-inject.sh", "--url", toxi_url, "timeout", "--latency-ms", "3000"])
assert r.returncode == 0 and "action=updated" in r.stdout, r.stdout + r.stderr
r = run([f"{root}/fault-inject.sh", "--url", toxi_url, "disconnect"])
assert r.returncode == 2, f"expected rc=2 stacking disconnect, got {r.returncode}"
print("OK: latency create -> timeout update -> disconnect stacking blocked")

# 4c. fault-clear removes managed toxic, preserves unrelated toxic
r = run([f"{root}/fault-clear.sh", "--url", toxi_url])
assert r.returncode == 0 and "action=removed" in r.stdout and "user-unrelated" in r.stdout, r.stdout + r.stderr
assert [t["name"] for t in state["proxies"]["payment-service"]["toxics"]] == ["user-unrelated"]
r = run([f"{root}/fault-clear.sh", "--url", toxi_url])
assert r.returncode == 0 and "action=none (already clean)" in r.stdout, r.stdout + r.stderr
print("OK: fault-clear idempotent and preserves unrelated toxics")

# 4d. default clear never enables disabled proxy; --only-enable keeps toxics; --enable-proxy restores; --only-toxics keeps enabled
r = run([f"{root}/fault-inject.sh", "--url", toxi_url, "disconnect"])
assert r.returncode == 0 and "action=disabled" in r.stdout, r.stdout + r.stderr
r = run([f"{root}/fault-inject.sh", "--url", toxi_url, "disconnect"])
assert r.returncode == 0 and "already_disabled" in r.stdout, r.stdout + r.stderr
r = run([f"{root}/fault-inject.sh", "--url", toxi_url, "latency"])
assert r.returncode == 2, f"expected rc=2 latency on disabled proxy, got {r.returncode}"
# Default clear MUST leave proxy disabled and emit hint
r = run([f"{root}/fault-clear.sh", "--url", toxi_url])
assert r.returncode == 0 and "proxy_remains_disabled" in r.stdout and "--enable-proxy" in r.stdout, r.stdout + r.stderr
assert state["proxies"]["payment-service"]["enabled"] is False
# Explicit --enable-proxy re-enables
r = run([f"{root}/fault-clear.sh", "--url", toxi_url, "--enable-proxy"])
assert r.returncode == 0 and "action=enabled" in r.stdout and "verified enabled=true" in r.stdout, r.stdout + r.stderr
assert state["proxies"]["payment-service"]["enabled"] is True
# --only-toxics removes managed toxic and keeps enabled=true
r = run([f"{root}/fault-inject.sh", "--url", toxi_url, "latency"])
assert r.returncode == 0
r = run([f"{root}/fault-clear.sh", "--url", toxi_url, "--only-toxics"])
assert r.returncode == 0 and "action=removed" in r.stdout and state["proxies"]["payment-service"]["enabled"] is True
# --only-enable re-enables disabled proxy without touching toxics
state["proxies"]["payment-service"]["enabled"] = False
state["proxies"]["payment-service"]["toxics"].append(
    {"name": "chaospilot-latency", "type": "latency", "stream": "downstream", "toxicity": 1.0, "attributes": {"latency": 100, "jitter": 0}}
)
r = run([f"{root}/fault-clear.sh", "--url", toxi_url, "--only-enable"])
assert r.returncode == 0 and "action=enabled" in r.stdout, r.stdout + r.stderr
assert any(t["name"] == "chaospilot-latency" for t in state["proxies"]["payment-service"]["toxics"])
# Partial failure reporting (DELETE fails while POST enable succeeds)
state["proxies"]["payment-service"]["enabled"] = False
state["fail_delete"] = True
r = run([f"{root}/fault-clear.sh", "--url", toxi_url, "--enable-proxy"])
assert r.returncode == 1 and "remove_failed" in r.stderr and "partial_or_failed" in r.stderr, r.stdout + r.stderr
assert "action=enabled" in r.stdout and "verified enabled=true" in r.stdout, r.stdout + r.stderr
state["fail_delete"] = False
# Clean up managed toxic
r = run([f"{root}/fault-clear.sh", "--url", toxi_url])
assert r.returncode == 0 and "action=removed" in r.stdout and "remaining_managed_toxics=none" in r.stdout, r.stdout + r.stderr
print("OK: explicit --enable-proxy, --only-enable, --only-toxics, default-safe, and partial failure reporting")

# 4e. API 500 error propagation
state["fail_mode"] = True
r = run([f"{root}/fault-status.sh", "--url", toxi_url])
assert r.returncode == 1, f"expected rc=1 on API 500, got {r.returncode}"
r = run([f"{root}/fault-clear.sh", "--url", toxi_url])
assert r.returncode == 1, f"expected rc=1 on API 500, got {r.returncode}"
state["fail_mode"] = False
print("OK: API HTTP 500 returns rc=1")

# 4f. generate-traffic mixed HTTP outcomes + unique request IDs
r = run([f"{root}/generate-traffic.sh", "--url", order_url, "--count", "4", "--interval", "0"])
assert r.returncode == 0, r.stderr
assert "total=4 http_2xx=1 http_402=1 http_4xx_other=0 http_5xx=2 transport_errors=0" in r.stdout, r.stdout
assert len(set(order_seq["req_ids"])) == 4 and all(order_seq["req_ids"]), order_seq["req_ids"]
print("OK: generate-traffic outcomes & unique X-Request-IDs")

# 4g. generate-traffic distinguishes curl transport errors
sock = socket.socket()
sock.bind(("127.0.0.1", 0))
closed_port = sock.getsockname()[1]
sock.close()
r = run([f"{root}/generate-traffic.sh", "--url", f"http://127.0.0.1:{closed_port}/orders", "--count", "2", "--interval", "0", "--timeout", "1"])
assert r.returncode == 0, r.stderr
assert "total=2 http_2xx=0 http_402=0 http_4xx_other=0 http_5xx=0 transport_errors=2" in r.stdout, r.stdout
print("OK: generate-traffic distinguishes transport errors")

# 4h. generate-traffic emits summary footer cleanly on SIGTERM without fake transport errors
import os, signal, time
order_seq["n"] = 0
p = subprocess.Popen(
    [f"{root}/generate-traffic.sh", "--url", order_url, "--duration", "30", "--interval", "0.5"],
    stdout=subprocess.PIPE,
    stderr=subprocess.STDOUT,
    text=True,
    start_new_session=True,
)
deadline = time.monotonic() + 5.0
while order_seq["n"] < 2 and time.monotonic() < deadline:
    time.sleep(0.05)
os.killpg(p.pid, signal.SIGTERM)
out, _ = p.communicate(timeout=5.0)
assert p.returncode == 0, f"expected rc=0 after SIGTERM summary, got {p.returncode}\n{out}"
assert "--- Summary ---" in out and "total=" in out and "elapsed_s=" in out, out
assert "transport_errors=0" in out, out
print("OK: generate-traffic emits summary footer on SIGTERM cleanly")

toxi_srv.shutdown()
order_srv.shutdown()
PY
echo "ALL SCRIPT TESTS PASSED"
