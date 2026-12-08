package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv, err := New(Options{
		ListenAddr:      "127.0.0.1:0",
		ServiceName:     "chaospilot-api",
		Version:         "0.1.0-test",
		ShutdownTimeout: 2 * time.Second,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	return srv
}

func assertJSONContentType(t *testing.T, headers http.Header) {
	t.Helper()

	got := headers.Get("Content-Type")
	want := "application/json; charset=utf-8"
	if got != want {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
}

func decodeJSONMap(t *testing.T, body []byte) map[string]any {
	t.Helper()

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("invalid JSON body %q: %v", string(body), err)
	}
	return payload
}

func TestEndpointsSuccess(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)

	tests := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantFields map[string]string
	}{
		{
			name:       "GET /healthz",
			method:     http.MethodGet,
			target:     "/healthz",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{
				"status": "alive",
			},
		},
		{
			name:       "GET /readyz when ready",
			method:     http.MethodGet,
			target:     "/readyz",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{
				"status": "ready",
			},
		},
		{
			name:       "GET /",
			method:     http.MethodGet,
			target:     "/",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{
				"service": "chaospilot-api",
				"version": "0.1.0-test",
				"status":  "ok",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertJSONContentType(t, rec.Header())

			payload := decodeJSONMap(t, rec.Body.Bytes())
			if len(payload) != len(tc.wantFields) {
				t.Fatalf("payload field count = %d, want %d (%v)", len(payload), len(tc.wantFields), payload)
			}
			for key, wantVal := range tc.wantFields {
				if gotVal, ok := payload[key].(string); !ok || gotVal != wantVal {
					t.Fatalf("payload[%q] = %v, want %q", key, payload[key], wantVal)
				}
			}
		})
	}
}

func TestReadyzStateTransitions(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)

	checkReady := func(wantCode int, wantStatus string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != wantCode {
			t.Fatalf("status = %d, want %d (body: %s)", rec.Code, wantCode, rec.Body.String())
		}
		assertJSONContentType(t, rec.Header())
		payload := decodeJSONMap(t, rec.Body.Bytes())
		if payload["status"] != wantStatus {
			t.Fatalf("payload[status] = %v, want %q", payload["status"], wantStatus)
		}
	}

	checkReady(http.StatusOK, "ready")

	srv.SetReady(false)
	if srv.IsReady() {
		t.Fatal("expected IsReady() to be false after SetReady(false)")
	}
	checkReady(http.StatusServiceUnavailable, "not_ready")

	srv.SetReady(true)
	if !srv.IsReady() {
		t.Fatal("expected IsReady() to be true after SetReady(true)")
	}
	checkReady(http.StatusOK, "ready")
}

func TestHTTPErrors(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)

	tests := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantError  string
		wantAllow  string
	}{
		{
			name:       "unknown path GET",
			method:     http.MethodGet,
			target:     "/unknown",
			wantStatus: http.StatusNotFound,
			wantError:  "not_found",
		},
		{
			name:       "nested unknown path POST",
			method:     http.MethodPost,
			target:     "/api/v1/incidents",
			wantStatus: http.StatusNotFound,
			wantError:  "not_found",
		},
		{
			name:       "POST /healthz returns 405",
			method:     http.MethodPost,
			target:     "/healthz",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
			wantAllow:  "GET, HEAD",
		},
		{
			name:       "PUT /readyz returns 405",
			method:     http.MethodPut,
			target:     "/readyz",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
			wantAllow:  "GET, HEAD",
		},
		{
			name:       "DELETE / returns 405",
			method:     http.MethodDelete,
			target:     "/",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
			wantAllow:  "GET, HEAD",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertJSONContentType(t, rec.Header())

			if tc.wantAllow != "" {
				if gotAllow := rec.Header().Get("Allow"); gotAllow != tc.wantAllow {
					t.Fatalf("Allow header = %q, want %q", gotAllow, tc.wantAllow)
				}
			}

			payload := decodeJSONMap(t, rec.Body.Bytes())
			if payload["error"] != tc.wantError {
				t.Fatalf("payload[error] = %v, want %q", payload["error"], tc.wantError)
			}
			if msg, ok := payload["message"].(string); !ok || msg == "" {
				t.Fatalf("expected non-empty error message, got %v", payload["message"])
			}
		})
	}
}

func TestServerTimeoutsConfigured(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)
	if srv.httpServer.ReadHeaderTimeout <= 0 ||
		srv.httpServer.ReadTimeout <= 0 ||
		srv.httpServer.WriteTimeout <= 0 ||
		srv.httpServer.IdleTimeout <= 0 {
		t.Fatalf("expected all HTTP server timeouts to be positive, got %+v", srv.httpServer)
	}
}

