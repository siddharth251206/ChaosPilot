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
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv, err := New(Options{
		ListenAddr:      "127.0.0.1:0",
		ServiceName:     "payment-service",
		Version:         "0.1.0-test",
		MaxPaymentCents: 10000,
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

func TestHealthAndInfoEndpoints(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)

	tests := []struct {
		name       string
		target     string
		wantStatus int
		wantFields map[string]string
	}{
		{
			name:       "GET /healthz",
			target:     "/healthz",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{"status": "alive"},
		},
		{
			name:       "GET /readyz",
			target:     "/readyz",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{"status": "ready"},
		},
		{
			name:       "GET /",
			target:     "/",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{
				"service": "payment-service",
				"version": "0.1.0-test",
				"status":  "ok",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertJSONContentType(t, rec.Header())

			if reqID := rec.Header().Get(requestIDHeader); !strings.HasPrefix(reqID, "req-") || len(reqID) != len("req-")+32 {
				t.Fatalf("expected 128-bit generated X-Request-ID header, got %q", reqID)
			}

			payload := decodeJSONMap(t, rec.Body.Bytes())
			if len(payload) != len(tc.wantFields) {
				t.Fatalf("field count = %d, want %d (%v)", len(payload), len(tc.wantFields), payload)
			}
			for k, want := range tc.wantFields {
				if got, ok := payload[k].(string); !ok || got != want {
					t.Fatalf("payload[%q] = %v, want %q", k, payload[k], want)
				}
			}
		})
	}
}

func TestHEADRequests(t *testing.T) {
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

			if headRec.Code != tc.wantStatus || headRec.Code != getRec.Code {
				t.Fatalf("HEAD status = %d, GET status = %d, want %d", headRec.Code, getRec.Code, tc.wantStatus)
			}
			assertJSONContentType(t, headRec.Header())

			wantLen := strconv.Itoa(getRec.Body.Len())
			if gotLen := headRec.Header().Get("Content-Length"); gotLen != wantLen {
				t.Fatalf("Content-Length = %q, want %q", gotLen, wantLen)
			}
			if headRec.Body.Len() != 0 {
				t.Fatalf("expected empty HEAD body, got %q", headRec.Body.String())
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
		t.Fatal("expected IsReady() to be false")
	}
	checkReady(http.StatusServiceUnavailable, "not_ready")

	srv.SetReady(true)
	if !srv.IsReady() {
		t.Fatal("expected IsReady() to be true")
	}
	checkReady(http.StatusOK, "ready")
}

func TestCreatePaymentApprovalAndDecline(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t) // MaxPaymentCents = 10000

	tests := []struct {
		name       string
		body       string
		wantCode   int
		wantStatus string
		wantReason bool
		wantCents  float64
	}{
		{
			name:       "approves valid payment within limit",
			body:       `{"order_id":"ord-100","amount_cents":2500,"currency":"USD"}`,
			wantCode:   http.StatusOK,
			wantStatus: "approved",
			wantCents:  2500,
		},
		{
			name:       "approves payment at exact limit",
			body:       `{"order_id":"ord-101","amount_cents":10000,"currency":"EUR"}`,
			wantCode:   http.StatusOK,
			wantStatus: "approved",
			wantCents:  10000,
		},
		{
			name:       "declines payment above limit deterministically",
			body:       `{"order_id":"ord-102","amount_cents":10001,"currency":"USD"}`,
			wantCode:   http.StatusPaymentRequired,
			wantStatus: "declined",
			wantReason: true,
			wantCents:  10001,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			assertJSONContentType(t, rec.Header())

			payload := decodeJSONMap(t, rec.Body.Bytes())
			payID, ok := payload["payment_id"].(string)
			if !ok || !strings.HasPrefix(payID, "pay-") || len(payID) != len("pay-")+32 {
				t.Fatalf("unexpected 128-bit payment_id format: %v", payload["payment_id"])
			}
			if payload["status"] != tc.wantStatus {
				t.Fatalf("status = %v, want %q", payload["status"], tc.wantStatus)
			}
			if payload["amount_cents"] != tc.wantCents {
				t.Fatalf("amount_cents = %v, want %v", payload["amount_cents"], tc.wantCents)
			}
			if tc.wantReason {
				if reason, ok := payload["reason"].(string); !ok || reason == "" {
					t.Fatalf("expected non-empty decline reason, got %v", payload["reason"])
				}
			} else if _, exists := payload["reason"]; exists {
				t.Fatalf("did not expect reason field on approved payment, got %v", payload["reason"])
			}
		})
	}

	// Verify two requests generate distinct crypto/rand payment IDs.
	req1 := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(`{"order_id":"ord-a","amount_cents":100,"currency":"USD"}`))
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)

	req2 := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(`{"order_id":"ord-b","amount_cents":100,"currency":"USD"}`))
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)

	p1 := decodeJSONMap(t, rec1.Body.Bytes())["payment_id"]
	p2 := decodeJSONMap(t, rec2.Body.Bytes())["payment_id"]
	if p1 == p2 {
		t.Fatalf("expected distinct payment IDs, both were %v", p1)
	}
}

