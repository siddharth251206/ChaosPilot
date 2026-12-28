export type ScenarioId = "latency_1000ms" | "timeout_3000ms" | "disconnect" | "outage_stop" | "multi_experiment";
export type EvidenceQuality = "complete" | "partial" | "failed";

export interface ReplayStage {
  label: string;
  phase: "baseline" | "inject" | "detect" | "investigate" | "recover" | "cleanup" | "clearance" | "failed";
  timestamp: string;
  offsetSec: number;
  summary: string;
  metrics: {
    orderP95Ms: number | null;
    paymentP95Ms: number | null;
    errorRatePct: number | null;
    rps: number | null;
  };
}

export interface CuratedExperiment {
  id: string;
  shortLabel: string;
  title: string;
  dateUtc: string;
  scenario: ScenarioId;
  quality: EvidenceQuality;
  runnerStatus: string;
  evidencePath: string;
  faultSummary: string;
  expectedRules: string[];
  timings: {
    ttdMs: number | null;
    breachConfirmMs: number | null;
    faultDurationMs: number | null;
    removalToClearanceMs: number | null;
    investigationMs: number | null;
    actuatorMs: number | null;
    verificationMs: number | null;
  };
  traffic: {
    total: number | null;
    http2xx: number | null;
    http502: number | null;
    http504: number | null;
    provenance: string;
  };
  outcomeSummary: string;
  limitations: string[];
  incidentId?: string;
  openingEventId?: string;
  replay: ReplayStage[];
}

export interface ScenarioSpec {
  id: "latency_1000ms" | "timeout_3000ms" | "disconnect";
  title: string;
  toxicConfig: string;
  expectedRules: string[];
  expectedHttpCodes: string[];
  expectedEffects: string[];
  measuredExampleIds: string[];
  runnerCommand: string;
  restorationNote: string;
}

export const CHAOS_SCENARIOS: ScenarioSpec[] = [
  {
    id: "latency_1000ms",
    title: "Downstream Latency Injection (1000 ms)",
    toxicConfig: 'proxy=payment-service, type=latency, stream=downstream, latency=1000ms, jitter=0ms, toxicity=1.0',
    expectedRules: ["http_p95_latency"],
    expectedHttpCodes: ["201"],
    expectedEffects: [
      "Order Service inbound p95 and dependency p95 spike above 0.5 s threshold (measured ~1.32–1.48 s interpolated).",
      "Payment Service internal processing latency stays flat near ~1 ms.",
      "Zero HTTP 5xx errors because 1000 ms stays safely below the 2000 ms Order dependency timeout.",
      "Closed-loop single-worker throughput drops proportionally to added round-trip latency.",
    ],
    measuredExampleIds: ["experiment-007", "experiment-010", "experiment-014", "experiment-021", "experiment-022"],
    runnerCommand: "python3 scripts/experiment_runner.py --scenario latency_1000ms --experiment-id exp-025-latency-01 --execute",
    restorationNote: "Targeted DELETE of chaospilot-latency after verifying exact toxic fields (never deletes unrelated toxics).",
  },
  {
    id: "timeout_3000ms",
    title: "Dependency Timeout Injection (3000 ms vs 2000 ms)",
    toxicConfig: 'proxy=payment-service, type=latency, stream=downstream, latency=3000ms, jitter=0ms, toxicity=1.0',
    expectedRules: ["http_p95_latency", "http_error_ratio_5xx"],
    expectedHttpCodes: ["201", "504"],
    expectedEffects: [
      "Order Service aborts calls at its 2000 ms dependency timeout and returns HTTP 504.",
      "Both http_p95_latency (>0.5 s) and http_error_ratio_5xx (>0.10) breach independently and correlate into one incident.",
      "Payment Service still finishes processing delayed requests (~200 OK), creating ambiguous-outcome semantics with zero automatic retries.",
      "Runner keeps fault active until BOTH expected rules confirm open.",
    ],
    measuredExampleIds: ["experiment-008", "experiment-011", "experiment-013", "exp-023-timeout-01"],
    runnerCommand: "python3 scripts/experiment_runner.py --scenario timeout_3000ms --experiment-id exp-023-timeout-02 --execute",
    restorationNote: "Targeted DELETE of chaospilot-latency. Live runner v2.0 execution pending after Exp 023 baseline failure.",
  },
  {
    id: "disconnect",
    title: "Dependency Disconnect (Proxy Disabled)",
    toxicConfig: 'proxy=payment-service, enabled=false, active_toxics=0',
    expectedRules: ["http_error_ratio_5xx"],
    expectedHttpCodes: ["502"],
    expectedEffects: [
      "Order Service fails fast with HTTP 502 and dependency outcome=transport_error (~2–4 ms, no 2 s wait).",
      "Only http_error_ratio_5xx breaches; latency remains low.",
      "Payment Service request counters freeze completely while disconnected.",
      "Restoration requires unchanged proxy identity AND zero toxics of any kind before POST enabled=true.",
    ],
    measuredExampleIds: ["experiment-009", "experiment-012"],
    runnerCommand: "python3 scripts/experiment_runner.py --scenario disconnect --experiment-id exp-024-disconnect-01 --execute",
    restorationNote: "Clean-only restore refuses re-enable if ANY unexpected toxic exists (exit 20 OPERATOR_INTERVENTION_REQUIRED).",
  },
];

