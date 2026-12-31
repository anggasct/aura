package constitution

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Config           Config
	DataRoot         string
	DB               *sql.DB
	Crypto           *CryptoRegistry
	Canceller        InFlightCanceller
	EstateData       EstateDataPort
	Trustees         TrusteeNotifier
	OwnerAlerts      EstateOwnerNotifier
	OnEstateChange   func(ownerID, action string)
	Spend            DailySpendTracker
	PurchaseSpend    PurchaseSpendResolver
	LimitModel       LimitModelPort
	LimitsNotifier   LimitsAlertNotifier
	PermanentL0Check func(opClass string) bool
	OnActivate       func(ctx context.Context) error
	OnChange         func(ctx context.Context)
	TimelockDelay    time.Duration
	Now              func() time.Time
	Logger           *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	keys       *KeyStore
	circleKeys *CircleKeyRing
	anchor     *TrustAnchor
	service    *Service
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "constitution module deps must not be nil")
	}
	cfg := deps.Config
	if cfg.DeadManGraceHours == 0 {
		cfg.DeadManGraceHours = DefaultDeadManGraceHours
	}
	anchorPath := strings.TrimSpace(cfg.AnchorPath)
	if anchorPath == "" && strings.TrimSpace(deps.DataRoot) != "" {
		anchorPath = filepath.Join(deps.DataRoot, "constitution-anchor.json")
	}
	keyDir := ""
	if strings.TrimSpace(deps.DataRoot) != "" {
		keyDir = filepath.Join(deps.DataRoot, "constitution-keys")
	}

	store, err := NewSQLiteStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	keys, err := NewKeyStore(keyDir, deps.Now)
	if err != nil {
		return nil, err
	}
	circleKeys, err := NewCircleKeyRing(keyDir)
	if err != nil {
		return nil, err
	}
	anchor := NewTrustAnchor(anchorPath, deps.Now)
	service, err := NewService(&ServiceDeps{
		Config:           cfg,
		Store:            store,
		Keys:             keys,
		CircleKey:        circleKeys,
		Anchor:           anchor,
		Crypto:           deps.Crypto,
		Canceller:        deps.Canceller,
		EstateData:       deps.EstateData,
		Trustees:         deps.Trustees,
		OwnerAlerts:      deps.OwnerAlerts,
		OnEstateChange:   deps.OnEstateChange,
		EstateDir:        strings.TrimSpace(deps.DataRoot),
		Spend:            deps.Spend,
		PurchaseSpend:    deps.PurchaseSpend,
		LimitModel:       deps.LimitModel,
		LimitsNotifier:   deps.LimitsNotifier,
		PermanentL0Check: deps.PermanentL0Check,
		OnActivate:       deps.OnActivate,
		OnChange:         deps.OnChange,
		TimelockDelay:    deps.TimelockDelay,
		Now:              deps.Now,
		Logger:           deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(service)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		keys:       keys,
		circleKeys: circleKeys,
		anchor:     anchor,
		service:    service,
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

func (m *Module) Gate() ConstitutionGate {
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

func (m *Module) LimitsBindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.LimitsBindings()
}
