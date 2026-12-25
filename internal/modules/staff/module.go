package staff

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

type ModuleDeps struct {
	DB          *sql.DB
	Config      *Config
	Catalog     SpecialistCatalog
	Backend     DelegationBackend
	Signals     SignalSender
	Admitter    WakeupAdmitter
	TaintReader TaintReader
	Secrets     secret.Source
	Logger      *slog.Logger
	Now         func() time.Time
}

type Module struct {
	cfg            *Config
	store          *SQLiteStore
	bus            *ClarificationBus
	clarifications *ClarificationService
	service        *Service
	operations     *Operations
	tools          toolbroker.ToolProvider
	contextProv    turn.ContextProvider
	wakeup         *WakeupSweeper
	reconciler     *Reconciler
}

var _ toolbroker.ToolProvider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.DB == nil {
		return nil, errNilArgument("db")
	}
	if deps.Catalog == nil {
		return nil, errNilArgument("catalog")
	}
	if deps.Backend == nil {
		return nil, errNilArgument("backend")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	bus := NewClarificationBus()
	wakeup, err := NewWakeupSweeper(&WakeupSweeperDeps{
		Store:    store,
		Catalog:  deps.Catalog,
		Admitter: deps.Admitter,
		Bus:      bus,
		Logger:   deps.Logger,
		Now:      now,
	})
	if err != nil {
		return nil, err
	}
	clarifications, err := NewClarificationService(&ClarificationServiceDeps{
		Store:   store,
		Backend: deps.Backend,
		Signals: deps.Signals,
		Secrets: deps.Secrets,
		Bus:     bus,
		OnOpen:  wakeup.Nudge,
		Config:  cfg,
		Now:     now,
	})
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Config:      cfg,
		Catalog:     deps.Catalog,
		Backend:     deps.Backend,
		Store:       store,
		Bus:         bus,
		TaintReader: deps.TaintReader,
		Secrets:     deps.Secrets,
		Now:         now,
	})
	if err != nil {
		return nil, err
	}
	reconciler, err := NewReconciler(clarifications, deps.Logger, 0)
	if err != nil {
		return nil, err
	}
	return &Module{
		cfg:            cfg,
		store:          store,
		bus:            bus,
		clarifications: clarifications,
		service:        service,
		operations:     NewOperations(service, clarifications),
		tools:          NewToolProvider(clarifications),
		contextProv:    NewContextProvider(cfg, deps.Catalog, deps.Logger),
		wakeup:         wakeup,
		reconciler:     reconciler,
	}, nil
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
}

func (m *Module) Clarifications() *ClarificationService {
	if m == nil {
		return nil
	}
	return m.clarifications
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.tools == nil {
		return nil
	}
	return m.tools.Tools()
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) ContextProvider() turn.ContextProvider {
	if m == nil {
		return nil
	}
	return m.contextProv
}

func (m *Module) WakeupRunner() func(context.Context) error {
	if m == nil || m.wakeup == nil {
		return nil
	}
	return m.wakeup.Run
}

func (m *Module) ReconcileRunner() func(context.Context) error {
	if m == nil || m.reconciler == nil {
		return nil
	}
	return m.reconciler.Run
}

func (m *Module) RetentionSweep(ctx context.Context) error {
	if m == nil || m.clarifications == nil {
		return Errorf(ErrorCodeUnavailable, "staff module is not initialized")
	}
	_, err := m.clarifications.Prune(ctx, defaultPruneBatchSize)
	return err
}

func (m *Module) CancelClarificationsByParentTurn(ctx context.Context, parentSessionID, parentTurnID string) error {
	if m == nil || m.clarifications == nil {
		return Errorf(ErrorCodeUnavailable, "staff module is not initialized")
	}
	return m.clarifications.CancelByParentTurn(ctx, parentSessionID, parentTurnID)
}
