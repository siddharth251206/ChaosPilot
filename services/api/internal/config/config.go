package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultListenAddr                 = ":8080"
	DefaultLogLevel                   = "info"
	DefaultShutdownTimeout            = 10 * time.Second
	DefaultPrometheusBaseURL          = "http://127.0.0.1:9090"
	DefaultPrometheusTimeout          = 3 * time.Second
	DefaultMonitorEnabled             = false
	DefaultMonitorInterval            = 5 * time.Second
	DefaultTelemetryWindow            = 60 * time.Second
	DefaultTelemetryMaxSampleAge      = 15 * time.Second
	DefaultTelemetryCollectionTimeout = 10 * time.Second
	DefaultDetectMaxLatencyP95        = 0.5
	DefaultDetectRecoverLatencyP95    = 0.3
	DefaultDetectMaxErrorRatio        = 0.10
	DefaultDetectRecoverErrorRatio    = 0.05
	DefaultDetectMinRequests          = 10.0
	DefaultDetectConsecutiveBreaches  = 3
	DefaultDetectConsecutiveRecover   = 3
	DefaultDetectMaxObservationGap    = 15 * time.Second
)

// Config holds immutable runtime configuration for the ChaosPilot API service.
type Config struct {
	ListenAddr                 string
	LogLevel                   string
	ShutdownTimeout            time.Duration
	PrometheusBaseURL          string
	PrometheusTimeout          time.Duration
	MonitorEnabled             bool
	MonitorInterval            time.Duration
	TelemetryWindow            time.Duration
	TelemetryMaxSampleAge      time.Duration
	TelemetryCollectionTimeout time.Duration
	DetectMaxLatencyP95        float64
	DetectRecoverLatencyP95    float64
	DetectMaxErrorRatio        float64
	DetectRecoverErrorRatio    float64
	DetectMinRequests          float64
	DetectConsecutiveBreaches  int
	DetectConsecutiveRecover   int
	DetectMaxObservationGap    time.Duration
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
		ListenAddr:                 DefaultListenAddr,
		LogLevel:                   DefaultLogLevel,
		ShutdownTimeout:            DefaultShutdownTimeout,
		PrometheusBaseURL:          DefaultPrometheusBaseURL,
		PrometheusTimeout:          DefaultPrometheusTimeout,
		MonitorEnabled:             DefaultMonitorEnabled,
		MonitorInterval:            DefaultMonitorInterval,
		TelemetryWindow:            DefaultTelemetryWindow,
		TelemetryMaxSampleAge:      DefaultTelemetryMaxSampleAge,
		TelemetryCollectionTimeout: DefaultTelemetryCollectionTimeout,
		DetectMaxLatencyP95:        DefaultDetectMaxLatencyP95,
		DetectRecoverLatencyP95:    DefaultDetectRecoverLatencyP95,
		DetectMaxErrorRatio:        DefaultDetectMaxErrorRatio,
		DetectRecoverErrorRatio:    DefaultDetectRecoverErrorRatio,
		DetectMinRequests:          DefaultDetectMinRequests,
		DetectConsecutiveBreaches:  DefaultDetectConsecutiveBreaches,
		DetectConsecutiveRecover:   DefaultDetectConsecutiveRecover,
		DetectMaxObservationGap:    DefaultDetectMaxObservationGap,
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

	if val, ok := lookup("CHAOSPILOT_MONITOR_ENABLED"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_MONITOR_ENABLED %q: %w", val, err)
		}
		cfg.MonitorEnabled = b
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_MONITOR_INTERVAL", &cfg.MonitorInterval); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_TELEMETRY_WINDOW", &cfg.TelemetryWindow); err != nil {
		return Config{}, err
	}
	if cfg.TelemetryWindow < time.Second || cfg.TelemetryWindow%time.Second != 0 {
		return Config{}, fmt.Errorf("CHAOSPILOT_TELEMETRY_WINDOW must be a positive whole number of seconds, got %s", cfg.TelemetryWindow)
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_TELEMETRY_MAX_SAMPLE_AGE", &cfg.TelemetryMaxSampleAge); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_TELEMETRY_COLLECTION_TIMEOUT", &cfg.TelemetryCollectionTimeout); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_DETECT_MAX_OBSERVATION_GAP", &cfg.DetectMaxObservationGap); err != nil {
		return Config{}, err
	}
	if err := parsePositiveFloat(lookup, "CHAOSPILOT_DETECT_MAX_LATENCY_P95", &cfg.DetectMaxLatencyP95); err != nil {
		return Config{}, err
	}
	if err := parsePositiveFloat(lookup, "CHAOSPILOT_DETECT_RECOVER_LATENCY_P95", &cfg.DetectRecoverLatencyP95); err != nil {
		return Config{}, err
	}
	if cfg.DetectRecoverLatencyP95 > cfg.DetectMaxLatencyP95 {
		return Config{}, fmt.Errorf("CHAOSPILOT_DETECT_RECOVER_LATENCY_P95 (%v) must not exceed CHAOSPILOT_DETECT_MAX_LATENCY_P95 (%v)", cfg.DetectRecoverLatencyP95, cfg.DetectMaxLatencyP95)
	}
	if err := parseRatio(lookup, "CHAOSPILOT_DETECT_MAX_ERROR_RATIO", &cfg.DetectMaxErrorRatio); err != nil {
		return Config{}, err
	}
	if err := parseRatio(lookup, "CHAOSPILOT_DETECT_RECOVER_ERROR_RATIO", &cfg.DetectRecoverErrorRatio); err != nil {
		return Config{}, err
	}
	if cfg.DetectRecoverErrorRatio > cfg.DetectMaxErrorRatio {
		return Config{}, fmt.Errorf("CHAOSPILOT_DETECT_RECOVER_ERROR_RATIO (%v) must not exceed CHAOSPILOT_DETECT_MAX_ERROR_RATIO (%v)", cfg.DetectRecoverErrorRatio, cfg.DetectMaxErrorRatio)
	}
	if err := parsePositiveFloat(lookup, "CHAOSPILOT_DETECT_MIN_REQUESTS", &cfg.DetectMinRequests); err != nil {
		return Config{}, err
	}
	if err := parsePositiveInt(lookup, "CHAOSPILOT_DETECT_CONSECUTIVE_BREACHES", &cfg.DetectConsecutiveBreaches); err != nil {
		return Config{}, err
	}
	if err := parsePositiveInt(lookup, "CHAOSPILOT_DETECT_CONSECUTIVE_RECOVERIES", &cfg.DetectConsecutiveRecover); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func parsePositiveDuration(lookup func(string) (string, bool), key string, dst *time.Duration) error {
	val, ok := lookup(key)
	if !ok {
		return nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(val))
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", key, val, err)
	}
	if d <= 0 {
		return fmt.Errorf("%s must be positive, got %s", key, d)
	}
	*dst = d
	return nil
}

func parsePositiveFloat(lookup func(string) (string, bool), key string, dst *float64) error {
	val, ok := lookup(key)
	if !ok {
		return nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
	if err != nil || f <= 0 {
		return fmt.Errorf("invalid %s %q: must be a positive finite number", key, val)
	}
	*dst = f
	return nil
}

func parseRatio(lookup func(string) (string, bool), key string, dst *float64) error {
	val, ok := lookup(key)
	if !ok {
		return nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
	if err != nil || f < 0 || f > 1 {
		return fmt.Errorf("invalid %s %q: must be in [0, 1]", key, val)
	}
	*dst = f
	return nil
}

func parsePositiveInt(lookup func(string) (string, bool), key string, dst *int) error {
	val, ok := lookup(key)
	if !ok {
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil || n < 1 {
		return fmt.Errorf("invalid %s %q: must be an integer >= 1", key, val)
	}
	*dst = n
	return nil
}
