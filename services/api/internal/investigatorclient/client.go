package investigatorclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultPrepareMaxBytes = 2 * 1024 * 1024 // 2 MiB
	defaultExecuteMaxBytes = 256 * 1024      // 256 KiB
	preparePath            = "/api/v1/investigations/prepare"
	executeFrozenPath      = "/api/v1/investigations/execute-frozen"
)

var (
	// ErrNotConfigured indicates the Python investigator returned explicit 503 investigator_not_configured.
	ErrNotConfigured = errors.New("investigator not configured")
	// ErrBadRequest indicates a definitive pre-model 400/422 rejection (no model call executed).
	ErrBadRequest = errors.New("investigator rejected request")
	// ErrNotFound indicates the incident or opening event was not found during prepare.
	ErrNotFound = errors.New("investigation evidence not found")
	// ErrUnavailable indicates the investigator was unreachable during non-paid preparation.
	ErrUnavailable = errors.New("investigator unavailable")
	// ErrUncertainExecution indicates a paid execute-frozen call failed ambiguously after dispatch
	// (timeout, transport loss, malformed/truncated JSON, or unexpected 5xx without validated result).
	ErrUncertainExecution = errors.New("investigator execution outcome uncertain")
)

// PrepareRequest matches contracts/investigation-request.v1.schema.json.
type PrepareRequest struct {
	SchemaVersion  string `json:"schema_version"`
	IncidentID     string `json:"incident_id"`
	OpeningEventID string `json:"opening_event_id"`
	Mode           string `json:"mode"`
}

// PrepareResponse captures the canonical frozen context emitted by Python /prepare.
type PrepareResponse struct {
	SchemaVersion         string          `json:"schema_version"`
	Mode                  string          `json:"mode"`
	EvidenceContentDigest string          `json:"evidence_content_digest"`
	FrozenContextJSON     string          `json:"frozen_context_json"`
	Context               json.RawMessage `json:"context"`
}

// FrozenExecutionRequest matches contracts/investigation-execute-frozen-request.v1.schema.json.
type FrozenExecutionRequest struct {
	SchemaVersion         string `json:"schema_version"`
	IncidentID            string `json:"incident_id"`
	OpeningEventID        string `json:"opening_event_id"`
	SnapshotID            string `json:"snapshot_id"`
	EvidenceContentDigest string `json:"evidence_content_digest"`
	FrozenContextJSON     string `json:"frozen_context_json"`
	PromptVersion         string `json:"prompt_version"`
	ProviderName          string `json:"provider_name"`
	ConfiguredModel       string `json:"configured_model"`
	Mode                  string `json:"mode"`
}

// ExecuteFrozenResponse carries the HTTP status code and raw untrusted JSON body for domain validation.
type ExecuteFrozenResponse struct {
	StatusCode int
	RawBody    []byte
}

// Client is a narrow, bounded, zero-retry HTTP client for the Python investigation service.
type Client struct {
	baseURL    string
	httpClient *http.Client
	prepareMax int64
	executeMax int64
}

// New constructs a validated investigator Client with redirects disabled and explicit timeout.
func New(baseURL string, timeout time.Duration) (*Client, error) {
	trimmed := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmed)
	if trimmed == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid investigator base URL: must be http/https without credentials, query, or fragment")
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("investigator timeout must be positive")
	}
	hc := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Client{
		baseURL:    strings.TrimRight(u.String(), "/"),
		httpClient: hc,
		prepareMax: defaultPrepareMaxBytes,
		executeMax: defaultExecuteMaxBytes,
	}, nil
}

// CloseIdleConnections releases idle pooled HTTP connections.
func (c *Client) CloseIdleConnections() {
	if c != nil && c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
}

