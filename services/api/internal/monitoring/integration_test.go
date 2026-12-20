package monitoring_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/coordinator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/monitoring"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type seqCollector struct {
	snaps []telemetry.Snapshot
	idx   int
}

func (s *seqCollector) Collect(_ context.Context) (telemetry.Snapshot, error) {
	snap := s.snaps[s.idx]
	if s.idx < len(s.snaps)-1 {
		s.idx++
	}
	return snap, nil
}

func makeSnap(ts time.Time, lat, errRatio, reqCount float64) telemetry.Snapshot {
	up := 1.0
	tsSec := float64(ts.UnixNano()) / 1e9
	return telemetry.Snapshot{
		EvaluationTime: ts,
		Window:         "60s",
		Status:         telemetry.SnapshotComplete,
		Services: map[string]telemetry.ServiceMetrics{
			telemetry.OrderService: {
				Service:         telemetry.OrderService,
				Availability:    telemetry.Measurement{Status: telemetry.StatusValid, Value: &up, Unit: telemetry.UnitBool01},
				RequestCountEst: telemetry.Measurement{Status: telemetry.StatusValid, Value: &reqCount, Unit: telemetry.UnitReqEst},
				ErrorRatio5xx:   telemetry.Measurement{Status: telemetry.StatusValid, Value: &errRatio, Unit: telemetry.UnitRatio01},
				P95Latency:      telemetry.Measurement{Status: telemetry.StatusValid, Value: &lat, Unit: telemetry.UnitSeconds},
				SourceTimestamps: telemetry.SourceTimestamps{
					Availability: telemetry.Measurement{Status: telemetry.StatusValid, Value: &tsSec, Unit: telemetry.UnitUnixSeconds},
					HTTPRequests: telemetry.Measurement{Status: telemetry.StatusValid, Value: &tsSec, Unit: telemetry.UnitUnixSeconds},
					HTTPLatency:  telemetry.Measurement{Status: telemetry.StatusValid, Value: &tsSec, Unit: telemetry.UnitUnixSeconds},
				},
			},
			telemetry.PaymentService: {
				Service:         telemetry.PaymentService,
				Availability:    telemetry.Measurement{Status: telemetry.StatusValid, Value: &up, Unit: telemetry.UnitBool01},
				RequestCountEst: telemetry.Measurement{Status: telemetry.StatusValid, Value: &reqCount, Unit: telemetry.UnitReqEst},
				ErrorRatio5xx:   telemetry.Measurement{Status: telemetry.StatusValid, Value: func() *float64 { z := 0.0; return &z }(), Unit: telemetry.UnitRatio01},
				P95Latency:      telemetry.Measurement{Status: telemetry.StatusValid, Value: func() *float64 { z := 0.001; return &z }(), Unit: telemetry.UnitSeconds},
				SourceTimestamps: telemetry.SourceTimestamps{
					Availability: telemetry.Measurement{Status: telemetry.StatusValid, Value: &tsSec, Unit: telemetry.UnitUnixSeconds},
					HTTPRequests: telemetry.Measurement{Status: telemetry.StatusValid, Value: &tsSec, Unit: telemetry.UnitUnixSeconds},
					HTTPLatency:  telemetry.Measurement{Status: telemetry.StatusValid, Value: &tsSec, Unit: telemetry.UnitUnixSeconds},
				},
			},
		},
	}
}

