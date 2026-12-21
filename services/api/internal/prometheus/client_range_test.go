package prometheus

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQueryRangeValidMatrixAndURLEncoding(t *testing.T) {
	start := time.Date(2026, 12, 20, 19, 10, 18, 0, time.UTC)
	end := time.Date(2026, 12, 20, 19, 12, 18, 0, time.UTC)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("query") != `up{job="order-service"}` {
			t.Errorf("unexpected query: %q", q.Get("query"))
		}
		if q.Get("step") != "5" {
			t.Errorf("unexpected step: %q", q.Get("step"))
		}
		if q.Get("start") == "" || q.Get("end") == "" {
			t.Errorf("missing start or end")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"status": "success",
			"data": {
				"resultType": "matrix",
				"result": [{
					"metric": {"__name__": "up", "job": "order-service"},
					"values": [
						[1797793818, "1"],
						[1797793823, "NaN"],
						[1797793828, "+Inf"],
						[1797793833, "-Inf"]
					]
				}]
			},
			"warnings": ["sample warning"]
		}`))
	}))
	defer ts.Close()

	c, err := New(ts.URL, time.Second)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer c.CloseIdleConnections()

	res, err := c.QueryRange(context.Background(), `up{job="order-service"}`, start, end, 5*time.Second)
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if res.ResultType != "matrix" || len(res.Series) != 1 || len(res.Series[0].Samples) != 4 {
		t.Fatalf("unexpected result: %+v", res)
	}
	s := res.Series[0].Samples
	if !s[0].IsFinite() || s[0].Value != 1 {
		t.Fatalf("sample[0] = %+v, want finite 1", s[0])
	}
	if s[1].IsFinite() || !math.IsNaN(s[1].Value) || s[1].RawValue != "NaN" {
		t.Fatalf("sample[1] = %+v, want NaN", s[1])
	}
	if s[2].IsFinite() || !math.IsInf(s[2].Value, 1) || s[2].RawValue != "+Inf" {
		t.Fatalf("sample[2] = %+v, want +Inf", s[2])
	}
	if s[3].IsFinite() || !math.IsInf(s[3].Value, -1) || s[3].RawValue != "-Inf" {
		t.Fatalf("sample[3] = %+v, want -Inf", s[3])
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "sample warning" {
		t.Fatalf("unexpected warnings: %+v", res.Warnings)
	}
}

func TestQueryRangeValidationAndCaps(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 19, 10, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	cases := []struct {
		name string
		body string
		want error
	}{
		{"empty_matrix_valid", `{"status":"success","data":{"resultType":"matrix","result":[]}}`, nil},
		{"wrong_result_type", `{"status":"success","data":{"resultType":"vector","result":[]}}`, ErrInvalidResponse},
		{"missing_result_array", `{"status":"success","data":{"resultType":"matrix"}}`, ErrInvalidResponse},
		{"missing_values_array", `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"job":"order-service"}}]}}`, ErrInvalidResponse},
		{"trailing_json", `{"status":"success","data":{"resultType":"matrix","result":[]}}{}`, ErrInvalidResponse},
		{"api_error", `{"status":"error","errorType":"bad_data","error":"parse error"}`, ErrAPIError},
		{"negative_timestamp", `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"job":"a"},"values":[[-1,"1"]]}]}}`, ErrInvalidResponse},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer ts.Close()
			c, err := New(ts.URL, time.Second)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer c.CloseIdleConnections()

			_, err = c.QueryRange(context.Background(), "up", t0, t1, 5*time.Second)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got err=%v, want %v", err, tc.want)
			}
		})
	}

	// Series cap exceeded.
	var sb strings.Builder
	sb.WriteString(`{"status":"success","data":{"resultType":"matrix","result":[`)
	for i := 0; i < DefaultMaxMatrixSeries+1; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"metric":{"i":"%d"},"values":[]}`, i)
	}
	sb.WriteString(`]}}`)
	if _, err := parseRangeResponse([]byte(sb.String()), DefaultMaxMatrixSeries, DefaultMaxSamplesPerSeries); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("series cap: got %v, want ErrInvalidResponse", err)
	}

	// Samples cap exceeded.
	var vb strings.Builder
	vb.WriteString(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"job":"a"},"values":[`)
	for i := 0; i < DefaultMaxSamplesPerSeries+1; i++ {
		if i > 0 {
			vb.WriteByte(',')
		}
		fmt.Fprintf(&vb, `[%d,"1"]`, 1700000000+i)
	}
	vb.WriteString(`]}]}}`)
	if _, err := parseRangeResponse([]byte(vb.String()), DefaultMaxMatrixSeries, DefaultMaxSamplesPerSeries); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("samples cap: got %v, want ErrInvalidResponse", err)
	}

	// Argument validation.
	c, _ := New("http://127.0.0.1:9090", time.Second)
	nsStart := time.Date(2026, 12, 21, 11, 1, 39, 629735974, time.UTC)
	nsEnd := time.Date(2026, 12, 21, 11, 3, 39, 629735974, time.UTC)
	builtURL, err := c.buildQueryRangeURL("up", nsStart, nsEnd, 5*time.Second)
	if err != nil {
		t.Fatalf("buildQueryRangeURL: %v", err)
	}
	if !strings.Contains(builtURL, "end=1797851019.629") {
		t.Fatalf("expected end truncated to millisecond precision (.629) to avoid rounding above cutoff, got %s", builtURL)
	}
	if _, err := c.QueryRange(context.Background(), "up", t1, t0, 5*time.Second); err == nil {
		t.Fatal("expected error for end < start")
	}
	if _, err := c.QueryRange(context.Background(), "up", time.Time{}, t1, 5*time.Second); err == nil {
		t.Fatal("expected error for zero start")
	}
	if _, err := c.QueryRange(context.Background(), "up", t0, t1, 0); err == nil {
		t.Fatal("expected error for zero step")
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.QueryRange(canceledCtx, "up", t0, t1, 5*time.Second); !errors.Is(err, ErrCanceled) {
		t.Fatalf("canceled ctx: got %v, want ErrCanceled", err)
	}
}
