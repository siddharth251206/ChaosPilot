package metrics

import (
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
	wantBuckets := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 10}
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

func TestPanicDecrementsInFlightWithoutRecordingCompletedMetrics(t *testing.T) {
	t.Parallel()

	m := New()
	h := m.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic")
			}
		}()
		req := httptest.NewRequest(http.MethodPost, "/payments", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}()

	if got := testutil.ToFloat64(m.requestsInFlight); got != 0 {
		t.Fatalf("in-flight after panic = %v, want 0", got)
	}
	if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("post", "/payments", "200")); got != 0 {
		t.Fatalf("expected 0 counter increments on panic, got %v", got)
	}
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
