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

	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/client"
	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/metrics"
)

const (
	defaultServiceName       = "order-service"
	defaultVersion           = "0.1.0-dev"
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 10 * time.Second
	defaultWriteTimeout      = 15 * time.Second
	defaultWriteBuffer       = 5 * time.Second
	defaultIdleTimeout       = 60 * time.Second
	defaultShutdownTimeout   = 10 * time.Second
	requestIDHeader          = "X-Request-ID"
)

type requestIDContextKey struct{}

// PaymentProcessor abstracts downstream Payment Service calls for testing and decoupling.
type PaymentProcessor interface {
	ProcessPayment(ctx context.Context, req client.PaymentRequest, requestID string) (client.PaymentResult, error)
}

type idleConnectionCloser interface {
	CloseIdleConnections()
}

// Options configures an Order Service HTTP Server instance.
type Options struct {
	ListenAddr      string
	ServiceName     string
	Version         string
	PaymentTimeout  time.Duration
	ShutdownTimeout time.Duration
	PaymentClient   PaymentProcessor
	Metrics         *metrics.Metrics
	Logger          *slog.Logger
}

// Server wraps the HTTP server, routing, middleware, and readiness lifecycle.
type Server struct {
	serviceName     string
	version         string
	paymentClient   PaymentProcessor
	metrics         *metrics.Metrics
	logger          *slog.Logger
	shutdownTimeout time.Duration
	ready           atomic.Bool
	handler         http.Handler
	httpServer      *http.Server
}

// New constructs a configured Order Service Server ready to accept requests.
func New(opts Options) (*Server, error) {
	if opts.Logger == nil {
		return nil, fmt.Errorf("server logger must not be nil")
	}
	if opts.PaymentClient == nil {
		return nil, fmt.Errorf("payment client must not be nil")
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
	srvMetrics := opts.Metrics
	if srvMetrics == nil {
		srvMetrics = metrics.New()
	}

	writeTimeout := defaultWriteTimeout
	if opts.PaymentTimeout > 0 {
		minWriteTimeout := opts.PaymentTimeout + defaultWriteBuffer
		if minWriteTimeout > writeTimeout {
			writeTimeout = minWriteTimeout
		}
	}

	s := &Server{
		serviceName:     serviceName,
		version:         version,
		paymentClient:   opts.PaymentClient,
		metrics:         srvMetrics,
		logger:          opts.Logger,
		shutdownTimeout: shutdownTimeout,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.allowMethods(s.handleHealthz, http.MethodGet, http.MethodHead))
	mux.HandleFunc("/readyz", s.allowMethods(s.handleReadyz, http.MethodGet, http.MethodHead))
	mux.HandleFunc("/{$}", s.allowMethods(s.handleInfo, http.MethodGet, http.MethodHead))
	mux.HandleFunc("/metrics", s.allowMethods(s.metrics.Handler().ServeHTTP, http.MethodGet))
	mux.Handle("/orders", s.metrics.Instrument("/orders", s.allowMethods(s.handleCreateOrder, http.MethodPost)))
	mux.HandleFunc("/", s.handleNotFound)

	s.handler = s.requestMiddleware(mux)
	s.httpServer = &http.Server{
		Addr:              listenAddr,
		Handler:           s.handler,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		ReadTimeout:       defaultReadTimeout,
		WriteTimeout:      writeTimeout,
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
		s.closeIdleUpstreamConnections()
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
			if closeErr := s.httpServer.Close(); closeErr != nil {
				s.logger.Error("failed to force close http server after shutdown timeout", "error", closeErr)
			}
		}
		serveErr := <-errCh
		s.closeIdleUpstreamConnections()

		if shutdownErr != nil {
			return fmt.Errorf("graceful shutdown: %w", shutdownErr)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("http server serve after shutdown: %w", serveErr)
		}
		return nil
	}
}

func (s *Server) closeIdleUpstreamConnections() {
	if closer, ok := s.paymentClient.(idleConnectionCloser); ok {
		closer.CloseIdleConnections()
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

func (s *Server) requestMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := s.resolveRequestID(r.Header.Values(requestIDHeader))

		w.Header().Set(requestIDHeader, reqID)
		r = r.WithContext(context.WithValue(r.Context(), requestIDContextKey{}, reqID))

		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)

		status := rec.status
		canceled := false
		if !rec.wroteHeader && errors.Is(r.Context().Err(), context.Canceled) {
			status = 499
			canceled = true
		} else if status == 0 {
			status = http.StatusOK
		}

		s.logger.Info("http request",
			"request_id", reqID,
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"canceled", canceled,
			"duration_ms", time.Since(start).Milliseconds(),
			"remote_addr", r.RemoteAddr,
		)
	})
}

func (s *Server) resolveRequestID(values []string) string {
	if len(values) == 1 {
		candidate := strings.TrimSpace(values[0])
		if isValidRequestID(candidate) {
			return candidate
		}
	}
	reqID, err := newRandomID("req")
	if err != nil {
		s.logger.Error("failed to generate request id", "error", err)
		return "req-fallback"
	}
	return reqID
}

func requestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	reqID, _ := ctx.Value(requestIDContextKey{}).(string)
	return reqID
}
