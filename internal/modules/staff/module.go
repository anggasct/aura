package staff

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

type ModuleDeps struct {
	DB            *sql.DB
	Config        *Config
	Catalog       SpecialistCatalog
	Backend       DelegationBackend
	Signals       SignalSender
	Admitter      WakeupAdmitter
	GroupAdmitter GroupWakeupAdmitter
	Privacy       PrivacyResolver
	UsageCaps     UsageGroupCapStore
	ToolInspector ToolActivityInspector
	Snapshotter   TaskSnapshotter
	Approvals     ApprovalInspector
	CheckObserver CheckObserver
	TaintReader   TaintReader
	Secrets       secret.Source
	Logger        *slog.Logger
	Now           func() time.Time
}

type Module struct {
	cfg            *Config
	store          *SQLiteStore
	bus            *ClarificationBus
	groupBus       *GroupBus
	clarifications *ClarificationService
	dispatcher     *Dispatcher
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
	groupBus := NewGroupBus()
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
	dispatcher, err := NewDispatcher(&DispatcherDeps{
		Config:        cfg,
		Store:         store,
		Catalog:       deps.Catalog,
		Backend:       deps.Backend,
		GroupAdmitter: deps.GroupAdmitter,
		Privacy:       deps.Privacy,
		UsageCaps:     deps.UsageCaps,
		ToolInspector: deps.ToolInspector,
		Snapshotter:   deps.Snapshotter,
		Approvals:     deps.Approvals,
		CheckObserver: deps.CheckObserver,
		Secrets:       deps.Secrets,
		GroupBus:      groupBus,
		ClarBus:       bus,
		Logger:        deps.Logger,
		Now:           now,
	})
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       deps.Catalog,
		Backend:       deps.Backend,
		Store:         store,
		Bus:           bus,
		GroupBus:      groupBus,
		Dispatcher:    dispatcher,
		Privacy:       deps.Privacy,
		UsageCaps:     deps.UsageCaps,
		ToolInspector: deps.ToolInspector,
		Snapshotter:   deps.Snapshotter,
		Approvals:     deps.Approvals,
		TaintReader:   deps.TaintReader,
		Secrets:       deps.Secrets,
		Now:           now,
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
		groupBus:       groupBus,
		clarifications: clarifications,
		dispatcher:     dispatcher,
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

func (m *Module) Dispatcher() *Dispatcher {
	if m == nil {
		return nil
	}
	return m.dispatcher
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

func (m *Module) ClarificationBus() *ClarificationBus {
	if m == nil {
		return nil
	}
	return m.bus
}

func (m *Module) GroupBus() *GroupBus {
	if m == nil {
		return nil
	}
	return m.groupBus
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

func (m *Module) DispatchRunner() func(context.Context) error {
	if m == nil || m.dispatcher == nil {
		return nil
	}
	return m.dispatcher.Run
}

func (m *Module) ReconcileRunner() func(context.Context) error {
	if m == nil || m.reconciler == nil {
		return nil
	}
	return m.reconciler.Run
}

func (m *Module) RetentionSweep(ctx context.Context) error {
	if m == nil || m.clarifications == nil || m.service == nil {
		return Errorf(ErrorCodeUnavailable, "staff module is not initialized")
	}
	_, clarErr := m.clarifications.Prune(ctx, defaultPruneBatchSize)
	_, groupErr := m.service.PruneGroups(ctx, defaultPruneBatchSize)
	return errors.Join(clarErr, groupErr)
}

func (m *Module) CancelClarificationsByParentTurn(ctx context.Context, parentSessionID, parentTurnID string) error {
	if m == nil || m.clarifications == nil {
		return Errorf(ErrorCodeUnavailable, "staff module is not initialized")
	}
	return m.clarifications.CancelByParentTurn(ctx, parentSessionID, parentTurnID)
}

func (m *Module) CancelGroupsByTurn(ctx context.Context, parentSessionID, parentTurnID string) error {
	if m == nil || m.service == nil {
		return Errorf(ErrorCodeUnavailable, "staff module is not initialized")
	}
	return m.service.CancelGroupsByTurn(ctx, parentSessionID, parentTurnID)
}

func (m *Module) CheckAgentMerge(ctx context.Context, childID string, generation int) error {
	if m == nil || m.service == nil {
		return Errorf(ErrorCodeCheckRequired, "staff merge guard is unavailable")
	}
	return m.service.CheckAgentMerge(ctx, childID, generation)
}
