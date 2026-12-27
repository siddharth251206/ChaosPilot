import type { ScenarioSpec } from "./curated-experiments";

export type Settings = {
  delay: number;
  deadline: number;
  open: number;
  clear: number;
  error: number;
  streak: number;
  duration: number;
  residual: number;
};

export function defaults(id: ScenarioSpec["id"]): Settings {
  return {
    delay: id === "timeout_3000ms" ? 3000 : 1000,
    deadline: 2000, open: 500, clear: 300, error: 10, streak: 3, duration: 6, residual: 0,
  };
}

type Rule = { active: boolean; count: number };

function evaluate(previous: Rule, value: number, open: number, clear: number, streak: number): Rule {
  const qualifies = previous.active ? value <= clear : value > open;
  const count = qualifies ? previous.count + 1 : 0;
  return count >= streak ? { active: !previous.active, count: 0 } : { active: previous.active, count };
}

// A teaching model with equal traffic in each five-second bucket.
// All calls in a bucket have the same latency. The window starts with a full baseline.
export function simulate(id: ScenarioSpec["id"], settings: Settings) {
  const { delay, deadline, open, clear, error, streak, duration } = settings;
  const disconnected = id === "disconnect";
  const code = disconnected ? 502 : delay >= deadline ? 504 : 201;
  const latency = disconnected ? 0 : Math.min(delay, deadline);
  let slow = { active: false, count: 0 };
  let failures = { active: false, count: 0 };
  const window: number[] = Array(12).fill(0);

  return Array.from({ length: duration + 12 + streak }, (_, step) => {
    const fault = step > 0 && step <= duration;
    window.shift();
    const residual = step > duration && !disconnected ? settings.residual : 0;
    window.push(fault ? latency : residual);
    const p95 = [...window].sort((a, b) => a - b)[11]!;
    const affected = Math.min(step, duration) - Math.max(0, step - 12);
    const errors = code === 201 ? 0 : Math.max(0, affected) * 100 / 12;
    slow = evaluate(slow, p95, open, clear, streak);
    failures = evaluate(failures, errors, error, error / 2, streak);
    return { step, fault, code: fault ? code : 201, p95, errors, slow, failures };
  });
}
