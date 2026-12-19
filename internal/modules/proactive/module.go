package proactive

import (
	"context"
	"database/sql"
	"log/slog"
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
	passInterval time.Duration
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
	return &Module{
		store:        store,
		service:      service,
		operations:   operations,
		passInterval: passInterval,
		logger:       logger,
	}, nil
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

func (m *Module) Behaviors() []operation.Behavior {
	if m == nil {
		return nil
	}
	return Behaviors()
}

func (m *Module) Run(ctx context.Context) {
	if m == nil || m.service == nil {
		return
	}
	if err := m.service.Tick(ctx); err != nil && ctx.Err() == nil {
		m.logger.WarnContext(ctx, "proactive initial pass failed", "component", "proactive", "error", err)
	}
	ticker := time.NewTicker(m.passInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := m.service.Tick(ctx); err != nil && ctx.Err() == nil {
				m.logger.WarnContext(ctx, "proactive pass failed", "component", "proactive", "error", err)
			}
		}
	}
}
