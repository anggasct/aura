package appchannel

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
)

const (
	RemediationReviewListener = "review-app-listener"
	FindingListenerDown       = "app_listener_down"
	healthComponent           = "app"
	serverName                = "app-api"

	headerTimeout = 5 * time.Second
	readTimeout   = 60 * time.Second
	idleTimeout   = 2 * time.Minute
	cancelGrace   = 5 * time.Second
)

type Server struct {
	handler     *Handler
	listen      string
	tlsCertFile string
	tlsKeyFile  string
	grace       time.Duration
	logger      *slog.Logger
	down        atomic.Bool
	addr        atomic.Pointer[string]
	ready       chan struct{}
	readyOnce   sync.Once
}

var _ health.HealthProvider = (*Server)(nil)

func NewServer(handler *Handler, cfg *Config, grace time.Duration, logger *slog.Logger) (*Server, error) {
	switch {
	case handler == nil:
		return nil, invalidArg("app handler must not be nil")
	case cfg == nil || strings.TrimSpace(cfg.ListenAddress) == "":
		return nil, invalidArg("app listen address must not be empty")
	case grace <= 0:
		return nil, invalidArg("app shutdown grace must be positive")
	case logger == nil:
		return nil, invalidArg("logger must not be nil")
	}
	return &Server{
		handler:     handler,
		listen:      cfg.ListenAddress,
		tlsCertFile: strings.TrimSpace(cfg.TLSCertFile),
		tlsKeyFile:  strings.TrimSpace(cfg.TLSKeyFile),
		grace:       grace,
		logger:      logger,
		ready:       make(chan struct{}),
	}, nil
}

func (s *Server) Name() string { return serverName }

func (s *Server) Handler() *Handler {
	if s == nil {
		return nil
	}
	return s.handler
}

func (s *Server) BoundAddr(ctx context.Context) (string, error) {
	select {
	case <-s.ready:
		if addr := s.addr.Load(); addr != nil {
			return *addr, nil
		}
		return "", fault.New(ErrorCodeConnectionFailed, "app listener did not bind")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Server) signalReady(addr string) {
	if addr != "" {
		s.addr.Store(&addr)
	}
	s.readyOnce.Do(func() { close(s.ready) })
}

func (s *Server) Start(ctx context.Context) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.listen)
	if err != nil {
		s.down.Store(true)
		s.signalReady("")
		s.logger.ErrorContext(ctx, "app listener is not bindable", "component", healthComponent, "error", err)
		<-ctx.Done()
		return nil
	}
	return s.Serve(ctx, listener)
}

func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	s.down.Store(false)
	s.signalReady(listener.Addr().String())
	deliveries, cancelDeliveries := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelDeliveries()

	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: headerTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		BaseContext:       func(net.Listener) context.Context { return deliveries },
	}
	if s.tlsCertFile != "" && s.tlsKeyFile != "" {
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	served := make(chan error, 1)
	go func() {
		if s.tlsCertFile != "" && s.tlsKeyFile != "" {
			served <- srv.ServeTLS(listener, s.tlsCertFile, s.tlsKeyFile)
			return
		}
		served <- srv.Serve(listener)
	}()

	var serveErr error
	select {
	case serveErr = <-served:
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.grace)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		cancelDeliveries()
		cancelCtx, cancelFinal := context.WithTimeout(context.WithoutCancel(ctx), cancelGrace)
		defer cancelFinal()
		if srv.Shutdown(cancelCtx) != nil {
			_ = srv.Close()
		}
	}
	if serveErr == nil {
		serveErr = <-served
	}
	drainCtx, cancelDrain := context.WithTimeout(context.WithoutCancel(ctx), cancelGrace)
	defer cancelDrain()
	s.handler.DrainCommands(drainCtx)
	s.handler.Close()
	switch {
	case shutdownErr != nil:
		return fault.Wrap(ErrorCodeConnectionFailed, "app listener did not drain in time", shutdownErr)
	case serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed):
		s.down.Store(true)
		return fault.Wrap(ErrorCodeConnectionFailed, "app listener stopped", serveErr)
	default:
		return nil
	}
}

func (s *Server) HealthChecks() []health.RegisteredCheck {
	if s == nil {
		return nil
	}
	return []health.RegisteredCheck{{
		ID:          healthComponent,
		Checker:     s,
		Remediation: RemediationReviewListener,
	}}
}

func (s *Server) Check(context.Context) []health.Finding {
	if !s.down.Load() {
		return nil
	}
	return []health.Finding{{
		Component:   healthComponent,
		Code:        FindingListenerDown,
		Status:      health.StatusDown,
		Detail:      "app api listener is not serving",
		Remediation: RemediationReviewListener,
	}}
}
