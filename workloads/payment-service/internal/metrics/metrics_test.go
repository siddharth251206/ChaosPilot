package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
)

func gatherMap(t *testing.T, m *Metrics) map[string]*dto.MetricFamily {
	t.Helper()

	families, err := m.registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	out := make(map[string]*dto.MetricFamily, len(families))
	for _, fam := range families {
		out[fam.GetName()] = fam
	}
	return out
}

func TestHistogramBucketsAndIsolation(t *testing.T) {
	t.Parallel()

	m1 := New()
	m2 := New()

	h1 := m1.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/payments", nil)
	rec := httptest.NewRecorder()
	h1.ServeHTTP(rec, req)

	if got := testutil.ToFloat64(m1.requestsTotal.WithLabelValues("post", "/payments", "200")); got != 1 {
		t.Fatalf("m1 requestsTotal = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m2.requestsTotal.WithLabelValues("post", "/payments", "200")); got != 0 {
		t.Fatalf("m2 requestsTotal = %v, want 0 (registries must be isolated)", got)
	}

	families := gatherMap(t, m1)
	durFam, ok := families["http_request_duration_seconds"]
	if !ok || len(durFam.GetMetric()) != 1 {
		t.Fatalf("expected 1 duration metric in m1, got %+v", families["http_request_duration_seconds"])
	}

	hist := durFam.GetMetric()[0].GetHistogram()
	if hist.GetSampleCount() != 1 {
		t.Fatalf("duration sample count = %d, want 1", hist.GetSampleCount())
	}

	var gotBuckets []float64
	for _, b := range hist.GetBucket() {
		gotBuckets = append(gotBuckets, b.GetUpperBound())
	}
	wantBuckets := []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10}
	if !reflect.DeepEqual(gotBuckets, wantBuckets) {
		t.Fatalf("histogram buckets = %v, want %v", gotBuckets, wantBuckets)
	}
}

func TestInFlightGaugeTracking(t *testing.T) {
	t.Parallel()

	m := New()
	started := make(chan struct{})
	release := make(chan struct{})

	h := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	if got := testutil.ToFloat64(m.requestsInFlight); got != 0 {
		t.Fatalf("initial in-flight = %v, want 0", got)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodPost, "/payments", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}()

	<-started
	if got := testutil.ToFloat64(m.requestsInFlight); got != 1 {
		close(release)
		t.Fatalf("active in-flight = %v, want 1", got)
	}

	close(release)
	<-done

	if got := testutil.ToFloat64(m.requestsInFlight); got != 0 {
		t.Fatalf("post-completion in-flight = %v, want 0", got)
	}
}