func TestCreatePaymentValidationAndSizeErrors(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)

	oversizedOrderID := strings.Repeat("a", maxRequestBodyBytes+1024)
	tooLongOrderID := strings.Repeat("x", maxOrderIDLength+1)

	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantError  string
	}{
		{
			name:       "empty body",
			body:       "",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "JSON null body",
			body:       "null",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "malformed JSON",
			body:       `{"order_id":"ord-1",`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "wrong field type does not leak Go struct names",
			body:       `{"order_id":"ord-1","amount_cents":"100","currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "unknown field rejected",
			body:       `{"order_id":"ord-1","amount_cents":100,"currency":"USD","extra":"nope"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "trailing JSON object rejected",
			body:       `{"order_id":"ord-1","amount_cents":100,"currency":"USD"}{"order_id":"ord-2"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "trailing non-JSON bytes rejected",
			body:       `{"order_id":"ord-1","amount_cents":100,"currency":"USD"} garbage`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "missing order_id",
			body:       `{"order_id":"  ","amount_cents":100,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "too long order_id",
			body:       `{"order_id":"` + tooLongOrderID + `","amount_cents":100,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "control char in order_id",
			body:       "{\"order_id\":\"ord-1\\n2\",\"amount_cents\":100,\"currency\":\"USD\"}",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "zero amount_cents",
			body:       `{"order_id":"ord-1","amount_cents":0,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "negative amount_cents",
			body:       `{"order_id":"ord-1","amount_cents":-50,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "lowercase currency rejected",
			body:       `{"order_id":"ord-1","amount_cents":100,"currency":"usd"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "invalid currency length rejected",
			body:       `{"order_id":"ord-1","amount_cents":100,"currency":"US"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "oversized body rejected with 413",
			body:       `{"order_id":"` + oversizedOrderID + `","amount_cents":100,"currency":"USD"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantError:  "payload_too_large",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertJSONContentType(t, rec.Header())

			payload := decodeJSONMap(t, rec.Body.Bytes())
			if payload["error"] != tc.wantError {
				t.Fatalf("error = %v, want %q", payload["error"], tc.wantError)
			}
			msg, ok := payload["message"].(string)
			if !ok || msg == "" {
				t.Fatalf("expected non-empty message, got %v", payload["message"])
			}
			if strings.Contains(msg, "paymentRequest") || strings.Contains(msg, "int64") {
				t.Fatalf("error message leaked internal type details: %q", msg)
			}
		})
	}
}

func TestRequestIDValidationPropagationAndLogging(t *testing.T) {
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

	// 1. Valid inbound X-Request-ID is echoed and logged.
	const validID = "trace-order_01.alpha"
	req1 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req1.Header.Set(requestIDHeader, validID)
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)

	if got := rec1.Header().Get(requestIDHeader); got != validID {
		t.Fatalf("X-Request-ID = %q, want %q", got, validID)
	}

	// 2. Absent X-Request-ID generates a 128-bit req- ID.
	req2 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)

	generatedID := rec2.Header().Get(requestIDHeader)
	if !strings.HasPrefix(generatedID, "req-") || len(generatedID) != len("req-")+32 {
		t.Fatalf("expected 128-bit generated req- ID, got %q", generatedID)
	}

	// 3. Invalid inbound X-Request-ID (whitespace/control chars/too long) is replaced.
	for _, invalidID := range []string{"bad id", "bad\nid", "bad/id", strings.Repeat("a", maxRequestIDLength+1)} {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set(requestIDHeader, invalidID)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		got := rec.Header().Get(requestIDHeader)
		if got == invalidID || !strings.HasPrefix(got, "req-") || len(got) != len("req-")+32 {
			t.Fatalf("invalid ID %q was not replaced safely, got %q", invalidID, got)
		}
	}

	// 4. Duplicate X-Request-ID headers are rejected and replaced with a fresh 128-bit req- ID.
	dupReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	dupReq.Header.Add(requestIDHeader, "first-valid-id")
	dupReq.Header.Add(requestIDHeader, "second-valid-id")
	dupRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dupRec, dupReq)

	dupGot := dupRec.Header().Get(requestIDHeader)
	if dupGot == "first-valid-id" || dupGot == "second-valid-id" || !strings.HasPrefix(dupGot, "req-") || len(dupGot) != len("req-")+32 {
		t.Fatalf("expected duplicate X-Request-ID headers to be replaced, got %q", dupGot)
	}

	// Verify structured log lines include request_id.
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected multiple log lines, got %d", len(lines))
	}
	firstLog := decodeJSONMap(t, []byte(lines[0]))
	if firstLog["request_id"] != validID {
		t.Fatalf("logged request_id = %v, want %q", firstLog["request_id"], validID)
	}
	secondLog := decodeJSONMap(t, []byte(lines[1]))
	if secondLog["request_id"] != generatedID {
		t.Fatalf("logged request_id = %v, want %q", secondLog["request_id"], generatedID)
	}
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
			name:       "unknown path POST",
			method:     http.MethodPost,
			target:     "/v1/unknown",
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
			name:       "DELETE /readyz returns 405",
			method:     http.MethodDelete,
			target:     "/readyz",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
			wantAllow:  "GET, HEAD",
		},
		{
			name:       "PUT / returns 405",
			method:     http.MethodPut,
			target:     "/",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
			wantAllow:  "GET, HEAD",
		},
		{
			name:       "GET /payments returns 405",
			method:     http.MethodGet,
			target:     "/payments",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
			wantAllow:  "POST",
		},
		{
			name:       "POST /metrics returns 405",
			method:     http.MethodPost,
			target:     "/metrics",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
			wantAllow:  "GET",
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
		})
	}
}

