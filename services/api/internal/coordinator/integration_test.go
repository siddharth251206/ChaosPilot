package coordinator_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/coordinator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func TestLivePostgresCoordinatorIntegration(t *testing.T) {
	if os.Getenv("CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS") != "1" {
		t.Skip("skipping live PostgreSQL coordinator test; set CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS=1")
	}
	dbName := strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGDATABASE"))
	if dbName == "" || dbName == "chaospilot" {
		t.Fatalf("refusing to run live coordinator test against database %q", dbName)
	}
	dsn := postgres.BuildDSN(
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGHOST")),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGPORT")),
		dbName,
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGUSER")),
		os.Getenv("CHAOSPILOT_TEST_PGPASSWORD"),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGSSLMODE")),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := postgres.Open(ctx, postgres.Config{DSN: dsn, MaxConns: 5})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	repo, err := postgres.NewRepository(db)
	if err != nil {
		t.Fatalf("new repo: %v", err)
	}
	coord, err := coordinator.New(repo, coordinator.Config{MaxRetries: 4})
	if err != nil {
		t.Fatalf("new coordinator: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	svc := "coord-it-" + suffix
	makeEv := func(evType detection.EventType, rule detection.RuleID, t1, t2 time.Time, obs, th float64, reason string) incident.AnomalyEvent {
		unit := telemetry.UnitSeconds
		if rule == detection.RuleHighErrorRatio5xx {
			unit = telemetry.UnitRatio01
		}
		ev, err := incident.FromTransitionEvent(detection.TransitionEvent{
			Type: evType, Service: svc, RuleID: rule,
			FirstObservedAt: t1, ConfirmedAt: t2, Observed: &obs,
			Threshold: th, Unit: unit, ConsecutiveCount: 3, Reason: reason,
		})
		if err != nil {
			t.Fatalf("makeEv: %v", err)
		}
		return ev
	}

	// Concurrent distinct-rule openings converge to exactly ONE unresolved incident on real PostgreSQL.
	t1 := time.Date(2026, 12, 20, 17, 26, 37, 680935796, time.UTC)
	t2 := time.Date(2026, 12, 20, 17, 26, 47, 681619436, time.UTC)
	openLat := makeEv(detection.EventAnomalyOpened, detection.RuleHighLatencyP95, t1, t2, 2.0695, 0.5, detection.ReasonLatencyThresholdExceeded)
	openErr := makeEv(detection.EventAnomalyOpened, detection.RuleHighErrorRatio5xx, t1.Add(5*time.Second), t2.Add(5*time.Second), 0.2299, 0.10, detection.ReasonErrorRatioThresholdExceeded)

	start := make(chan struct{})
	var wg sync.WaitGroup
	res := make([]coordinator.Result, 2)
	errs := make([]error, 2)
	for i, ev := range []incident.AnomalyEvent{openLat, openErr} {
		wg.Add(1)
		go func(idx int, e incident.AnomalyEvent) {
			defer wg.Done()
			<-start
			res[idx], errs[idx] = coord.ProcessAnomaly(ctx, e)
		}(i, ev)
	}
	close(start)
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("concurrent open %d failed: %v", i, e)
		}
	}
	if res[0].IncidentID != res[1].IncidentID {
		t.Fatalf("concurrent openings split across two incidents: %s vs %s", res[0].IncidentID, res[1].IncidentID)
	}
	incID := res[0].IncidentID

	// ListActiveEpisodes returns both active episodes for startup reconciliation.
	eps, err := repo.ListActiveEpisodes(ctx)
	if err != nil {
		t.Fatalf("ListActiveEpisodes: %v", err)
	}
	foundForSvc := 0
	for _, ep := range eps {
		if ep.Service == svc && ep.IncidentID == incID {
			foundForSvc++
		}
	}
	if foundForSvc != 2 {
		t.Fatalf("expected 2 active episodes for %s, got %d", svc, foundForSvc)
	}

	// Clear both episodes; incident stays OPEN.
	clearLat := makeEv(detection.EventAnomalyCleared, detection.RuleHighLatencyP95, t2.Add(120*time.Second), t2.Add(130*time.Second), 0.0024, 0.3, detection.ReasonOK)
	clearErr := makeEv(detection.EventAnomalyCleared, detection.RuleHighErrorRatio5xx, t2.Add(120*time.Second), t2.Add(130*time.Second), 0, 0.05, detection.ReasonOK)
	if r, err := coord.ProcessAnomaly(ctx, clearErr); err != nil || r.Outcome != coordinator.OutcomeCleared {
		t.Fatalf("clearErr: %+v err=%v", r, err)
	}
	if r, err := coord.ProcessAnomaly(ctx, clearLat); err != nil || r.Outcome != coordinator.OutcomeCleared {
		t.Fatalf("clearLat: %+v err=%v", r, err)
	}

	inc, err := repo.GetIncident(ctx, incID)
	if err != nil || inc.Status != incident.StatusOpen {
		t.Fatalf("expected OPEN after clearing both symptoms, got inc=%+v err=%v", inc, err)
	}

	// LookupAnomalyEvent finds openLat globally.
	lk, found, err := repo.LookupAnomalyEvent(ctx, openLat.EventID)
	if err != nil || !found || lk.IncidentID != incID {
		t.Fatalf("LookupAnomalyEvent: found=%v lk=%+v err=%v", found, lk, err)
	}

	// Ordered audit history has all 4 events.
	hist, err := repo.GetAuditHistory(ctx, incID)
	if err != nil || len(hist) != 4 {
		t.Fatalf("audit history: len=%d err=%v", len(hist), err)
	}
}
