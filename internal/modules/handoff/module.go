package handoff

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type ModuleDeps struct {
	DB            *sql.DB
	Events        EventLister
	Notifiers     []Notifier
	Timeout       time.Duration
	Now           func() time.Time
	Deliver       func(ctx context.Context, handoff *Handoff, text string) error
	PersonaAuthor func(agentID string) string
	ClosedMessage func(agentID string) string
	AppendReply   func(ctx context.Context, handoff *Handoff, author, text string, at time.Time) error
	RecordAction  func(ctx context.Context, action string, handoff *Handoff, eventID string, at time.Time) error
	Logger        *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	replies    *SQLiteReplyStore
	gate       *Gate
	service    *Service
	operations *Operations
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "handoff module dependencies must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	events := deps.Events
	if events == nil {
		events = turnstore.NewTurnStore(deps.DB)
	}
	replies, err := NewReplyStore(events)
	if err != nil {
		return nil, err
	}
	gate, err := NewGate(store, deps.Timeout, deps.Now)
	if err != nil {
		return nil, err
	}
	service, err := NewService(store, deps.Notifiers, deps.Now)
	if err != nil {
		return nil, err
	}
	operations, err := NewOperations(&OperationDeps{
		Store:         store,
		Deliver:       deps.Deliver,
		PersonaAuthor: deps.PersonaAuthor,
		ClosedMessage: deps.ClosedMessage,
		AppendReply:   deps.AppendReply,
		RecordAction:  deps.RecordAction,
		Logger:        deps.Logger,
		Now:           deps.Now,
	})
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		replies:    replies,
		gate:       gate,
		service:    service,
		operations: operations,
	}, nil
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.service == nil {
		return nil
	}
	return []toolbroker.ToolRegistration{ToolRegistration(m.service)}
}

func (m *Module) Store() Store {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Replies() ReplyStore {
	if m == nil {
		return nil
	}
	return m.replies
}

func (m *Module) Gate() *Gate {
	if m == nil {
		return nil
	}
	return m.gate
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
}
