package prometheus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultTimeout is the default per-request timeout for Prometheus instant queries.
	DefaultTimeout = 3 * time.Second
	// MaxResponseBodyBytes bounds how many bytes the client reads from a Prometheus HTTP response.
	MaxResponseBodyBytes = 1 << 20 // 1 MiB
	// DefaultMaxMatrixSeries caps how many series a single range query may return.
	DefaultMaxMatrixSeries = 64
	// DefaultMaxSamplesPerSeries caps how many timestamped samples each range series may contain.
	DefaultMaxSamplesPerSeries = 256
	queryPath                  = "/api/v1/query"
	queryRangePath             = "/api/v1/query_range"
)

var (
	// ErrCanceled indicates the caller canceled the query context.
	ErrCanceled = errors.New("prometheus query canceled by caller")
	// ErrTimeout indicates the query exceeded its deadline.
	ErrTimeout = errors.New("prometheus query timed out")
	// ErrHTTPStatus indicates Prometheus returned a non-2xx HTTP status code.
	ErrHTTPStatus = errors.New("prometheus unexpected http status")
	// ErrAPIError indicates Prometheus returned a JSON envelope with status="error".
	ErrAPIError = errors.New("prometheus api error")
	// ErrInvalidResponse indicates the response was oversized, malformed, or unsupported.
	ErrInvalidResponse = errors.New("prometheus invalid response")
	// ErrTransport indicates a network or redirect failure before receiving a valid response.
	ErrTransport = errors.New("prometheus transport error")
)

// Sample represents one labeled instant-vector sample returned by Prometheus.
// Non-finite values (NaN, +Inf, -Inf) are preserved verbatim; check IsFinite before numeric comparisons.
type Sample struct {
	Labels    map[string]string
	Timestamp float64
	Value     float64
	RawValue  string
}

// IsFinite reports whether Value is a finite real number (not NaN, +Inf, or -Inf).
func (s Sample) IsFinite() bool {
	return !math.IsNaN(s.Value) && !math.IsInf(s.Value, 0)
}

// QueryResult holds the validated result of a Prometheus instant-vector query.
type QueryResult struct {
	ResultType string
	Samples    []Sample
	Warnings   []string
	Infos      []string
}

// MatrixSeries holds one labeled time series returned by a Prometheus range query.
type MatrixSeries struct {
	Labels  map[string]string
	Samples []Sample
}

// RangeResult holds the validated result of a Prometheus matrix range query.
type RangeResult struct {
	ResultType string
	Series     []MatrixSeries
	Warnings   []string
	Infos      []string
}

// Client is a read-only HTTP client for Prometheus instant queries (GET /api/v1/query).
type Client struct {
	baseURL    string
	timeout    time.Duration
	transport  *http.Transport
	httpClient *http.Client
}