func TestMiddlewarePreservesResponseControllerAndFirstStatus(t *testing.T) {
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

	wrapped := srv.requestMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		w.WriteHeader(http.StatusInternalServerError)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("ResponseController.Flush failed: %v", err)
		}
	}))

	req := httptest.NewRequest(http.MethodGet, "/flush-test", nil)
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)

	if !rec.Flushed {
		t.Fatal("expected ResponseRecorder to be flushed via Unwrap()")
	}

	logEntry := decodeJSONMap(t, logBuf.Bytes())
	if got, ok := logEntry["status"].(float64); !ok || int(got) != http.StatusCreated {
		t.Fatalf("logged status = %v, want %d", logEntry["status"], http.StatusCreated)
	}
}

func TestServerTimeoutsAndGracefulShutdown(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)
	if srv.httpServer.ReadHeaderTimeout <= 0 ||
		srv.httpServer.ReadTimeout <= 0 ||
		srv.httpServer.WriteTimeout <= 0 ||
		srv.httpServer.IdleTimeout <= 0 {
		t.Fatalf("expected all HTTP server timeouts to be positive, got %+v", srv.httpServer)
	}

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

	// Exercise live HTTP POST /payments before shutdown.
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: 3 * time.Second, Transport: tr}
	baseURL := "http://" + ln.Addr().String()

	payReq, err := http.NewRequest(http.MethodPost, baseURL+"/payments", strings.NewReader(`{"order_id":"ord-live","amount_cents":500,"currency":"USD"}`))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	payReq.Header.Set("Content-Type", "application/json")
	payReq.Header.Set(requestIDHeader, "live-check-1")

	payResp, err := client.Do(payReq)
	if err != nil {
		t.Fatalf("live POST /payments failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, payResp.Body)
	_ = payResp.Body.Close()
	if payResp.StatusCode != http.StatusOK {
		t.Fatalf("live POST /payments status = %d, want 200", payResp.StatusCode)
	}
	if payResp.Header.Get(requestIDHeader) != "live-check-1" {
		t.Fatalf("live X-Request-ID = %q, want live-check-1", payResp.Header.Get(requestIDHeader))
	}

	// Start in-flight slow request and initiate shutdown.
	type reqResult struct {
		status int
		err    error
	}
	slowDone := make(chan reqResult, 1)
	go func() {
		resp, err := client.Get(baseURL + "/slow")
		if err != nil {
			slowDone <- reqResult{err: err}
			return
		}
		_ = resp.Body.Close()
		slowDone <- reqResult{status: resp.StatusCode}
	}()

	<-started
	cancel()

	deadline := time.Now().Add(2 * time.Second)
	for srv.IsReady() {
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("timed out waiting for readiness to become false")
		}
		time.Sleep(time.Millisecond)
	}

	select {
	case err := <-serveErrCh:
		close(release)
		t.Fatalf("Serve exited prematurely while request was in flight: %v", err)
	default:
	}

	close(release)

	res := <-slowDone
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("in-flight request failed: status=%d err=%v", res.status, res.err)
	}

	if err := <-serveErrCh; err != nil {
		t.Fatalf("Serve returned error after drain: %v", err)
	}

	if resp, err := client.Get(baseURL + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected connection failure after shutdown")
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
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not respect ShutdownTimeout")
	}

	if srv.IsReady() {
		t.Fatal("expected IsReady() to be false after shutdown timeout")
	}
}

