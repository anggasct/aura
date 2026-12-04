package shellexec

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type UnconfinedFunc func(ctx context.Context, class principal.Class, origin turn.Origin) bool

type Deps struct {
	Workspace        string
	Config           Config
	Environment      []string
	TaintTracker     *workspace.Tracker
	DB               *sql.DB
	Vault            *secret.Vault
	Logger           *slog.Logger
	EnableBackground bool
	Now              func() time.Time
	Unconfined       UnconfinedFunc
}

type Module struct {
	adapter   toolbroker.Adapter
	store     *AllowStore
	jobStore  *JobStore
	jobs      *JobManager
	outbox    *OutboxSweeper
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

	var store *AllowStore
	var jobStore *JobStore
	var jobs *JobManager
	var outbox *OutboxSweeper
	var ops *Operations
	if deps.DB != nil {
		store = NewAllowStore(deps.DB)
		jobStore = NewJobStore(deps.DB, deps.Now)
		if deps.EnableBackground && deps.Config.Background.Enabled {
			var err error
			outbox, err = NewOutboxSweeper(deps.DB, nil, deps.Vault, deps.Logger, deps.Now)
			if err != nil {
				return nil, err
			}
			jobs = NewJobManager(&JobManagerDeps{
				Store:            jobStore,
				Config:           deps.Config.Background,
				Workspace:        deps.Workspace,
				Environment:      deps.Environment,
				Vault:            deps.Vault,
				TaintTracker:     deps.TaintTracker,
				Logger:           deps.Logger,
				Now:              deps.Now,
				OnOutboxEnqueued: outbox.Nudge,
			})
		}
		ops = NewOperationsWithJobs(deps.DB, jobStore, jobs, deps.Now)
	} else {
		ops = UnavailableOperations()
	}

	adapter, err := NewAdapter(&Options{
		Workspace:      deps.Workspace,
		Timeout:        time.Duration(deps.Config.Timeout),
		MaxStdoutBytes: deps.Config.MaxStdoutBytes,
		MaxStderrBytes: deps.Config.MaxStderrBytes,
		Background:     deps.Config.Background,
		Jobs:           jobs,
		Environment:    deps.Environment,
		Vault:          deps.Vault,
		TaintTracker:   deps.TaintTracker,
		Unconfined:     deps.Unconfined,
	})
	if err != nil {
		return nil, err
	}
	return &Module{
		adapter:   adapter,
		store:     store,
		jobStore:  jobStore,
		jobs:      jobs,
		outbox:    outbox,
		ops:       ops,
		tracker:   deps.TaintTracker,
		workspace: deps.Workspace,
	}, nil
}

func (m *Module) BindWakeup(admitter WakeupAdmitter) {
	if m == nil || m.outbox == nil {
		return
	}
	m.outbox.BindAdmitter(admitter)
}

func (m *Module) OutboxRunner() func(context.Context) {
	if m == nil || m.outbox == nil {
		return nil
	}
	return m.outbox.Run
}

func (m *Module) Outbox() *OutboxSweeper {
	if m == nil {
		return nil
	}
	return m.outbox
}

func (m *Module) Jobs() *JobManager {
	if m == nil {
		return nil
	}
	return m.jobs
}

func (m *Module) JobStore() *JobStore {
	if m == nil {
		return nil
	}
	return m.jobStore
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
