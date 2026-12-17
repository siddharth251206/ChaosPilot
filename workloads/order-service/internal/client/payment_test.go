package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/metrics"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func scrapeClientMetrics(t *testing.T, m *metrics.Metrics) map[string]*dto.MetricFamily {
	t.Helper()

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics handler status = %d", rec.Code)
	}
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("parse metrics: %v", err)
	}
	return families
}

func findMetric(fam *dto.MetricFamily, want map[string]string) *dto.Metric {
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

func TestProcessPaymentOutboundMetricsAllOutcomes(t *testing.T) {
	t.Parallel()

	t.Run("success, declined, upstream_error, invalid_response", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name        string
			wantOutcome string
			handler     http.HandlerFunc
			wantErr     error
		}{
			{
				name:        "success",
				wantOutcome: outcomeSuccess,
				handler: func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"payment_id":"pay-1","order_id":"ord-m","amount_cents":100,"currency":"USD","status":"approved"}`))
				},
			},
			{
				name:        "declined",
				wantOutcome: outcomeDeclined,
				handler: func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusPaymentRequired)
					_, _ = w.Write([]byte(`{"payment_id":"pay-2","order_id":"ord-m","amount_cents":100,"currency":"USD","status":"declined","reason":"limit"}`))
				},
			},
			{
				name:        "upstream_error HTTP 503",
				wantOutcome: outcomeUpstreamError,
				wantErr:     ErrPaymentUnavailable,
				handler: func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusServiceUnavailable)
				},
			},
			{
				name:        "invalid_response mismatched order_id",
				wantOutcome: outcomeInvalidResponse,
				wantErr:     ErrPaymentUnavailable,
				handler: func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"payment_id":"pay-3","order_id":"ord-wrong","amount_cents":100,"currency":"USD","status":"approved"}`))
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ts := httptest.NewServer(tc.handler)
				defer ts.Close()

				m := metrics.New()
				pc, err := NewPaymentClientWithMetrics(ts.URL, 2*time.Second, m)
				if err != nil {
					t.Fatalf("new client: %v", err)
				}
				defer pc.CloseIdleConnections()

				_, err = pc.ProcessPayment(context.Background(), PaymentRequest{
					OrderID:     "ord-m",
					AmountCents: 100,
					Currency:    "USD",
				}, "req-m")
				if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected %v, got %v", tc.wantErr, err)
				}
				if tc.wantErr == nil && err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				fams := scrapeClientMetrics(t, m)
				reqFam := fams["dependency_requests_total"]
				if len(reqFam.GetMetric()) != 1 {
					t.Fatalf("expected exactly 1 outcome series, got %d", len(reqFam.GetMetric()))
				}
				got := findMetric(reqFam, map[string]string{
					"dependency": dependencyName,
					"operation":  operationCreatePayment,
					"outcome":    tc.wantOutcome,
				})
				if got == nil || got.GetCounter().GetValue() != 1 {
					t.Fatalf("missing or wrong count for outcome %q: %+v", tc.wantOutcome, reqFam.GetMetric())
				}

				dur := findMetric(fams["dependency_request_duration_seconds"], map[string]string{
					"dependency": dependencyName,
					"operation":  operationCreatePayment,
				})
				if dur == nil || dur.GetHistogram().GetSampleCount() != 1 {
					t.Fatalf("expected 1 duration observation, got %+v", dur)
				}

				inFlight := findMetric(fams["dependency_requests_in_flight"], map[string]string{
					"dependency": dependencyName,
					"operation":  operationCreatePayment,
				})
				if inFlight == nil || inFlight.GetGauge().GetValue() != 0 {
					t.Fatalf("expected in-flight 0, got %+v", inFlight)
				}
			})
		}
	})

	t.Run("transport_error via controlled transport", func(t *testing.T) {
		t.Parallel()

		m := metrics.New()
		pc, err := NewPaymentClientWithMetrics("http://127.0.0.1:8082", 2*time.Second, m)
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		pc.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("simulated dial failure")
		})

		_, err = pc.ProcessPayment(context.Background(), PaymentRequest{
			OrderID:     "ord-tr",
			AmountCents: 100,
			Currency:    "USD",
		}, "req-tr")
		if !errors.Is(err, ErrPaymentUnavailable) {
			t.Fatalf("expected ErrPaymentUnavailable, got %v", err)
		}

		fams := scrapeClientMetrics(t, m)
		got := findMetric(fams["dependency_requests_total"], map[string]string{
			"dependency": dependencyName,
			"operation":  operationCreatePayment,
			"outcome":    outcomeTransportError,
		})
		if got == nil || got.GetCounter().GetValue() != 1 {
			t.Fatalf("expected transport_error=1, got %+v", fams["dependency_requests_total"])
		}
	})

	t.Run("timeout and canceled precedence", func(t *testing.T) {
		t.Parallel()

		// Timeout against slow upstream.
		releaseTimeout := make(chan struct{})
		tsTimeout := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-releaseTimeout:
			case <-r.Context().Done():
			}
		}))
		defer tsTimeout.Close()
		defer close(releaseTimeout)

		mTimeout := metrics.New()
		pcTimeout, err := NewPaymentClientWithMetrics(tsTimeout.URL, 40*time.Millisecond, mTimeout)
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		defer pcTimeout.CloseIdleConnections()

		_, err = pcTimeout.ProcessPayment(context.Background(), PaymentRequest{
			OrderID: "ord-to", AmountCents: 100, Currency: "USD",
		}, "req-to")
		if !errors.Is(err, ErrPaymentTimeout) {
			t.Fatalf("expected ErrPaymentTimeout, got %v", err)
		}
		famsTO := scrapeClientMetrics(t, mTimeout)
		if got := findMetric(famsTO["dependency_requests_total"], map[string]string{
			"dependency": dependencyName,
			"operation":  operationCreatePayment,
			"outcome":    outcomeTimeout,
		}); got == nil || got.GetCounter().GetValue() != 1 {
			t.Fatalf("expected timeout=1, got %+v", famsTO["dependency_requests_total"])
		}

		// Caller cancellation takes precedence over transport/deadline errors.
		started := make(chan struct{})
		releaseCancel := make(chan struct{})
		tsCancel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-releaseCancel:
			case <-r.Context().Done():
			}
		}))
		defer tsCancel.Close()
		defer close(releaseCancel)

		mCancel := metrics.New()
		pcCancel, err := NewPaymentClientWithMetrics(tsCancel.URL, 2*time.Second, mCancel)
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		defer pcCancel.CloseIdleConnections()

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, callErr := pcCancel.ProcessPayment(ctx, PaymentRequest{
				OrderID: "ord-ca", AmountCents: 100, Currency: "USD",
			}, "req-ca")
			errCh <- callErr
		}()

		<-started
		cancel()
		if err := <-errCh; !errors.Is(err, ErrCallerCanceled) {
			t.Fatalf("expected ErrCallerCanceled, got %v", err)
		}

		famsCancel := scrapeClientMetrics(t, mCancel)
		if got := findMetric(famsCancel["dependency_requests_total"], map[string]string{
			"dependency": dependencyName,
			"operation":  operationCreatePayment,
			"outcome":    outcomeCanceled,
		}); got == nil || got.GetCounter().GetValue() != 1 {
			t.Fatalf("expected canceled=1, got %+v", famsCancel["dependency_requests_total"])
		}
	})
}

