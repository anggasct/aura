package smarthome

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
)

type ModuleDeps struct {
	Config     Config
	DB         *sql.DB
	Bridge     HomeBridge
	Resolver   egress.Resolver
	Vault      *secret.Vault
	Effects    *effect.Executor
	Sessions   SessionEnsurer
	Notifier   Notifier
	OwnerDest  OwnerDestination
	Escalator  EscalationRunner
	Scripts    ScriptEvaluator
	TriggerPin TriggerPinResolver
	Canvas     CanvasPresenter
	HaltGate   HaltGate
	Logger     *slog.Logger
	Now        func() time.Time
}

type Module struct {
	store      *SQLiteStore
	bridge     HomeBridge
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
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	bridge := deps.Bridge
	if bridge == nil && deps.Config.Enabled {
		bridge, err = NewHomeAssistantBridge(&HomeAssistantBridgeConfig{
			Config:   deps.Config,
			Resolver: deps.Resolver,
			Vault:    deps.Vault,
			Logger:   deps.Logger,
			Now:      deps.Now,
		})
		if err != nil {
			return nil, err
		}
	}
	svc, err := NewService(&ServiceDeps{
		Config:     deps.Config,
		Store:      store,
		Bridge:     bridge,
		Effects:    deps.Effects,
		Sessions:   deps.Sessions,
		Notifier:   deps.Notifier,
		OwnerDest:  deps.OwnerDest,
		Escalator:  deps.Escalator,
		Scripts:    deps.Scripts,
		TriggerPin: deps.TriggerPin,
		Canvas:     deps.Canvas,
		HaltGate:   deps.HaltGate,
		Logger:     deps.Logger,
		Now:        deps.Now,
	})
	if err != nil {
		return nil, err
	}
	var rec *Reconciler
	if bridge != nil {
		rec, err = NewReconciler(store, bridge)
		if err != nil {
			return nil, err
		}
	}
	ops, err := NewOperations(svc)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		bridge:     bridge,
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
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Behaviors()
}

func (m *Module) Run(ctx context.Context) error {
	if m == nil || m.service == nil {
		return errorf(ErrorCodeInvalidArgument, "smarthome module is not initialized")
	}
	return m.service.Run(ctx)
}
