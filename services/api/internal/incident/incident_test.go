package incident

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func floatPtr(v float64) *float64 { return &v }

func mustParseUTC(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("parse timestamp %q: %v", s, err)
	}
	return ts.UTC()
}

// Reconstructed historical fixture from Experiment 011 (EV-020, 2026-12-20 UTC).
// Values match evidence/experiment-011/chaospilot-api.log; message prose is reconstructed.
func exp011LatencyOpenedFixture(t *testing.T) detection.TransitionEvent {
	t.Helper()
	return detection.TransitionEvent{
		Type:             detection.EventAnomalyOpened,
		Service:          telemetry.OrderService,
		RuleID:           detection.RuleHighLatencyP95,
		FirstObservedAt:  mustParseUTC(t, "2026-12-20T17:26:37.680935796Z"),
		ConfirmedAt:      mustParseUTC(t, "2026-12-20T17:26:47.681619436Z"),
		Observed:         floatPtr(2.0695),
		Threshold:        0.5,
		Unit:             telemetry.UnitSeconds,
		ConsecutiveCount: 3,
		Reason:           detection.ReasonLatencyThresholdExceeded,
		Message:          "reconstructed Exp 011 fixture: p95 latency exceeded 0.5s",
	}
}

// Reconstructed historical fixture from Experiment 011 (EV-020, 2026-12-20 UTC).
func exp011ErrorOpenedFixture(t *testing.T) detection.TransitionEvent {
	t.Helper()
	return detection.TransitionEvent{
		Type:             detection.EventAnomalyOpened,
		Service:          telemetry.OrderService,
		RuleID:           detection.RuleHighErrorRatio5xx,
		FirstObservedAt:  mustParseUTC(t, "2026-12-20T17:26:42.68179189Z"),
		ConfirmedAt:      mustParseUTC(t, "2026-12-20T17:26:52.683511726Z"),
		Observed:         floatPtr(0.22994578348237515),
		Threshold:        0.10,
		Unit:             telemetry.UnitRatio01,
		ConsecutiveCount: 3,
		Reason:           detection.ReasonErrorRatioThresholdExceeded,
		Message:          "reconstructed Exp 011 fixture: 5xx error ratio exceeded 0.10",
	}
}

// Reconstructed historical fixture from Experiment 010 (EV-019, 2026-12-20 UTC).
func exp010LatencyClearedFixture(t *testing.T) detection.TransitionEvent {
	t.Helper()
	return detection.TransitionEvent{
		Type:             detection.EventAnomalyCleared,
		Service:          telemetry.OrderService,
		RuleID:           detection.RuleHighLatencyP95,
		FirstObservedAt:  mustParseUTC(t, "2026-12-20T17:14:06.160441748Z"),
		ConfirmedAt:      mustParseUTC(t, "2026-12-20T17:14:16.010513382Z"),
		Observed:         floatPtr(0.0024543478260869566),
		Threshold:        0.3,
		Unit:             telemetry.UnitSeconds,
		ConsecutiveCount: 3,
		Reason:           detection.ReasonOK,
		Message:          "reconstructed Exp 010 fixture: p95 latency recovered",
	}
}

func TestFromTransitionEventAndSerializationRoundTrip(t *testing.T) {
	src := exp011LatencyOpenedFixture(t)
	ev, err := FromTransitionEvent(src)
	if err != nil {
		t.Fatalf("FromTransitionEvent failed: %v", err)
	}
	if ev.SchemaVersion != SchemaVersionV1 {
		t.Fatalf("schema_version = %q, want %q", ev.SchemaVersion, SchemaVersionV1)
	}
	if !strings.HasPrefix(ev.EventID, "anom-") || len(ev.EventID) != 69 {
		t.Fatalf("unexpected event_id format: %q", ev.EventID)
	}
	// Mutating caller pointer must not affect adapted event.
	*src.Observed = 999.0
	if ev.Observed == nil || *ev.Observed != 2.0695 {
		t.Fatalf("observed pointer aliased source: got %v", ev.Observed)
	}

	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	decoded, err := DecodeAnomalyEvent(raw)
	if err != nil {
		t.Fatalf("DecodeAnomalyEvent failed: %v", err)
	}
	if !reflect.DeepEqual(ev, decoded) {
		t.Fatalf("round-trip mismatch:\n got: %+v\nwant: %+v", decoded, ev)
	}
}

