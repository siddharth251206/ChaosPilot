package telemetry

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
)

// Collector gathers structured, read-only telemetry snapshots from Prometheus.
type Collector struct {
	querier           Querier
	services          []string
	serviceSet        map[string]bool
	jobMatcher        string
	window            time.Duration
	windowStr         string
	collectionTimeout time.Duration
	maxConcurrency    int
	now               func() time.Time
}

// New constructs a validated telemetry Collector with deterministic defaults.
func New(q Querier, cfg Config) (*Collector, error) {
	if q == nil {
		return nil, fmt.Errorf("telemetry querier must not be nil")
	}

	services := slices.Clone(cfg.Services)
	if len(services) == 0 {
		services = []string{OrderService, PaymentService}
	}
	serviceSet := make(map[string]bool, len(services))
	escaped := make([]string, 0, len(services))
	for _, svc := range services {
		trimmed := strings.TrimSpace(svc)
		if trimmed == "" {
			return nil, fmt.Errorf("service name must not be empty")
		}
		if serviceSet[trimmed] {
			return nil, fmt.Errorf("duplicate service name %q", trimmed)
		}
		serviceSet[trimmed] = true
		escaped = append(escaped, regexp.QuoteMeta(trimmed))
	}
	sort.Strings(escaped)
	slices.Sort(services)

	window := cfg.Window
	if window == 0 {
		window = DefaultWindow
	}
	if window < time.Second || window%time.Second != 0 {
		return nil, fmt.Errorf("telemetry window must be a positive whole number of seconds, got %s", window)
	}

	timeout := cfg.CollectionTimeout
	if timeout == 0 {
		timeout = DefaultCollectionTimeout
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("collection timeout must be positive, got %s", timeout)
	}

	maxConc := cfg.MaxConcurrency
	if maxConc == 0 {
		maxConc = DefaultMaxConcurrency
	}
	if maxConc < 1 || maxConc > 16 {
		return nil, fmt.Errorf("max concurrency must be between 1 and 16, got %d", maxConc)
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Collector{
		querier:           q,
		services:          services,
		serviceSet:        serviceSet,
		jobMatcher:        strings.Join(escaped, "|"),
		window:            window,
		windowStr:         fmt.Sprintf("%ds", int64(window/time.Second)),
		collectionTimeout: timeout,
		maxConcurrency:    maxConc,
		now:               nowFn,
	}, nil
}

type queryID string

const (
	qAvailability   queryID = "availability"
	qRequestRate    queryID = "request_rate"
	qRequestCount   queryID = "request_count_estimated"
	qErrorRatio     queryID = "error_ratio_5xx"
	qHTTPLatP95     queryID = "http_p95_latency"
	qAvailTimestamp queryID = "availability_timestamp"
	qReqTimestamp   queryID = "http_requests_timestamp"
	qLatTimestamp   queryID = "http_latency_timestamp"
	qDepOutcomes    queryID = "dependency_outcomes"
	qDepLatP95      queryID = "dependency_p95_latency"
)

type querySpec struct {
	id   queryID
	expr string
}

type queryOutcome struct {
	id  queryID
	res prometheus.QueryResult
	err error
}

// Queries returns the exact PromQL expressions executed for a Snapshot.
func (c *Collector) Queries() map[string]string {
	specs := c.querySpecs()
	out := make(map[string]string, len(specs))
	for _, s := range specs {
		out[string(s.id)] = s.expr
	}
	return out
}

func (c *Collector) querySpecs() []querySpec {
	w := c.windowStr
	jm := c.jobMatcher
	reqRateExpr := fmt.Sprintf(`sum by (job) (rate(http_requests_total{job=~"%s"}[%s]))`, jm, w)
	errRateExpr := fmt.Sprintf(`sum by (job) (rate(http_requests_total{job=~"%s",code=~"5.."}[%s]))`, jm, w)

	specs := []querySpec{
		{id: qAvailability, expr: fmt.Sprintf(`up{job=~"%s"}`, jm)},
		{id: qRequestRate, expr: reqRateExpr},
		{id: qRequestCount, expr: fmt.Sprintf(`sum by (job) (increase(http_requests_total{job=~"%s"}[%s]))`, jm, w)},
		{
			id:   qErrorRatio,
			expr: fmt.Sprintf(`(%s or (0 * (%s > 0))) / (%s > 0)`, errRateExpr, reqRateExpr, reqRateExpr),
		},
		{
			id:   qHTTPLatP95,
			expr: fmt.Sprintf(`histogram_quantile(0.95, sum by (job, le) (rate(http_request_duration_seconds_bucket{job=~"%s"}[%s])))`, jm, w),
		},
		{id: qAvailTimestamp, expr: fmt.Sprintf(`max by (job) (timestamp(up{job=~"%s"}))`, jm)},
		{id: qReqTimestamp, expr: fmt.Sprintf(`max by (job) (timestamp(http_requests_total{job=~"%s"}))`, jm)},
		{id: qLatTimestamp, expr: fmt.Sprintf(`max by (job) (timestamp(http_request_duration_seconds_bucket{job=~"%s"}))`, jm)},
	}

	if c.serviceSet[OrderService] {
		depFilter := fmt.Sprintf(`job="%s",dependency="%s",operation="%s"`, OrderService, PayDependency, PayOperation)
		specs = append(specs,
			querySpec{
				id:   qDepOutcomes,
				expr: fmt.Sprintf(`sum by (job, dependency, operation, outcome) (rate(dependency_requests_total{%s}[%s]))`, depFilter, w),
			},
			querySpec{
				id:   qDepLatP95,
				expr: fmt.Sprintf(`histogram_quantile(0.95, sum by (job, dependency, operation, le) (rate(dependency_request_duration_seconds_bucket{%s}[%s])))`, depFilter, w),
			},
		)
	}
	return specs
}

// Collect runs all grouped telemetry queries at a single shared evaluation timestamp using bounded concurrency.
func (c *Collector) Collect(ctx context.Context) (Snapshot, error) {
	if ctx == nil {
		return Snapshot{}, fmt.Errorf("collection context must not be nil")
	}

	evalTime := c.now().UTC()
	collCtx, cancel := context.WithTimeout(ctx, c.collectionTimeout)
	defer cancel()

	specs := c.querySpecs()
	outcomes := make([]queryOutcome, len(specs))
	sem := make(chan struct{}, c.maxConcurrency)
	var wg sync.WaitGroup

	for i, spec := range specs {
		wg.Add(1)
		go func(idx int, s querySpec) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-collCtx.Done():
				outcomes[idx] = queryOutcome{id: s.id, err: collCtx.Err()}
				return
			}
			res, err := c.querier.Query(collCtx, s.expr, evalTime)
			outcomes[idx] = queryOutcome{id: s.id, res: res, err: err}
		}(i, spec)
	}
	wg.Wait()

	snap := c.buildSnapshot(evalTime, outcomes)
	return snap, nil
}

