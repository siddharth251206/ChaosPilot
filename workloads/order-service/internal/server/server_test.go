package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/client"
	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/metrics"
)

type stubPaymentProcessor struct {
	fn          func(ctx context.Context, req client.PaymentRequest, requestID string) (client.PaymentResult, error)
	closedCount atomic.Int32
}

func (s *stubPaymentProcessor) ProcessPayment(ctx context.Context, req client.PaymentRequest, requestID string) (client.PaymentResult, error) {
	return s.fn(ctx, req, requestID)
}

func (s *stubPaymentProcessor) CloseIdleConnections() {
	s.closedCount.Add(1)
}

func defaultApprovedStub() *stubPaymentProcessor {
	return &stubPaymentProcessor{
		fn: func(_ context.Context, req client.PaymentRequest, _ string) (client.PaymentResult, error) {
			return client.PaymentResult{
				PaymentID:   "pay-1234567890abcdef1234567890abcdef",
				OrderID:     req.OrderID,
				AmountCents: req.AmountCents,
				Currency:    req.Currency,
				Status:      "approved",
			}, nil
		},
	}
}

func newTestServer(t *testing.T, proc PaymentProcessor) *Server {
	t.Helper()

	if proc == nil {
		proc = defaultApprovedStub()
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv, err := New(Options{
		ListenAddr:      "127.0.0.1:0",
		ServiceName:     "order-service",
		Version:         "0.1.0-test",
		PaymentTimeout:  2 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		PaymentClient:   proc,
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

	srv := newTestServer(t, nil)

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
				"service": "order-service",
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

			srv := newTestServer(t, nil)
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

	srv := newTestServer(t, nil)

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
	checkReady(http.StatusServiceUnavailable, "not_ready")

	srv.SetReady(true)
	checkReady(http.StatusOK, "ready")
}

func TestCreateOrderSuccessAndDecline(t *testing.T) {
	t.Parallel()

	t.Run("successful order creation", func(t *testing.T) {
		t.Parallel()

		var capturedReq client.PaymentRequest
		var capturedReqID string
		proc := &stubPaymentProcessor{
			fn: func(_ context.Context, req client.PaymentRequest, requestID string) (client.PaymentResult, error) {
				capturedReq = req
				capturedReqID = requestID
				return client.PaymentResult{
					PaymentID:   "pay-abcdef0123456789abcdef0123456789",
					OrderID:     req.OrderID,
					AmountCents: req.AmountCents,
					Currency:    req.Currency,
					Status:      "approved",
				}, nil
			},
		}
		srv := newTestServer(t, proc)

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"cust-123","item_id":"sku-keyboard","quantity":2,"amount_cents":2500,"currency":"USD"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(requestIDHeader, "order-trace-01")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
		}
		assertJSONContentType(t, rec.Header())
		if rec.Header().Get(requestIDHeader) != "order-trace-01" {
			t.Fatalf("X-Request-ID = %q, want order-trace-01", rec.Header().Get(requestIDHeader))
		}
		if capturedReqID != "order-trace-01" {
			t.Fatalf("forwarded request ID = %q, want order-trace-01", capturedReqID)
		}

		payload := decodeJSONMap(t, rec.Body.Bytes())
		ordID, ok := payload["order_id"].(string)
		if !ok || !strings.HasPrefix(ordID, "ord-") || len(ordID) != len("ord-")+32 {
			t.Fatalf("unexpected 128-bit order_id format: %v", payload["order_id"])
		}
		if capturedReq.OrderID != ordID || capturedReq.AmountCents != 2500 || capturedReq.Currency != "USD" {
			t.Fatalf("unexpected payment request sent: %+v", capturedReq)
		}
		if payload["status"] != "confirmed" {
			t.Fatalf("status = %v, want confirmed", payload["status"])
		}
		if payload["payment_id"] != "pay-abcdef0123456789abcdef0123456789" {
			t.Fatalf("payment_id = %v", payload["payment_id"])
		}
	})

	t.Run("declined payment maps to 402 payment_declined", func(t *testing.T) {
		t.Parallel()

		proc := &stubPaymentProcessor{
			fn: func(_ context.Context, req client.PaymentRequest, _ string) (client.PaymentResult, error) {
				return client.PaymentResult{
					PaymentID:   "pay-declined0000000000000000000000",
					OrderID:     req.OrderID,
					AmountCents: req.AmountCents,
					Currency:    req.Currency,
					Status:      "declined",
					Reason:      "amount exceeds single-transaction limit",
				}, nil
			},
		}
		srv := newTestServer(t, proc)

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"cust-123","item_id":"sku-keyboard","quantity":1,"amount_cents":2500000,"currency":"USD"}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusPaymentRequired {
			t.Fatalf("status = %d, want 402 (body: %s)", rec.Code, rec.Body.String())
		}
		assertJSONContentType(t, rec.Header())

		payload := decodeJSONMap(t, rec.Body.Bytes())
		if payload["status"] != "payment_declined" {
			t.Fatalf("status = %v, want payment_declined", payload["status"])
		}
		if payload["reason"] != "amount exceeds single-transaction limit" {
			t.Fatalf("reason = %v", payload["reason"])
		}
	})
}

func TestCreateOrderDependencyFailureAndCallerCancel(t *testing.T) {
	t.Parallel()

	t.Run("payment unavailable maps to 502", func(t *testing.T) {
		t.Parallel()

		proc := &stubPaymentProcessor{
			fn: func(_ context.Context, _ client.PaymentRequest, _ string) (client.PaymentResult, error) {
				return client.PaymentResult{}, fmt.Errorf("%w: connection refused", client.ErrPaymentUnavailable)
			},
		}
		srv := newTestServer(t, proc)

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"cust-1","item_id":"sku-1","quantity":1,"amount_cents":500,"currency":"USD"}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502 (body: %s)", rec.Code, rec.Body.String())
		}
		payload := decodeJSONMap(t, rec.Body.Bytes())
		if payload["error"] != "payment_unavailable" {
			t.Fatalf("error = %v, want payment_unavailable", payload["error"])
		}
	})

	t.Run("payment timeout returns 504 payment_outcome_unknown with order_id and no retry", func(t *testing.T) {
		t.Parallel()

		var attempts atomic.Int32
		proc := &stubPaymentProcessor{
			fn: func(_ context.Context, _ client.PaymentRequest, _ string) (client.PaymentResult, error) {
				attempts.Add(1)
				return client.PaymentResult{}, fmt.Errorf("%w: deadline exceeded", client.ErrPaymentTimeout)
			},
		}
		srv := newTestServer(t, proc)

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"cust-1","item_id":"sku-1","quantity":1,"amount_cents":500,"currency":"USD"}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want 504 (body: %s)", rec.Code, rec.Body.String())
		}
		if attempts.Load() != 1 {
			t.Fatalf("expected 1 payment attempt (no retries), got %d", attempts.Load())
		}

		payload := decodeJSONMap(t, rec.Body.Bytes())
		if payload["error"] != "payment_outcome_unknown" {
			t.Fatalf("error = %v, want payment_outcome_unknown", payload["error"])
		}
		ordID, ok := payload["order_id"].(string)
		if !ok || !strings.HasPrefix(ordID, "ord-") || len(ordID) != len("ord-")+32 {
			t.Fatalf("expected generated 128-bit order_id on uncertain outcome, got %v", payload["order_id"])
		}
		msg, _ := payload["message"].(string)
		if strings.Contains(strings.ToLower(msg), "declined") || strings.Contains(strings.ToLower(msg), "reversed") {
			t.Fatalf("timeout message must not claim declined or reversed: %q", msg)
		}
	})

	t.Run("caller cancellation is distinguished from payment outage", func(t *testing.T) {
		t.Parallel()

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
		ctx, cancel := context.WithCancel(context.Background())

		proc := &stubPaymentProcessor{
			fn: func(callCtx context.Context, _ client.PaymentRequest, _ string) (client.PaymentResult, error) {
				cancel()
				return client.PaymentResult{}, fmt.Errorf("%w: %w", client.ErrCallerCanceled, callCtx.Err())
			},
		}
		srv, err := New(Options{
			ListenAddr:    "127.0.0.1:0",
			PaymentClient: proc,
			Logger:        logger,
		})
		if err != nil {
			t.Fatalf("new server: %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"cust-1","item_id":"sku-1","quantity":1,"amount_cents":500,"currency":"USD"}`)).WithContext(ctx)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Body.Len() != 0 {
			t.Fatalf("expected no response body on caller disconnect, got %q", rec.Body.String())
		}
		logText := logBuf.String()
		if strings.Contains(logText, `"level":"ERROR"`) {
			t.Fatalf("caller cancel must not be logged as ERROR outage: %s", logText)
		}
		lines := strings.Split(strings.TrimSpace(logText), "\n")
		if len(lines) < 2 {
			t.Fatalf("expected cancellation and access log lines, got %q", logText)
		}
		accessLog := decodeJSONMap(t, []byte(lines[len(lines)-1]))
		if accessLog["canceled"] != true {
			t.Fatalf("expected access log canceled=true, got %v", accessLog["canceled"])
		}
		if status, ok := accessLog["status"].(float64); !ok || int(status) != 499 {
			t.Fatalf("expected access log status=499, got %v", accessLog["status"])
		}
	})

	t.Run("unexpected payment status maps to 502", func(t *testing.T) {
		t.Parallel()

		proc := &stubPaymentProcessor{
			fn: func(_ context.Context, req client.PaymentRequest, _ string) (client.PaymentResult, error) {
				return client.PaymentResult{
					PaymentID:   "pay-1",
					OrderID:     req.OrderID,
					AmountCents: req.AmountCents,
					Currency:    req.Currency,
					Status:      "unexpected",
				}, nil
			},
		}
		srv := newTestServer(t, proc)

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"cust-1","item_id":"sku-1","quantity":1,"amount_cents":500,"currency":"USD"}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})
}

