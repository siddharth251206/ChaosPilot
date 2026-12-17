package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	registry         *prometheus.Registry
	requestsTotal    *prometheus.CounterVec
	requestDuration  *prometheus.HistogramVec
	requestsInFlight prometheus.Gauge
}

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
				Name: "http_request_duration_seconds",
				Help: "HTTP business request duration in seconds.",
				Buckets: []float64{
					0.005, 0.01, 0.025, 0.05,
					0.1, 0.25, 0.5, 1,
					2, 3, 5, 10,
				},
			},
			[]string{"method", "route"},
		),

		requestsInFlight: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "http_requests_in_flight",
				Help: "Number of HTTP business requests currently being processed.",
			},
		),
	}

	m.registry.MustRegister(
		m.requestsTotal,
		m.requestDuration,
		m.requestsInFlight,
	)

	return m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(
		m.registry,
		promhttp.HandlerOpts{},
	)
}

func (m *Metrics) Instrument(
	route string,
	next http.Handler,
) http.Handler {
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