export const CURATED_EXPERIMENTS: CuratedExperiment[] = [
  {
    id: "experiment-006",
    shortLabel: "Exp 006",
    title: "19-Bucket Histogram Resolution Verification",
    dateUtc: "2026-12-18",
    scenario: "outage_stop",
    quality: "complete",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-006/summary.json",
    faultSummary: "Payment Service stopped (25 down scrapes) to compare 19-bucket histogram vs Exp 005 coarse buckets.",
    expectedRules: [],
    timings: { ttdMs: null, breachConfirmMs: null, faultDurationMs: null, removalToClearanceMs: null, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: null, http2xx: null, http502: null, http504: null, provenance: "prometheus_query_range" },
    outcomeSummary: "Sustained outage interpolated p95 dropped from 2.950 s (Exp 005) to 2.095 s (vs mean 1.991 s) — an 89.03% reduction in interpolation discrepancy (0.949 s → 0.104 s).",
    limitations: [
      "Manual container stop prior to autonomous detection loop (Phase 4).",
      "Interpolated p95 (2.095 s) is still a histogram bucket estimate, not an exact client percentile.",
    ],
    replay: [
      { label: "Outage sustained (100% 5xx)", phase: "detect", timestamp: "2026-12-18T17:27:10Z", offsetSec: 0.0, summary: "Order Service hit 2 s timeouts; 19-bucket p95 plateaued at 2.095 s (avg 1.991 s).", metrics: { orderP95Ms: 2095.0, paymentP95Ms: 0.95, errorRatePct: 100.0, rps: 0.327326 } },
      { label: "End of sustained outage window", phase: "recover", timestamp: "2026-12-18T17:28:25Z", offsetSec: 75.0, summary: "This window ends while Order still shows errors. A successful scrape alone would not prove recovery.", metrics: { orderP95Ms: 2095.0, paymentP95Ms: null, errorRatePct: 100.0, rps: 0.398204 } },
      { label: "Recovered steady window", phase: "clearance", timestamp: "2026-12-18T17:29:25Z", offsetSec: 135.0, summary: "0% 5xx, mean latency 0.925 ms, p95 mean 2.334 ms, max 1.94 req/s.", metrics: { orderP95Ms: 2.342647, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.936511 } },
    ],
  },
  {
    id: "experiment-007",
    shortLabel: "Exp 007",
    title: "Controlled 1000 ms Downstream Latency",
    dateUtc: "2026-12-18",
    scenario: "latency_1000ms",
    quality: "partial",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-007/summary.json",
    faultSummary: "Toxiproxy latency-1000ms downstream (jitter 0, toxicity 1.0).",
    expectedRules: [],
    timings: { ttdMs: null, breachConfirmMs: null, faultDurationMs: null, removalToClearanceMs: null, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: null, http2xx: null, http502: null, http504: null, provenance: "prometheus_query_range" },
    outcomeSummary: "Order mean latency rose from 2.181 ms → 1002.642 ms (p95 1.475 s) while Payment Service internal mean stayed 0.185 ms (p95 0.961 ms) with 0% 5xx.",
    limitations: [
      "Only 2 baseline query_range samples existed before fault injection.",
      "p95 1.475 s reflects histogram interpolation between the 1.0 s and 1.5 s buckets.",
      "Manual removal; autonomous detector not yet deployed.",
    ],
    replay: [
      { label: "Baseline window", phase: "baseline", timestamp: "2026-12-18T18:18:10Z", offsetSec: 0.0, summary: "n=2 samples: Order avg 2.181 ms, p95 4.531 ms, 0% 5xx.", metrics: { orderP95Ms: 4.6875, paymentP95Ms: 0.985185, errorRatePct: 0.0, rps: 0.452456 } },
      { label: "Sustained 1000 ms fault", phase: "inject", timestamp: "2026-12-18T18:19:15Z", offsetSec: 65.0, summary: "n=28 samples: Order avg 1002.64 ms, p95 1.475 s; Payment avg 0.185 ms; 0% 5xx.", metrics: { orderP95Ms: 1475.0, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 0.650783 } },
      { label: "Recovered window", phase: "clearance", timestamp: "2026-12-18T18:22:30Z", offsetSec: 260.0, summary: "n=4 samples: Order avg 1.631 ms, p95 3.984 ms after manual toxic removal.", metrics: { orderP95Ms: 4.0625, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 0.634898 } },
    ],
  },
  {
    id: "experiment-008",
    shortLabel: "Exp 008",
    title: "3000 ms Timeout vs 2000 ms Order Deadline",
    dateUtc: "2026-12-18",
    scenario: "timeout_3000ms",
    quality: "complete",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-008/summary.json",
    faultSummary: "3000 ms downstream delay exceeding 2000 ms Order Service dependency timeout.",
    expectedRules: [],
    timings: { ttdMs: null, breachConfirmMs: null, faultDurationMs: null, removalToClearanceMs: null, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 555, http2xx: 425, http502: 0, http504: 129, provenance: "prometheus_counter_deltas" },
    outcomeSummary: "Recorded 425 HTTP 201, 129 HTTP 504, and 1 HTTP 499 canceled request while Payment Service recorded 554 approved HTTP 200 calls across the same window.",
    limitations: [
      "Aggregate Payment counter supports ambiguous-outcome behavior but does not prove per-request correlation.",
      "Zero retries were executed; duplicate-payment absence was not independently proved.",
    ],
    replay: [
      { label: "Initial counter snapshot", phase: "baseline", timestamp: "2026-12-18T18:38:40Z", offsetSec: 0.0, summary: "Baseline counter snapshot before 3000 ms timeout injection.", metrics: { orderP95Ms: null, paymentP95Ms: 0.95, errorRatePct: null, rps: 0.0 } },
      { label: "Timeouts firing (504)", phase: "inject", timestamp: "2026-12-18T18:41:00Z", offsetSec: 140.0, summary: "Across both episodes the archive recorded 129 timeouts and 554 Payment approvals.", metrics: { orderP95Ms: 2095.0, paymentP95Ms: 0.95, errorRatePct: 100.0, rps: 0.39806 } },
      { label: "Recovery between episodes", phase: "recover", timestamp: "2026-12-18T18:44:05Z", offsetSec: 325.0, summary: "Order recovered after the first delay was removed. A second timeout episode followed.", metrics: { orderP95Ms: 3.925, paymentP95Ms: 0.959048, errorRatePct: 0.0, rps: 1.920951 } },
    ],
  },
  {
    id: "experiment-010",
    shortLabel: "Exp 010",
    title: "First automatic anomaly detection",
    dateUtc: "2026-12-20",
    scenario: "latency_1000ms",
    quality: "complete",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-010/summary.json",
    faultSummary: "1000 ms downstream latency detected autonomously by Phase 6.5 monitoring loop.",
    expectedRules: ["http_p95_latency"],
    timings: { ttdMs: 22803, breachConfirmMs: 9846, faultDurationMs: 140000, removalToClearanceMs: 67011, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 498, http2xx: 498, http502: 0, http504: 0, provenance: "developer_reported" },
    outcomeSummary: "Confirmed http_p95_latency anomaly ~22.8 s after injection (9.846 s breach confirmation, 3 consecutive breaches) and cleared ~67.0 s after manual removal.",
    limitations: [
      "Manual second-precision injection/removal timestamps (±1 s).",
      "Traffic summary developer-reported rather than archived runner summary.",
    ],
    replay: [
      { label: "Fault injected", phase: "inject", timestamp: "2026-12-20T17:10:49Z", offsetSec: 0.0, summary: "1000 ms downstream latency applied on payment-service proxy.", metrics: { orderP95Ms: 2.464244, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.843806 } },
      { label: "First breach observed", phase: "detect", timestamp: "2026-12-20T17:11:01.956Z", offsetSec: 12.956, summary: "Breach streak 1/3 started on order-service http_p95_latency (>0.5 s).", metrics: { orderP95Ms: 1040.0, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.679506 } },
      { label: "Anomaly confirmed OPEN", phase: "detect", timestamp: "2026-12-20T17:11:11.802Z", offsetSec: 22.802, summary: "3/3 consecutive breaches confirmed opening event.", metrics: { orderP95Ms: 1318.181818, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.457328 } },
      { label: "Manual toxic removal", phase: "cleanup", timestamp: "2026-12-20T17:13:09Z", offsetSec: 140.0, summary: "Toxic cleared manually; 60s rolling window still draining.", metrics: { orderP95Ms: 1475.0, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 0.639141 } },
      { label: "First recovery observation", phase: "recover", timestamp: "2026-12-20T17:14:06.160Z", offsetSec: 197.16, summary: "Recovery streak 1/3 below 0.3 s hysteresis threshold.", metrics: { orderP95Ms: 2.479231, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.790772 } },
      { label: "Anomaly cleared", phase: "clearance", timestamp: "2026-12-20T17:14:16.010Z", offsetSec: 207.01, summary: "3/3 consecutive healthy observations confirmed clearance.", metrics: { orderP95Ms: 2.454348, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.863524 } },
    ],
  },
  {
    id: "experiment-011",
    shortLabel: "Exp 011",
    title: "Multi-Rule Timeout Detection (Latency + 5xx)",
    dateUtc: "2026-12-20",
    scenario: "timeout_3000ms",
    quality: "complete",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-011/summary.json",
    faultSummary: "3000 ms downstream delay triggered both http_p95_latency and http_error_ratio_5xx.",
    expectedRules: ["http_p95_latency", "http_error_ratio_5xx"],
    timings: { ttdMs: 32682, breachConfirmMs: 10001, faultDurationMs: 105000, removalToClearanceMs: 62157, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 513, http2xx: 472, http502: 0, http504: 41, provenance: "raw_traffic_log" },
    outcomeSummary: "Latency opened ~32.7 s post-injection; 5xx error ratio opened 5.002 s later (~37.7 s). Both cleared together ~62.2 s post-removal. 41 contiguous HTTP 504s matched Prometheus exactly.",
    limitations: [
      "Manual second-precision injection/removal timestamps (±1 s).",
      "No persistent incident storage yet (pre-Phase 7).",
    ],
    replay: [
      { label: "Fault injected (3000 ms)", phase: "inject", timestamp: "2026-12-20T17:26:15Z", offsetSec: 0.0, summary: "Exceeds 2000 ms Order dependency timeout.", metrics: { orderP95Ms: 2.466209, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.845457 } },
      { label: "Latency rule opened", phase: "detect", timestamp: "2026-12-20T17:26:47.681Z", offsetSec: 32.681, summary: "http_p95_latency confirmed 3/3 (>0.5 s).", metrics: { orderP95Ms: 2069.5, paymentP95Ms: 0.95, errorRatePct: 16.098662, rps: 1.109795 } },
      { label: "5xx rule opened (+5.002 s)", phase: "detect", timestamp: "2026-12-20T17:26:52.683Z", offsetSec: 37.683, summary: "http_error_ratio_5xx confirmed 3/3 (>0.10).", metrics: { orderP95Ms: 2077.5, paymentP95Ms: 0.95, errorRatePct: 21.700115, rps: 0.979331 } },
      { label: "Manual removal", phase: "cleanup", timestamp: "2026-12-20T17:28:00Z", offsetSec: 105.0, summary: "Toxic removed; rolling 60s window drains.", metrics: { orderP95Ms: 2095.0, paymentP95Ms: 0.95, errorRatePct: 100.0, rps: 0.401929 } },
      { label: "Both rules cleared", phase: "clearance", timestamp: "2026-12-20T17:29:02.156Z", offsetSec: 167.156, summary: "p95 returned to 2.45 ms and 5xx ratio to 0%.", metrics: { orderP95Ms: 2.445294, paymentP95Ms: 0.959406, errorRatePct: 0.0, rps: 1.863354 } },
    ],
  },
  {
    id: "experiment-012",
    shortLabel: "Exp 012",
    title: "Disconnect Fast-Fail Detection (HTTP 502)",
    dateUtc: "2026-12-20",
    scenario: "disconnect",
    quality: "partial",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-012/summary.json",
    faultSummary: "Toxiproxy payment-service proxy disabled (enabled=false, 0 toxics).",
    expectedRules: ["http_error_ratio_5xx"],
    timings: { ttdMs: 23969, breachConfirmMs: 9852, faultDurationMs: 112000, removalToClearanceMs: 71355, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 473, http2xx: 267, http502: 206, http504: 0, provenance: "raw_traffic_log_no_footer" },
    outcomeSummary: "Fast-fail 502 responses averaged 3.37 ms (vs 2000 ms timeouts); Payment Service counter froze at 1033 throughout outage. Error-ratio rule opened at ~24.0 s and cleared at ~71.4 s post-restore.",
    limitations: [
      "traffic.log lacked summary footer (counts derived from 473 raw lines).",
      "Manual restoration via ./scripts/fault-clear.sh --enable-proxy.",
    ],
    replay: [
      { label: "Proxy disabled", phase: "inject", timestamp: "2026-12-20T17:40:40Z", offsetSec: 0.0, summary: "enabled=false; Payment counter frozen at 1033.", metrics: { orderP95Ms: 10.75, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 0.346981 } },
      { label: "First 5xx breach", phase: "detect", timestamp: "2026-12-20T17:40:54.117Z", offsetSec: 14.117, summary: "502 fast-fail errors breached 10% threshold.", metrics: { orderP95Ms: 4.25, paymentP95Ms: 0.95, errorRatePct: 38.34729, rps: 0.651663 } },
      { label: "Anomaly confirmed", phase: "detect", timestamp: "2026-12-20T17:41:03.969Z", offsetSec: 23.969, summary: "Observed 5xx ratio 0.6253 (3/3 breaches).", metrics: { orderP95Ms: 3.875, paymentP95Ms: 0.95, errorRatePct: 57.837865, rps: 0.950758 } },
      { label: "Manual proxy restore", phase: "cleanup", timestamp: "2026-12-20T17:42:32Z", offsetSec: 112.0, summary: "enabled=true, 0 toxics verified.", metrics: { orderP95Ms: 3.71875, paymentP95Ms: null, errorRatePct: 100.0, rps: 1.859346 } },
      { label: "Anomaly cleared", phase: "clearance", timestamp: "2026-12-20T17:43:43.354Z", offsetSec: 183.354, summary: "Error ratio reached 0% across 3/3 healthy checks.", metrics: { orderP95Ms: 2.462952, paymentP95Ms: 0.969192, errorRatePct: 0.0, rps: 1.843604 } },
    ],
  },
  {
    id: "experiment-013",
    shortLabel: "Exp 013",
    title: "First Persistent Incident & Multi-Rule Correlation",
    dateUtc: "2026-12-20",
    scenario: "timeout_3000ms",
    quality: "complete",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-013/summary.json",
    faultSummary: "3000 ms downstream timeout correlated 2 anomaly rules into 1 durable PostgreSQL incident.",
    expectedRules: ["http_p95_latency", "http_error_ratio_5xx"],
    timings: { ttdMs: 29366, breachConfirmMs: null, faultDurationMs: 129000, removalToClearanceMs: 59929, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 477, http2xx: 427, http502: 0, http504: 50, provenance: "raw_traffic_log" },
    outcomeSummary: "Created inc-ceecf6d7... (v4, 2 episodes, 4 append-only audit events, SHA-256 event IDs verified). Both episodes correlated under one unresolved order-service incident.",
    limitations: [
      "Manual injection/removal timestamps (±1 s).",
      "Incident stayed OPEN (no autonomous recovery deployed in Phase 7).",
    ],
    incidentId: "inc-ceecf6d702b7435874fe2769cdadbaa2",
    replay: [
      { label: "Fault injected", phase: "inject", timestamp: "2026-12-20T19:11:49Z", offsetSec: 0.0, summary: "3000 ms delay against 2000 ms timeout.", metrics: { orderP95Ms: 2.895833, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.842461 } },
      { label: "Incident created (latency)", phase: "detect", timestamp: "2026-12-20T19:12:18.365Z", offsetSec: 29.365, summary: "Persisted to PostgreSQL in 53.8 ms.", metrics: { orderP95Ms: 2063.888889, paymentP95Ms: 0.95, errorRatePct: 13.846154, rps: 1.18505 } },
      { label: "Second rule attached (5xx)", phase: "detect", timestamp: "2026-12-20T19:12:28.366Z", offsetSec: 39.366, summary: "Attached to same inc-ceecf6d7... (+10.0 s stagger).", metrics: { orderP95Ms: 2080.384615, paymentP95Ms: 0.95, errorRatePct: 25.490196, rps: 0.929809 } },
      { label: "Manual removal", phase: "cleanup", timestamp: "2026-12-20T19:13:58Z", offsetSec: 129.0, summary: "Proxy restored to 0 toxics.", metrics: { orderP95Ms: 2095.0, paymentP95Ms: 0.95, errorRatePct: 100.0, rps: 0.401489 } },
      { label: "Both episodes cleared", phase: "clearance", timestamp: "2026-12-20T19:14:57.929Z", offsetSec: 188.929, summary: "Incident remained OPEN (0 active anomalies).", metrics: { orderP95Ms: 2.463393, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.841084 } },
    ],
  },
  {
    id: "experiment-014",
    shortLabel: "Exp 014",
    title: "Restart during an active anomaly",
    dateUtc: "2026-12-21",
    scenario: "latency_1000ms",
    quality: "complete",
    runnerStatus: "MANUAL_VERIFIED",
    evidencePath: "evidence/experiment-014/summary.json",
    faultSummary: "Go control plane restarted mid-fault with 1 active latency anomaly episode.",
    expectedRules: ["http_p95_latency"],
    timings: { ttdMs: 24629.736, breachConfirmMs: 9999.63, faultDurationMs: 174000, removalToClearanceMs: 65624.838, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 674, http2xx: 674, http502: 0, http504: 0, provenance: "raw_traffic_log" },
    outcomeSummary: "Graceful shutdown stopped with 0 pending events; startup reconciliation restored active_episodes_restored=1 in ~760 ms without duplicating the opening event ID.",
    limitations: [
      "Manual restart timing (~1 s precision).",
    ],
    incidentId: "inc-ceecf6d702b7435874fe2769cdadbaa2",
    replay: [
      { label: "Latency anomaly opened", phase: "detect", timestamp: "2026-12-21T11:03:39.629Z", offsetSec: 0.0, summary: "Attached to inc-ceecf6d7... (p95 1.352 s).", metrics: { orderP95Ms: 1292.5, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 1.506243 } },
      { label: "API restart & reconciliation", phase: "investigate", timestamp: "2026-12-21T11:04:34.518Z", offsetSec: 54.889, summary: "active_episodes_restored=1, zero duplicate opening events.", metrics: { orderP95Ms: 1475.0, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 0.635901 } },
      { label: "Fault manually removed", phase: "cleanup", timestamp: "2026-12-21T11:06:09Z", offsetSec: 149.371, summary: "Toxic cleared; waiting for rolling window drain.", metrics: { orderP95Ms: 1475.0, paymentP95Ms: 0.95, errorRatePct: 0.0, rps: 0.653654 } },
      { label: "Original episode cleared", phase: "clearance", timestamp: "2026-12-21T11:07:14.624Z", offsetSec: 214.995, summary: "p95 returned to 2.482 ms on the restored episode.", metrics: { orderP95Ms: 2.450272, paymentP95Ms: 0.9595, errorRatePct: 0.0, rps: 1.836698 } },
    ],
  },
  {
    id: "experiment-015",
    shortLabel: "Exp 015",
    title: "Auto-Dispatch Fail-Closed on Gemini HTTP 503",
    dateUtc: "2026-12-21",
    scenario: "latency_1000ms",
    quality: "complete",
    runnerStatus: "UNCERTAIN_FAIL_CLOSED",
    evidencePath: "evidence/experiment-015/summary.json",
    faultSummary: "1000 ms latency triggered durable auto-dispatch; Gemini 3.5 Flash-Lite returned HTTP 503.",
    expectedRules: ["http_p95_latency"],
    timings: { ttdMs: 19927, breachConfirmMs: null, faultDurationMs: 129501, removalToClearanceMs: 60960, investigationMs: 2092.194, actuatorMs: null, verificationMs: null },
    traffic: { total: 509, http2xx: 509, http502: 0, http504: 0, provenance: "archived_logs" },
    outcomeSummary: "Auto-dispatch enqueued (+53.6 ms), claimed (+931.9 ms), and settled UNCERTAIN after HTTP 503 with 0 automatic retries and conservative budget retention (0 recovery actions).",
    limitations: [
      "Upstream LLM HTTP 503 prevented RCA generation; no autonomous remediation executed.",
    ],
    replay: [
      { label: "Fault injected", phase: "inject", timestamp: "2026-12-21T14:29:38.833Z", offsetSec: 0.0, summary: "1000 ms downstream latency.", metrics: { orderP95Ms: 2.498171, paymentP95Ms: 0.96044, errorRatePct: null, rps: 1.849133 } },
      { label: "Anomaly & job enqueued", phase: "detect", timestamp: "2026-12-21T14:29:58.813Z", offsetSec: 19.98, summary: "Outbox enqueue overhead 53.59 ms; claimed in 931.9 ms.", metrics: { orderP95Ms: 1266.666667, paymentP95Ms: 0.960795, errorRatePct: null, rps: 1.523367 } },
      { label: "Gemini HTTP 503 → UNCERTAIN", phase: "failed", timestamp: "2026-12-21T14:30:02.133Z", offsetSec: 23.3, summary: "0 retries, budget conservatively retained, 0 recovery actions.", metrics: { orderP95Ms: 1339.583333, paymentP95Ms: 0.961585, errorRatePct: null, rps: 1.396395 } },
      { label: "Manual removal & clearance", phase: "clearance", timestamp: "2026-12-21T14:32:49.294Z", offsetSec: 190.461, summary: "Anomaly cleared 60.96 s after manual fault removal.", metrics: { orderP95Ms: 2.449167, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.834063 } },
    ],
  },
  {
    id: "experiment-019",
    shortLabel: "Exp 019",
    title: "First Operator-Approved Closed-Loop Recovery",
    dateUtc: "2026-12-23",
    scenario: "latency_1000ms",
    quality: "partial",
    runnerStatus: "VERIFIED_RECOVERED",
    evidencePath: "evidence/experiment-019/summary.json",
    faultSummary: "1000 ms latency → Gemini 3.1 Flash-Lite RCA → policy ALLOW → operator approval → Toxiproxy actuator → post-action verification → RESOLVED.",
    expectedRules: ["http_p95_latency"],
    timings: { ttdMs: 24798, breachConfirmMs: null, faultDurationMs: 84938, removalToClearanceMs: null, investigationMs: 3639.925, actuatorMs: 19.847, verificationMs: 70274.838 },
    traffic: { total: 685, http2xx: 685, http502: 0, http504: 0, provenance: "recovered_docker_logs" },
    outcomeSummary: "inc-ceecf6d7... transitioned OPEN → RESOLVED (v23) in 155.29 s inject-to-resolved. Actuator removed toxic in 19.847 ms; verifier recorded 12 PRE_WINDOW_IGNORED + 3 QUALIFYING_HEALTHY observations.",
    limitations: [
      "Operator-approved (not hands-free autonomous): included 28.86 s + 27.36 s operator wait times.",
      "Some raw post-experiment files were overwritten and excluded; logs/metrics recovered from Docker logs & Prometheus.",
      "Single run (n=1), NOT statistical MTTR. Causal resolution link is not persisted in schema 1.0.",
    ],
    incidentId: "inc-ceecf6d702b7435874fe2769cdadbaa2",
    openingEventId: "anom-9bd837d2899ccb6ac1ec8cd98e069a9c9f74c9c51304ea151b1da357eb52ee9a",
    replay: [
      { label: "Fault injected (1000 ms)", phase: "inject", timestamp: "2026-12-23T17:56:53.974496Z", offsetSec: 0.0, summary: "Downstream latency applied; 54/55 fault-window requests >=1000 ms.", metrics: { orderP95Ms: null, paymentP95Ms: null, errorRatePct: null, rps: null } },
      { label: "Anomaly confirmed", phase: "detect", timestamp: "2026-12-23T17:57:18.772448Z", offsetSec: 24.798, summary: "The detector confirmed the anomaly 24.80 s after injection finished.", metrics: { orderP95Ms: null, paymentP95Ms: null, errorRatePct: null, rps: null } },
      { label: "AI investigation completed (3.64 s)", phase: "investigate", timestamp: "2026-12-23T17:57:51.435395Z", offsetSec: 57.461, summary: "gemini-3.1-flash-lite, 23,285 tokens, 1 model call, 0 retries.", metrics: { orderP95Ms: null, paymentP95Ms: null, errorRatePct: null, rps: null } },
      { label: "Delay removed (19.8 ms)", phase: "recover", timestamp: "2026-12-23T17:58:18.912414Z", offsetSec: 84.938, summary: "Policy ALLOW + explicit operator approval; confirmed_removed.", metrics: { orderP95Ms: null, paymentP95Ms: null, errorRatePct: null, rps: null } },
      { label: "Recovery verified · resolved", phase: "clearance", timestamp: "2026-12-23T17:59:29.187252Z", offsetSec: 155.213, summary: "12 PRE_WINDOW_IGNORED + 3 QUALIFYING_HEALTHY (70.27 s verification).", metrics: { orderP95Ms: null, paymentP95Ms: null, errorRatePct: null, rps: null } },
    ],
  },
  {
    id: "experiment-020",
    shortLabel: "Exp 020",
    title: "First Successful Automatic Investigation Dispatch",
    dateUtc: "2026-12-24",
    scenario: "latency_1000ms",
    quality: "complete",
    runnerStatus: "DISPATCHED_COMPLETED",
    evidencePath: "evidence/experiment-020/summary.json",
    faultSummary: "1000 ms latency automatically enqueued, claimed, and diagnosed by gemini-3.1-flash-lite with 0 manual POSTs.",
    expectedRules: ["http_p95_latency"],
    timings: { ttdMs: 25020, breachConfirmMs: null, faultDurationMs: null, removalToClearanceMs: 63270, investigationMs: 5963.847, actuatorMs: null, verificationMs: null },
    traffic: { total: 959, http2xx: 959, http502: 0, http504: 0, provenance: "archived_traffic_log" },
    outcomeSummary: "job-c84f75a3... DISPATCHED (queue wait 936.823 ms) → inv-14dbf0e0... COMPLETED in 5963.847 ms (23,391 tokens, 0 retries, budget 6/0/4 → 6/0/5). 0 recovery actions.",
    limitations: [
      "Semantic caveat (PARTIAL_DEPENDENCY_PATH_CORRECT): localized order→payment path but partially conflated dependency p95 with flat payment-service internal p95 and did not identify Toxiproxy.",
      "Confidence score (0.85) is uncalibrated.",
    ],
    incidentId: "inc-1c47777e2157a96e820af25331f040dc",
    openingEventId: "anom-cefd44f7040c0bc9f2720112fa623246c47a44fc1501859f608ac31cd6c8ca15",
    replay: [
      { label: "Anomaly confirmed", phase: "detect", timestamp: "2026-12-24T16:57:50.626037Z", offsetSec: 0.0, summary: "TTD 25.02 s; enqueue overhead 34.45 ms.", metrics: { orderP95Ms: 1364.285714, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.38585 } },
      { label: "Worker claimed & investigated", phase: "investigate", timestamp: "2026-12-24T16:57:57.776149Z", offsetSec: 7.15, summary: "Queue wait 936.8 ms; Gemini 3.1 Flash-Lite COMPLETED in 5.96 s.", metrics: { orderP95Ms: 1398.529412, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.262349 } },
      { label: "Anomaly cleared (+63.3 s)", phase: "clearance", timestamp: "2026-12-24T17:00:44.848828Z", offsetSec: 174.223, summary: "Manual clear restored baseline; budget settled 6/0/5.", metrics: { orderP95Ms: 2.390789, paymentP95Ms: 0.959314, errorRatePct: null, rps: 1.884445 } },
    ],
  },
  {
    id: "experiment-021",
    shortLabel: "Exp 021",
    title: "Automated Runner v1.0 Trial (Partial Traffic Footer)",
    dateUtc: "2026-12-24",
    scenario: "latency_1000ms",
    quality: "partial",
    runnerStatus: "COMPLETED",
    evidencePath: "evidence/experiment-021/summary.json",
    faultSummary: "First archived run of scripts/experiment_runner.py v1.0 (latency_1000ms).",
    expectedRules: ["http_p95_latency"],
    timings: { ttdMs: 25371.104, breachConfirmMs: 9999.035, faultDurationMs: 30084.791, removalToClearanceMs: 65062.14, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 270, http2xx: 270, http502: 0, http504: 0, provenance: "reconciled_from_raw_log" },
    outcomeSummary: "COMPLETED (exit 0), cleanup_verified=true, TTD 25.37 s, removal→clearance 65.06 s. Exposed missing SIGTERM trap in generate-traffic.sh (summary.json had traffic_summary_not_found).",
    limitations: [
      "Executed from uncommitted working tree on 9256be8.",
      "Original summary.json lacks traffic footer; 270/270 HTTP 201 reconciled independently from raw log.",
    ],
    incidentId: "inc-1c47777e2157a96e820af25331f040dc",
    openingEventId: "anom-1e1ce3726d36ce8f2217ff8a071de26db454b7cfa4054d2dbc9f5b8a1805ad23",
    replay: [
      { label: "Fault injected", phase: "inject", timestamp: "2026-12-24T17:39:44.626Z", offsetSec: 0.0, summary: "Runner injected chaospilot-latency (1000 ms).", metrics: { orderP95Ms: 2.499096, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.841889 } },
      { label: "First breach", phase: "detect", timestamp: "2026-12-24T17:39:59.998Z", offsetSec: 15.372, summary: "Order p95 breached >0.5 s.", metrics: { orderP95Ms: 1129.166667, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.623465 } },
      { label: "Confirmed OPEN", phase: "detect", timestamp: "2026-12-24T17:40:09.997Z", offsetSec: 25.371, summary: "9.999 s confirmation streak.", metrics: { orderP95Ms: 1351.923077, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.404571 } },
      { label: "Targeted cleanup", phase: "cleanup", timestamp: "2026-12-24T17:40:14.711Z", offsetSec: 30.085, summary: "Targeted DELETE verified; fault duration 30.08 s.", metrics: { orderP95Ms: 1351.923077, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.404571 } },
      { label: "Cleared", phase: "clearance", timestamp: "2026-12-24T17:41:19.773Z", offsetSec: 95.147, summary: "65.06 s post-removal clearance; active duration 69.78 s.", metrics: { orderP95Ms: 2.445536, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.838905 } },
    ],
  },
  {
    id: "experiment-022",
    shortLabel: "Exp 022",
    title: "Automated latency run with complete traffic records",
    dateUtc: "2026-12-24",
    scenario: "latency_1000ms",
    quality: "complete",
    runnerStatus: "COMPLETED",
    evidencePath: "evidence/experiment-022/summary.json",
    faultSummary: "Clean committed fb7edfa run confirming graceful SIGTERM traffic summary footer.",
    expectedRules: ["http_p95_latency"],
    timings: { ttdMs: 23259.178, breachConfirmMs: 10000.256, faultDurationMs: 25035.097, removalToClearanceMs: 67987.913, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 275, http2xx: 275, http502: 0, http504: 0, provenance: "script_summary" },
    outcomeSummary: "COMPLETED (exit 0), evidence_completeness=complete, provenance=script_summary, cleanup_verified=true, 275/275 HTTP 201 (max 1019.18 ms), TTD 23.26 s, active 69.76 s.",
    limitations: [
      "Single trial (n=1), NOT statistical MTTD/MTTR.",
      "Absent Prometheus 5xx series alone does not prove zero 5xx (raw traffic log independently confirms 0).",
    ],
    incidentId: "inc-1c47777e2157a96e820af25331f040dc",
    openingEventId: "anom-d38f040cb9af8e9eeff1990667295d9b9144100338f1907563b9961b2f270253",
    replay: [
      { label: "Baseline clean", phase: "baseline", timestamp: "2026-12-24T17:50:10.843607Z", offsetSec: 0.0, summary: "0 baseline anomalies; clean proxy and safety flags verified.", metrics: { orderP95Ms: 2.895833, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.837633 } },
      { label: "Fault injected", phase: "inject", timestamp: "2026-12-24T17:50:10.919310Z", offsetSec: 0.076, summary: "chaospilot-latency (1000 ms) active.", metrics: { orderP95Ms: 3.178571, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.871937 } },
      { label: "Confirmed OPEN", phase: "detect", timestamp: "2026-12-24T17:50:34.178487Z", offsetSec: 23.335, summary: "TTD 23.259 s (10.000 s breach confirmation).", metrics: { orderP95Ms: 1335.416667, paymentP95Ms: 0.961585, errorRatePct: null, rps: 1.453301 } },
      { label: "Targeted cleanup", phase: "cleanup", timestamp: "2026-12-24T17:50:35.954407Z", offsetSec: 25.111, summary: "Fault duration 25.035 s; toxic deleted and verified.", metrics: { orderP95Ms: 1380.0, paymentP95Ms: 0.9625, errorRatePct: null, rps: 1.324552 } },
      { label: "Cleared (complete)", phase: "clearance", timestamp: "2026-12-24T17:51:43.942Z", offsetSec: 93.098, summary: "67.988 s removal→clearance; script_summary 275/275 HTTP 201.", metrics: { orderP95Ms: 2.444207, paymentP95Ms: 0.95, errorRatePct: null, rps: 1.839206 } },
    ],
  },
  {
    id: "exp-023-timeout-01",
    shortLabel: "Exp 023 (Failed)",
    title: "Timeout Runner v2.0 — Baseline Aborted",
    dateUtc: "2026-12-24",
    scenario: "timeout_3000ms",
    quality: "failed",
    runnerStatus: "BASELINE_FAILED",
    evidencePath: "Local runner archive · exp-023-timeout-01/summary.json",
    faultSummary: "Runner v2.0 aborted during baseline before injecting any fault (exit_code=12).",
    expectedRules: ["http_p95_latency", "http_error_ratio_5xx"],
    timings: { ttdMs: null, breachConfirmMs: null, faultDurationMs: 0, removalToClearanceMs: null, investigationMs: null, actuatorMs: null, verificationMs: null },
    traffic: { total: 94, http2xx: 94, http502: 0, http504: 0, provenance: "script_summary" },
    outcomeSummary: "Baseline failed before injection. All 94 requests returned HTTP 201 with a mean of 3.57 ms. The traffic log covers 737.27 seconds.",
    limitations: [
      "Preserved intentionally to prevent survivorship bias — timeout_3000ms runner v2.0 live execution remains PENDING.",
      "Do NOT treat this record as a timeout detection test.",
    ],
    replay: [
      { label: "Baseline traffic started", phase: "baseline", timestamp: "2026-12-24T18:13:32.689747Z", offsetSec: 0.0, summary: "The runner started traffic before deciding whether to inject a fault.", metrics: { orderP95Ms: null, paymentP95Ms: null, errorRatePct: null, rps: null } },
      { label: "Baseline aborted (exit 12)", phase: "failed", timestamp: "2026-12-24T18:25:53.557830Z", offsetSec: 740.868, summary: "Traffic generator exited prematurely (94/94 201, 737.3 s). Zero fault injected.", metrics: { orderP95Ms: null, paymentP95Ms: null, errorRatePct: null, rps: null } },
    ],
  },
];

export function getCuratedExperiment(id: string): CuratedExperiment | undefined {
  return CURATED_EXPERIMENTS.find((e) => e.id === id);
}
