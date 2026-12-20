package detection

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func evalAt(ev *Evaluator, ts time.Time, ord, pay telemetry.ServiceMetrics) Evaluation {
	return ev.Evaluate(baseSnap(ts, ord, pay))
}

func TestStatefulConfigValidation(t *testing.T) {
	t.Parallel()

	invalid := []struct {
		name string
		cfg  StatefulConfig
	}{
		{"zero negative breaches", StatefulConfig{ConsecutiveBreaches: -1}},
		{"negative recoveries", StatefulConfig{ConsecutiveRecoveries: -1}},
		{"recover lat > open lat", StatefulConfig{OpenLatencyP95Seconds: 0.5, RecoverLatencyP95Seconds: 0.6}},
		{"recover err > open err", StatefulConfig{OpenErrorRatio5xx: 0.1, RecoverErrorRatio5xx: 0.2}},
		{"negative gap", StatefulConfig{MaxObservationGap: -1 * time.Second}},
		{"duplicate services", StatefulConfig{Services: []string{"a", "a"}}},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewStateful(tc.cfg); err == nil {
				t.Fatalf("expected error for %+v", tc.cfg)
			}
		})
	}
}

func TestStatefulLifecycleHysteresisAndGaps(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 20, 17, 0, 0, 0, time.UTC)
	ev, _ := New(Config{})
	sd, err := NewStateful(StatefulConfig{})
	if err != nil {
		t.Fatalf("NewStateful: %v", err)
	}

	okOrd := healthySvc(telemetry.OrderService, 50, 0, 0.01)
	okPay := healthySvc(telemetry.PaymentService, 50, 0, 0.001)
	slowOrd := healthySvc(telemetry.OrderService, 50, 0, 1.475)
	deadbandOrd := healthySvc(telemetry.OrderService, 50, 0, 0.4) // between 0.3 and 0.5
	recOrd := healthySvc(telemetry.OrderService, 50, 0, 0.3)      // == 0.3 recovers

	// 1. Transient breach (2) interrupted by normal resets streak
	for i := 0; i < 2; i++ {
		events, err := sd.Process(evalAt(ev, base.Add(time.Duration(i*5)*time.Second), slowOrd, okPay))
		if err != nil || len(events) != 0 {
			t.Fatalf("step %d: expected no event, got %+v err=%v", i, events, err)
		}
	}
	if events, err := sd.Process(evalAt(ev, base.Add(10*time.Second), okOrd, okPay)); err != nil || len(events) != 0 {
		t.Fatalf("interrupt step: expected no event, got %+v err=%v", events, err)
	}
	if st := sd.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95]; st.State != StateInactive || st.StreakCount != 0 {
		t.Fatalf("expected streak reset to inactive, got %+v", st)
	}

	// 2. Exactly 3 consecutive breaches open ONE anomaly; 4th breach does NOT duplicate
	for i, step := range []int{15, 20, 25, 30} {
		events, err := sd.Process(evalAt(ev, base.Add(time.Duration(step)*time.Second), slowOrd, okPay))
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if i == 2 {
			if len(events) != 1 || events[0].Type != EventAnomalyOpened || events[0].RuleID != RuleHighLatencyP95 || events[0].ConsecutiveCount != 3 {
				t.Fatalf("expected 1 anomaly_opened on 3rd breach, got %+v", events)
			}
			if !events[0].FirstObservedAt.Equal(base.Add(15 * time.Second)) {
				t.Fatalf("unexpected FirstObservedAt: %v", events[0].FirstObservedAt)
			}
		} else if len(events) != 0 {
			t.Fatalf("step %d: expected no duplicate event, got %+v", step, events)
		}
	}

	// 3. Deadband (0.4s) and unknown/insufficient traffic keep anomaly active and reset recovery streak
	events, _ := sd.Process(evalAt(ev, base.Add(35*time.Second), recOrd, okPay))
	if len(events) != 0 || sd.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95].State != StatePendingRecovery {
		t.Fatalf("expected pending_recovery at step 35s")
	}
	events, _ = sd.Process(evalAt(ev, base.Add(40*time.Second), deadbandOrd, okPay))
	if len(events) != 0 || sd.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95].State != StateActive {
		t.Fatalf("deadband must keep active and reset recovery streak")
	}
	lowTrafficOrd := healthySvc(telemetry.OrderService, 2, 0, 0.01)
	events, _ = sd.Process(evalAt(ev, base.Add(45*time.Second), lowTrafficOrd, okPay))
	if len(events) != 0 || sd.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95].State != StateActive {
		t.Fatalf("insufficient traffic must never clear active anomaly")
	}

	// 4. Duplicate and out-of-order timestamps rejected without advancing state
	if _, err := sd.Process(evalAt(ev, base.Add(45*time.Second), recOrd, okPay)); !errors.Is(err, ErrDuplicateEvaluation) {
		t.Fatalf("expected ErrDuplicateEvaluation, got %v", err)
	}
	if _, err := sd.Process(evalAt(ev, base.Add(40*time.Second), recOrd, okPay)); !errors.Is(err, ErrOutOfOrderEvaluation) {
		t.Fatalf("expected ErrOutOfOrderEvaluation, got %v", err)
	}

	// 5. Long observation gap (>15s) resets pending recovery streak, preserves active anomaly
	events, _ = sd.Process(evalAt(ev, base.Add(50*time.Second), recOrd, okPay))
	events, _ = sd.Process(evalAt(ev, base.Add(55*time.Second), recOrd, okPay))
	if len(events) != 0 || sd.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95].StreakCount != 2 {
		t.Fatalf("expected recovery streak=2 before gap")
	}
	// Gap of 20s (55s -> 75s) resets prior streak=2, then 75s starts a fresh streak=1
	events, _ = sd.Process(evalAt(ev, base.Add(75*time.Second), recOrd, okPay))
	if len(events) != 0 || sd.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95].StreakCount != 1 {
		t.Fatalf("expected streak reset to 1 after 20s gap, got %+v", sd.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95])
	}
	events, _ = sd.Process(evalAt(ev, base.Add(80*time.Second), recOrd, okPay))
	if len(events) != 0 {
		t.Fatalf("expected no clear yet on streak=2")
	}
	events, _ = sd.Process(evalAt(ev, base.Add(85*time.Second), recOrd, okPay))
	if len(events) != 1 || events[0].Type != EventAnomalyCleared || events[0].ConsecutiveCount != 3 {
		t.Fatalf("expected anomaly_cleared on 3rd recovery after gap, got %+v", events)
	}

	// 6. Second fault opens a new anomaly after verified clearance
	for _, step := range []int{90, 95, 100} {
		events, _ = sd.Process(evalAt(ev, base.Add(time.Duration(step)*time.Second), slowOrd, okPay))
	}
	if len(events) != 1 || events[0].Type != EventAnomalyOpened {
		t.Fatalf("expected second fault to open new anomaly, got %+v", events)
	}
}

