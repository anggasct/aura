package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/sync/errgroup"
)

const defaultShutdownTimeout = 30 * time.Second

type Listener interface {
	Name() string
	Start(ctx context.Context) error
}

type Options struct {
	ShutdownTimeout time.Duration
	Logger          *slog.Logger
}

type Server struct {
	listeners        []Listener
	shutdownTimeout  time.Duration
	logger           *slog.Logger
	exitFunc         func(code int)
	mu               sync.Mutex
	restartRequested bool
	cancelRun        context.CancelCauseFunc
}

func New(opts Options) *Server {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	timeout := opts.ShutdownTimeout
	if timeout <= 0 {
		timeout = defaultShutdownTimeout
	}
	return &Server{
		shutdownTimeout: timeout,
		logger:          logger,
		exitFunc:        os.Exit,
	}
}

type SignalCause struct {
	Signal os.Signal
}

func (c *SignalCause) Error() string {
	return c.Signal.String() + " signal received"
}

func (s *Server) Add(l Listener) error {
	if l == nil {
		return fault.New(ErrorCodeInvalidArgument, "listener must not be nil")
	}
	s.listeners = append(s.listeners, l)
	return nil
}

func (s *Server) RequestRestart() {
	s.mu.Lock()
	s.restartRequested = true
	cancel := s.cancelRun
	s.mu.Unlock()
	if cancel != nil {
		cancel(ErrRestartRequested)
	}
}

func (s *Server) Run(ctx context.Context) error {
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	s.mu.Lock()
	s.cancelRun = cancel
	alreadyRestart := s.restartRequested
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.cancelRun = nil
		s.mu.Unlock()
	}()
	if alreadyRestart {
		cancel(ErrRestartRequested)
	}

	g, gctx := errgroup.WithContext(runCtx)
	for _, l := range s.listeners {
		g.Go(func() error { return s.runListener(gctx, l) })
	}

	waitResult := make(chan error, 1)
	go func() { waitResult <- g.Wait() }()

	var firstErr error
	var delivered os.Signal
	var externalSignal atomic.Bool
	restartTriggered := false
	drained := false

	if len(s.listeners) == 0 {
		select {
		case sig := <-sigCh:
			externalSignal.Store(true)
			s.logger.InfoContext(ctx, "received shutdown signal", "component", "server", "signal", sig.String())
		case <-runCtx.Done():
			delivered, restartTriggered = s.classifyRunStop(ctx, runCtx, sigCh, &externalSignal)
		}
	} else {
		select {
		case sig := <-sigCh:
			externalSignal.Store(true)
			s.logger.InfoContext(ctx, "received shutdown signal", "component", "server", "signal", sig.String())
		case <-runCtx.Done():
			delivered, restartTriggered = s.classifyRunStop(ctx, runCtx, sigCh, &externalSignal)
		case firstErr = <-waitResult:
			drained = true
			if firstErr == nil && runCtx.Err() != nil {
				_, restartTriggered = s.classifyRunStop(ctx, runCtx, sigCh, &externalSignal)
			}
		}
	}

	cancel(ErrShutdown)

	if !drained {
		done := make(chan struct{})
		watcherDone := make(chan struct{})
		go func() {
			defer close(watcherDone)
			s.forceExitOnSecondSignal(ctx, sigCh, done, delivered, restartTriggered, &externalSignal)
		}()

		select {
		case firstErr = <-waitResult:
		case <-time.After(s.shutdownTimeout):
			s.logger.WarnContext(ctx, "shutdown timed out; forcing exit", "component", "server", "timeout", s.shutdownTimeout)
		}
		close(done)
		<-watcherDone
	}

	if ctx.Err() != nil {
		externalSignal.Store(true)
	}
	select {
	case <-sigCh:
		externalSignal.Store(true)
	default:
	}

	if firstErr != nil {
		s.logger.ErrorContext(ctx, "server stopped with error", "component", "server", "error", firstErr)
		return firstErr
	}
	if restartTriggered && !externalSignal.Load() {
		s.logger.InfoContext(ctx, "server stopped for restart", "component", "server")
		return ErrRestartRequested
	}
	s.logger.InfoContext(ctx, "server stopped", "component", "server")
	return nil
}

func (s *Server) classifyRunStop(
	parentCtx context.Context,
	runCtx context.Context,
	sigCh <-chan os.Signal,
	externalSignal *atomic.Bool,
) (os.Signal, bool) {
	if parentCtx.Err() != nil {
		externalSignal.Store(true)
		delivered := signalOf(parentCtx)
		s.logger.InfoContext(parentCtx, "shutdown requested", "component", "server")
		return delivered, false
	}
	if errors.Is(context.Cause(runCtx), ErrRestartRequested) {
		select {
		case sig := <-sigCh:
			externalSignal.Store(true)
			s.logger.InfoContext(parentCtx, "received shutdown signal", "component", "server", "signal", sig.String())
			return nil, false
		default:
			s.logger.InfoContext(parentCtx, "server restart requested", "component", "server")
			return nil, true
		}
	}
	delivered := signalOf(parentCtx)
	s.logger.InfoContext(parentCtx, "shutdown requested", "component", "server")
	return delivered, false
}

func (s *Server) runListener(ctx context.Context, l Listener) (err error) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.ErrorContext(ctx, "listener panic",
				"component", "server",
				"listener", l.Name(),
				"panic", fmt.Sprint(r),
				"stack", string(debug.Stack()),
			)
			err = fault.New(ErrorCodeListenerPanicked, "listener "+l.Name()+" panicked")
		}
	}()
	s.logger.InfoContext(ctx, "starting listener", "component", "server", "listener", l.Name())
	if err := l.Start(ctx); err != nil {
		s.logger.ErrorContext(ctx, "listener failed", "component", "server", "listener", l.Name(), "error", err)
		return err
	}
	return nil
}

func (s *Server) forceExitOnSecondSignal(
	ctx context.Context,
	sigCh <-chan os.Signal,
	done <-chan struct{},
	delivered os.Signal,
	restartDrain bool,
	externalSignal *atomic.Bool,
) {
	var parentDone <-chan struct{}
	if restartDrain {
		parentDone = ctx.Done()
	}
	for {
		select {
		case <-done:
			return
		case <-parentDone:
			parentDone = nil
			if externalSignal != nil {
				externalSignal.Store(true)
			}
			delivered = signalOf(ctx)
			restartDrain = false
			s.logger.InfoContext(ctx, "received shutdown signal during restart", "component", "server")
		case sig := <-sigCh:
			if restartDrain {
				restartDrain = false
				parentDone = nil
				if externalSignal != nil {
					externalSignal.Store(true)
				}
				s.logger.InfoContext(ctx, "received shutdown signal during restart", "component", "server", "signal", sig.String())
				continue
			}
			if delivered != nil && sig == delivered {
				delivered = nil
				s.logger.InfoContext(ctx, "shutdown signal already handled", "component", "server", "signal", sig.String())
				continue
			}
			s.logger.WarnContext(ctx, "forced shutdown", "component", "server", "signal", sig.String())
			s.exitFunc(exitCodeForSignal(sig))
			return
		}
	}
}

func signalOf(ctx context.Context) os.Signal {
	var cause *SignalCause
	if errors.As(context.Cause(ctx), &cause) {
		return cause.Signal
	}
	return nil
}

func exitCodeForSignal(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return 128
}
