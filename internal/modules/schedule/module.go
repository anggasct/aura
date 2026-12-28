package schedule

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/trigger"
)

const DefaultPassInterval = 5 * time.Minute

const automationTestRetention = 7 * 24 * time.Hour

type ModuleDeps struct {
	Config           Config
	DB               *sql.DB
	Turns            TurnRunner
	Notify           Notifier
	Starter          Starter
	PassInterval     time.Duration
	Logger           *slog.Logger
	Observer         Observer
	Trigger          trigger.Evaluator
	TriggerPin       TriggerPinResolver
	HaltGate         HaltGate
	QuietHours       QuietHoursPolicy
	Reminders        ReminderDeliverer
	Changes          AutomationsChangeNotifier
	SavedViewRenewal SavedViewRenewalRunner
	Timezone         TimezoneResolver
	Draft            DraftCompleter
	Vault            *secret.Vault
	SecretSource     secret.Source
	Privacy          PrivacyContextChecker
	ChannelAliases   ChannelAliasResolver
	WorkflowChecker  WorkflowChecker
	Routines         RoutinePort
	WebTools         WebToolsOffered
	Owner            OwnerDestination
	LeaderGate       durable.LeaderGate
	RunOutputs       RunOutputReader
	Now              func() time.Time
}

type Module struct {
	mu           sync.RWMutex
	config       Config
	store        *SQLiteStore
	service      *Service
	runner       *Runner
	starter      Starter
	leaderGate   durable.LeaderGate
	tzResolver   TimezoneResolver
	reminders    ReminderDeliverer
	changes      AutomationsChangeNotifier
	passInterval time.Duration
	logger       *slog.Logger
	operations   *Operations
	now          func() time.Time
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule module deps must not be nil")
	}
	if deps.DB == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule database must not be nil")
	}
	if deps.Turns == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule turn runner must not be nil")
	}
	if deps.Notify == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule notifier must not be nil")
	}
	if deps.Starter == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule starter must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB)
	if err != nil {
		return nil, err
	}
	service, err := NewServiceWithTimezone(store, deps.Timezone, deps.Config.DefaultTimezone)
	if err != nil {
		return nil, err
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	runner, err := NewRunner(&RunnerDeps{
		Jobs:                store,
		Turns:               deps.Turns,
		Notify:              deps.Notify,
		Starter:             deps.Starter,
		Logger:              logger,
		Retention:           time.Duration(deps.Config.OccurrenceRetention),
		Observer:            deps.Observer,
		Trigger:             deps.Trigger,
		LeaderGate:          deps.LeaderGate,
		HaltGate:            deps.HaltGate,
		QuietHours:          deps.QuietHours,
		Reminders:           deps.Reminders,
		Changes:             deps.Changes,
		SavedViewRenewal:    deps.SavedViewRenewal,
		Timezone:            deps.Timezone,
		DefaultTimezone:     deps.Config.DefaultTimezone,
		MaxCostPerRunMicros: deps.Config.EffectiveMaxCostPerRunMicros(),
		Now:                 deps.Now,
	})
	if err != nil {
		return nil, err
	}
	operations, err := NewOperations(&OperationDeps{
		Config:          deps.Config,
		Store:           store,
		Service:         service,
		Starter:         deps.Starter,
		Turns:           deps.Turns,
		WorkflowChecker: deps.WorkflowChecker,
		Routines:        deps.Routines,
		WebTools:        deps.WebTools,
		Owner:           deps.Owner,
		ChannelAliases:  deps.ChannelAliases,
		TriggerPin:      deps.TriggerPin,
		RunOutputs:      deps.RunOutputs,
		Timezone:        deps.Timezone,
		Changes:         deps.Changes,
		Draft:           deps.Draft,
		Vault:           deps.Vault,
		SecretSource:    deps.SecretSource,
		Privacy:         deps.Privacy,
		Now:             deps.Now,
	})
	if err != nil {
		return nil, err
	}
	passInterval := deps.PassInterval
	if passInterval <= 0 {
		passInterval = DefaultPassInterval
	}
	return &Module{
		config:       deps.Config,
		store:        store,
		service:      service,
		runner:       runner,
		starter:      deps.Starter,
		leaderGate:   deps.LeaderGate,
		tzResolver:   deps.Timezone,
		reminders:    deps.Reminders,
		changes:      deps.Changes,
		passInterval: passInterval,
		logger:       logger,
		operations:   operations,
		now: func() time.Time {
			if deps.Now != nil {
				return deps.Now()
			}
			return time.Now().UTC()
		},
	}, nil
}

func (m *Module) ownerTimezone() string {
	if m.tzResolver != nil {
		return strings.TrimSpace(m.tzResolver.OwnerTimezone())
	}
	return ""
}

func (m *Module) defaultTimezone() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config.DefaultTimezone
}

func (m *Module) UpdateConfig(cfg *Config) {
	if cfg == nil {
		return
	}
	copied := *cfg
	m.mu.Lock()
	m.config = copied
	m.mu.Unlock()
	m.operations.UpdateConfig(&copied)
	m.runner.UpdateDefaults(copied.DefaultTimezone, copied.EffectiveMaxCostPerRunMicros())
	m.service.UpdateDefaultTimezone(copied.DefaultTimezone)
}