func TestCreateOrderValidationAndSizeErrors(t *testing.T) {
	t.Parallel()

	var called atomic.Int32
	proc := &stubPaymentProcessor{
		fn: func(_ context.Context, req client.PaymentRequest, _ string) (client.PaymentResult, error) {
			called.Add(1)
			return client.PaymentResult{}, nil
		},
	}
	srv := newTestServer(t, proc)

	oversizedCustomer := strings.Repeat("a", maxRequestBodyBytes+1024)
	tooLongID := strings.Repeat("x", maxIDLength+1)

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
			name:       "null body",
			body:       "null",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "malformed JSON",
			body:       `{"customer_id":"c1",`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "wrong field type",
			body:       `{"customer_id":"c1","item_id":"i1","quantity":"2","amount_cents":500,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "unknown field rejected",
			body:       `{"customer_id":"c1","item_id":"i1","quantity":2,"amount_cents":500,"currency":"USD","extra":true}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "trailing JSON rejected",
			body:       `{"customer_id":"c1","item_id":"i1","quantity":2,"amount_cents":500,"currency":"USD"}{"extra":1}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "empty customer_id",
			body:       `{"customer_id":" ","item_id":"i1","quantity":2,"amount_cents":500,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "too long customer_id",
			body:       `{"customer_id":"` + tooLongID + `","item_id":"i1","quantity":2,"amount_cents":500,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "empty item_id",
			body:       `{"customer_id":"c1","item_id":"","quantity":2,"amount_cents":500,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "zero quantity",
			body:       `{"customer_id":"c1","item_id":"i1","quantity":0,"amount_cents":500,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "excessive quantity",
			body:       fmt.Sprintf(`{"customer_id":"c1","item_id":"i1","quantity":%d,"amount_cents":500,"currency":"USD"}`, maxOrderQuantity+1),
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "zero amount_cents",
			body:       `{"customer_id":"c1","item_id":"i1","quantity":1,"amount_cents":0,"currency":"USD"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "lowercase currency rejected",
			body:       `{"customer_id":"c1","item_id":"i1","quantity":1,"amount_cents":500,"currency":"usd"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid_request",
		},
		{
			name:       "oversized body returns 413",
			body:       `{"customer_id":"` + oversizedCustomer + `","item_id":"i1","quantity":1,"amount_cents":500,"currency":"USD"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantError:  "payload_too_large",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(tc.body))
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
			msg, _ := payload["message"].(string)
			if strings.Contains(msg, "orderRequest") || strings.Contains(msg, "int64") {
				t.Fatalf("error message leaked Go struct details: %q", msg)
			}
		})
	}

	if called.Load() != 0 {
		t.Fatalf("invalid order requests must not call payment service, got %d calls", called.Load())
	}
}

