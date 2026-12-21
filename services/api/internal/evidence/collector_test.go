package evidence

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type fakeIncidentStore struct {
	incidents map[string]incident.Incident
	lookups   map[string]postgres.EventLookup
	events    map[string][]postgres.AuditEvent
	err       error
}

func (f *fakeIncidentStore) GetIncident(_ context.Context, incidentID string) (incident.Incident, error) {
	if f.err != nil {
		return incident.Incident{}, f.err
	}
	inc, ok := f.incidents[incidentID]
	if !ok {
		return incident.Incident{}, postgres.ErrNotFound
	}
	return inc, nil
}

func (f *fakeIncidentStore) LookupAnomalyEvent(_ context.Context, eventID string) (postgres.EventLookup, bool, error) {
	if f.err != nil {
		return postgres.EventLookup{}, false, f.err
	}
	lk, ok := f.lookups[eventID]
	return lk, ok, nil
}

func (f *fakeIncidentStore) ListIncidentEvents(_ context.Context, incidentID string, limit int, cursor string) (postgres.ListEventsPage, error) {
	if f.err != nil {
		return postgres.ListEventsPage{}, f.err
	}
	if _, ok := f.incidents[incidentID]; !ok {
		return postgres.ListEventsPage{}, postgres.ErrNotFound
	}
	all := f.events[incidentID]
	startIdx := 0
	if cursor != "" {
		cur, err := postgres.DecodeCursor(cursor)
		if err != nil {
			return postgres.ListEventsPage{}, err
		}
		for i, ev := range all {
			if ev.RecordedAt.After(cur.Timestamp) || (ev.RecordedAt.Equal(cur.Timestamp) && ev.EventID > cur.ID) {
				startIdx = i
				break
			}
			startIdx = len(all)
		}
	}
	endIdx := startIdx + limit
	var next string
	if endIdx < len(all) {
		last := all[endIdx-1]
		next = postgres.EncodeCursor(last.RecordedAt, last.EventID)
	} else {
		endIdx = len(all)
	}
	return postgres.ListEventsPage{Items: all[startIdx:endIdx], Limit: limit, NextCursor: next}, nil
}

type fakeRangeQuerier struct {
	mu          sync.Mutex
	fn          func(ctx context.Context, promQL string, start, end time.Time, step time.Duration) (prometheus.RangeResult, error)
	calls       int
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
}

