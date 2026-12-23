package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

var (
	incidentIDPattern = regexp.MustCompile(`^inc-[0-9a-zA-Z_-]{8,128}$`)
	eventIDPattern    = regexp.MustCompile(`^anom-[0-9a-f]{64}$`)

	allowedAnomalyPayloadFields = map[string]bool{
		"schema_version":    true,
		"event_id":          true,
		"type":              true,
		"service":           true,
		"rule_id":           true,
		"first_observed_at": true,
		"confirmed_at":      true,
		"observed":          true,
		"threshold":         true,
		"unit":              true,
		"consecutive_count": true,
		"reason":            true,
		"message":           true,
	}
	allowedTransitionPayloadFields = map[string]bool{
		"incident_id": true,
		"from_status": true,
		"to_status":   true,
		"occurred_at": true,
		"reason":      true,
		"version":     true,
	}
	allowedInvestigationPayloadFields = map[string]bool{
		"investigation_id":        true,
		"incident_id":             true,
		"opening_event_id":        true,
		"logical_scope_key":       true,
		"revision":                true,
		"attempt_number":          true,
		"status":                  true,
		"failure_reason":          true,
		"snapshot_id":             true,
		"evidence_content_digest": true,
		"prompt_version":          true,
		"provider_name":           true,
		"configured_model":        true,
		"model_version":           true,
		"occurred_at":             true,
		"version":                 true,
		"authorization_reason":    true,
	}
	allowedDispatchPayloadFields = map[string]bool{
		"job_id":                  true,
		"incident_id":             true,
		"opening_event_id":        true,
		"service":                 true,
		"rule_id":                 true,
		"status":                  true,
		"reason":                  true,
		"investigation_id":        true,
		"reserved_model_attempts": true,
		"consumed_model_attempts": true,
		"occurred_at":             true,
		"version":                 true,
	}
	allowedRecoveryPayloadFields = map[string]bool{
		"action_id":           true,
		"decision_id":         true,
		"incident_id":         true,
		"opening_event_id":    true,
		"investigation_id":    true,
		"incident_version":    true,
		"action_type":         true,
		"target_component":    true,
		"outcome":             true,
		"reason_codes":        true,
		"approval_id":         true,
		"status":              true,
		"execution_outcome":   true,
		"verification_status": true,
		"blast_radius":        true,
		"authorization_ttl_s": true,
		"occurred_at":         true,
		"version":             true,
	}

	defaultDisclaimers = []string{
		"Missing, empty, or non-finite evidence is NOT zero, healthy, or proof of any root cause.",
		"incident_context.current_metadata reflects current storage state and is NOT a historical snapshot at window.end.",
		"configured_topology reflects static service architecture, not confirmed causal fault paths.",
		"No Toxiproxy configuration, fault-injection commands, or experiment ground-truth labels are exposed.",
	}
)

const (
	qAvailability = "availability"
	qRequestRate  = "request_rate"
	qErrorRatio   = "error_ratio_5xx"
	qHTTPLatP95   = "http_p95_latency"
	qDepLatP95    = "dependency_p95_latency"
	qDepOutcomes  = "dependency_outcome_rates"
)

type querySpec struct {
	id         string
	category   string
	expr       string
	unit       string
	provenance Provenance
	metricName string
}

type queryOutcome struct {
	spec querySpec
	res  prometheus.RangeResult
	err  error
}

// Collector builds deterministic, episode-scoped diagnostic evidence snapshots
// from persisted incident records and bounded read-only Prometheus range queries.
type Collector struct {
	incidents           IncidentSource
	querier             RangeQuerier
	services            []string
	serviceSet          map[string]bool
	jobMatcher          string
	window              time.Duration
	step                time.Duration
	rateWindow          time.Duration
	rateWindowStr       string
	maxConcurrency      int
	collectionTimeout   time.Duration
	queryTimeout        time.Duration
	maxSamplesPerSeries int
	maxSeriesPerQuery   int
	maxEventPages       int
	now                 func() time.Time
}

