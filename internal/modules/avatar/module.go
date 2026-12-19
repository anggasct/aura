package avatar

import (
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	DB          *sql.DB
	DeviceKeys  DeviceKeyLookup
	Broadcaster ProfileBroadcaster
	Now         func() time.Time
	Logger      *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "avatar module deps must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Store:       store,
		DeviceKeys:  deps.DeviceKeys,
		Broadcaster: deps.Broadcaster,
		Now:         deps.Now,
		Logger:      deps.Logger,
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
