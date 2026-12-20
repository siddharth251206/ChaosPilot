package postgres

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func testDSNFromEnv(t *testing.T) string {
	t.Helper()
	if host := strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGHOST")); host != "" {
		dbName := strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGDATABASE"))
		if dbName == "chaospilot" || dbName == "" {
			t.Fatalf("refusing to run destructive integration tests against database %q", dbName)
		}
		return BuildDSN(
			host,
			strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGPORT")),
			dbName,
			strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGUSER")),
			os.Getenv("CHAOSPILOT_TEST_PGPASSWORD"),
			strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGSSLMODE")),
		)
	}
	dsn := strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Fatal("set CHAOSPILOT_TEST_PGHOST/PGDATABASE/PGUSER/PGPASSWORD or CHAOSPILOT_TEST_POSTGRES_DSN when CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS=1")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("invalid test DSN format")
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "chaospilot" || dbName == "" {
		t.Fatalf("refusing to run destructive integration tests against database %q", dbName)
	}
	return dsn
}

func openLiveTestDB(t *testing.T) (*DB, *Repository) {
	t.Helper()
	if os.Getenv("CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS") != "1" {
		t.Skip("skipping live PostgreSQL integration test; set CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS=1")
	}
	dsn := testDSNFromEnv(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := Open(ctx, Config{DSN: dsn, MaxConns: 5})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	repo, err := NewRepository(db)
	if err != nil {
		db.Close()
		t.Fatalf("new repo: %v", err)
	}
	return db, repo
}

func makeEvent(t *testing.T, evType detection.EventType, service string, rule detection.RuleID, first, confirmed time.Time, obs float64, threshold float64, reason string) incident.AnomalyEvent {
	t.Helper()
	unit := telemetry.UnitSeconds
	if rule == detection.RuleHighErrorRatio5xx {
		unit = telemetry.UnitRatio01
	} else if rule == detection.RuleAvailability {
		unit = telemetry.UnitBool01
	}
	ev, err := incident.FromTransitionEvent(detection.TransitionEvent{
		Type:             evType,
		Service:          service,
		RuleID:           rule,
		FirstObservedAt:  first,
		ConfirmedAt:      confirmed,
		Observed:         &obs,
		Threshold:        threshold,
		Unit:             unit,
		ConsecutiveCount: 3,
		Reason:           reason,
		Message:          "integration test event",
	})
	if err != nil {
		t.Fatalf("makeEvent: %v", err)
	}
	return ev
}

func TestLivePostgresIncidentRepositorySuite(t *testing.T) {
	db, repo := openLiveTestDB(t)
	defer db.Close()
	ctx := context.Background()

	// Unique service prefix keeps repeated runs on isolated test DBs self-contained.
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	svc := "order-it-" + suffix
	incID := "inc-it-" + suffix
	incID2 := "inc-it2-" + suffix

	// Sub-microsecond nanosecond timestamps verify preservation inside JSONB payloads.
	tOpen1 := time.Date(2026, 12, 20, 17, 26, 37, 680935796, time.UTC)
	tOpen2 := time.Date(2026, 12, 20, 17, 26, 47, 681619436, time.UTC)
	openLat := makeEvent(t, detection.EventAnomalyOpened, svc, detection.RuleHighLatencyP95, tOpen1, tOpen2, 2.0695, 0.5, detection.ReasonLatencyThresholdExceeded)

	// 1. Atomic creation + fresh pool retrieval.
	created, replayed, err := repo.CreateIncident(ctx, incID, openLat)
	if err != nil || replayed {
		t.Fatalf("CreateIncident: inc=%+v replayed=%v err=%v", created, replayed, err)
	}
	if created.Version != 1 || created.Status != incident.StatusOpen || len(created.TriggerEventIDs) != 1 {
		t.Fatalf("unexpected created incident: %+v", created)
	}

	// 2. Duplicate unresolved incident for same service rejected.
	openOther := makeEvent(t, detection.EventAnomalyOpened, svc, detection.RuleHighErrorRatio5xx, tOpen1.Add(2*time.Second), tOpen2.Add(2*time.Second), 0.25, 0.10, detection.ReasonErrorRatioThresholdExceeded)
	if _, _, err := repo.CreateIncident(ctx, incID2, openOther); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate unresolved incident: got %v, want ErrConflict", err)
	}

	// 3. Sequential identical replay returns original without version bump.
	replayInc, replayed, err := repo.CreateIncident(ctx, incID2, openLat)
	if err != nil || !replayed || replayInc.IncidentID != incID || replayInc.Version != 1 {
		t.Fatalf("sequential replay: inc=%+v replayed=%v err=%v", replayInc, replayed, err)
	}

	// 4. Conflicting payload with identical event_id rejected.
	conflictEv := openLat
	badObs := 99.0
	conflictEv.Observed = &badObs
	if _, _, err := repo.CreateIncident(ctx, incID2, conflictEv); !errors.Is(err, ErrEventPayloadConflict) {
		t.Fatalf("conflicting replay: got %v, want ErrEventPayloadConflict", err)
	}

	// 5. Concurrent identical replay across 4 goroutines attaching the same event.
	attachErr := makeEvent(t, detection.EventAnomalyOpened, svc, detection.RuleHighErrorRatio5xx, tOpen1.Add(5*time.Second), tOpen2.Add(5*time.Second), 0.2299, 0.10, detection.ReasonErrorRatioThresholdExceeded)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	replays := make([]bool, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, rep, e := repo.AttachAnomaly(ctx, incID, 1, attachErr)
			replays[idx] = rep
			errs[idx] = e
		}(i)
	}
	close(start)
	wg.Wait()
	freshCount := 0
	for i, e := range errs {
		if e != nil {
			t.Fatalf("concurrent attach goroutine %d failed: %v", i, e)
		}
		if !replays[i] {
			freshCount++
		}
	}
	if freshCount != 1 {
		t.Fatalf("expected exactly 1 fresh attach across concurrent replays, got %d", freshCount)
	}

	afterAttach, err := repo.GetIncident(ctx, incID)
	if err != nil || afterAttach.Version != 2 || len(afterAttach.TriggerEventIDs) != 2 {
		t.Fatalf("after concurrent attach: inc=%+v err=%v", afterAttach, err)
	}

	// 6. Clear active latency episode (must NOT resolve incident).
	clearLat := makeEvent(t, detection.EventAnomalyCleared, svc, detection.RuleHighLatencyP95, tOpen2.Add(60*time.Second), tOpen2.Add(70*time.Second), 0.0024, 0.3, detection.ReasonOK)
	afterClear, replayed, err := repo.ClearAnomaly(ctx, incID, 2, clearLat)
	if err != nil || replayed || afterClear.Status != incident.StatusOpen || afterClear.Version != 3 {
		t.Fatalf("clear anomaly: inc=%+v replayed=%v err=%v", afterClear, replayed, err)
	}

	// Stale/duplicate clearance for already-cleared episode rejected as ErrNotFound.
	clearLatAgain := makeEvent(t, detection.EventAnomalyCleared, svc, detection.RuleHighLatencyP95, tOpen2.Add(80*time.Second), tOpen2.Add(90*time.Second), 0.0021, 0.3, detection.ReasonOK)
	if _, _, err := repo.ClearAnomaly(ctx, incID, 3, clearLatAgain); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale clear: got %v, want ErrNotFound", err)
	}

	// Repeated sequential episode of the same rule allowed after prior clearance.
	reopenLat := makeEvent(t, detection.EventAnomalyOpened, svc, detection.RuleHighLatencyP95, tOpen2.Add(100*time.Second), tOpen2.Add(110*time.Second), 1.5, 0.5, detection.ReasonLatencyThresholdExceeded)
	afterReopen, replayed, err := repo.AttachAnomaly(ctx, incID, 3, reopenLat)
	if err != nil || replayed || afterReopen.Version != 4 || len(afterReopen.TriggerEventIDs) != 3 {
		t.Fatalf("reopen latency episode: inc=%+v replayed=%v err=%v", afterReopen, replayed, err)
	}

	// 7. Legal lifecycle transitions + stale version rejection.
	if _, _, err := repo.TransitionIncident(ctx, incID, 1, incident.StatusInvestigating, tOpen2.Add(120*time.Second), "stale"); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("stale version transition: got %v, want ErrStaleVersion", err)
	}
	curr := afterReopen
	for i, st := range []incident.Status{
		incident.StatusInvestigating,
		incident.StatusRecoveryPending,
		incident.StatusRecovering,
		incident.StatusVerifying,
		incident.StatusResolved,
	} {
		var err error
		curr, _, err = repo.TransitionIncident(ctx, incID, curr.Version, st, tOpen2.Add(time.Duration(120+i*5)*time.Second), "advance")
		if err != nil {
			t.Fatalf("transition to %s failed: %v", st, err)
		}
	}

	// 8. Ordered audit history verified + nanosecond timestamp preserved in JSONB.
	history, err := repo.GetAuditHistory(ctx, incID)
	if err != nil {
		t.Fatalf("GetAuditHistory: %v", err)
	}
	if len(history) != 9 { // open + attach + clear + reopen + 5 lifecycle transitions
		t.Fatalf("expected 9 audit events, got %d", len(history))
	}
	decodedFirst, err := incident.DecodeAnomalyEvent(history[0].Payload)
	if err != nil {
		t.Fatalf("decode stored opening payload: %v", err)
	}
	if !decodedFirst.ConfirmedAt.Equal(tOpen2) {
		t.Fatalf("nanosecond timestamp lost in JSONB: got %s, want %s", decodedFirst.ConfirmedAt, tOpen2)
	}

	// Conflicting payload with existing event_id MUST still be rejected after incident is RESOLVED.
	if _, _, err := repo.CreateIncident(ctx, "inc-postres-"+suffix, conflictEv); !errors.Is(err, ErrEventPayloadConflict) {
		t.Fatalf("post-RESOLVED conflicting replay: got %v, want ErrEventPayloadConflict", err)
	}

	// Identical replay after incident is RESOLVED retains original association without mutation.
	postResReplay, replayed, err := repo.CreateIncident(ctx, "inc-postres2-"+suffix, openLat)
	if err != nil || !replayed || postResReplay.IncidentID != incID || postResReplay.Status != incident.StatusResolved {
		t.Fatalf("post-RESOLVED identical replay: inc=%+v replayed=%v err=%v", postResReplay, replayed, err)
	}

	// 9. Fresh pool/repository instance reads persisted incident cleanly.
	db2, err := Open(ctx, Config{DSN: testDSNFromEnv(t), MaxConns: 2})
	if err != nil {
		t.Fatalf("open fresh pool: %v", err)
	}
	defer db2.Close()
	repo2, err := NewRepository(db2)
	if err != nil {
		t.Fatalf("new fresh repo: %v", err)
	}
	reloaded, err := repo2.GetIncident(ctx, incID)
	if err != nil || reloaded.Status != incident.StatusResolved || len(reloaded.TriggerEventIDs) != 3 {
		t.Fatalf("fresh pool reload: inc=%+v err=%v", reloaded, err)
	}

	// 10. Concurrent identical CreateIncident replay across 4 goroutines.
	svc2 := "payment-it-" + suffix
	incConc := "inc-itc-" + suffix
	openConc := makeEvent(t, detection.EventAnomalyOpened, svc2, detection.RuleAvailability, tOpen1, tOpen2, 0, 0, detection.ReasonAvailabilityDown)
	startC := make(chan struct{})
	var wgC sync.WaitGroup
	errsC := make([]error, 4)
	replaysC := make([]bool, 4)
	for i := 0; i < 4; i++ {
		wgC.Add(1)
		go func(idx int) {
			defer wgC.Done()
			<-startC
			_, rep, e := repo.CreateIncident(ctx, incConc, openConc)
			replaysC[idx] = rep
			errsC[idx] = e
		}(i)
	}
	close(startC)
	wgC.Wait()
	freshC := 0
	for i, e := range errsC {
		if e != nil {
			t.Fatalf("concurrent create goroutine %d failed: %v", i, e)
		}
		if !replaysC[i] {
			freshC++
		}
	}
	if freshC != 1 {
		t.Fatalf("expected exactly 1 fresh CreateIncident, got %d", freshC)
	}

	// Escalating incConc still blocks a new incident and rejects AttachAnomaly/ClearAnomaly.
	escInc, _, err := repo.TransitionIncident(ctx, incConc, 1, incident.StatusEscalated, tOpen2.Add(5*time.Second), "policy denied")
	if err != nil || escInc.Status != incident.StatusEscalated {
		t.Fatalf("escalate: inc=%+v err=%v", escInc, err)
	}
	openAfterEsc := makeEvent(t, detection.EventAnomalyOpened, svc2, detection.RuleHighLatencyP95, tOpen1.Add(10*time.Second), tOpen2.Add(10*time.Second), 1.5, 0.5, detection.ReasonLatencyThresholdExceeded)
	if _, _, err := repo.CreateIncident(ctx, "inc-itc2-"+suffix, openAfterEsc); !errors.Is(err, ErrConflict) {
		t.Fatalf("new incident after ESCALATED: got %v, want ErrConflict", err)
	}
	if _, _, err := repo.AttachAnomaly(ctx, incConc, escInc.Version, openAfterEsc); !errors.Is(err, ErrConflict) {
		t.Fatalf("attach after ESCALATED: got %v, want ErrConflict", err)
	}

	// 11. Restricted application role privileges enforced.
	restrictedOps := []struct {
		name string
		sql  string
	}{
		{"no UPDATE on incident_events", "UPDATE incident_events SET event_type = 'x'"},
		{"no DELETE on incident_events", "DELETE FROM incident_events"},
		{"no DELETE on incidents", "DELETE FROM incidents"},
		{"no SELECT on schema_migrations", "SELECT * FROM schema_migrations"},
		{"no CREATE TABLE DDL", "CREATE TABLE app_should_not_create (id INT)"},
	}
	for _, op := range restrictedOps {
		_, err := db.pool.Exec(ctx, op.sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s: expected SQLSTATE 42501, got %v", op.name, err)
		}
	}
}
