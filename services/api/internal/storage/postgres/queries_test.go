package postgres

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
)

func TestCursorRoundTripAndValidation(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 12, 20, 19, 12, 18, 365982643, time.UTC)
	raw := EncodeCursor(ts, "inc-ceecf6d702b7435874fe2769cdadbaa2")
	cur, err := DecodeCursor(raw)
	if err != nil {
		t.Fatalf("DecodeCursor failed: %v", err)
	}
	if !cur.Timestamp.Equal(ts) || cur.ID != "inc-ceecf6d702b7435874fe2769cdadbaa2" {
		t.Fatalf("unexpected decoded cursor: %+v", cur)
	}

	bad := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"oversized", strings.Repeat("a", maxCursorRawLen+1)},
		{"bad base64", "!!!not-base64!!!"},
		{"unknown field", base64.RawURLEncoding.EncodeToString([]byte(`{"t":"2026-12-20T19:00:00Z","id":"inc-12345678","x":1}`))},
		{"trailing json", base64.RawURLEncoding.EncodeToString([]byte(`{"t":"2026-12-20T19:00:00Z","id":"inc-12345678"}{}`))},
		{"missing timestamp", base64.RawURLEncoding.EncodeToString([]byte(`{"id":"inc-12345678"}`))},
		{"bad timestamp", base64.RawURLEncoding.EncodeToString([]byte(`{"t":"not-a-time","id":"inc-12345678"}`))},
		{"empty id", base64.RawURLEncoding.EncodeToString([]byte(`{"t":"2026-12-20T19:00:00Z","id":""}`))},
		{"padded id", base64.RawURLEncoding.EncodeToString([]byte(`{"t":"2026-12-20T19:00:00Z","id":" inc-12345678 "}`))},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := DecodeCursor(tc.raw); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("got err=%v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestNormalizePageLimit(t *testing.T) {
	t.Parallel()

	if got, err := NormalizePageLimit(0); err != nil || got != DefaultPageLimit {
		t.Fatalf("limit 0: got %d, err %v", got, err)
	}
	if got, err := NormalizePageLimit(1); err != nil || got != 1 {
		t.Fatalf("limit 1: got %d, err %v", got, err)
	}
	if got, err := NormalizePageLimit(MaxPageLimit); err != nil || got != MaxPageLimit {
		t.Fatalf("limit max: got %d, err %v", got, err)
	}
	for _, bad := range []int{-1, MaxPageLimit + 1} {
		if _, err := NormalizePageLimit(bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("limit %d: got %v, want ErrInvalidInput", bad, err)
		}
	}
}

