package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewPaymentClientValidation(t *testing.T) {
	t.Parallel()

	if _, err := NewPaymentClient("", time.Second); err == nil {
		t.Fatal("expected error for empty base URL")
	}
	if _, err := NewPaymentClient("ftp://127.0.0.1:8082", time.Second); err == nil {
		t.Fatal("expected error for unsupported scheme")
	}
	if _, err := NewPaymentClient("http://127.0.0.1:8082", 0); err == nil {
		t.Fatal("expected error for non-positive timeout")
	}
}

func TestProcessPaymentApprovalAndRequestIDPropagation(t *testing.T) {
	t.Parallel()

	var gotRequestID string
	var gotReq PaymentRequest

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/payments" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		gotRequestID = r.Header.Get(requestIDHeader)
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Fatalf("decode request: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(PaymentResult{
			PaymentID:   "pay-1234567890abcdef1234567890abcdef",
			OrderID:     gotReq.OrderID,
			AmountCents: gotReq.AmountCents,
			Currency:    gotReq.Currency,
			Status:      "approved",
		})
	}))
	defer ts.Close()

	pc, err := NewPaymentClient(ts.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer pc.CloseIdleConnections()

	req := PaymentRequest{
		OrderID:     "ord-001",
		AmountCents: 2500,
		Currency:    "USD",
	}
	res, err := pc.ProcessPayment(context.Background(), req, "req-prop-123")
	if err != nil {
		t.Fatalf("ProcessPayment returned error: %v", err)
	}
	if gotRequestID != "req-prop-123" {
		t.Fatalf("forwarded X-Request-ID = %q, want req-prop-123", gotRequestID)
	}
	if res.Status != "approved" || res.OrderID != req.OrderID || res.AmountCents != req.AmountCents {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestProcessPaymentDeclined(t *testing.T) {
	t.Parallel()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_ = json.NewEncoder(w).Encode(PaymentResult{
			PaymentID:   "pay-declined-1234",
			OrderID:     "ord-002",
			AmountCents: 5000000,
			Currency:    "USD",
			Status:      "declined",
			Reason:      "amount exceeds single-transaction limit",
		})
	}))
	defer ts.Close()

	pc, err := NewPaymentClient(ts.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer pc.CloseIdleConnections()

	res, err := pc.ProcessPayment(context.Background(), PaymentRequest{
		OrderID:     "ord-002",
		AmountCents: 5000000,
		Currency:    "USD",
	}, "req-dec-1")
	if err != nil {
		t.Fatalf("expected declined result without transport error, got %v", err)
	}
	if res.Status != "declined" || res.Reason == "" {
		t.Fatalf("unexpected declined result: %+v", res)
	}
}

func TestProcessPaymentUpstreamFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "HTTP 302 redirect not followed",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(http.StatusFound)
			},
		},
		{
			name: "HTTP 500 from upstream",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"internal"}`))
			},
		},
		{
			name: "malformed JSON from upstream",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":`))
			},
		},
		{
			name: "unknown field from upstream rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"approved","unexpected":"field"}`))
			},
		},
		{
			name: "trailing JSON object from upstream rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"approved"}{"extra":1}`))
			},
		},
		{
			name: "empty payment_id rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"approved"}`))
			},
		},
		{
			name: "mismatched order_id rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-other","amount_cents":100,"currency":"USD","status":"approved"}`))
			},
		},
		{
			name: "mismatched amount_cents rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-1","amount_cents":999,"currency":"USD","status":"approved"}`))
			},
		},
		{
			name: "mismatched currency rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-1","amount_cents":100,"currency":"EUR","status":"approved"}`))
			},
		},
		{
			name: "invalid status value rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"pending"}`))
			},
		},
		{
			name: "status mismatch with HTTP 200 rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"declined"}`))
			},
		},
		{
			name: "status mismatch with HTTP 402 rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusPaymentRequired)
				_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"approved"}`))
			},
		},
		{
			name: "oversized upstream response rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				huge := strings.Repeat("a", maxUpstreamBodyBytes+512)
				_, _ = w.Write([]byte(`{"payment_id":"` + huge + `","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"approved"}`))
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				tc.handler(w, r)
			}))
			defer ts.Close()

			pc, err := NewPaymentClient(ts.URL, 2*time.Second)
			if err != nil {
				t.Fatalf("new client: %v", err)
			}
			defer pc.CloseIdleConnections()

			_, err = pc.ProcessPayment(context.Background(), PaymentRequest{
				OrderID:     "ord-1",
				AmountCents: 100,
				Currency:    "USD",
			}, "req-err")
			if !errors.Is(err, ErrPaymentUnavailable) {
				t.Fatalf("expected ErrPaymentUnavailable, got %v", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected single attempt (no automatic retries), got %d", calls.Load())
			}
		})
	}
}

