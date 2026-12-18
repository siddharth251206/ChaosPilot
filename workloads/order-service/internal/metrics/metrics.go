package metrics

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var requestDurationBuckets = []float64{
	0.001, 0.0025, 0.005, 0.01, 0.025, 0.05,
	0.1, 0.25, 0.5, 0.75, 1, 1.5, 1.9, 2, 2.1, 2.5, 3, 5, 10,
}

// Metrics holds per-server Prometheus registries and collectors for inbound HTTP and outbound dependency calls.
type Metrics struct {
	registry                *prometheus.Registry
	requestsTotal           *prometheus.CounterVec
	requestDuration         *prometheus.HistogramVec
	requestsInFlight        prometheus.Gauge
	panicsTotal             *prometheus.CounterVec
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

		panicsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "http_request_panics_total",
				Help: "Total number of panicking HTTP business requests.",
			},
			[]string{"method", "route", "code", "committed"},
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
		m.panicsTotal,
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

// Instrument wraps an HTTP business route, tracking in-flight saturation, latency,
// committed HTTP status codes (including synthetic 499 on no-response caller cancellation
// and synthetic 500 on uncommitted panics), and panicking requests via a bounded panic counter.
func (m *Metrics) Instrument(route string, next http.Handler) http.Handler {
	return promhttp.InstrumentHandlerInFlight(
		m.requestsInFlight,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			method := sanitizeMethod(r.Method)
			rec := &responseTracker{ResponseWriter: w}
			panicked := true

			defer func() {
				elapsed := time.Since(start).Seconds()
				code := classifyStatusCode(rec, r.Context().Err(), panicked)

				m.requestsTotal.WithLabelValues(method, route, code).Inc()
				m.requestDuration.WithLabelValues(method, route).Observe(elapsed)
				if panicked {
					m.panicsTotal.WithLabelValues(method, route, code, strconv.FormatBool(rec.wroteHeader)).Inc()
				}
			}()

			next.ServeHTTP(rec, r)
			panicked = false
		}),
	)
}

type responseTracker struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *responseTracker) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *responseTracker) WriteHeader(status int) {
	if !r.wroteHeader && (status < 100 || status >= 200) {
		r.status = status
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *responseTracker) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	return r.ResponseWriter.Write(b)
}

func (r *responseTracker) Flush() {
	_ = r.FlushError()
}

func (r *responseTracker) FlushError() error {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	return http.NewResponseController(r.ResponseWriter).Flush()
}

func classifyStatusCode(rec *responseTracker, ctxErr error, panicked bool) string {
	if rec.wroteHeader {
		return strconv.Itoa(rec.status)
	}
	if panicked {
		return "500"
	}
	if errors.Is(ctxErr, context.Canceled) {
		return "499"
	}
	return strconv.Itoa(http.StatusOK)
}

func sanitizeMethod(m string) string {
	switch m {
	case "GET", "get":
		return "get"
	case "PUT", "put":
		return "put"
	case "HEAD", "head":
		return "head"
	case "POST", "post":
		return "post"
	case "DELETE", "delete":
		return "delete"
	case "CONNECT", "connect":
		return "connect"
	case "OPTIONS", "options":
		return "options"
	case "NOTIFY", "notify":
		return "notify"
	case "TRACE", "trace":
		return "trace"
	case "PATCH", "patch":
		return "patch"
	default:
		return "unknown"
	}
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
