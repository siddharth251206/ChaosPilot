package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/siddharth251206/ChaosPilot/services/api/internal/config"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/detection"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/logging"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/monitoring"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/prometheus"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/server"
	"github.com/siddharth251206/ChaosPilot/services/api/internal/telemetry"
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
	)

	var (
		promClient *prometheus.Client
		monDone    chan struct{}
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

		runner, err := monitoring.New(collector, evaluator, detector, monitoring.Config{
			Interval:     cfg.MonitorInterval,
			MaxSampleAge: cfg.TelemetryMaxSampleAge,
			Logger:       logger,
		})
		if err != nil {
			return fmt.Errorf("create monitoring runner: %w", err)
		}

		monDone = make(chan struct{})
		go func() {
			defer close(monDone)
			_ = runner.Run(ctx)
		}()
	}

	srv, err := server.New(server.Options{
		ListenAddr:      cfg.ListenAddr,
		ServiceName:     serviceName,
		Version:         version,
		ShutdownTimeout: cfg.ShutdownTimeout,
		Logger:          logger,
	})
	if err != nil {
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

	if serveErr != nil {
		return fmt.Errorf("run server: %w", serveErr)
	}

	logger.Info("service stopped cleanly", "service", serviceName)
	return nil
}