func (c *Collector) buildSnapshot(evalTime time.Time, outcomes []queryOutcome) Snapshot {
	snap := Snapshot{
		EvaluationTime: evalTime,
		Window:         c.windowStr,
		Services:       make(map[string]ServiceMetrics, len(c.services)),
	}

	for _, svc := range c.services {
		sm := ServiceMetrics{
			Service:         svc,
			Availability:    missingMeasurement(UnitBool01),
			RequestRate:     missingMeasurement(UnitReqPerSec),
			RequestCountEst: missingMeasurement(UnitReqEst),
			ErrorRatio5xx:   missingMeasurement(UnitRatio01),
			P95Latency:      missingMeasurement(UnitSeconds),
			SourceTimestamps: SourceTimestamps{
				Availability: missingMeasurement(UnitUnixSeconds),
				HTTPRequests: missingMeasurement(UnitUnixSeconds),
				HTTPLatency:  missingMeasurement(UnitUnixSeconds),
			},
		}
		if svc == OrderService {
			sm.Dependencies = map[string]DependencyMetrics{
				PayDependency: {
					Dependency:   PayDependency,
					Operation:    PayOperation,
					OutcomeRates: make(map[string]Measurement),
					P95Latency:   missingMeasurement(UnitSeconds),
				},
			}
		}
		snap.Services[svc] = sm
	}

	warningsSeen := make(map[string]bool)
	infosSeen := make(map[string]bool)

	for _, out := range outcomes {
		if out.err != nil {
			snap.QueriesFailed++
			if snap.QueryErrors == nil {
				snap.QueryErrors = make(map[string]string)
			}
			snap.QueryErrors[string(out.id)] = out.err.Error()
			c.markQueryError(&snap, out.id, out.err)
			continue
		}
		snap.QueriesSucceeded++

		for _, w := range out.res.Warnings {
			if !warningsSeen[w] {
				warningsSeen[w] = true
				snap.Warnings = append(snap.Warnings, w)
			}
		}
		for _, info := range out.res.Infos {
			if !infosSeen[info] {
				infosSeen[info] = true
				snap.Infos = append(snap.Infos, info)
			}
		}

		c.applyResult(&snap, out.id, out.res.Samples)
	}

	switch {
	case snap.QueriesFailed == 0:
		snap.Status = SnapshotComplete
	case snap.QueriesSucceeded > 0:
		snap.Status = SnapshotPartial
	default:
		snap.Status = SnapshotUnavailable
	}

	return snap
}

