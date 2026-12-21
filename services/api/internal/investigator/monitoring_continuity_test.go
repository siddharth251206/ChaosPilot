package investigator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/monitoring"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

type countingCollector struct {
	cycles atomic.Int32
}

func (c *countingCollector) Collect(_ context.Context) (telemetry.Snapshot, error) {
	c.cycles.Add(1)
	return telemetry.Snapshot{EvaluationTime: time.Now().UTC(), Status: telemetry.SnapshotComplete}, nil
}

type noopEvaluator struct{}

func (noopEvaluator) Evaluate(snap telemetry.Snapshot) detection.Evaluation {
	return detection.Evaluation{EvaluationTime: snap.EvaluationTime, SnapshotStatus: snap.Status}
}

type noopDetector struct{}

func (noopDetector) Process(_ detection.Evaluation) ([]detection.TransitionEvent, error) {
	return nil, nil
}

func TestMonitoringCyclesContinueDuringSlowInvestigationAndCancelFinalizes(t *testing.T) {
	incID := "inc-moncont-0001"
	openID := "anom-" + strings.Repeat("a", 64)
	snapID := "evid-" + strings.Repeat("b", 64)
	citID := "cit-" + strings.Repeat("c", 64)
	canonical, digest := makeCanonicalPrep(incID, openID, snapID, citID)

	var cyclesDuringExec atomic.Int32
	collector := &countingCollector{}

	inExec := make(chan struct{})
	releaseExec := make(chan struct{})
	hangRelease := make(chan struct{})
	var mode atomic.Value
	mode.Store("slow_block")

	pySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/investigations/prepare":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version":          "1.0",
				"mode":                    "prepare_only",
				"evidence_content_digest": digest,
				"frozen_context_json":     canonical,
			})
		case "/api/v1/investigations/execute-frozen":
			if mode.Load().(string) == "slow_block" {
				close(inExec)
				<-releaseExec
				_ = json.NewEncoder(w).Encode(makeValidPythonResult(incID, openID, snapID, citID, digest))
				return
			}
			// Simulate caller cancel while execute-frozen hangs.
			select {
			case <-r.Context().Done():
			case <-hangRelease:
			}
		}
	}))
	defer func() {
		close(hangRelease)
		pySrv.CloseClientConnections()
		pySrv.Close()
	}()

	// Start real monitoring.Runner ticking every 15ms.
	monCtx, cancelMon := context.WithCancel(context.Background())
	runner, err := monitoring.New(collector, noopEvaluator{}, noopDetector{}, monitoring.Config{
		Interval:     15 * time.Millisecond,
		MaxSampleAge: 15 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	monDone := make(chan struct{})
	go func() {
		defer close(monDone)
		_ = runner.Run(monCtx)
	}()

	cli, err := investigatorclient.New(pySrv.URL, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	store := newMemStore()
	orch, err := New(store, cli, Config{
		PromptVersion: "rca-v1.0", ProviderName: "gemini", ConfiguredModel: "gemini-test",
		Timeout: 2 * time.Second, LeaseDuration: 5 * time.Second,
		ExecutionConfig: investigation.ExecutionConfig{
			MaxModelAttempts: 2, MaxValidationRetries: 1, MaxOutputTokens: 2048,
			Temperature: 0, OverallTimeoutSec: 30, MaxSamplesPerSeries: 25,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Run slow investigation concurrently and assert monitoring cycles advance WHILE it is blocked.
	trigDone := make(chan TriggerOutcome, 1)
	trigErr := make(chan error, 1)
	go func() {
		out, err := orch.Trigger(context.Background(), TriggerRequest{IncidentID: incID, OpeningEventID: openID})
		trigDone <- out
		trigErr <- err
	}()

	<-inExec
	before := collector.cycles.Load()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if collector.cycles.Load()-before >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cyclesDuringExec.Store(collector.cycles.Load() - before)
	close(releaseExec)

	out := <-trigDone
	if err := <-trigErr; err != nil || out.Record.Status != investigation.StatusCompleted {
		t.Fatalf("slow investigation: out=%+v err=%v", out, err)
	}
	if cyclesDuringExec.Load() < 3 {
		t.Fatalf("expected >= 3 monitoring cycles while investigation blocked, got %d", cyclesDuringExec.Load())
	}

	cancelMon()
	<-monDone

	// Verify mid-flight caller cancellation finalizes as UNCERTAIN with NULL telemetry via detached ctx.
	mode.Store("hang")
	callCtx, cancelCall := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancelCall()
	cancelOut, err := orch.Trigger(callCtx, TriggerRequest{
		IncidentID:           incID,
		OpeningEventID:       openID,
		AuthorizeNewRevision: true,
		AuthorizationReason:  "cancel finalization test",
	})
	if err != nil {
		t.Fatalf("canceled trigger should finalize UNCERTAIN cleanly, got err=%v", err)
	}
	if cancelOut.Record.Status != investigation.StatusUncertain || cancelOut.Record.Telemetry.ModelRequestsInitiated != nil {
		t.Fatalf("canceled trigger expected UNCERTAIN with nil telemetry, got %+v", cancelOut.Record)
	}
}