func TestPanicAndCancellationInstrumentation(t *testing.T) {
	t.Parallel()

	t.Run("panic before response commitment records synthetic 500 and panics_total committed=false", func(t *testing.T) {
		t.Parallel()

		m := New()
		h := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			panic("boom-before-commit")
		}))

		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil))
		}()

		if recovered != "boom-before-commit" {
			t.Fatalf("expected panic to propagate intact, got %v", recovered)
		}
		if got := testutil.ToFloat64(m.requestsInFlight); got != 0 {
			t.Fatalf("in-flight after panic = %v, want 0", got)
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "500")); got != 1 {
			t.Fatalf("http_requests_total{code=500} = %v, want 1", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/payments", "500", "false")); got != 1 {
			t.Fatalf("http_request_panics_total{code=500,committed=false} = %v, want 1", got)
		}
		if count := gatherMap(t, m)["http_request_duration_seconds"].GetMetric()[0].GetHistogram().GetSampleCount(); count != 1 {
			t.Fatalf("duration sample count = %d, want 1", count)
		}
	})

	t.Run("panic after response commitment preserves 200 and records panics_total code=200 committed=true", func(t *testing.T) {
		t.Parallel()

		m := New()
		h := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			panic("boom-after-commit")
		}))

		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil))
		}()

		if recovered != "boom-after-commit" {
			t.Fatalf("expected panic to propagate intact, got %v", recovered)
		}
		if got := testutil.ToFloat64(m.requestsInFlight); got != 0 {
			t.Fatalf("in-flight after panic = %v, want 0", got)
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "200")); got != 1 {
			t.Fatalf("http_requests_total{code=200} = %v, want 1", got)
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "500")); got != 0 {
			t.Fatalf("http_requests_total{code=500} = %v, want 0", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/payments", "200", "true")); got != 1 {
			t.Fatalf("http_request_panics_total{code=200,committed=true} = %v, want 1", got)
		}
		if count := gatherMap(t, m)["http_request_duration_seconds"].GetMetric()[0].GetHistogram().GetSampleCount(); count != 1 {
			t.Fatalf("duration sample count = %d, want 1", count)
		}
	})

	t.Run("panic after HTTP 500 and normal HTTP 500 aggregate without double-counting", func(t *testing.T) {
		t.Parallel()

		m := New()
		hPanic500 := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			panic("boom-after-500")
		}))
		hNormal500 := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))

		func() {
			defer func() { _ = recover() }()
			hPanic500.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil))
		}()
		hNormal500.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil))

		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "500")); got != 2 {
			t.Fatalf("http_requests_total{code=500} = %v, want 2", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/payments", "500", "true")); got != 1 {
			t.Fatalf("http_request_panics_total{code=500,committed=true} = %v, want 1", got)
		}
		// Technical failure formula: 5xx requests (2) + non-5xx panics (0) = 2 (no double-count).
	})

	t.Run("responseTracker handles 1xx, implicit 200, and Flush commitment", func(t *testing.T) {
		t.Parallel()

		m := New()

		// 1xx followed by panic before final status records uncommitted 500.
		h1xxPanic := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			panic("panic-after-1xx")
		}))
		func() {
			defer func() { _ = recover() }()
			h1xxPanic.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil))
		}()
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "500")); got != 1 {
			t.Fatalf("expected 500 after 1xx+panic, got %v", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/payments", "500", "false")); got != 1 {
			t.Fatalf("expected committed=false after 1xx+panic, got %v", got)
		}

		// Flush without WriteHeader commits implicit 200; subsequent panic preserves 200 and committed=true.
		hFlushPanic := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("ResponseController.Flush failed: %v", err)
			}
			panic("panic-after-flush")
		}))
		recFlush := httptest.NewRecorder()
		func() {
			defer func() { _ = recover() }()
			hFlushPanic.ServeHTTP(recFlush, httptest.NewRequest(http.MethodPost, "/payments", nil))
		}()
		if !recFlush.Flushed {
			t.Fatal("expected ResponseRecorder.Flushed")
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "200")); got != 1 {
			t.Fatalf("expected implicit 200 preserved after Flush+panic, got %v", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/payments", "200", "true")); got != 1 {
			t.Fatalf("expected committed=true after Flush+panic, got %v", got)
		}

		// Write without WriteHeader commits implicit 200.
		hImplicit200 := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}))
		hImplicit200.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil))
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "200")); got != 2 {
			t.Fatalf("expected implicit 200 count=2, got %v", got)
		}
	})

	t.Run("cancellation before vs after response commitment and Unwrap support", func(t *testing.T) {
		t.Parallel()

		m := New()
		uncommittedHandler := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Return without committing headers after context cancellation.
		}))

		ctx1, cancel1 := context.WithCancel(context.Background())
		cancel1()
		uncommittedHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil).WithContext(ctx1))

		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "499")); got != 1 {
			t.Fatalf("http_requests_total{code=499} = %v, want 1", got)
		}

		// Cancellation after headers are written preserves committed status.
		ctx2, cancel2 := context.WithCancel(context.Background())
		committedHandler := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusPaymentRequired)
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("ResponseController.Flush failed through metrics wrapper: %v", err)
			}
			cancel2()
		}))

		rec2 := httptest.NewRecorder()
		committedHandler.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/payments", nil).WithContext(ctx2))
		if !rec2.Flushed {
			t.Fatal("expected ResponseRecorder.Flushed via Unwrap()")
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "402")); got != 1 {
			t.Fatalf("http_requests_total{code=402} = %v, want 1", got)
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "499")); got != 1 {
			t.Fatalf("committed response must not increment 499, got %v", got)
		}
	})
}

func TestConcurrentInstrumentation(t *testing.T) {
	t.Parallel()

	m := New()
	h := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
	}))

	const workers = 20
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/payments", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
		}()
	}

	close(start)
	wg.Wait()

	if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "402")); got != workers {
		t.Fatalf("concurrent 402 count = %v, want %d", got, workers)
	}
	if got := testutil.ToFloat64(m.requestsInFlight); got != 0 {
		t.Fatalf("post-concurrency in-flight = %v, want 0", got)
	}
}

func TestHistogramBucketsAndCumulativeCounts(t *testing.T) {
	t.Parallel()

	m := New()
	wantBounds := []float64{
		0.001, 0.0025, 0.005, 0.01, 0.025, 0.05,
		0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10,
	}

	// Record synthetic sub-millisecond and 2.001s observations.
	m.requestDuration.WithLabelValues("post", "/payments").Observe(0.0002)
	m.requestDuration.WithLabelValues("post", "/payments").Observe(2.001)

	mfs, err := m.registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}

	found := false
	for _, mf := range mfs {
		if mf.GetName() != "http_request_duration_seconds" {
			continue
		}
		found = true
		hist := mf.GetMetric()[0].GetHistogram()
		buckets := hist.GetBucket()
		if len(buckets) != len(wantBounds) {
			t.Fatalf("bucket count = %d, want %d", len(buckets), len(wantBounds))
		}
		for i, b := range buckets {
			if b.GetUpperBound() != wantBounds[i] {
				t.Fatalf("bucket[%d] upper bound = %v, want %v", i, b.GetUpperBound(), wantBounds[i])
			}
			var wantCum uint64 = 1
			if wantBounds[i] >= 2.1 {
				wantCum = 2
			}
			if b.GetCumulativeCount() != wantCum {
				t.Fatalf("bucket(le=%v) cumulative = %d, want %d", wantBounds[i], b.GetCumulativeCount(), wantCum)
			}
		}
	}
	if !found {
		t.Fatal("http_request_duration_seconds not found")
	}
}
