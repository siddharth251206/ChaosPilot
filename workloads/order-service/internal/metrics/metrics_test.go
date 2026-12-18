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

func assertBuckets(t *testing.T, hist *dto.Histogram) {
	t.Helper()

	var got []float64
	for _, b := range hist.GetBucket() {
		got = append(got, b.GetUpperBound())
	}
	if !reflect.DeepEqual(got, requestDurationBuckets) {
		t.Fatalf("buckets = %v, want %v", got, requestDurationBuckets)
	}
}

func TestInboundAndOutboundBucketsAndIsolation(t *testing.T) {
	t.Parallel()

	m1 := New()
	m2 := New()

	h := m1.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/orders", nil))

	finish := m1.TrackDependency("payment-service", "create_payment")
	finish("success")

	if got := testutil.ToFloat64(m1.requestsTotal.WithLabelValues("post", "/orders", "201")); got != 1 {
		t.Fatalf("m1 http_requests_total = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m2.requestsTotal.WithLabelValues("post", "/orders", "201")); got != 0 {
		t.Fatalf("m2 http_requests_total = %v, want 0", got)
	}
	if got := testutil.ToFloat64(m1.dependencyRequestsTotal.WithLabelValues("payment-service", "create_payment", "success")); got != 1 {
		t.Fatalf("m1 dependency_requests_total = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m2.dependencyRequestsTotal.WithLabelValues("payment-service", "create_payment", "success")); got != 0 {
		t.Fatalf("m2 dependency_requests_total = %v, want 0", got)
	}

	families := gatherMap(t, m1)
	assertBuckets(t, families["http_request_duration_seconds"].GetMetric()[0].GetHistogram())
	assertBuckets(t, families["dependency_request_duration_seconds"].GetMetric()[0].GetHistogram())
}

func TestTrackDependencyOnceAndPanicSafety(t *testing.T) {
	t.Parallel()

	m := New()

	finish := m.TrackDependency("payment-service", "create_payment")
	if got := testutil.ToFloat64(m.dependencyInFlight.WithLabelValues("payment-service", "create_payment")); got != 1 {
		t.Fatalf("active dependency in-flight = %v, want 1", got)
	}

	finish("timeout")
	finish("transport_error") // second call must be a no-op

	if got := testutil.ToFloat64(m.dependencyInFlight.WithLabelValues("payment-service", "create_payment")); got != 0 {
		t.Fatalf("post-finish in-flight = %v, want 0", got)
	}
	if got := testutil.ToFloat64(m.dependencyRequestsTotal.WithLabelValues("payment-service", "create_payment", "timeout")); got != 1 {
		t.Fatalf("timeout count = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.dependencyRequestsTotal.WithLabelValues("payment-service", "create_payment", "transport_error")); got != 0 {
		t.Fatalf("duplicate outcome should not be recorded, got %v", got)
	}

	// Empty outcome (panic unwind) decrements in-flight without recording counter/histogram.
	panicFinish := m.TrackDependency("payment-service", "create_payment")
	panicFinish("")
	if got := testutil.ToFloat64(m.dependencyInFlight.WithLabelValues("payment-service", "create_payment")); got != 0 {
		t.Fatalf("post-panic in-flight = %v, want 0", got)
	}
	families := gatherMap(t, m)
	if count := families["dependency_request_duration_seconds"].GetMetric()[0].GetHistogram().GetSampleCount(); count != 1 {
		t.Fatalf("duration sample count = %d, want 1", count)
	}
}

func TestNilMetricsSafe(t *testing.T) {
	t.Parallel()

	var m *Metrics
	finish := m.TrackDependency("payment-service", "create_payment")
	finish("success")
}

func TestConcurrentDependencyTracking(t *testing.T) {
	t.Parallel()

	m := New()
	const workers = 20
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-start
			finish := m.TrackDependency("payment-service", "create_payment")
			finish("success")
		}()
	}

	close(start)
	wg.Wait()

	if got := testutil.ToFloat64(m.dependencyRequestsTotal.WithLabelValues("payment-service", "create_payment", "success")); got != workers {
		t.Fatalf("concurrent success count = %v, want %d", got, workers)
	}
	if got := testutil.ToFloat64(m.dependencyInFlight.WithLabelValues("payment-service", "create_payment")); got != 0 {
		t.Fatalf("post-concurrency in-flight = %v, want 0", got)
	}
}

func TestInboundCancellationPanicAndUnwrap(t *testing.T) {
	t.Parallel()

	t.Run("cancellation before vs after commit", func(t *testing.T) {
		t.Parallel()

		m := New()
		ctx1, cancel1 := context.WithCancel(context.Background())
		cancel1()

		h1 := m.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		h1.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/orders", nil).WithContext(ctx1))

		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/orders", "499")); got != 1 {
			t.Fatalf("http_requests_total{code=499} = %v, want 1", got)
		}

		ctx2, cancel2 := context.WithCancel(context.Background())
		h2 := m.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("Flush failed through metrics wrapper: %v", err)
			}
			cancel2()
		}))
		rec2 := httptest.NewRecorder()
		h2.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/orders", nil).WithContext(ctx2))

		if !rec2.Flushed {
			t.Fatal("expected ResponseRecorder.Flushed via Unwrap()")
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/orders", "201")); got != 1 {
			t.Fatalf("http_requests_total{code=201} = %v, want 1", got)
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/orders", "499")); got != 1 {
			t.Fatalf("committed response must not increment 499, got %v", got)
		}
	})

	t.Run("panic before and after commit", func(t *testing.T) {
		t.Parallel()

		m := New()
		hBefore := m.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			panic("boom-before")
		}))

		var recBefore any
		func() {
			defer func() { recBefore = recover() }()
			hBefore.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/orders", nil))
		}()
		if recBefore != "boom-before" {
			t.Fatalf("expected panic propagation, got %v", recBefore)
		}

		hAfter := m.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			panic("boom-after")
		}))

		var recAfter any
		func() {
			defer func() { recAfter = recover() }()
			hAfter.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/orders", nil))
		}()
		if recAfter != "boom-after" {
			t.Fatalf("expected panic propagation, got %v", recAfter)
		}

		if got := testutil.ToFloat64(m.requestsInFlight); got != 0 {
			t.Fatalf("in-flight after panics = %v, want 0", got)
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/orders", "500")); got != 1 {
			t.Fatalf("code=500 count = %v, want 1", got)
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/orders", "201")); got != 1 {
			t.Fatalf("code=201 count = %v, want 1", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/orders", "500", "false")); got != 1 {
			t.Fatalf("panics{code=500,committed=false} = %v, want 1", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/orders", "201", "true")); got != 1 {
			t.Fatalf("panics{code=201,committed=true} = %v, want 1", got)
		}
		if count := gatherMap(t, m)["http_request_duration_seconds"].GetMetric()[0].GetHistogram().GetSampleCount(); count != 2 {
			t.Fatalf("duration sample count = %d, want 2", count)
		}
	})

	t.Run("panic after HTTP 500, normal HTTP 500, 1xx, and Flush commitment", func(t *testing.T) {
		t.Parallel()

		m := New()

		// Panic after HTTP 500 + normal HTTP 500.
		hPanic500 := m.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			panic("boom-after-500")
		}))
		hNormal500 := m.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))

		func() {
			defer func() { _ = recover() }()
			hPanic500.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/orders", nil))
		}()
		hNormal500.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/orders", nil))

		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/orders", "500")); got != 2 {
			t.Fatalf("code=500 count = %v, want 2", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/orders", "500", "true")); got != 1 {
			t.Fatalf("panics{code=500,committed=true} = %v, want 1", got)
		}

		// 1xx followed by Flush commits implicit 200.
		h1xxFlushPanic := m.Instrument("/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("Flush failed: %v", err)
			}
			panic("boom-after-flush")
		}))
		rec := httptest.NewRecorder()
		func() {
			defer func() { _ = recover() }()
			h1xxFlushPanic.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/orders", nil))
		}()
		if !rec.Flushed {
			t.Fatal("expected ResponseRecorder.Flushed")
		}
		if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/orders", "200")); got != 1 {
			t.Fatalf("expected implicit 200 count=1 after 1xx+Flush+panic, got %v", got)
		}
		if got := testutil.ToFloat64(m.panicsTotal.WithLabelValues("post", "/orders", "200", "true")); got != 1 {
			t.Fatalf("expected panics{code=200,committed=true}=1, got %v", got)
		}
	})
}

