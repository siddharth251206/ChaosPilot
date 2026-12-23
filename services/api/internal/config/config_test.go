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
			},
		},
		{
			name: "valid overrides",
			env: map[string]string{
				"CHAOSPILOT_LISTEN_ADDR":                   "127.0.0.1:9090",
				"CHAOSPILOT_LOG_LEVEL":                     "  DEBUG ",
				"CHAOSPILOT_SHUTDOWN_TIMEOUT":              "25s",
				"CHAOSPILOT_PROMETHEUS_BASE_URL":           " http://prometheus:9090/ ",
				"CHAOSPILOT_PROMETHEUS_TIMEOUT":            "5s",
				"CHAOSPILOT_MONITOR_ENABLED":               "true",
				"CHAOSPILOT_MONITOR_INTERVAL":              "10s",
				"CHAOSPILOT_TELEMETRY_WINDOW":              "120s",
				"CHAOSPILOT_TELEMETRY_MAX_SAMPLE_AGE":      "30s",
				"CHAOSPILOT_TELEMETRY_COLLECTION_TIMEOUT":  "8s",
				"CHAOSPILOT_DETECT_MAX_LATENCY_P95":        "1.0",
				"CHAOSPILOT_DETECT_RECOVER_LATENCY_P95":    "0.4",
				"CHAOSPILOT_DETECT_MAX_ERROR_RATIO":        "0.2",
				"CHAOSPILOT_DETECT_RECOVER_ERROR_RATIO":    "0.05",
				"CHAOSPILOT_DETECT_MIN_REQUESTS":           "20",
				"CHAOSPILOT_DETECT_CONSECUTIVE_BREACHES":   "4",
				"CHAOSPILOT_DETECT_CONSECUTIVE_RECOVERIES": "5",
				"CHAOSPILOT_DETECT_MAX_OBSERVATION_GAP":    "30s",
			},
			want: Config{
				ListenAddr:                  "127.0.0.1:9090",
				LogLevel:                    "debug",
				ShutdownTimeout:             25 * time.Second,
				PrometheusBaseURL:           "http://prometheus:9090",
				PrometheusTimeout:           5 * time.Second,
				MonitorEnabled:              true,
				MonitorInterval:             10 * time.Second,
				TelemetryWindow:             120 * time.Second,
				TelemetryMaxSampleAge:       30 * time.Second,
				TelemetryCollectionTimeout:  8 * time.Second,
				DetectMaxLatencyP95:         1.0,
				DetectRecoverLatencyP95:     0.4,
				DetectMaxErrorRatio:         0.2,
				DetectRecoverErrorRatio:     0.05,
				DetectMinRequests:           20,
				DetectConsecutiveBreaches:   4,
				DetectConsecutiveRecover:    5,
				DetectMaxObservationGap:     30 * time.Second,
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
			},
		},
		{
			name:    "invalid monitor enabled bool fails",
			env:     map[string]string{"CHAOSPILOT_MONITOR_ENABLED": "maybe"},
			wantErr: true,
		},
		{
			name:    "recover latency above open latency fails",
			env:     map[string]string{"CHAOSPILOT_DETECT_MAX_LATENCY_P95": "0.5", "CHAOSPILOT_DETECT_RECOVER_LATENCY_P95": "0.8"},
			wantErr: true,
		},
		{
			name:    "non-whole-second telemetry window fails",
			env:     map[string]string{"CHAOSPILOT_TELEMETRY_WINDOW": "1500ms"},
			wantErr: true,
		},
		{
			name: "invalid prometheus base url scheme fails",
			env: map[string]string{
				"CHAOSPILOT_PROMETHEUS_BASE_URL": "ftp://prometheus:9090",
			},
			wantErr: true,
		},
		{
			name: "invalid prometheus base url embedded credentials fails",
			env: map[string]string{
				"CHAOSPILOT_PROMETHEUS_BASE_URL": "http://user:pass@prometheus:9090",
			},
			wantErr: true,
		},
		{
			name: "invalid prometheus base url query fails",
			env: map[string]string{
				"CHAOSPILOT_PROMETHEUS_BASE_URL": "http://prometheus:9090?a=1",
			},
			wantErr: true,
		},
		{
			name: "invalid prometheus timeout fails",
			env: map[string]string{
				"CHAOSPILOT_PROMETHEUS_TIMEOUT": "0s",
			},
			wantErr: true,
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
		{
			name: "persistence enabled without monitor fails",
			env: map[string]string{
				"CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED": "true",
				"CHAOSPILOT_DB_APP_USER":                  "chaospilot_app",
				"CHAOSPILOT_DB_APP_PASSWORD":              "local-dev-pass-123",
			},
			wantErr: true,
		},
		{
			name: "persistence enabled rejects bootstrap superuser",
			env: map[string]string{
				"CHAOSPILOT_MONITOR_ENABLED":              "true",
				"CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED": "true",
				"CHAOSPILOT_DB_APP_USER":                  "chaospilot",
				"CHAOSPILOT_DB_APP_PASSWORD":              "local-dev-pass-123",
			},
			wantErr: true,
		},
		{
			name: "persistence enabled rejects empty password",
			env: map[string]string{
				"CHAOSPILOT_MONITOR_ENABLED":              "true",
				"CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED": "true",
				"CHAOSPILOT_DB_APP_USER":                  "chaospilot_app",
			},
			wantErr: true,
		},
		{
			name: "persistence enabled valid overrides",
			env: map[string]string{
				"CHAOSPILOT_MONITOR_ENABLED":              "true",
				"CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED": "true",
				"CHAOSPILOT_DB_HOST":                      "postgres",
				"CHAOSPILOT_DB_PORT":                      "5432",
				"CHAOSPILOT_DB_NAME":                      "chaospilot",
				"CHAOSPILOT_DB_APP_USER":                  "chaospilot_app",
				"CHAOSPILOT_DB_APP_PASSWORD":              "local-dev-pass-123",
				"CHAOSPILOT_DB_MAX_CONNS":                 "4",
				"CHAOSPILOT_MONITOR_MAX_PENDING_BATCH":    "16",
			},
			want: Config{
				ListenAddr:                  DefaultListenAddr,
				LogLevel:                    DefaultLogLevel,
				ShutdownTimeout:             DefaultShutdownTimeout,
				PrometheusBaseURL:           DefaultPrometheusBaseURL,
				PrometheusTimeout:           DefaultPrometheusTimeout,
				MonitorEnabled:              true,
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
				IncidentPersistenceEnabled:  true,
				DBHost:                      "postgres",
				DBPort:                      "5432",
				DBName:                      "chaospilot",
				DBUser:                      "chaospilot_app",
				DBPassword:                  "local-dev-pass-123",
				DBSSLMode:                   DefaultDBSSLMode,
				DBMaxConns:                  4,
				DBConnectTimeout:            DefaultDBConnectTimeout,
				DBQueryTimeout:              DefaultDBQueryTimeout,
				MonitorMaxPendingBatch:      16,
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
			},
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

func TestLongLatencyModelProfileAndInvalidTimeoutCombos(t *testing.T) {
	t.Parallel()
	base := map[string]string{
		"CHAOSPILOT_MONITOR_ENABLED":              "true",
		"CHAOSPILOT_INCIDENT_PERSISTENCE_ENABLED": "true",
		"CHAOSPILOT_DB_APP_USER":                  "chaospilot_app",
		"CHAOSPILOT_DB_APP_PASSWORD":              "local-dev-pass-123",
		"CHAOSPILOT_INVESTIGATOR_ENABLED":         "true",
		"CHAOSPILOT_INVESTIGATOR_MODEL":           "gemini-3.1-flash-lite",
	}
	lookupWith := func(extra map[string]string) func(string) (string, bool) {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return func(k string) (string, bool) {
			v, ok := m[k]
			return v, ok
		}
	}

	cfg, err := LoadFrom(lookupWith(map[string]string{
		"CHAOSPILOT_INVESTIGATOR_PREPARE_TIMEOUT": "15s",
		"CHAOSPILOT_INVESTIGATOR_TIMEOUT":         "105s",
		"CHAOSPILOT_INVESTIGATOR_LEASE_DURATION":  "120s",
		"CHAOSPILOT_AUTO_DISPATCH_ENABLED":        "true",
		"CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION": "145s",
	}))
	if err != nil {
		t.Fatalf("expected valid 45s profile, got %v", err)
	}
	if cfg.InvestigatorPrepareTimeout != 15*time.Second || cfg.InvestigatorTimeout != 105*time.Second || cfg.InvestigatorLeaseDuration != 120*time.Second {
		t.Fatalf("unexpected profile durations: %+v", cfg)
	}

	if _, err := LoadFrom(lookupWith(map[string]string{
		"CHAOSPILOT_INVESTIGATOR_TIMEOUT":        "105s",
		"CHAOSPILOT_INVESTIGATOR_LEASE_DURATION": "110s",
	})); err == nil {
		t.Fatal("expected error when lease margin < 10s")
	}

	if _, err := LoadFrom(lookupWith(map[string]string{
		"CHAOSPILOT_INVESTIGATOR_PREPARE_TIMEOUT": "65s",
	})); err == nil {
		t.Fatal("expected error when prepare timeout > 60s")
	}

	if _, err := LoadFrom(lookupWith(map[string]string{
		"CHAOSPILOT_INVESTIGATOR_PREPARE_TIMEOUT": "15s",
		"CHAOSPILOT_INVESTIGATOR_TIMEOUT":         "105s",
		"CHAOSPILOT_INVESTIGATOR_LEASE_DURATION":  "120s",
		"CHAOSPILOT_AUTO_DISPATCH_ENABLED":        "true",
		"CHAOSPILOT_AUTO_DISPATCH_LEASE_DURATION": "120s",
	})); err == nil {
		t.Fatal("expected error when auto-dispatch lease < prepare + exec + 10s")
	}
}
