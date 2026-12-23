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
	DefaultListenAddr                  = ":8080"
	DefaultLogLevel                    = "info"
	DefaultShutdownTimeout             = 10 * time.Second
	DefaultPrometheusBaseURL           = "http://127.0.0.1:9090"
	DefaultPrometheusTimeout           = 3 * time.Second
	DefaultMonitorEnabled              = false
	DefaultMonitorInterval             = 5 * time.Second
	DefaultTelemetryWindow             = 60 * time.Second
	DefaultTelemetryMaxSampleAge       = 15 * time.Second
	DefaultTelemetryCollectionTimeout  = 10 * time.Second
	DefaultDetectMaxLatencyP95         = 0.5
	DefaultDetectRecoverLatencyP95     = 0.3
	DefaultDetectMaxErrorRatio         = 0.10
	DefaultDetectRecoverErrorRatio     = 0.05
	DefaultDetectMinRequests           = 10.0
	DefaultDetectConsecutiveBreaches   = 3
	DefaultDetectConsecutiveRecover    = 3
	DefaultDetectMaxObservationGap     = 15 * time.Second
	DefaultIncidentPersistenceEnabled  = false
	DefaultDBHost                      = "postgres"
	DefaultDBPort                      = "5432"
	DefaultDBName                      = "chaospilot"
	DefaultDBSSLMode                   = "disable"
	DefaultDBMaxConns                  = int32(5)
	DefaultDBConnectTimeout            = 5 * time.Second
	DefaultDBQueryTimeout              = 5 * time.Second
	DefaultMonitorMaxPendingBatch      = 64
	DefaultInvestigatorEnabled         = false
	DefaultInvestigatorBaseURL         = "http://127.0.0.1:8090"
	DefaultInvestigatorPrepareTimeout  = 15 * time.Second
	DefaultInvestigatorTimeout         = 35 * time.Second
	DefaultInvestigatorLeaseDuration   = 45 * time.Second
	MinInvestigatorLeaseMargin         = 10 * time.Second
	DefaultInvestigatorProviderName    = "gemini"
	DefaultInvestigatorPromptVersion   = "rca-v1.0"
	DefaultInvestigatorMaxModelAttempt = 2
	DefaultInvestigatorMaxValRetries   = 1
	DefaultInvestigatorMaxOutputTokens = 2048
	DefaultInvestigatorTemperature     = 0.0
	DefaultInvestigatorMaxSamples      = 25
	DefaultAutoDispatchEnabled         = false
	DefaultAutoDispatchWorkers         = 1
	DefaultAutoDispatchMaxQueueDepth   = 16
	DefaultAutoDispatchPollInterval    = 1 * time.Second
	DefaultAutoDispatchCorrelationWin  = 60 * time.Second
	DefaultAutoDispatchServiceCooldown = 5 * time.Minute
	DefaultAutoDispatchGlobalBudget    = 10
	DefaultAutoDispatchLeaseDuration   = 85 * time.Second
	DefaultRecoveryEnabled             = false
	DefaultToxiproxyActuatorEnabled    = false
	DefaultToxiproxyBaseURL            = "http://toxiproxy:8474"
	DefaultToxiproxyAllowedProxies     = "payment-service"
	DefaultRecoveryVerifyLookback      = 60 * time.Second
	DefaultRecoveryVerifyTimeout       = 5 * time.Minute
	DefaultRecoveryVerifyPollInterval  = 5 * time.Second
	DefaultRecoveryVerifyConsecutive   = 3
	DefaultRecoveryVerifyMaxLatencyP95 = 0.3
	DefaultRecoveryVerifyMaxErrorRatio = 0.05
	DefaultRecoveryVerifyMinRequests   = 10.0
	MinRecoveryOperatorTokenLen        = 24
)