func (m *Module) RescheduleInheritedTimezoneJobs(ctx context.Context) (int, error) {
	jobs, err := m.store.ListInheritedTimezoneActiveJobs(ctx)
	if err != nil {
		return 0, err
	}
	now := m.now()
	ownerTZ := m.ownerTimezone()
	defaultTZ := m.defaultTimezone()
	rescheduled := 0
	for i := range jobs {
		if err := StartNext(ctx, &NextRequest{
			Starter:         m.starter,
			Job:             &jobs[i],
			After:           now,
			OwnerTimezone:   ownerTZ,
			DefaultTimezone: defaultTZ,
		}); err != nil && !isNoNextFire(err) {
			m.logger.WarnContext(ctx, "reschedule job after timezone change failed", "component", "schedule", "job_id", jobs[i].ID, "error", err)
			continue
		}
		rescheduled++
	}
	return rescheduled, nil
}

func (m *Module) AnswerReminderByOccurrence(ctx context.Context, occurrenceID, answer string) (ReminderAnswerResult, error) {
	occ, found, err := m.store.OccurrenceByID(ctx, "", strings.TrimSpace(occurrenceID))
	if err != nil {
		return ReminderAnswerResult{}, err
	}
	if !found {
		return ReminderAnswerResult{}, Errorf(ErrorCodeJobNotFound, "reminder occurrence not found")
	}
	return m.AnswerReminder(ctx, occ.JobID, occ.ID, answer)
}

func (m *Module) AnswerReminder(ctx context.Context, jobID, occurrenceID, answer string) (ReminderAnswerResult, error) {
	now := m.now()
	res, err := m.store.AnswerReminderOccurrence(ctx, jobID, occurrenceID, answer, now)
	if err != nil {
		return ReminderAnswerResult{}, err
	}
	if answer == AnswerLater && res.SnoozeOccurrence != nil {
		if err := StartFire(ctx, &FireRequest{
			Starter:      m.starter,
			JobID:        res.Job.ID,
			Instant:      res.SnoozeOccurrence.ScheduledForUTC,
			Chain:        false,
			OccurrenceID: res.SnoozeOccurrence.ID,
			SnoozeCount:  res.SnoozeOccurrence.SnoozeCount,
		}); err != nil {
			return res, err
		}
	}
	if m.reminders != nil {
		_ = m.reminders.BroadcastReminderAnswered(ctx, &ReminderAnswerEvent{
			JobID:        res.Job.ID,
			OccurrenceID: res.Occurrence.ID,
			Answer:       res.Occurrence.Answer,
			AnsweredAt:   res.Occurrence.AnsweredAt,
			SnoozeUntil:  res.SnoozeUntil,
		})
		deliveries, listErr := m.store.ListUnclearedReminderDeliveries(ctx, res.Occurrence.ID)
		if listErr == nil && len(deliveries) > 0 {
			outcomeLine := "Done"
			if answer == AnswerLater {
				outcomeLine = "Snoozed for 10 minutes"
			}
			_ = m.reminders.ClearReminderDeliveries(ctx, deliveries, outcomeLine)
			for i := range deliveries {
				_ = m.store.MarkReminderDeliveryCleared(ctx, deliveries[i].ID, now)
			}
		}
	}
	if m.changes != nil {
		m.changes.NotifyAutomationsChanged(ctx, "automations", res.Job.ID)
	}
	return res, nil
}

func (m *Module) CancelRunningTests(ctx context.Context, ownerID string) (int, error) {
	return m.store.CancelRunningAutomationTests(ctx, ownerID, m.now())
}

func (m *Module) Bindings() []operation.Binding {
	return m.operations.Bindings()
}

func (m *Module) ReminderBindings() []operation.Binding {
	return m.operations.ReminderBindings()
}

func (m *Module) AutomationBindings() []operation.Binding {
	return m.operations.AutomationBindings()
}

func (m *Module) Store() *SQLiteStore {
	return m.store
}

func (m *Module) Service() *Service {
	return m.service
}

func (m *Module) Runner() *Runner {
	return m.runner
}

func (m *Module) Handle(ctx context.Context, inv durable.Invocation) error {
	return m.runner.Handle(ctx, inv)
}

func (m *Module) Resume(ctx context.Context) (int, error) {
	if _, err := m.store.CancelAllRunningAutomationTests(ctx, m.now()); err != nil {
		m.logger.WarnContext(ctx, "cancel stale automation tests on resume failed", "component", "schedule", "error", err)
	}
	return StartRuns(ctx, &RunsRequest{
		Starter:         m.starter,
		Store:           m.store,
		Now:             m.now(),
		Reuse:           durable.ReuseEnded,
		LeaderGate:      m.leaderGate,
		OwnerTimezone:   m.ownerTimezone(),
		DefaultTimezone: m.defaultTimezone(),
	})
}

func (m *Module) RunPass(ctx context.Context) {
	ticker := time.NewTicker(m.passInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := m.now()
			if _, err := StartRuns(ctx, &RunsRequest{
				Starter:         m.starter,
				Store:           m.store,
				Now:             now,
				LeaderGate:      m.leaderGate,
				OwnerTimezone:   m.ownerTimezone(),
				DefaultTimezone: m.defaultTimezone(),
			}); err != nil && ctx.Err() == nil {
				m.logger.WarnContext(ctx, "schedule pass failed", "component", "schedule", "error", err)
			}
			_, _ = m.store.PruneAutomationTests(ctx, now.Add(-automationTestRetention), pruneBatchLimit)
		}
	}
}
