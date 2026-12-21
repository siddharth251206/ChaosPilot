package investigatorclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewValidation(t *testing.T) {
	for _, bad := range []string{"", "ftp://x", "http://user:pw@localhost:8090", "http://localhost:8090?x=1", "http://localhost:8090#frag"} {
		if _, err := New(bad, time.Second); err == nil {
			t.Fatalf("expected invalid URL error for %q", bad)
		}
	}
	if _, err := New("http://127.0.0.1:8090", 0); err == nil {
		t.Fatal("expected invalid timeout error")
	}
}

func TestExecuteFrozenClassificationsAndNoRetry(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.Header.Get("X-Case") {
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	req := FrozenExecutionRequest{
		SchemaVersion: "1.0", IncidentID: "inc-test-0001",
		OpeningEventID: "anom-" + strings.Repeat("a", 64), SnapshotID: "evid-" + strings.Repeat("b", 64),
		EvidenceContentDigest: "sha256:" + strings.Repeat("c", 64), FrozenContextJSON: "{}",
		PromptVersion: "rca-v1.0", ProviderName: "gemini", ConfiguredModel: "m", Mode: "execute_frozen",
	}
	_, err = c.ExecuteFrozen(context.Background(), req)
	if !errors.Is(err, ErrUncertainExecution) {
		t.Fatalf("500 must be ErrUncertainExecution, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("paid execute-frozen must NOT retry, got %d hits", hits.Load())
	}

	// Explicit 503 investigator_not_configured -> ErrNotConfigured.
	notCfgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"investigator_not_configured","message":"none"}`))
	}))
	defer notCfgSrv.Close()
	c2, _ := New(notCfgSrv.URL, time.Second)
	if _, err := c2.ExecuteFrozen(context.Background(), req); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}

	// Redirect must be blocked and treated as uncertain.
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", srv.URL)
		w.WriteHeader(http.StatusFound)
	}))
	defer redirSrv.Close()
	c3, _ := New(redirSrv.URL, time.Second)
	if _, err := c3.ExecuteFrozen(context.Background(), req); !errors.Is(err, ErrUncertainExecution) {
		t.Fatalf("redirect must return ErrUncertainExecution, got %v", err)
	}

	// Timeout -> ErrUncertainExecution.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(250 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()
	c4, _ := New(slowSrv.URL, 60*time.Millisecond)
	if _, err := c4.ExecuteFrozen(context.Background(), req); !errors.Is(err, ErrUncertainExecution) {
		t.Fatalf("timeout must return ErrUncertainExecution, got %v", err)
	}
}

func TestPrepareOversizedAndTrailingRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"schema_version":"1.0","mode":"prepare_only","evidence_content_digest":"x","frozen_context_json":"{}"}{"extra":1}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, time.Second)
	if _, err := c.Prepare(context.Background(), "inc-test-0001", "anom-"+strings.Repeat("a", 64)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("trailing JSON must fail, got %v", err)
	}

	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("x", defaultPrepareMaxBytes+10)))
	}))
	defer bigSrv.Close()
	c2, _ := New(bigSrv.URL, time.Second)
	if _, err := c2.Prepare(context.Background(), "inc-test-0001", "anom-"+strings.Repeat("a", 64)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("oversized prepare response must fail, got %v", err)
	}
}
