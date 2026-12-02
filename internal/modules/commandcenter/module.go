package commandcenter

import (
	"database/sql"
	"log/slog"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type ModuleDeps struct {
	Config                 *Config
	DB                     *sql.DB
	Launcher               WorkerLauncher
	Wakeups                WakeupAdmitter
	ClarificationCanceller ClarificationCanceller
	LiveChecker            LiveTurnChecker
	Inspector              ToolInspector
	Observer               VerificationObserver
	AgentTools             AgentToolResolver
	Vault                  *secret.Vault
	Logger                 *slog.Logger
	Now                    func() time.Time
}

type Module struct {
	store    *SQLiteStore
	manager  *Manager
	verifier *VerifierService
	ops      *Operations
	tools    toolbroker.ToolProvider
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil || deps.DB == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "commandcenter module requires db")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	mgr, err := NewManager(&ManagerDeps{
		Config:                 cfg,
		Store:                  store,
		Launcher:               deps.Launcher,
		Wakeups:                deps.Wakeups,
		ClarificationCanceller: deps.ClarificationCanceller,
		LiveChecker:            deps.LiveChecker,
		Vault:                  deps.Vault,
		Logger:                 deps.Logger,
		Now:                    deps.Now,
	})
	if err != nil {
		return nil, err
	}
	verifier := NewVerifierService(mgr, deps.Inspector, deps.Observer)
	provider := NewToolProvider(mgr, verifier, deps.AgentTools)
	return &Module{
		store:    store,
		manager:  mgr,
		verifier: verifier,
		ops:      NewOperations(mgr),
		tools:    provider,
	}, nil
}

func (m *Module) Manager() *Manager             { return m.manager }
func (m *Module) Verifier() *VerifierService    { return m.verifier }
func (m *Module) Control() cc.ControlService    { return m.manager }
func (m *Module) Bindings() []operation.Binding { return m.ops.Bindings() }

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.tools == nil {
		return nil
	}
	return m.tools.Tools()
}