func TestRequestIDHandlingAndLogging(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	srv, err := New(Options{
		ListenAddr:    "127.0.0.1:0",
		PaymentClient: defaultApprovedStub(),
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// Valid header preserved.
	req1 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req1.Header.Set(requestIDHeader, "valid-id_1.0")
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	if rec1.Header().Get(requestIDHeader) != "valid-id_1.0" {
		t.Fatalf("X-Request-ID = %q", rec1.Header().Get(requestIDHeader))
	}

	// Missing header generated (128-bit).
	req2 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	genID := rec2.Header().Get(requestIDHeader)
	if !strings.HasPrefix(genID, "req-") || len(genID) != len("req-")+32 {
		t.Fatalf("expected 128-bit generated req- ID, got %q", genID)
	}

	// Duplicate or malformed headers replaced.
	dupReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	dupReq.Header.Add(requestIDHeader, "dup-1")
	dupReq.Header.Add(requestIDHeader, "dup-2")
	dupRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dupRec, dupReq)
	dupGot := dupRec.Header().Get(requestIDHeader)
	if dupGot == "dup-1" || dupGot == "dup-2" || !strings.HasPrefix(dupGot, "req-") || len(dupGot) != len("req-")+32 {
		t.Fatalf("expected duplicate X-Request-ID replacement, got %q", dupGot)
	}

	badReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	badReq.Header.Set(requestIDHeader, "bad\nid")
	badRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRec, badReq)
	badGot := badRec.Header().Get(requestIDHeader)
	if !strings.HasPrefix(badGot, "req-") || len(badGot) != len("req-")+32 {
		t.Fatalf("expected invalid X-Request-ID replacement, got %q", badGot)
	}

	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 log lines, got %d", len(lines))
	}
	if decodeJSONMap(t, []byte(lines[0]))["request_id"] != "valid-id_1.0" {
		t.Fatalf("unexpected first logged request_id: %s", lines[0])
	}
}