func TestGracefulShutdownLifecycle(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind ephemeral listener: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ctx, ln)
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	baseURL := "http://" + ln.Addr().String()

	resp, err := client.Get(baseURL + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz before shutdown failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /readyz status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	cancel()

	select {
	case err := <-serveErrCh:
		if err != nil {
			t.Fatalf("Serve returned unexpected error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}

	if srv.IsReady() {
		t.Fatal("expected server readiness to be false after shutdown")
	}

	if resp, err := client.Get(baseURL + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected connection error after server shutdown, but request succeeded")
	}
}

func TestNewValidationErrors(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	if _, err := New(Options{ListenAddr: ":8080"}); err == nil {
		t.Fatal("expected error when Logger is nil")
	}
	if _, err := New(Options{Logger: logger}); err == nil {
		t.Fatal("expected error when ListenAddr is empty")
	}
}

func TestHEADRequestsMatchGETHeadersWithoutBody(t *testing.T) {
	t.Parallel()

	targets := []struct {
		name       string
		target     string
		ready      bool
		wantStatus int
	}{
		{name: "HEAD /healthz", target: "/healthz", ready: true, wantStatus: http.StatusOK},
		{name: "HEAD /readyz ready", target: "/readyz", ready: true, wantStatus: http.StatusOK},
		{name: "HEAD /readyz not ready", target: "/readyz", ready: false, wantStatus: http.StatusServiceUnavailable},
		{name: "HEAD /", target: "/", ready: true, wantStatus: http.StatusOK},
		{name: "HEAD /unknown", target: "/unknown", ready: true, wantStatus: http.StatusNotFound},
	}

	for _, tc := range targets {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := newTestServer(t)
			srv.SetReady(tc.ready)

			getReq := httptest.NewRequest(http.MethodGet, tc.target, nil)
			getRec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(getRec, getReq)

			headReq := httptest.NewRequest(http.MethodHead, tc.target, nil)
			headRec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(headRec, headReq)

			if headRec.Code != tc.wantStatus {
				t.Fatalf("HEAD status = %d, want %d", headRec.Code, tc.wantStatus)
			}
			if headRec.Code != getRec.Code {
				t.Fatalf("HEAD status = %d, GET status = %d", headRec.Code, getRec.Code)
			}
			assertJSONContentType(t, headRec.Header())

			wantLen := strconv.Itoa(getRec.Body.Len())
			if gotLen := headRec.Header().Get("Content-Length"); gotLen != wantLen {
				t.Fatalf("HEAD Content-Length = %q, want %q", gotLen, wantLen)
			}
			if headRec.Body.Len() != 0 {
				t.Fatalf("expected empty HEAD body, got %q", headRec.Body.String())
			}
		})
	}
}

func TestLoggingMiddlewarePreservesResponseControllerAndFirstStatus(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	srv, err := New(Options{
		ListenAddr: "127.0.0.1:0",
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	wrapped := srv.loggingMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		w.WriteHeader(http.StatusInternalServerError)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("ResponseController.Flush failed through middleware: %v", err)
		}
	}))

	req := httptest.NewRequest(http.MethodGet, "/flush-test", nil)
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)

	if !rec.Flushed {
		t.Fatal("expected underlying ResponseRecorder to be flushed via Unwrap()")
	}

	var logEntry map[string]any
	if err := json.Unmarshal(logBuf.Bytes(), &logEntry); err != nil {
		t.Fatalf("expected JSON log line, got %q: %v", logBuf.String(), err)
	}
	if gotStatus, ok := logEntry["status"].(float64); !ok || int(gotStatus) != http.StatusCreated {
		t.Fatalf("logged status = %v, want %d", logEntry["status"], http.StatusCreated)
	}
}

func TestGracefulShutdownDrainsActiveRequest(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)
	started := make(chan struct{})
	release := make(chan struct{})

	origHandler := srv.httpServer.Handler
	srv.httpServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
			return
		}
		origHandler.ServeHTTP(w, r)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind listener: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ctx, ln)
	}()

	type reqResult struct {
		status int
		err    error
	}
	reqDone := make(chan reqResult, 1)
	go func() {
		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			reqDone <- reqResult{err: err}
			return
		}
		_ = resp.Body.Close()
		reqDone <- reqResult{status: resp.StatusCode}
	}()

	<-started
	cancel()

	deadline := time.Now().Add(2 * time.Second)
	for srv.IsReady() {
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("timed out waiting for readiness to become false during shutdown")
		}
		time.Sleep(time.Millisecond)
	}

	select {
	case err := <-serveErrCh:
		close(release)
		t.Fatalf("Serve returned before active request finished: %v", err)
	default:
	}

	close(release)

	res := <-reqDone
	if res.err != nil {
		t.Fatalf("in-flight request failed during graceful shutdown: %v", res.err)
	}
	if res.status != http.StatusOK {
		t.Fatalf("in-flight request status = %d, want %d", res.status, http.StatusOK)
	}

	if err := <-serveErrCh; err != nil {
		t.Fatalf("Serve returned error after drain: %v", err)
	}
}

func TestGracefulShutdownTimeout(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv, err := New(Options{
		ListenAddr:      "127.0.0.1:0",
		ShutdownTimeout: 50 * time.Millisecond,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	srv.httpServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind listener: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ctx, ln)
	}()

	go func() {
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Get("http://" + ln.Addr().String() + "/hang")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	<-started
	cancel()

	select {
	case err := <-serveErrCh:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded on shutdown timeout, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not abort after ShutdownTimeout")
	}

	if srv.IsReady() {
		t.Fatal("expected IsReady() to be false after shutdown timeout")
	}
}

func TestServeUnexpectedListenerErrorSetsNotReady(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind listener: %v", err)
	}
	_ = ln.Close()

	if err := srv.Serve(context.Background(), ln); err == nil {
		t.Fatal("expected error when serving on closed listener")
	}
	if srv.IsReady() {
		t.Fatal("expected IsReady() to be false after Serve exits with error")
	}
}