func (c *Collector) markQueryError(snap *Snapshot, id queryID, err error) {
	msg := err.Error()
	for _, svc := range c.services {
		sm := snap.Services[svc]
		switch id {
		case qAvailability:
			sm.Availability = errorMeasurement(UnitBool01, msg)
		case qRequestRate:
			sm.RequestRate = errorMeasurement(UnitReqPerSec, msg)
		case qRequestCount:
			sm.RequestCountEst = errorMeasurement(UnitReqEst, msg)
		case qErrorRatio:
			sm.ErrorRatio5xx = errorMeasurement(UnitRatio01, msg)
		case qHTTPLatP95:
			sm.P95Latency = errorMeasurement(UnitSeconds, msg)
		case qAvailTimestamp:
			sm.SourceTimestamps.Availability = errorMeasurement(UnitUnixSeconds, msg)
		case qReqTimestamp:
			sm.SourceTimestamps.HTTPRequests = errorMeasurement(UnitUnixSeconds, msg)
		case qLatTimestamp:
			sm.SourceTimestamps.HTTPLatency = errorMeasurement(UnitUnixSeconds, msg)
		case qDepOutcomes:
			if svc == OrderService {
				dm := sm.Dependencies[PayDependency]
				dm.OutcomeRates["*"] = errorMeasurement(UnitOpsPerSec, msg)
				sm.Dependencies[PayDependency] = dm
			}
		case qDepLatP95:
			if svc == OrderService {
				dm := sm.Dependencies[PayDependency]
				dm.P95Latency = errorMeasurement(UnitSeconds, msg)
				sm.Dependencies[PayDependency] = dm
			}
		}
		snap.Services[svc] = sm
	}
}

func (c *Collector) applyResult(snap *Snapshot, id queryID, samples []prometheus.Sample) {
	switch id {
	case qAvailability:
		c.assignByJob(snap, samples, UnitBool01, validateAvailability, func(sm *ServiceMetrics, m Measurement) {
			sm.Availability = m
		})
	case qRequestRate:
		c.assignByJob(snap, samples, UnitReqPerSec, validateNonNegative, func(sm *ServiceMetrics, m Measurement) {
			sm.RequestRate = m
		})
	case qRequestCount:
		c.assignByJob(snap, samples, UnitReqEst, validateNonNegative, func(sm *ServiceMetrics, m Measurement) {
			sm.RequestCountEst = m
		})
	case qErrorRatio:
		c.assignByJob(snap, samples, UnitRatio01, validateRatio, func(sm *ServiceMetrics, m Measurement) {
			sm.ErrorRatio5xx = m
		})
	case qHTTPLatP95:
		c.assignByJob(snap, samples, UnitSeconds, validateNonNegative, func(sm *ServiceMetrics, m Measurement) {
			sm.P95Latency = m
		})
	case qAvailTimestamp:
		c.assignByJob(snap, samples, UnitUnixSeconds, validateNonNegative, func(sm *ServiceMetrics, m Measurement) {
			sm.SourceTimestamps.Availability = m
		})
	case qReqTimestamp:
		c.assignByJob(snap, samples, UnitUnixSeconds, validateNonNegative, func(sm *ServiceMetrics, m Measurement) {
			sm.SourceTimestamps.HTTPRequests = m
		})
	case qLatTimestamp:
		c.assignByJob(snap, samples, UnitUnixSeconds, validateNonNegative, func(sm *ServiceMetrics, m Measurement) {
			sm.SourceTimestamps.HTTPLatency = m
		})
	case qDepOutcomes:
		c.assignDepOutcomes(snap, samples)
	case qDepLatP95:
		c.assignDepLatency(snap, samples)
	}
}

