package detection

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

const (
	// DefaultConsecutiveBreaches is the provisional number of consecutive breaches required to open an anomaly.
	DefaultConsecutiveBreaches = 3
	// DefaultConsecutiveRecoveries is the provisional number of consecutive recovery observations required to clear.
	DefaultConsecutiveRecoveries = 3
	// DefaultRecoverLatencyP95Seconds is the provisional p95 latency recovery threshold (<= 0.3s).
	DefaultRecoverLatencyP95Seconds = 0.3
	// DefaultRecoverErrorRatio5xx is the provisional HTTP 5xx ratio recovery threshold (<= 0.05).
	DefaultRecoverErrorRatio5xx = 0.05
	// DefaultMaxObservationGap is the provisional max allowed gap between consecutive evaluations before pending streaks reset.
	DefaultMaxObservationGap = 15 * time.Second
)

var (
	// ErrInvalidEvaluation indicates an evaluation had a zero timestamp, unexpected service, or invalid rule identity.
	ErrInvalidEvaluation = errors.New("invalid evaluation")
	// ErrDuplicateEvaluation indicates an evaluation timestamp equaled the last processed timestamp.
	ErrDuplicateEvaluation = errors.New("duplicate evaluation timestamp")
	// ErrOutOfOrderEvaluation indicates an evaluation timestamp preceded the last processed timestamp.
	ErrOutOfOrderEvaluation = errors.New("out-of-order evaluation timestamp")
)

var orderedRuleIDs = []RuleID{
	RuleAvailability,
	RuleHighErrorRatio5xx,
	RuleHighLatencyP95,
}

// RuleState tracks the lifecycle state of one (service, rule) pair inside the in-memory detector.
type RuleState string

const (
	StateInactive        RuleState = "inactive"
	StatePendingBreach   RuleState = "pending_breach"
	StateActive          RuleState = "active"
	StatePendingRecovery RuleState = "pending_recovery"
)

// EventType identifies a state-transition event emitted by StatefulDetector.
type EventType string

const (
	EventAnomalyOpened  EventType = "anomaly_opened"
	EventAnomalyCleared EventType = "anomaly_cleared"
)

// TransitionEvent represents a single confirmed anomaly state transition.
// Deduplication applies only within the lifetime of one StatefulDetector instance.
type TransitionEvent struct {
	Type             EventType `json:"type"`
	Service          string    `json:"service"`
	RuleID           RuleID    `json:"rule_id"`
	FirstObservedAt  time.Time `json:"first_observed_at"`
	ConfirmedAt      time.Time `json:"confirmed_at"`
	Observed         *float64  `json:"observed,omitempty"`
	Threshold        float64   `json:"threshold"`
	Unit             string    `json:"unit"`
	ConsecutiveCount int       `json:"consecutive_count"`
	Reason           string    `json:"reason"`
	Message          string    `json:"message"`
}

// RuleTrackingState exposes a read-only copy of the current tracking state for one (service, rule).
// StateInactive indicates no active anomaly; it does NOT prove verified healthy service behavior.
type RuleTrackingState struct {
	Service          string     `json:"service"`
	RuleID           RuleID     `json:"rule_id"`
	State            RuleState  `json:"state"`
	StreakCount      int        `json:"streak_count"`
	FirstStreakAt    time.Time  `json:"first_streak_at,omitempty"`
	OpenedAt         time.Time  `json:"opened_at,omitempty"`
	LastEvaluationAt time.Time  `json:"last_evaluation_at,omitempty"`
	LastRuleStatus   RuleStatus `json:"last_rule_status,omitempty"`
	LastReason       string     `json:"last_reason,omitempty"`
}

// StatefulConfig configures consecutive-observation counts, hysteresis thresholds, and gap handling.
type StatefulConfig struct {
	Services                 []string
	ConsecutiveBreaches      int
	ConsecutiveRecoveries    int
	OpenLatencyP95Seconds    float64
	RecoverLatencyP95Seconds float64
	OpenErrorRatio5xx        float64
	RecoverErrorRatio5xx     float64
	MaxObservationGap        time.Duration
}