func (f *fakeRangeQuerier) QueryRange(ctx context.Context, promQL string, start, end time.Time, step time.Duration) (prometheus.RangeResult, error) {
	cur := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for {
		prev := f.maxInFlight.Load()
		if cur <= prev || f.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	f.mu.Lock()
	f.calls++
	fn := f.fn
	f.mu.Unlock()
	return fn(ctx, promQL, start, end, step)
}

func mustEvent(t *testing.T, evType detection.EventType, rule detection.RuleID, unit string, first, confirmed time.Time, obs, thresh float64, reason string) incident.AnomalyEvent {
	t.Helper()
	o := obs
	ev, err := incident.FromTransitionEvent(detection.TransitionEvent{
		Type:             evType,
		Service:          telemetry.OrderService,
		RuleID:           rule,
		FirstObservedAt:  first,
		ConfirmedAt:      confirmed,
		Observed:         &o,
		Threshold:        thresh,
		Unit:             unit,
		ConsecutiveCount: 3,
		Reason:           reason,
		Message:          "reconstructed fixture event",
	})
	if err != nil {
		t.Fatalf("FromTransitionEvent: %v", err)
	}
	return ev
}

func buildExp013And014Store(t *testing.T) (*fakeIncidentStore, incident.AnomalyEvent, incident.AnomalyEvent, incident.AnomalyEvent) {
	t.Helper()
	incID := "inc-ceecf6d702b7435874fe2769cdadbaa2"

	// Reconstructed Exp 013 (timeout) and Exp 014 (latency-only) episodes on the same incident.
	e13LatOpen := mustEvent(t, detection.EventAnomalyOpened, detection.RuleHighLatencyP95, telemetry.UnitSeconds,
		time.Date(2026, 12, 20, 19, 12, 8, 420156635, time.UTC),
		time.Date(2026, 12, 20, 19, 12, 18, 365982643, time.UTC),
		2.063889, 0.5, "latency_threshold_exceeded")
	e13ErrOpen := mustEvent(t, detection.EventAnomalyOpened, detection.RuleHighErrorRatio5xx, telemetry.UnitRatio01,
		time.Date(2026, 12, 20, 19, 12, 18, 365982643, time.UTC),
		time.Date(2026, 12, 20, 19, 12, 28, 366253171, time.UTC),
		0.254902, 0.1, "error_ratio_threshold_exceeded")
	e13LatClear := mustEvent(t, detection.EventAnomalyCleared, detection.RuleHighLatencyP95, telemetry.UnitSeconds,
		time.Date(2026, 12, 20, 19, 14, 47, 931179203, time.UTC),
		time.Date(2026, 12, 20, 19, 14, 57, 929390308, time.UTC),
		0.002463, 0.3, "ok")
	e13ErrClear := mustEvent(t, detection.EventAnomalyCleared, detection.RuleHighErrorRatio5xx, telemetry.UnitRatio01,
		time.Date(2026, 12, 20, 19, 14, 47, 931179203, time.UTC),
		time.Date(2026, 12, 20, 19, 14, 57, 929390308, time.UTC),
		0, 0.05, "ok")
	e14LatOpen := mustEvent(t, detection.EventAnomalyOpened, detection.RuleHighLatencyP95, telemetry.UnitSeconds,
		time.Date(2026, 12, 21, 11, 3, 29, 630106097, time.UTC),
		time.Date(2026, 12, 21, 11, 3, 39, 629735974, time.UTC),
		1.351923, 0.5, "latency_threshold_exceeded")
	e14LatClear := mustEvent(t, detection.EventAnomalyCleared, detection.RuleHighLatencyP95, telemetry.UnitSeconds,
		time.Date(2026, 12, 21, 11, 7, 4, 626185107, time.UTC),
		time.Date(2026, 12, 21, 11, 7, 14, 624838091, time.UTC),
		0.002482, 0.3, "ok")

	store := &fakeIncidentStore{
		incidents: map[string]incident.Incident{
			incID: {
				SchemaVersion:   "1.0",
				IncidentID:      incID,
				Service:         telemetry.OrderService,
				Status:          incident.StatusOpen,
				OpenedAt:        e13LatOpen.ConfirmedAt,
				UpdatedAt:       e14LatClear.ConfirmedAt,
				TriggerEventIDs: []string{e13LatOpen.EventID, e13ErrOpen.EventID, e14LatOpen.EventID},
				Version:         6,
			},
		},
		lookups: make(map[string]postgres.EventLookup),
		events:  make(map[string][]postgres.AuditEvent),
	}

	for _, ev := range []incident.AnomalyEvent{e13LatOpen, e13ErrOpen, e13LatClear, e13ErrClear, e14LatOpen, e14LatClear} {
		raw, _ := json.Marshal(ev)
		id := ev.EventID
		store.lookups[id] = postgres.EventLookup{
			IncidentID:           incID,
			EventID:              id,
			EventType:            string(ev.Type),
			SourceAnomalyEventID: id,
			Payload:              raw,
		}
		store.events[incID] = append(store.events[incID], postgres.AuditEvent{
			EventID:              id,
			IncidentID:           incID,
			EventType:            string(ev.Type),
			SourceAnomalyEventID: &id,
			RecordedAt:           ev.ConfirmedAt.Truncate(time.Microsecond), // mimic PG TIMESTAMPTZ microsecond rounding
			Payload:              raw,
		})
	}
	return store, e13ErrOpen, e14LatOpen, e13ErrClear
}

func TestCollectEpisodeSeparationAndFutureLeakageExclusion(t *testing.T) {
	store, e13ErrOpen, e14LatOpen, _ := buildExp013And014Store(t)
	incID := "inc-ceecf6d702b7435874fe2769cdadbaa2"

	fixedNow := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	q := &fakeRangeQuerier{fn: func(_ context.Context, promQL string, start, end time.Time, _ time.Duration) (prometheus.RangeResult, error) {
		tStart := float64(start.UnixNano()) / 1e9
		tEnd := float64(end.UnixNano()) / 1e9
		tFuture := float64(end.Add(5*time.Second).UnixNano()) / 1e9 // MUST be dropped by collector!

		isExp013 := end.Equal(e13ErrOpen.ConfirmedAt)
		switch {
		case strings.HasPrefix(promQL, "up{"):
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service"}, Samples: []prometheus.Sample{{Timestamp: tStart, Value: 1, RawValue: "1"}, {Timestamp: tEnd, Value: 1, RawValue: "1"}, {Timestamp: tFuture, Value: 0, RawValue: "0"}}},
				{Labels: map[string]string{"job": "payment-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 1, RawValue: "1"}}},
			}}, nil
		case strings.Contains(promQL, "dependency_requests_total"):
			series := []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service", "dependency": "payment-service", "operation": "create_payment", "outcome": "success"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 0.9, RawValue: "0.9"}}},
			}
			if isExp013 {
				series = append(series, prometheus.MatrixSeries{
					Labels:  map[string]string{"job": "order-service", "dependency": "payment-service", "operation": "create_payment", "outcome": "timeout"},
					Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 0.25, RawValue: "0.25"}, {Timestamp: tFuture, Value: 99, RawValue: "99"}},
				})
			}
			return prometheus.RangeResult{ResultType: "matrix", Series: series}, nil
		case strings.Contains(promQL, "code=~\"5..\""):
			errVal, errRaw := 0.0, "0"
			if isExp013 {
				errVal, errRaw = 0.255, "0.255"
			}
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: errVal, RawValue: errRaw}}},
			}}, nil
		case strings.Contains(promQL, "dependency_request_duration_seconds_bucket"):
			latVal, latRaw := 1.475, "1.475"
			if isExp013 {
				latVal, latRaw = 2.095, "2.095"
			}
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service", "dependency": "payment-service", "operation": "create_payment"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: latVal, RawValue: latRaw}}},
			}}, nil
		case strings.Contains(promQL, "http_request_duration_seconds_bucket"):
			latVal, latRaw := 1.475, "1.475"
			if isExp013 {
				latVal, latRaw = 2.095, "2.095"
			}
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: latVal, RawValue: latRaw}}},
				{Labels: map[string]string{"job": "payment-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 0.00095, RawValue: "0.00095"}}},
			}}, nil
		default:
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 1.4, RawValue: "1.4"}}},
				{Labels: map[string]string{"job": "payment-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 1.4, RawValue: "1.4"}}},
			}}, nil
		}
	}}

	col, err := NewCollector(store, q, Config{Now: func() time.Time { return fixedNow }})
	if err != nil {
		t.Fatalf("NewCollector: %v", err)
	}

	// Collect Exp 013 timeout episode snapshot.
	snap13, err := col.Collect(context.Background(), incID, e13ErrOpen.EventID)
	if err != nil {
		t.Fatalf("Collect Exp013: %v", err)
	}
	if snap13.CoverageStatus != CoverageComplete {
		t.Fatalf("snap13 coverage = %s, want complete", snap13.CoverageStatus)
	}
	if snap13.IncidentContext.CurrentMetadata.IsHistoricalSnapshot {
		t.Fatal("current_metadata.is_historical_snapshot must be false")
	}
	// Only the two Exp 013 opening events occurred <= e13ErrOpen.ConfirmedAt (no clears, no Exp 014 events).
	if len(snap13.Events.Items) != 2 {
		t.Fatalf("snap13 events count = %d, want 2 (no future events)", len(snap13.Events.Items))
	}
	for _, ev := range snap13.Events.Items {
		if ev.EventType == "anomaly_cleared" {
			t.Fatalf("future clearing event leaked into snap13: %s", ev.EventID)
		}
	}

	// Future Prometheus sample MUST have been excluded.
	var found13Timeout bool
	for _, me := range snap13.MetricEvidence {
		if me.QueryID == qDepOutcomes && me.Outcome == "timeout" {
			found13Timeout = true
			if me.Status != StatusValid || me.Summary == nil || me.Summary.Max != 0.25 {
				t.Fatalf("snap13 timeout evidence unexpected (future sample leaked?): %+v", me)
			}
		}
		if me.QueryID == qAvailability && me.Service == "order-service" {
			if me.Provenance != ProvenanceObservedFact || me.Summary == nil || me.Summary.Min != 1 {
				t.Fatalf("snap13 availability unexpected (future 0 leaked?): %+v", me)
			}
		}
	}
	if !found13Timeout {
		t.Fatal("expected timeout metric evidence in snap13")
	}

	// Collect Exp 014 latency-only episode snapshot on the SAME incident.
	snap14, err := col.Collect(context.Background(), incID, e14LatOpen.EventID)
	if err != nil {
		t.Fatalf("Collect Exp014: %v", err)
	}
	if snap14.SnapshotID == snap13.SnapshotID {
		t.Fatal("distinct episodes must produce distinct snapshot IDs")
	}
	if len(snap14.Events.Items) != 1 {
		t.Fatalf("snap14 in-window events count = %d, want 1 (Exp014 open only)", len(snap14.Events.Items))
	}
	if len(snap14.Events.PriorBackgroundEvents) != 4 {
		t.Fatalf("snap14 prior_background_events count = %d, want 4 (prior Exp013 episode)", len(snap14.Events.PriorBackgroundEvents))
	}
	for _, me := range snap14.MetricEvidence {
		if me.QueryID == qDepOutcomes && me.Outcome == "timeout" {
			if me.Status != StatusMissing {
				t.Fatalf("snap14 timeout should be missing (distinct from Exp013), got %s", me.Status)
			}
		}
		if me.QueryID == qErrorRatio && me.Service == "order-service" {
			if me.Status != StatusValid || me.Summary == nil || me.Summary.Max != 0 {
				t.Fatalf("snap14 error ratio should be 0, got %+v", me)
			}
		}
	}

	// Verify deferred raw_logs entry and no Toxiproxy leakage in serialized JSON.
	rawJSON, err := json.Marshal(snap13)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(strings.ToLower(string(rawJSON)), "fault-inject.sh") || strings.Contains(strings.ToLower(string(rawJSON)), "/proxies") || strings.Contains(strings.ToLower(string(rawJSON)), "8474") {
		t.Fatalf("snapshot leaked fault-injection shortcut: %s", string(rawJSON))
	}
	var hasDeferredLogs bool
	for _, m := range snap13.MissingEvidence {
		if m.Category == "raw_logs" && m.Status == StatusDeferred {
			hasDeferredLogs = true
		}
	}
	if !hasDeferredLogs {
		t.Fatal("expected deferred raw_logs entry in missing_evidence")
	}

	// Citation ID and Snapshot ID stability across re-collection at a later wall clock time.
	colLater, _ := NewCollector(store, q, Config{Now: func() time.Time { return fixedNow.Add(time.Hour) }})
	snap13Again, err := colLater.Collect(context.Background(), incID, e13ErrOpen.EventID)
	if err != nil {
		t.Fatalf("Collect again: %v", err)
	}
	if snap13Again.SnapshotID != snap13.SnapshotID {
		t.Fatal("snapshot_id must be deterministic across collection times")
	}
	for i := range snap13.MetricEvidence {
		if snap13.MetricEvidence[i].CitationID != snap13Again.MetricEvidence[i].CitationID {
			t.Fatalf("citation_id changed across re-collection at index %d", i)
		}
	}
}