func TestDeterministicEventIdentityAndEpisodeSeparation(t *testing.T) {
	base := exp011LatencyOpenedFixture(t)
	ev1, err := FromTransitionEvent(base)
	if err != nil {
		t.Fatalf("ev1: %v", err)
	}

	// Reprocessing identical source transition yields identical EventID.
	ev2, err := FromTransitionEvent(base)
	if err != nil {
		t.Fatalf("ev2: %v", err)
	}
	if ev1.EventID != ev2.EventID {
		t.Fatalf("reprocessed event IDs differ: %s != %s", ev1.EventID, ev2.EventID)
	}

	// Equivalent instants in a non-UTC offset normalize to the exact same EventID.
	ist := time.FixedZone("IST", 5*3600+30*60)
	tzVariant := base
	tzVariant.FirstObservedAt = base.FirstObservedAt.In(ist)
	tzVariant.ConfirmedAt = base.ConfirmedAt.In(ist)
	evTZ, err := FromTransitionEvent(tzVariant)
	if err != nil {
		t.Fatalf("evTZ: %v", err)
	}
	if ev1.EventID != evTZ.EventID {
		t.Fatalf("timezone-normalized event IDs differ: %s != %s", ev1.EventID, evTZ.EventID)
	}

	// Formatting/prose edits on Observed/Message do not fork the identity of the same transition.
	proseVariant := base
	proseVariant.Observed = floatPtr(2.06950001)
	proseVariant.Message = "reworded message"
	evProse, err := FromTransitionEvent(proseVariant)
	if err != nil {
		t.Fatalf("evProse: %v", err)
	}
	if ev1.EventID != evProse.EventID {
		t.Fatalf("prose/observed change forked identity: %s != %s", ev1.EventID, evProse.EventID)
	}

	// Distinct rule (Exp 011 error ratio) produces distinct EventID.
	errEv, err := FromTransitionEvent(exp011ErrorOpenedFixture(t))
	if err != nil {
		t.Fatalf("errEv: %v", err)
	}
	if ev1.EventID == errEv.EventID {
		t.Fatalf("distinct rules collided on event_id %s", ev1.EventID)
	}

	// Distinct anomaly episode on same (service, rule) produces distinct EventID.
	laterEpisode := base
	laterEpisode.FirstObservedAt = base.FirstObservedAt.Add(5 * time.Minute)
	laterEpisode.ConfirmedAt = base.ConfirmedAt.Add(5 * time.Minute)
	evLater, err := FromTransitionEvent(laterEpisode)
	if err != nil {
		t.Fatalf("evLater: %v", err)
	}
	if ev1.EventID == evLater.EventID {
		t.Fatalf("distinct episodes collided on event_id %s", ev1.EventID)
	}

	// Opening vs clearing event types produce distinct EventIDs even with identical timestamps.
	clearedSameTS := base
	clearedSameTS.Type = detection.EventAnomalyCleared
	clearedSameTS.Reason = detection.ReasonOK
	evCleared, err := FromTransitionEvent(clearedSameTS)
	if err != nil {
		t.Fatalf("evCleared: %v", err)
	}
	if ev1.EventID == evCleared.EventID {
		t.Fatalf("open vs clear collided on event_id %s", ev1.EventID)
	}
}