func (c *Collector) assignByJob(
	snap *Snapshot,
	samples []prometheus.Sample,
	unit string,
	validate func(float64) error,
	setter func(*ServiceMetrics, Measurement),
) {
	grouped := make(map[string][]prometheus.Sample, len(c.services))
	for _, s := range samples {
		job := strings.TrimSpace(s.Labels["job"])
		if !c.serviceSet[job] {
			continue
		}
		grouped[job] = append(grouped[job], s)
	}

	for _, svc := range c.services {
		group := grouped[svc]
		if len(group) == 0 {
			continue // stays StatusMissing
		}
		sm := snap.Services[svc]
		if len(group) > 1 {
			setter(&sm, ambiguousMeasurement(unit, fmt.Sprintf("expected 1 sample for job=%q, got %d", svc, len(group))))
		} else {
			setter(&sm, convertSample(group[0], unit, validate))
		}
		snap.Services[svc] = sm
	}
}

func (c *Collector) assignDepOutcomes(snap *Snapshot, samples []prometheus.Sample) {
	sm, ok := snap.Services[OrderService]
	if !ok {
		return
	}
	dm := sm.Dependencies[PayDependency]
	grouped := make(map[string][]prometheus.Sample)
	for _, s := range samples {
		if s.Labels["job"] != OrderService || s.Labels["dependency"] != PayDependency || s.Labels["operation"] != PayOperation {
			continue
		}
		outcome := strings.TrimSpace(s.Labels["outcome"])
		if outcome == "" {
			continue
		}
		grouped[outcome] = append(grouped[outcome], s)
	}
	for outcome, group := range grouped {
		if len(group) > 1 {
			dm.OutcomeRates[outcome] = ambiguousMeasurement(UnitOpsPerSec, fmt.Sprintf("expected 1 sample for outcome=%q, got %d", outcome, len(group)))
		} else {
			dm.OutcomeRates[outcome] = convertSample(group[0], UnitOpsPerSec, validateNonNegative)
		}
	}
	sm.Dependencies[PayDependency] = dm
	snap.Services[OrderService] = sm
}

func (c *Collector) assignDepLatency(snap *Snapshot, samples []prometheus.Sample) {
	sm, ok := snap.Services[OrderService]
	if !ok {
		return
	}
	dm := sm.Dependencies[PayDependency]
	var matched []prometheus.Sample
	for _, s := range samples {
		if s.Labels["job"] != OrderService || s.Labels["dependency"] != PayDependency || s.Labels["operation"] != PayOperation {
			continue
		}
		matched = append(matched, s)
	}
	if len(matched) == 0 {
		return
	}
	if len(matched) > 1 {
		dm.P95Latency = ambiguousMeasurement(UnitSeconds, fmt.Sprintf("expected 1 dependency latency sample, got %d", len(matched)))
	} else {
		dm.P95Latency = convertSample(matched[0], UnitSeconds, validateNonNegative)
	}
	sm.Dependencies[PayDependency] = dm
	snap.Services[OrderService] = sm
}

func convertSample(s prometheus.Sample, unit string, validate func(float64) error) Measurement {
	if !s.IsFinite() {
		return Measurement{
			Status:          StatusNonFinite,
			RawValue:        s.RawValue,
			Unit:            unit,
			SampleTimestamp: s.Timestamp,
			Error:           fmt.Sprintf("non-finite value %q", s.RawValue),
		}
	}
	if err := validate(s.Value); err != nil {
		return Measurement{
			Status:          StatusInvalidDomain,
			RawValue:        s.RawValue,
			Unit:            unit,
			SampleTimestamp: s.Timestamp,
			Error:           err.Error(),
		}
	}
	v := s.Value
	return Measurement{
		Status:          StatusValid,
		Value:           &v,
		RawValue:        s.RawValue,
		Unit:            unit,
		SampleTimestamp: s.Timestamp,
	}
}

func validateAvailability(v float64) error {
	if v != 0 && v != 1 {
		return fmt.Errorf("availability must be 0 or 1, got %v", v)
	}
	return nil
}

func validateNonNegative(v float64) error {
	if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("value must be finite and non-negative, got %v", v)
	}
	return nil
}

func validateRatio(v float64) error {
	if v < 0 || v > 1 {
		return fmt.Errorf("ratio must be in [0, 1], got %v", v)
	}
	return nil
}

func missingMeasurement(unit string) Measurement {
	return Measurement{Status: StatusMissing, Unit: unit}
}

func errorMeasurement(unit, errMsg string) Measurement {
	return Measurement{Status: StatusQueryError, Unit: unit, Error: errMsg}
}

func ambiguousMeasurement(unit, errMsg string) Measurement {
	return Measurement{Status: StatusAmbiguous, Unit: unit, Error: errMsg}
}
