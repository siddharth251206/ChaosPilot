package config

import (
	"testing"
	"time"
)

func mapLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoadFrom(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{
			name: "defaults when unset",
			env:  map[string]string{},
			want: Config{
				ListenAddr:      DefaultListenAddr,
				LogLevel:        DefaultLogLevel,
				ShutdownTimeout: DefaultShutdownTimeout,
				MaxPaymentCents: DefaultMaxPaymentCents,
			},
		},
		{
			name: "valid overrides",
			env: map[string]string{
				"CHAOSPILOT_LISTEN_ADDR":       "127.0.0.1:9082",
				"CHAOSPILOT_LOG_LEVEL":         " WARN ",
				"CHAOSPILOT_SHUTDOWN_TIMEOUT":  "15s",
				"CHAOSPILOT_MAX_PAYMENT_CENTS": "50000",
			},
			want: Config{
				ListenAddr:      "127.0.0.1:9082",
				LogLevel:        "warn",
				ShutdownTimeout: 15 * time.Second,
				MaxPaymentCents: 50000,
			},
		},
		{
			name: "empty listen address fails",
			env: map[string]string{
				"CHAOSPILOT_LISTEN_ADDR": " ",
			},
			wantErr: true,
		},
		{
			name: "invalid log level fails",
			env: map[string]string{
				"CHAOSPILOT_LOG_LEVEL": "trace",
			},
			wantErr: true,
		},
		{
			name: "invalid shutdown timeout fails",
			env: map[string]string{
				"CHAOSPILOT_SHUTDOWN_TIMEOUT": "bad",
			},
			wantErr: true,
		},
		{
			name: "non-positive shutdown timeout fails",
			env: map[string]string{
				"CHAOSPILOT_SHUTDOWN_TIMEOUT": "-1s",
			},
			wantErr: true,
		},
		{
			name: "invalid max payment cents fails",
			env: map[string]string{
				"CHAOSPILOT_MAX_PAYMENT_CENTS": "12.34",
			},
			wantErr: true,
		},
		{
			name: "non-positive max payment cents fails",
			env: map[string]string{
				"CHAOSPILOT_MAX_PAYMENT_CENTS": "0",
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := LoadFrom(mapLookup(tc.env))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (config: %+v)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLoadFromNilLookup(t *testing.T) {
	t.Parallel()

	if _, err := LoadFrom(nil); err == nil {
		t.Fatal("expected error for nil lookup function, got nil")
	}
}