func TestFromTransitionEventValidationRejections(t *testing.T) {
	valid := exp011LatencyOpenedFixture(t)
	cases := []struct {
		name    string
		mutate  func(*detection.TransitionEvent)
		wantErr error
	}{
		{"zero first_observed_at", func(e *detection.TransitionEvent) { e.FirstObservedAt = time.Time{} }, ErrInvalidTimestamp},
		{"zero confirmed_at", func(e *detection.TransitionEvent) { e.ConfirmedAt = time.Time{} }, ErrInvalidTimestamp},
		{"confirmed before first", func(e *detection.TransitionEvent) { e.ConfirmedAt = e.FirstObservedAt.Add(-time.Second) }, ErrInvalidTimestamp},
		{"unknown event type", func(e *detection.TransitionEvent) { e.Type = "anomaly_flapped" }, ErrInvalidContract},
		{"unknown rule_id", func(e *detection.TransitionEvent) { e.RuleID = "cpu_spike" }, ErrInvalidContract},
		{"empty service", func(e *detection.TransitionEvent) { e.Service = "   " }, ErrInvalidContract},
		{"unit mismatch", func(e *detection.TransitionEvent) { e.Unit = telemetry.UnitRatio01 }, ErrInvalidContract},
		{"non-finite observed NaN", func(e *detection.TransitionEvent) { e.Observed = floatPtr(math.NaN()) }, ErrInvalidContract},
		{"non-finite observed Inf", func(e *detection.TransitionEvent) { e.Observed = floatPtr(math.Inf(1)) }, ErrInvalidContract},
		{"non-finite threshold", func(e *detection.TransitionEvent) { e.Threshold = math.Inf(-1) }, ErrInvalidContract},
		{"zero consecutive_count", func(e *detection.TransitionEvent) { e.ConsecutiveCount = 0 }, ErrInvalidContract},
		{"empty reason", func(e *detection.TransitionEvent) { e.Reason = "" }, ErrInvalidContract},
		{"oversized message", func(e *detection.TransitionEvent) { e.Message = strings.Repeat("x", maxMessageLen+1) }, ErrInvalidContract},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := valid
			tc.mutate(&ev)
			_, err := FromTransitionEvent(ev)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestStrictJSONDecodingRejectsMalformedAndTamperedPayloads(t *testing.T) {
	ev, err := FromTransitionEvent(exp011LatencyOpenedFixture(t))
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	validJSON, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	// Unknown field rejected.
	unknown := strings.TrimSuffix(string(validJSON), "}") + `,"extra":"nope"}`
	if _, err := DecodeAnomalyEvent([]byte(unknown)); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("unknown field: got %v, want ErrInvalidContract", err)
	}

	// Trailing JSON object rejected.
	trailing := string(validJSON) + `{}`
	if _, err := DecodeAnomalyEvent([]byte(trailing)); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("trailing data: got %v, want ErrInvalidContract", err)
	}

	// Wrong schema version rejected.
	badVer := strings.Replace(string(validJSON), `"schema_version":"1.0"`, `"schema_version":"2.0"`, 1)
	if _, err := DecodeAnomalyEvent([]byte(badVer)); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("bad version: got %v, want ErrInvalidContract", err)
	}

	// Tampered event_id rejected.
	tampered := strings.Replace(string(validJSON), ev.EventID, "anom-"+strings.Repeat("0", 64), 1)
	if _, err := DecodeAnomalyEvent([]byte(tampered)); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("tampered event_id: got %v, want ErrInvalidContract", err)
	}
}

func TestNewIncidentAndAnomalyClearedCannotOpenOrResolve(t *testing.T) {
	opened, err := FromTransitionEvent(exp011LatencyOpenedFixture(t))
	if err != nil {
		t.Fatalf("opened: %v", err)
	}
	cleared, err := FromTransitionEvent(exp010LatencyClearedFixture(t))
	if err != nil {
		t.Fatalf("cleared: %v", err)
	}

	// Invalid incident ID rejected.
	if _, err := NewIncident("bad-id", opened, opened.ConfirmedAt); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("bad incident_id: got %v, want ErrInvalidContract", err)
	}

	// anomaly_cleared cannot open an incident.
	if _, err := NewIncident("inc-exp010-001", cleared, cleared.ConfirmedAt); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("cleared trigger: got %v, want ErrInvalidContract", err)
	}

	// Valid OPEN incident.
	inc, err := NewIncident("inc-exp011-001", opened, opened.ConfirmedAt)
	if err != nil {
		t.Fatalf("NewIncident: %v", err)
	}
	if inc.Status != StatusOpen || inc.Version != 1 || inc.ResolvedAt != nil || inc.EscalatedAt != nil {
		t.Fatalf("unexpected initial incident state: %+v", inc)
	}

	// Direct OPEN -> RESOLVED is strictly rejected and does not mutate inc.
	snapshot := inc.Clone()
	if _, _, err := Transition(inc, StatusResolved, cleared.ConfirmedAt, cleared.Reason); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("OPEN->RESOLVED: got %v, want ErrInvalidTransition", err)
	}
	if !reflect.DeepEqual(inc, snapshot) {
		t.Fatalf("incident mutated after rejected OPEN->RESOLVED")
	}

	// JSON round-trip check.
	raw, err := json.Marshal(inc)
	if err != nil {
		t.Fatalf("marshal incident: %v", err)
	}
	decoded, err := DecodeIncident(raw)
	if err != nil {
		t.Fatalf("DecodeIncident: %v", err)
	}
	if !reflect.DeepEqual(inc, decoded) {
		t.Fatalf("incident round-trip mismatch:\n got: %+v\nwant: %+v", decoded, inc)
	}
}

