package meetings

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Config             Config
	ConfigGetter       func() Config
	DB                 *sql.DB
	LocalCapture       CaptureProvider
	BotCapture         CaptureProvider
	STTRouter          *STTRouter
	Diarizer           Diarizer
	Synthesizer        Synthesizer
	Calendar           CalendarCorrelator
	Publisher          EventPublisher
	ApprovalGate       ApprovalGate
	Dispatcher         FollowUpDispatcher
	MemoryCleaner      MemoryCleaner
	UsageLogAnonymizer UsageLogAnonymizer
	ExpiryNotifier     ExpiryNotifier
	Listeners          ListenerLister
	ProviderMeta       ProviderMetaReader
	DurableStarter     DurableStarter
	AudioCleaner       AudioArtifactCleaner
	Clock              func() time.Time
	Logger             *slog.Logger
}

type Module struct {
	store     *Store
	service   *Service
	ops       *Operations
	sttRouter *STTRouter
	synth     Synthesizer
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
		Config:             deps.Config,
		ConfigGetter:       deps.ConfigGetter,
		Store:              store,
		LocalCapture:       deps.LocalCapture,
		BotCapture:         deps.BotCapture,
		STTRouter:          deps.STTRouter,
		Diarizer:           deps.Diarizer,
		Synthesizer:        deps.Synthesizer,
		Calendar:           deps.Calendar,
		Publisher:          deps.Publisher,
		ApprovalGate:       deps.ApprovalGate,
		Dispatcher:         deps.Dispatcher,
		MemoryCleaner:      deps.MemoryCleaner,
		UsageLogAnonymizer: deps.UsageLogAnonymizer,
		ExpiryNotifier:     deps.ExpiryNotifier,
		Listeners:          deps.Listeners,
		ProviderMeta:       deps.ProviderMeta,
		DurableStarter:     deps.DurableStarter,
		AudioCleaner:       deps.AudioCleaner,
		Clock:              deps.Clock,
		Logger:             deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(svc)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:     store,
		service:   svc,
		ops:       ops,
		sttRouter: deps.STTRouter,
		synth:     deps.Synthesizer,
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

func (m *Module) STTRouter() *STTRouter {
	if m == nil {
		return nil
	}
	return m.sttRouter
}

func (m *Module) ApplyConfig(cfg *Config) {
	if m == nil || m.service == nil || cfg == nil {
		return
	}
	m.service.ApplyConfig(cfg)
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.ops == nil {
		return nil
	}
	return m.ops.Bindings()
}

func (m *Module) Behaviors() []operation.Behavior {
	return m.ops.Behaviors()
}

func (m *Module) ApplyPrivacyMode(mode string) {
	if m == nil || m.synth == nil {
		return
	}
	if configurable, ok := m.synth.(interface{ ApplyDefaultPrivacyMode(string) }); ok {
		configurable.ApplyDefaultPrivacyMode(mode)
	}
}

func (m *Module) HandleSynthesis(ctx context.Context, inv durable.Invocation) error {
	if m == nil || m.service == nil {
		return newErr(ErrorCodeInvalidArgument, "meetings module is not initialized")
	}
	return m.service.HandleSynthesis(ctx, inv)
}

func (m *Module) HandleFollowUpDispatch(ctx context.Context, inv durable.Invocation) error {
	if m == nil || m.service == nil {
		return newErr(ErrorCodeInvalidArgument, "meetings module is not initialized")
	}
	return m.service.HandleFollowUpDispatch(ctx, inv)
}

func (m *Module) RehydrateOnStartup(ctx context.Context) (activeCount, synthCount int, err error) {
	if m == nil || m.service == nil {
		return 0, 0, newErr(ErrorCodeInvalidArgument, "meetings module is not initialized")
	}
	return m.service.RehydrateOnStartup(ctx)
}

func (m *Module) RunRetentionReaper(ctx context.Context) error {
	if m == nil || m.service == nil {
		return newErr(ErrorCodeInvalidArgument, "meetings module is not initialized")
	}
	return m.service.RunRetentionReaper(ctx)
}

func (m *Module) RunWatchdog(ctx context.Context) error {
	if m == nil || m.service == nil {
		return newErr(ErrorCodeInvalidArgument, "meetings module is not initialized")
	}
	return m.service.RunWatchdog(ctx)
}