func TestLivePostgresPaginationQueries(t *testing.T) {
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()

	// Empty-filter check (may contain rows from prior isolated tests; use unique service prefix).
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	svcA := "pg-page-a-" + suffix
	svcB := "pg-page-b-" + suffix

	emptyPage, err := repo.ListIncidents(ctx, ListIncidentsFilter{Service: svcA})
	if err != nil || len(emptyPage.Items) != 0 || emptyPage.NextCursor != "" {
		t.Fatalf("expected empty list for %s, got %+v err=%v", svcA, emptyPage, err)
	}

	// Create 3 sequential incidents on svcA (same opened_at on #2 and #3 using distinct rules
	// so event_id differs while opened_at ties for tie-breaker pagination testing).
	base := time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)
	ids := []string{
		"inc-pga1-" + suffix,
		"inc-pga2-" + suffix,
		"inc-pga3-" + suffix,
	}
	timestamps := []time.Time{base, base.Add(10 * time.Second), base.Add(10 * time.Second)}
	rules := []detection.RuleID{detection.RuleHighLatencyP95, detection.RuleHighLatencyP95, detection.RuleHighErrorRatio5xx}
	reasons := []string{detection.ReasonLatencyThresholdExceeded, detection.ReasonLatencyThresholdExceeded, detection.ReasonErrorRatioThresholdExceeded}
	thresholds := []float64{0.5, 0.5, 0.1}
	observed := []float64{1.5, 1.5, 0.3}
	for i, id := range ids {
		ev := makeEvent(t, detection.EventAnomalyOpened, svcA, rules[i], timestamps[i].Add(-time.Second), timestamps[i], observed[i], thresholds[i], reasons[i])
		created, replayed, err := repo.CreateIncident(ctx, id, ev)
		if err != nil || replayed {
			t.Fatalf("create %s: replayed=%v err=%v", id, replayed, err)
		}
		curr := created
		for step, st := range []incident.Status{
			incident.StatusInvestigating,
			incident.StatusRecoveryPending,
			incident.StatusRecovering,
			incident.StatusVerifying,
			incident.StatusResolved,
		} {
			curr, _, err = repo.TransitionIncident(ctx, id, curr.Version, st, timestamps[i].Add(time.Duration(step+1)*time.Second), "resolve")
			if err != nil {
				t.Fatalf("transition %s -> %s: %v", id, st, err)
			}
		}
	}

	// One OPEN incident on svcB with 2 episodes.
	incB := "inc-pgb1-" + suffix
	evB1 := makeEvent(t, detection.EventAnomalyOpened, svcB, detection.RuleHighLatencyP95, base, base.Add(time.Second), 2.0, 0.5, detection.ReasonLatencyThresholdExceeded)
	evB2 := makeEvent(t, detection.EventAnomalyOpened, svcB, detection.RuleHighErrorRatio5xx, base, base.Add(time.Second), 0.3, 0.1, detection.ReasonErrorRatioThresholdExceeded)
	createdB, _, err := repo.CreateIncident(ctx, incB, evB1)
	if err != nil {
		t.Fatalf("create %s: %v", incB, err)
	}
	if _, _, err := repo.AttachAnomaly(ctx, incB, createdB.Version, evB2); err != nil {
		t.Fatalf("attach evB2: %v", err)
	}

	// Traverse all 3 svcA incidents with limit=2 across 2 pages; verify zero duplicates/skips and deterministic order.
	p1, err := repo.ListIncidents(ctx, ListIncidentsFilter{Service: svcA, Status: incident.StatusResolved, Limit: 2})
	if err != nil || len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("page 1: %+v err=%v", p1, err)
	}
	p2, err := repo.ListIncidents(ctx, ListIncidentsFilter{Service: svcA, Status: incident.StatusResolved, Limit: 2, Cursor: p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.NextCursor != "" {
		t.Fatalf("page 2: %+v err=%v", p2, err)
	}
	gotOrder := []string{p1.Items[0].IncidentID, p1.Items[1].IncidentID, p2.Items[0].IncidentID}
	wantOrder := []string{ids[2], ids[1], ids[0]} // DESC by (opened_at, incident_id)
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("order[%d] = %s, want %s (full got=%v)", i, gotOrder[i], wantOrder[i], gotOrder)
		}
	}

	// SQL injection string in service filter returns empty list cleanly (parameterized SQL).
	inj, err := repo.ListIncidents(ctx, ListIncidentsFilter{Service: svcA + "' OR '1'='1"})
	if err != nil || len(inj.Items) != 0 {
		t.Fatalf("sql injection filter: %+v err=%v", inj, err)
	}

	// Paginate anomalies & tied-timestamp events for incB with limit=1.
	a1, err := repo.ListIncidentAnomalies(ctx, incB, 1, "")
	if err != nil || len(a1.Items) != 1 || a1.NextCursor == "" {
		t.Fatalf("anomalies page 1: %+v err=%v", a1, err)
	}
	a2, err := repo.ListIncidentAnomalies(ctx, incB, 1, a1.NextCursor)
	if err != nil || len(a2.Items) != 1 || a2.NextCursor != "" {
		t.Fatalf("anomalies page 2: %+v err=%v", a2, err)
	}
	if a1.Items[0].OpeningEventID == a2.Items[0].OpeningEventID {
		t.Fatalf("duplicate anomaly across pages")
	}

	e1, err := repo.ListIncidentEvents(ctx, incB, 1, "")
	if err != nil || len(e1.Items) != 1 || e1.NextCursor == "" {
		t.Fatalf("events page 1: %+v err=%v", e1, err)
	}
	e2, err := repo.ListIncidentEvents(ctx, incB, 1, e1.NextCursor)
	if err != nil || len(e2.Items) != 1 || e2.NextCursor != "" {
		t.Fatalf("events page 2: %+v err=%v", e2, err)
	}
	if e1.Items[0].EventID >= e2.Items[0].EventID {
		t.Fatalf("expected ascending event_id tie-break: %s vs %s", e1.Items[0].EventID, e2.Items[0].EventID)
	}

	// Unknown valid-format incident ID returns ErrNotFound.
	if _, err := repo.ListIncidentAnomalies(ctx, "inc-missing-999999", 10, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing anomalies: got %v, want ErrNotFound", err)
	}
	if _, err := repo.ListIncidentEvents(ctx, "inc-missing-999999", 10, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing events: got %v, want ErrNotFound", err)
	}
}