func TestHappyPathFullLifecycle(t *testing.T) {
	opened, err := FromTransitionEvent(exp011LatencyOpenedFixture(t))
	if err != nil {
		t.Fatalf("opened: %v", err)
	}
	t0 := opened.ConfirmedAt
	inc, err := NewIncident("inc-exp011-happy", opened, t0)
	if err != nil {
		t.Fatalf("NewIncident: %v", err)
	}

	steps := []struct {
		to     Status
		offset time.Duration
		reason string
	}{
		{StatusInvestigating, 1 * time.Second, "investigation started"},
		{StatusRecoveryPending, 10 * time.Second, "proposal passed policy"},
		{StatusRecovering, 12 * time.Second, "recovery executing"},
		{StatusVerifying, 20 * time.Second, "post-action verification"},
		{StatusResolved, 80 * time.Second, "slo verified healthy"},
	}

	curr := inc
	for i, step := range steps {
		before := curr.Clone()
		at := t0.Add(step.offset)
		next, rec, err := Transition(curr, step.to, at, step.reason)
		if err != nil {
			t.Fatalf("step %d (%s -> %s) failed: %v", i, curr.Status, step.to, err)
		}
		// Input incident must remain unmutated.
		if !reflect.DeepEqual(curr, before) {
			t.Fatalf("step %d mutated input incident", i)
		}
		if rec.FromStatus != curr.Status || rec.ToStatus != step.to || rec.Version != next.Version {
			t.Fatalf("step %d unexpected transition record: %+v", i, rec)
		}
		if next.Version != i+2 || next.Status != step.to || !next.UpdatedAt.Equal(at) {
			t.Fatalf("step %d unexpected next incident: %+v", i, next)
		}
		curr = next
	}

	if curr.ResolvedAt == nil || !curr.ResolvedAt.Equal(t0.Add(80*time.Second)) {
		t.Fatalf("resolved_at mismatch: %v", curr.ResolvedAt)
	}
	if !curr.Status.IsTerminal() {
		t.Fatalf("RESOLVED must be terminal")
	}
}

