package bots

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type ModuleDeps struct {
	DB                *sql.DB
	Pepper            BlockPepperProvider
	SpendLedger       SpendLedger
	PairingCleaner    PairingCleaner
	Events            EventLister
	Models            RefusalModelResolver
	Knowledge         VersionKnowledgePort
	CachePurger       ReadCachePurger
	Personas          PersonaLookup
	TestExecutor      BotTestExecutor
	TestJudge         BotTestJudge
	LegacyEval        LegacyEvalLoader
	Scanner           SecretPIIScanner
	Leader            LeaderGate
	OnAutoGoLive      AutoGoLiveObserver
	TestBudgetCap     int64
	Location          *time.Location
	Now               func() time.Time
	OnSilenced        SilenceObserver
	OnSpendCapReached SpendCapObserver
	Logger            *slog.Logger
}

type Module struct {
	store          *Store
	versionStore   *VersionStore
	service        *Service
	versions       *VersionService
	operations     *Operations
	eraser         *Eraser
	refusalDrafter *RefusalDrafter
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bots module dependencies must not be nil")
	}
	store, err := NewStore(deps.DB, deps.Pepper, deps.Now)
	if err != nil {
		return nil, err
	}
	versionStore, err := NewVersionStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Store:             store,
		SpendLedger:       deps.SpendLedger,
		PairingCleaner:    deps.PairingCleaner,
		Location:          deps.Location,
		Now:               deps.Now,
		OnSilenced:        deps.OnSilenced,
		OnSpendCapReached: deps.OnSpendCapReached,
		Logger:            deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	versions, err := NewVersionService(&VersionServiceDeps{
		Store:         versionStore,
		Knowledge:     deps.Knowledge,
		CachePurger:   deps.CachePurger,
		Personas:      deps.Personas,
		Executor:      deps.TestExecutor,
		Judge:         deps.TestJudge,
		LegacyEval:    deps.LegacyEval,
		Scanner:       deps.Scanner,
		Leader:        deps.Leader,
		OnAutoGoLive:  deps.OnAutoGoLive,
		Now:           deps.Now,
		Logger:        deps.Logger,
		TestBudgetCap: deps.TestBudgetCap,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(versions)
	if err != nil {
		return nil, err
	}
	var drafter *RefusalDrafter
	if deps.Models != nil {
		events := deps.Events
		if events == nil {
			events = turnstore.NewTurnStore(deps.DB)
		}
		drafter, err = NewRefusalDrafter(service, events, deps.Models, deps.Now)
		if err != nil {
			return nil, err
		}
	}
	return &Module{
		store:          store,
		versionStore:   versionStore,
		service:        service,
		versions:       versions,
		operations:     ops,
		eraser:         NewEraser(deps.DB),
		refusalDrafter: drafter,
	}, nil
}

func (m *Module) Store() *Store {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) VersionStore() *VersionStore {
	if m == nil {
		return nil
	}
	return m.versionStore
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
}

func (m *Module) Versions() *VersionService {
	if m == nil {
		return nil
	}
	return m.versions
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) RunVersionRetention(ctx context.Context) error {
	if m == nil || m.versions == nil {
		return errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	return m.versions.RunRetentionLoop(ctx)
}

func (m *Module) Eraser() *Eraser {
	if m == nil {
		return nil
	}
	return m.eraser
}

func (m *Module) RefusalDrafter() *RefusalDrafter {
	if m == nil {
		return nil
	}
	return m.refusalDrafter
}
