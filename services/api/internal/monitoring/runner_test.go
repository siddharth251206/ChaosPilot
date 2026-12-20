package monitoring

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type fakePromQuerier struct {
	fn func(ctx context.Context, expr string, evalTime time.Time) (prometheus.QueryResult, error)
}

func (f *fakePromQuerier) Query(ctx context.Context, expr string, evalTime time.Time) (prometheus.QueryResult, error) {
	return f.fn(ctx, expr, evalTime)
}

func sample(job string, val float64, raw string) prometheus.Sample {
	return prometheus.Sample{Labels: map[string]string{"job": job}, Timestamp: 1797686000, Value: val, RawValue: raw}
}

func fullPromState(evalTime time.Time, ordAvail, payAvail, ordLat, ordErr, ordCnt, ordSrcTS, paySrcTS float64) *fakePromQuerier {
	return &fakePromQuerier{
		fn: func(ctx context.Context, expr string, _ time.Time) (prometheus.QueryResult, error) {
			mk := func(s ...prometheus.Sample) prometheus.QueryResult {
				return prometheus.QueryResult{ResultType: "vector", Samples: s}
			}
			switch {
			case strings.HasPrefix(expr, "up{"):
				return mk(sample(telemetry.OrderService, ordAvail, "1"), sample(telemetry.PaymentService, payAvail, "1")), nil
			case strings.Contains(expr, "timestamp(up"):
				return mk(sample(telemetry.OrderService, ordSrcTS, "ts"), sample(telemetry.PaymentService, paySrcTS, "ts")), nil
			case strings.Contains(expr, "timestamp(http_requests_total"):
				return mk(sample(telemetry.OrderService, ordSrcTS, "ts"), sample(telemetry.PaymentService, paySrcTS, "ts")), nil
			case strings.Contains(expr, "timestamp(http_request_duration_seconds_bucket"):
				return mk(sample(telemetry.OrderService, ordSrcTS, "ts"), sample(telemetry.PaymentService, paySrcTS, "ts")), nil
			case strings.Contains(expr, "increase("):
				return mk(sample(telemetry.OrderService, ordCnt, "cnt"), sample(telemetry.PaymentService, 50, "50")), nil
			case strings.Contains(expr, `code=~"5.."`):
				return mk(sample(telemetry.OrderService, ordErr, "err"), sample(telemetry.PaymentService, 0, "0")), nil
			case strings.Contains(expr, "http_request_duration_seconds_bucket"):
				return mk(sample(telemetry.OrderService, ordLat, "lat"), sample(telemetry.PaymentService, 0.001, "0.001")), nil
			case strings.Contains(expr, "rate(http_requests_total"):
				return mk(sample(telemetry.OrderService, ordCnt/60, "rate"), sample(telemetry.PaymentService, 50.0/60, "rate")), nil
			default:
				return mk(), nil
			}
		},
	}
}