// StatefulDetector tracks independent in-memory anomaly state per (service, rule) with hysteresis.
// All methods are safe for concurrent use via an internal mutex.
//
// Important: Ordering checks rely on Evaluation.EvaluationTime inherited from Prometheus queries,
// NOT wall-clock time. Distinct evaluation timestamps do not guarantee raw scrape freshness.
type StatefulDetector struct {
	mu                       sync.Mutex
	services                 []string
	serviceSet               map[string]bool
	consecutiveBreaches      int
	consecutiveRecoveries    int
	openLatencyP95Seconds    float64
	recoverLatencyP95Seconds float64
	openErrorRatio5xx        float64
	recoverErrorRatio5xx     float64
	maxObservationGap        time.Duration
	lastEvalTime             time.Time
	states                   map[string]map[RuleID]*RuleTrackingState
}

// NewStateful constructs a validated in-memory StatefulDetector.
func NewStateful(cfg StatefulConfig) (*StatefulDetector, error) {
	services := slices.Clone(cfg.Services)
	if len(services) == 0 {
		services = []string{telemetry.OrderService, telemetry.PaymentService}
	}
	serviceSet := make(map[string]bool, len(services))
	for i, svc := range services {
		trimmed := strings.TrimSpace(svc)
		if trimmed == "" {
			return nil, fmt.Errorf("service name must not be empty")
		}
		if serviceSet[trimmed] {
			return nil, fmt.Errorf("duplicate service name %q", trimmed)
		}
		serviceSet[trimmed] = true
		services[i] = trimmed
	}
	slices.Sort(services)

	breaches := cfg.ConsecutiveBreaches
	if breaches == 0 {
		breaches = DefaultConsecutiveBreaches
	}
	if breaches < 1 {
		return nil, fmt.Errorf("consecutive breaches must be >= 1, got %d", breaches)
	}

	recoveries := cfg.ConsecutiveRecoveries
	if recoveries == 0 {
		recoveries = DefaultConsecutiveRecoveries
	}
	if recoveries < 1 {
		return nil, fmt.Errorf("consecutive recoveries must be >= 1, got %d", recoveries)
	}

	openLat := cfg.OpenLatencyP95Seconds
	if openLat == 0 {
		openLat = DefaultMaxLatencyP95Seconds
	}
	if !isFinite(openLat) || openLat <= 0 {
		return nil, fmt.Errorf("open latency threshold must be finite and positive, got %v", openLat)
	}

	recLat := cfg.RecoverLatencyP95Seconds
	if recLat == 0 {
		recLat = DefaultRecoverLatencyP95Seconds
	}
	if !isFinite(recLat) || recLat <= 0 {
		return nil, fmt.Errorf("recover latency threshold must be finite and positive, got %v", recLat)
	}
	if recLat > openLat {
		return nil, fmt.Errorf("recover latency threshold (%v) must not exceed open latency threshold (%v)", recLat, openLat)
	}

	openErr := cfg.OpenErrorRatio5xx
	if openErr == 0 {
		openErr = DefaultMaxErrorRatio5xx
	}
	if !isFinite(openErr) || openErr < 0 || openErr > 1 {
		return nil, fmt.Errorf("open error ratio threshold must be finite and in [0, 1], got %v", openErr)
	}

	recErr := cfg.RecoverErrorRatio5xx
	if recErr == 0 {
		recErr = DefaultRecoverErrorRatio5xx
	}
	if !isFinite(recErr) || recErr < 0 || recErr > 1 {
		return nil, fmt.Errorf("recover error ratio threshold must be finite and in [0, 1], got %v", recErr)
	}
	if recErr > openErr {
		return nil, fmt.Errorf("recover error ratio threshold (%v) must not exceed open error ratio threshold (%v)", recErr, openErr)
	}

	gap := cfg.MaxObservationGap
	if gap == 0 {
		gap = DefaultMaxObservationGap
	}
	if gap <= 0 {
		return nil, fmt.Errorf("max observation gap must be positive, got %s", gap)
	}

	states := make(map[string]map[RuleID]*RuleTrackingState, len(services))
	for _, svc := range services {
		states[svc] = make(map[RuleID]*RuleTrackingState, len(orderedRuleIDs))
		for _, rid := range orderedRuleIDs {
			states[svc][rid] = &RuleTrackingState{
				Service: svc,
				RuleID:  rid,
				State:   StateInactive,
			}
		}
	}

	return &StatefulDetector{
		services:                 services,
		serviceSet:               serviceSet,
		consecutiveBreaches:      breaches,
		consecutiveRecoveries:    recoveries,
		openLatencyP95Seconds:    openLat,
		recoverLatencyP95Seconds: recLat,
		openErrorRatio5xx:        openErr,
		recoverErrorRatio5xx:     recErr,
		maxObservationGap:        gap,
		states:                   states,
	}, nil
}

