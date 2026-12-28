"""Verify replay offsets and point samples with the original Prometheus range files."""
import argparse
import json
import math
import re
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CATALOG = ROOT / "frontend/src/lib/curated-experiments.ts"


def series(number, field):
    folder = ROOT / f"evidence/experiment-{number:03}"
    if number in (19, 23):
        # Recovered log aggregates and a failed baseline are not stage samples.
        return []
    if number < 15:
        pattern = ["*inbound_p95*", "*inbound_p95*", "*5xx*", "*inbound_throughput*"][field]
        data = json.loads(next((folder / "queries").glob(pattern)).read_text())
        service = "payment-service" if field == 1 else "order-service"
        rows = [r for r in data["data"]["result"] if r["metric"]["job"] == service]
    else:
        key = ["order_p95", "payment_p95", "order_5xx_ratio", "order_rps"][field]
        if number == 15:
            data = json.loads((folder / "prometheus" / (key.replace("p95", "p95_latency") + ".json")).read_text())
        else:
            export = json.loads((folder / "prometheus-exports.json").read_text())
            if number == 20:
                data = export[key]
            else:
                key = ["order_p95_latency_seconds", "payment_p95_latency_seconds",
                       "order_5xx_ratio", "order_request_rate_rps"][field]
                data = export["queries"][key]["response"]
        rows = data["data"]["result"]
    if len(rows) > 1:
        raise ValueError(f"Ambiguous series in {folder.name}")
    return rows[0]["values"] if rows else []


def sample(number, field, at):
    # Latest evaluation at or before the event, at most one five-second step old.
    candidates = [(t, v) for t, v in series(number, field) if 0 <= at - t <= 5]
    if not candidates:
        return None
    value = float(max(candidates)[1])
    if not math.isfinite(value):
        return None
    scale = [1000, 1000, 100 if number >= 10 else 1, 1][field]
    return round(value * scale, 6)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--write", action="store_true")
    args = parser.parse_args()
    original = CATALOG.read_text()
    lines = original.splitlines(keepends=True)
    runs = stages = available = 0
    for i, line in enumerate(lines):
        match = re.match(r'    id: "(?:experiment|exp)-(\d+)', line)
        if match:
            number = int(match[1])
            start = None
            runs += 1
        stage = re.search(r'timestamp: "([^"]+)", offsetSec: [\d.]+, summary:', line)
        if not stage:
            continue
        at = datetime.fromisoformat(stage[1]).timestamp()
        if start is None:
            start = at
        elif at <= previous:
            raise ValueError(f"Invalid time order in Exp {number}")
        previous = at
        values = [sample(number, f, at) for f in range(4)]
        available += sum(v is not None for v in values)
        names = ["orderP95Ms", "paymentP95Ms", "errorRatePct", "rps"]
        fields = ", ".join(f"{k}: {json.dumps(v)}" for k, v in zip(names, values))
        line = re.sub(r"offsetSec: [\d.]+", f"offsetSec: {round(at - start, 3)}", line)
        lines[i] = re.sub(r"metrics: \{[^}]+\}", "metrics: { " + fields + " }", line)
        stages += 1
    if runs != 14 or stages != original.count("offsetSec:") - 1 or not available:
        raise ValueError("Review catalog format and coverage")
    updated = "".join(lines)
    if args.write:
        CATALOG.write_text(updated)
    elif updated != original:
        raise ValueError("Replay sample or offset mismatch")
    print(f"{runs} runs, {stages} stages, {available} finite measurements, {stages * 4 - available} unavailable")


if __name__ == "__main__":
    main()