func TestProcessPaymentConnectionRefused(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind listener: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	pc, err := NewPaymentClient("http://"+addr, 2*time.Second)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer pc.CloseIdleConnections()

	_, err = pc.ProcessPayment(context.Background(), PaymentRequest{
		OrderID:     "ord-conn-refused",
		AmountCents: 100,
		Currency:    "USD",
	}, "req-refused")
	if !errors.Is(err, ErrPaymentUnavailable) {
		t.Fatalf("expected ErrPaymentUnavailable on connection refused, got %v", err)
	}
}

func TestProcessPaymentTimeoutNoRetry(t *testing.T) {
	t.Parallel()

	var attempts atomic.Int32
	release := make(chan struct{})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()
	defer close(release) // Close release before ts.Close() waits for active handlers.

	pc, err := NewPaymentClient(ts.URL, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer pc.CloseIdleConnections()

	_, err = pc.ProcessPayment(context.Background(), PaymentRequest{
		OrderID:     "ord-timeout",
		AmountCents: 100,
		Currency:    "USD",
	}, "req-timeout")
	if !errors.Is(err, ErrPaymentTimeout) {
		t.Fatalf("expected ErrPaymentTimeout, got %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("expected 1 attempt without retries, got %d", attempts.Load())
	}
}

func TestProcessPaymentCallerCanceled(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()
	defer close(release) // Close release before ts.Close() waits for active handlers.

	pc, err := NewPaymentClient(ts.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer pc.CloseIdleConnections()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := pc.ProcessPayment(ctx, PaymentRequest{
			OrderID:     "ord-cancel",
			AmountCents: 100,
			Currency:    "USD",
		}, "req-cancel")
		errCh <- err
	}()

	<-started
	cancel()

	err = <-errCh
	if !errors.Is(err, ErrCallerCanceled) {
		t.Fatalf("expected ErrCallerCanceled, got %v", err)
	}
	if errors.Is(err, ErrPaymentTimeout) || errors.Is(err, ErrPaymentUnavailable) {
		t.Fatalf("caller cancellation must not be misclassified as upstream error: %v", err)
	}
}

func TestProcessPaymentResponseSizeBoundary(t *testing.T) {
	t.Parallel()

	baseJSON := `{"payment_id":"pay-1","order_id":"ord-1","amount_cents":100,"currency":"USD","status":"approved"}`
	exactPadding := strings.Repeat(" ", maxUpstreamBodyBytes-len(baseJSON))

	tests := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{
			name:    "valid response at exact 64 KiB limit",
			body:    baseJSON + exactPadding,
			wantErr: false,
		},
		{
			name:    "valid JSON padded 1 byte over 64 KiB limit rejected",
			body:    baseJSON + exactPadding + " ",
			wantErr: true,
		},
		{
			name:    "valid JSON followed by excessive trailing data rejected",
			body:    baseJSON + strings.Repeat("x", maxUpstreamBodyBytes),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer ts.Close()

			pc, err := NewPaymentClient(ts.URL, 2*time.Second)
			if err != nil {
				t.Fatalf("new client: %v", err)
			}
			defer pc.CloseIdleConnections()

			res, err := pc.ProcessPayment(context.Background(), PaymentRequest{
				OrderID:     "ord-1",
				AmountCents: 100,
				Currency:    "USD",
			}, "req-size")

			if tc.wantErr {
				if !errors.Is(err, ErrPaymentUnavailable) {
					t.Fatalf("expected ErrPaymentUnavailable, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error at exact limit: %v", err)
			}
			if res.Status != "approved" {
				t.Fatalf("unexpected status: %+v", res)
			}
		})
	}
}
