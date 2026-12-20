package detection

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func f64(v float64) *float64 { return &v }

func validM(v float64, unit string) telemetry.Measurement {
	return telemetry.Measurement{Status: telemetry.StatusValid, Value: f64(v), Unit: unit}
}

func statusM(st telemetry.MeasurementStatus, unit, raw, errMsg string) telemetry.Measurement {
	return telemetry.Measurement{Status: st, Unit: unit, RawValue: raw, Error: errMsg}
}

func baseSnap(ts time.Time, ord, pay telemetry.ServiceMetrics) telemetry.Snapshot {
	return telemetry.Snapshot{
		EvaluationTime:   ts,
		Window:           "60s",
		Status:           telemetry.SnapshotComplete,
		QueriesSucceeded: 7,
		QueriesFailed:    0,
		Services: map[string]telemetry.ServiceMetrics{
			telemetry.OrderService:   ord,
			telemetry.PaymentService: pay,
		},
	}
}

func healthySvc(svc string, count, errRatio, p95 float64) telemetry.ServiceMetrics {
	return telemetry.ServiceMetrics{
		Service:         svc,
		Availability:    validM(1, telemetry.UnitBool01),
		RequestRate:     validM(count/60.0, telemetry.UnitReqPerSec),
		RequestCountEst: validM(count, telemetry.UnitReqEst),
		ErrorRatio5xx:   validM(errRatio, telemetry.UnitRatio01),
		P95Latency:      validM(p95, telemetry.UnitSeconds),
	}
}

func ruleByID(t *testing.T, sr ServiceResult, id RuleID) RuleResult {
	t.Helper()
	for _, r := range sr.Rules {
		if r.RuleID == id {
			return r
		}
	}
	t.Fatalf("rule %q not found in %+v", id, sr.Rules)
	return RuleResult{}
}

func svcResult(t *testing.T, ev Evaluation, svc string) ServiceResult {
	t.Helper()
	for _, s := range ev.Services {
		if s.Service == svc {
			return s
		}
	}
	t.Fatalf("service %q not found in %+v", svc, ev.Services)
	return ServiceResult{}
}

func TestConfigValidation(t *testing.T) {
	t.Parallel()

	invalid := []struct {
		name string
		cfg  Config
	}{
		{"empty service", Config{Services: []string{"  "}}},
		{"duplicate service", Config{Services: []string{"a", "a"}}},
		{"negative latency", Config{MaxLatencyP95Seconds: -0.5}},
		{"NaN latency", Config{MaxLatencyP95Seconds: math.NaN()}},
		{"Inf latency", Config{MaxLatencyP95Seconds: math.Inf(1)}},
		{"error ratio > 1", Config{MaxErrorRatio5xx: 1.1}},
		{"error ratio < 0", Config{MaxErrorRatio5xx: -0.1}},
		{"negative min requests", Config{MinRequestCount: -1}},
		{"Inf min requests", Config{MinRequestCount: math.Inf(1)}},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(tc.cfg); err == nil {
				t.Fatalf("expected error for %+v", tc.cfg)
			}
		})
	}
}

