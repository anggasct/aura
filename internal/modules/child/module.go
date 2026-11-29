package child

import (
	"context"
	"database/sql"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
)

type ModuleDeps struct {
	DB           *sql.DB
	Config       *Config
	Sessions     SessionStore
	Events       EventStore
	Turns        TurnRunner
	Runtime      durable.Runtime
	Signaler     Signaler
	Prices       *aurausage.PriceRegistry
	Currency     string
	Personas     PersonaKnowledge
	Now          func() time.Time
	ModelName    string
	ResolveModel func(agentID string) (definitionID, modelName string)
}

type Module struct {
	store      *SQLiteStore
	registry   *StoreRegistry
	handler    *Handler
	operations *Operations
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.DB == nil {
		return nil, errNilArgument("db")
	}
	if deps.Sessions == nil {
		return nil, errNilArgument("sessions")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	registry, err := NewStoreRegistry(store, deps.Sessions, WithConfig(deps.Config))
	if err != nil {
		return nil, err
	}
	runs, err := NewStoreHandlerRuns(store)
	if err != nil {
		return nil, err
	}
	events := deps.Events
	if events == nil {
		events = turnstore.NewEventStore(deps.DB)
	}
	runner, err := NewSessionRunner(&SessionRunnerDeps{
		Store:        store,
		Sessions:     deps.Sessions,
		Events:       events,
		Turns:        deps.Turns,
		Prices:       deps.Prices,
		Currency:     deps.Currency,
		Personas:     deps.Personas,
		ModelName:    deps.ModelName,
		ResolveModel: deps.ResolveModel,
	})
	if err != nil {
		return nil, err
	}
	signaler := deps.Signaler
	if signaler == nil && deps.Runtime != nil {
		signaler, err = NewRuntimeSignaler(deps.Runtime)
		if err != nil {
			return nil, err
		}
	}
	handler, err := NewHandler(&HandlerDeps{
		Runs:     runs,
		Exec:     runner,
		Signaler: signaler,
	})
	if err != nil {
		return nil, err
	}
	var canceller Canceller
	if deps.Runtime != nil {
		canceller, err = NewDurableCanceller(deps.Runtime)
		if err != nil {
			return nil, err
		}
	}
	operations, err := NewOperations(&OperationDeps{
		Store:    store,
		Registry: registry,
		Runs:     canceller,
		Now:      deps.Now,
	})
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		registry:   registry,
		handler:    handler,
		operations: operations,
	}, nil
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Registry() *StoreRegistry {
	if m == nil {
		return nil
	}
	return m.registry
}

func (m *Module) Handler() *Handler {
	if m == nil {
		return nil
	}
	return m.handler
}

func (m *Module) Handle(ctx context.Context, inv durable.Invocation) error {
	if m == nil || m.handler == nil {
		return errNilArgument("module")
	}
	return m.handler.HandleDurable(ctx, inv, time.Now)
}

func (m *Module) Register(registrar durable.HandlerRegistrar) error {
	if m == nil {
		return errNilArgument("module")
	}
	if registrar == nil {
		return errNilArgument("registrar")
	}
	registrar.RegisterHandler(HandlerName, m.Handle)
	return nil
}