// Process validates eval, updates per-(service, rule) state machines, and returns transition events
// in deterministic order (services sorted alphabetically; rules in fixed order).
func (d *StatefulDetector) Process(eval Evaluation) ([]TransitionEvent, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if eval.EvaluationTime.IsZero() {
		return nil, fmt.Errorf("%w: evaluation_time must not be zero", ErrInvalidEvaluation)
	}

	// Validate all service & rule identities before mutating any state.
	bySvc := make(map[string]map[RuleID]RuleResult, len(eval.Services))
	for _, sr := range eval.Services {
		if !d.serviceSet[sr.Service] {
			return nil, fmt.Errorf("%w: unexpected service %q", ErrInvalidEvaluation, sr.Service)
		}
		if _, dup := bySvc[sr.Service]; dup {
			return nil, fmt.Errorf("%w: duplicate service %q", ErrInvalidEvaluation, sr.Service)
		}
		ruleMap := make(map[RuleID]RuleResult, len(sr.Rules))
		for _, rr := range sr.Rules {
			if !isKnownRuleID(rr.RuleID) {
				return nil, fmt.Errorf("%w: unknown rule_id %q for service %q", ErrInvalidEvaluation, rr.RuleID, sr.Service)
			}
			if rr.Service != sr.Service {
				return nil, fmt.Errorf("%w: rule %q service mismatch (%q != %q)", ErrInvalidEvaluation, rr.RuleID, rr.Service, sr.Service)
			}
			if _, dup := ruleMap[rr.RuleID]; dup {
				return nil, fmt.Errorf("%w: duplicate rule_id %q for service %q", ErrInvalidEvaluation, rr.RuleID, sr.Service)
			}
			ruleMap[rr.RuleID] = rr
		}
		bySvc[sr.Service] = ruleMap
	}

	if !d.lastEvalTime.IsZero() {
		if eval.EvaluationTime.Equal(d.lastEvalTime) {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateEvaluation, eval.EvaluationTime.UTC().Format(time.RFC3339Nano))
		}
		if eval.EvaluationTime.Before(d.lastEvalTime) {
			return nil, fmt.Errorf("%w: %s < last %s", ErrOutOfOrderEvaluation, eval.EvaluationTime.UTC().Format(time.RFC3339Nano), d.lastEvalTime.UTC().Format(time.RFC3339Nano))
		}
		// Reset pending streaks on long observation gap without clearing active anomalies.
		if eval.EvaluationTime.Sub(d.lastEvalTime) > d.maxObservationGap {
			for _, svc := range d.services {
				for _, rid := range orderedRuleIDs {
					st := d.states[svc][rid]
					switch st.State {
					case StatePendingBreach:
						st.State = StateInactive
						st.StreakCount = 0
						st.FirstStreakAt = time.Time{}
					case StatePendingRecovery:
						st.State = StateActive
						st.StreakCount = 0
						st.FirstStreakAt = time.Time{}
					}
				}
			}
		}
	}

	d.lastEvalTime = eval.EvaluationTime
	var events []TransitionEvent

	for _, svc := range d.services {
		ruleMap := bySvc[svc]
		for _, rid := range orderedRuleIDs {
			st := d.states[svc][rid]
			rr, exists := ruleMap[rid]
			if !exists {
				rr = unknownRule(rid, svc, eval.EvaluationTime, d.openThreshold(rid), expectedUnit(rid), ReasonMeasurementMissing, fmt.Sprintf("rule %q missing from evaluation", rid))
			}
			if ev := d.advanceState(st, eval.EvaluationTime, rr); ev != nil {
				events = append(events, *ev)
			}
		}
	}

	return events, nil
}