// NewCollector constructs a validated evidence Collector with deterministic defaults.
func NewCollector(incidents IncidentSource, querier RangeQuerier, cfg Config) (*Collector, error) {
	if incidents == nil {
		return nil, fmt.Errorf("%w: incident source must not be nil", ErrInvalidInput)
	}
	if querier == nil {
		return nil, fmt.Errorf("%w: prometheus range querier must not be nil", ErrInvalidInput)
	}

	services := slices.Clone(cfg.Services)
	if len(services) == 0 {
		services = []string{telemetry.OrderService, telemetry.PaymentService}
	}
	serviceSet := make(map[string]bool, len(services))
	escaped := make([]string, 0, len(services))
	for _, svc := range services {
		trimmed := strings.TrimSpace(svc)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: service name must not be empty", ErrInvalidInput)
		}
		if serviceSet[trimmed] {
			return nil, fmt.Errorf("%w: duplicate service name %q", ErrInvalidInput, trimmed)
		}
		serviceSet[trimmed] = true
		escaped = append(escaped, regexp.QuoteMeta(trimmed))
	}
	slices.Sort(services)
	sort.Strings(escaped)

	window := cfg.Window
	if window == 0 {
		window = DefaultWindow
	}
	if window < time.Second || window > MaxWindow || window%time.Second != 0 {
		return nil, fmt.Errorf("%w: window must be a whole number of seconds between 1s and %s, got %s", ErrInvalidInput, MaxWindow, window)
	}

	step := cfg.Step
	if step == 0 {
		step = DefaultStep
	}
	if step < time.Second || step > window || step%time.Second != 0 {
		return nil, fmt.Errorf("%w: step must be a whole number of seconds between 1s and window (%s), got %s", ErrInvalidInput, window, step)
	}

	rateWindow := cfg.RateWindow
	if rateWindow == 0 {
		rateWindow = DefaultRateWindow
	}
	if rateWindow < time.Second || rateWindow%time.Second != 0 {
		return nil, fmt.Errorf("%w: rate window must be a positive whole number of seconds, got %s", ErrInvalidInput, rateWindow)
	}

	maxConc := cfg.MaxConcurrency
	if maxConc == 0 {
		maxConc = DefaultMaxConcurrency
	}
	if maxConc < 1 || maxConc > 16 {
		return nil, fmt.Errorf("%w: max concurrency must be between 1 and 16, got %d", ErrInvalidInput, maxConc)
	}

	collTimeout := cfg.CollectionTimeout
	if collTimeout == 0 {
		collTimeout = DefaultCollectionTimeout
	}
	if collTimeout <= 0 {
		return nil, fmt.Errorf("%w: collection timeout must be positive, got %s", ErrInvalidInput, collTimeout)
	}

	qTimeout := cfg.QueryTimeout
	if qTimeout == 0 {
		qTimeout = DefaultQueryTimeout
	}
	if qTimeout <= 0 {
		return nil, fmt.Errorf("%w: query timeout must be positive, got %s", ErrInvalidInput, qTimeout)
	}

	maxSamples := cfg.MaxSamplesPerSeries
	if maxSamples == 0 {
		maxSamples = DefaultMaxSamplesPerSeries
	}
	if maxSamples < 1 || maxSamples > prometheus.DefaultMaxSamplesPerSeries {
		return nil, fmt.Errorf("%w: max samples per series must be 1..%d, got %d", ErrInvalidInput, prometheus.DefaultMaxSamplesPerSeries, maxSamples)
	}

	maxSeries := cfg.MaxSeriesPerQuery
	if maxSeries == 0 {
		maxSeries = DefaultMaxSeriesPerQuery
	}
	if maxSeries < 1 || maxSeries > prometheus.DefaultMaxMatrixSeries {
		return nil, fmt.Errorf("%w: max series per query must be 1..%d, got %d", ErrInvalidInput, prometheus.DefaultMaxMatrixSeries, maxSeries)
	}

	maxPages := cfg.MaxEventPages
	if maxPages == 0 {
		maxPages = DefaultMaxEventPages
	}
	if maxPages < 1 || maxPages > 20 {
		return nil, fmt.Errorf("%w: max event pages must be 1..20, got %d", ErrInvalidInput, maxPages)
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Collector{
		incidents:           incidents,
		querier:             querier,
		services:            services,
		serviceSet:          serviceSet,
		jobMatcher:          strings.Join(escaped, "|"),
		window:              window,
		step:                step,
		rateWindow:          rateWindow,
		rateWindowStr:       fmt.Sprintf("%ds", int64(rateWindow/time.Second)),
		maxConcurrency:      maxConc,
		collectionTimeout:   collTimeout,
		queryTimeout:        qTimeout,
		maxSamplesPerSeries: maxSamples,
		maxSeriesPerQuery:   maxSeries,
		maxEventPages:       maxPages,
		now:                 nowFn,
	}, nil
}

// Queries returns the exact predefined read-only PromQL expressions used by Collector.
func (c *Collector) Queries() map[string]string {
	specs := c.querySpecs()
	out := make(map[string]string, len(specs))
	for _, s := range specs {
		out[s.id] = s.expr
	}
	return out
}

