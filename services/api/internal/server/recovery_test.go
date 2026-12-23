package server

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/recovery"
)

type fakeLabRecoverySvc struct {
	called bool
}

func (f *fakeLabRecoverySvc) TriggerLabRecovery(_ context.Context, _ string, _ LabRecoveryTriggerRequest) (recovery.Action, error) {
	f.called = true
	return recovery.Action{}, nil
}

func TestRecoveryEndpointsDisabledByDefaultAndTokenProtected(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// 1. Disabled by default -> 503.
	srvDisabled, err := New(Options{ListenAddr: ":0", Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/incidents/inc-test-0001/recovery-actions", nil)
	rec := httptest.NewRecorder()
	srvDisabled.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled read endpoint: got %d, want 503", rec.Code)
	}
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/inc-test-0001/lab-recoveries", bytes.NewReader([]byte(`{}`)))
	postRec := httptest.NewRecorder()
	srvDisabled.Handler().ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled trigger endpoint: got %d, want 503", postRec.Code)
	}

	// 2. Enabled with operator token -> missing or wrong token returns 403 and NEVER invokes service.
	fakeSvc := &fakeLabRecoverySvc{}
	srvEnabled, err := New(Options{
		ListenAddr:     ":0",
		Logger:         logger,
		LabRecoverySvc: fakeSvc,
		OperatorToken:  "test-operator-token-0123456789abcdef",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"", "wrong-token"} {
		pr := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/inc-test-0001/lab-recoveries", bytes.NewReader([]byte(`{}`)))
		if tok != "" {
			pr.Header.Set(operatorTokenHeader, tok)
		}
		rw := httptest.NewRecorder()
		srvEnabled.Handler().ServeHTTP(rw, pr)
		if rw.Code != http.StatusForbidden {
			t.Fatalf("token %q: got %d, want 403", tok, rw.Code)
		}
	}
	if fakeSvc.called {
		t.Fatal("LabRecoverySvc must never be called without valid operator token")
	}

	// 3. GET on POST-only endpoint returns 405 with Allow: POST.
	gr := httptest.NewRequest(http.MethodGet, "/api/v1/incidents/inc-test-0001/lab-recoveries", nil)
	gw := httptest.NewRecorder()
	srvEnabled.Handler().ServeHTTP(gw, gr)
	if gw.Code != http.StatusMethodNotAllowed || gw.Header().Get("Allow") != "POST" {
		t.Fatalf("GET on lab-recoveries: got code=%d Allow=%q", gw.Code, gw.Header().Get("Allow"))
	}
}
