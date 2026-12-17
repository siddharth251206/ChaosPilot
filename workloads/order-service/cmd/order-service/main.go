package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/client"
	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/config"
	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/logging"
	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/metrics"
	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/server"
)

const serviceName = "order-service"

// version can be overridden at build time via -ldflags "-X main.version=...".
var version = "0.1.0-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "order-service error: %v\n", err)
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

	srvMetrics := metrics.New()

	paymentClient, err := client.NewPaymentClientWithMetrics(cfg.PaymentBaseURL, cfg.PaymentTimeout, srvMetrics)
	if err != nil {
		return fmt.Errorf("initialize payment client: %w", err)
	}
	defer paymentClient.CloseIdleConnections()

	logger.Info("starting service",
		"service", serviceName,
		"version", version,
		"listen_addr", cfg.ListenAddr,
		"payment_base_url", cfg.PaymentBaseURL,
		"payment_timeout", cfg.PaymentTimeout.String(),
		"log_level", cfg.LogLevel,
		"shutdown_timeout", cfg.ShutdownTimeout.String(),
	)

	srv, err := server.New(server.Options{
		ListenAddr:      cfg.ListenAddr,
		ServiceName:     serviceName,
		Version:         version,
		PaymentTimeout:  cfg.PaymentTimeout,
		ShutdownTimeout: cfg.ShutdownTimeout,
		PaymentClient:   paymentClient,
		Metrics:         srvMetrics,
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("create server: %w", err)
	}

	if err := srv.ListenAndServe(ctx); err != nil {
		return fmt.Errorf("run server: %w", err)
	}

	logger.Info("service stopped cleanly", "service", serviceName)
	return nil
}