func TestEscalationFromEveryNonTerminalStateAndTerminalImmutability(t *testing.T) {
	opened, err := FromTransitionEvent(exp011LatencyOpenedFixture(t))
	if err != nil {
		t.Fatalf("opened: %v", err)
	}
	t0 := opened.ConfirmedAt
	base, err := NewIncident("inc-exp011-esc", opened, t0)
	if err != nil {
		t.Fatalf("NewIncident: %v", err)
	}

	// Build one incident in each non-terminal state.
	nonTerminals := []Incident{base}
	curr := base
	for i, st := range []Status{StatusInvestigating, StatusRecoveryPending, StatusRecovering, StatusVerifying} {
		var err error
		curr, _, err = Transition(curr, st, t0.Add(time.Duration(i+1)*time.Second), "advance")
		if err != nil {
			t.Fatalf("advance to %s: %v", st, err)
		}
		nonTerminals = append(nonTerminals, curr)
	}

	for _, inc := range nonTerminals {
		t.Run("from_"+string(inc.Status), func(t *testing.T) {
			// Escalation without reason must fail without mutating inc.
			snap := inc.Clone()
			if _, _, err := Transition(inc, StatusEscalated, inc.UpdatedAt.Add(time.Second), "   "); !errors.Is(err, ErrEscalationReasonRequired) {
				t.Fatalf("empty escalation reason: got %v, want ErrEscalationReasonRequired", err)
			}
			if !reflect.DeepEqual(inc, snap) {
				t.Fatalf("incident mutated on rejected escalation")
			}

			// Valid escalation halts automation and never sets ResolvedAt.
			escAt := inc.UpdatedAt.Add(time.Second)
			esc, rec, err := Transition(inc, StatusEscalated, escAt, "policy denied automated action")
			if err != nil {
				t.Fatalf("escalate failed: %v", err)
			}
			if esc.Status != StatusEscalated || !esc.Status.IsTerminal() {
				t.Fatalf("expected ESCALATED terminal status, got %s", esc.Status)
			}
			if esc.ResolvedAt != nil {
				t.Fatalf("ESCALATED must NOT set resolved_at")
			}
			if esc.EscalatedAt == nil || !esc.EscalatedAt.Equal(escAt) || esc.EscalationReason != "policy denied automated action" {
				t.Fatalf("unexpected escalation metadata: %+v", esc)
			}
			if rec.ToStatus != StatusEscalated || rec.Reason != "policy denied automated action" {
				t.Fatalf("unexpected escalation record: %+v", rec)
			}

			// Escalated incident rejects further automated transitions including RESOLVED.
			if _, _, err := Transition(esc, StatusResolved, escAt.Add(time.Second), "late"); !errors.Is(err, ErrAlreadyTerminal) {
				t.Fatalf("ESCALATED->RESOLVED: got %v, want ErrAlreadyTerminal", err)
			}
		})
	}
}

func TestExhaustiveTransitionMatrix(t *testing.T) {
	allStatuses := []Status{
		StatusOpen,
		StatusInvestigating,
		StatusRecoveryPending,
		StatusRecovering,
		StatusVerifying,
		StatusResolved,
		StatusEscalated,
	}

	opened, err := FromTransitionEvent(exp011LatencyOpenedFixture(t))
	if err != nil {
		t.Fatalf("opened: %v", err)
	}
	t0 := opened.ConfirmedAt
	incOpen, err := NewIncident("inc-matrix-001", opened, t0)
	if err != nil {
		t.Fatalf("NewIncident: %v", err)
	}
	mustTransition := func(in Incident, to Status, at time.Time, reason string) Incident {
		t.Helper()
		next, _, err := Transition(in, to, at, reason)
		if err != nil {
			t.Fatalf("setup transition %s -> %s: %v", in.Status, to, err)
		}
		return next
	}
	incInv := mustTransition(incOpen, StatusInvestigating, t0.Add(1*time.Second), "")
	incPend := mustTransition(incInv, StatusRecoveryPending, t0.Add(2*time.Second), "")
	incRec := mustTransition(incPend, StatusRecovering, t0.Add(3*time.Second), "")
	incVer := mustTransition(incRec, StatusVerifying, t0.Add(4*time.Second), "")
	incRes := mustTransition(incVer, StatusResolved, t0.Add(5*time.Second), "")
	incEsc := mustTransition(incOpen, StatusEscalated, t0.Add(1*time.Second), "halt")

	byStatus := map[Status]Incident{
		StatusOpen:            incOpen,
		StatusInvestigating:   incInv,
		StatusRecoveryPending: incPend,
		StatusRecovering:      incRec,
		StatusVerifying:       incVer,
		StatusResolved:        incRes,
		StatusEscalated:       incEsc,
	}

	for _, from := range allStatuses {
		src := byStatus[from]
		for _, to := range allStatuses {
			before := src.Clone()
			reason := ""
			if to == StatusEscalated {
				reason = "escalate"
			}
			_, _, err := Transition(src, to, src.UpdatedAt.Add(time.Second), reason)
			allowed := CanTransition(from, to)
			if allowed && err != nil {
				t.Fatalf("expected %s -> %s to succeed, got %v", from, to, err)
			}
			if !allowed && err == nil {
				t.Fatalf("expected %s -> %s to fail, got nil", from, to)
			}
			if !reflect.DeepEqual(src, before) {
				t.Fatalf("matrix call %s -> %s mutated input incident", from, to)
			}
		}

		// Unknown target status rejected.
		if _, _, err := Transition(src, Status("UNKNOWN"), src.UpdatedAt.Add(time.Second), ""); !errors.Is(err, ErrUnknownStatus) {
			t.Fatalf("%s -> UNKNOWN: got %v, want ErrUnknownStatus", from, err)
		}
	}

	// Non-monotonic timestamp rejected.
	if _, _, err := Transition(incOpen, StatusInvestigating, incOpen.UpdatedAt.Add(-time.Second), ""); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("backwards timestamp: got %v, want ErrInvalidTimestamp", err)
	}
}