func TestEvaluatorBoundariesAndSafetySemantics(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 12, 20, 16, 30, 0, 0, time.UTC)
	ev, err := New(Config{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tests := []struct {
		name       string
		snap       telemetry.Snapshot
		wantOrd    ServiceAssessment
		wantAvail  RuleStatus
		wantErrR   RuleStatus
		wantLat    RuleStatus
		wantErrRsn string
	}{
		{
			name:      "1. healthy active traffic",
			snap:      baseSnap(ts, healthySvc(telemetry.OrderService, 100, 0, 0.003), healthySvc(telemetry.PaymentService, 100, 0, 0.001)),
			wantOrd:   AssessmentHealthy,
			wantAvail: RuleNormal, wantErrR: RuleNormal, wantLat: RuleNormal,
		},
		{
			name: "2. idle traffic (zero count, missing ratio, NaN latency)",
			snap: baseSnap(ts, telemetry.ServiceMetrics{
				Service:         telemetry.OrderService,
				Availability:    validM(1, telemetry.UnitBool01),
				RequestCountEst: validM(0, telemetry.UnitReqEst),
				ErrorRatio5xx:   statusM(telemetry.StatusMissing, telemetry.UnitRatio01, "", ""),
				P95Latency:      statusM(telemetry.StatusNonFinite, telemetry.UnitSeconds, "NaN", "non-finite"),
			}, healthySvc(telemetry.PaymentService, 50, 0, 0.001)),
			wantOrd:   AssessmentUnknown,
			wantAvail: RuleNormal, wantErrR: RuleUnknown, wantLat: RuleUnknown,
			wantErrRsn: ReasonInsufficientTraffic,
		},
		{
			name:      "3. low traffic below minimum (9.9 < 10)",
			snap:      baseSnap(ts, healthySvc(telemetry.OrderService, 9.9, 0.5, 2.0), healthySvc(telemetry.PaymentService, 50, 0, 0.001)),
			wantOrd:   AssessmentUnknown,
			wantAvail: RuleNormal, wantErrR: RuleUnknown, wantLat: RuleUnknown,
			wantErrRsn: ReasonInsufficientTraffic,
		},
		{
			name:      "4. traffic exactly at minimum (10.0)",
			snap:      baseSnap(ts, healthySvc(telemetry.OrderService, 10.0, 0, 0.1), healthySvc(telemetry.PaymentService, 50, 0, 0.001)),
			wantOrd:   AssessmentHealthy,
			wantAvail: RuleNormal, wantErrR: RuleNormal, wantLat: RuleNormal,
		},
		{
			name:      "5. latency equal to threshold (0.5s) is normal",
			snap:      baseSnap(ts, healthySvc(telemetry.OrderService, 20, 0, 0.5), healthySvc(telemetry.PaymentService, 20, 0, 0.001)),
			wantOrd:   AssessmentHealthy,
			wantAvail: RuleNormal, wantErrR: RuleNormal, wantLat: RuleNormal,
		},
		{
			name:      "5b. latency above threshold (0.501s) breaches",
			snap:      baseSnap(ts, healthySvc(telemetry.OrderService, 20, 0, 0.501), healthySvc(telemetry.PaymentService, 20, 0, 0.001)),
			wantOrd:   AssessmentAbnormal,
			wantAvail: RuleNormal, wantErrR: RuleNormal, wantLat: RuleBreached,
		},
		{
			name:      "6. error ratio equal to threshold (0.10) is normal",
			snap:      baseSnap(ts, healthySvc(telemetry.OrderService, 20, 0.10, 0.01), healthySvc(telemetry.PaymentService, 20, 0, 0.001)),
			wantOrd:   AssessmentHealthy,
			wantAvail: RuleNormal, wantErrR: RuleNormal, wantLat: RuleNormal,
		},
		{
			name:      "6b. error ratio above threshold (0.101) breaches",
			snap:      baseSnap(ts, healthySvc(telemetry.OrderService, 20, 0.101, 0.01), healthySvc(telemetry.PaymentService, 20, 0, 0.001)),
			wantOrd:   AssessmentAbnormal,
			wantAvail: RuleNormal, wantErrR: RuleBreached, wantLat: RuleNormal,
		},
		{
			name: "7. availability zero without traffic breaches availability and marks traffic rules unknown",
			snap: baseSnap(ts, telemetry.ServiceMetrics{
				Service:         telemetry.OrderService,
				Availability:    validM(0, telemetry.UnitBool01),
				RequestCountEst: validM(0, telemetry.UnitReqEst),
				ErrorRatio5xx:   statusM(telemetry.StatusMissing, telemetry.UnitRatio01, "", ""),
				P95Latency:      statusM(telemetry.StatusMissing, telemetry.UnitSeconds, "", ""),
			}, healthySvc(telemetry.PaymentService, 20, 0, 0.001)),
			wantOrd:   AssessmentAbnormal,
			wantAvail: RuleBreached, wantErrR: RuleUnknown, wantLat: RuleUnknown,
			wantErrRsn: ReasonAvailabilityNotUp,
		},
		{
			name: "8. missing availability is unknown (not down)",
			snap: baseSnap(ts, telemetry.ServiceMetrics{
				Service:         telemetry.OrderService,
				Availability:    statusM(telemetry.StatusMissing, telemetry.UnitBool01, "", ""),
				RequestCountEst: validM(50, telemetry.UnitReqEst),
				ErrorRatio5xx:   validM(0, telemetry.UnitRatio01),
				P95Latency:      validM(0.01, telemetry.UnitSeconds),
			}, healthySvc(telemetry.PaymentService, 20, 0, 0.001)),
			wantOrd:   AssessmentUnknown,
			wantAvail: RuleUnknown, wantErrR: RuleUnknown, wantLat: RuleUnknown,
			wantErrRsn: ReasonAvailabilityNotUp,
		},
		{
			name: "9. invalid domain & unit mismatch never become valid",
			snap: baseSnap(ts, telemetry.ServiceMetrics{
				Service:         telemetry.OrderService,
				Availability:    validM(1, telemetry.UnitBool01),
				RequestCountEst: validM(50, telemetry.UnitReqEst),
				ErrorRatio5xx:   validM(1.5, telemetry.UnitRatio01),
				P95Latency:      validM(0.01, "milliseconds"),
			}, healthySvc(telemetry.PaymentService, 20, 0, 0.001)),
			wantOrd:   AssessmentUnknown,
			wantAvail: RuleNormal, wantErrR: RuleUnknown, wantLat: RuleUnknown,
			wantErrRsn: ReasonMeasurementInvalidDomain,
		},
		{
			name: "10. partial snapshot with valid breach remains abnormal",
			snap: telemetry.Snapshot{
				EvaluationTime:   ts,
				Window:           "60s",
				Status:           telemetry.SnapshotPartial,
				QueriesSucceeded: 6,
				QueriesFailed:    1,
				Services: map[string]telemetry.ServiceMetrics{
					telemetry.OrderService: {
						Service:         telemetry.OrderService,
						Availability:    validM(1, telemetry.UnitBool01),
						RequestCountEst: validM(50, telemetry.UnitReqEst),
						ErrorRatio5xx:   statusM(telemetry.StatusQueryError, telemetry.UnitRatio01, "", "boom"),
						P95Latency:      validM(1.5, telemetry.UnitSeconds),
					},
					telemetry.PaymentService: healthySvc(telemetry.PaymentService, 20, 0, 0.001),
				},
			},
			wantOrd:   AssessmentAbnormal,
			wantAvail: RuleNormal, wantErrR: RuleUnknown, wantLat: RuleBreached,
			wantErrRsn: ReasonMeasurementQueryError,
		},
		{
			name: "11. unavailable snapshot never healthy",
			snap: telemetry.Snapshot{
				EvaluationTime: ts,
				Window:         "60s",
				Status:         telemetry.SnapshotUnavailable,
				QueriesFailed:  7,
			},
			wantOrd:   AssessmentUnknown,
			wantAvail: RuleUnknown, wantErrR: RuleUnknown, wantLat: RuleUnknown,
			wantErrRsn: ReasonSnapshotUnavailable,
		},
		{
			name: "12. missing expected service",
			snap: telemetry.Snapshot{
				EvaluationTime: ts,
				Window:         "60s",
				Status:         telemetry.SnapshotComplete,
				Services: map[string]telemetry.ServiceMetrics{
					telemetry.PaymentService: healthySvc(telemetry.PaymentService, 20, 0, 0.001),
				},
			},
			wantOrd:   AssessmentUnknown,
			wantAvail: RuleUnknown, wantErrR: RuleUnknown, wantLat: RuleUnknown,
			wantErrRsn: ReasonServiceMissing,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out1 := ev.Evaluate(tc.snap)
			out2 := ev.Evaluate(tc.snap)
			if !reflect.DeepEqual(out1, out2) {
				t.Fatalf("evaluator is not deterministic across repeated calls")
			}
			// Verify stable ordering: services sorted alphabetically, rules fixed order
			if out1.Services[0].Service != telemetry.OrderService || out1.Services[1].Service != telemetry.PaymentService {
				t.Fatalf("unexpected service ordering: %v", out1.Services)
			}
			ord := svcResult(t, out1, telemetry.OrderService)
			if ord.Assessment != tc.wantOrd {
				t.Fatalf("assessment = %s, want %s (rules: %+v)", ord.Assessment, tc.wantOrd, ord.Rules)
			}
			if got := ruleByID(t, ord, RuleAvailability).Status; got != tc.wantAvail {
				t.Fatalf("availability = %s, want %s", got, tc.wantAvail)
			}
			errRule := ruleByID(t, ord, RuleHighErrorRatio5xx)
			if errRule.Status != tc.wantErrR {
				t.Fatalf("error_ratio_5xx = %s, want %s", errRule.Status, tc.wantErrR)
			}
			if tc.wantErrRsn != "" && errRule.Reason != tc.wantErrRsn {
				t.Fatalf("error_ratio_5xx reason = %s, want %s", errRule.Reason, tc.wantErrRsn)
			}
			if got := ruleByID(t, ord, RuleHighLatencyP95).Status; got != tc.wantLat {
				t.Fatalf("http_p95_latency = %s, want %s", got, tc.wantLat)
			}
		})
	}
}

