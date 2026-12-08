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
			},
		},
		{
			name: "valid overrides",
			env: map[string]string{
				"CHAOSPILOT_LISTEN_ADDR":      "127.0.0.1:9090",
				"CHAOSPILOT_LOG_LEVEL":        "  DEBUG ",
				"CHAOSPILOT_SHUTDOWN_TIMEOUT": "25s",
			},
			want: Config{
				ListenAddr:      "127.0.0.1:9090",
				LogLevel:        "debug",
				ShutdownTimeout: 25 * time.Second,
			},
		},
		{
			name: "empty listen address fails",
			env: map[string]string{
				"CHAOSPILOT_LISTEN_ADDR": "   ",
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
				"CHAOSPILOT_SHUTDOWN_TIMEOUT": "not-a-duration",
			},
			wantErr: true,
		},
		{
			name: "non-positive shutdown timeout fails",
			env: map[string]string{
				"CHAOSPILOT_SHUTDOWN_TIMEOUT": "0s",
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
