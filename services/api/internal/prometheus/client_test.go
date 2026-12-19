package prometheus

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewValidation(t *testing.T) {
	t.Parallel()

	invalid := []struct {
		name    string
		baseURL string
		timeout time.Duration
	}{
		{"empty url", "", 3 * time.Second},
		{"whitespace url", "   ", 3 * time.Second},
		{"ftp scheme", "ftp://localhost:9090", 3 * time.Second},
		{"missing host", "http://", 3 * time.Second},
		{"embedded credentials", "http://user:pass@localhost:9090", 3 * time.Second},
		{"query string in base", "http://localhost:9090?foo=bar", 3 * time.Second},
		{"fragment in base", "http://localhost:9090#frag", 3 * time.Second},
		{"zero timeout", "http://localhost:9090", 0},
		{"negative timeout", "http://localhost:9090", -1 * time.Second},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(tc.baseURL, tc.timeout); err == nil {
				t.Fatalf("expected error for baseURL=%q timeout=%s", tc.baseURL, tc.timeout)
			}
		})
	}
}

func TestQuerySuccessEncodingAndTimestamp(t *testing.T) {
	t.Parallel()

	var gotMethod, gotPath, gotQuery, gotTime string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("query")
		gotTime = r.URL.Query().Get("time")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"status":"success",
			"data":{
				"resultType":"vector",
				"result":[
					{"metric":{"__name__":"up","job":"order-service","instance":"order-service:8081"},"value":[1797532832.792,"1"]},
					{"metric":{"__name__":"up","job":"payment-service","instance":"payment-service:8082"},"value":[1797532832.792,"0"]}
				]
			},
			"warnings":["warn-1"],
			"infos":["info-1"]
		}`))
	}))
	defer ts.Close()

	c, err := New(ts.URL+"/", 3*time.Second)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer c.CloseIdleConnections()

	expr := `sum by (job) (rate(http_requests_total{code=~"5.."}[1m]))`
	evalTime := time.Unix(1797532832, 500_000_000).UTC()
	res, err := c.Query(context.Background(), expr, evalTime)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}

	if gotMethod != http.MethodGet || gotPath != "/api/v1/query" {
		t.Fatalf("unexpected request %s %s", gotMethod, gotPath)
	}
	if gotQuery != expr {
		t.Fatalf("query mismatch: got %q want %q", gotQuery, expr)
	}
	if gotTime != "1797532832.5" {
		t.Fatalf("time mismatch: got %q want %q", gotTime, "1797532832.5")
	}
	if res.ResultType != "vector" || len(res.Samples) != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Samples[0].Labels["job"] != "order-service" || res.Samples[0].Value != 1 || !res.Samples[0].IsFinite() {
		t.Fatalf("unexpected sample[0]: %+v", res.Samples[0])
	}
	if res.Samples[1].Labels["job"] != "payment-service" || res.Samples[1].Value != 0 || !res.Samples[1].IsFinite() {
		t.Fatalf("unexpected sample[1] (valid zero): %+v", res.Samples[1])
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "warn-1" {
		t.Fatalf("unexpected warnings: %+v", res.Warnings)
	}
	if len(res.Infos) != 1 || res.Infos[0] != "info-1" {
		t.Fatalf("unexpected infos: %+v", res.Infos)
	}
}

func TestQueryEmptyVectorAndNonFiniteValues(t *testing.T) {
	t.Parallel()

	t.Run("empty vector", func(t *testing.T) {
		t.Parallel()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Has("time") {
				t.Errorf("expected no time param for zero evalTime, got %q", r.URL.Query().Get("time"))
			}
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		}))
		defer ts.Close()

		c, _ := New(ts.URL, 3*time.Second)
		res, err := c.Query(context.Background(), "nonexistent_metric", time.Time{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Samples) != 0 {
			t.Fatalf("expected empty vector, got %d samples", len(res.Samples))
		}
	})

	t.Run("NaN +Inf -Inf preserved", func(t *testing.T) {
		t.Parallel()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{
				"status":"success",
				"data":{
					"resultType":"vector",
					"result":[
						{"metric":{"k":"nan"},"value":[1700000000,"NaN"]},
						{"metric":{"k":"pinf"},"value":[1700000000,"+Inf"]},
						{"metric":{"k":"ninf"},"value":[1700000000,"-Inf"]}
					]
				}
			}`))
		}))
		defer ts.Close()

		c, _ := New(ts.URL, 3*time.Second)
		res, err := c.Query(context.Background(), "test_nonfinite", time.Time{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Samples) != 3 {
			t.Fatalf("got %d samples, want 3", len(res.Samples))
		}
		if !math.IsNaN(res.Samples[0].Value) || res.Samples[0].IsFinite() || res.Samples[0].RawValue != "NaN" {
			t.Fatalf("NaN not preserved: %+v", res.Samples[0])
		}
		if !math.IsInf(res.Samples[1].Value, 1) || res.Samples[1].IsFinite() || res.Samples[1].RawValue != "+Inf" {
			t.Fatalf("+Inf not preserved: %+v", res.Samples[1])
		}
		if !math.IsInf(res.Samples[2].Value, -1) || res.Samples[2].IsFinite() || res.Samples[2].RawValue != "-Inf" {
			t.Fatalf("-Inf not preserved: %+v", res.Samples[2])
		}
	})
}

func TestQueryResponseValidationErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		status  int
		body    string
		wantErr error
	}{
		{"http 400", http.StatusBadRequest, `{"status":"error","errorType":"bad_data","error":"parse error"}`, ErrHTTPStatus},
		{"http 503", http.StatusServiceUnavailable, `unavailable`, ErrHTTPStatus},
		{"api error on 200", http.StatusOK, `{"status":"error","errorType":"execution","error":"query failed"}`, ErrAPIError},
		{"unexpected api status", http.StatusOK, `{"status":"unknown","data":{"resultType":"vector","result":[]}}`, ErrInvalidResponse},
		{"unsupported resultType", http.StatusOK, `{"status":"success","data":{"resultType":"matrix","result":[]}}`, ErrInvalidResponse},
		{"missing data", http.StatusOK, `{"status":"success"}`, ErrInvalidResponse},
		{"malformed json", http.StatusOK, `{bad json`, ErrInvalidResponse},
		{"trailing json", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}} {}`, ErrInvalidResponse},
		{"invalid numeric sample", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"notanumber"]}]}}`, ErrInvalidResponse},
		{"numeric instead of string value", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,123]}]}}`, ErrInvalidResponse},
		{"invalid timestamp string", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":["1","1"]}]}}`, ErrInvalidResponse},
		{"negative timestamp", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[-1,"1"]}]}}`, ErrInvalidResponse},
		{"short value tuple", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1]}]}}`, ErrInvalidResponse},
		{"missing metric map", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"value":[1,"1"]}]}}`, ErrInvalidResponse},
		{"oversized body", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]},"padding":"` + strings.Repeat("a", MaxResponseBodyBytes) + `"}`, ErrInvalidResponse},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer ts.Close()

			c, _ := New(ts.URL, 3*time.Second)
			_, err := c.Query(context.Background(), "up", time.Time{})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestQueryTransportTimeoutCancellationAndNoRedirect(t *testing.T) {
	t.Parallel()

	t.Run("timeout", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
		}))
		defer ts.Close()
		defer close(release)

		c, _ := New(ts.URL, 50*time.Millisecond)
		_, err := c.Query(context.Background(), "up", time.Time{})
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("got err=%v, want ErrTimeout", err)
		}
	})

	t.Run("caller canceled", func(t *testing.T) {
		t.Parallel()
		started := make(chan struct{})
		release := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-release
		}))
		defer ts.Close()
		defer close(release)

		c, _ := New(ts.URL, 5*time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := c.Query(ctx, "up", time.Time{})
			errCh <- err
		}()
		<-started
		cancel()
		err := <-errCh
		if !errors.Is(err, ErrCanceled) {
			t.Fatalf("got err=%v, want ErrCanceled", err)
		}
	})

	t.Run("connection refused", func(t *testing.T) {
		t.Parallel()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := ts.URL
		ts.Close()

		c, _ := New(url, 2*time.Second)
		_, err := c.Query(context.Background(), "up", time.Time{})
		if !errors.Is(err, ErrTransport) {
			t.Fatalf("got err=%v, want ErrTransport", err)
		}
	})

	t.Run("redirect not followed", func(t *testing.T) {
		t.Parallel()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://example.invalid/redirected", http.StatusFound)
		}))
		defer ts.Close()

		c, _ := New(ts.URL, 2*time.Second)
		_, err := c.Query(context.Background(), "up", time.Time{})
		if !errors.Is(err, ErrHTTPStatus) {
			t.Fatalf("got err=%v, want ErrHTTPStatus on 302 redirect", err)
		}
	})
}
