package bots

import (
	"database/sql"
	"log/slog"
	"time"

	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type ModuleDeps struct {
	DB                *sql.DB
	Pepper            BlockPepperProvider
	SpendLedger       SpendLedger
	PairingCleaner    PairingCleaner
	Events            EventLister
	Models            RefusalModelResolver
	Location          *time.Location
	Now               func() time.Time
	OnSilenced        SilenceObserver
	OnSpendCapReached SpendCapObserver
	Logger            *slog.Logger
}

type Module struct {
	store          *Store
	service        *Service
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
		service:        service,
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

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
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
