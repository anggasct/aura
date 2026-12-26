package talk

import (
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/usage"
)

type ModuleDeps struct {
	DB                *sql.DB
	Config            Config
	SpeechConfig      speech.Config
	STT               speech.SpeechToTextPort
	TTS               speech.TextToSpeechPort
	RealtimePort      multimodal.RealtimeMultimodalPort
	RealtimePorts     map[string]multimodal.RealtimeMultimodalPort
	ToolExecutor      ToolExecutor
	TaintRecorder     SessionTaintRecorder
	UsageLedger       *usage.Ledger
	ModelDefinitionID string
	Turns             TurnSubmitter
	Hub               HubSubscriber
	ActivityPublisher ActivityPublisher
	OnBargeIn         func(talkID, sessionID string)
	HaltGate          HaltGate
	Now               func() time.Time
	Logger            *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	manager    *Manager
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "talk module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	manager, err := NewManager(&ManagerDeps{
		Store:             store,
		Config:            deps.Config,
		SpeechConfig:      deps.SpeechConfig,
		STT:               deps.STT,
		TTS:               deps.TTS,
		RealtimePort:      deps.RealtimePort,
		RealtimePorts:     deps.RealtimePorts,
		ToolExecutor:      deps.ToolExecutor,
		TaintRecorder:     deps.TaintRecorder,
		UsageLedger:       deps.UsageLedger,
		ModelDefinitionID: deps.ModelDefinitionID,
		Turns:             deps.Turns,
		Hub:               deps.Hub,
		ActivityPublisher: deps.ActivityPublisher,
		OnBargeIn:         deps.OnBargeIn,
		HaltGate:          deps.HaltGate,
		Now:               deps.Now,
		Logger:            deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(manager)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		manager:    manager,
		operations: ops,
	}, nil
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Manager() *Manager {
	if m == nil {
		return nil
	}
	return m.manager
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Close() {
	if m == nil || m.manager == nil {
		return
	}
	m.manager.CloseAll()
}