func TestHistogramBucketsAndSyntheticTimeoutResolution(t *testing.T) {
	t.Parallel()

	m := New()
	wantBounds := []float64{
		0.001, 0.0025, 0.005, 0.01, 0.025, 0.05,
		0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10,
	}

	// Record synthetic observations: 1 fast (1.2ms) and 40 timeouts near 2.001s.
	m.requestDuration.WithLabelValues("post", "/orders").Observe(0.0012)
	m.dependencyDuration.WithLabelValues("payment-service", "create_payment").Observe(0.0012)
	for i := 0; i < 40; i++ {
		m.requestDuration.WithLabelValues("post", "/orders").Observe(2.001)
		m.dependencyDuration.WithLabelValues("payment-service", "create_payment").Observe(2.001)
	}

	mfs, err := m.registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}

	checked := 0
	for _, mf := range mfs {
		name := mf.GetName()
		if name != "http_request_duration_seconds" && name != "dependency_request_duration_seconds" {
			continue
		}
		checked++
		hist := mf.GetMetric()[0].GetHistogram()
		buckets := hist.GetBucket()
		if len(buckets) != len(wantBounds) {
			t.Fatalf("%s bucket count = %d, want %d", name, len(buckets), len(wantBounds))
		}
		for i, b := range buckets {
			if b.GetUpperBound() != wantBounds[i] {
				t.Fatalf("%s bucket[%d] upper bound = %v, want %v", name, i, b.GetUpperBound(), wantBounds[i])
			}
			var wantCum uint64 = 1
			if wantBounds[i] < 0.0025 {
				wantCum = 0
			} else if wantBounds[i] >= 2.1 {
				wantCum = 41
			}
			if b.GetCumulativeCount() != wantCum {
				t.Fatalf("%s bucket(le=%v) cumulative = %d, want %d", name, wantBounds[i], b.GetCumulativeCount(), wantCum)
			}
		}
		if hist.GetSampleCount() != 41 {
			t.Fatalf("%s sample count = %d, want 41", name, hist.GetSampleCount())
		}
	}
	if checked != 2 {
		t.Fatalf("checked %d histograms, want 2", checked)
	}

	// Verify synthetic p95 linear interpolation for pure 2.001s timeouts:
	// Old (2.0, 3.0] bucket: 2.0 + (3.0-2.0)*0.95 = 2.950s.
	// New (2.0, 2.1] bucket: 2.0 + (2.1-2.0)*0.95 = 2.095s.
	oldP95 := 2.0 + (3.0-2.0)*0.95
	newP95 := 2.0 + (2.1-2.0)*0.95
	if oldP95 != 2.95 || newP95 < 2.094 || newP95 > 2.096 {
		t.Fatalf("unexpected interpolation sanity check: old=%v new=%v", oldP95, newP95)
	}
}
