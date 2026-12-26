package goals

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/turn"
)

type ModuleDeps struct {
	Config       Config
	DB           *sql.DB
	Workflows    WorkflowPort
	Triggers     TriggerPort
	Budget       BudgetPort
	Risk         ToolRiskInspector
	Dependencies DependencyHealthPort
	Notifier     Notifier
	Planner      Planner
	Checker      CheckRunner
	HaltGate     HaltGate
	Now          func() time.Time
	Logger       *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	reconciler *Reconciler
	operations *Operations
	context    *ContextProvider
}

var (
	_ operation.Provider         = (*Module)(nil)
	_ operation.BehaviorProvider = (*Module)(nil)
	_ turn.ContextProvider       = (*Module)(nil)
)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Config:       deps.Config,
		Store:        store,
		Workflows:    deps.Workflows,
		Triggers:     deps.Triggers,
		Budget:       deps.Budget,
		Risk:         deps.Risk,
		Dependencies: deps.Dependencies,
		Notifier:     deps.Notifier,
		Checker:      deps.Checker,
		Now:          deps.Now,
		Logger:       deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	reconciler, err := NewReconciler(&ReconcilerDeps{
		Service:  service,
		Planner:  deps.Planner,
		HaltGate: deps.HaltGate,
		Now:      deps.Now,
		Logger:   deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	if deps.Checker == nil {
		service.BindCheckRunner(reconciler)
	}
	ops, err := NewOperations(service)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		service:    service,
		reconciler: reconciler,
		operations: ops,
		context:    NewContextProvider(service),
	}, nil
}

func (m *Module) Reconciler() *Reconciler {
	if m == nil {
		return nil
	}
	return m.reconciler
}

func (m *Module) Run(ctx context.Context) {
	if m == nil || m.reconciler == nil {
		return
	}
	m.reconciler.Run(ctx)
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

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (*Module) Behaviors() []operation.Behavior {
	return Behaviors()
}

func (m *Module) TurnContext(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if m == nil || m.context == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals module is not initialized")
	}
	return m.context.TurnContext(ctx, req)
}

func (m *Module) Required(req *turn.TurnRequest) bool {
	if m == nil || m.context == nil {
		return false
	}
	return m.context.Required(req)
}
