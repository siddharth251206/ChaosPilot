package coordinator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
)

// Coordinator applies ChaosPilot's provisional single-target MVP correlation policy:
//   - Same-service contemporaneous anomaly_opened events attach to the existing unresolved incident.
//   - Correlation represents related symptoms, NOT confirmed common root cause.
//   - Different services maintain independent incident identities.
//   - Clearing all anomaly episodes NEVER transitions an incident to RESOLVED.
//   - ESCALATED halts automation and returns OutcomeBlockedEscalated without opening a new incident.
type Coordinator struct {
	repo       Repository
	maxRetries int
	genID      func() (string, error)
}

// New constructs a validated Coordinator with explicit dependency injection.
func New(repo Repository, cfg Config) (*Coordinator, error) {
	if repo == nil {
		return nil, fmt.Errorf("coordinator repository must not be nil")
	}
	maxRetries := cfg.MaxRetries
	if maxRetries == 0 {
		maxRetries = DefaultMaxRetries
	}
	if maxRetries < 1 {
		return nil, fmt.Errorf("max retries must be >= 1, got %d", maxRetries)
	}
	genID := cfg.IncidentIDGenerator
	if genID == nil {
		genID = defaultIncidentID
	}
	return &Coordinator{
		repo:       repo,
		maxRetries: maxRetries,
		genID:      genID,
	}, nil
}

// ProcessAnomaly coordinates one versioned anomaly event with global replay detection,
// bounded race retries, and explicit outcomes separating permanent rejections from unavailable storage.
func (c *Coordinator) ProcessAnomaly(ctx context.Context, ev incident.AnomalyEvent) (Result, error) {
	if ctx == nil {
		return Result{Outcome: OutcomeRejected, Reason: "nil_context"}, fmt.Errorf("%w: context must not be nil", ErrRejected)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("context canceled before coordination: %w: %v", postgres.ErrStorageUnavailable, err)
	}
	if err := ev.Validate(); err != nil {
		return Result{
			Outcome: OutcomeRejected,
			EventID: ev.EventID,
			Service: ev.Service,
			RuleID:  ev.RuleID,
			Reason:  "invalid_event",
		}, fmt.Errorf("%w: %v", ErrRejected, err)
	}

	// Global replay check MUST run before any correlation decision so replayed events retain
	// their original incident association even after that incident has advanced or RESOLVED.
	if res, handled, err := c.checkReplay(ctx, ev); handled || err != nil {
		return res, err
	}

	switch ev.Type {
	case detection.EventAnomalyOpened:
		return c.handleOpened(ctx, ev)
	case detection.EventAnomalyCleared:
		return c.handleCleared(ctx, ev)
	default:
		return Result{
			Outcome: OutcomeRejected,
			EventID: ev.EventID,
			Service: ev.Service,
			RuleID:  ev.RuleID,
			Reason:  "unknown_event_type",
		}, fmt.Errorf("%w: unknown event type %q", ErrRejected, ev.Type)
	}
}

func (c *Coordinator) checkReplay(ctx context.Context, ev incident.AnomalyEvent) (Result, bool, error) {
	lookup, found, err := c.repo.LookupAnomalyEvent(ctx, ev.EventID)
	if err != nil {
		return Result{}, false, err
	}
	if !found {
		return Result{}, false, nil
	}
	if !postgres.AnomalyPayloadsEqual(lookup.Payload, ev) {
		return Result{
			Outcome:    OutcomeRejected,
			EventID:    ev.EventID,
			IncidentID: lookup.IncidentID,
			Service:    ev.Service,
			RuleID:     ev.RuleID,
			Reason:     "payload_conflict",
		}, true, fmt.Errorf("%w: %w: event_id=%s", ErrRejected, postgres.ErrEventPayloadConflict, ev.EventID)
	}
	inc, err := c.repo.GetIncident(ctx, lookup.IncidentID)
	if err != nil {
		return Result{}, false, err
	}
	return Result{
		Outcome:    OutcomeReplayed,
		EventID:    ev.EventID,
		IncidentID: inc.IncidentID,
		Service:    inc.Service,
		RuleID:     ev.RuleID,
		Incident:   &inc,
		Replayed:   true,
		Reason:     "already_processed",
	}, true, nil
}