func (c *Collector) querySpecs() []querySpec {
	jm := c.jobMatcher
	rw := c.rateWindowStr
	reqRateExpr := fmt.Sprintf(`sum by (job) (rate(http_requests_total{job=~"%s"}[%s]))`, jm, rw)
	errRateExpr := fmt.Sprintf(`sum by (job) (rate(http_requests_total{job=~"%s",code=~"5.."}[%s]))`, jm, rw)

	specs := []querySpec{
		{
			id:         qAvailability,
			category:   "availability",
			expr:       fmt.Sprintf(`up{job=~"%s"}`, jm),
			unit:       telemetry.UnitBool01,
			provenance: ProvenanceObservedFact,
			metricName: "up",
		},
		{
			id:         qRequestRate,
			category:   "request_rate",
			expr:       reqRateExpr,
			unit:       telemetry.UnitReqPerSec,
			provenance: ProvenanceDerived,
			metricName: "http_requests_total",
		},
		{
			id:         qErrorRatio,
			category:   "error_ratio",
			expr:       fmt.Sprintf(`(%s or (0 * (%s > 0))) / (%s > 0)`, errRateExpr, reqRateExpr, reqRateExpr),
			unit:       telemetry.UnitRatio01,
			provenance: ProvenanceDerived,
			metricName: "http_error_ratio_5xx",
		},
		{
			id:         qHTTPLatP95,
			category:   "latency_p95",
			expr:       fmt.Sprintf(`histogram_quantile(0.95, sum by (job, le) (rate(http_request_duration_seconds_bucket{job=~"%s"}[%s])))`, jm, rw),
			unit:       telemetry.UnitSeconds,
			provenance: ProvenanceDerived,
			metricName: "http_request_duration_seconds_bucket",
		},
	}

	if c.serviceSet[telemetry.OrderService] {
		depFilter := fmt.Sprintf(`job="%s",dependency="%s",operation="%s"`, telemetry.OrderService, telemetry.PayDependency, DependencyOperation)
		specs = append(specs,
			querySpec{
				id:         qDepLatP95,
				category:   "dependency_latency_p95",
				expr:       fmt.Sprintf(`histogram_quantile(0.95, sum by (job, dependency, operation, le) (rate(dependency_request_duration_seconds_bucket{%s}[%s])))`, depFilter, rw),
				unit:       telemetry.UnitSeconds,
				provenance: ProvenanceDerived,
				metricName: "dependency_request_duration_seconds_bucket",
			},
			querySpec{
				id:         qDepOutcomes,
				category:   "dependency_outcome_rate",
				expr:       fmt.Sprintf(`sum by (job, dependency, operation, outcome) (rate(dependency_requests_total{%s}[%s]))`, depFilter, rw),
				unit:       telemetry.UnitOpsPerSec,
				provenance: ProvenanceDerived,
				metricName: "dependency_requests_total",
			},
		)
	}

	return specs
}

// Collect assembles a deterministic, episode-scoped diagnostic evidence snapshot
// strictly bounded to [openingEvent.ConfirmedAt - window, openingEvent.ConfirmedAt].
func (c *Collector) Collect(ctx context.Context, incidentID, openingEventID string) (Snapshot, error) {
	if ctx == nil {
		return Snapshot{}, fmt.Errorf("%w: context must not be nil", ErrInvalidInput)
	}
	if !incidentIDPattern.MatchString(incidentID) {
		return Snapshot{}, fmt.Errorf("%w: invalid incident_id format", ErrInvalidInput)
	}
	if !eventIDPattern.MatchString(openingEventID) {
		return Snapshot{}, fmt.Errorf("%w: invalid opening_event_id format", ErrInvalidInput)
	}

	collCtx, cancel := context.WithTimeout(ctx, c.collectionTimeout)
	defer cancel()

	inc, err := c.incidents.GetIncident(collCtx, incidentID)
	if err != nil {
		return Snapshot{}, mapStorageErr("get incident", err)
	}

	lookup, found, err := c.incidents.LookupAnomalyEvent(collCtx, openingEventID)
	if err != nil {
		return Snapshot{}, mapStorageErr("lookup opening event", err)
	}
	if !found || lookup.IncidentID != incidentID || lookup.EventType != "anomaly_opened" {
		return Snapshot{}, fmt.Errorf("%w: opening event does not belong to incident", ErrNotFound)
	}

	openingEv, err := incident.DecodeAnomalyEvent(lookup.Payload)
	if err != nil {
		return Snapshot{}, fmt.Errorf("%w: stored opening event payload is invalid", ErrStorageUnavailable)
	}
	if openingEv.EventID != openingEventID || openingEv.Type != "anomaly_opened" {
		return Snapshot{}, fmt.Errorf("%w: opening event identity mismatch", ErrNotFound)
	}

	windowEnd := openingEv.ConfirmedAt.UTC()
	windowStart := windowEnd.Add(-c.window)

	events, priorEvents, truncated, err := c.collectCutoffEvents(collCtx, incidentID, windowStart, windowEnd)
	if err != nil {
		return Snapshot{}, err
	}

	outcomes := c.runRangeQueries(collCtx, windowStart, windowEnd)
	collectedAt := c.now().UTC()

	return c.buildSnapshot(inc, openingEv, windowStart, windowEnd, collectedAt, events, priorEvents, truncated, outcomes), nil
}