func TestNewValidationErrors(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	if _, err := New(Options{ListenAddr: ":8082"}); err == nil {
		t.Fatal("expected error when Logger is nil")
	}
	if _, err := New(Options{Logger: logger, ListenAddr: ""}); err == nil {
		t.Fatal("expected error when ListenAddr is empty")
	}
	if _, err := New(Options{Logger: logger, ListenAddr: "   "}); err == nil {
		t.Fatal("expected error when ListenAddr is whitespace")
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

func scrapeMetrics(t *testing.T, srv *Server) map[string]*dto.MetricFamily {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("GET /metrics Content-Type = %q, want text/plain...", ct)
	}
	if reqID := rec.Header().Get(requestIDHeader); !strings.HasPrefix(reqID, "req-") {
		t.Fatalf("GET /metrics missing X-Request-ID header, got %q", reqID)
	}

	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("parse /metrics output: %v\nbody:\n%s", err, rec.Body.String())
	}
	return families
}

func findMetricByLabels(fam *dto.MetricFamily, want map[string]string) *dto.Metric {
	if fam == nil {
		return nil
	}
	for _, m := range fam.GetMetric() {
		if len(m.GetLabel()) != len(want) {
			continue
		}
		matched := true
		for _, lp := range m.GetLabel() {
			if want[lp.GetName()] != lp.GetValue() {
				matched = false
				break
			}
		}
		if matched {
			return m
		}
	}
	return nil
}

