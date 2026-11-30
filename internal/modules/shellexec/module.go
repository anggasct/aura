package shellexec

import (
	"database/sql"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
)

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
}

type Module struct {
	adapter   toolbroker.Adapter
	store     *AllowStore
	jobStore  *JobStore
	jobs      *JobManager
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
	env := slices.Clone(deps.Environment)
	if len(env) == 0 {
		path := os.Getenv("PATH")
		if path == "" {
			path = "/usr/bin:/bin"
		}
		env = []string{"PATH=" + path}
	}
	if !hasEnvironmentKey(env, "GIT_OPTIONAL_LOCKS") {
		env = append(env, "GIT_OPTIONAL_LOCKS=0")
	}

	var store *AllowStore
	var jobStore *JobStore
	var jobs *JobManager
	var ops *Operations
	if deps.DB != nil {
		store = NewAllowStore(deps.DB)
		jobStore = NewJobStore(deps.DB, deps.Now)
		if deps.EnableBackground && deps.Config.Background.Enabled {
			jobs = NewJobManager(&JobManagerDeps{
				Store:        jobStore,
				Config:       deps.Config.Background,
				Workspace:    deps.Workspace,
				Environment:  env,
				Vault:        deps.Vault,
				TaintTracker: deps.TaintTracker,
				Logger:       deps.Logger,
				Now:          deps.Now,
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
		Environment:    env,
		TaintTracker:   deps.TaintTracker,
	})
	if err != nil {
		return nil, err
	}
	return &Module{
		adapter:   adapter,
		store:     store,
		jobStore:  jobStore,
		jobs:      jobs,
		ops:       ops,
		tracker:   deps.TaintTracker,
		workspace: deps.Workspace,
	}, nil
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