func (c *Collector) collectCutoffEvents(ctx context.Context, incidentID string, windowStart, cutoff time.Time) ([]EventItem, []EventItem, bool, error) {
	items := make([]EventItem, 0)
	prior := make([]EventItem, 0)
	cursor := ""
	truncated := false

	for pageNum := 0; pageNum < c.maxEventPages; pageNum++ {
		page, err := c.incidents.ListIncidentEvents(ctx, incidentID, postgres.MaxPageLimit, cursor)
		if err != nil {
			return nil, nil, false, mapStorageErr("list incident events for evidence", err)
		}

		reachedCutoff := false
		for _, ev := range page.Items {
			recUTC := ev.RecordedAt.UTC()
			if recUTC.After(cutoff) {
				reachedCutoff = true
				break
			}
			// Never contaminate historical operational evidence with control-plane investigation, dispatch, or recovery audit events.
			if strings.HasPrefix(ev.EventType, "investigation_") || strings.HasPrefix(ev.EventType, "dispatch_") || strings.HasPrefix(ev.EventType, "recovery_") {
				continue
			}
			// Guard against nanosecond vs microsecond boundary leakage inside anomaly JSONB payloads.
			eventInstant := recUTC
			if ev.EventType == "anomaly_opened" || ev.EventType == "anomaly_cleared" {
				if decoded, decErr := incident.DecodeAnomalyEvent(ev.Payload); decErr == nil {
					eventInstant = decoded.ConfirmedAt.UTC()
					if eventInstant.After(cutoff) {
						continue
					}
				}
			}
			item := EventItem{
				EventID:              ev.EventID,
				EventType:            ev.EventType,
				SourceAnomalyEventID: ev.SourceAnomalyEventID,
				RecordedAt:           recUTC,
				Payload:              sanitizeEventPayload(ev.EventType, ev.Payload),
			}
			if eventInstant.Before(windowStart) {
				prior = append(prior, item)
			} else {
				items = append(items, item)
			}
		}

		if reachedCutoff || page.NextCursor == "" {
			break
		}
		if pageNum == c.maxEventPages-1 {
			truncated = true
			break
		}
		cursor = page.NextCursor
	}

	return items, prior, truncated, nil
}

func (c *Collector) runRangeQueries(ctx context.Context, start, end time.Time) []queryOutcome {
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
			case <-ctx.Done():
				outcomes[idx] = queryOutcome{spec: s, err: ctx.Err()}
				return
			}
			qCtx, cancel := context.WithTimeout(ctx, c.queryTimeout)
			defer cancel()
			res, err := c.querier.QueryRange(qCtx, s.expr, start, end, c.step)
			outcomes[idx] = queryOutcome{spec: s, res: res, err: err}
		}(i, spec)
	}
	wg.Wait()
	return outcomes
}