// ActiveEpisodeRestore describes one persisted uncleared anomaly episode restored during startup reconciliation.
type ActiveEpisodeRestore struct {
	Service  string
	RuleID   RuleID
	OpenedAt time.Time
}

// RestoreActiveEpisodes atomically restores persisted active anomaly episodes into the detector
// without emitting opening events. Validates all inputs before mutating state.
// Resets pending breach and recovery streaks so fresh consecutive recovery observations are required.
func (d *StatefulDetector) RestoreActiveEpisodes(episodes []ActiveEpisodeRestore) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	type key struct {
		service string
		ruleID  RuleID
	}
	seen := make(map[key]bool, len(episodes))
	for _, ep := range episodes {
		if !d.serviceSet[ep.Service] {
			return fmt.Errorf("%w: unexpected service %q in restore", ErrInvalidEvaluation, ep.Service)
		}
		if !isKnownRuleID(ep.RuleID) {
			return fmt.Errorf("%w: unknown rule_id %q for service %q in restore", ErrInvalidEvaluation, ep.RuleID, ep.Service)
		}
		if ep.OpenedAt.IsZero() {
			return fmt.Errorf("%w: zero opened_at for (%s, %s) in restore", ErrInvalidEvaluation, ep.Service, ep.RuleID)
		}
		k := key{service: ep.Service, ruleID: ep.RuleID}
		if seen[k] {
			return fmt.Errorf("%w: duplicate active episode (%s, %s) in restore", ErrInvalidEvaluation, ep.Service, ep.RuleID)
		}
		seen[k] = true
	}

	// Reset all pending streaks first; restore active episodes cleanly.
	for _, svc := range d.services {
		for _, rid := range orderedRuleIDs {
			st := d.states[svc][rid]
			st.State = StateInactive
			st.StreakCount = 0
			st.FirstStreakAt = time.Time{}
			st.OpenedAt = time.Time{}
		}
	}
	for _, ep := range episodes {
		st := d.states[ep.Service][ep.RuleID]
		st.State = StateActive
		st.OpenedAt = ep.OpenedAt.UTC()
		st.StreakCount = 0
		st.FirstStreakAt = time.Time{}
	}
	return nil
}

// StateSnapshot returns a deep copy of all current per-(service, rule) tracking states.
func (d *StatefulDetector) StateSnapshot() map[string]map[RuleID]RuleTrackingState {
	d.mu.Lock()
	defer d.mu.Unlock()

	out := make(map[string]map[RuleID]RuleTrackingState, len(d.services))
	for _, svc := range d.services {
		inner := make(map[RuleID]RuleTrackingState, len(orderedRuleIDs))
		for _, rid := range orderedRuleIDs {
			inner[rid] = *d.states[svc][rid]
		}
		out[svc] = inner
	}
	return out
}

