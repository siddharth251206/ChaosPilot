package telemetry

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
)

type fakeQuerier struct {
	mu     sync.Mutex
	fn     func(ctx context.Context, expr string, evalTime time.Time) (prometheus.QueryResult, error)
	evals  []time.Time
	exprs  []string
	active atomic.Int32
	maxAct atomic.Int32
}

func (f *fakeQuerier) Query(ctx context.Context, expr string, evalTime time.Time) (prometheus.QueryResult, error) {
	cur := f.active.Add(1)
	for {
		prev := f.maxAct.Load()
		if cur <= prev || f.maxAct.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer f.active.Add(-1)

	f.mu.Lock()
	f.evals = append(f.evals, evalTime)
	f.exprs = append(f.exprs, expr)
	fn := f.fn
	f.mu.Unlock()
	return fn(ctx, expr, evalTime)
}

func sample(labels map[string]string, val float64, raw string) prometheus.Sample {
	return prometheus.Sample{Labels: labels, Timestamp: 1797686146.5, Value: val, RawValue: raw}
}

func vec(samples ...prometheus.Sample) prometheus.QueryResult {
	return prometheus.QueryResult{ResultType: "vector", Samples: samples}
}

func TestCollectHealthySharedTimestampAndBoundedConcurrency(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 19, 13, 25, 0, 0, time.UTC)
	fq := &fakeQuerier{
		fn: func(ctx context.Context, expr string, evalTime time.Time) (prometheus.QueryResult, error) {
			switch {
			case strings.HasPrefix(expr, "up{"):
				return vec(
					sample(map[string]string{"job": OrderService}, 1, "1"),
					sample(map[string]string{"job": PaymentService}, 1, "1"),
				), nil
			case strings.Contains(expr, "increase("):
				return vec(
					sample(map[string]string{"job": OrderService}, 115.4, "115.4"),
					sample(map[string]string{"job": PaymentService}, 115.4, "115.4"),
				), nil
			case strings.Contains(expr, `code=~"5.."`):
				res := vec(
					sample(map[string]string{"job": OrderService}, 0, "0"),
					sample(map[string]string{"job": PaymentService}, 0, "0"),
				)
				res.Warnings = []string{"w1"}
				return res, nil
			case strings.Contains(expr, "http_request_duration_seconds_bucket"):
				return vec(
					sample(map[string]string{"job": OrderService}, 0.0024, "0.0024"),
					sample(map[string]string{"job": PaymentService}, 0.00095, "0.00095"),
				), nil
			case strings.Contains(expr, "dependency_requests_total"):
				return vec(
					sample(map[string]string{"job": OrderService, "dependency": PayDependency, "operation": PayOperation, "outcome": "success"}, 1.9, "1.9"),
				), nil
			case strings.Contains(expr, "dependency_request_duration_seconds_bucket"):
				return vec(
					sample(map[string]string{"job": OrderService, "dependency": PayDependency, "operation": PayOperation}, 0.0022, "0.0022"),
				), nil
			default:
				return vec(
					sample(map[string]string{"job": OrderService}, 1.92, "1.92"),
					sample(map[string]string{"job": PaymentService}, 1.92, "1.92"),
				), nil
			}
		},
	}

	col, err := New(fq, Config{
		Window:         60 * time.Second,
		MaxConcurrency: 2,
		Now:            func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	snap, err := col.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if snap.Status != SnapshotComplete || snap.QueriesSucceeded != 10 || snap.QueriesFailed != 0 {
		t.Fatalf("unexpected snapshot status: %+v", snap)
	}
	if snap.EvaluationTime != fixedNow || snap.Window != "60s" {
		t.Fatalf("unexpected evalTime/window: %v / %s", snap.EvaluationTime, snap.Window)
	}
	for _, ts := range fq.evals {
		if !ts.Equal(fixedNow) {
			t.Fatalf("expected shared evalTime %v, got %v", fixedNow, ts)
		}
	}
	if fq.maxAct.Load() > 2 {
		t.Fatalf("max concurrency exceeded 2: got %d", fq.maxAct.Load())
	}

	ord := snap.Services[OrderService]
	if !ord.Availability.IsValid() || *ord.Availability.Value != 1 {
		t.Fatalf("unexpected order availability: %+v", ord.Availability)
	}
	if !ord.ErrorRatio5xx.IsZero() {
		t.Fatalf("expected valid zero 5xx ratio, got %+v", ord.ErrorRatio5xx)
	}
	if !ord.RequestCountEst.IsValid() || *ord.RequestCountEst.Value != 115.4 {
		t.Fatalf("expected unrounded 115.4 request estimate, got %+v", ord.RequestCountEst)
	}
	if dep := ord.Dependencies[PayDependency]; !dep.OutcomeRates["success"].IsValid() || !dep.P95Latency.IsValid() {
		t.Fatalf("unexpected dependency metrics: %+v", dep)
	}
	if len(snap.Warnings) != 1 || snap.Warnings[0] != "w1" {
		t.Fatalf("expected warning preserved, got %+v", snap.Warnings)
	}
}

func TestCollectFaultModesAndValiditySemantics(t *testing.T) {
	t.Parallel()

	t.Run("high latency zero errors and timeout dependency outcome", func(t *testing.T) {
		t.Parallel()
		fq := &fakeQuerier{fn: func(ctx context.Context, expr string, _ time.Time) (prometheus.QueryResult, error) {
			switch {
			case strings.Contains(expr, "http_request_duration_seconds_bucket"):
				return vec(sample(map[string]string{"job": OrderService}, 1.475, "1.475")), nil
			case strings.Contains(expr, `code=~"5.."`):
				return vec(sample(map[string]string{"job": OrderService}, 0, "0")), nil
			case strings.Contains(expr, "dependency_requests_total"):
				return vec(sample(map[string]string{"job": OrderService, "dependency": PayDependency, "operation": PayOperation, "outcome": "timeout"}, 0.4, "0.4")), nil
			default:
				return vec(), nil
			}
		}}
		col, _ := New(fq, Config{})
		snap, _ := col.Collect(context.Background())
		ord := snap.Services[OrderService]
		if *ord.P95Latency.Value != 1.475 || !ord.ErrorRatio5xx.IsZero() {
			t.Fatalf("unexpected high-latency zero-error snapshot: %+v", ord)
		}
		if ord.Dependencies[PayDependency].OutcomeRates["timeout"].Status != StatusValid {
			t.Fatalf("expected timeout outcome valid: %+v", ord.Dependencies[PayDependency])
		}
		if snap.Services[PaymentService].Availability.Status != StatusMissing {
			t.Fatalf("missing payment availability must stay StatusMissing")
		}
	})

	t.Run("non-finite duplicate and invalid domain values", func(t *testing.T) {
		t.Parallel()
		fq := &fakeQuerier{fn: func(ctx context.Context, expr string, _ time.Time) (prometheus.QueryResult, error) {
			switch {
			case strings.HasPrefix(expr, "up{"):
				return vec(
					sample(map[string]string{"job": OrderService}, 1, "1"),
					sample(map[string]string{"job": OrderService}, 0, "0"),
					sample(map[string]string{"job": PaymentService}, 2, "2"),
					sample(map[string]string{"job": "unrelated"}, 1, "1"),
				), nil
			case strings.Contains(expr, "http_request_duration_seconds_bucket"):
				return vec(
					sample(map[string]string{"job": OrderService}, math.NaN(), "NaN"),
					sample(map[string]string{"job": PaymentService}, math.Inf(1), "+Inf"),
				), nil
			case strings.Contains(expr, `code=~"5.."`):
				return vec(sample(map[string]string{"job": OrderService}, 1.2, "1.2")), nil
			case strings.Contains(expr, "increase("):
				return vec(sample(map[string]string{"job": OrderService}, -5, "-5")), nil
			default:
				return vec(), nil
			}
		}}
		col, _ := New(fq, Config{})
		snap, _ := col.Collect(context.Background())
		ord := snap.Services[OrderService]
		pay := snap.Services[PaymentService]
		if ord.Availability.Status != StatusAmbiguous {
			t.Fatalf("duplicate up samples must be ambiguous, got %+v", ord.Availability)
		}
		if pay.Availability.Status != StatusInvalidDomain {
			t.Fatalf("up=2 must be invalid_domain, got %+v", pay.Availability)
		}
		if ord.P95Latency.Status != StatusNonFinite || pay.P95Latency.Status != StatusNonFinite {
			t.Fatalf("expected non_finite latencies, got ord=%+v pay=%+v", ord.P95Latency, pay.P95Latency)
		}
		if ord.ErrorRatio5xx.Status != StatusInvalidDomain {
			t.Fatalf("error ratio 1.2 must be invalid_domain, got %+v", ord.ErrorRatio5xx)
		}
		if ord.RequestCountEst.Status != StatusInvalidDomain {
			t.Fatalf("negative count must be invalid_domain, got %+v", ord.RequestCountEst)
		}
	})

	t.Run("partial failure preserves healthy measurements", func(t *testing.T) {
		t.Parallel()
		fq := &fakeQuerier{fn: func(ctx context.Context, expr string, _ time.Time) (prometheus.QueryResult, error) {
			if strings.Contains(expr, "histogram_quantile") && strings.Contains(expr, "http_request_duration_seconds_bucket") {
				return prometheus.QueryResult{}, errors.New("timeout")
			}
			if strings.HasPrefix(expr, "up{") {
				return vec(sample(map[string]string{"job": OrderService}, 1, "1")), nil
			}
			return vec(), nil
		}}
		col, _ := New(fq, Config{})
		snap, _ := col.Collect(context.Background())
		if snap.Status != SnapshotPartial || snap.QueriesFailed != 1 || snap.QueriesSucceeded != 9 {
			t.Fatalf("expected partial snapshot, got %+v", snap)
		}
		if !snap.Services[OrderService].Availability.IsValid() {
			t.Fatalf("expected valid availability preserved")
		}
		if snap.Services[OrderService].P95Latency.Status != StatusQueryError {
			t.Fatalf("expected query_error on failed latency query")
		}
	})

	t.Run("complete failure marks unavailable", func(t *testing.T) {
		t.Parallel()
		fq := &fakeQuerier{fn: func(ctx context.Context, expr string, _ time.Time) (prometheus.QueryResult, error) {
			return prometheus.QueryResult{}, prometheus.ErrTransport
		}}
		col, _ := New(fq, Config{})
		snap, _ := col.Collect(context.Background())
		if snap.Status != SnapshotUnavailable || snap.QueriesSucceeded != 0 || snap.QueriesFailed != 10 {
			t.Fatalf("expected unavailable snapshot, got %+v", snap)
		}
	})

	t.Run("canceled context propagated", func(t *testing.T) {
		t.Parallel()
		fq := &fakeQuerier{fn: func(ctx context.Context, expr string, _ time.Time) (prometheus.QueryResult, error) {
			return prometheus.QueryResult{}, ctx.Err()
		}}
		col, _ := New(fq, Config{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		snap, _ := col.Collect(ctx)
		if snap.Status != SnapshotUnavailable {
			t.Fatalf("expected unavailable snapshot on canceled ctx, got %+v", snap)
		}
	})
}

func TestQueryExpressionsMatchContract(t *testing.T) {
	t.Parallel()

	col, err := New(&fakeQuerier{}, Config{Window: 60 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	qs := col.Queries()
	if !strings.Contains(qs["error_ratio_5xx"], `code=~"5.."`) {
		t.Fatalf("error ratio must filter 5xx only: %s", qs["error_ratio_5xx"])
	}
	if strings.Contains(qs["error_ratio_5xx"], `402`) {
		t.Fatalf("error ratio must not include business decline 402: %s", qs["error_ratio_5xx"])
	}
	if !strings.Contains(qs["request_count_estimated"], "increase(") {
		t.Fatalf("request count must use counter-aware increase(): %s", qs["request_count_estimated"])
	}
	if !strings.Contains(qs["http_p95_latency"], "sum by (job, le)") {
		t.Fatalf("latency must aggregate by (job, le): %s", qs["http_p95_latency"])
	}
}
