package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/metrics"
)

const (
	maxUpstreamBodyBytes = 64 << 10 // 64 KiB
	maxPaymentIDLength   = 128
	requestIDHeader      = "X-Request-ID"

	dependencyName         = "payment-service"
	operationCreatePayment = "create_payment"

	outcomeSuccess         = "success"
	outcomeDeclined        = "declined"
	outcomeTimeout         = "timeout"
	outcomeTransportError  = "transport_error"
	outcomeUpstreamError   = "upstream_error"
	outcomeInvalidResponse = "invalid_response"
	outcomeCanceled        = "canceled"
)

var (
	// ErrPaymentTimeout indicates the upstream payment request exceeded its deadline while the caller remained connected.
	ErrPaymentTimeout = errors.New("payment request timed out")
	// ErrCallerCanceled indicates the incoming request context was canceled by the caller.
	ErrCallerCanceled = errors.New("caller canceled request")
	// ErrPaymentUnavailable indicates the Payment Service was unreachable or returned an invalid/unexpected response.
	ErrPaymentUnavailable = errors.New("payment service unavailable")
)

// PaymentRequest is the JSON payload sent to POST /payments.
type PaymentRequest struct {
	OrderID     string `json:"order_id"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency"`
}

// PaymentResult is the validated JSON response returned by Payment Service.
type PaymentResult struct {
	PaymentID   string `json:"payment_id"`
	OrderID     string `json:"order_id"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
}

// PaymentClient communicates with Payment Service over HTTP/JSON.
type PaymentClient struct {
	baseURL    string
	timeout    time.Duration
	transport  *http.Transport
	httpClient *http.Client
	metrics    *metrics.Metrics
}

// NewPaymentClient constructs a reusable Payment Service HTTP client without metrics.
func NewPaymentClient(baseURL string, timeout time.Duration) (*PaymentClient, error) {
	return NewPaymentClientWithMetrics(baseURL, timeout, nil)
}

// NewPaymentClientWithMetrics constructs a reusable Payment Service HTTP client wired to m.
func NewPaymentClientWithMetrics(baseURL string, timeout time.Duration, m *metrics.Metrics) (*PaymentClient, error) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return nil, fmt.Errorf("payment base url must not be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("payment base url %q must be a valid http/https URL", baseURL)
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("payment timeout must be positive, got %s", timeout)
	}

	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &PaymentClient{
		baseURL:   strings.TrimRight(u.String(), "/"),
		timeout:   timeout,
		transport: transport,
		metrics:   m,
		httpClient: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// CloseIdleConnections closes any idle pooled HTTP connections to Payment Service.
func (c *PaymentClient) CloseIdleConnections() {
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

// ProcessPayment submits a single payment request without automatic retries.
func (c *PaymentClient) ProcessPayment(ctx context.Context, req PaymentRequest, requestID string) (PaymentResult, error) {
	if ctx == nil {
		return PaymentResult{}, fmt.Errorf("request context must not be nil")
	}

	finish := c.metrics.TrackDependency(dependencyName, operationCreatePayment)
	outcome := ""
	defer func() {
		finish(outcome)
	}()

	if err := ctx.Err(); err != nil {
		typedErr, mappedOutcome := classifyContextError(err)
		outcome = mappedOutcome
		return PaymentResult{}, typedErr
	}

	payload, err := json.Marshal(req)
	if err != nil {
		outcome = outcomeInvalidResponse
		return PaymentResult{}, fmt.Errorf("marshal payment request: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, c.baseURL+"/payments", bytes.NewReader(payload))
	if err != nil {
		outcome = outcomeTransportError
		return PaymentResult{}, fmt.Errorf("build payment http request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if requestID != "" {
		httpReq.Header.Set(requestIDHeader, requestID)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		typedErr, mappedOutcome := classifyTransportError(ctx, callCtx, err)
		outcome = mappedOutcome
		return PaymentResult{}, typedErr
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBodyBytes+1))
	if err != nil {
		typedErr, mappedOutcome := classifyTransportError(ctx, callCtx, err)
		outcome = mappedOutcome
		return PaymentResult{}, typedErr
	}
	if len(rawBody) > maxUpstreamBodyBytes {
		outcome = outcomeInvalidResponse
		return PaymentResult{}, fmt.Errorf("%w: response body exceeded %d bytes", ErrPaymentUnavailable, maxUpstreamBodyBytes)
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPaymentRequired {
		outcome = outcomeUpstreamError
		return PaymentResult{}, fmt.Errorf("%w: unexpected status %d", ErrPaymentUnavailable, resp.StatusCode)
	}

	res, err := decodePaymentResult(rawBody)
	if err != nil {
		outcome = outcomeInvalidResponse
		return PaymentResult{}, fmt.Errorf("%w: %v", ErrPaymentUnavailable, err)
	}

	if err := validatePaymentResult(req, res, resp.StatusCode); err != nil {
		outcome = outcomeInvalidResponse
		return PaymentResult{}, fmt.Errorf("%w: %v", ErrPaymentUnavailable, err)
	}

	if res.Status == "declined" {
		outcome = outcomeDeclined
	} else {
		outcome = outcomeSuccess
	}
	return res, nil
}

func decodePaymentResult(raw []byte) (PaymentResult, error) {
	var res PaymentResult
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&res); err != nil {
		return PaymentResult{}, fmt.Errorf("decode json: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return PaymentResult{}, fmt.Errorf("unexpected trailing data in json response")
	}
	return res, nil
}

func validatePaymentResult(req PaymentRequest, res PaymentResult, statusCode int) error {
	res.PaymentID = strings.TrimSpace(res.PaymentID)
	if res.PaymentID == "" || len(res.PaymentID) > maxPaymentIDLength || hasControlChars(res.PaymentID) {
		return fmt.Errorf("invalid payment_id")
	}
	if res.OrderID != req.OrderID {
		return fmt.Errorf("mismatched order_id %q (want %q)", res.OrderID, req.OrderID)
	}
	if res.AmountCents != req.AmountCents {
		return fmt.Errorf("mismatched amount_cents %d (want %d)", res.AmountCents, req.AmountCents)
	}
	if res.Currency != req.Currency {
		return fmt.Errorf("mismatched currency %q (want %q)", res.Currency, req.Currency)
	}

	switch statusCode {
	case http.StatusOK:
		if res.Status != "approved" {
			return fmt.Errorf("expected status approved for HTTP 200, got %q", res.Status)
		}
	case http.StatusPaymentRequired:
		if res.Status != "declined" {
			return fmt.Errorf("expected status declined for HTTP 402, got %q", res.Status)
		}
	default:
		return fmt.Errorf("unsupported status code %d", statusCode)
	}

	return nil
}

func classifyContextError(err error) (error, string) {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w: %w", ErrCallerCanceled, err), outcomeCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrPaymentTimeout, err), outcomeTimeout
	}
	return fmt.Errorf("%w: %w", ErrPaymentUnavailable, err), outcomeTransportError
}

func classifyTransportError(callerCtx, callCtx context.Context, err error) (error, string) {
	// Distinguish caller disconnect from upstream payment timeout.
	if callerErr := callerCtx.Err(); callerErr != nil {
		return classifyContextError(callerErr)
	}
	if errors.Is(callCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrPaymentTimeout, err), outcomeTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%w: %w", ErrPaymentTimeout, err), outcomeTimeout
	}
	return fmt.Errorf("%w: %w", ErrPaymentUnavailable, err), outcomeTransportError
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
