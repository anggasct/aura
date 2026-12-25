package child

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type ModuleDeps struct {
	DB                *sql.DB
	Config            *Config
	Sessions          SessionStore
	Events            EventStore
	Turns             TurnRunner
	Runtime           durable.Runtime
	Launcher          Launcher
	Signaler          Signaler
	Bus               *SettlementBus
	TaintReader       TaintReader
	AgentTools        AgentToolResolver
	ExtraChildTools   []string
	Vault             *secret.Vault
	WakeupAdmit       ParentTurnAdmitter
	Logger            *slog.Logger
	Prices            *aurausage.PriceRegistry
	Currency          string
	Personas          PersonaKnowledge
	Now               func() time.Time
	ModelName         string
	ResolveModel      func(agentID string) (definitionID, modelName string)
	Worktrees         *WorktreeManager
	Checkpoints       *workspace.CheckpointManager
	Tracker           *workspace.Tracker
	MergeGuard        MergeGuard
	PrivacyGuard      PrivacyGuard
	Unconfined        UnconfinedFunc
	ExposeDirectTools *bool
}

type Module struct {
	store       *SQLiteStore
	registry    *StoreRegistry
	runner      *SessionRunner
	handler     *Handler
	operations  *Operations
	tools       toolbroker.ToolProvider
	messages    *MessageService
	cancel      *CancelService
	canceller   Canceller
	outbox      *OutboxSweeper
	bus         *SettlementBus
	activityBus *ActivityBus
	cfg         *Config
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.DB == nil {
		return nil, errNilArgument("db")
	}
	if deps.Sessions == nil {
		return nil, errNilArgument("sessions")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	registry, err := NewStoreRegistry(store, deps.Sessions, WithConfig(cfg))
	if err != nil {
		return nil, err
	}
	runs, err := NewStoreHandlerRuns(store)
	if err != nil {
		return nil, err
	}
	events := deps.Events
	if events == nil {
		events = turnstore.NewEventStore(deps.DB)
	}
	activityBus := NewActivityBus()
	runner, err := NewSessionRunner(&SessionRunnerDeps{
		Store:        store,
		Sessions:     deps.Sessions,
		Events:       events,
		Turns:        deps.Turns,
		Prices:       deps.Prices,
		Currency:     deps.Currency,
		Personas:     deps.Personas,
		ModelName:    deps.ModelName,
		ResolveModel: deps.ResolveModel,
		OnProgress: func(childID, focusTool string, tokensUsed, costMicros int64) {
			activityBus.Publish(ActivityEvent{
				ChildID:    childID,
				FocusTool:  focusTool,
				TokensUsed: tokensUsed,
				CostMicros: costMicros,
				Progress:   true,
			})
		},
	})
	if err != nil {
		return nil, err
	}
	signaler := deps.Signaler
	if signaler == nil && deps.Runtime != nil {
		signaler, err = NewRuntimeSignaler(deps.Runtime)
		if err != nil {
			return nil, err
		}
	}
	launcher := deps.Launcher
	if launcher == nil && deps.Runtime != nil {
		launcher, err = AdaptRuntime(deps.Runtime)
		if err != nil {
			return nil, err
		}
	}
	taintReader := deps.TaintReader
	if taintReader == nil {
		taintReader = turnstore.NewTaintReader(deps.DB)
	}
	outbox, err := NewOutboxSweeper(deps.DB, deps.WakeupAdmit, deps.Logger, deps.Now)
	if err != nil {
		return nil, err
	}
	bus := deps.Bus
	if bus == nil {
		bus = NewSettlementBus()
	}
	handler, err := NewHandler(&HandlerDeps{
		Runs:        runs,
		Exec:        runner,
		Signaler:    signaler,
		Launcher:    launcher,
		TaintReader: taintReader,
		Vault:       deps.Vault,
		Logger:      deps.Logger,
		OnSettle: func(childID string, _ int, _ string) {
			bus.Notify(childID)
		},
		OnStateChange: func(childID, state string) {
			activityBus.Publish(ActivityEvent{
				ChildID: childID,
				State:   state,
			})
		},
		OnOutbox: outbox.Nudge,
	})
	if err != nil {
		return nil, err
	}
	var canceller Canceller
	if deps.Runtime != nil {
		canceller, err = NewDurableCanceller(deps.Runtime)
		if err != nil {
			return nil, err
		}
	}
	var cancelSvc *CancelService
	if canceller != nil {
		cancelSvc, err = NewCancelServiceWithActivity(registry, canceller, activityBus)
		if err != nil {
			return nil, err
		}
	}
	operations, err := NewOperations(&OperationDeps{
		Store:               store,
		Harvests:            store,
		Sessions:            deps.Sessions,
		Registry:            registry,
		Runs:                canceller,
		ActivityBus:         activityBus,
		Checkpoints:         deps.Checkpoints,
		Tracker:             deps.Tracker,
		Vault:               deps.Vault,
		MergeGuard:          deps.MergeGuard,
		PrivacyGuard:        deps.PrivacyGuard,
		LatestEventSequence: turnstore.NewEventStore(deps.DB).LastSequence,
		Logger:              deps.Logger,
		Now:                 deps.Now,
	})
	if err != nil {
		return nil, err
	}
	messages, err := NewMessageService(&MessageServiceDeps{
		Store:     store,
		Launcher:  launcher,
		Canceller: canceller,
		Events:    events,
		Config:    cfg,
		Now:       deps.Now,
	})
	if err != nil {
		return nil, err
	}
	var toolProv toolbroker.ToolProvider
	exposeDirectTools := deps.ExposeDirectTools == nil || *deps.ExposeDirectTools
	if launcher != nil && cfg.Enabled && exposeDirectTools {
		toolProv, err = NewToolProvider(&ToolProviderDeps{
			Store:           store,
			Registry:        registry,
			Launcher:        launcher,
			Messages:        messages,
			Config:          cfg,
			Bus:             bus,
			TaintReader:     taintReader,
			AgentTools:      deps.AgentTools,
			ExtraChildTools: deps.ExtraChildTools,
			Vault:           deps.Vault,
			Logger:          deps.Logger,
			Now:             deps.Now,
			Worktrees:       deps.Worktrees,
			Unconfined:      deps.Unconfined,
		})
		if err != nil {
			return nil, err
		}
	}
	return &Module{
		store:       store,
		registry:    registry,
		runner:      runner,
		handler:     handler,
		operations:  operations,
		tools:       toolProv,
		messages:    messages,
		cancel:      cancelSvc,
		canceller:   canceller,
		outbox:      outbox,
		bus:         bus,
		activityBus: activityBus,
		cfg:         cfg,
	}, nil
}

func (m *Module) ActivityBus() *ActivityBus {
	if m == nil {
		return nil
	}
	return m.activityBus
}

func (m *Module) BindTurns(turns TurnRunner) error {
	if m == nil || m.runner == nil {
		return errNilArgument("module")
	}
	if turns == nil {
		return errNilArgument("turns")
	}
	m.runner.BindTurns(turns)
	return nil
}

func (m *Module) BindParentWakeup(admitter ParentTurnAdmitter) {
	if m == nil || m.outbox == nil {
		return
	}
	m.outbox.BindAdmitter(admitter)
}

func (m *Module) OutboxRunner() func(context.Context) {
	if m == nil || m.outbox == nil || (m.cfg != nil && !m.cfg.Enabled) {
		return nil
	}
	return m.outbox.Run
}

func (m *Module) Outbox() *OutboxSweeper {
	if m == nil {
		return nil
	}
	return m.outbox
}

func (m *Module) Messages() *MessageService {
	if m == nil {
		return nil
	}
	return m.messages
}

func (m *Module) WaitForMessage(ctx context.Context, outcome *MessageOutcome, deadline time.Time) (Run, bool, error) {
	if m == nil || m.store == nil {
		return Run{}, false, errNilArgument("module")
	}
	if outcome == nil {
		return Run{}, false, errNilArgument("outcome")
	}
	var (
		run      Run
		timedOut bool
		err      error
	)
	if outcome.DeliveredMode == DeliveredModeQueuedFollowup {
		run, timedOut, err = waitForQueuedMessage(ctx, m.store, m.bus, outcome.ChildID, outcome.MessageID, deadline, time.Now)
	} else {
		run, timedOut, err = waitForChildGeneration(ctx, m.store, m.bus, outcome.ChildID, max(outcome.Generation, 1), deadline, time.Now)
	}
	if err != nil {
		return Run{}, false, err
	}
	if isTerminalState(run.State) {
		_ = m.store.MarkOutboxDelivered(ctx, run.ID, max(run.Generation, 1), time.Now().UTC())
	}
	return run, timedOut, nil
}

func (m *Module) CancelTree(ctx context.Context, parentSessionID string, now time.Time, leaveBackground bool) (map[string]string, error) {
	if m == nil {
		return nil, errNilArgument("module")
	}
	if m.cancel == nil {
		return map[string]string{}, nil
	}
	return m.cancel.CancelTree(ctx, parentSessionID, now, leaveBackground)
}

func (m *Module) CancelByParentTurn(ctx context.Context, parentSessionID, parentTurnID string, now time.Time) ([]CancelTarget, error) {
	if m == nil || m.store == nil {
		return nil, errNilArgument("module")
	}
	drainCtx := ctx
	if ctx.Err() != nil {
		drainCtx = context.WithoutCancel(ctx)
	}
	var targets []CancelTarget
	err := m.store.RunInTx(drainCtx, func(txCtx context.Context) error {
		var txErr error
		targets, txErr = m.store.PrepareCancelByParent(txCtx, parentSessionID, parentTurnID, now)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	for i := range targets {
		if m.canceller != nil && targets[i].DurableKey != "" {
			_ = m.canceller.CancelRun(drainCtx, targets[i].DurableKey)
		}
		if m.bus != nil {
			m.bus.Notify(targets[i].ChildID)
		}
	}
	return targets, nil
}

func (m *Module) CancelDurable(ctx context.Context, durableKey string) error {
	if m == nil {
		return errNilArgument("module")
	}
	if m.canceller == nil || durableKey == "" {
		return nil
	}
	return m.canceller.CancelRun(ctx, durableKey)
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.tools == nil || (m.cfg != nil && !m.cfg.Enabled) {
		return nil
	}
	return m.tools.Tools()
}

func (m *Module) Bus() *SettlementBus {
	if m == nil {
		return nil
	}
	return m.bus
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Registry() *StoreRegistry {
	if m == nil {
		return nil
	}
	return m.registry
}

func (m *Module) Handler() *Handler {
	if m == nil {
		return nil
	}
	return m.handler
}

func (m *Module) Handle(ctx context.Context, inv durable.Invocation) error {
	if m == nil || m.handler == nil {
		return errNilArgument("module")
	}
	return m.handler.HandleDurable(ctx, inv, time.Now)
}

func (m *Module) Register(registrar durable.HandlerRegistrar) error {
	if m == nil {
		return errNilArgument("module")
	}
	if registrar == nil {
		return errNilArgument("registrar")
	}
	registrar.RegisterHandler(HandlerName, m.Handle)
	return nil
}