func (c *Collector) buildSnapshot(
	inc incident.Incident,
	openingEv incident.AnomalyEvent,
	windowStart, windowEnd, collectedAt time.Time,
	events, priorEvents []EventItem,
	eventsTruncated bool,
	outcomes []queryOutcome,
) Snapshot {
	snapID := computeSnapshotID(SchemaVersionV1, inc.IncidentID, openingEv.EventID, windowStart, windowEnd, int64(c.step/time.Second))

	var (
		succeeded    int
		failed       int
		warningsSeen = make(map[string]bool)
		warnings     []string
		queryErrors  map[string]string
		evidence     = make([]MetricEvidence, 0)
		missing      = make([]MissingEvidenceItem, 0)
	)

	endUnix := float64(windowEnd.UnixNano()) / 1e9

	for _, out := range outcomes {
		if out.err != nil {
			failed++
			if queryErrors == nil {
				queryErrors = make(map[string]string)
			}
			queryErrors[out.spec.id] = out.err.Error()
			missing = append(missing, MissingEvidenceItem{
				Category: out.spec.category,
				Target:   out.spec.id,
				Status:   StatusQueryError,
				Detail:   "diagnostic query failed; missing data is NOT treated as zero or healthy",
			})
			continue
		}

		succeeded++
		for _, w := range out.res.Warnings {
			if !warningsSeen[w] {
				warningsSeen[w] = true
				warnings = append(warnings, w)
			}
		}

		if len(out.res.Series) > c.maxSeriesPerQuery {
			failed++
			succeeded--
			msg := fmt.Sprintf("query returned %d series, exceeding cap %d", len(out.res.Series), c.maxSeriesPerQuery)
			if queryErrors == nil {
				queryErrors = make(map[string]string)
			}
			queryErrors[out.spec.id] = msg
			missing = append(missing, MissingEvidenceItem{
				Category: out.spec.category,
				Target:   out.spec.id,
				Status:   StatusAmbiguous,
				Detail:   msg,
			})
			continue
		}

		items, miss := c.processQueryResult(out.spec, out.res.Series, windowStart, windowEnd, endUnix)
		evidence = append(evidence, items...)
		missing = append(missing, miss...)
	}

	// Explicit deferred raw log retrieval notice (never mount Docker socket into API).
	missing = append(missing, MissingEvidenceItem{
		Category: "raw_logs",
		Target:   "workload_logs",
		Status:   StatusDeferred,
		Detail:   "no safe read-only workload log retrieval mechanism configured; privileged Docker socket access intentionally excluded",
	})

	sort.Slice(evidence, func(i, j int) bool {
		if evidence[i].QueryID != evidence[j].QueryID {
			return evidence[i].QueryID < evidence[j].QueryID
		}
		if evidence[i].Service != evidence[j].Service {
			return evidence[i].Service < evidence[j].Service
		}
		if evidence[i].Outcome != evidence[j].Outcome {
			return evidence[i].Outcome < evidence[j].Outcome
		}
		return evidence[i].CitationID < evidence[j].CitationID
	})
	sort.Slice(missing, func(i, j int) bool {
		if missing[i].Category != missing[j].Category {
			return missing[i].Category < missing[j].Category
		}
		if missing[i].Target != missing[j].Target {
			return missing[i].Target < missing[j].Target
		}
		return missing[i].Status < missing[j].Status
	})
	sort.Strings(warnings)

	var coverage CoverageStatus
	var coverageNote string
	switch {
	case failed == 0:
		coverage = CoverageComplete
		coverageNote = "All predefined diagnostic queries executed without error. Check individual item statuses and missing_evidence for absent or non-finite series."
	case succeeded > 0:
		coverage = CoveragePartial
		coverageNote = "Some predefined diagnostic queries failed or exceeded bounds; see query_errors and missing_evidence."
	default:
		coverage = CoverageUnavailable
		coverageNote = "All predefined diagnostic queries failed; Prometheus evidence is unavailable for this window."
	}

	var observedCopy *float64
	if openingEv.Observed != nil {
		v := *openingEv.Observed
		observedCopy = &v
	}

	return Snapshot{
		SchemaVersion:  SchemaVersionV1,
		SnapshotID:     snapID,
		IncidentID:     inc.IncidentID,
		OpeningEventID: openingEv.EventID,
		CollectedAt:    collectedAt,
		CoverageStatus: coverage,
		CoverageNote:   coverageNote,
		Window: Window{
			Start:             windowStart,
			End:               windowEnd,
			StepSeconds:       int64(c.step / time.Second),
			DurationSeconds:   int64(c.window / time.Second),
			RateWindowSeconds: int64(c.rateWindow / time.Second),
			AnchorSource:      "opening_event_confirmed_at",
		},
		IncidentContext: IncidentContext{
			HistoricalOpeningEvent: HistoricalOpeningEvent{
				EventID:          openingEv.EventID,
				Service:          openingEv.Service,
				RuleID:           openingEv.RuleID,
				FirstObservedAt:  openingEv.FirstObservedAt.UTC(),
				ConfirmedAt:      openingEv.ConfirmedAt.UTC(),
				Observed:         observedCopy,
				Threshold:        openingEv.Threshold,
				Unit:             openingEv.Unit,
				ConsecutiveCount: openingEv.ConsecutiveCount,
				Reason:           openingEv.Reason,
				Message:          openingEv.Message,
			},
			CurrentMetadata: CurrentIncidentMetadata{
				IsHistoricalSnapshot: false,
				CurrentStatus:        inc.Status,
				CurrentVersion:       inc.Version,
				CurrentUpdatedAt:     inc.UpdatedAt.UTC(),
				CurrentResolvedAt:    inc.ResolvedAt,
				CurrentEscalatedAt:   inc.EscalatedAt,
				Note:                 "Live current incident metadata from storage; may reflect transitions occurring after window.end.",
			},
		},
		ConfiguredTopology: c.buildTopology(),
		Events: EventsSection{
			CutoffAt:              windowEnd,
			InclusionRule:         "items: window.start <= event_time <= window.end; prior_background_events: event_time < window.start; later events excluded",
			Truncated:             eventsTruncated,
			PriorBackgroundEvents: priorEvents,
			Items:                 events,
		},
		MetricEvidence:  evidence,
		MissingEvidence: missing,
		Warnings:        warnings,
		QueryErrors:     queryErrors,
		Limits: Limits{
			MaxConcurrency:           c.maxConcurrency,
			MaxSamplesPerSeries:      c.maxSamplesPerSeries,
			MaxSeriesPerQuery:        c.maxSeriesPerQuery,
			QueryTimeoutSeconds:      c.queryTimeout.Seconds(),
			CollectionTimeoutSeconds: c.collectionTimeout.Seconds(),
			MaxWindowSeconds:         int64(MaxWindow / time.Second),
		},
		Disclaimers: slices.Clone(defaultDisclaimers),
	}
}

