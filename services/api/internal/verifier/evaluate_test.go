package verifier

import (
	"math"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func val(v float64) telemetry.Measurement {
	return telemetry.Measurement{Status: telemetry.StatusValid, Value: &v}
}

func baseRecordAndSnapshot(t *testing.T) (Record, telemetry.Snapshot) {
	t.Helper()
	comp := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
	starts := comp.Add(60 * time.Second)
	evalAt := starts.Add(10 * time.Second)
	ts := float64(evalAt.Add(-2*time.Second).UnixNano()) / 1e9

	rec := Record{
		SchemaVersion: SchemaVersionV1, VerificationID: "rver-00000000000000000000000000000001",
		ActionID: "ract-00000000000000000000000000000001", IncidentID: "inc-ver-test-0001",
		OpeningEventID: "anom-0000", Service: telemetry.OrderService, Status: StatusPending,
		ActionCompletedAt: comp, LookbackWindowSeconds: 60, MeasurementStartsAt: starts,
		StartedAt: comp, DeadlineAt: comp.Add(5 * time.Minute),
		RequiredConsecutiveHealthy: 3, MaxLatencyP95Seconds: 0.3, MaxErrorRatio5xx: 0.05,
		MinRequestCount: 10.0, MaxSampleAgeSeconds: 15,
	}
	snap := telemetry.Snapshot{
		EvaluationTime: evalAt, Status: telemetry.SnapshotComplete,
		Services: map[string]telemetry.ServiceMetrics{
			telemetry.OrderService: {
				Service: telemetry.OrderService, Availability: val(1), RequestCountEst: val(25),
				P95Latency: val(0.005), ErrorRatio5xx: val(0),
				SourceTimestamps: telemetry.SourceTimestamps{
					Availability: val(ts), HTTPRequests: val(ts), HTTPLatency: val(ts),
				},
				Dependencies: map[string]telemetry.DependencyMetrics{
					telemetry.PayDependency: {
						Dependency: telemetry.PayDependency, Operation: telemetry.PayOperation,
						P95Latency:   val(0.004),
						OutcomeRates: map[string]telemetry.Measurement{"success": val(1.5), "declined": val(0.1)},
					},
				},
			},
		},
	}
	return rec, snap
}

func TestEvaluateObservationScenarios(t *testing.T) {
	t.Run("qualifying_healthy", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsQualifyingHealthy {
			t.Fatalf("got %s (%v), want QUALIFYING_HEALTHY", res.Classification, res.ReasonCodes)
		}
	})

	t.Run("pre_window_rolling_lookback_ignored", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		snap.EvaluationTime = rec.MeasurementStartsAt.Add(-time.Second)
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsPreWindowIgnored {
			t.Fatalf("got %s, want PRE_WINDOW_IGNORED", res.Classification)
		}
	})

	t.Run("conflicting_active_anomaly_blocks", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		res := EvaluateObservation(rec, snap, true, true)
		if res.Classification != ObsConflictingAnomaly {
			t.Fatalf("got %s, want CONFLICTING_ANOMALY", res.Classification)
		}
	})

	t.Run("duplicate_scrape_timestamp_rejected", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		ts := *snap.Services[telemetry.OrderService].SourceTimestamps.Availability.Value
		rec.LastSampleTimestamp = &ts
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsDuplicateSample {
			t.Fatalf("got %s, want DUPLICATE_SAMPLE", res.Classification)
		}
	})

	t.Run("stale_scrape_timestamp_rejected", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		old := float64(snap.EvaluationTime.Add(-30*time.Second).UnixNano()) / 1e9
		svc := snap.Services[telemetry.OrderService]
		svc.SourceTimestamps.HTTPLatency = val(old)
		snap.Services[telemetry.OrderService] = svc
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsMissingOrStale {
			t.Fatalf("got %s, want MISSING_OR_STALE", res.Classification)
		}
	})

	t.Run("missing_traffic_rejected", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		svc := snap.Services[telemetry.OrderService]
		svc.RequestCountEst = val(3)
		snap.Services[telemetry.OrderService] = svc
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsInsufficientTraffic {
			t.Fatalf("got %s, want INSUFFICIENT_TRAFFIC", res.Classification)
		}
	})

	t.Run("non_finite_latency_rejected", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		svc := snap.Services[telemetry.OrderService]
		svc.P95Latency = val(math.NaN())
		snap.Services[telemetry.OrderService] = svc
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsMissingOrStale {
			t.Fatalf("got %s, want MISSING_OR_STALE", res.Classification)
		}
	})

	t.Run("breached_latency_and_dependency", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		svc := snap.Services[telemetry.OrderService]
		svc.P95Latency = val(0.8)
		dep := svc.Dependencies[telemetry.PayDependency]
		dep.P95Latency = val(0.75)
		svc.Dependencies[telemetry.PayDependency] = dep
		snap.Services[telemetry.OrderService] = svc
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsBreached {
			t.Fatalf("got %s, want BREACHED", res.Classification)
		}
	})

	t.Run("empty_dependency_outcomes_insufficient_traffic", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		svc := snap.Services[telemetry.OrderService]
		dep := svc.Dependencies[telemetry.PayDependency]
		dep.OutcomeRates = map[string]telemetry.Measurement{}
		svc.Dependencies[telemetry.PayDependency] = dep
		snap.Services[telemetry.OrderService] = svc
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsInsufficientTraffic {
			t.Fatalf("got %s, want INSUFFICIENT_TRAFFIC", res.Classification)
		}
	})

	t.Run("source_scrape_before_action_completion_ignored", func(t *testing.T) {
		rec, snap := baseRecordAndSnapshot(t)
		rec.MeasurementStartsAt = rec.ActionCompletedAt.Add(1 * time.Second)
		snap.EvaluationTime = rec.ActionCompletedAt.Add(5 * time.Second)
		rec.MaxSampleAgeSeconds = 15
		preActionTS := float64(rec.ActionCompletedAt.Add(-2*time.Second).UnixNano()) / 1e9
		svc := snap.Services[telemetry.OrderService]
		svc.SourceTimestamps = telemetry.SourceTimestamps{
			Availability: val(preActionTS), HTTPRequests: val(preActionTS), HTTPLatency: val(preActionTS),
		}
		snap.Services[telemetry.OrderService] = svc
		res := EvaluateObservation(rec, snap, false, true)
		if res.Classification != ObsPreWindowIgnored {
			t.Fatalf("got %s, want PRE_WINDOW_IGNORED", res.Classification)
		}
	})
}