// Prepare calls POST /api/v1/investigations/prepare (read-only, zero model calls).
func (c *Client) Prepare(ctx context.Context, incidentID, openingEventID string) (PrepareResponse, error) {
	body, err := json.Marshal(PrepareRequest{
		SchemaVersion:  "1.0",
		IncidentID:     incidentID,
		OpeningEventID: openingEventID,
		Mode:           "prepare_only",
	})
	if err != nil {
		return PrepareResponse{}, fmt.Errorf("%w: encode prepare request", ErrBadRequest)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+preparePath, bytes.NewReader(body))
	if err != nil {
		return PrepareResponse{}, fmt.Errorf("%w: build prepare request", ErrBadRequest)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return PrepareResponse{}, fmt.Errorf("%w: prepare request timed out or canceled", ErrUnavailable)
		}
		return PrepareResponse{}, fmt.Errorf("%w: prepare transport error", ErrUnavailable)
	}
	defer resp.Body.Close()

	raw, truncated, err := readBounded(resp.Body, c.prepareMax)
	if err != nil {
		return PrepareResponse{}, fmt.Errorf("%w: read prepare response", ErrUnavailable)
	}
	if truncated {
		return PrepareResponse{}, fmt.Errorf("%w: prepare response exceeded %d bytes", ErrUnavailable, c.prepareMax)
	}

	switch {
	case resp.StatusCode == http.StatusOK:
		var out PrepareResponse
		if err := decodeStrictJSON(raw, &out); err != nil {
			return PrepareResponse{}, fmt.Errorf("%w: invalid prepare JSON payload", ErrUnavailable)
		}
		if out.SchemaVersion != "1.0" || out.Mode != "prepare_only" || out.FrozenContextJSON == "" || out.EvidenceContentDigest == "" {
			return PrepareResponse{}, fmt.Errorf("%w: prepare response missing required frozen context fields", ErrUnavailable)
		}
		return out, nil
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity:
		return PrepareResponse{}, fmt.Errorf("%w: prepare returned HTTP %d", ErrBadRequest, resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return PrepareResponse{}, fmt.Errorf("%w: prepare returned HTTP 404", ErrNotFound)
	default:
		return PrepareResponse{}, fmt.Errorf("%w: prepare returned HTTP %d", ErrUnavailable, resp.StatusCode)
	}
}

// ExecuteFrozen sends the exact canonical frozen context bytes to POST /api/v1/investigations/execute-frozen.
// Performs ZERO automatic retries. Any ambiguous failure after dispatch returns ErrUncertainExecution.
func (c *Client) ExecuteFrozen(ctx context.Context, payload FrozenExecutionRequest) (ExecuteFrozenResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return ExecuteFrozenResponse{}, fmt.Errorf("%w: encode execute-frozen request", ErrBadRequest)
	}
	if int64(len(body)) > c.prepareMax {
		return ExecuteFrozenResponse{}, fmt.Errorf("%w: execute-frozen request exceeds maximum size", ErrBadRequest)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+executeFrozenPath, bytes.NewReader(body))
	if err != nil {
		return ExecuteFrozenResponse{}, fmt.Errorf("%w: build execute-frozen request", ErrBadRequest)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Fail closed: once Do() fails on a paid endpoint, treat outcome as uncertain.
		return ExecuteFrozenResponse{}, fmt.Errorf("%w: execute-frozen transport failure or timeout", ErrUncertainExecution)
	}
	defer resp.Body.Close()

	raw, truncated, err := readBounded(resp.Body, c.executeMax)
	if err != nil {
		return ExecuteFrozenResponse{}, fmt.Errorf("%w: read execute-frozen response", ErrUncertainExecution)
	}
	if truncated {
		return ExecuteFrozenResponse{}, fmt.Errorf("%w: execute-frozen response exceeded %d bytes", ErrUncertainExecution, c.executeMax)
	}

	// Explicit pre-model rejection responses guarantee zero model execution.
	if resp.StatusCode == http.StatusServiceUnavailable {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errBody) == nil && errBody.Error == "investigator_not_configured" {
			return ExecuteFrozenResponse{StatusCode: resp.StatusCode, RawBody: raw}, ErrNotConfigured
		}
	}
	if resp.StatusCode == http.StatusUnprocessableEntity {
		return ExecuteFrozenResponse{StatusCode: resp.StatusCode, RawBody: raw}, fmt.Errorf("%w: schema rejected with HTTP 422", ErrBadRequest)
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusServiceUnavailable {
		return ExecuteFrozenResponse{StatusCode: resp.StatusCode, RawBody: raw}, nil
	}
	// Unexpected status codes (e.g. 500, 502, 504, 3xx redirect blocked) are ambiguous post-dispatch.
	return ExecuteFrozenResponse{}, fmt.Errorf("%w: unexpected HTTP %d from execute-frozen", ErrUncertainExecution, resp.StatusCode)
}

func readBounded(r io.Reader, limit int64) ([]byte, bool, error) {
	lr := io.LimitReader(r, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return nil, true, nil
	}
	return data, false, nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("trailing JSON data")
	}
	return nil
}