func TestRunnerFullPipelineFreshnessDuplicateAndRecovery(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 20, 17, 0, 0, 0, time.UTC)
	var curNow time.Time
	var curProm *fakePromQuerier
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	proxyQ := &fakePromQuerier{
		fn: func(ctx context.Context, expr string, evalTime time.Time) (prometheus.QueryResult, error) {
			return curProm.Query(ctx, expr, evalTime)
		},
	}
	col, err := telemetry.New(proxyQ, telemetry.Config{Now: func() time.Time { return curNow }})
	if err != nil {
		t.Fatalf("telemetry.New: %v", err)
	}
	ev, _ := detection.New(detection.Config{})
	det, _ := detection.NewStateful(detection.StatefulConfig{})
	r, err := New(col, ev, det, Config{Interval: 5 * time.Second, MaxSampleAge: 15 * time.Second, Logger: logger})
	if err != nil {
		t.Fatalf("monitoring.New: %v", err)
	}

	// 1. Fresh breach #1 (t=0, src=t-2)
	curNow = base
	curProm = fullPromState(curNow, 1, 1, 1.5, 0, 50, float64(base.Add(-2*time.Second).Unix()), float64(base.Add(-2*time.Second).Unix()))
	if evs, err := r.RunOnce(context.Background()); err != nil || len(evs) != 0 {
		t.Fatalf("breach 1: evs=%+v err=%v", evs, err)
	}

	// 2. Duplicate underlying source timestamp at newer evalTime (t=3, src still t-2) -> MUST NOT advance streak
	curNow = base.Add(3 * time.Second)
	curProm = fullPromState(curNow, 1, 1, 1.5, 0, 50, float64(base.Add(-2*time.Second).Unix()), float64(base.Add(-2*time.Second).Unix()))
	if evs, err := r.RunOnce(context.Background()); err != nil || len(evs) != 0 {
		t.Fatalf("dup source: evs=%+v err=%v", evs, err)
	}
	if st := det.StateSnapshot()[telemetry.OrderService][detection.RuleHighLatencyP95]; st.StreakCount != 1 {
		t.Fatalf("duplicate source must keep streak=1, got %d", st.StreakCount)
	}

	// 3. Stale source for payment ONLY does not block order-service breach #2 (t=5, ord src=t+4, pay src=t-30 stale)
	curNow = base.Add(5 * time.Second)
	curProm = fullPromState(curNow, 1, 1, 1.5, 0, 50, float64(base.Add(4*time.Second).Unix()), float64(base.Add(-30*time.Second).Unix()))
	if evs, err := r.RunOnce(context.Background()); err != nil || len(evs) != 0 {
		t.Fatalf("breach 2: evs=%+v err=%v", evs, err)
	}
	if st := det.StateSnapshot()[telemetry.OrderService][detection.RuleHighLatencyP95]; st.StreakCount != 2 {
		t.Fatalf("order streak should advance independently to 2, got %d", st.StreakCount)
	}
	if st := det.StateSnapshot()[telemetry.PaymentService][detection.RuleAvailability]; st.LastReason != detection.ReasonSourceStale {
		t.Fatalf("expected payment source_stale, got %+v", st)
	}

	// 4. Fresh breach #3 opens anomaly_opened!
	curNow = base.Add(10 * time.Second)
	curProm = fullPromState(curNow, 1, 1, 1.5, 0, 50, float64(base.Add(9*time.Second).Unix()), float64(base.Add(9*time.Second).Unix()))
	evs, err := r.RunOnce(context.Background())
	if err != nil || len(evs) != 1 || evs[0].Type != detection.EventAnomalyOpened || evs[0].RuleID != detection.RuleHighLatencyP95 {
		t.Fatalf("breach 3: expected anomaly_opened, got evs=%+v err=%v", evs, err)
	}

	// 5. Future-dated source timestamp and complete Prometheus outage preserve ACTIVE anomaly
	curNow = base.Add(15 * time.Second)
	curProm = fullPromState(curNow, 1, 1, 0.01, 0, 50, float64(base.Add(25*time.Second).Unix()), float64(base.Add(14*time.Second).Unix()))
	_, _ = r.RunOnce(context.Background())
	if st := det.StateSnapshot()[telemetry.OrderService][detection.RuleHighLatencyP95]; st.State != detection.StateActive || st.LastReason != detection.ReasonSourceFuture {
		t.Fatalf("future source must preserve active anomaly with reason=source_future, got %+v", st)
	}

	curNow = base.Add(20 * time.Second)
	curProm = &fakePromQuerier{fn: func(context.Context, string, time.Time) (prometheus.QueryResult, error) {
		return prometheus.QueryResult{}, errors.New("prometheus down")
	}}
	_, _ = r.RunOnce(context.Background())
	if st := det.StateSnapshot()[telemetry.OrderService][detection.RuleHighLatencyP95]; st.State != detection.StateActive {
		t.Fatalf("monitoring outage must preserve active anomaly, got %+v", st)
	}

	// 6. Three fresh recovery observations clear anomaly_cleared!
	for i, step := range []int{25, 30, 35} {
		curNow = base.Add(time.Duration(step) * time.Second)
		curProm = fullPromState(curNow, 1, 1, 0.01, 0, 50, float64(base.Add(time.Duration(step-1)*time.Second).Unix()), float64(base.Add(time.Duration(step-1)*time.Second).Unix()))
		evs, err = r.RunOnce(context.Background())
		if err != nil {
			t.Fatalf("recovery %d: %v", i, err)
		}
		if i < 2 && len(evs) != 0 {
			t.Fatalf("recovery %d should not clear early: %+v", i, evs)
		}
	}
	if len(evs) != 1 || evs[0].Type != detection.EventAnomalyCleared {
		t.Fatalf("expected anomaly_cleared on 3rd recovery, got %+v", evs)
	}
	if !strings.Contains(logBuf.String(), "anomaly_opened") || !strings.Contains(logBuf.String(), "anomaly_cleared") {
		t.Fatalf("expected structured transition logs, got:\n%s", logBuf.String())
	}
}

func TestRunnerNoOverlapAndGracefulCancellation(t *testing.T) {
	t.Parallel()

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	tickCh := make(chan time.Time, 4)
	var calls atomic.Int32
	var active atomic.Int32
	var maxAct atomic.Int32

	col := &fakeCol{fn: func(ctx context.Context) (telemetry.Snapshot, error) {
		cur := active.Add(1)
		for {
			prev := maxAct.Load()
			if cur <= prev || maxAct.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer active.Add(-1)
		n := calls.Add(1)
		if n == 1 {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return telemetry.Snapshot{}, ctx.Err()
			}
		}
		return telemetry.Snapshot{EvaluationTime: time.Now().UTC(), Status: telemetry.SnapshotUnavailable}, nil
	}}
	ev, _ := detection.New(detection.Config{})
	det, _ := detection.NewStateful(detection.StatefulConfig{})
	r, _ := New(col, ev, det, Config{
		Interval:      5 * time.Second,
		MaxSampleAge:  15 * time.Second,
		TickerFactory: func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} },
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	<-started
	// Enqueue ticks while cycle 1 is blocked; none should overlap
	tickCh <- time.Now()
	tickCh <- time.Now()
	close(release)
	cancel()

	if err := <-done; err != nil {
		t.Fatalf("Run returned unexpected err: %v", err)
	}
	if maxAct.Load() != 1 {
		t.Fatalf("expected non-overlapping cycles (maxAct=1), got %d", maxAct.Load())
	}
}

type fakeCol struct {
	fn func(ctx context.Context) (telemetry.Snapshot, error)
}

func (f *fakeCol) Collect(ctx context.Context) (telemetry.Snapshot, error) { return f.fn(ctx) }