func TestHTTPErrorsAndWriteTimeoutScaling(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv, err := New(Options{
		ListenAddr:     "127.0.0.1:0",
		PaymentTimeout: 20 * time.Second,
		PaymentClient:  defaultApprovedStub(),
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	if srv.httpServer.WriteTimeout < 25*time.Second {
		t.Fatalf("WriteTimeout = %s, want >= 25s for 20s PaymentTimeout", srv.httpServer.WriteTimeout)
	}

	tests := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantError  string
		wantAllow  string
	}{
		{name: "404 unknown", method: http.MethodGet, target: "/missing", wantStatus: http.StatusNotFound, wantError: "not_found"},
		{name: "405 POST /healthz", method: http.MethodPost, target: "/healthz", wantStatus: http.StatusMethodNotAllowed, wantError: "method_not_allowed", wantAllow: "GET, HEAD"},
		{name: "405 DELETE /readyz", method: http.MethodDelete, target: "/readyz", wantStatus: http.StatusMethodNotAllowed, wantError: "method_not_allowed", wantAllow: "GET, HEAD"},
		{name: "405 PUT /", method: http.MethodPut, target: "/", wantStatus: http.StatusMethodNotAllowed, wantError: "method_not_allowed", wantAllow: "GET, HEAD"},
		{name: "405 GET /orders", method: http.MethodGet, target: "/orders", wantStatus: http.StatusMethodNotAllowed, wantError: "method_not_allowed", wantAllow: "POST"},
		{name: "405 POST /metrics", method: http.MethodPost, target: "/metrics", wantStatus: http.StatusMethodNotAllowed, wantError: "method_not_allowed", wantAllow: "GET"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			assertJSONContentType(t, rec.Header())
			if tc.wantAllow != "" && rec.Header().Get("Allow") != tc.wantAllow {
				t.Fatalf("Allow = %q, want %q", rec.Header().Get("Allow"), tc.wantAllow)
			}
			if decodeJSONMap(t, rec.Body.Bytes())["error"] != tc.wantError {
				t.Fatalf("unexpected error body: %s", rec.Body.String())
			}
		})
	}
}

func TestIntegrationWithRealHTTPPaymentClient(t *testing.T) {
	t.Parallel()

	var seenRequestID string
	paymentTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenRequestID = r.Header.Get(requestIDHeader)
		var req client.PaymentRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(client.PaymentResult{
			PaymentID:   "pay-11112222333344445555666677778888",
			OrderID:     req.OrderID,
			AmountCents: req.AmountCents,
			Currency:    req.Currency,
			Status:      "approved",
		})
	}))
	defer paymentTS.Close()

	pc, err := client.NewPaymentClient(paymentTS.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("new payment client: %v", err)
	}
	defer pc.CloseIdleConnections()

	srv := newTestServer(t, pc)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErrCh := make(chan error, 1)
	go func() { serveErrCh <- srv.Serve(ctx, ln) }()

	httpClient := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/orders", strings.NewReader(`{"customer_id":"cust-int","item_id":"sku-int","quantity":3,"amount_cents":4500,"currency":"USD"}`))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(requestIDHeader, "int-req-001")

	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("POST /orders failed: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", resp.StatusCode, string(bodyBytes))
	}
	if seenRequestID != "int-req-001" {
		t.Fatalf("payment service saw X-Request-ID = %q, want int-req-001", seenRequestID)
	}
	payload := decodeJSONMap(t, bodyBytes)
	if payload["status"] != "confirmed" || payload["payment_id"] != "pay-11112222333344445555666677778888" {
		t.Fatalf("unexpected order response: %v", payload)
	}

	cancel()
	if err := <-serveErrCh; err != nil {
		t.Fatalf("shutdown error: %v", err)
	}
}