func (c *Collector) processQueryResult(
	spec querySpec,
	series []prometheus.MatrixSeries,
	windowStart, windowEnd time.Time,
	endUnix float64,
) ([]MetricEvidence, []MissingEvidenceItem) {
	items := make([]MetricEvidence, 0)
	missing := make([]MissingEvidenceItem, 0)
	stepSec := int64(c.step / time.Second)

	if spec.id == qDepOutcomes {
		byOutcome := make(map[string][]prometheus.MatrixSeries)
		for _, s := range series {
			if s.Labels["job"] != telemetry.OrderService || s.Labels["dependency"] != telemetry.PayDependency || s.Labels["operation"] != DependencyOperation {
				continue
			}
			outcome := strings.TrimSpace(s.Labels["outcome"])
			if outcome == "" {
				continue
			}
			byOutcome[outcome] = append(byOutcome[outcome], s)
		}

		// Record all known workload outcomes explicitly (present or missing).
		seen := make(map[string]bool)
		for _, outcome := range KnownDependencyOutcomes {
			seen[outcome] = true
			matched := byOutcome[outcome]
			if len(matched) == 0 {
				labels := map[string]string{
					"job":        telemetry.OrderService,
					"dependency": telemetry.PayDependency,
					"operation":  DependencyOperation,
					"outcome":    outcome,
				}
				items = append(items, MetricEvidence{
					CitationID: computeCitationID(SchemaVersionV1, spec.id, spec.metricName, labels, windowStart, windowEnd, stepSec),
					QueryID:    spec.id,
					PromQL:     spec.expr,
					Category:   spec.category,
					Service:    telemetry.OrderService,
					Dependency: telemetry.PayDependency,
					Operation:  DependencyOperation,
					Outcome:    outcome,
					Labels:     labels,
					Unit:       spec.unit,
					Status:     StatusMissing,
					Provenance: spec.provenance,
					Samples:    []SamplePoint{},
				})
				missing = append(missing, MissingEvidenceItem{
					Category: spec.category,
					Target:   telemetry.OrderService + "/" + outcome,
					Status:   StatusMissing,
					Detail:   "no Prometheus series present in window (absent counter series is NOT proven zero)",
				})
				continue
			}
			ev, miss := c.convertSeries(spec, matched, telemetry.OrderService, telemetry.PayDependency, DependencyOperation, outcome, validateNonNegative, windowStart, windowEnd, endUnix)
			items = append(items, ev)
			if miss != nil {
				missing = append(missing, *miss)
			}
		}

		// Preserve any unexpected future outcome labels emitted by workloads rather than dropping them silently.
		extraOutcomes := make([]string, 0)
		for outcome := range byOutcome {
			if !seen[outcome] {
				extraOutcomes = append(extraOutcomes, outcome)
			}
		}
		sort.Strings(extraOutcomes)
		for _, outcome := range extraOutcomes {
			ev, miss := c.convertSeries(spec, byOutcome[outcome], telemetry.OrderService, telemetry.PayDependency, DependencyOperation, outcome, validateNonNegative, windowStart, windowEnd, endUnix)
			items = append(items, ev)
			if miss != nil {
				missing = append(missing, *miss)
			}
		}
		return items, missing
	}

	if spec.id == qDepLatP95 {
		var matched []prometheus.MatrixSeries
		for _, s := range series {
			if s.Labels["job"] == telemetry.OrderService && s.Labels["dependency"] == telemetry.PayDependency && s.Labels["operation"] == DependencyOperation {
				matched = append(matched, s)
			}
		}
		if len(matched) == 0 {
			labels := map[string]string{
				"job":        telemetry.OrderService,
				"dependency": telemetry.PayDependency,
				"operation":  DependencyOperation,
			}
			items = append(items, MetricEvidence{
				CitationID: computeCitationID(SchemaVersionV1, spec.id, spec.metricName, labels, windowStart, windowEnd, stepSec),
				QueryID:    spec.id,
				PromQL:     spec.expr,
				Category:   spec.category,
				Service:    telemetry.OrderService,
				Dependency: telemetry.PayDependency,
				Operation:  DependencyOperation,
				Labels:     labels,
				Unit:       spec.unit,
				Status:     StatusMissing,
				Provenance: spec.provenance,
				Samples:    []SamplePoint{},
			})
			missing = append(missing, MissingEvidenceItem{
				Category: spec.category,
				Target:   telemetry.OrderService + "->" + telemetry.PayDependency,
				Status:   StatusMissing,
				Detail:   "no dependency latency series present in window",
			})
			return items, missing
		}
		ev, miss := c.convertSeries(spec, matched, telemetry.OrderService, telemetry.PayDependency, DependencyOperation, "", validateNonNegative, windowStart, windowEnd, endUnix)
		items = append(items, ev)
		if miss != nil {
			missing = append(missing, *miss)
		}
		return items, missing
	}

	// Per-service queries (availability, request_rate, error_ratio_5xx, http_p95_latency).
	byJob := make(map[string][]prometheus.MatrixSeries)
	for _, s := range series {
		job := strings.TrimSpace(s.Labels["job"])
		if !c.serviceSet[job] {
			continue
		}
		byJob[job] = append(byJob[job], s)
	}

	validator := validateNonNegative
	switch spec.id {
	case qAvailability:
		validator = validateAvailability
	case qErrorRatio:
		validator = validateRatio
	}

	for _, svc := range c.services {
		matched := byJob[svc]
		if len(matched) == 0 {
			labels := map[string]string{"job": svc}
			items = append(items, MetricEvidence{
				CitationID: computeCitationID(SchemaVersionV1, spec.id, spec.metricName, labels, windowStart, windowEnd, stepSec),
				QueryID:    spec.id,
				PromQL:     spec.expr,
				Category:   spec.category,
				Service:    svc,
				Labels:     labels,
				Unit:       spec.unit,
				Status:     StatusMissing,
				Provenance: spec.provenance,
				Samples:    []SamplePoint{},
			})
			missing = append(missing, MissingEvidenceItem{
				Category: spec.category,
				Target:   svc,
				Status:   StatusMissing,
				Detail:   "no Prometheus series present in window (missing is NOT treated as zero or healthy)",
			})
			continue
		}
		ev, miss := c.convertSeries(spec, matched, svc, "", "", "", validator, windowStart, windowEnd, endUnix)
		items = append(items, ev)
		if miss != nil {
			missing = append(missing, *miss)
		}
	}

	return items, missing
}