// Config holds immutable runtime configuration for the ChaosPilot API service.
type Config struct {
	ListenAddr                  string
	LogLevel                    string
	ShutdownTimeout             time.Duration
	PrometheusBaseURL           string
	PrometheusTimeout           time.Duration
	MonitorEnabled              bool
	MonitorInterval             time.Duration
	TelemetryWindow             time.Duration
	TelemetryMaxSampleAge       time.Duration
	TelemetryCollectionTimeout  time.Duration
	DetectMaxLatencyP95         float64
	DetectRecoverLatencyP95     float64
	DetectMaxErrorRatio         float64
	DetectRecoverErrorRatio     float64
	DetectMinRequests           float64
	DetectConsecutiveBreaches   int
	DetectConsecutiveRecover    int
	DetectMaxObservationGap     time.Duration
	IncidentPersistenceEnabled  bool
	DBHost                      string
	DBPort                      string
	DBName                      string
	DBUser                      string
	DBPassword                  string
	DBSSLMode                   string
	DBMaxConns                  int32
	DBConnectTimeout            time.Duration
	DBQueryTimeout              time.Duration
	MonitorMaxPendingBatch      int
	InvestigatorEnabled         bool
	InvestigatorBaseURL         string
	InvestigatorPrepareTimeout  time.Duration
	InvestigatorTimeout         time.Duration
	InvestigatorLeaseDuration   time.Duration
	InvestigatorProviderName    string
	InvestigatorModel           string
	InvestigatorPromptVersion   string
	InvestigatorMaxModelAttempt int
	InvestigatorMaxValRetries   int
	InvestigatorMaxOutputTokens int
	InvestigatorTemperature     float64
	InvestigatorMaxSamples      int
	AutoDispatchEnabled         bool
	AutoDispatchWorkers         int
	AutoDispatchMaxQueueDepth   int
	AutoDispatchPollInterval    time.Duration
	AutoDispatchCorrelationWin  time.Duration
	AutoDispatchServiceCooldown time.Duration
	AutoDispatchGlobalBudget    int
	AutoDispatchLeaseDuration   time.Duration
	RecoveryEnabled             bool
	ToxiproxyActuatorEnabled    bool
	ToxiproxyBaseURL            string
	ToxiproxyAllowedProxies     string
	RecoveryOperatorToken       string
	RecoveryVerifyLookback      time.Duration
	RecoveryVerifyTimeout       time.Duration
	RecoveryVerifyPollInterval  time.Duration
	RecoveryVerifyConsecutive   int
	RecoveryVerifyMaxLatencyP95 float64
	RecoveryVerifyMaxErrorRatio float64
	RecoveryVerifyMinRequests   float64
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
		ListenAddr:                  DefaultListenAddr,
		LogLevel:                    DefaultLogLevel,
		ShutdownTimeout:             DefaultShutdownTimeout,
		PrometheusBaseURL:           DefaultPrometheusBaseURL,
		PrometheusTimeout:           DefaultPrometheusTimeout,
		MonitorEnabled:              DefaultMonitorEnabled,
		MonitorInterval:             DefaultMonitorInterval,
		TelemetryWindow:             DefaultTelemetryWindow,
		TelemetryMaxSampleAge:       DefaultTelemetryMaxSampleAge,
		TelemetryCollectionTimeout:  DefaultTelemetryCollectionTimeout,
		DetectMaxLatencyP95:         DefaultDetectMaxLatencyP95,
		DetectRecoverLatencyP95:     DefaultDetectRecoverLatencyP95,
		DetectMaxErrorRatio:         DefaultDetectMaxErrorRatio,
		DetectRecoverErrorRatio:     DefaultDetectRecoverErrorRatio,
		DetectMinRequests:           DefaultDetectMinRequests,
		DetectConsecutiveBreaches:   DefaultDetectConsecutiveBreaches,
		DetectConsecutiveRecover:    DefaultDetectConsecutiveRecover,
		DetectMaxObservationGap:     DefaultDetectMaxObservationGap,
		IncidentPersistenceEnabled:  DefaultIncidentPersistenceEnabled,
		DBHost:                      DefaultDBHost,
		DBPort:                      DefaultDBPort,
		DBName:                      DefaultDBName,
		DBSSLMode:                   DefaultDBSSLMode,
		DBMaxConns:                  DefaultDBMaxConns,
		DBConnectTimeout:            DefaultDBConnectTimeout,
		DBQueryTimeout:              DefaultDBQueryTimeout,
		MonitorMaxPendingBatch:      DefaultMonitorMaxPendingBatch,
		InvestigatorEnabled:         DefaultInvestigatorEnabled,
		InvestigatorBaseURL:         DefaultInvestigatorBaseURL,
		InvestigatorPrepareTimeout:  DefaultInvestigatorPrepareTimeout,
		InvestigatorTimeout:         DefaultInvestigatorTimeout,
		InvestigatorLeaseDuration:   DefaultInvestigatorLeaseDuration,
		InvestigatorProviderName:    DefaultInvestigatorProviderName,
		InvestigatorPromptVersion:   DefaultInvestigatorPromptVersion,
		InvestigatorMaxModelAttempt: DefaultInvestigatorMaxModelAttempt,
		InvestigatorMaxValRetries:   DefaultInvestigatorMaxValRetries,
		InvestigatorMaxOutputTokens: DefaultInvestigatorMaxOutputTokens,
		InvestigatorTemperature:     DefaultInvestigatorTemperature,
		InvestigatorMaxSamples:      DefaultInvestigatorMaxSamples,
		AutoDispatchEnabled:         DefaultAutoDispatchEnabled,
		AutoDispatchWorkers:         DefaultAutoDispatchWorkers,
		AutoDispatchMaxQueueDepth:   DefaultAutoDispatchMaxQueueDepth,
		AutoDispatchPollInterval:    DefaultAutoDispatchPollInterval,
		AutoDispatchCorrelationWin:  DefaultAutoDispatchCorrelationWin,
		AutoDispatchServiceCooldown: DefaultAutoDispatchServiceCooldown,
		AutoDispatchGlobalBudget:    DefaultAutoDispatchGlobalBudget,
		AutoDispatchLeaseDuration:   DefaultAutoDispatchLeaseDuration,
		RecoveryEnabled:             DefaultRecoveryEnabled,
		ToxiproxyActuatorEnabled:    DefaultToxiproxyActuatorEnabled,
		ToxiproxyBaseURL:            DefaultToxiproxyBaseURL,
		ToxiproxyAllowedProxies:     DefaultToxiproxyAllowedProxies,
		RecoveryVerifyLookback:      DefaultRecoveryVerifyLookback,
		RecoveryVerifyTimeout:       DefaultRecoveryVerifyTimeout,
		RecoveryVerifyPollInterval:  DefaultRecoveryVerifyPollInterval,
		RecoveryVerifyConsecutive:   DefaultRecoveryVerifyConsecutive,
		RecoveryVerifyMaxLatencyP95: DefaultRecoveryVerifyMaxLatencyP95,
		RecoveryVerifyMaxErrorRatio: DefaultRecoveryVerifyMaxErrorRatio,
		RecoveryVerifyMinRequests:   DefaultRecoveryVerifyMinRequests,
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

	if val, ok := lookup("CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED %q: %w", val, err)
		}
		cfg.IncidentPersistenceEnabled = b
	}
	if val, ok := lookup("CHAOSPILOT_DB_HOST"); ok {
		cfg.DBHost = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_DB_PORT"); ok {
		cfg.DBPort = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_DB_NAME"); ok {
		cfg.DBName = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_DB_APP_USER"); ok {
		cfg.DBUser = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_DB_APP_PASSWORD"); ok {
		cfg.DBPassword = val
	}
	if val, ok := lookup("CHAOSPILOT_DB_SSLMODE"); ok {
		cfg.DBSSLMode = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_DB_MAX_CONNS"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_DB_MAX_CONNS %q: must be an integer >= 1", val)
		}
		cfg.DBMaxConns = int32(n)
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_DB_CONNECT_TIMEOUT", &cfg.DBConnectTimeout); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_DB_QUERY_TIMEOUT", &cfg.DBQueryTimeout); err != nil {
		return Config{}, err
	}
	if err := parsePositiveInt(lookup, "CHAOSPILOT_MONITOR_MAX_PENDING_BATCH", &cfg.MonitorMaxPendingBatch); err != nil {
		return Config{}, err
	}

	if cfg.IncidentPersistenceEnabled {
		if !cfg.MonitorEnabled {
			return Config{}, fmt.Errorf("CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED requires CHAOSPILOT_MONITOR_ENABLED=true")
		}
		if cfg.DBHost == "" || cfg.DBName == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_DB_HOST and CHAOSPILOT_DB_NAME must not be empty when persistence is enabled")
		}
		portNum, err := strconv.Atoi(cfg.DBPort)
		if err != nil || portNum < 1 || portNum > 65535 {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_DB_PORT %q: must be 1..65535", cfg.DBPort)
		}
		if cfg.DBUser == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_DB_APP_USER must be set when persistence is enabled")
		}
		if strings.EqualFold(cfg.DBUser, "chaospilot") {
			return Config{}, fmt.Errorf("CHAOSPILOT_DB_APP_USER must not use the bootstrap superuser role %q", cfg.DBUser)
		}
		if cfg.DBPassword == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_DB_APP_PASSWORD must be set when persistence is enabled")
		}
	}

	if val, ok := lookup("CHAOSPILOT_INVESTIGATOR_ENABLED"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_INVESTIGATOR_ENABLED %q: %w", val, err)
		}
		cfg.InvestigatorEnabled = b
	}
	if val, ok := lookup("CHAOSPILOT_INVESTIGATOR_BASE_URL"); ok {
		trimmed := strings.TrimSpace(val)
		u, err := url.Parse(trimmed)
		if trimmed == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_INVESTIGATOR_BASE_URL %q: must be a valid http/https base URL without credentials, query, or fragment", val)
		}
		cfg.InvestigatorBaseURL = strings.TrimRight(u.String(), "/")
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_INVESTIGATOR_PREPARE_TIMEOUT", &cfg.InvestigatorPrepareTimeout); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_INVESTIGATOR_TIMEOUT", &cfg.InvestigatorTimeout); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_INVESTIGATOR_LEASE_DURATION", &cfg.InvestigatorLeaseDuration); err != nil {
		return Config{}, err
	}
	if val, ok := lookup("CHAOSPILOT_INVESTIGATOR_PROVIDER_NAME"); ok {
		cfg.InvestigatorProviderName = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_INVESTIGATOR_MODEL"); ok {
		cfg.InvestigatorModel = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_INVESTIGATOR_PROMPT_VERSION"); ok {
		cfg.InvestigatorPromptVersion = strings.TrimSpace(val)
	}

	if cfg.InvestigatorEnabled {
		if !cfg.IncidentPersistenceEnabled {
			return Config{}, fmt.Errorf("CHAOSPILOT_INVESTIGATOR_ENABLED requires CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED=true")
		}
		if cfg.InvestigatorModel == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_INVESTIGATOR_MODEL must be set when CHAOSPILOT_INVESTIGATOR_ENABLED=true")
		}
		if cfg.InvestigatorProviderName == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_INVESTIGATOR_PROVIDER_NAME must not be empty when investigator is enabled")
		}
		if cfg.InvestigatorPromptVersion == "" {
			return Config{}, fmt.Errorf("CHAOSPILOT_INVESTIGATOR_PROMPT_VERSION must not be empty when investigator is enabled")
		}
		if cfg.InvestigatorPrepareTimeout > 60*time.Second {
			return Config{}, fmt.Errorf("CHAOSPILOT_INVESTIGATOR_PREPARE_TIMEOUT (%s) must be <= 60s", cfg.InvestigatorPrepareTimeout)
		}
		if cfg.InvestigatorTimeout > 120*time.Second {
			return Config{}, fmt.Errorf("CHAOSPILOT_INVESTIGATOR_TIMEOUT (%s) must be <= 120s", cfg.InvestigatorTimeout)
		}
		if cfg.InvestigatorLeaseDuration < cfg.InvestigatorTimeout+MinInvestigatorLeaseMargin {
			return Config{}, fmt.Errorf("CHAOSPILOT_INVESTIGATOR_LEASE_DURATION (%s) must be >= CHAOSPILOT_INVESTIGATOR_TIMEOUT + %s (%s)",
				cfg.InvestigatorLeaseDuration, MinInvestigatorLeaseMargin, cfg.InvestigatorTimeout+MinInvestigatorLeaseMargin)
		}
	}

	if val, ok := lookup("CHAOSPILOT_AUTO_DISPATCH_ENABLED"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_AUTO_DISPATCH_ENABLED %q: %w", val, err)
		}
		cfg.AutoDispatchEnabled = b
	}
	if err := parsePositiveInt(lookup, "CHAOSPILOT_AUTO_DISPATCH_WORKERS", &cfg.AutoDispatchWorkers); err != nil {
		return Config{}, err
	}
	if err := parsePositiveInt(lookup, "CHAOSPILOT_AUTO_DISPATCH_MAX_QUEUE_DEPTH", &cfg.AutoDispatchMaxQueueDepth); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_AUTO_DISPATCH_POLL_INTERVAL", &cfg.AutoDispatchPollInterval); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_AUTO_DISPATCH_CORRELATION_WINDOW", &cfg.AutoDispatchCorrelationWin); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_AUTO_DISPATCH_SERVICE_COOLDOWN", &cfg.AutoDispatchServiceCooldown); err != nil {
		return Config{}, err
	}
	if val, ok := lookup("CHAOSPILOT_AUTO_DISPATCH_GLOBAL_MODEL_BUDGET"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || n < 0 {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_AUTO_DISPATCH_GLOBAL_MODEL_BUDGET %q: must be an integer >= 0", val)
		}
		cfg.AutoDispatchGlobalBudget = n
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION", &cfg.AutoDispatchLeaseDuration); err != nil {
		return Config{}, err
	}
	if cfg.AutoDispatchEnabled {
		if !cfg.InvestigatorEnabled {
			return Config{}, fmt.Errorf("CHAOSPILOT_AUTO_DISPATCH_ENABLED requires CHAOSPILOT_INVESTIGATOR_ENABLED=true")
		}
		if cfg.AutoDispatchWorkers > 4 {
			return Config{}, fmt.Errorf("CHAOSPILOT_AUTO_DISPATCH_WORKERS must be 1..4, got %d", cfg.AutoDispatchWorkers)
		}
		minDispatchLease := cfg.InvestigatorPrepareTimeout + cfg.InvestigatorTimeout + MinInvestigatorLeaseMargin
		if cfg.AutoDispatchLeaseDuration < minDispatchLease {
			return Config{}, fmt.Errorf("CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION (%s) must be >= %s (prepare timeout + execution timeout + %s margin)",
				cfg.AutoDispatchLeaseDuration, minDispatchLease, MinInvestigatorLeaseMargin)
		}
	}

	// Phase 9.4 controlled recovery & verification configuration (disabled by default).
	if val, ok := lookup("CHAOSPILOT_RECOVERY_ENABLED"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_RECOVERY_ENABLED %q: %w", val, err)
		}
		cfg.RecoveryEnabled = b
	}
	if val, ok := lookup("CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_TOXIPROXY_ACTUATOR_ENABLED %q: %w", val, err)
		}
		cfg.ToxiproxyActuatorEnabled = b
	}
	if val, ok := lookup("CHAOSPILOT_TOXIPROXY_BASE_URL"); ok && strings.TrimSpace(val) != "" {
		cfg.ToxiproxyBaseURL = strings.TrimRight(strings.TrimSpace(val), "/")
	}
	if val, ok := lookup("CHAOSPILOT_TOXIPROXY_ALLOWED_PROXIES"); ok && strings.TrimSpace(val) != "" {
		cfg.ToxiproxyAllowedProxies = strings.TrimSpace(val)
	}
	if val, ok := lookup("CHAOSPILOT_RECOVERY_OPERATOR_TOKEN"); ok {
		cfg.RecoveryOperatorToken = val
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_RECOVERY_VERIFY_LOOKBACK", &cfg.RecoveryVerifyLookback); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_RECOVERY_VERIFY_TIMEOUT", &cfg.RecoveryVerifyTimeout); err != nil {
		return Config{}, err
	}
	if err := parsePositiveDuration(lookup, "CHAOSPILOT_RECOVERY_VERIFY_POLL_INTERVAL", &cfg.RecoveryVerifyPollInterval); err != nil {
		return Config{}, err
	}
	if err := parsePositiveInt(lookup, "CHAOSPILOT_RECOVERY_VERIFY_CONSECUTIVE", &cfg.RecoveryVerifyConsecutive); err != nil {
		return Config{}, err
	}
	if err := parsePositiveFloat(lookup, "CHAOSPILOT_RECOVERY_VERIFY_MAX_LATENCY_P95", &cfg.RecoveryVerifyMaxLatencyP95); err != nil {
		return Config{}, err
	}
	if err := parseRatio(lookup, "CHAOSPILOT_RECOVERY_VERIFY_MAX_ERROR_RATIO", &cfg.RecoveryVerifyMaxErrorRatio); err != nil {
		return Config{}, err
	}
	if err := parsePositiveFloat(lookup, "CHAOSPILOT_RECOVERY_VERIFY_MIN_REQUESTS", &cfg.RecoveryVerifyMinRequests); err != nil {
		return Config{}, err
	}
	if cfg.RecoveryEnabled {
		if !cfg.IncidentPersistenceEnabled {
			return Config{}, fmt.Errorf("CHAOSPILOT_RECOVERY_ENABLED requires CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED=true")
		}
		if len(cfg.RecoveryOperatorToken) < MinRecoveryOperatorTokenLen {
			return Config{}, fmt.Errorf("CHAOSPILOT_RECOVERY_ENABLED requires CHAOSPILOT_RECOVERY_OPERATOR_TOKEN length >= %d", MinRecoveryOperatorTokenLen)
		}
		if cfg.RecoveryVerifyTimeout <= cfg.RecoveryVerifyLookback {
			return Config{}, fmt.Errorf("CHAOSPILOT_RECOVERY_VERIFY_TIMEOUT (%s) must exceed CHAOSPILOT_RECOVERY_VERIFY_LOOKBACK (%s)", cfg.RecoveryVerifyTimeout, cfg.RecoveryVerifyLookback)
		}
	}
	if cfg.ToxiproxyActuatorEnabled {
		u, err := url.Parse(cfg.ToxiproxyBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Config{}, fmt.Errorf("invalid CHAOSPILOT_TOXIPROXY_BASE_URL %q", cfg.ToxiproxyBaseURL)
		}
		if len(cfg.AllowedProxiesList()) == 0 {
			return Config{}, fmt.Errorf("CHAOSPILOT_TOXIPROXY_ALLOWED_PROXIES must be non-empty when actuator enabled")
		}
	}

	return cfg, nil
}

// AllowedProxiesList returns the non-empty comma-separated proxy allowlist entries.
func (c Config) AllowedProxiesList() []string {
	var out []string
	for _, p := range strings.Split(c.ToxiproxyAllowedProxies, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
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