func TestGracefulShutdownDrainAndTimeout(t *testing.T) {
	t.Parallel()

	t.Run("drains active request and closes idle connections", func(t *testing.T) {
		t.Parallel()

		proc := defaultApprovedStub()
		srv := newTestServer(t, proc)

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
			t.Fatalf("listen: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		serveErrCh := make(chan error, 1)
		go func() { serveErrCh <- srv.Serve(ctx, ln) }()

		type reqResult struct {
			status int
			err    error
		}
		done := make(chan reqResult, 1)
		go func() {
			c := &http.Client{Timeout: 3 * time.Second}
			resp, err := c.Get("http://" + ln.Addr().String() + "/slow")
			if err != nil {
				done <- reqResult{err: err}
				return
			}
			_ = resp.Body.Close()
			done <- reqResult{status: resp.StatusCode}
		}()

		<-started
		cancel()

		deadline := time.Now().Add(2 * time.Second)
		for srv.IsReady() {
			if time.Now().After(deadline) {
				close(release)
				t.Fatal("timed out waiting for readiness false")
			}
			time.Sleep(time.Millisecond)
		}

		select {
		case err := <-serveErrCh:
			close(release)
			t.Fatalf("Serve returned before active request completed: %v", err)
		default:
		}

		close(release)
		res := <-done
		if res.err != nil || res.status != http.StatusOK {
			t.Fatalf("in-flight request failed: status=%d err=%v", res.status, res.err)
		}
		if err := <-serveErrCh; err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
		if proc.closedCount.Load() == 0 {
			t.Fatal("expected CloseIdleConnections to be called on shutdown")
		}
	})

	t.Run("respects shutdown timeout", func(t *testing.T) {
		t.Parallel()

		logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
		srv, err := New(Options{
			ListenAddr:      "127.0.0.1:0",
			ShutdownTimeout: 50 * time.Millisecond,
			PaymentClient:   defaultApprovedStub(),
			Logger:          logger,
		})
		if err != nil {
			t.Fatalf("new server: %v", err)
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
			t.Fatalf("listen: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		serveErrCh := make(chan error, 1)
		go func() { serveErrCh <- srv.Serve(ctx, ln) }()

		go func() {
			c := &http.Client{Timeout: 2 * time.Second}
			resp, err := c.Get("http://" + ln.Addr().String() + "/hang")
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
	})
}

func TestNewValidationErrors(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	proc := defaultApprovedStub()

	if _, err := New(Options{ListenAddr: ":8081", PaymentClient: proc}); err == nil {
		t.Fatal("expected error for nil Logger")
	}
	if _, err := New(Options{ListenAddr: ":8081", Logger: logger}); err == nil {
		t.Fatal("expected error for nil PaymentClient")
	}
	if _, err := New(Options{ListenAddr: "  ", PaymentClient: proc, Logger: logger}); err == nil {
		t.Fatal("expected error for empty ListenAddr")
	}
}

func TestServeUnexpectedListenerErrorSetsNotReadyAndClosesIdle(t *testing.T) {
	t.Parallel()

	proc := defaultApprovedStub()
	srv := newTestServer(t, proc)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_ = ln.Close()

	if err := srv.Serve(context.Background(), ln); err == nil {
		t.Fatal("expected error when serving on closed listener")
	}
	if srv.IsReady() {
		t.Fatal("expected IsReady() to be false after Serve exits with error")
	}
	if proc.closedCount.Load() == 0 {
		t.Fatal("expected CloseIdleConnections to be called when Serve exits")
	}
}

func scrapeOrderMetrics(t *testing.T, srv *Server) map[string]*dto.MetricFamily {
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

	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("parse /metrics output: %v\nbody:\n%s", err, rec.Body.String())
	}
	return families
}

func findServerMetric(fam *dto.MetricFamily, want map[string]string) *dto.Metric {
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

func TestInboundAndOutboundMetricsIntegration(t *testing.T) {
	t.Parallel()

	releaseTimeout := make(chan struct{})
	paymentTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req client.PaymentRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		w.Header().Set("Content-Type", "application/json")
		switch req.AmountCents {
		case 1000:
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(client.PaymentResult{
				PaymentID: "pay-ok", OrderID: req.OrderID, AmountCents: req.AmountCents, Currency: req.Currency, Status: "approved",
			})
		case 2000:
			w.WriteHeader(http.StatusPaymentRequired)
			_ = json.NewEncoder(w).Encode(client.PaymentResult{
				PaymentID: "pay-dec", OrderID: req.OrderID, AmountCents: req.AmountCents, Currency: req.Currency, Status: "declined", Reason: "limit",
			})
		case 3000:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 4000:
			select {
			case <-releaseTimeout:
			case <-r.Context().Done():
			}
		}
	}))
	defer paymentTS.Close()
	defer close(releaseTimeout)

	m := metrics.New()
	pc, err := client.NewPaymentClientWithMetrics(paymentTS.URL, 50*time.Millisecond, m)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer pc.CloseIdleConnections()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv, err := New(Options{
		ListenAddr:     "127.0.0.1:0",
		PaymentTimeout: 50 * time.Millisecond,
		PaymentClient:  pc,
		Metrics:        m,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// Probe/unmatched endpoints must not touch inbound or outbound business metrics.
	for _, path := range []string{"/healthz", "/readyz", "/", "/unknown", "/metrics"} {
		srv.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	initial := scrapeOrderMetrics(t, srv)
	if fam := initial["http_requests_total"]; fam != nil && len(fam.GetMetric()) != 0 {
		t.Fatalf("non-business routes incremented http_requests_total: %+v", fam.GetMetric())
	}
	if fam := initial["dependency_requests_total"]; fam != nil && len(fam.GetMetric()) != 0 {
		t.Fatalf("non-business routes incremented dependency_requests_total: %+v", fam.GetMetric())
	}

	// Exercise invalid orders (must NOT invoke Payment Service), unsupported methods,
	// approved (201), declined (402), upstream 503 (502), and timeout (504).
	reqs := []struct {
		method string
		body   string
		want   int
	}{
		{method: http.MethodPost, body: `{"customer_id":"","item_id":"i1","quantity":1,"amount_cents":1000,"currency":"USD"}`, want: http.StatusBadRequest},
		{method: http.MethodPost, body: `{"customer_id":"` + strings.Repeat("a", maxRequestBodyBytes+1024) + `","item_id":"i1","quantity":1,"amount_cents":1000,"currency":"USD"}`, want: http.StatusRequestEntityTooLarge},
		{method: http.MethodGet, body: "", want: http.StatusMethodNotAllowed},
		{method: "BREW", body: "", want: http.StatusMethodNotAllowed},
		{method: http.MethodPost, body: `{"customer_id":"c1","item_id":"i1","quantity":1,"amount_cents":1000,"currency":"USD"}`, want: http.StatusCreated},
		{method: http.MethodPost, body: `{"customer_id":"c2","item_id":"i1","quantity":1,"amount_cents":2000,"currency":"USD"}`, want: http.StatusPaymentRequired},
		{method: http.MethodPost, body: `{"customer_id":"c3","item_id":"i1","quantity":1,"amount_cents":3000,"currency":"USD"}`, want: http.StatusBadGateway},
		{method: http.MethodPost, body: `{"customer_id":"c4","item_id":"i1","quantity":1,"amount_cents":4000,"currency":"USD"}`, want: http.StatusGatewayTimeout},
	}

	for _, tc := range reqs {
		var bodyReader io.Reader
		if tc.body != "" {
			bodyReader = strings.NewReader(tc.body)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(tc.method, "/orders", bodyReader))
		if rec.Code != tc.want {
			t.Fatalf("%s /orders status = %d, want %d (body: %s)", tc.method, rec.Code, tc.want, rec.Body.String())
		}
	}

	fams := scrapeOrderMetrics(t, srv)

	inCounts := []struct {
		labels map[string]string
		want   float64
	}{
		{labels: map[string]string{"method": "post", "route": "/orders", "code": "400"}, want: 1},
		{labels: map[string]string{"method": "post", "route": "/orders", "code": "413"}, want: 1},
		{labels: map[string]string{"method": "get", "route": "/orders", "code": "405"}, want: 1},
		{labels: map[string]string{"method": "unknown", "route": "/orders", "code": "405"}, want: 1},
		{labels: map[string]string{"method": "post", "route": "/orders", "code": "201"}, want: 1},
		{labels: map[string]string{"method": "post", "route": "/orders", "code": "402"}, want: 1},
		{labels: map[string]string{"method": "post", "route": "/orders", "code": "502"}, want: 1},
		{labels: map[string]string{"method": "post", "route": "/orders", "code": "504"}, want: 1},
	}
	for _, tc := range inCounts {
		got := findServerMetric(fams["http_requests_total"], tc.labels)
		if got == nil || got.GetCounter().GetValue() != tc.want {
			t.Fatalf("inbound metric %v = %v, want %v", tc.labels, got, tc.want)
		}
	}

	// Only the 4 valid POST /orders requests invoked Payment Service.
	outCounts := []struct {
		outcome string
		want    float64
	}{
		{outcome: "success", want: 1},
		{outcome: "declined", want: 1},
		{outcome: "upstream_error", want: 1},
		{outcome: "timeout", want: 1},
	}
	depFam := fams["dependency_requests_total"]
	if depFam == nil || len(depFam.GetMetric()) != len(outCounts) {
		t.Fatalf("expected %d dependency outcome series, got %+v", len(outCounts), depFam)
	}
	for _, tc := range outCounts {
		got := findServerMetric(depFam, map[string]string{
			"dependency": "payment-service",
			"operation":  "create_payment",
			"outcome":    tc.outcome,
		})
		if got == nil || got.GetCounter().GetValue() != tc.want {
			t.Fatalf("outbound outcome %q = %v, want %v", tc.outcome, got, tc.want)
		}
	}

	depDur := findServerMetric(fams["dependency_request_duration_seconds"], map[string]string{
		"dependency": "payment-service",
		"operation":  "create_payment",
	})
	if depDur == nil || depDur.GetHistogram().GetSampleCount() != 4 {
		t.Fatalf("expected 4 dependency duration observations, got %+v", depDur)
	}
	if g := fams["http_requests_in_flight"].GetMetric()[0].GetGauge().GetValue(); g != 0 {
		t.Fatalf("http_requests_in_flight = %v, want 0", g)
	}
	if g := findServerMetric(fams["dependency_requests_in_flight"], map[string]string{
		"dependency": "payment-service",
		"operation":  "create_payment",
	}); g == nil || g.GetGauge().GetValue() != 0 {
		t.Fatalf("dependency_requests_in_flight = %+v, want 0", g)
	}
}

func TestOrderMetricsRegistryIsolationAndConcurrency(t *testing.T) {
	t.Parallel()

	srv1 := newTestServer(t, nil)
	srv2 := newTestServer(t, nil)

	const perType = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(perType * 2)

	for i := 0; i < perType; i++ {
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"c","item_id":"i","quantity":1,"amount_cents":500,"currency":"USD"}`))
			rec := httptest.NewRecorder()
			srv1.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusCreated {
				t.Errorf("expected 201, got %d", rec.Code)
			}
		}()

		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"","item_id":"i","quantity":1,"amount_cents":500,"currency":"USD"}`))
			rec := httptest.NewRecorder()
			srv1.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("expected 400, got %d", rec.Code)
			}
		}()
	}

	close(start)
	wg.Wait()

	fams1 := scrapeOrderMetrics(t, srv1)
	m201 := findServerMetric(fams1["http_requests_total"], map[string]string{"method": "post", "route": "/orders", "code": "201"})
	m400 := findServerMetric(fams1["http_requests_total"], map[string]string{"method": "post", "route": "/orders", "code": "400"})
	if m201 == nil || m201.GetCounter().GetValue() != perType {
		t.Fatalf("concurrent 201 = %v, want %d", m201, perType)
	}
	if m400 == nil || m400.GetCounter().GetValue() != perType {
		t.Fatalf("concurrent 400 = %v, want %d", m400, perType)
	}
	mDur := findServerMetric(fams1["http_request_duration_seconds"], map[string]string{"method": "post", "route": "/orders"})
	if mDur == nil || mDur.GetHistogram().GetSampleCount() != perType*2 {
		t.Fatalf("concurrent duration count = %v, want %d", mDur, perType*2)
	}
	if g := fams1["http_requests_in_flight"].GetMetric()[0].GetGauge().GetValue(); g != 0 {
		t.Fatalf("http_requests_in_flight = %v, want 0", g)
	}

	fams2 := scrapeOrderMetrics(t, srv2)
	if fam := fams2["http_requests_total"]; fam != nil && len(fam.GetMetric()) != 0 {
		t.Fatalf("srv2 registry should be isolated and empty, got %+v", fam.GetMetric())
	}
}

