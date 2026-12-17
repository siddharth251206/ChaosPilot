package metrics

import (
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var requestDurationBuckets = []float64{
	0.005, 0.01, 0.025, 0.05,
	0.1, 0.25, 0.5, 1,
	2, 3, 5, 10,
}

// Metrics holds per-server Prometheus registries and collectors for inbound HTTP and outbound dependency calls.
type Metrics struct {
	registry                *prometheus.Registry
	requestsTotal           *prometheus.CounterVec
	requestDuration         *prometheus.HistogramVec
	requestsInFlight        prometheus.Gauge
	dependencyRequestsTotal *prometheus.CounterVec
	dependencyDuration      *prometheus.HistogramVec
	dependencyInFlight      *prometheus.GaugeVec
}

// New constructs an isolated Metrics instance backed by its own Prometheus registry.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),

		requestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "http_requests_total",
				Help: "Total number of HTTP business requests.",
			},
			[]string{"method", "route", "code"},
		),

		requestDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "http_request_duration_seconds",
				Help:    "HTTP business request duration in seconds.",
				Buckets: requestDurationBuckets,
			},
			[]string{"method", "route"},
		),

		requestsInFlight: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "http_requests_in_flight",
				Help: "Number of HTTP business requests currently being processed.",
			},
		),

		dependencyRequestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "dependency_requests_total",
				Help: "Total number of outbound dependency operations.",
			},
			[]string{"dependency", "operation", "outcome"},
		),

		dependencyDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "dependency_request_duration_seconds",
				Help:    "Outbound dependency operation duration in seconds.",
				Buckets: requestDurationBuckets,
			},
			[]string{"dependency", "operation"},
		),

		dependencyInFlight: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Name: "dependency_requests_in_flight",
				Help: "Number of outbound dependency operations currently in flight.",
			},
			[]string{"dependency", "operation"},
		),
	}

	m.registry.MustRegister(
		m.requestsTotal,
		m.requestDuration,
		m.requestsInFlight,
		m.dependencyRequestsTotal,
		m.dependencyDuration,
		m.dependencyInFlight,
	)

	return m
}

// Handler serves the Prometheus exposition format for this Metrics registry.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(
		m.registry,
		promhttp.HandlerOpts{},
	)
}

// Instrument wraps an HTTP business route using official promhttp middleware and a fixed route label.
func (m *Metrics) Instrument(route string, next http.Handler) http.Handler {
	requests := m.requestsTotal.MustCurryWith(
		prometheus.Labels{"route": route},
	)
	duration := m.requestDuration.MustCurryWith(
		prometheus.Labels{"route": route},
	)

	return promhttp.InstrumentHandlerInFlight(
		m.requestsInFlight,
		promhttp.InstrumentHandlerDuration(
			duration,
			promhttp.InstrumentHandlerCounter(
				requests,
				next,
			),
		),
	)
}

// TrackDependency increments the dependency in-flight gauge and returns a once-only completion callback.
// Passing a non-empty outcome records both the terminal outcome counter and elapsed duration;
// passing an empty outcome (e.g. during a panic unwind) only decrements the in-flight gauge.
func (m *Metrics) TrackDependency(dependency, operation string) func(outcome string) {
	if m == nil {
		return func(string) {}
	}

	start := time.Now()
	inFlight := m.dependencyInFlight.WithLabelValues(dependency, operation)
	inFlight.Inc()

	var once sync.Once
	return func(outcome string) {
		once.Do(func() {
			inFlight.Dec()
			if outcome != "" {
				m.dependencyRequestsTotal.WithLabelValues(dependency, operation, outcome).Inc()
				m.dependencyDuration.WithLabelValues(dependency, operation).Observe(time.Since(start).Seconds())
			}
		})
	}
}
