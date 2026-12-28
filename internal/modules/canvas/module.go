package canvas

import (
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	DB             *sql.DB
	Config         *Config
	Broadcaster    Broadcaster
	Turns          TurnSubmitter
	MCPApps        MCPAppProvider
	Operations     OperationInspector
	Events         InteractionEventRecorder
	Schedules      ViewSchedulePort
	RenewalExec    ViewRenewalExecutor
	Notifier       ViewNotifier
	AppReadOnly    AppReadOnlyChecker
	MonthlyBudget  OwnerMonthlyBudgetReader
	SessionCreator ViewSessionCreator
	ToolUse        ViewToolUseReader
	Now            func() time.Time
	Logger         *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	operations *Operations
	viewsOps   *ViewsOperations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "canvas module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Store:          store,
		Config:         deps.Config,
		Broadcaster:    deps.Broadcaster,
		Turns:          deps.Turns,
		MCPApps:        deps.MCPApps,
		Operations:     deps.Operations,
		Events:         deps.Events,
		Schedules:      deps.Schedules,
		RenewalExec:    deps.RenewalExec,
		Notifier:       deps.Notifier,
		AppReadOnly:    deps.AppReadOnly,
		MonthlyBudget:  deps.MonthlyBudget,
		SessionCreator: deps.SessionCreator,
		ToolUse:        deps.ToolUse,
		Now:            deps.Now,
		Logger:         deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(service)
	if err != nil {
		return nil, err
	}
	viewsOps, err := NewViewsOperations(service)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		service:    service,
		operations: ops,
		viewsOps:   viewsOps,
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

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) ViewsBindings() []operation.Binding {
	if m == nil || m.viewsOps == nil {
		return nil
	}
	return m.viewsOps.Bindings()
}

func (m *Module) ViewsOperations() *ViewsOperations {
	if m == nil {
		return nil
	}
	return m.viewsOps
}