// New constructs a reusable, read-only Prometheus instant-query client.
func New(baseURL string, timeout time.Duration) (*Client, error) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return nil, fmt.Errorf("prometheus base url must not be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("prometheus base url %q must be a valid http/https URL", baseURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("prometheus base url must not include embedded credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("prometheus base url %q must not include query parameters or fragments", baseURL)
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("prometheus timeout must be positive, got %s", timeout)
	}

	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &Client{
		baseURL:   strings.TrimRight(u.String(), "/"),
		timeout:   timeout,
		transport: transport,
		httpClient: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// CloseIdleConnections releases idle pooled HTTP connections held by the client.
func (c *Client) CloseIdleConnections() {
	if c != nil && c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

// Query executes a single read-only instant query against GET /api/v1/query.
// It performs no application-level retries (note: Go's net/http.Transport may still retry
// idempotent GET requests transparently on stale reused keep-alive connections).
// If evalTime is non-zero, it is passed as the explicit evaluation timestamp.
func (c *Client) Query(ctx context.Context, promQL string, evalTime time.Time) (QueryResult, error) {
	if c == nil || c.httpClient == nil {
		return QueryResult{}, fmt.Errorf("prometheus client is not initialized")
	}
	if ctx == nil {
		return QueryResult{}, fmt.Errorf("query context must not be nil")
	}
	expr := strings.TrimSpace(promQL)
	if expr == "" {
		return QueryResult{}, fmt.Errorf("promql expression must not be empty")
	}

	if err := ctx.Err(); err != nil {
		return QueryResult{}, classifyContextErr(err)
	}

	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	endpoint, err := c.buildQueryURL(expr, evalTime)
	if err != nil {
		return QueryResult{}, fmt.Errorf("build prometheus query url: %w", err)
	}

	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return QueryResult{}, fmt.Errorf("%w: build request: %v", ErrTransport, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return QueryResult{}, classifyTransportErr(ctx, callCtx, err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
	if err != nil {
		return QueryResult{}, classifyTransportErr(ctx, callCtx, err)
	}
	if len(rawBody) > MaxResponseBodyBytes {
		return QueryResult{}, fmt.Errorf("%w: response body exceeded %d bytes", ErrInvalidResponse, MaxResponseBodyBytes)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QueryResult{}, formatHTTPError(resp.StatusCode, rawBody)
	}

	return parseResponse(rawBody)
}

// QueryRange executes a bounded, read-only range query against GET /api/v1/query_range.
// Returns ErrInvalidResponse if the server returns more than DefaultMaxMatrixSeries series
// or more than DefaultMaxSamplesPerSeries samples in any single series.
func (c *Client) QueryRange(ctx context.Context, promQL string, start, end time.Time, step time.Duration) (RangeResult, error) {
	if c == nil || c.httpClient == nil {
		return RangeResult{}, fmt.Errorf("prometheus client is not initialized")
	}
	if ctx == nil {
		return RangeResult{}, fmt.Errorf("query context must not be nil")
	}
	expr := strings.TrimSpace(promQL)
	if expr == "" {
		return RangeResult{}, fmt.Errorf("promql expression must not be empty")
	}
	if start.IsZero() || end.IsZero() {
		return RangeResult{}, fmt.Errorf("range start and end timestamps must not be zero")
	}
	startUTC := start.UTC()
	endUTC := end.UTC()
	if endUTC.Before(startUTC) {
		return RangeResult{}, fmt.Errorf("range end (%s) must not precede start (%s)", endUTC.Format(time.RFC3339Nano), startUTC.Format(time.RFC3339Nano))
	}
	if step <= 0 {
		return RangeResult{}, fmt.Errorf("range step must be positive, got %s", step)
	}
	if err := ctx.Err(); err != nil {
		return RangeResult{}, classifyContextErr(err)
	}

	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	endpoint, err := c.buildQueryRangeURL(expr, startUTC, endUTC, step)
	if err != nil {
		return RangeResult{}, fmt.Errorf("build prometheus query_range url: %w", err)
	}

	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return RangeResult{}, fmt.Errorf("%w: build request: %v", ErrTransport, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return RangeResult{}, classifyTransportErr(ctx, callCtx, err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
	if err != nil {
		return RangeResult{}, classifyTransportErr(ctx, callCtx, err)
	}
	if len(rawBody) > MaxResponseBodyBytes {
		return RangeResult{}, fmt.Errorf("%w: response body exceeded %d bytes", ErrInvalidResponse, MaxResponseBodyBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RangeResult{}, formatHTTPError(resp.StatusCode, rawBody)
	}

	return parseRangeResponse(rawBody, DefaultMaxMatrixSeries, DefaultMaxSamplesPerSeries)
}

func (c *Client) buildQueryRangeURL(expr string, start, end time.Time, step time.Duration) (string, error) {
	u, err := url.Parse(c.baseURL + queryRangePath)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("query", expr)
	// Truncate to millisecond precision to match Prometheus's JSON timestamp formatting,
	// preventing sub-millisecond upward rounding from exceeding the caller's cutoff.
	q.Set("start", strconv.FormatFloat(float64(start.Truncate(time.Millisecond).UnixNano())/1e9, 'f', -1, 64))
	q.Set("end", strconv.FormatFloat(float64(end.Truncate(time.Millisecond).UnixNano())/1e9, 'f', -1, 64))
	q.Set("step", strconv.FormatFloat(step.Seconds(), 'f', -1, 64))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type apiRangeEnvelope struct {
	Status    string        `json:"status"`
	Data      *apiRangeData `json:"data"`
	ErrorType string        `json:"errorType"`
	Error     string        `json:"error"`
	Warnings  []string      `json:"warnings"`
	Infos     []string      `json:"infos"`
}

type apiRangeData struct {
	ResultType string            `json:"resultType"`
	Result     []rawMatrixSeries `json:"result"`
}

type rawMatrixSeries struct {
	Metric map[string]string   `json:"metric"`
	Values [][]json.RawMessage `json:"values"`
}

func parseRangeResponse(raw []byte, maxSeries, maxSamples int) (RangeResult, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var env apiRangeEnvelope
	if err := dec.Decode(&env); err != nil {
		return RangeResult{}, fmt.Errorf("%w: decode json: %v", ErrInvalidResponse, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return RangeResult{}, fmt.Errorf("%w: unexpected trailing data after json response", ErrInvalidResponse)
	}

	switch env.Status {
	case "error":
		errType := strings.TrimSpace(env.ErrorType)
		errMsg := strings.TrimSpace(env.Error)
		if errType == "" && errMsg == "" {
			return RangeResult{}, fmt.Errorf("%w: unspecified error", ErrAPIError)
		}
		return RangeResult{}, fmt.Errorf("%w: %s: %s", ErrAPIError, errType, errMsg)
	case "success":
	default:
		return RangeResult{}, fmt.Errorf("%w: unexpected api status %q", ErrInvalidResponse, env.Status)
	}

	if env.Data == nil {
		return RangeResult{}, fmt.Errorf("%w: missing data field", ErrInvalidResponse)
	}
	if env.Data.ResultType != "matrix" {
		return RangeResult{}, fmt.Errorf("%w: unsupported resultType %q (only \"matrix\" is supported)", ErrInvalidResponse, env.Data.ResultType)
	}
	if env.Data.Result == nil {
		return RangeResult{}, fmt.Errorf("%w: missing result array", ErrInvalidResponse)
	}
	if len(env.Data.Result) > maxSeries {
		return RangeResult{}, fmt.Errorf("%w: matrix returned %d series, exceeds cap %d", ErrInvalidResponse, len(env.Data.Result), maxSeries)
	}

	series := make([]MatrixSeries, 0, len(env.Data.Result))
	for i, rs := range env.Data.Result {
		if rs.Metric == nil {
			return RangeResult{}, fmt.Errorf("%w: series[%d] missing metric label object", ErrInvalidResponse, i)
		}
		if rs.Values == nil {
			return RangeResult{}, fmt.Errorf("%w: series[%d] missing values array", ErrInvalidResponse, i)
		}
		if len(rs.Values) > maxSamples {
			return RangeResult{}, fmt.Errorf("%w: series[%d] returned %d samples, exceeds cap %d", ErrInvalidResponse, i, len(rs.Values), maxSamples)
		}

		labels := make(map[string]string, len(rs.Metric))
		for k, v := range rs.Metric {
			labels[k] = v
		}

		samples := make([]Sample, 0, len(rs.Values))
		for j, pair := range rs.Values {
			if len(pair) != 2 {
				return RangeResult{}, fmt.Errorf("%w: series[%d].values[%d] must have 2 elements, got %d", ErrInvalidResponse, i, j, len(pair))
			}
			ts, err := parseTimestamp(pair[0])
			if err != nil {
				return RangeResult{}, fmt.Errorf("%w: series[%d].values[%d] invalid timestamp: %v", ErrInvalidResponse, i, j, err)
			}
			rawVal, parsedVal, err := parseSampleValue(pair[1])
			if err != nil {
				return RangeResult{}, fmt.Errorf("%w: series[%d].values[%d] invalid value: %v", ErrInvalidResponse, i, j, err)
			}
			samples = append(samples, Sample{
				Labels:    labels,
				Timestamp: ts,
				Value:     parsedVal,
				RawValue:  rawVal,
			})
		}

		series = append(series, MatrixSeries{
			Labels:  labels,
			Samples: samples,
		})
	}

	return RangeResult{
		ResultType: env.Data.ResultType,
		Series:     series,
		Warnings:   append([]string(nil), env.Warnings...),
		Infos:      append([]string(nil), env.Infos...),
	}, nil
}

func (c *Client) buildQueryURL(expr string, evalTime time.Time) (string, error) {
	u, err := url.Parse(c.baseURL + queryPath)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("query", expr)
	if !evalTime.IsZero() {
		ts := float64(evalTime.UnixNano()) / 1e9
		q.Set("time", strconv.FormatFloat(ts, 'f', -1, 64))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type apiEnvelope struct {
	Status    string   `json:"status"`
	Data      *apiData `json:"data"`
	ErrorType string   `json:"errorType"`
	Error     string   `json:"error"`
	Warnings  []string `json:"warnings"`
	Infos     []string `json:"infos"`
}

type apiData struct {
	ResultType string            `json:"resultType"`
	Result     []rawVectorSample `json:"result"`
}

type rawVectorSample struct {
	Metric map[string]string `json:"metric"`
	Value  []json.RawMessage `json:"value"`
}

func formatHTTPError(statusCode int, body []byte) error {
	var env apiEnvelope
	if err := json.Unmarshal(body, &env); err == nil && env.Error != "" {
		return fmt.Errorf("%w: status %d (%s): %s", ErrHTTPStatus, statusCode, env.ErrorType, env.Error)
	}
	return fmt.Errorf("%w: status %d", ErrHTTPStatus, statusCode)
}

func parseResponse(raw []byte) (QueryResult, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var env apiEnvelope
	if err := dec.Decode(&env); err != nil {
		return QueryResult{}, fmt.Errorf("%w: decode json: %v", ErrInvalidResponse, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return QueryResult{}, fmt.Errorf("%w: unexpected trailing data after json response", ErrInvalidResponse)
	}

	switch env.Status {
	case "error":
		errType := strings.TrimSpace(env.ErrorType)
		errMsg := strings.TrimSpace(env.Error)
		if errType == "" && errMsg == "" {
			return QueryResult{}, fmt.Errorf("%w: unspecified error", ErrAPIError)
		}
		return QueryResult{}, fmt.Errorf("%w: %s: %s", ErrAPIError, errType, errMsg)
	case "success":
		// continue below
	default:
		return QueryResult{}, fmt.Errorf("%w: unexpected api status %q", ErrInvalidResponse, env.Status)
	}

	if env.Data == nil {
		return QueryResult{}, fmt.Errorf("%w: missing data field", ErrInvalidResponse)
	}
	if env.Data.ResultType != "vector" {
		return QueryResult{}, fmt.Errorf("%w: unsupported resultType %q (only \"vector\" is supported)", ErrInvalidResponse, env.Data.ResultType)
	}
	if env.Data.Result == nil {
		return QueryResult{}, fmt.Errorf("%w: missing result array", ErrInvalidResponse)
	}

	samples := make([]Sample, 0, len(env.Data.Result))
	for i, rs := range env.Data.Result {
		if rs.Metric == nil {
			return QueryResult{}, fmt.Errorf("%w: sample[%d] missing metric label object", ErrInvalidResponse, i)
		}
		if len(rs.Value) != 2 {
			return QueryResult{}, fmt.Errorf("%w: sample[%d] value must have 2 elements, got %d", ErrInvalidResponse, i, len(rs.Value))
		}

		ts, err := parseTimestamp(rs.Value[0])
		if err != nil {
			return QueryResult{}, fmt.Errorf("%w: sample[%d] invalid timestamp: %v", ErrInvalidResponse, i, err)
		}

		rawVal, parsedVal, err := parseSampleValue(rs.Value[1])
		if err != nil {
			return QueryResult{}, fmt.Errorf("%w: sample[%d] invalid value: %v", ErrInvalidResponse, i, err)
		}

		labels := make(map[string]string, len(rs.Metric))
		for k, v := range rs.Metric {
			labels[k] = v
		}
		samples = append(samples, Sample{
			Labels:    labels,
			Timestamp: ts,
			Value:     parsedVal,
			RawValue:  rawVal,
		})
	}

	return QueryResult{
		ResultType: env.Data.ResultType,
		Samples:    samples,
		Warnings:   append([]string(nil), env.Warnings...),
		Infos:      append([]string(nil), env.Infos...),
	}, nil
}

func parseTimestamp(raw json.RawMessage) (float64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == 'n' || trimmed[0] == 't' || trimmed[0] == 'f' {
		return 0, fmt.Errorf("expected JSON number, got %s", string(trimmed))
	}
	var ts float64
	if err := json.Unmarshal(trimmed, &ts); err != nil {
		return 0, err
	}
	if math.IsNaN(ts) || math.IsInf(ts, 0) || ts < 0 {
		return 0, fmt.Errorf("timestamp must be finite and non-negative, got %v", ts)
	}
	return ts, nil
}

func parseSampleValue(raw json.RawMessage) (string, float64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", 0, fmt.Errorf("expected JSON string, got %s", string(trimmed))
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", 0, err
	}
	if s == "" || strings.TrimSpace(s) != s {
		return "", 0, fmt.Errorf("invalid numeric string %q", s)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return "", 0, fmt.Errorf("parse float %q: %w", s, err)
	}
	return s, v, nil
}

func classifyContextErr(err error) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w: %v", ErrCanceled, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	return fmt.Errorf("%w: %v", ErrTransport, err)
}

func classifyTransportErr(callerCtx, callCtx context.Context, err error) error {
	if errors.Is(callerCtx.Err(), context.Canceled) {
		return fmt.Errorf("%w: %v", ErrCanceled, err)
	}
	if errors.Is(callerCtx.Err(), context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	return fmt.Errorf("%w: %v", ErrTransport, err)
}
