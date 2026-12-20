package detection

import (
	"errors"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func TestRestoreActiveEpisodesValidationAndRecoveryHysteresis(t *testing.T) {
	det, err := NewStateful(StatefulConfig{
		Services:              []string{telemetry.OrderService, telemetry.PaymentService},
		ConsecutiveBreaches:   3,
		ConsecutiveRecoveries: 3,
	})
	if err != nil {
		t.Fatalf("NewStateful: %v", err)
	}

	t0 := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

	// Invalid restore entries must fail atomically without mutating state.
	badCases := []struct {
		name string
		eps  []ActiveEpisodeRestore
	}{
		{"unknown service", []ActiveEpisodeRestore{{Service: "unknown", RuleID: RuleHighLatencyP95, OpenedAt: t0}}},
		{"unknown rule", []ActiveEpisodeRestore{{Service: telemetry.OrderService, RuleID: "bad", OpenedAt: t0}}},
		{"zero timestamp", []ActiveEpisodeRestore{{Service: telemetry.OrderService, RuleID: RuleHighLatencyP95}}},
		{"duplicate pair", []ActiveEpisodeRestore{
			{Service: telemetry.OrderService, RuleID: RuleHighLatencyP95, OpenedAt: t0},
			{Service: telemetry.OrderService, RuleID: RuleHighLatencyP95, OpenedAt: t0.Add(time.Second)},
		}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := det.RestoreActiveEpisodes(tc.eps); !errors.Is(err, ErrInvalidEvaluation) {
				t.Fatalf("got %v, want ErrInvalidEvaluation", err)
			}
			snap := det.StateSnapshot()
			if snap[telemetry.OrderService][RuleHighLatencyP95].State != StateInactive {
				t.Fatalf("invalid restore mutated detector state")
			}
		})
	}

	// Valid restore sets StateActive with zero streak and original OpenedAt.
	if err := det.RestoreActiveEpisodes([]ActiveEpisodeRestore{
		{Service: telemetry.OrderService, RuleID: RuleHighLatencyP95, OpenedAt: t0},
	}); err != nil {
		t.Fatalf("RestoreActiveEpisodes: %v", err)
	}
	st := det.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95]
	if st.State != StateActive || !st.OpenedAt.Equal(t0) || st.StreakCount != 0 {
		t.Fatalf("unexpected restored state: %+v", st)
	}

	// Unknown/insufficient-traffic observations MUST keep restored anomaly active.
	unkEval := Evaluation{
		EvaluationTime: t0.Add(5 * time.Second),
		Window:         "60s",
		SnapshotStatus: telemetry.SnapshotComplete,
		Services: []ServiceResult{{
			Service:    telemetry.OrderService,
			Assessment: AssessmentUnknown,
			Rules: []RuleResult{{
				RuleID: RuleHighLatencyP95, Service: telemetry.OrderService,
				EvaluationTime: t0.Add(5 * time.Second), Status: RuleUnknown, Reason: ReasonInsufficientTraffic,
			}},
		}},
	}
	if evs, err := det.Process(unkEval); err != nil || len(evs) != 0 {
		t.Fatalf("unknown eval after restore: evs=%v err=%v", evs, err)
	}
	if det.StateSnapshot()[telemetry.OrderService][RuleHighLatencyP95].State != StateActive {
		t.Fatalf("restored active anomaly cleared under unknown/insufficient traffic")
	}

	// Requires exactly 3 consecutive fresh qualifying recovery observations to clear.
	lowLat := 0.05
	for i := 1; i <= 3; i++ {
		ts := t0.Add(time.Duration(5+i*5) * time.Second)
		recEval := Evaluation{
			EvaluationTime: ts,
			Window:         "60s",
			SnapshotStatus: telemetry.SnapshotComplete,
			Services: []ServiceResult{{
				Service:    telemetry.OrderService,
				Assessment: AssessmentHealthy,
				Rules: []RuleResult{{
					RuleID: RuleHighLatencyP95, Service: telemetry.OrderService,
					EvaluationTime: ts, Status: RuleNormal, Observed: &lowLat,
					Threshold: 0.5, Unit: telemetry.UnitSeconds, Reason: ReasonOK,
				}},
			}},
		}
		evs, err := det.Process(recEval)
		if err != nil {
			t.Fatalf("recovery obs %d: %v", i, err)
		}
		if i < 3 && len(evs) != 0 {
			t.Fatalf("obs %d cleared prematurely: %+v", i, evs)
		}
		if i == 3 {
			if len(evs) != 1 || evs[0].Type != EventAnomalyCleared || evs[0].ConsecutiveCount != 3 {
				t.Fatalf("obs 3 expected anomaly_cleared(3), got %+v", evs)
			}
		}
	}
}
