package ambient

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Config       Config
	DB           *sql.DB
	Effects      *effect.Executor
	Sessions     SessionEnsurer
	Notifier     Notifier
	OwnerDest    OwnerDestination
	Escalator    EscalationRunner
	Scripts      ScriptEvaluator
	TriggerPin   TriggerPinResolver
	HaltGate     ConstitutionGate
	HostVerifier HostStateVerifier
	Dispatcher   ActuatorDispatcher
	UnifiedRules UnifiedRulePort
	LeaseKey     ed25519.PrivateKey
	Logger       *slog.Logger
	Now          func() time.Time
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	reconciler *Reconciler
	operations *Operations
}

var (
	_ operation.Provider         = (*Module)(nil)
	_ operation.BehaviorProvider = (*Module)(nil)
	_ health.HealthProvider      = (*Module)(nil)
)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "ambient module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	svc, err := NewService(&ServiceDeps{
		Config:       deps.Config,
		Store:        store,
		Effects:      deps.Effects,
		Sessions:     deps.Sessions,
		Notifier:     deps.Notifier,
		OwnerDest:    deps.OwnerDest,
		Escalator:    deps.Escalator,
		Scripts:      deps.Scripts,
		TriggerPin:   deps.TriggerPin,
		HaltGate:     deps.HaltGate,
		HostVerifier: deps.HostVerifier,
		Dispatcher:   deps.Dispatcher,
		UnifiedRules: deps.UnifiedRules,
		LeaseKey:     deps.LeaseKey,
		Logger:       deps.Logger,
		Now:          deps.Now,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(svc)
	if err != nil {
		return nil, err
	}
	var rec *Reconciler
	if deps.Dispatcher != nil {
		rec = NewReconciler(deps.Dispatcher)
	}
	return &Module{
		store:      store,
		service:    svc,
		reconciler: rec,
		operations: ops,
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

func (m *Module) Reconciler() *Reconciler {
	if m == nil {
		return nil
	}
	return m.reconciler
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Behaviors() []operation.Behavior {
	return m.operations.Behaviors()
}

func (m *Module) Run(ctx context.Context) error {
	if m == nil || m.service == nil {
		return errorf(ErrorCodeInvalidArgument, "ambient module is not initialized")
	}
	return m.service.Run(ctx)
}

type healthChecker struct {
	service *Service
}

func (c healthChecker) Check(ctx context.Context) []health.Finding {
	if c.service == nil {
		return nil
	}
	now := c.service.now().UTC()
	nodes, err := c.service.store.ListNodes(ctx, &NodeListFilter{Status: NodeStatusActive})
	if err != nil {
		return []health.Finding{{
			ID:        "ambient.bus",
			Component: "ambient",
			Scope:     health.ScopeDaemon,
			Code:      string(ErrorCodeStorageFailed),
			Status:    health.StatusDegraded,
			Severity:  health.SeverityWarning,
			Detail:    err.Error(),
			FirstSeen: now,
			LastSeen:  now,
			CheckedAt: now,
		}}
	}
	return []health.Finding{{
		ID:        "ambient.bus",
		Component: "ambient",
		Scope:     health.ScopeDaemon,
		Code:      "ok",
		Status:    health.StatusUp,
		Severity:  health.SeverityInfo,
		Detail:    fmt.Sprintf("Ambient context bus active (active_nodes=%d)", len(nodes)),
		FirstSeen: now,
		LastSeen:  now,
		CheckedAt: now,
	}}
}

func (m *Module) HealthChecks() []health.RegisteredCheck {
	if m == nil || m.service == nil {
		return nil
	}
	return []health.RegisteredCheck{{
		ID:        "ambient.bus",
		Checker:   healthChecker{service: m.service},
		Timeout:   5 * time.Second,
		Freshness: 30 * time.Second,
		Scope:     health.ScopeDaemon,
	}}
}