func TestCollectMissingNonFinitePartialUnavailableAndConcurrency(t *testing.T) {
	store, e13ErrOpen, _, e13ErrClear := buildExp013And014Store(t)
	incID := "inc-ceecf6d702b7435874fe2769cdadbaa2"

	// Non-matching / clearing event IDs rejected.
	qOK := &fakeRangeQuerier{fn: func(_ context.Context, _ string, _ time.Time, _ time.Time, _ time.Duration) (prometheus.RangeResult, error) {
		return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{}}, nil
	}}
	col, _ := NewCollector(store, qOK, Config{MaxConcurrency: 2})
	if _, err := col.Collect(context.Background(), incID, e13ErrClear.EventID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clearing event as opening: got %v, want ErrNotFound", err)
	}
	if _, err := col.Collect(context.Background(), "inc-0000000000000000", e13ErrOpen.EventID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched incident: got %v, want ErrNotFound", err)
	}
	if _, err := col.Collect(context.Background(), incID, "bad-id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad event id: got %v, want ErrInvalidInput", err)
	}

	// Partial query failure + non-finite + invalid domain + unexpected outcome label.
	qPartial := &fakeRangeQuerier{fn: func(_ context.Context, promQL string, _ time.Time, end time.Time, _ time.Duration) (prometheus.RangeResult, error) {
		tEnd := float64(end.UnixNano()) / 1e9
		time.Sleep(15 * time.Millisecond)
		switch {
		case strings.HasPrefix(promQL, "up{"):
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 2, RawValue: "2"}}},
			}}, nil
		case strings.Contains(promQL, "http_request_duration_seconds_bucket"):
			return prometheus.RangeResult{}, prometheus.ErrTimeout
		case strings.Contains(promQL, "dependency_requests_total"):
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service", "dependency": "payment-service", "operation": "create_payment", "outcome": "custom_future_outcome"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: 0.5, RawValue: "0.5"}}},
			}}, nil
		case strings.Contains(promQL, "code=~\"5..\""):
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{
				{Labels: map[string]string{"job": "order-service"}, Samples: []prometheus.Sample{{Timestamp: tEnd, Value: jsonNaN(), RawValue: "NaN"}}},
			}}, nil
		default:
			return prometheus.RangeResult{ResultType: "matrix", Series: []prometheus.MatrixSeries{}}, nil
		}
	}}
	colPartial, _ := NewCollector(store, qPartial, Config{MaxConcurrency: 2})
	snap, err := colPartial.Collect(context.Background(), incID, e13ErrOpen.EventID)
	if err != nil {
		t.Fatalf("partial Collect: %v", err)
	}
	if snap.CoverageStatus != CoveragePartial {
		t.Fatalf("coverage = %s, want partial", snap.CoverageStatus)
	}
	if qPartial.maxInFlight.Load() > 2 {
		t.Fatalf("maxInFlight=%d exceeded cap 2", qPartial.maxInFlight.Load())
	}

	var sawInvalidAvail, sawNonFiniteErr, sawCustomOutcome bool
	for _, me := range snap.MetricEvidence {
		if me.QueryID == qAvailability && me.Service == "order-service" && me.Status == StatusInvalidDomain {
			sawInvalidAvail = true
		}
		if me.QueryID == qErrorRatio && me.Service == "order-service" && me.Status == StatusNonFinite {
			sawNonFiniteErr = true
		}
		if me.QueryID == qDepOutcomes && me.Outcome == "custom_future_outcome" && me.Status == StatusValid {
			sawCustomOutcome = true
		}
	}
	if !sawInvalidAvail || !sawNonFiniteErr || !sawCustomOutcome {
		t.Fatalf("flags invalidAvail=%v nonFiniteErr=%v customOutcome=%v", sawInvalidAvail, sawNonFiniteErr, sawCustomOutcome)
	}

	// Total Prometheus outage -> coverage_status == unavailable.
	qDown := &fakeRangeQuerier{fn: func(_ context.Context, _ string, _ time.Time, _ time.Time, _ time.Duration) (prometheus.RangeResult, error) {
		return prometheus.RangeResult{}, prometheus.ErrTransport
	}}
	colDown, _ := NewCollector(store, qDown, Config{})
	snapDown, err := colDown.Collect(context.Background(), incID, e13ErrOpen.EventID)
	if err != nil {
		t.Fatalf("unavailable Collect: %v", err)
	}
	if snapDown.CoverageStatus != CoverageUnavailable || len(snapDown.QueryErrors) != 6 {
		t.Fatalf("snapDown coverage=%s errors=%d, want unavailable/6", snapDown.CoverageStatus, len(snapDown.QueryErrors))
	}

	// Canceled context before DB lookup.
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	store.err = context.Canceled
	if _, err := col.Collect(cCtx, incID, e13ErrOpen.EventID); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("canceled Collect: got %v, want ErrStorageUnavailable", err)
	}
}

func jsonNaN() float64 {
	var zero float64
	return zero / zero
}
