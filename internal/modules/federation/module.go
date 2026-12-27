package federation

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type ModuleDeps struct {
	Config      Config
	DB          *sql.DB
	Journal     *effect.Journal
	Reconcilers *effect.ReconcilerRegistry
	Secrets     secret.Source
	Resolver    egress.Resolver
	Delegation  DelegationPort
	OnChange    func(ctx context.Context)
	Logger      *slog.Logger
}

type Module struct {
	enabled    bool
	store      *Store
	client     *Client
	grants     *PeerGrantService
	operations *Operations
	executor   *ToolExecutor
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil || deps.DB == nil {
		return nil, errInvalidArgument("federation module requires a database")
	}
	store, err := NewStore(deps.DB)
	if err != nil {
		return nil, err
	}
	client, err := NewClient(&ClientOptions{
		Store:           store,
		Journal:         deps.Journal,
		Reconcilers:     deps.Reconcilers,
		Secrets:         deps.Secrets,
		Resolver:        deps.Resolver,
		MaxPayloadBytes: deps.Config.MaxPayloadBytes,
		DefaultTimeout:  time.Duration(deps.Config.DefaultTaskTimeout),
		ClientDisabled:  !deps.Config.A2AClientEnabled,
		Logger:          deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	grants, err := NewPeerGrantService(&PeerGrantServiceOptions{
		Store:      store,
		Client:     client,
		Delegation: deps.Delegation,
		OnChange:   deps.OnChange,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(&OperationDeps{
		Store:  store,
		Client: client,
		Grants: grants,
	})
	if err != nil {
		return nil, err
	}
	return &Module{
		enabled:    deps.Config.A2AClientEnabled,
		store:      store,
		client:     client,
		grants:     grants,
		operations: ops,
		executor:   NewToolExecutor(client),
	}, nil
}

func (m *Module) Grants() *PeerGrantService {
	if m == nil {
		return nil
	}
	return m.grants
}

func (m *Module) Store() *Store {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Client() *Client {
	if m == nil {
		return nil
	}
	return m.client
}

func (m *Module) Executor() *ToolExecutor {
	if m == nil {
		return nil
	}
	return m.executor
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.client == nil || !m.enabled {
		return nil
	}
	return NewToolProvider(m.client).Tools()
}