func TestMetricsEndpointAndBusinessInstrumentation(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t) // MaxPaymentCents = 10000

	// Exercise monitoring and unknown endpoints first; they must not appear in business metrics.
	for _, target := range []string{"/healthz", "/readyz", "/", "/unknown-route", "/metrics"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
	}

	initial := scrapeMetrics(t, srv)
	if fam := initial["http_requests_total"]; fam != nil && len(fam.GetMetric()) != 0 {
		t.Fatalf("monitoring/unknown routes incremented business counter: %+v", fam.GetMetric())
	}
	if fam := initial["http_request_duration_seconds"]; fam != nil && len(fam.GetMetric()) != 0 {
		t.Fatalf("monitoring/unknown routes recorded business duration: %+v", fam.GetMetric())
	}

	// Send approved (200x2), declined (402x1), malformed (400x1), oversized (413x1),
	// unsupported GET (405x1), and custom method BREW (405x1 -> sanitized "unknown").
	cases := []struct {
		method string
		body   string
		want   int
	}{
		{method: http.MethodPost, body: `{"order_id":"ord-m1","amount_cents":2500,"currency":"USD"}`, want: http.StatusOK},
		{method: http.MethodPost, body: `{"order_id":"ord-m2","amount_cents":5000,"currency":"EUR"}`, want: http.StatusOK},
		{method: http.MethodPost, body: `{"order_id":"ord-m3","amount_cents":25000,"currency":"USD"}`, want: http.StatusPaymentRequired},
		{method: http.MethodPost, body: `{"order_id":"ord-m4","amount_cents":-1,"currency":"USD"}`, want: http.StatusBadRequest},
		{method: http.MethodPost, body: `{"order_id":"` + strings.Repeat("a", maxRequestBodyBytes+1024) + `","amount_cents":100,"currency":"USD"}`, want: http.StatusRequestEntityTooLarge},
		{method: http.MethodGet, body: "", want: http.StatusMethodNotAllowed},
		{method: "BREW", body: "", want: http.StatusMethodNotAllowed},
	}

	for _, tc := range cases {
		var bodyReader io.Reader
		if tc.body != "" {
			bodyReader = strings.NewReader(tc.body)
		}
		req := httptest.NewRequest(tc.method, "/payments", bodyReader)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s /payments status = %d, want %d (body: %s)", tc.method, rec.Code, tc.want, rec.Body.String())
		}
	}

	families := scrapeMetrics(t, srv)

	reqFam := families["http_requests_total"]
	if reqFam == nil {
		t.Fatal("missing http_requests_total metric family")
	}

	wantCounts := []struct {
		labels map[string]string
		count  float64
	}{
		{labels: map[string]string{"method": "post", "route": "/payments", "code": "200"}, count: 2},
		{labels: map[string]string{"method": "post", "route": "/payments", "code": "402"}, count: 1},
		{labels: map[string]string{"method": "post", "route": "/payments", "code": "400"}, count: 1},
		{labels: map[string]string{"method": "post", "route": "/payments", "code": "413"}, count: 1},
		{labels: map[string]string{"method": "get", "route": "/payments", "code": "405"}, count: 1},
		{labels: map[string]string{"method": "unknown", "route": "/payments", "code": "405"}, count: 1},
	}
	for _, want := range wantCounts {
		m := findMetricByLabels(reqFam, want.labels)
		if m == nil {
			t.Fatalf("missing counter series for labels %v", want.labels)
		}
		if got := m.GetCounter().GetValue(); got != want.count {
			t.Fatalf("counter %v = %v, want %v", want.labels, got, want.count)
		}
	}
	if len(reqFam.GetMetric()) != len(wantCounts) {
		t.Fatalf("unexpected counter series count = %d, want %d", len(reqFam.GetMetric()), len(wantCounts))
	}

	durFam := families["http_request_duration_seconds"]
	if durFam == nil {
		t.Fatal("missing http_request_duration_seconds metric family")
	}
	wantDurations := []struct {
		labels map[string]string
		count  uint64
	}{
		{labels: map[string]string{"method": "post", "route": "/payments"}, count: 5},
		{labels: map[string]string{"method": "get", "route": "/payments"}, count: 1},
		{labels: map[string]string{"method": "unknown", "route": "/payments"}, count: 1},
	}
	for _, want := range wantDurations {
		m := findMetricByLabels(durFam, want.labels)
		if m == nil {
			t.Fatalf("missing histogram series for labels %v", want.labels)
		}
		if got := m.GetHistogram().GetSampleCount(); got != want.count {
			t.Fatalf("histogram %v sample count = %d, want %d", want.labels, got, want.count)
		}
	}

	inFlightFam := families["http_requests_in_flight"]
	if inFlightFam == nil || len(inFlightFam.GetMetric()) != 1 {
		t.Fatalf("expected single http_requests_in_flight gauge, got %+v", inFlightFam)
	}
	if got := inFlightFam.GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("in-flight gauge after requests = %v, want 0", got)
	}
}

