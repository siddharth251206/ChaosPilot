package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

const (
	defaultServiceName       = "chaospilot-api"
	defaultVersion           = "0.1.0-dev"
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 10 * time.Second
	defaultWriteTimeout      = 15 * time.Second
	defaultIdleTimeout       = 60 * time.Second
	defaultShutdownTimeout   = 10 * time.Second
)

// Options configures a ChaosPilot API Server instance.
type Options struct {
	ListenAddr        string
	ServiceName       string
	Version           string
	ShutdownTimeout   time.Duration
	TriggerTimeout    time.Duration
	Logger            *slog.Logger
	IncidentReader    IncidentReader
	EvidenceProvider  EvidenceProvider
	InvestigationSvc  InvestigationService
	RecoveryReader    RecoveryReader
	ReliabilityReader ReliabilityReader
	LabRecoverySvc    LabRecoveryService
	OperatorToken     string
}

// Server wraps the HTTP server, routing, middleware, and readiness lifecycle.
type Server struct {
	serviceName       string
	version           string
	logger            *slog.Logger
	shutdownTimeout   time.Duration
	triggerTimeout    time.Duration
	incidentReader    IncidentReader
	evidenceProvider  EvidenceProvider
	investigationSvc  InvestigationService
	recoveryReader    RecoveryReader
	reliabilityReader ReliabilityReader
	labRecoverySvc    LabRecoveryService
	operatorToken     string
	ready             atomic.Bool
	handler           http.Handler
	httpServer        *http.Server
}

// New constructs a configured Server ready to accept HTTP requests.
func New(opts Options) (*Server, error) {
	if opts.Logger == nil {
		return nil, fmt.Errorf("server logger must not be nil")
	}
	listenAddr := strings.TrimSpace(opts.ListenAddr)
	if listenAddr == "" {
		return nil, fmt.Errorf("server listen address must not be empty")
	}

	serviceName := opts.ServiceName
	if serviceName == "" {
		serviceName = defaultServiceName
	}
	version := opts.Version
	if version == "" {
		version = defaultVersion
	}
	shutdownTimeout := opts.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = defaultShutdownTimeout
	}

	s := &Server{
		serviceName:       serviceName,
		version:           version,
		logger:            opts.Logger,
		shutdownTimeout:   shutdownTimeout,
		triggerTimeout:    opts.TriggerTimeout,
		incidentReader:    opts.IncidentReader,
		evidenceProvider:  opts.EvidenceProvider,
		investigationSvc:  opts.InvestigationSvc,
		recoveryReader:    opts.RecoveryReader,
		reliabilityReader: opts.ReliabilityReader,
		labRecoverySvc:    opts.LabRecoverySvc,
		operatorToken:     opts.OperatorToken,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.allowGETOrHEAD(s.handleHealthz))
	mux.HandleFunc("/readyz", s.allowGETOrHEAD(s.handleReadyz))
	mux.HandleFunc("/api/v1/incidents", s.allowGETOrHEAD(s.handleListIncidents))
	mux.HandleFunc("/api/v1/incidents/{incident_id}", s.allowGETOrHEAD(s.handleGetIncident))
	mux.HandleFunc("/api/v1/incidents/{incident_id}/anomalies", s.allowGETOrHEAD(s.handleListIncidentAnomalies))
	mux.HandleFunc("/api/v1/incidents/{incident_id}/events", s.allowGETOrHEAD(s.handleListIncidentEvents))
	mux.HandleFunc("/api/v1/incidents/{incident_id}/evidence", s.allowGETOrHEAD(s.handleGetIncidentEvidence))
	mux.HandleFunc("/api/v1/incidents/{incident_id}/reliability", s.allowGETOrHEAD(s.handleGetIncidentReliability))
	mux.HandleFunc("/api/v1/incidents/{incident_id}/investigations", s.handleInvestigationsCollection)
	mux.HandleFunc("/api/v1/incidents/{incident_id}/investigations/{investigation_id}", s.allowGETOrHEAD(s.handleGetInvestigation))
	mux.HandleFunc("/api/v1/incidents/{incident_id}/recovery-actions", s.allowGETOrHEAD(s.handleListRecoveryActions))
	mux.HandleFunc("/api/v1/incidents/{incident_id}/lab-recoveries", s.handleTriggerLabRecovery)
	mux.HandleFunc("/api/v1/recovery-actions/{action_id}", s.allowGETOrHEAD(s.handleGetRecoveryAction))
	mux.HandleFunc("/api/v1/recovery-actions/{action_id}/verification", s.allowGETOrHEAD(s.handleGetRecoveryVerification))
	mux.HandleFunc("/{$}", s.allowGETOrHEAD(s.handleInfo))
	mux.HandleFunc("/", s.handleNotFound)

	s.handler = s.loggingMiddleware(mux)
	s.httpServer = &http.Server{
		Addr:              listenAddr,
		Handler:           s.handler,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		ReadTimeout:       defaultReadTimeout,
		WriteTimeout:      defaultWriteTimeout,
		IdleTimeout:       defaultIdleTimeout,
		ErrorLog:          slog.NewLogLogger(opts.Logger.Handler(), slog.LevelError),
	}
	s.ready.Store(true)

	return s, nil
}

// Handler returns the root HTTP handler chain for testing or embedding.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// IsReady reports whether the server is currently accepting traffic.
func (s *Server) IsReady() bool {
	return s.ready.Load()
}

// SetReady updates the server's readiness status.
func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

// ListenAndServe binds the configured TCP address and serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", s.httpServer.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.httpServer.Addr, err)
	}

	s.logger.Info("http server listening", "addr", ln.Addr().String())
	return s.Serve(ctx, ln)
}

// Serve accepts connections on ln and performs graceful shutdown when ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return fmt.Errorf("net.Listener must not be nil")
	}
	defer s.SetReady(false)

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.httpServer.Serve(ln)
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server exited unexpectedly: %w", err)
	case <-ctx.Done():
		s.SetReady(false)
		s.logger.Info("starting graceful shutdown", "timeout", s.shutdownTimeout.String())

		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()

		shutdownErr := s.httpServer.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			// Force-close lingering connections once the grace window expires.
			if closeErr := s.httpServer.Close(); closeErr != nil {
				s.logger.Error("failed to force close http server after shutdown timeout", "error", closeErr)
			}
		}
		serveErr := <-errCh

		if shutdownErr != nil {
			return fmt.Errorf("graceful shutdown: %w", shutdownErr)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("http server serve after shutdown: %w", serveErr)
		}
		return nil
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *statusRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	return r.ResponseWriter.Write(b)
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}

		next.ServeHTTP(rec, r)

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}

		s.logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
			"remote_addr", r.RemoteAddr,
		)
	})
}