func (c *Coordinator) handleOpened(ctx context.Context, ev incident.AnomalyEvent) (Result, error) {
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, fmt.Errorf("context canceled during open coordination: %w: %v", postgres.ErrStorageUnavailable, err)
		}

		existing, err := c.repo.FindUnresolvedByService(ctx, ev.Service)
		if err != nil {
			if !errors.Is(err, postgres.ErrNotFound) {
				return Result{}, err
			}
			// No unresolved incident for this service: create a new OPEN incident.
			incID, genErr := c.genID()
			if genErr != nil {
				return Result{Outcome: OutcomeRejected, EventID: ev.EventID, Service: ev.Service, RuleID: ev.RuleID, Reason: "id_generation_failed"}, genErr
			}
			created, replayed, createErr := c.repo.CreateIncident(ctx, incID, ev)
			if createErr == nil {
				out := OutcomeCreated
				reason := "incident_created"
				if replayed {
					out = OutcomeReplayed
					reason = "already_processed"
				}
				return Result{
					Outcome:    out,
					EventID:    ev.EventID,
					IncidentID: created.IncidentID,
					Service:    created.Service,
					RuleID:     ev.RuleID,
					Incident:   &created,
					Replayed:   replayed,
					Reason:     reason,
				}, nil
			}
			if errors.Is(createErr, postgres.ErrEventPayloadConflict) || errors.Is(createErr, postgres.ErrInvalidInput) {
				return Result{
					Outcome: OutcomeRejected,
					EventID: ev.EventID,
					Service: ev.Service,
					RuleID:  ev.RuleID,
					Reason:  rejectReason(createErr),
				}, fmt.Errorf("%w: %w", ErrRejected, createErr)
			}
			if errors.Is(createErr, postgres.ErrConflict) {
				// Race: check global replay first (in case the winning incident already resolved).
				if res, handled, repErr := c.checkReplay(ctx, ev); handled || repErr != nil {
					return res, repErr
				}
				lastErr = createErr
				continue
			}
			return Result{}, createErr
		}

		if existing.Status == incident.StatusEscalated {
			return Result{
				Outcome:    OutcomeBlockedEscalated,
				EventID:    ev.EventID,
				IncidentID: existing.IncidentID,
				Service:    existing.Service,
				RuleID:     ev.RuleID,
				Incident:   &existing,
				Reason:     "incident_escalated",
			}, fmt.Errorf("%w: incident %s is ESCALATED", ErrEscalatedBlocked, existing.IncidentID)
		}

		attached, replayed, attachErr := c.repo.AttachAnomaly(ctx, existing.IncidentID, existing.Version, ev)
		if attachErr == nil {
			out := OutcomeAttached
			reason := "episode_attached"
			if replayed {
				out = OutcomeReplayed
				reason = "already_processed"
			}
			return Result{
				Outcome:    out,
				EventID:    ev.EventID,
				IncidentID: attached.IncidentID,
				Service:    attached.Service,
				RuleID:     ev.RuleID,
				Incident:   &attached,
				Replayed:   replayed,
				Reason:     reason,
			}, nil
		}
		if errors.Is(attachErr, postgres.ErrEventPayloadConflict) || errors.Is(attachErr, postgres.ErrInvalidInput) {
			return Result{
				Outcome:    OutcomeRejected,
				EventID:    ev.EventID,
				IncidentID: existing.IncidentID,
				Service:    ev.Service,
				RuleID:     ev.RuleID,
				Reason:     rejectReason(attachErr),
			}, fmt.Errorf("%w: %w", ErrRejected, attachErr)
		}
		if errors.Is(attachErr, postgres.ErrStaleVersion) {
			lastErr = attachErr
			continue
		}
		if errors.Is(attachErr, postgres.ErrConflict) {
			// Check whether the event was already committed as a replay before deciding conflict vs retry.
			if res, handled, repErr := c.checkReplay(ctx, ev); handled || repErr != nil {
				return res, repErr
			}
			// If the incident did not change status (e.g. duplicate active episode for same rule), reject permanently.
			latest, loadErr := c.repo.GetIncident(ctx, existing.IncidentID)
			if loadErr != nil {
				return Result{}, loadErr
			}
			if latest.Status == incident.StatusEscalated {
				return Result{
					Outcome:    OutcomeBlockedEscalated,
					EventID:    ev.EventID,
					IncidentID: latest.IncidentID,
					Service:    latest.Service,
					RuleID:     ev.RuleID,
					Incident:   &latest,
					Reason:     "incident_escalated",
				}, fmt.Errorf("%w: incident %s is ESCALATED", ErrEscalatedBlocked, latest.IncidentID)
			}
			if latest.Status == incident.StatusResolved {
				lastErr = attachErr
				continue
			}
			return Result{
				Outcome:    OutcomeRejected,
				EventID:    ev.EventID,
				IncidentID: latest.IncidentID,
				Service:    ev.Service,
				RuleID:     ev.RuleID,
				Reason:     "duplicate_active_episode",
			}, fmt.Errorf("%w: %w", ErrRejected, attachErr)
		}
		return Result{}, attachErr
	}

	return Result{}, fmt.Errorf("coordination retries exhausted (%d attempts): %w", c.maxRetries, lastErr)
}