func (c *Collector) convertSeries(
	spec querySpec,
	matched []prometheus.MatrixSeries,
	service, dep, op, outcome string,
	validate func(float64) error,
	windowStart, windowEnd time.Time,
	endUnix float64,
) (MetricEvidence, *MissingEvidenceItem) {
	stepSec := int64(c.step / time.Second)
	target := service
	if dep != "" {
		target = service + "->" + dep
	}
	if outcome != "" {
		target = service + "/" + outcome
	}

	if len(matched) > 1 {
		labels := cloneLabels(matched[0].Labels)
		msg := fmt.Sprintf("expected 1 series for %s, got %d", target, len(matched))
		return MetricEvidence{
			CitationID: computeCitationID(SchemaVersionV1, spec.id, spec.metricName, labels, windowStart, windowEnd, stepSec),
			QueryID:    spec.id,
			PromQL:     spec.expr,
			Category:   spec.category,
			Service:    service,
			Dependency: dep,
			Operation:  op,
			Outcome:    outcome,
			Labels:     labels,
			Unit:       spec.unit,
			Status:     StatusAmbiguous,
			Provenance: spec.provenance,
			Samples:    []SamplePoint{},
			Error:      msg,
		}, &MissingEvidenceItem{
			Category: spec.category,
			Target:   target,
			Status:   StatusAmbiguous,
			Detail:   msg,
		}
	}

	s := matched[0]
	labels := cloneLabels(s.Labels)
	citID := computeCitationID(SchemaVersionV1, spec.id, spec.metricName, labels, windowStart, windowEnd, stepSec)

	points := make([]SamplePoint, 0, len(s.Samples))
	var (
		validCount, nonFiniteCount, invalidDomainCount int
		minVal, maxVal, sumVal                         float64
		firstVal, lastVal                              float64
		firstTS, lastTS                                time.Time
		truncatedSamples                               bool
	)

	for _, raw := range s.Samples {
		// Prevent future-data leakage strictly past the episode confirmation anchor.
		if raw.Timestamp > endUnix {
			continue
		}
		if len(points) >= c.maxSamplesPerSeries {
			truncatedSamples = true
			break
		}
		ts := floatToUTCTime(raw.Timestamp)
		if !raw.IsFinite() {
			nonFiniteCount++
			points = append(points, SamplePoint{
				Timestamp: ts,
				RawValue:  raw.RawValue,
				Quality:   string(StatusNonFinite),
			})
			continue
		}
		if err := validate(raw.Value); err != nil {
			invalidDomainCount++
			v := raw.Value
			points = append(points, SamplePoint{
				Timestamp: ts,
				Value:     &v,
				RawValue:  raw.RawValue,
				Quality:   string(StatusInvalidDomain),
			})
			continue
		}

		v := raw.Value
		if validCount == 0 {
			minVal, maxVal, firstVal, firstTS = v, v, v, ts
		} else {
			if v < minVal {
				minVal = v
			}
			if v > maxVal {
				maxVal = v
			}
		}
		lastVal, lastTS = v, ts
		sumVal += v
		validCount++
		points = append(points, SamplePoint{
			Timestamp: ts,
			Value:     &v,
			RawValue:  raw.RawValue,
			Quality:   string(StatusValid),
		})
	}

	ev := MetricEvidence{
		CitationID: citID,
		QueryID:    spec.id,
		PromQL:     spec.expr,
		Category:   spec.category,
		Service:    service,
		Dependency: dep,
		Operation:  op,
		Outcome:    outcome,
		Labels:     labels,
		Unit:       spec.unit,
		Provenance: spec.provenance,
		Samples:    points,
	}

	var miss *MissingEvidenceItem
	switch {
	case len(points) == 0:
		ev.Status = StatusMissing
		miss = &MissingEvidenceItem{
			Category: spec.category,
			Target:   target,
			Status:   StatusMissing,
			Detail:   "no samples at or before window.end cutoff",
		}
	case validCount == 0 && nonFiniteCount > 0 && invalidDomainCount == 0:
		ev.Status = StatusNonFinite
		miss = &MissingEvidenceItem{
			Category: spec.category,
			Target:   target,
			Status:   StatusNonFinite,
			Detail:   "all samples in window were non-finite (NaN/+Inf/-Inf)",
		}
	case validCount == 0 && invalidDomainCount > 0:
		ev.Status = StatusInvalidDomain
		miss = &MissingEvidenceItem{
			Category: spec.category,
			Target:   target,
			Status:   StatusInvalidDomain,
			Detail:   "all samples in window failed domain validation",
		}
	default:
		ev.Summary = &SeriesSummary{
			SampleCount:        len(points),
			ValidCount:         validCount,
			NonFiniteCount:     nonFiniteCount,
			InvalidDomainCount: invalidDomainCount,
			Min:                minVal,
			Max:                maxVal,
			Mean:               sumVal / float64(validCount),
			FirstValue:         firstVal,
			LastValue:          lastVal,
			FirstTimestamp:     firstTS,
			LastTimestamp:      lastTS,
		}
		if nonFiniteCount > 0 || invalidDomainCount > 0 || truncatedSamples {
			ev.Status = StatusPartial
			detail := fmt.Sprintf("%d valid, %d non-finite, %d invalid-domain samples", validCount, nonFiniteCount, invalidDomainCount)
			if truncatedSamples {
				detail += " (truncated at max_samples_per_series)"
			}
			miss = &MissingEvidenceItem{
				Category: spec.category,
				Target:   target,
				Status:   StatusPartial,
				Detail:   detail,
			}
		} else {
			ev.Status = StatusValid
		}
	}

	return ev, miss
}

