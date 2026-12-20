package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/incident"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
)

func TestConfigValidationAndDefaults(t *testing.T) {
	cfg, err := (Config{DSN: "postgres://chaospilot_app:supersecret@127.0.0.1:5432/chaospilot_test?sslmode=disable"}).Validate()
	if err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
	if cfg.MaxConns != DefaultMaxConns {
		t.Fatalf("MaxConns = %d, want %d", cfg.MaxConns, DefaultMaxConns)
	}
	if cfg.ConnectTimeout != DefaultConnectTimeout || cfg.QueryTimeout != DefaultQueryTimeout {
		t.Fatalf("unexpected default timeouts: connect=%s query=%s", cfg.ConnectTimeout, cfg.QueryTimeout)
	}

	cases := []struct {
		name string
		cfg  Config
	}{
		{"empty dsn", Config{}},
		{"wrong scheme", Config{DSN: "http://127.0.0.1:5432/db"}},
		{"missing host", Config{DSN: "postgres:///db"}},
		{"missing database", Config{DSN: "postgres://user:pass@127.0.0.1:5432/"}},
		{"extra path segment", Config{DSN: "postgres://user:pass@127.0.0.1:5432/a/b"}},
		{"negative max conns", Config{DSN: "postgres://user:pass@127.0.0.1:5432/db", MaxConns: -1}},
		{"min exceeds max", Config{DSN: "postgres://user:pass@127.0.0.1:5432/db", MaxConns: 2, MinConns: 3}},
		{"negative connect timeout", Config{DSN: "postgres://user:pass@127.0.0.1:5432/db", ConnectTimeout: -time.Second}},
		{"negative query timeout", Config{DSN: "postgres://user:pass@127.0.0.1:5432/db", QueryTimeout: -time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.cfg.Validate(); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("got err=%v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestRedactedDSNAndOpenErrorNeverExposeCredentials(t *testing.T) {
	secret := "VerySecretPassword123!"
	dsn := "postgres://chaospilot_app:" + secret + "@127.0.0.1:1/chaospilot_test?sslmode=disable"
	redacted := RedactedDSN(dsn)
	if strings.Contains(redacted, secret) {
		t.Fatalf("RedactedDSN leaked secret: %s", redacted)
	}
	if !strings.Contains(redacted, "REDACTED") {
		t.Fatalf("RedactedDSN missing REDACTED marker: %s", redacted)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := Open(ctx, Config{DSN: dsn, ConnectTimeout: 300 * time.Millisecond, QueryTimeout: 300 * time.Millisecond})
	if err == nil {
		t.Fatalf("expected Open to fail against closed port 1")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("Open error leaked password: %v", err)
	}
	if !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable, got %v", err)
	}
}

func TestBuildDSNPercentEncodesSpecialCharacters(t *testing.T) {
	pw := "p@ss:w/rd?#%&+"
	dsn := BuildDSN("postgres", "5432", "chaospilot_verify", "chaospilot_app", pw, "disable")
	if strings.Contains(dsn, pw) {
		t.Fatalf("expected special chars to be percent-encoded in DSN")
	}
	cfg, err := (Config{DSN: dsn}).Validate()
	if err != nil {
		t.Fatalf("encoded DSN failed validation: %v", err)
	}
	if cfg.DSN != dsn {
		t.Fatalf("unexpected DSN normalization")
	}
}

func TestClassifyError(t *testing.T) {
	cases := []struct {
		name string
		in   error
		want error
	}{
		{"unique violation", &pgconn.PgError{Code: "23505", ConstraintName: "idx"}, ErrConflict},
		{"fk violation", &pgconn.PgError{Code: "23503", ConstraintName: "fk"}, ErrInvalidInput},
		{"check violation", &pgconn.PgError{Code: "23514", ConstraintName: "chk"}, ErrInvalidInput},
		{"connection exception", &pgconn.PgError{Code: "08006"}, ErrStorageUnavailable},
		{"admin shutdown", &pgconn.PgError{Code: "57P01"}, ErrStorageUnavailable},
		{"deadline exceeded", context.DeadlineExceeded, ErrStorageUnavailable},
		{"canceled", context.Canceled, ErrStorageUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyError("op", tc.in)
			if !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAnomalyPayloadsEqualPreservesNanosecondsAndDetectsConflicts(t *testing.T) {
	obs := 2.0695
	ev, err := incident.FromTransitionEvent(detection.TransitionEvent{
		Type:             detection.EventAnomalyOpened,
		Service:          telemetry.OrderService,
		RuleID:           detection.RuleHighLatencyP95,
		FirstObservedAt:  time.Date(2026, 12, 20, 17, 26, 37, 680935796, time.UTC),
		ConfirmedAt:      time.Date(2026, 12, 20, 17, 26, 47, 681619436, time.UTC),
		Observed:         &obs,
		Threshold:        0.5,
		Unit:             telemetry.UnitSeconds,
		ConsecutiveCount: 3,
		Reason:           detection.ReasonLatencyThresholdExceeded,
		Message:          "latency exceeded",
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !AnomalyPayloadsEqual(raw, ev) {
		t.Fatalf("expected identical event to match")
	}

	// Conflicting observed value must be detected even though EventID is unchanged.
	conflict := ev
	other := 9.9999
	conflict.Observed = &other
	if AnomalyPayloadsEqual(raw, conflict) {
		t.Fatalf("expected conflicting observed value to mismatch")
	}

	// Conflicting prose message must also be detected.
	conflictMsg := ev
	conflictMsg.Message = "tampered message"
	if AnomalyPayloadsEqual(raw, conflictMsg) {
		t.Fatalf("expected conflicting message to mismatch")
	}
}