func TestStatefulAvailabilityIndependentAndSimultaneousOrder(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 20, 17, 10, 0, 0, time.UTC)
	ev, _ := New(Config{})
	sd, _ := NewStateful(StatefulConfig{})

	downNoTraffic := telemetry.ServiceMetrics{
		Service:         telemetry.PaymentService,
		Availability:    validM(0, telemetry.UnitBool01),
		RequestCountEst: validM(0, telemetry.UnitReqEst),
		ErrorRatio5xx:   statusM(telemetry.StatusMissing, telemetry.UnitRatio01, "", ""),
		P95Latency:      statusM(telemetry.StatusMissing, telemetry.UnitSeconds, "", ""),
	}
	timeoutOrd := healthySvc(telemetry.OrderService, 24, 1.0, 2.095) // both error and latency breached

	var events []TransitionEvent
	for i := 0; i < 3; i++ {
		events, _ = sd.Process(evalAt(ev, base.Add(time.Duration(i*5)*time.Second), timeoutOrd, downNoTraffic))
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 simultaneous events (order err, order lat, payment avail), got %+v", events)
	}
	// Deterministic order: order-service rules before payment-service rules; error before latency
	if events[0].Service != telemetry.OrderService || events[0].RuleID != RuleHighErrorRatio5xx ||
		events[1].Service != telemetry.OrderService || events[1].RuleID != RuleHighLatencyP95 ||
		events[2].Service != telemetry.PaymentService || events[2].RuleID != RuleAvailability {
		t.Fatalf("unexpected event order: %+v", events)
	}

	// Payment availability recovers independently even with zero traffic
	upNoTraffic := telemetry.ServiceMetrics{
		Service:         telemetry.PaymentService,
		Availability:    validM(1, telemetry.UnitBool01),
		RequestCountEst: validM(0, telemetry.UnitReqEst),
		ErrorRatio5xx:   statusM(telemetry.StatusMissing, telemetry.UnitRatio01, "", ""),
		P95Latency:      statusM(telemetry.StatusMissing, telemetry.UnitSeconds, "", ""),
	}
	for i := 3; i < 6; i++ {
		events, _ = sd.Process(evalAt(ev, base.Add(time.Duration(i*5)*time.Second), timeoutOrd, upNoTraffic))
	}
	if len(events) != 1 || events[0].Type != EventAnomalyCleared || events[0].Service != telemetry.PaymentService || events[0].RuleID != RuleAvailability {
		t.Fatalf("expected independent payment availability clearance, got %+v", events)
	}
}

