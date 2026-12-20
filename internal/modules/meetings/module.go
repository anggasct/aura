package meetings

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Config        Config
	DB            *sql.DB
	LocalCapture  CaptureProvider
	BotCapture    CaptureProvider
	STTRouter     *STTRouter
	Diarizer      Diarizer
	Synthesizer   Synthesizer
	Calendar      CalendarCorrelator
	Publisher     EventPublisher
	ApprovalGate  ApprovalGate
	Dispatcher    FollowUpDispatcher
	MemoryCleaner MemoryCleaner
	AudioCleaner  AudioArtifactCleaner
	Clock         func() time.Time
	Logger        *slog.Logger
}

type Module struct {
	store   *Store
	service *Service
	ops     *Operations
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil || deps.DB == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "meetings module requires database")
	}
	store, err := NewStore(deps.DB)
	if err != nil {
		return nil, err
	}
	svc, err := NewService(&ServiceOptions{
		Config:        deps.Config,
		Store:         store,
		LocalCapture:  deps.LocalCapture,
		BotCapture:    deps.BotCapture,
		STTRouter:     deps.STTRouter,
		Diarizer:      deps.Diarizer,
		Synthesizer:   deps.Synthesizer,
		Calendar:      deps.Calendar,
		Publisher:     deps.Publisher,
		ApprovalGate:  deps.ApprovalGate,
		Dispatcher:    deps.Dispatcher,
		MemoryCleaner: deps.MemoryCleaner,
		AudioCleaner:  deps.AudioCleaner,
		Clock:         deps.Clock,
		Logger:        deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(svc)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:   store,
		service: svc,
		ops:     ops,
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
	if m == nil || m.ops == nil {
		return nil
	}
	return m.ops.Bindings()
}

func (m *Module) Behaviors() []operation.Behavior {
	if m == nil || m.ops == nil {
		return nil
	}
	return m.ops.Behaviors()
}

func (m *Module) RunRetentionReaper(ctx context.Context) error {
	if m == nil || m.service == nil {
		return newErr(ErrorCodeInvalidArgument, "meetings module is not initialized")
	}
	return m.service.RunRetentionReaper(ctx)
}
