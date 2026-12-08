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
				PaymentBaseURL:  DefaultPaymentBaseURL,
				PaymentTimeout:  DefaultPaymentTimeout,
				LogLevel:        DefaultLogLevel,
				ShutdownTimeout: DefaultShutdownTimeout,
			},
		},
		{
			name: "valid overrides and trailing slash normalization",
			env: map[string]string{
				"CHAOSPILOT_LISTEN_ADDR":      "127.0.0.1:9081",
				"CHAOSPILOT_PAYMENT_BASE_URL": "http://127.0.0.1:9082/",
				"CHAOSPILOT_PAYMENT_TIMEOUT":  "3500ms",
				"CHAOSPILOT_LOG_LEVEL":        " DEBUG ",
				"CHAOSPILOT_SHUTDOWN_TIMEOUT": "20s",
			},
			want: Config{
				ListenAddr:      "127.0.0.1:9081",
				PaymentBaseURL:  "http://127.0.0.1:9082",
				PaymentTimeout:  3500 * time.Millisecond,
				LogLevel:        "debug",
				ShutdownTimeout: 20 * time.Second,
			},
		},
		{
			name: "empty listen address fails",
			env: map[string]string{
				"CHAOSPILOT_LISTEN_ADDR": "  ",
			},
			wantErr: true,
		},
		{
			name: "empty payment base url fails",
			env: map[string]string{
				"CHAOSPILOT_PAYMENT_BASE_URL": "",
			},
			wantErr: true,
		},
		{
			name: "unsupported scheme in payment base url fails",
			env: map[string]string{
				"CHAOSPILOT_PAYMENT_BASE_URL": "ftp://127.0.0.1:8082",
			},
			wantErr: true,
		},
		{
			name: "missing host in payment base url fails",
			env: map[string]string{
				"CHAOSPILOT_PAYMENT_BASE_URL": "http:///payments",
			},
			wantErr: true,
		},
		{
			name: "query string in payment base url fails",
			env: map[string]string{
				"CHAOSPILOT_PAYMENT_BASE_URL": "http://127.0.0.1:8082?debug=1",
			},
			wantErr: true,
		},
		{
			name: "invalid payment timeout fails",
			env: map[string]string{
				"CHAOSPILOT_PAYMENT_TIMEOUT": "abc",
			},
			wantErr: true,
		},
		{
			name: "non-positive payment timeout fails",
			env: map[string]string{
				"CHAOSPILOT_PAYMENT_TIMEOUT": "0s",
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
				"CHAOSPILOT_SHUTDOWN_TIMEOUT": "-5s",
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