func TestLiveMonitoringPersistenceAndRestartReconciliation(t *testing.T) {
	if os.Getenv("CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS") != "1" {
		t.Skip("skipping live monitoring persistence test; set CHAOSPILOT_RUN_LIVE_POSTGRES_TESTS=1")
	}
	dbName := strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGDATABASE"))
	if dbName == "" || dbName == "chaospilot" {
		t.Fatalf("refusing to run live test against database %q", dbName)
	}
	dsn := postgres.BuildDSN(
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGHOST")),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGPORT")),
		dbName,
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGUSER")),
		os.Getenv("CHAOSPILOT_TEST_PGPASSWORD"),
		strings.TrimSpace(os.Getenv("CHAOSPILOT_TEST_PGSSLMODE")),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	coord, err := coordinator.New(repo, coordinator.Config{})
	if err != nil {
		t.Fatalf("new coordinator: %v", err)
	}

	ev, err := detection.New(detection.Config{})
	if err != nil {
		t.Fatalf("new evaluator: %v", err)
	}
	det1, err := detection.NewStateful(detection.StatefulConfig{})
	if err != nil {
		t.Fatalf("new det1: %v", err)
	}

	t0 := time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC)
	col1 := &seqCollector{snaps: []telemetry.Snapshot{
		makeSnap(t0, 2.0, 0.25, 50),
		makeSnap(t0.Add(5*time.Second), 2.0, 0.25, 50),
		makeSnap(t0.Add(10*time.Second), 2.0, 0.25, 50),
	}}
	runner1, err := monitoring.New(col1, ev, det1, monitoring.Config{
		Processor: coord, EpisodeLister: repo, StateRestorer: det1,
	})
	if err != nil {
		t.Fatalf("new runner1: %v", err)
	}

	// 3 breached observations open BOTH http_error_ratio_5xx and http_p95_latency -> 1 incident, 2 episodes.
	for i := 0; i < 3; i++ {
		if _, err := runner1.RunOnce(ctx); err != nil {
			t.Fatalf("runner1 cycle %d: %v", i, err)
		}
	}
	inc, err := repo.FindUnresolvedByService(ctx, telemetry.OrderService)
	if err != nil || inc.Status != incident.StatusOpen || len(inc.TriggerEventIDs) != 2 {
		t.Fatalf("expected 1 OPEN incident with 2 episodes, got inc=%+v err=%v", inc, err)
	}

	// Simulate process restart: brand-new StatefulDetector + Runner reconciles from PostgreSQL.
	det2, err := detection.NewStateful(detection.StatefulConfig{})
	if err != nil {
		t.Fatalf("new det2: %v", err)
	}
	col2 := &seqCollector{snaps: []telemetry.Snapshot{
		makeSnap(t0.Add(20*time.Second), 0.01, 0.0, 2),  // insufficient traffic -> MUST stay active
		makeSnap(t0.Add(25*time.Second), 0.01, 0.0, 50), // recovery 1
		makeSnap(t0.Add(30*time.Second), 0.01, 0.0, 50), // recovery 2
		makeSnap(t0.Add(35*time.Second), 0.01, 0.0, 50), // recovery 3 -> clears both episodes
	}}
	runner2, err := monitoring.New(col2, ev, det2, monitoring.Config{
		Processor: coord, EpisodeLister: repo, StateRestorer: det2,
	})
	if err != nil {
		t.Fatalf("new runner2: %v", err)
	}

	// Cycle 1: reconciles 2 active episodes, then sees insufficient traffic -> stays active.
	if _, err := runner2.RunOnce(ctx); err != nil {
		t.Fatalf("runner2 insufficient traffic cycle: %v", err)
	}
	eps, err := repo.ListActiveEpisodes(ctx)
	if err != nil || len(eps) != 2 {
		t.Fatalf("expected 2 active episodes after insufficient traffic, got %d err=%v", len(eps), err)
	}

	// 3 qualifying fresh recovery observations clear both episodes without resolving the incident.
	for i := 0; i < 3; i++ {
		if _, err := runner2.RunOnce(ctx); err != nil {
			t.Fatalf("runner2 recovery cycle %d: %v", i, err)
		}
	}
	eps, err = repo.ListActiveEpisodes(ctx)
	if err != nil || len(eps) != 0 {
		t.Fatalf("expected 0 active episodes after 3 recoveries, got %d err=%v", len(eps), err)
	}
	finalInc, err := repo.GetIncident(ctx, inc.IncidentID)
	if err != nil || finalInc.Status != incident.StatusOpen {
		t.Fatalf("incident must remain OPEN after clearing both symptoms, got %+v err=%v", finalInc, err)
	}
	hist, err := repo.GetAuditHistory(ctx, inc.IncidentID)
	if err != nil || len(hist) != 4 {
		t.Fatalf("expected 4 audit events (2 opens + 2 clears), got %d err=%v", len(hist), err)
	}
	fmt.Printf("LIVE_RESTART_RECONCILIATION_OK incident=%s events=%d status=%s\n", finalInc.IncidentID, len(hist), finalInc.Status)
}
