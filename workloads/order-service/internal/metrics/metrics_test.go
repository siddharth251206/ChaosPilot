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
