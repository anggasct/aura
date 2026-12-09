package appchannel

import (
	"log/slog"
	"time"
)

type Deps struct {
	Handler       HandlerOptions
	ShutdownGrace time.Duration
	Logger        *slog.Logger
}

func New(deps *Deps) (*Server, error) {
	if deps == nil || deps.Handler.Config == nil {
		return nil, invalidArg("app channel deps and config are required")
	}
	logger := deps.Logger
	if logger == nil {
		logger = deps.Handler.Logger
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	opts := deps.Handler
	opts.Logger = logger
	handler, err := NewHandler(&opts)
	if err != nil {
		return nil, err
	}
	grace := deps.ShutdownGrace
	if grace <= 0 {
		grace = 10 * time.Second
	}
	return NewServer(handler, deps.Handler.Config, grace, logger)
}
