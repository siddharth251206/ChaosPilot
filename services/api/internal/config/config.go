package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	DefaultListenAddr        = ":8080"
	DefaultLogLevel          = "info"
	DefaultShutdownTimeout   = 10 * time.Second
	DefaultPrometheusBaseURL = "http://127.0.0.1:9090"
	DefaultPrometheusTimeout = 3 * time.Second
)

// Config holds immutable runtime configuration for the ChaosPilot API service.
type Config struct {
	ListenAddr        string
	LogLevel          string
	ShutdownTimeout   time.Duration
	PrometheusBaseURL string
	PrometheusTimeout time.Duration
}

// Load reads service configuration from process environment variables.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads and validates service configuration using the provided environment lookup function.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	if lookup == nil {
		return Config{}, fmt.Errorf("config lookup function must not be nil")
	}

	cfg := Config{
		ListenAddr:        DefaultListenAddr,
		LogLevel:          DefaultLogLevel,
		ShutdownTimeout:   DefaultShutdownTimeout,
		PrometheusBaseURL: DefaultPrometheusBaseURL,
		PrometheusTimeout: DefaultPrometheusTimeout,
	}

	if val, ok := lookup("CHAOSPILOT_LISTEN_ADDR"); ok {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_LISTEN_ADDR must not be empty")
		}
		cfg.ListenAddr = trimmed
	}

	if val, ok := lookup("CHAOSPILOT_LOG_LEVEL"); ok {
		normalized := strings.ToLower(strings.TrimSpace(val))
		switch normalized {
		case "debug", "info", "warn", "error":
			cfg.LogLevel = normalized
		default:
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_LOG_LEVEL %q: must be one of debug, info, warn, error", val)
		}
	}

	if val, ok := lookup("CHAOSPILOT_SHUTDOWN_TIMEOUT"); ok {
		d, err := time.ParseDuration(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_SHUTDOWN_TIMEOUT %q: %w", val, err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("CHAOSPILOT_SHUTDOWN_TIMEOUT must be positive, got %s", d)
		}
		cfg.ShutdownTimeout = d
	}

	if val, ok := lookup("CHAOSPILOT_PROMETHEUS_BASE_URL"); ok {
		trimmed := strings.TrimSpace(val)
		u, err := url.Parse(trimmed)
		if trimmed == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_PROMETHEUS_BASE_URL %q: must be a valid http/https base URL without credentials, query, or fragment", val)
		}
		cfg.PrometheusBaseURL = strings.TrimRight(u.String(), "/")
	}

	if val, ok := lookup("CHAOSPILOT_PROMETHEUS_TIMEOUT"); ok {
		d, err := time.ParseDuration(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_PROMETHEUS_TIMEOUT %q: %w", val, err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("CHAOSPILOT_PROMETHEUS_TIMEOUT must be positive, got %s", d)
		}
		cfg.PrometheusTimeout = d
	}

	return cfg, nil
}
