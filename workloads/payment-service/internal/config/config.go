package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultListenAddr      = ":8082"
	DefaultLogLevel        = "info"
	DefaultShutdownTimeout = 10 * time.Second
	DefaultMaxPaymentCents = int64(1_000_000)
)

// Config holds immutable runtime configuration for the Payment Service.
type Config struct {
	ListenAddr      string
	LogLevel        string
	ShutdownTimeout time.Duration
	MaxPaymentCents int64
}

// Load reads Payment Service configuration from process environment variables.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads and validates configuration using the provided environment lookup function.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	if lookup == nil {
		return Config{}, fmt.Errorf("config lookup function must not be nil")
	}

	cfg := Config{
		ListenAddr:      DefaultListenAddr,
		LogLevel:        DefaultLogLevel,
		ShutdownTimeout: DefaultShutdownTimeout,
		MaxPaymentCents: DefaultMaxPaymentCents,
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

	if val, ok := lookup("CHAOSPILOT_MAX_PAYMENT_CENTS"); ok {
		cents, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_MAX_PAYMENT_CENTS %q: %w", val, err)
		}
		if cents <= 0 {
			return Config{}, fmt.Errorf("CHAOSPILOT_MAX_PAYMENT_CENTS must be positive, got %d", cents)
		}
		cfg.MaxPaymentCents = cents
	}

	return cfg, nil
}