func (c *Collector) buildTopology() Topology {
	edges := []TopologyEdge{}
	if c.serviceSet[telemetry.OrderService] && c.serviceSet[telemetry.PaymentService] {
		edges = append(edges, TopologyEdge{
			FromService:  telemetry.OrderService,
			ToService:    telemetry.PaymentService,
			Dependency:   telemetry.PayDependency,
			Operation:    DependencyOperation,
			Protocol:     "http_json",
			RelationType: "configured_dependency",
		})
	}
	return Topology{
		Source:   "static_configuration",
		Services: slices.Clone(c.services),
		Edges:    edges,
	}
}

func computeSnapshotID(schemaVersion, incidentID, openingEventID string, start, end time.Time, stepSeconds int64) string {
	canon := encodeCanonical(
		schemaVersion,
		incidentID,
		openingEventID,
		start.UTC().Format(time.RFC3339Nano),
		end.UTC().Format(time.RFC3339Nano),
		fmt.Sprintf("%d", stepSeconds),
	)
	sum := sha256.Sum256([]byte(canon))
	return "evid-" + hex.EncodeToString(sum[:])
}

func computeCitationID(schemaVersion, queryID, metricName string, labels map[string]string, start, end time.Time, stepSeconds int64) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := []string{schemaVersion, queryID, metricName}
	for _, k := range keys {
		parts = append(parts, k, labels[k])
	}
	parts = append(parts,
		start.UTC().Format(time.RFC3339Nano),
		end.UTC().Format(time.RFC3339Nano),
		fmt.Sprintf("%d", stepSeconds),
	)
	sum := sha256.Sum256([]byte(encodeCanonical(parts...)))
	return "cit-" + hex.EncodeToString(sum[:])
}

func encodeCanonical(fields ...string) string {
	var b strings.Builder
	for _, f := range fields {
		fmt.Fprintf(&b, "%d:%s,", len(f), f)
	}
	return b.String()
}

func cloneLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func floatToUTCTime(epochSec float64) time.Time {
	sec, frac := math.Modf(epochSec)
	nsec := int64(math.Round(frac * 1e9))
	return time.Unix(int64(sec), nsec).UTC()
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

func sanitizeEventPayload(eventType string, raw json.RawMessage) json.RawMessage {
	var allowed map[string]bool
	switch eventType {
	case "anomaly_opened", "anomaly_cleared":
		allowed = allowedAnomalyPayloadFields
	case "lifecycle_transition":
		allowed = allowedTransitionPayloadFields
	case "investigation_created", "investigation_claimed", "investigation_completed",
		"investigation_insufficient_evidence", "investigation_failed",
		"investigation_timed_out", "investigation_uncertain":
		allowed = allowedInvestigationPayloadFields
	case "dispatch_enqueued", "dispatch_suppressed", "dispatch_claimed",
		"dispatch_dispatched", "dispatch_failed", "dispatch_uncertain":
		allowed = allowedDispatchPayloadFields
	case "recovery_authorized", "recovery_denied", "recovery_approval_required",
		"recovery_capability_unavailable", "recovery_authorization_expired",
		"recovery_execution_claimed", "recovery_execution_completed",
		"recovery_execution_failed", "recovery_execution_uncertain",
		"recovery_verification_started", "recovery_verification_completed",
		"recovery_verification_failed":
		allowed = allowedRecoveryPayloadFields
	default:
		return json.RawMessage(`{}`)
	}

	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return json.RawMessage(`{}`)
	}
	filtered := make(map[string]any, len(decoded))
	for k, v := range decoded {
		if allowed[k] {
			filtered[k] = v
		}
	}
	out, err := json.Marshal(filtered)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

func mapStorageErr(op string, err error) error {
	switch {
	case errors.Is(err, postgres.ErrNotFound):
		return fmt.Errorf("%w: %s", ErrNotFound, op)
	case errors.Is(err, postgres.ErrInvalidInput):
		return fmt.Errorf("%w: %s", ErrInvalidInput, op)
	case errors.Is(err, postgres.ErrStorageUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %s: %v", ErrStorageUnavailable, op, err)
	default:
		return fmt.Errorf("%s: %w", op, err)
	}
}