func TestStatefulValidationConcurrencyAndExpReplays(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 20, 17, 20, 0, 0, time.UTC)
	sd, _ := NewStateful(StatefulConfig{})

	if _, err := sd.Process(Evaluation{}); !errors.Is(err, ErrInvalidEvaluation) {
		t.Fatalf("expected ErrInvalidEvaluation for zero timestamp")
	}
	if _, err := sd.Process(Evaluation{
		EvaluationTime: base,
		Services:       []ServiceResult{{Service: "unknown-svc"}},
	}); !errors.Is(err, ErrInvalidEvaluation) {
		t.Fatalf("expected ErrInvalidEvaluation for unexpected service")
	}
	if _, err := sd.Process(Evaluation{
		EvaluationTime: base,
		Services: []ServiceResult{{
			Service: telemetry.OrderService,
			Rules:   []RuleResult{{RuleID: "bogus", Service: telemetry.OrderService}},
		}},
	}); !errors.Is(err, ErrInvalidEvaluation) {
		t.Fatalf("expected ErrInvalidEvaluation for unknown rule_id")
	}

	// Synthetic replay derived from Exp 007 (latency only), Exp 008 (err + lat), Exp 009 (err only)
	ev, _ := New(Config{})
	okPay := healthySvc(telemetry.PaymentService, 30, 0, 0.001)
	replay := []struct {
		name string
		ord  telemetry.ServiceMetrics
		want []RuleID
	}{
		{"Exp 007 replay", healthySvc(telemetry.OrderService, 39, 0, 1.475), []RuleID{RuleHighLatencyP95}},
		{"Exp 008 replay", healthySvc(telemetry.OrderService, 24, 1.0, 2.095), []RuleID{RuleHighErrorRatio5xx, RuleHighLatencyP95}},
		{"Exp 009 replay", healthySvc(telemetry.OrderService, 100, 0.9892, 0.00415), []RuleID{RuleHighErrorRatio5xx}},
	}
	for _, tc := range replay {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			det, _ := NewStateful(StatefulConfig{})
			var last []TransitionEvent
			for i := 0; i < 3; i++ {
				last, _ = det.Process(evalAt(ev, base.Add(time.Duration(i*5)*time.Second), tc.ord, okPay))
			}
			if len(last) != len(tc.want) {
				t.Fatalf("got %d events, want %d: %+v", len(last), len(tc.want), last)
			}
			for i, rid := range tc.want {
				if last[i].RuleID != rid || last[i].Type != EventAnomalyOpened {
					t.Fatalf("event[%d] = %+v, want opened %s", i, last[i], rid)
				}
			}
		})
	}

	// Concurrency safety smoke test under -race
	var wg sync.WaitGroup
	concDet, _ := NewStateful(StatefulConfig{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, _ = concDet.Process(evalAt(ev, base.Add(time.Duration(n)*time.Second), healthySvc(telemetry.OrderService, 20, 0, 0.01), okPay))
			_ = concDet.StateSnapshot()
		}(i)
	}
	wg.Wait()
}