func TestProcessPaymentInFlightAndConcurrencyMetrics(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req PaymentRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.OrderID == "ord-block" {
			close(started)
			<-release
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(PaymentResult{
			PaymentID:   "pay-ok",
			OrderID:     req.OrderID,
			AmountCents: req.AmountCents,
			Currency:    req.Currency,
			Status:      "approved",
		})
	}))
	defer ts.Close()

	m := metrics.New()
	pc, err := NewPaymentClientWithMetrics(ts.URL, 2*time.Second, m)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer pc.CloseIdleConnections()

	// Verify active in-flight gauge == 1 while blocked.
	blockDone := make(chan error, 1)
	go func() {
		_, callErr := pc.ProcessPayment(context.Background(), PaymentRequest{
			OrderID: "ord-block", AmountCents: 100, Currency: "USD",
		}, "req-block")
		blockDone <- callErr
	}()

	<-started
	mid := scrapeClientMetrics(t, m)
	if g := findMetric(mid["dependency_requests_in_flight"], map[string]string{
		"dependency": dependencyName,
		"operation":  operationCreatePayment,
	}); g == nil || g.GetGauge().GetValue() != 1 {
		close(release)
		t.Fatalf("expected active dependency_requests_in_flight=1, got %+v", g)
	}
	close(release)
	if err := <-blockDone; err != nil {
		t.Fatalf("blocked call failed: %v", err)
	}

	// Concurrent calls.
	const workers = 15
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-start
			_, callErr := pc.ProcessPayment(context.Background(), PaymentRequest{
				OrderID: "ord-conc", AmountCents: 100, Currency: "USD",
			}, "req-conc")
			if callErr != nil {
				t.Errorf("concurrent call failed: %v", callErr)
			}
		}()
	}
	close(start)
	wg.Wait()

	after := scrapeClientMetrics(t, m)
	if c := findMetric(after["dependency_requests_total"], map[string]string{
		"dependency": dependencyName,
		"operation":  operationCreatePayment,
		"outcome":    outcomeSuccess,
	}); c == nil || c.GetCounter().GetValue() != workers+1 {
		t.Fatalf("expected success=%d, got %+v", workers+1, c)
	}
	if d := findMetric(after["dependency_request_duration_seconds"], map[string]string{
		"dependency": dependencyName,
		"operation":  operationCreatePayment,
	}); d == nil || d.GetHistogram().GetSampleCount() != workers+1 {
		t.Fatalf("expected duration observations=%d, got %+v", workers+1, d)
	}
	if g := findMetric(after["dependency_requests_in_flight"], map[string]string{
		"dependency": dependencyName,
		"operation":  operationCreatePayment,
	}); g == nil || g.GetGauge().GetValue() != 0 {
		t.Fatalf("expected final in-flight=0, got %+v", g)
	}
}

