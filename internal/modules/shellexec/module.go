package shellexec

import (
	"database/sql"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type Deps struct {
	Workspace    string
	Config       Config
	Environment  []string
	TaintTracker *workspace.Tracker
	DB           *sql.DB
	Now          func() time.Time
}

type Module struct {
	adapter   toolbroker.Adapter
	store     *AllowStore
	ops       *Operations
	tracker   *workspace.Tracker
	workspace string
}

var (
	_ toolbroker.ToolProvider = (*Module)(nil)
	_ operation.Provider      = (*Module)(nil)
)

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "shellexec module dependencies must not be nil")
	}
	adapter, err := NewAdapter(&Options{
		Workspace:      deps.Workspace,
		Timeout:        time.Duration(deps.Config.Timeout),
		MaxStdoutBytes: deps.Config.MaxStdoutBytes,
		MaxStderrBytes: deps.Config.MaxStderrBytes,
		Environment:    deps.Environment,
		TaintTracker:   deps.TaintTracker,
	})
	if err != nil {
		return nil, err
	}
	var store *AllowStore
	var ops *Operations
	if deps.DB != nil {
		store = NewAllowStore(deps.DB)
		ops = NewOperations(deps.DB, deps.Now)
	} else {
		ops = UnavailableOperations()
	}
	return &Module{
		adapter:   adapter,
		store:     store,
		ops:       ops,
		tracker:   deps.TaintTracker,
		workspace: deps.Workspace,
	}, nil
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.adapter == nil {
		return nil
	}
	reg := ToolRegistration(m.adapter)
	reg.ApprovalScoper = NewApprovalScoper(m.store, m.tracker, m.workspace)
	return []toolbroker.ToolRegistration{reg}
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.ops == nil {
		return UnavailableOperations().Bindings()
	}
	return m.ops.Bindings()
}

func (m *Module) AllowStore() *AllowStore {
	if m == nil {
		return nil
	}
	return m.store
}
