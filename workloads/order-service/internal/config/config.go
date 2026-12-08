package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	DefaultListenAddr      = ":8081"
	DefaultPaymentBaseURL  = "http://127.0.0.1:8082"
	DefaultPaymentTimeout  = 2 * time.Second
	DefaultLogLevel        = "info"
	DefaultShutdownTimeout = 10 * time.Second
)

// Config holds immutable runtime configuration for the Order Service.
type Config struct {
	ListenAddr      string
	PaymentBaseURL  string
	PaymentTimeout  time.Duration
	LogLevel        string
	ShutdownTimeout time.Duration
}

// Load reads Order Service configuration from process environment variables.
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
		PaymentBaseURL:  DefaultPaymentBaseURL,
		PaymentTimeout:  DefaultPaymentTimeout,
		LogLevel:        DefaultLogLevel,
		ShutdownTimeout: DefaultShutdownTimeout,
	}

	if val, ok := lookup("CHAOSPILOT_LISTEN_ADDR"); ok {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_LISTEN_ADDR must not be empty")
		}
		cfg.ListenAddr = trimmed
	}

	if val, ok := lookup("CHAOSPILOT_PAYMENT_BASE_URL"); ok {
		normalized, err := validateBaseURL(val)
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_PAYMENT_BASE_URL: %w", err)
		}
		cfg.PaymentBaseURL = normalized
	}

	if val, ok := lookup("CHAOSPILOT_PAYMENT_TIMEOUT"); ok {
		d, err := time.ParseDuration(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_PAYMENT_TIMEOUT %q: %w", val, err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("CHAOSPILOT_PAYMENT_TIMEOUT must be positive, got %s", d)
		}
		cfg.PaymentTimeout = d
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

	return cfg, nil
}

func validateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("must not be empty")
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("parse url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("host must not be empty")
	}
	if u.User != nil {
		return "", fmt.Errorf("userinfo is not allowed in base url")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("query and fragment are not allowed in base url")
	}

	return strings.TrimRight(u.String(), "/"), nil
}