func TestOrderServerCancellationAndPanicMetrics(t *testing.T) {
	t.Parallel()

	t.Run("caller cancellation before response commitment records 499 and canceled without 200", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		release := make(chan struct{})
		paymentTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer paymentTS.Close()
		defer close(release)

		m := metrics.New()
		pc, err := client.NewPaymentClientWithMetrics(paymentTS.URL, 2*time.Second, m)
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		defer pc.CloseIdleConnections()

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
		srv, err := New(Options{
			ListenAddr:     "127.0.0.1:0",
			PaymentTimeout: 2 * time.Second,
			PaymentClient:  pc,
			Metrics:        m,
			Logger:         logger,
		})
		if err != nil {
			t.Fatalf("new server: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"c1","item_id":"i1","quantity":1,"amount_cents":500,"currency":"USD"}`)).WithContext(ctx)
		rec := httptest.NewRecorder()

		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.Handler().ServeHTTP(rec, req)
		}()

		<-started
		cancel()
		<-done

		if rec.Body.Len() != 0 {
			t.Fatalf("expected no response body written on caller disconnect, got %q", rec.Body.String())
		}

		fams := scrapeOrderMetrics(t, srv)
		if m499 := findServerMetric(fams["http_requests_total"], map[string]string{"method": "post", "route": "/orders", "code": "499"}); m499 == nil || m499.GetCounter().GetValue() != 1 {
			t.Fatalf("expected inbound code=499 count 1, got %+v", fams["http_requests_total"])
		}
		if m200 := findServerMetric(fams["http_requests_total"], map[string]string{"method": "post", "route": "/orders", "code": "200"}); m200 != nil {
			t.Fatalf("expected no inbound code=200 on caller disconnect, got %+v", m200)
		}
		if mOut := findServerMetric(fams["dependency_requests_total"], map[string]string{"dependency": "payment-service", "operation": "create_payment", "outcome": "canceled"}); mOut == nil || mOut.GetCounter().GetValue() != 1 {
			t.Fatalf("expected outbound outcome=canceled count 1, got %+v", fams["dependency_requests_total"])
		}
		if mDur := findServerMetric(fams["http_request_duration_seconds"], map[string]string{"method": "post", "route": "/orders"}); mDur == nil || mDur.GetHistogram().GetSampleCount() != 1 {
			t.Fatalf("expected 1 inbound duration sample, got %+v", mDur)
		}
		if g := fams["http_requests_in_flight"].GetMetric()[0].GetGauge().GetValue(); g != 0 {
			t.Fatalf("http_requests_in_flight = %v, want 0", g)
		}
		if g := findServerMetric(fams["dependency_requests_in_flight"], map[string]string{"dependency": "payment-service", "operation": "create_payment"}); g == nil || g.GetGauge().GetValue() != 0 {
			t.Fatalf("dependency_requests_in_flight = %+v, want 0", g)
		}
	})

	t.Run("caller cancellation after response commitment preserves 201", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		proc := &stubPaymentProcessor{
			fn: func(_ context.Context, req client.PaymentRequest, _ string) (client.PaymentResult, error) {
				return client.PaymentResult{
					PaymentID:   "pay-after-cancel",
					OrderID:     req.OrderID,
					AmountCents: req.AmountCents,
					Currency:    req.Currency,
					Status:      "approved",
				}, nil
			},
		}
		srv := newTestServer(t, proc)

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"c1","item_id":"i1","quantity":1,"amount_cents":500,"currency":"USD"}`)).WithContext(ctx)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		cancel()

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201", rec.Code)
		}

		// Second request with a writer that cancels ctx right after WriteHeader(201).
		ctx2, cancel2 := context.WithCancel(context.Background())
		req2 := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"c2","item_id":"i1","quantity":1,"amount_cents":500,"currency":"USD"}`)).WithContext(ctx2)
		rec2 := &cancelingRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel2}
		srv.Handler().ServeHTTP(rec2, req2)

		fams := scrapeOrderMetrics(t, srv)
		if m201 := findServerMetric(fams["http_requests_total"], map[string]string{"method": "post", "route": "/orders", "code": "201"}); m201 == nil || m201.GetCounter().GetValue() != 2 {
			t.Fatalf("expected code=201 count 2, got %+v", fams["http_requests_total"])
		}
		if m499 := findServerMetric(fams["http_requests_total"], map[string]string{"method": "post", "route": "/orders", "code": "499"}); m499 != nil {
			t.Fatalf("committed response must not be classified as 499, got %+v", m499)
		}
	})

	t.Run("panic during order request propagates and records synthetic 500 and panics_total", func(t *testing.T) {
		t.Parallel()

		proc := &stubPaymentProcessor{
			fn: func(_ context.Context, _ client.PaymentRequest, _ string) (client.PaymentResult, error) {
				panic("order-dependency-panic")
			},
		}
		srv := newTestServer(t, proc)

		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"customer_id":"c1","item_id":"i1","quantity":1,"amount_cents":500,"currency":"USD"}`))
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		}()
		if recovered != "order-dependency-panic" {
			t.Fatalf("expected panic propagation, got %v", recovered)
		}

		fams := scrapeOrderMetrics(t, srv)
		if m500 := findServerMetric(fams["http_requests_total"], map[string]string{"method": "post", "route": "/orders", "code": "500"}); m500 == nil || m500.GetCounter().GetValue() != 1 {
			t.Fatalf("expected code=500 count 1, got %+v", fams["http_requests_total"])
		}
		if mPanic := findServerMetric(fams["http_request_panics_total"], map[string]string{"method": "post", "route": "/orders", "code": "500", "committed": "false"}); mPanic == nil || mPanic.GetCounter().GetValue() != 1 {
			t.Fatalf("expected panics_total{code=500,committed=false}=1, got %+v", fams["http_request_panics_total"])
		}
		if mDur := findServerMetric(fams["http_request_duration_seconds"], map[string]string{"method": "post", "route": "/orders"}); mDur == nil || mDur.GetHistogram().GetSampleCount() != 1 {
			t.Fatalf("expected 1 duration observation, got %+v", mDur)
		}
		if g := fams["http_requests_in_flight"].GetMetric()[0].GetGauge().GetValue(); g != 0 {
			t.Fatalf("http_requests_in_flight = %v, want 0", g)
		}
	})
}

type cancelingRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (c *cancelingRecorder) WriteHeader(code int) {
	c.ResponseRecorder.WriteHeader(code)
	c.cancel()
}