func TestMetricsRegistryIsolationBetweenServers(t *testing.T) {
	t.Parallel()

	srv1 := newTestServer(t)
	srv2 := newTestServer(t)

	req := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(`{"order_id":"ord-iso","amount_cents":500,"currency":"USD"}`))
	rec := httptest.NewRecorder()
	srv1.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	fam1 := scrapeMetrics(t, srv1)["http_requests_total"]
	if m := findMetricByLabels(fam1, map[string]string{"method": "post", "route": "/payments", "code": "200"}); m == nil || m.GetCounter().GetValue() != 1 {
		t.Fatalf("expected srv1 count 1, got %+v", fam1)
	}

	fam2 := scrapeMetrics(t, srv2)["http_requests_total"]
	if fam2 != nil && len(fam2.GetMetric()) != 0 {
		t.Fatalf("expected srv2 registry to be empty, got %+v", fam2.GetMetric())
	}
}

func TestConcurrentPaymentMetrics(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t) // MaxPaymentCents = 10000

	const perOutcome = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(perOutcome * 2)

	for i := 0; i < perOutcome; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			body := `{"order_id":"ord-ok-` + strconv.Itoa(idx) + `","amount_cents":500,"currency":"USD"}`
			req := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(body))
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("expected 200, got %d", rec.Code)
			}
		}(i)

		go func(idx int) {
			defer wg.Done()
			<-start
			body := `{"order_id":"ord-dec-` + strconv.Itoa(idx) + `","amount_cents":20000,"currency":"USD"}`
			req := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(body))
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusPaymentRequired {
				t.Errorf("expected 402, got %d", rec.Code)
			}
		}(i)
	}

	close(start)
	wg.Wait()

	families := scrapeMetrics(t, srv)
	reqFam := families["http_requests_total"]
	m200 := findMetricByLabels(reqFam, map[string]string{"method": "post", "route": "/payments", "code": "200"})
	m402 := findMetricByLabels(reqFam, map[string]string{"method": "post", "route": "/payments", "code": "402"})
	if m200 == nil || m200.GetCounter().GetValue() != perOutcome {
		t.Fatalf("concurrent 200 count = %v, want %d", m200, perOutcome)
	}
	if m402 == nil || m402.GetCounter().GetValue() != perOutcome {
		t.Fatalf("concurrent 402 count = %v, want %d", m402, perOutcome)
	}

	durFam := families["http_request_duration_seconds"]
	mDur := findMetricByLabels(durFam, map[string]string{"method": "post", "route": "/payments"})
	if mDur == nil || mDur.GetHistogram().GetSampleCount() != perOutcome*2 {
		t.Fatalf("concurrent duration sample count = %v, want %d", mDur, perOutcome*2)
	}

	if got := families["http_requests_in_flight"].GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("in-flight gauge after concurrency = %v, want 0", got)
	}
}

func TestServerPanicMetricsExposition(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t)

	panickingRoute := srv.requestMiddleware(srv.metrics.Instrument("/payments", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("handler-crash")
	})))

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		panickingRoute.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/payments", nil))
	}()
	if recovered != "handler-crash" {
		t.Fatalf("expected panic propagation, got %v", recovered)
	}

	families := scrapeMetrics(t, srv)
	if m := findMetricByLabels(families["http_requests_total"], map[string]string{"method": "post", "route": "/payments", "code": "500"}); m == nil || m.GetCounter().GetValue() != 1 {
		t.Fatalf("expected http_requests_total{code=500}=1, got %+v", families["http_requests_total"])
	}
	if m := findMetricByLabels(families["http_request_panics_total"], map[string]string{"method": "post", "route": "/payments", "code": "500", "committed": "false"}); m == nil || m.GetCounter().GetValue() != 1 {
		t.Fatalf("expected http_request_panics_total{code=500,committed=false}=1, got %+v", families["http_request_panics_total"])
	}
	if m := findMetricByLabels(families["http_request_duration_seconds"], map[string]string{"method": "post", "route": "/payments"}); m == nil || m.GetHistogram().GetSampleCount() != 1 {
		t.Fatalf("expected 1 duration observation, got %+v", families["http_request_duration_seconds"])
	}
	if got := families["http_requests_in_flight"].GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("in-flight after panic = %v, want 0", got)
	}
}