func TestProcessPaymentPanicDoesNotEmitSuccessOutcome(t *testing.T) {
	t.Parallel()

	m := metrics.New()
	pc, err := NewPaymentClientWithMetrics("http://127.0.0.1:8082", 2*time.Second, m)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	pc.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		panic("transport-panic")
	})

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = pc.ProcessPayment(context.Background(), PaymentRequest{
			OrderID:     "ord-panic",
			AmountCents: 100,
			Currency:    "USD",
		}, "req-panic")
	}()

	if recovered != "transport-panic" {
		t.Fatalf("expected panic propagation, got %v", recovered)
	}

	fams := scrapeClientMetrics(t, m)
	if fam := fams["dependency_requests_total"]; fam != nil && len(fam.GetMetric()) != 0 {
		t.Fatalf("panicked dependency call must not emit false success or outcome counter, got %+v", fam.GetMetric())
	}
	if fam := fams["dependency_request_duration_seconds"]; fam != nil && len(fam.GetMetric()) != 0 {
		t.Fatalf("panicked dependency call must not emit completed duration sample, got %+v", fam.GetMetric())
	}
	if g := findMetric(fams["dependency_requests_in_flight"], map[string]string{
		"dependency": dependencyName,
		"operation":  operationCreatePayment,
	}); g == nil || g.GetGauge().GetValue() != 0 {
		t.Fatalf("expected in-flight=0 after panic, got %+v", g)
	}
}
