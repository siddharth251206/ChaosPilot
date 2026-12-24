package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/actuator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/config"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/coordinator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/dispatcher"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/evidence"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/executor"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigation"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigator"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/investigatorclient"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/logging"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/monitoring"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/server"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/storage/postgres"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/verifier"
)

const serviceName = "chaospilot-api"

// version can be overridden at build time via -ldflags "-X main.version=...".
var version = "0.1.0-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "chaospilot-api error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logOut io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger, err := logging.New(logOut, cfg.LogLevel)
	if err != nil {
		return fmt.Errorf("initialize logger: %w", err)
	}

	logger.Info("starting service",
		"service", serviceName,
		"version", version,
		"listen_addr", cfg.ListenAddr,
		"log_level", cfg.LogLevel,
		"shutdown_timeout", cfg.ShutdownTimeout.String(),
		"prometheus_base_url", cfg.PrometheusBaseURL,
		"prometheus_timeout", cfg.PrometheusTimeout.String(),
		"monitor_enabled", cfg.MonitorEnabled,
		"incident_persistence_enabled", cfg.IncidentPersistenceEnabled,
		"investigator_enabled", cfg.InvestigatorEnabled,
		"auto_dispatch_enabled", cfg.AutoDispatchEnabled,
		"recovery_enabled", cfg.RecoveryEnabled,
		"toxiproxy_actuator_enabled", cfg.ToxiproxyActuatorEnabled,
	)

	var (
		promClient        *prometheus.Client
		pgDB              *postgres.DB
		incidentReader    server.IncidentReader
		evidenceProvider  server.EvidenceProvider
		investigationSvc  server.InvestigationService
		recoveryReader    server.RecoveryReader
		reliabilityReader server.ReliabilityReader
		labRecoverySvc    server.LabRecoveryService
		operatorToken     string
		invClient         *investigatorclient.Client
		triggerTimeout    time.Duration
		monDone           chan struct{}
		dispatchDone      chan struct{}
		verifyDone        chan struct{}
	)
	if cfg.MonitorEnabled {
		promClient, err = prometheus.New(cfg.PrometheusBaseURL, cfg.PrometheusTimeout)
		if err != nil {
			return fmt.Errorf("create prometheus client: %w", err)
		}
		defer promClient.CloseIdleConnections()

		collector, err := telemetry.New(promClient, telemetry.Config{
			Window:            cfg.TelemetryWindow,
			CollectionTimeout: cfg.TelemetryCollectionTimeout,
		})
		if err != nil {
			return fmt.Errorf("create telemetry collector: %w", err)
		}

		evaluator, err := detection.New(detection.Config{
			MaxLatencyP95Seconds: cfg.DetectMaxLatencyP95,
			MaxErrorRatio5xx:     cfg.DetectMaxErrorRatio,
			MinRequestCount:      cfg.DetectMinRequests,
		})
		if err != nil {
			return fmt.Errorf("create rule evaluator: %w", err)
		}

		detector, err := detection.NewStateful(detection.StatefulConfig{
			ConsecutiveBreaches:      cfg.DetectConsecutiveBreaches,
			ConsecutiveRecoveries:    cfg.DetectConsecutiveRecover,
			OpenLatencyP95Seconds:    cfg.DetectMaxLatencyP95,
			RecoverLatencyP95Seconds: cfg.DetectRecoverLatencyP95,
			OpenErrorRatio5xx:        cfg.DetectMaxErrorRatio,
			RecoverErrorRatio5xx:     cfg.DetectRecoverErrorRatio,
			MaxObservationGap:        cfg.DetectMaxObservationGap,
		})
		if err != nil {
			return fmt.Errorf("create stateful detector: %w", err)
		}

		monCfg := monitoring.Config{
			Interval:        cfg.MonitorInterval,
			MaxSampleAge:    cfg.TelemetryMaxSampleAge,
			MaxPendingBatch: cfg.MonitorMaxPendingBatch,
			Logger:          logger,
		}

		if cfg.IncidentPersistenceEnabled {
			dsn := postgres.BuildDSN(cfg.DBHost, cfg.DBPort, cfg.DBName, cfg.DBUser, cfg.DBPassword, cfg.DBSSLMode)
			pgDB, err = postgres.Open(ctx, postgres.Config{
				DSN:            dsn,
				MaxConns:       cfg.DBMaxConns,
				ConnectTimeout: cfg.DBConnectTimeout,
				QueryTimeout:   cfg.DBQueryTimeout,
			})
			if err != nil {
				// Fail explicitly rather than silently downgrading enabled persistence into log-only mode.
				logger.Error("incident persistence database connection failed",
					"db_host", cfg.DBHost,
					"db_name", cfg.DBName,
					"db_user", cfg.DBUser,
					"error", err.Error(),
				)
				return fmt.Errorf("open incident persistence database: %w", err)
			}
			logger.Info("incident persistence connected",
				"db_host", cfg.DBHost,
				"db_port", cfg.DBPort,
				"db_name", cfg.DBName,
				"db_user", cfg.DBUser,
				"db_max_conns", cfg.DBMaxConns,
			)

			repo, err := postgres.NewRepository(pgDB)
			if err != nil {
				pgDB.Close()
				return fmt.Errorf("create incident repository: %w", err)
			}
			coord, err := coordinator.New(repo, coordinator.Config{})
			if err != nil {
				pgDB.Close()
				return fmt.Errorf("create incident coordinator: %w", err)
			}
			evCollector, err := evidence.NewCollector(repo, promClient, evidence.Config{
				QueryTimeout: cfg.PrometheusTimeout,
			})
			if err != nil {
				pgDB.Close()
				return fmt.Errorf("create diagnostic evidence collector: %w", err)
			}
			monCfg.Processor = coord
			monCfg.EpisodeLister = repo
			monCfg.StateRestorer = detector
			incidentReader = repo
			evidenceProvider = evCollector
			reliabilityReader = repo

			if cfg.InvestigatorEnabled {
				invClient, err = investigatorclient.New(cfg.InvestigatorBaseURL, cfg.InvestigatorTimeout)
				if err != nil {
					pgDB.Close()
					return fmt.Errorf("create investigator client: %w", err)
				}
				defer invClient.CloseIdleConnections()

				orch, err := investigator.New(repo, invClient, investigator.Config{
					PromptVersion:   cfg.InvestigatorPromptVersion,
					ProviderName:    cfg.InvestigatorProviderName,
					ConfiguredModel: cfg.InvestigatorModel,
					PrepareTimeout:  cfg.InvestigatorPrepareTimeout,
					Timeout:         cfg.InvestigatorTimeout,
					LeaseDuration:   cfg.InvestigatorLeaseDuration,
					ExecutionConfig: investigation.ExecutionConfig{
						MaxModelAttempts:     cfg.InvestigatorMaxModelAttempt,
						MaxValidationRetries: cfg.InvestigatorMaxValRetries,
						MaxOutputTokens:      cfg.InvestigatorMaxOutputTokens,
						Temperature:          cfg.InvestigatorTemperature,
						OverallTimeoutSec:    cfg.InvestigatorTimeout.Seconds(),
						MaxSamplesPerSeries:  cfg.InvestigatorMaxSamples,
					},
					Logger: logger,
				})
				if err != nil {
					pgDB.Close()
					return fmt.Errorf("create investigation orchestrator: %w", err)
				}
				reconciled, recErr := orch.ReconcileExpiredLeases(ctx, 50)
				if recErr != nil {
					logger.Warn("startup investigation lease reconciliation failed", "error", recErr.Error())
				} else if len(reconciled) > 0 {
					logger.Warn("reconciled expired investigation leases to UNCERTAIN on startup", "count", len(reconciled))
				}
				investigationSvc = orch
				triggerTimeout = cfg.InvestigatorPrepareTimeout + cfg.InvestigatorTimeout + 15*time.Second
				logger.Info("durable investigation orchestration enabled",
					"investigator_base_url", cfg.InvestigatorBaseURL,
					"investigator_prepare_timeout", cfg.InvestigatorPrepareTimeout.String(),
					"investigator_timeout", cfg.InvestigatorTimeout.String(),
					"investigator_lease_duration", cfg.InvestigatorLeaseDuration.String(),
					"trigger_write_timeout", triggerTimeout.String(),
					"provider_name", cfg.InvestigatorProviderName,
					"configured_model", cfg.InvestigatorModel,
					"prompt_version", cfg.InvestigatorPromptVersion,
				)

				if cfg.AutoDispatchEnabled {
					// Fail closed on startup if migration 0004 or app-role grants are missing,
					// before enabling transactional outbox enqueue inside anomaly persistence.
					if err := repo.VerifyDispatchSchema(ctx); err != nil {
						pgDB.Close()
						return fmt.Errorf("verify auto-dispatch schema (apply migration 0004 and grants first): %w", err)
					}
					if err := repo.SetAutoDispatchPolicy(postgres.AutoDispatchEnqueueConfig{
						Enabled:           true,
						MaxQueueDepth:     cfg.AutoDispatchMaxQueueDepth,
						CorrelationWindow: cfg.AutoDispatchCorrelationWin,
					}); err != nil {
						pgDB.Close()
						return fmt.Errorf("configure auto-dispatch policy: %w", err)
					}
					disp, err := dispatcher.New(repo, orch, dispatcher.Config{
						Workers:          cfg.AutoDispatchWorkers,
						PollInterval:     cfg.AutoDispatchPollInterval,
						BudgetKey:        postgres.GlobalBudgetKey,
						MaxModelCalls:    cfg.AutoDispatchGlobalBudget,
						MaxModelAttempts: cfg.InvestigatorMaxModelAttempt,
						ServiceCooldown:  cfg.AutoDispatchServiceCooldown,
						ExecutionTimeout: cfg.InvestigatorTimeout,
						LeaseDuration:    cfg.AutoDispatchLeaseDuration,
						OnReconcile: func(rCtx context.Context) {
							if rec, recErr := orch.ReconcileExpiredLeases(rCtx, 50); recErr != nil && rCtx.Err() == nil {
								logger.Warn("periodic investigation lease reconciliation failed", "error", recErr.Error())
							} else if len(rec) > 0 {
								logger.Warn("reconciled expired investigation leases to UNCERTAIN", "count", len(rec))
							}
						},
						Logger: logger,
					})
					if err != nil {
						pgDB.Close()
						return fmt.Errorf("create automatic investigation dispatcher: %w", err)
					}
					dispatchDone = make(chan struct{})
					go func() {
						defer close(dispatchDone)
						_ = disp.Run(ctx)
					}()
				}
			}

			// Controlled recovery & post-action verification (Phase 9.4 — disabled by default).
			if cfg.RecoveryEnabled {
				if err := repo.VerifyRecoverySchema(ctx); err != nil {
					pgDB.Close()
					return fmt.Errorf("verify recovery schema (apply migrations 0005-0007 and grants first): %w", err)
				}
				allowed := make(map[string]bool)
				for _, p := range cfg.AllowedProxiesList() {
					allowed[p] = true
				}
				labAct, err := actuator.NewToxiproxyLabActuator(actuator.Config{
					Enabled:        cfg.ToxiproxyActuatorEnabled,
					BaseURL:        cfg.ToxiproxyBaseURL,
					AllowedProxies: allowed,
				})
				if err != nil {
					pgDB.Close()
					return fmt.Errorf("create toxiproxy lab actuator: %w", err)
				}
				vCfg := verifier.Config{
					LookbackWindow:             cfg.RecoveryVerifyLookback,
					VerificationTimeout:        cfg.RecoveryVerifyTimeout,
					RequiredConsecutiveHealthy: cfg.RecoveryVerifyConsecutive,
					MaxUnhealthyBeforeFail:     verifier.DefaultMaxUnhealthy,
					MaxLatencyP95Seconds:       cfg.RecoveryVerifyMaxLatencyP95,
					MaxErrorRatio5xx:           cfg.RecoveryVerifyMaxErrorRatio,
					MinRequestCount:            cfg.RecoveryVerifyMinRequests,
					MaxSampleAge:               cfg.TelemetryMaxSampleAge,
					CheckPaymentDependency:     true,
				}
				execSvc, err := executor.New(repo, labAct, executor.Config{
					LeaseDuration:        executor.DefaultConfig().LeaseDuration,
					ExecutionTimeout:     executor.DefaultConfig().ExecutionTimeout,
					AdvanceIncidentState: true,
					VerificationConfig:   &vCfg,
				})
				if err != nil {
					pgDB.Close()
					return fmt.Errorf("create recovery executor: %w", err)
				}
				recoveryReader = repo
				labRecoverySvc = &labRecoveryAdapter{
					cfg:       cfg,
					repo:      repo,
					collector: collector,
					labAct:    labAct,
					exec:      execSvc,
				}
				operatorToken = cfg.RecoveryOperatorToken

				vRunner := verifier.NewRunner(repo, collector, cfg.RecoveryVerifyPollInterval, logger,
					func(rCtx context.Context, rec verifier.Record, snap telemetry.Snapshot) error {
						_, err := repo.RecordVerificationObservation(rCtx, postgres.RecordVerificationObservationRequest{
							VerificationID:         rec.VerificationID,
							ExpectedVersion:        rec.Version,
							Snapshot:               snap,
							MaxUnhealthyBeforeFail: vCfg.MaxUnhealthyBeforeFail,
							CheckPaymentDependency: vCfg.CheckPaymentDependency,
						})
						return err
					},
				)
				verifyDone = make(chan struct{})
				go func() {
					defer close(verifyDone)
					_ = vRunner.Run(ctx)
				}()
				logger.Info("controlled recovery runtime enabled (manual operator trigger only; no auto-execution)",
					"toxiproxy_actuator_enabled", cfg.ToxiproxyActuatorEnabled,
					"toxiproxy_base_url", cfg.ToxiproxyBaseURL,
					"verify_lookback", cfg.RecoveryVerifyLookback.String(),
					"verify_timeout", cfg.RecoveryVerifyTimeout.String(),
					"verify_consecutive", cfg.RecoveryVerifyConsecutive,
				)
			}
		}

		runner, err := monitoring.New(collector, evaluator, detector, monCfg)
		if err != nil {
			if pgDB != nil {
				pgDB.Close()
			}
			return fmt.Errorf("create monitoring runner: %w", err)
		}

		monDone = make(chan struct{})
		go func() {
			defer close(monDone)
			_ = runner.Run(ctx)
		}()
	}

	srv, err := server.New(server.Options{
		ListenAddr:        cfg.ListenAddr,
		ServiceName:       serviceName,
		Version:           version,
		ShutdownTimeout:   cfg.ShutdownTimeout,
		TriggerTimeout:    triggerTimeout,
		Logger:            logger,
		IncidentReader:    incidentReader,
		EvidenceProvider:  evidenceProvider,
		InvestigationSvc:  investigationSvc,
		RecoveryReader:    recoveryReader,
		ReliabilityReader: reliabilityReader,
		LabRecoverySvc:    labRecoverySvc,
		OperatorToken:     operatorToken,
	})
	if err != nil {
		if pgDB != nil {
			pgDB.Close()
		}
		return fmt.Errorf("create server: %w", err)
	}

	serveErr := srv.ListenAndServe(ctx)

	if monDone != nil {
		waitCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		select {
		case <-monDone:
		case <-waitCtx.Done():
			logger.Warn("monitoring loop did not stop before shutdown timeout")
		}
	}

	if dispatchDone != nil {
		waitCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		select {
		case <-dispatchDone:
		case <-waitCtx.Done():
			logger.Warn("automatic investigation dispatcher did not stop before shutdown timeout")
		}
	}

	if verifyDone != nil {
		waitCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		select {
		case <-verifyDone:
		case <-waitCtx.Done():
			logger.Warn("recovery verification poller did not stop before shutdown timeout")
		}
	}

	// Close PostgreSQL pool only after the monitoring loop, dispatcher, and verifier have stopped.
	if pgDB != nil {
		pgDB.Close()
		logger.Info("incident persistence pool closed")
	}

	if serveErr != nil {
		return fmt.Errorf("run server: %w", serveErr)
	}

	logger.Info("service stopped cleanly", "service", serviceName)
	return nil
}
