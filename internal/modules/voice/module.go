package voice

import (
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/speech"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
)

type ModuleDeps struct {
	Config            speech.Config
	DB                *sql.DB
	Intake            *speech.Intake
	STT               speech.SpeechToTextPort
	TTS               speech.TextToSpeechPort
	LiveVoice         LiveVoiceController
	VoiceNativeStatus string
	TempDir           string
	Now               func() time.Time
	Logger            *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	operations *Operations
}

var (
	_ operation.Provider         = (*Module)(nil)
	_ operation.BehaviorProvider = (*Module)(nil)
)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "voice module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Config:            deps.Config,
		Store:             store,
		Intake:            deps.Intake,
		STT:               deps.STT,
		TTS:               deps.TTS,
		LiveVoice:         deps.LiveVoice,
		VoiceNativeStatus: deps.VoiceNativeStatus,
		TempDir:           deps.TempDir,
		Now:               deps.Now,
		Logger:            deps.Logger,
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

func (m *Module) SpeechReplySynthesizer() runtimeengine.SpeechReplySynthesizer {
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
	if m == nil {
		return nil
	}
	return Behaviors()
}
