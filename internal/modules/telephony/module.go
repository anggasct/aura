package telephony

import (
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/operation"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/usage"
)

type ModuleDeps struct {
	DB               *sql.DB
	Config           Config
	Provider         platformtelephony.TelephonyProviderPort
	RealtimePort     multimodal.RealtimeMultimodalPort
	OwnerTalkOpener  OwnerTalkOpener
	PushDispatcher   PushDispatcher
	FallbackNotifier FallbackNotifier
	QuietHours       QuietHoursChecker
	ConstitutionGate ConstitutionGate
	TaintRecorder    SessionTaintRecorder
	AuditLogger      AuditLogger
	Synthesizer      SpeechSynthesizer
	RecordingSink    RecordingSink
	EffectExecutor   EffectExecutor
	UsageLedger      *usage.Ledger
	MicrosPerSecond  int64
	Now              func() time.Time
	Logger           *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "telephony module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Store:            store,
		Config:           deps.Config,
		Provider:         deps.Provider,
		RealtimePort:     deps.RealtimePort,
		OwnerTalkOpener:  deps.OwnerTalkOpener,
		PushDispatcher:   deps.PushDispatcher,
		FallbackNotifier: deps.FallbackNotifier,
		QuietHours:       deps.QuietHours,
		ConstitutionGate: deps.ConstitutionGate,
		TaintRecorder:    deps.TaintRecorder,
		AuditLogger:      deps.AuditLogger,
		Synthesizer:      deps.Synthesizer,
		RecordingSink:    deps.RecordingSink,
		EffectExecutor:   deps.EffectExecutor,
		UsageLedger:      deps.UsageLedger,
		MicrosPerSecond:  deps.MicrosPerSecond,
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

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Close() {
	if m == nil || m.service == nil {
		return
	}
	m.service.CloseAll()
}
