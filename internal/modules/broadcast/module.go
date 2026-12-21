package broadcast

import (
	"context"
	"database/sql"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Config          Config
	DB              *sql.DB
	Senders         map[string]Sender
	Runtime         durable.Runtime
	Clock           durable.Clock
	Effects         func() (EffectReconciler, error)
	EffectProviders func() (map[string]effect.Provider, error)
	Logger          *slog.Logger
	Observer        Observer
}

type Module struct {
	store       *SQLiteStore
	runner      *Runner
	broadcaster *Broadcaster
	runtime     durable.Runtime
	operations  *Operations
}

type mapChannelRegistry struct {
	registered map[string]bool
}

func (r *mapChannelRegistry) Registered(source string) bool {
	return r.registered[source]
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast module deps must not be nil")
	}
	if deps.DB == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast database must not be nil")
	}
	if deps.Runtime == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast durable runtime must not be nil")
	}
	if strings.TrimSpace(deps.Config.Timezone) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast timezone must not be empty")
	}
	location, err := time.LoadLocation(deps.Config.Timezone)
	if err != nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast timezone is not a valid IANA name")
	}
	startMin, err := ParseHourMinute(deps.Config.QuietHours.Start)
	if err != nil {
		return nil, err
	}
	endMin, err := ParseHourMinute(deps.Config.QuietHours.End)
	if err != nil {
		return nil, err
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	senders := maps.Clone(deps.Senders)
	registered := make(map[string]bool, len(senders))
	for source, sender := range senders {
		if sender != nil {
			registered[source] = true
		}
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	rt := deps.Runtime
	starter := func(ctx context.Context, itemID string) error {
		return StartItemRun(ctx, rt, itemID)
	}
	runner, err := NewRunner(&RunnerDeps{
		Items:   store,
		Routes:  deps.Config.Destinations,
		Senders: senders,
		Policy: RunPolicy{
			MaxAttempts:    deps.Config.MaxAttempts,
			MaxDeliveryAge: time.Duration(deps.Config.MaxDeliveryAge),
			DispatchGap:    time.Duration(deps.Config.MinDispatchGap),
			Fallback:       deps.Config.Fallback,
			MaxDigestItems: deps.Config.MaxDigestItems,
			MaxDigestBytes: deps.Config.MaxDigestBytes,
		},
		Starter:  starter,
		Clock:    deps.Clock,
		Logger:   logger,
		Observer: deps.Observer,
	})
	if err != nil {
		return nil, err
	}
	broadcaster, err := NewBroadcaster(
		Policy{
			Destinations:     deps.Config.Destinations,
			OwnerDestination: deps.Config.OwnerDestination,
			Quiet: QuietConfig{
				Enabled:  deps.Config.QuietHours.Enabled,
				Location: location,
				StartMin: startMin,
				EndMin:   endMin,
			},
			MaxDigestItems: deps.Config.MaxDigestItems,
			MaxDigestBytes: deps.Config.MaxDigestBytes,
		},
		&mapChannelRegistry{registered: registered},
		store,
		starter,
		deps.Observer,
	)
	if err != nil {
		return nil, err
	}
	operations, err := NewOperations(&OperationDeps{
		Config:          deps.Config,
		Store:           store,
		Broadcaster:     broadcaster,
		Runtime:         rt,
		Clock:           deps.Clock,
		Effects:         deps.Effects,
		EffectProviders: deps.EffectProviders,
		Logger:          logger,
		Observer:        deps.Observer,
	})
	if err != nil {
		return nil, err
	}
	return &Module{
		store:       store,
		runner:      runner,
		broadcaster: broadcaster,
		runtime:     rt,
		operations:  operations,
	}, nil
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Store() *SQLiteStore {
	return m.store
}

func (m *Module) Runner() *Runner {
	return m.runner
}

func (m *Module) Broadcaster() *Broadcaster {
	return m.broadcaster
}

func (m *Module) ApplyConfig(cfg *Config) error {
	if m == nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast module must not be nil")
	}
	if cfg == nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast config must not be nil")
	}
	locName := strings.TrimSpace(cfg.Timezone)
	if locName == "" {
		locName = "UTC"
	}
	location, err := time.LoadLocation(locName)
	if err != nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast timezone is not a valid IANA name")
	}
	startMin, err := ParseHourMinute(cfg.QuietHours.Start)
	if err != nil {
		return err
	}
	endMin, err := ParseHourMinute(cfg.QuietHours.End)
	if err != nil {
		return err
	}
	bcPolicy, err := normalizePolicy(Policy{
		Destinations:     cfg.Destinations,
		OwnerDestination: cfg.OwnerDestination,
		Quiet: QuietConfig{
			Enabled:  cfg.QuietHours.Enabled,
			Location: location,
			StartMin: startMin,
			EndMin:   endMin,
		},
		MaxDigestItems: cfg.MaxDigestItems,
		MaxDigestBytes: cfg.MaxDigestBytes,
	})
	if err != nil {
		return err
	}
	runPol, err := normalizeRunnerPolicy(cfg.Destinations, &RunPolicy{
		MaxAttempts:    cfg.MaxAttempts,
		MaxDeliveryAge: time.Duration(cfg.MaxDeliveryAge),
		DispatchGap:    time.Duration(cfg.MinDispatchGap),
		Fallback:       cfg.Fallback,
		MaxDigestItems: cfg.MaxDigestItems,
		MaxDigestBytes: cfg.MaxDigestBytes,
	})
	if err != nil {
		return err
	}
	if m.broadcaster != nil {
		m.broadcaster.policy.Store(bcPolicy)
	}
	if m.runner != nil {
		m.runner.policy.Store(runPol)
	}
	if m.operations != nil {
		m.operations.ApplyConfig(cfg)
	}
	return nil
}

func (m *Module) Handle(ctx context.Context, inv durable.Invocation) error {
	return m.runner.Handle(ctx, inv)
}

func (m *Module) Resume(ctx context.Context) (int, error) {
	return ResumeActive(ctx, m.runtime, m.store)
}
