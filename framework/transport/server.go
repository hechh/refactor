package transport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"sync"

	"platform-admin/framework/lifecycle"
)

// Server publishes its bound address before returning from Start.
type Server struct {
	httpServer *http.Server
	logger     *slog.Logger
	done       chan error
	mu         sync.Mutex
	boundAddr  string
}

var _ lifecycle.Component = (*Server)(nil)

// NewServer does not bind or start a goroutine; lifecycle owns both operations.
func NewServer(cfg Config, handler http.Handler, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		httpServer: &http.Server{
			Addr: cfg.Addr, Handler: handler, ReadHeaderTimeout: cfg.ReadHeaderTimeout,
			ReadTimeout: cfg.ReadTimeout, WriteTimeout: cfg.WriteTimeout, IdleTimeout: cfg.IdleTimeout,
		},
		logger: logger,
		done:   make(chan error, 1),
	}
}

// Name is constant so the lifecycle manager rejects multiple default HTTP components.
func (s *Server) Name() string { return "http" }

// Start binds synchronously so registration or listener failure cannot be reported as readiness.
func (s *Server) Start(ctx context.Context) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.httpServer.Addr)
	if err != nil {
		return fmt.Errorf("LISTENER_BIND_FAILED: %w", err)
	}
	s.mu.Lock()
	if s.boundAddr != "" {
		s.mu.Unlock()
		return errors.Join(errors.New("HTTP server already started"), listener.Close())
	}
	s.boundAddr = listener.Addr().String()
	s.mu.Unlock()
	// Shutdown closes the listener and Serve reports exactly one terminal result.
	go s.serve(listener)
	return nil
}

// serve reports unexpected exits without logging recovered values that may include credentials.
func (s *Server) serve(listener net.Listener) {
	defer close(s.done)
	defer func() {
		if recover() != nil {
			s.logger.Error("HTTP listener panic", "stack", string(debug.Stack()))
			s.done <- errors.New("HTTP listener panic")
		}
	}()
	if err := s.httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.done <- fmt.Errorf("HTTP listener stopped: %w", err)
	}
}

// Stop waits for active requests until ctx expires, then closes remaining connections.
func (s *Server) Stop(ctx context.Context) error {
	if err := s.httpServer.Shutdown(ctx); err != nil {
		return errors.Join(err, s.httpServer.Close())
	}
	return nil
}

// Addr returns an empty string until the listener has bound successfully.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boundAddr
}

// Done sends an unexpected serving error and closes on termination.
func (s *Server) Done() <-chan error { return s.done }