// TestEvidenceDerivedFixtures verifies evaluator behavior against synthetic/evidence-derived
// fixtures reconstructed from Experiments 007–009 and Phase 6.2 live observations.
// Note: These are reconstructed test fixtures, NOT verbatim historical telemetry snapshots.
func TestEvidenceDerivedFixtures(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 12, 20, 16, 24, 25, 0, time.UTC)
	ev, _ := New(Config{})

	cases := []struct {
		name    string
		ord     telemetry.ServiceMetrics
		pay     telemetry.ServiceMetrics
		wantOrd ServiceAssessment
		wantPay ServiceAssessment
		wantErr RuleStatus
		wantLat RuleStatus
	}{
		{
			name:    "Phase 6.2 active (transcribed developer observation)",
			ord:     healthySvc(telemetry.OrderService, 95.30591006189408, 0, 0.002825000000000005),
			pay:     healthySvc(telemetry.PaymentService, 101.876871394143, 0, 0.00095),
			wantOrd: AssessmentHealthy, wantPay: AssessmentHealthy,
			wantErr: RuleNormal, wantLat: RuleNormal,
		},
		{
			name: "Phase 6.2 idle (transcribed developer observation)",
			ord: telemetry.ServiceMetrics{
				Service: telemetry.OrderService, Availability: validM(1, telemetry.UnitBool01),
				RequestCountEst: validM(0, telemetry.UnitReqEst),
				ErrorRatio5xx:   statusM(telemetry.StatusMissing, telemetry.UnitRatio01, "", ""),
				P95Latency:      statusM(telemetry.StatusNonFinite, telemetry.UnitSeconds, "NaN", "non-finite"),
			},
			pay: telemetry.ServiceMetrics{
				Service: telemetry.PaymentService, Availability: validM(1, telemetry.UnitBool01),
				RequestCountEst: validM(0, telemetry.UnitReqEst),
				ErrorRatio5xx:   statusM(telemetry.StatusMissing, telemetry.UnitRatio01, "", ""),
				P95Latency:      statusM(telemetry.StatusNonFinite, telemetry.UnitSeconds, "NaN", "non-finite"),
			},
			wantOrd: AssessmentUnknown, wantPay: AssessmentUnknown,
			wantErr: RuleUnknown, wantLat: RuleUnknown,
		},
		{
			name:    "Exp 007 derived: high latency (1.475s) with zero technical errors",
			ord:     healthySvc(telemetry.OrderService, 39.3, 0, 1.475),
			pay:     healthySvc(telemetry.PaymentService, 39.3, 0, 0.000961),
			wantOrd: AssessmentAbnormal, wantPay: AssessmentHealthy,
			wantErr: RuleNormal, wantLat: RuleBreached,
		},
		{
			name:    "Exp 008 derived: high latency (2.095s) and high errors (1.0)",
			ord:     healthySvc(telemetry.OrderService, 23.8, 1.0, 2.095),
			pay:     healthySvc(telemetry.PaymentService, 23.8, 0, 0.00095),
			wantOrd: AssessmentAbnormal, wantPay: AssessmentHealthy,
			wantErr: RuleBreached, wantLat: RuleBreached,
		},
		{
			name:    "Exp 009 derived: low latency (0.00415s) and high errors (0.9892)",
			ord:     healthySvc(telemetry.OrderService, 100.6, 0.9892, 0.00415),
			pay:     healthySvc(telemetry.PaymentService, 1.08, 0, 0.00095),
			wantOrd: AssessmentAbnormal, wantPay: AssessmentUnknown, // Payment below min traffic during disconnect
			wantErr: RuleBreached, wantLat: RuleNormal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := ev.Evaluate(baseSnap(ts, tc.ord, tc.pay))
			ord := svcResult(t, out, telemetry.OrderService)
			pay := svcResult(t, out, telemetry.PaymentService)
			if ord.Assessment != tc.wantOrd {
				t.Fatalf("order assessment = %s, want %s", ord.Assessment, tc.wantOrd)
			}
			if pay.Assessment != tc.wantPay {
				t.Fatalf("payment assessment = %s, want %s", pay.Assessment, tc.wantPay)
			}
			if got := ruleByID(t, ord, RuleHighErrorRatio5xx).Status; got != tc.wantErr {
				t.Fatalf("order error rule = %s, want %s", got, tc.wantErr)
			}
			if got := ruleByID(t, ord, RuleHighLatencyP95).Status; got != tc.wantLat {
				t.Fatalf("order latency rule = %s, want %s", got, tc.wantLat)
			}
		})
	}
}