func (d *StatefulDetector) advanceState(st *RuleTrackingState, ts time.Time, rr RuleResult) *TransitionEvent {
	st.LastEvaluationAt = ts
	st.LastRuleStatus = rr.Status
	st.LastReason = rr.Reason

	// Repeated poll of the same underlying scrape timestamp: preserve existing state and streak.
	if rr.Status == RuleDuplicateSource {
		return nil
	}

	switch st.State {
	case StateInactive, StatePendingBreach:
		if rr.Status != RuleBreached {
			st.State = StateInactive
			st.StreakCount = 0
			st.FirstStreakAt = time.Time{}
			return nil
		}
		if st.State == StateInactive {
			st.FirstStreakAt = ts
			st.StreakCount = 1
		} else {
			st.StreakCount++
		}
		if st.StreakCount >= d.consecutiveBreaches {
			firstAt := st.FirstStreakAt
			count := st.StreakCount
			st.State = StateActive
			st.OpenedAt = ts
			st.StreakCount = 0
			st.FirstStreakAt = time.Time{}
			return &TransitionEvent{
				Type:             EventAnomalyOpened,
				Service:          st.Service,
				RuleID:           st.RuleID,
				FirstObservedAt:  firstAt,
				ConfirmedAt:      ts,
				Observed:         copyFloatPtr(rr.Observed),
				Threshold:        d.openThreshold(st.RuleID),
				Unit:             expectedUnit(st.RuleID),
				ConsecutiveCount: count,
				Reason:           rr.Reason,
				Message:          fmt.Sprintf("anomaly opened after %d consecutive breaches: %s", count, rr.Message),
			}
		}
		st.State = StatePendingBreach
		return nil

	case StateActive, StatePendingRecovery:
		if !d.isRecoveryObservation(rr) {
			st.State = StateActive
			st.StreakCount = 0
			st.FirstStreakAt = time.Time{}
			return nil
		}
		if st.State == StateActive {
			st.FirstStreakAt = ts
			st.StreakCount = 1
		} else {
			st.StreakCount++
		}
		if st.StreakCount >= d.consecutiveRecoveries {
			firstAt := st.FirstStreakAt
			count := st.StreakCount
			st.State = StateInactive
			st.OpenedAt = time.Time{}
			st.StreakCount = 0
			st.FirstStreakAt = time.Time{}
			return &TransitionEvent{
				Type:             EventAnomalyCleared,
				Service:          st.Service,
				RuleID:           st.RuleID,
				FirstObservedAt:  firstAt,
				ConfirmedAt:      ts,
				Observed:         copyFloatPtr(rr.Observed),
				Threshold:        d.recoverThreshold(st.RuleID),
				Unit:             expectedUnit(st.RuleID),
				ConsecutiveCount: count,
				Reason:           ReasonOK,
				Message:          fmt.Sprintf("anomaly cleared after %d consecutive recovery observations", count),
			}
		}
		st.State = StatePendingRecovery
		return nil
	}
	return nil
}

func (d *StatefulDetector) isRecoveryObservation(rr RuleResult) bool {
	if rr.Status != RuleNormal || rr.Observed == nil || !isFinite(*rr.Observed) {
		return false
	}
	switch rr.RuleID {
	case RuleAvailability:
		return *rr.Observed == 1
	case RuleHighLatencyP95:
		return *rr.Observed <= d.recoverLatencyP95Seconds
	case RuleHighErrorRatio5xx:
		return *rr.Observed <= d.recoverErrorRatio5xx
	default:
		return false
	}
}

func (d *StatefulDetector) openThreshold(rid RuleID) float64 {
	switch rid {
	case RuleHighLatencyP95:
		return d.openLatencyP95Seconds
	case RuleHighErrorRatio5xx:
		return d.openErrorRatio5xx
	default:
		return 0
	}
}

func (d *StatefulDetector) recoverThreshold(rid RuleID) float64 {
	switch rid {
	case RuleHighLatencyP95:
		return d.recoverLatencyP95Seconds
	case RuleHighErrorRatio5xx:
		return d.recoverErrorRatio5xx
	default:
		return 1
	}
}

func expectedUnit(rid RuleID) string {
	switch rid {
	case RuleHighLatencyP95:
		return telemetry.UnitSeconds
	case RuleHighErrorRatio5xx:
		return telemetry.UnitRatio01
	default:
		return telemetry.UnitBool01
	}
}

func isKnownRuleID(rid RuleID) bool {
	for _, r := range orderedRuleIDs {
		if r == rid {
			return true
		}
	}
	return false
}

func copyFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
