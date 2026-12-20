package proactive

import (
	"context"
	"database/sql"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Config           Config
	DB               *sql.DB
	Notifier         Notifier
	OwnerDestination OwnerDestination
	Budget           BudgetLedger
	Judgment         JudgmentRunner
	Web              WebWatcher
	MCP              MCPWatcher
	Sources          []Source
	HaltGate         HaltGate
	Now              func() time.Time
	Logger           *slog.Logger
	LeaderGate       durable.LeaderGate
}

type Module struct {
	store        *SQLiteStore
	service      *Service
	operations   *Operations
	passInterval atomic.Int64
	reloadWake   chan struct{}
	logger       *slog.Logger
}

var (
	_ operation.Provider         = (*Module)(nil)
	_ operation.BehaviorProvider = (*Module)(nil)
)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "proactive module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	service, err := NewService(&ServiceDeps{
		Config:           deps.Config,
		Store:            store,
		Notifier:         deps.Notifier,
		OwnerDestination: deps.OwnerDestination,
		Budget:           deps.Budget,
		Judgment:         deps.Judgment,
		Web:              deps.Web,
		MCP:              deps.MCP,
		Sources:          deps.Sources,
		HaltGate:         deps.HaltGate,
		Now:              deps.Now,
		Logger:           logger,
		LeaderGate:       deps.LeaderGate,
	})
	if err != nil {
		return nil, err
	}
	operations, err := NewOperations(service)
	if err != nil {
		return nil, err
	}
	passInterval := time.Duration(deps.Config.PassInterval)
	if passInterval < minPassInterval {
		passInterval = time.Minute
	}
	mod := &Module{
		store:      store,
		service:    service,
		operations: operations,
		reloadWake: make(chan struct{}, 1),
		logger:     logger,
	}
	mod.passInterval.Store(int64(passInterval))
	return mod, nil
}

func (m *Module) ApplyConfig(ctx context.Context, next *Config) error {
	if m == nil || m.service == nil {
		return errorf(ErrorCodeInvalidArgument, "proactive module is not initialized")
	}
	if err := m.service.ApplyConfig(ctx, next); err != nil {
		return err
	}
	passInterval := time.Duration(next.PassInterval)
	if passInterval < minPassInterval {
		passInterval = time.Minute
	}
	m.passInterval.Store(int64(passInterval))
	if m.reloadWake != nil {
		select {
		case m.reloadWake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
}

func (m *Module) RegisterSource(src Source) {
	if m == nil || m.service == nil {
		return
	}
	m.service.RegisterSource(src)
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (*Module) Behaviors() []operation.Behavior {
	return Behaviors()
}

func (m *Module) Run(ctx context.Context) {
	if m == nil || m.service == nil {
		return
	}
	if err := m.service.Tick(ctx); err != nil && ctx.Err() == nil {
		m.logger.WarnContext(ctx, "proactive initial pass failed", "component", "proactive", "error", err)
	}
	currentPass := func() time.Duration {
		d := time.Duration(m.passInterval.Load())
		if d < minPassInterval {
			return time.Minute
		}
		return d
	}
	pass := currentPass()
	ticker := time.NewTicker(pass)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.reloadWake:
			if nextPass := currentPass(); nextPass != pass {
				pass = nextPass
				ticker.Reset(pass)
			}
		case <-ticker.C:
			if err := m.service.Tick(ctx); err != nil && ctx.Err() == nil {
				m.logger.WarnContext(ctx, "proactive pass failed", "component", "proactive", "error", err)
			}
		}
	}
}
