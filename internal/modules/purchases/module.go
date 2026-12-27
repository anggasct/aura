package purchases

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Config           Config
	DB               *sql.DB
	Issuer           VirtualCardIssuerPort
	Connectors       []MerchantCheckoutPort
	Browser          IsolatedBrowserPort
	ReceiptEmitter   ReceiptEmitterPort
	EffectReconciler EffectReconcilerPort
	Notifier         OwnerNotifierPort
	DisputeSubmitter DisputeSubmitPort
	Ceiling          ConstitutionSpendCeilingPort
	OnChange         func(ctx context.Context)
	Clock            Clock
	Logger           *slog.Logger
}

type Module struct {
	cfg        Config
	store      *Store
	service    *Service
	operations *Operations
}

var (
	_ operation.Provider         = (*Module)(nil)
	_ operation.BehaviorProvider = (*Module)(nil)
)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "purchases module deps must not be nil")
	}
	store, err := NewStore(deps.DB)
	if err != nil {
		return nil, err
	}
	svc, err := NewService(&ServiceDeps{
		Config:           deps.Config,
		Store:            store,
		Issuer:           deps.Issuer,
		Connectors:       deps.Connectors,
		Browser:          deps.Browser,
		ReceiptEmitter:   deps.ReceiptEmitter,
		EffectReconciler: deps.EffectReconciler,
		Notifier:         deps.Notifier,
		DisputeSubmitter: deps.DisputeSubmitter,
		Ceiling:          deps.Ceiling,
		OnChange:         deps.OnChange,
		Clock:            deps.Clock,
		Logger:           deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(svc)
	if err != nil {
		return nil, err
	}
	return &Module{
		cfg:        deps.Config,
		store:      store,
		service:    svc,
		operations: ops,
	}, nil
}

func (m *Module) Store() *Store {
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

func (m *Module) Behaviors() []operation.Behavior {
	return m.operations.Behaviors()
}

func (m *Module) Run(ctx context.Context) error {
	if m == nil || m.service == nil {
		return errorf(ErrorCodeInvalidArgument, "purchases module is not initialized")
	}
	if !m.cfg.Enabled {
		<-ctx.Done()
		return nil
	}
	interval := time.Duration(m.cfg.SweepInterval)
	if interval <= 0 {
		interval = 2 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_ = m.service.ReconcileAndSweep(ctx)
		}
	}
}
