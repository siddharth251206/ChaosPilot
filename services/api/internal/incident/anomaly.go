package incident

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

var eventIDPattern = regexp.MustCompile(`^anom-[0-9a-f]{64}$`)

// ComputeEventID computes the deterministic v1.0 anomaly event identifier from canonical identity fields.
// Timestamps are normalized to UTC RFC3339Nano so equal instants with different timezone offsets match.
func ComputeEventID(schemaVersion string, eventType detection.EventType, service string, ruleID detection.RuleID, firstObservedAt, confirmedAt time.Time) (string, error) {
	if schemaVersion != SchemaVersionV1 {
		return "", fmt.Errorf("%w: unsupported schema_version %q", ErrInvalidContract, schemaVersion)
	}
	if !isKnownEventType(eventType) {
		return "", fmt.Errorf("%w: unknown event type %q", ErrInvalidContract, eventType)
	}
	if !isBoundedTrimmed(service, maxServiceLen) {
		return "", fmt.Errorf("%w: invalid service %q", ErrInvalidContract, service)
	}
	if !isKnownRuleID(ruleID) {
		return "", fmt.Errorf("%w: unknown rule_id %q", ErrInvalidContract, ruleID)
	}
	if firstObservedAt.IsZero() || confirmedAt.IsZero() {
		return "", fmt.Errorf("%w: first_observed_at and confirmed_at must not be zero", ErrInvalidTimestamp)
	}
	firstUTC := firstObservedAt.UTC()
	confirmedUTC := confirmedAt.UTC()
	if confirmedUTC.Before(firstUTC) {
		return "", fmt.Errorf("%w: confirmed_at (%s) precedes first_observed_at (%s)",
			ErrInvalidTimestamp, confirmedUTC.Format(time.RFC3339Nano), firstUTC.Format(time.RFC3339Nano))
	}

	canonical := encodeCanonicalIdentity(
		schemaVersion,
		string(eventType),
		service,
		string(ruleID),
		firstUTC.Format(time.RFC3339Nano),
		confirmedUTC.Format(time.RFC3339Nano),
	)
	sum := sha256.Sum256([]byte(canonical))
	return "anom-" + hex.EncodeToString(sum[:]), nil
}

// encodeCanonicalIdentity uses unambiguous length-prefixed framing ("<byte_len>:<value>,")
// so arbitrary characters (including "|", ":", ",") inside any field can never collide.
func encodeCanonicalIdentity(fields ...string) string {
	var b strings.Builder
	for _, f := range fields {
		fmt.Fprintf(&b, "%d:%s,", len(f), f)
	}
	return b.String()
}

// FromTransitionEvent adapts an existing detection.TransitionEvent into a validated,
// versioned AnomalyEvent with a deterministic EventID without altering monitoring behavior.
func FromTransitionEvent(ev detection.TransitionEvent) (AnomalyEvent, error) {
	id, err := ComputeEventID(
		SchemaVersionV1,
		ev.Type,
		ev.Service,
		ev.RuleID,
		ev.FirstObservedAt,
		ev.ConfirmedAt,
	)
	if err != nil {
		return AnomalyEvent{}, err
	}

	var obsCopy *float64
	if ev.Observed != nil {
		v := *ev.Observed
		obsCopy = &v
	}

	out := AnomalyEvent{
		SchemaVersion:    SchemaVersionV1,
		EventID:          id,
		Type:             ev.Type,
		Service:          ev.Service,
		RuleID:           ev.RuleID,
		FirstObservedAt:  ev.FirstObservedAt.UTC(),
		ConfirmedAt:      ev.ConfirmedAt.UTC(),
		Observed:         obsCopy,
		Threshold:        ev.Threshold,
		Unit:             ev.Unit,
		ConsecutiveCount: ev.ConsecutiveCount,
		Reason:           ev.Reason,
		Message:          ev.Message,
	}
	if err := out.Validate(); err != nil {
		return AnomalyEvent{}, err
	}
	return out, nil
}

// Validate enforces strict contract invariants on an AnomalyEvent, including deterministic EventID agreement.
func (e AnomalyEvent) Validate() error {
	if e.SchemaVersion != SchemaVersionV1 {
		return fmt.Errorf("%w: unsupported schema_version %q", ErrInvalidContract, e.SchemaVersion)
	}
	if !eventIDPattern.MatchString(e.EventID) {
		return fmt.Errorf("%w: invalid event_id format %q", ErrInvalidContract, e.EventID)
	}
	expectedID, err := ComputeEventID(e.SchemaVersion, e.Type, e.Service, e.RuleID, e.FirstObservedAt, e.ConfirmedAt)
	if err != nil {
		return err
	}
	if e.EventID != expectedID {
		return fmt.Errorf("%w: event_id %q does not match canonical identity %q", ErrInvalidContract, e.EventID, expectedID)
	}
	if e.Observed != nil && !isFinite(*e.Observed) {
		return fmt.Errorf("%w: observed value must be finite", ErrInvalidContract)
	}
	if !isFinite(e.Threshold) {
		return fmt.Errorf("%w: threshold must be finite", ErrInvalidContract)
	}
	if wantUnit := expectedUnit(e.RuleID); e.Unit != wantUnit {
		return fmt.Errorf("%w: unit %q does not match rule %q (expected %q)", ErrInvalidContract, e.Unit, e.RuleID, wantUnit)
	}
	if e.ConsecutiveCount < 1 {
		return fmt.Errorf("%w: consecutive_count must be >= 1, got %d", ErrInvalidContract, e.ConsecutiveCount)
	}
	if !isBoundedTrimmed(e.Reason, maxReasonLen) {
		return fmt.Errorf("%w: invalid reason %q", ErrInvalidContract, e.Reason)
	}
	if utf8.RuneCountInString(e.Message) > maxMessageLen {
		return fmt.Errorf("%w: message length %d exceeds max %d", ErrInvalidContract, utf8.RuneCountInString(e.Message), maxMessageLen)
	}
	return nil
}

// DecodeAnomalyEvent strictly decodes and validates one JSON-encoded AnomalyEvent.
func DecodeAnomalyEvent(data []byte) (AnomalyEvent, error) {
	var ev AnomalyEvent
	if err := decodeStrictJSON(data, &ev); err != nil {
		return AnomalyEvent{}, err
	}
	ev.FirstObservedAt = ev.FirstObservedAt.UTC()
	ev.ConfirmedAt = ev.ConfirmedAt.UTC()
	if err := ev.Validate(); err != nil {
		return AnomalyEvent{}, err
	}
	return ev, nil
}

func decodeStrictJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: decode json: %v", ErrInvalidContract, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("%w: trailing data after json object", ErrInvalidContract)
	}
	return nil
}

func isKnownEventType(t detection.EventType) bool {
	return t == detection.EventAnomalyOpened || t == detection.EventAnomalyCleared
}

func isKnownRuleID(r detection.RuleID) bool {
	switch r {
	case detection.RuleAvailability, detection.RuleHighErrorRatio5xx, detection.RuleHighLatencyP95:
		return true
	default:
		return false
	}
}

func expectedUnit(r detection.RuleID) string {
	switch r {
	case detection.RuleHighLatencyP95:
		return telemetry.UnitSeconds
	case detection.RuleHighErrorRatio5xx:
		return telemetry.UnitRatio01
	default:
		return telemetry.UnitBool01
	}
}

func isBoundedTrimmed(s string, maxLen int) bool {
	n := utf8.RuneCountInString(s)
	return n > 0 && n <= maxLen && strings.TrimSpace(s) == s
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
