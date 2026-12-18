package attachments

import (
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type ModuleDeps struct {
	DB            *sql.DB
	Artifacts     storage.ArtifactStore
	Events        EventAppender
	Broadcaster   Broadcaster
	WorkspaceRoot string
	Now           func() time.Time
	Logger        *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "attachments module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	events := deps.Events
	if events == nil {
		events = turnstore.NewEventStore(deps.DB)
	}
	service, err := NewService(&ServiceDeps{
		Store:         store,
		Artifacts:     deps.Artifacts,
		Events:        events,
		Broadcaster:   deps.Broadcaster,
		WorkspaceRoot: deps.WorkspaceRoot,
		Now:           deps.Now,
		Logger:        deps.Logger,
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