func (c *Coordinator) handleCleared(ctx context.Context, ev incident.AnomalyEvent) (Result, error) {
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, fmt.Errorf("context canceled during clear coordination: %w: %v", postgres.ErrStorageUnavailable, err)
		}

		existing, err := c.repo.FindUnresolvedByService(ctx, ev.Service)
		if err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				// Never fabricate an incident for an orphaned clearance event.
				return Result{
					Outcome: OutcomeRejected,
					EventID: ev.EventID,
					Service: ev.Service,
					RuleID:  ev.RuleID,
					Reason:  "orphan_clearance",
				}, fmt.Errorf("%w: no unresolved incident for service %q", ErrRejected, ev.Service)
			}
			return Result{}, err
		}

		if existing.Status == incident.StatusEscalated {
			return Result{
				Outcome:    OutcomeBlockedEscalated,
				EventID:    ev.EventID,
				IncidentID: existing.IncidentID,
				Service:    existing.Service,
				RuleID:     ev.RuleID,
				Incident:   &existing,
				Reason:     "incident_escalated",
			}, fmt.Errorf("%w: incident %s is ESCALATED", ErrEscalatedBlocked, existing.IncidentID)
		}

		cleared, replayed, clearErr := c.repo.ClearAnomaly(ctx, existing.IncidentID, existing.Version, ev)
		if clearErr == nil {
			out := OutcomeCleared
			reason := "episode_cleared"
			if replayed {
				out = OutcomeReplayed
				reason = "already_processed"
			}
			return Result{
				Outcome:    out,
				EventID:    ev.EventID,
				IncidentID: cleared.IncidentID,
				Service:    cleared.Service,
				RuleID:     ev.RuleID,
				Incident:   &cleared,
				Replayed:   replayed,
				Reason:     reason,
			}, nil
		}
		if errors.Is(clearErr, postgres.ErrStaleVersion) {
			lastErr = clearErr
			continue
		}
		if errors.Is(clearErr, postgres.ErrNotFound) {
			if res, handled, repErr := c.checkReplay(ctx, ev); handled || repErr != nil {
				return res, repErr
			}
			return Result{
				Outcome:    OutcomeRejected,
				EventID:    ev.EventID,
				IncidentID: existing.IncidentID,
				Service:    ev.Service,
				RuleID:     ev.RuleID,
				Reason:     "no_active_episode",
			}, fmt.Errorf("%w: %w", ErrRejected, clearErr)
		}
		if errors.Is(clearErr, postgres.ErrConflict) {
			if res, handled, repErr := c.checkReplay(ctx, ev); handled || repErr != nil {
				return res, repErr
			}
			latest, loadErr := c.repo.GetIncident(ctx, existing.IncidentID)
			if loadErr != nil {
				return Result{}, loadErr
			}
			if latest.Status == incident.StatusEscalated {
				return Result{
					Outcome:    OutcomeBlockedEscalated,
					EventID:    ev.EventID,
					IncidentID: latest.IncidentID,
					Service:    latest.Service,
					RuleID:     ev.RuleID,
					Incident:   &latest,
					Reason:     "incident_escalated",
				}, fmt.Errorf("%w: incident %s is ESCALATED", ErrEscalatedBlocked, latest.IncidentID)
			}
			return Result{
				Outcome:    OutcomeRejected,
				EventID:    ev.EventID,
				IncidentID: latest.IncidentID,
				Service:    ev.Service,
				RuleID:     ev.RuleID,
				Reason:     "clear_conflict",
			}, fmt.Errorf("%w: %w", ErrRejected, clearErr)
		}
		if errors.Is(clearErr, postgres.ErrEventPayloadConflict) || errors.Is(clearErr, postgres.ErrInvalidInput) {
			return Result{
				Outcome:    OutcomeRejected,
				EventID:    ev.EventID,
				IncidentID: existing.IncidentID,
				Service:    ev.Service,
				RuleID:     ev.RuleID,
				Reason:     rejectReason(clearErr),
			}, fmt.Errorf("%w: %w", ErrRejected, clearErr)
		}
		return Result{}, clearErr
	}

	return Result{}, fmt.Errorf("clear coordination retries exhausted (%d attempts): %w", c.maxRetries, lastErr)
}

func defaultIncidentID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate incident id: %w", err)
	}
	return "inc-" + hex.EncodeToString(b[:]), nil
}

func rejectReason(err error) string {
	if errors.Is(err, postgres.ErrEventPayloadConflict) {
		return "payload_conflict"
	}
	return "invalid_input"
}
