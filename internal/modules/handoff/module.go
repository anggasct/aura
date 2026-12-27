package handoff

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type ModuleDeps struct {
	DB               *sql.DB
	Events           EventLister
	EventStore       VisitorEventStore
	Notifiers        []Notifier
	LeaderGate       durable.LeaderGate
	Timeout          time.Duration
	SweepInterval    time.Duration
	Now              func() time.Time
	Deliver          func(ctx context.Context, handoff *Handoff, text string) error
	PersonaAuthor    func(agentID string) string
	ClosedMessage    func(agentID string) string
	TimeoutMessage   func(agentID string) string
	AppendReply      func(ctx context.Context, handoff *Handoff, author, text string, at time.Time) error
	RecordAction     func(ctx context.Context, action string, handoff *Handoff, eventID string, at time.Time) error
	OnTimedOut       func(ctx context.Context, handoff *Handoff)
	OnChanged        func(ctx context.Context)
	OnVisitorMessage func(ctx context.Context, msg *VisitorMessage, handoff *Handoff)
	HasConnectedApp  func(ctx context.Context) bool
	Logger           *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	replies    *SQLiteReplyStore
	gate       *Gate
	service    *Service
	operations *Operations
	sweeper    *Sweeper
	messages   *MessageRecorder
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
	timeout := deps.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	gate, err := NewGateWithOptions(&GateOptions{
		Store:      store,
		Replies:    replies,
		Timeout:    timeout,
		Now:        deps.Now,
		OnTimedOut: deps.OnTimedOut,
	})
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
		OnChanged:     deps.OnChanged,
		Logger:        deps.Logger,
		Now:           deps.Now,
	})
	if err != nil {
		return nil, err
	}
	sweeper, err := NewSweeper(&SweeperDeps{
		Store:          store,
		Replies:        replies,
		LeaderGate:     deps.LeaderGate,
		Interval:       deps.SweepInterval,
		Timeout:        timeout,
		Deliver:        deps.Deliver,
		TimeoutMessage: deps.TimeoutMessage,
		RecordAction:   deps.RecordAction,
		OnTimedOut:     deps.OnTimedOut,
		Now:            deps.Now,
		Logger:         deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	eventStore := deps.EventStore
	if eventStore == nil {
		eventStore = turnstore.NewEventStore(deps.DB)
	}
	messages, err := NewMessageRecorder(&MessageRecorderDeps{
		Events:           eventStore,
		Handoffs:         store,
		OnVisitorMessage: deps.OnVisitorMessage,
		HasConnectedApp:  deps.HasConnectedApp,
		Now:              deps.Now,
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
		sweeper:    sweeper,
		messages:   messages,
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

func (m *Module) Sweeper() *Sweeper {
	if m == nil {
		return nil
	}
	return m.sweeper
}

func (m *Module) Messages() *MessageRecorder {
	if m == nil {
		return nil
	}
	return m.messages
}