func TestCanonicalIdentityDelimiterSafetyAndUTF8Bounds(t *testing.T) {
	// Length-prefixed encoding must never collide when fields contain delimiter characters.
	a := encodeCanonicalIdentity("a|b", "c")
	b := encodeCanonicalIdentity("a", "b|c")
	if a == b {
		t.Fatalf("delimiter collision between %q and %q", a, b)
	}
	c := encodeCanonicalIdentity("1:x,", "y")
	d := encodeCanonicalIdentity("1:x", ",y")
	if c == d {
		t.Fatalf("netstring collision between %q and %q", c, d)
	}

	// UTF-8 rune count (not byte length) governs maxMessageLen parity with JSON Schema.
	ev := exp011LatencyOpenedFixture(t)
	ev.Message = strings.Repeat("é", maxMessageLen) // 2 bytes/rune, exactly 512 runes
	if _, err := FromTransitionEvent(ev); err != nil {
		t.Fatalf("expected 512 UTF-8 runes to pass, got %v", err)
	}
	ev.Message = strings.Repeat("é", maxMessageLen+1)
	if _, err := FromTransitionEvent(ev); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("expected 513 UTF-8 runes to fail, got %v", err)
	}
}

func TestDecodeIncidentStrictAndTimestampBounds(t *testing.T) {
	opened, err := FromTransitionEvent(exp011LatencyOpenedFixture(t))
	if err != nil {
		t.Fatalf("opened: %v", err)
	}
	t0 := opened.ConfirmedAt
	incOpen, err := NewIncident("inc-strict-001", opened, t0)
	if err != nil {
		t.Fatalf("NewIncident: %v", err)
	}
	raw, err := json.Marshal(incOpen)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	// Unknown field, trailing data, and bad schema_version rejected.
	if _, err := DecodeIncident([]byte(strings.TrimSuffix(string(raw), "}") + `,"extra":1}`)); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("unknown field: got %v, want ErrInvalidContract", err)
	}
	if _, err := DecodeIncident([]byte(string(raw) + `{}`)); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("trailing data: got %v, want ErrInvalidContract", err)
	}
	if _, err := DecodeIncident([]byte(strings.Replace(string(raw), `"1.0"`, `"2.0"`, 1))); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("bad version: got %v, want ErrInvalidContract", err)
	}

	// Duplicate trigger_event_ids rejected.
	dup := incOpen.Clone()
	dup.TriggerEventIDs = append(dup.TriggerEventIDs, opened.EventID)
	if err := dup.Validate(); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("duplicate trigger_event_ids: got %v, want ErrInvalidContract", err)
	}

	// resolved_at > updated_at rejected.
	inv := incOpen.Clone()
	inv.Status = StatusResolved
	late := t0.Add(5 * time.Second)
	inv.ResolvedAt = &late
	if err := inv.Validate(); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("resolved_at > updated_at: got %v, want ErrInvalidTimestamp", err)
	}

	// escalated_at > updated_at rejected.
	esc := incOpen.Clone()
	esc.Status = StatusEscalated
	esc.EscalatedAt = &late
	esc.EscalationReason = "timeout"
	if err := esc.Validate(); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("escalated_at > updated_at: got %v, want ErrInvalidTimestamp", err)
	}

	// RESOLVED with escalation fields rejected.
	resEsc := incOpen.Clone()
	resEsc.Status = StatusResolved
	resEsc.UpdatedAt = late
	resEsc.ResolvedAt = &late
	resEsc.EscalatedAt = &late
	resEsc.EscalationReason = "conflicting"
	if err := resEsc.Validate(); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("resolved with escalation fields: got %v, want ErrInvalidContract", err)
	}
}
