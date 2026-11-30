package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

type fakeCronEngine struct {
	mu      sync.Mutex
	calls   []*turn.TurnRequest
	batches [][]turn.Event
	errs    []error
}

func (f *fakeCronEngine) Run(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	var batch []turn.Event
	var err error
	if len(f.batches) > 0 {
		batch = f.batches[0]
		f.batches = f.batches[1:]
	}
	if len(f.errs) > 0 {
		err = f.errs[0]
		f.errs = f.errs[1:]
	}
	return func(yield func(turn.Event, error) bool) {
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		for i := range batch {
			if !yield(batch[i], nil) {
				return
			}
		}
	}
}

func cronTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return sqlitetest.OpenMigrated(t, Schemas()...)
}

func cronCompletedBatch(turnID, text string) []turn.Event {
	return []turn.Event{
		{Kind: turn.EventKindTurnAccepted, TurnID: turnID},
		{Kind: "message.completed", TurnID: turnID, Payload: json.RawMessage(`{"text":"` + text + `"}`)},
		{Kind: turn.EventKindTurnCompleted, TurnID: turnID},
	}
}

func TestEngineTurnRunnerRendersTerminalText(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	engine := &fakeCronEngine{batches: [][]turn.Event{cronCompletedBatch("turn-1", "nightly done")}}
	runner := &engineTurnRunner{engine: engine, sessions: turnstore.NewSessionService(db)}
	result, err := runner.RunTurn(t.Context(), &schedule.TurnRequest{
		SessionID: "cron:job-1", PrincipalID: "cron", Origin: "schedule",
		Prompt: "summarize", IdempotencyKey: "cron:job-1:20260912T210000",
	})
	if err != nil {
		t.Fatalf("RunTurn(): %v", err)
	}
	if !result.Succeeded || result.TurnID != "turn-1" || result.Text != "nightly done" {
		t.Errorf("result = %+v", result)
	}
	if _, err := turnstore.NewSessionService(db).Get(t.Context(), "cron:job-1"); err != nil {
		t.Errorf("cron session not ensured: %v", err)
	}
	call := engine.calls[0]
	if call.IdempotencyKey != "cron:job-1:20260912T210000" || string(call.Origin) != "schedule" {
		t.Errorf("turn request = %+v", call)
	}
}

func TestEngineTurnRunnerFailedAndTruncated(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	engine := &fakeCronEngine{batches: [][]turn.Event{
		{
			{Kind: turn.EventKindTurnAccepted, TurnID: "turn-9"},
			{Kind: turn.EventKindTurnFailed, TurnID: "turn-9"},
		},
	}}
	runner := &engineTurnRunner{engine: engine, sessions: turnstore.NewSessionService(db)}
	result, err := runner.RunTurn(t.Context(), &schedule.TurnRequest{
		SessionID: "cron:job-9", PrincipalID: "cron", Origin: "schedule",
		Prompt: "summarize", IdempotencyKey: "key-9",
	})
	if err != nil {
		t.Fatalf("RunTurn(): %v", err)
	}
	if result.Succeeded || result.TurnID != "turn-9" {
		t.Errorf("failed result = %+v", result)
	}

	starved := &fakeCronEngine{batches: [][]turn.Event{
		{{Kind: turn.EventKindTurnAccepted, TurnID: "turn-8"}},
	}}
	starvedRunner := &engineTurnRunner{engine: starved, sessions: turnstore.NewSessionService(db)}
	if _, err := starvedRunner.RunTurn(t.Context(), &schedule.TurnRequest{
		SessionID: "cron:job-8", PrincipalID: "cron", Origin: "schedule",
		Prompt: "summarize", IdempotencyKey: "key-8",
	}); err == nil {
		t.Error("truncated stream accepted")
	}
}

func TestEngineTurnRunnerMapsOverload(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	engine := &fakeCronEngine{errs: []error{fault.New(turn.ErrorCodeRuntimeOverloaded, "full")}}
	runner := &engineTurnRunner{engine: engine, sessions: turnstore.NewSessionService(db)}
	_, err := runner.RunTurn(t.Context(), &schedule.TurnRequest{
		SessionID: "cron:job-1", PrincipalID: "cron", Origin: "schedule",
		Prompt: "summarize", IdempotencyKey: "key-1",
	})
	if err == nil {
		t.Fatal("overload swallowed")
	}
	if code, ok := fault.CodeOf[schedule.ErrorCode](err); !ok || code != schedule.ErrorCodeRuntimeOverloaded {
		t.Errorf("overload code = %v, %v", code, ok)
	}
	if _, err := runner.RunTurn(t.Context(), nil); err == nil {
		t.Error("nil request accepted")
	}
}

type testChannelRegistry map[string]bool

func (r testChannelRegistry) Registered(source string) bool {
	return r[source]
}

func testCronBroadcaster(t *testing.T, db *sql.DB, started *[]string) *broadcast.Broadcaster {
	t.Helper()
	items, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast.NewSQLiteStore(): %v", err)
	}
	broadcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   map[string]string{"default": "discord:owner"},
			MaxDigestItems: 20, MaxDigestBytes: 12000,
		},
		testChannelRegistry{"discord": true},
		items,
		func(_ context.Context, itemID string) error {
			*started = append(*started, itemID)
			return nil
		},
		nil,
	)
	if err != nil {
		t.Fatalf("broadcast.NewBroadcaster(): %v", err)
	}
	return broadcaster
}

func TestCronNotifierSubmitsBroadcast(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	var started []string
	notifier := &cronNotifier{broadcaster: testCronBroadcaster(t, db, &started)}
	if err := notifier.Notify(t.Context(), &schedule.NotifyRequest{
		Producer: "cron", Key: "cron:occ-1", Priority: "info",
		DestinationAlias: "default", Text: "all quiet",
	}); err != nil {
		t.Fatalf("Notify(): %v", err)
	}
	if len(started) != 1 {
		t.Fatalf("broadcast runs started = %v", started)
	}
	store, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast.NewSQLiteStore(): %v", err)
	}
	items, err := store.ListItems(t.Context(), nil, 10)
	if err != nil {
		t.Fatalf("ListItems(): %v", err)
	}
	if len(items) != 1 || items[0].State != "scheduled" {
		t.Errorf("broadcast rows = %+v", items)
	}
	if err := notifier.Notify(t.Context(), nil); err == nil {
		t.Error("nil notify accepted")
	}
	if err := (&cronNotifier{}).Notify(t.Context(), &schedule.NotifyRequest{}); err == nil {
		t.Error("unwired notifier accepted")
	}
}

func TestScheduleStoreAdapterRoundTrip(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	jobs, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	now := time.Now().UTC()
	if err := jobs.InsertJob(t.Context(), &schedule.Job{
		ID: "job-1", Name: "n", CronExpression: "* * * * *", Timezone: "UTC",
		Prompt: "p", Context: schedule.ContextFull, OriginChannel: "discord", OriginDestination: "default",
		OverlapPolicy: "skip", State: "active", Version: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("InsertJob(): %v", err)
	}
	job, found, err := jobs.Job(t.Context(), "job-1")
	if err != nil || !found || job.Name != "n" {
		t.Errorf("Job() = %+v, %v, %v", job.ID, found, err)
	}
	if _, found, err := jobs.Job(t.Context(), "missing"); err != nil || found {
		t.Errorf("missing Job() = %v, %v", found, err)
	}
}

func TestBuildScheduleRunnerSmoke(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	var started []string
	mod, err := schedule.New(&schedule.ModuleDeps{
		Config:  schedule.Default(),
		DB:      db,
		Turns:   &engineTurnRunner{engine: &fakeCronEngine{}, sessions: turnstore.NewSessionService(db)},
		Notify:  &cronNotifier{broadcaster: testCronBroadcaster(t, db, &started)},
		Starter: durabletest.NewFake(),
		Logger:  slog.Default(),
	})
	if err != nil {
		t.Fatalf("schedule.New(): %v", err)
	}
	if mod.Runner() == nil {
		t.Fatal("nil runner")
	}
	if _, err := schedule.New(nil); err == nil {
		t.Error("nil input accepted")
	}
	if _, err := schedule.New(&schedule.ModuleDeps{
		Config: schedule.Default(),
		DB:     db,
		Turns:  &engineTurnRunner{engine: &fakeCronEngine{}, sessions: turnstore.NewSessionService(db)},
		Notify: &cronNotifier{broadcaster: testCronBroadcaster(t, db, &started)},
		Logger: slog.Default(),
	}); err == nil {
		t.Error("runner without a starter accepted")
	}
}

type recordingScheduleRegistrar struct {
	names []string
}

func (r *recordingScheduleRegistrar) RegisterHandler(name string, _ durable.Handler) {
	r.names = append(r.names, name)
}

func TestRegisterScheduleHandler(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	var started []string
	mod, err := schedule.New(&schedule.ModuleDeps{
		Config:  schedule.Default(),
		DB:      db,
		Turns:   &engineTurnRunner{engine: &fakeCronEngine{}, sessions: turnstore.NewSessionService(db)},
		Notify:  &cronNotifier{broadcaster: testCronBroadcaster(t, db, &started)},
		Starter: durabletest.NewFake(),
		Logger:  slog.Default(),
	})
	if err != nil {
		t.Fatalf("schedule.New(): %v", err)
	}
	recorded := &recordingScheduleRegistrar{}
	var target any = recorded
	registrar, ok := target.(durable.HandlerRegistrar)
	if !ok {
		t.Fatal("registrar does not implement durable.HandlerRegistrar")
	}
	registrar.RegisterHandler(schedule.HandlerName, mod.Handle)
	if len(recorded.names) != 1 || recorded.names[0] != schedule.HandlerName {
		t.Errorf("registered = %v", recorded.names)
	}
}

const (
	scheduleWaitDeadline = 10 * time.Second
	scheduleWaitTick     = 2 * time.Millisecond
	dailySchedule        = "0 21 * * *"
)

func awaitSchedule(t *testing.T, what string, reached func() bool) {
	t.Helper()
	deadline := time.NewTimer(scheduleWaitDeadline)
	defer deadline.Stop()
	tick := time.NewTicker(scheduleWaitTick)
	defer tick.Stop()
	for !reached() {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func scheduleRunKey(jobID string, instant time.Time) string {
	return "schedule/" + jobID + "/" + instant.UTC().Format("20060102T150405.000000000Z")
}

func runExists(t *testing.T, rt *durabletest.Fake, key string) bool {
	t.Helper()
	_, err := rt.Status(t.Context(), durable.RunRef{Key: key})
	return err == nil
}

type scheduleSeed struct {
	id    string
	state string
	fired time.Time
}

func seedScheduleJobs(t *testing.T, db *sql.DB, seeds []scheduleSeed) {
	t.Helper()
	now := time.Now().UTC()
	jobs, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	for _, seed := range seeds {
		if err := jobs.InsertJob(t.Context(), &schedule.Job{
			ID: seed.id, Name: seed.id, CronExpression: dailySchedule, Timezone: "UTC",
			Prompt: "p", Context: schedule.ContextFull, OriginChannel: "discord", OriginDestination: "default",
			OverlapPolicy: "skip", CatchUpGraceSeconds: 900, State: schedule.JobActive, Version: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed %s: %v", seed.id, err)
		}
		if !seed.fired.IsZero() {
			if err := jobs.RecordFire(t.Context(), &schedule.Occurrence{
				ID: "cron-" + seed.id, JobID: seed.id, JobVersion: 1, ScheduledForUTC: seed.fired,
				State: schedule.OccurrenceFired, CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				t.Fatalf("seed the fired occurrence of %s: %v", seed.id, err)
			}
		}
		if seed.state != schedule.JobActive {
			if err := jobs.SetJobState(t.Context(), seed.id, seed.state, now); err != nil {
				t.Fatalf("set the state of %s: %v", seed.id, err)
			}
		}
	}
}

func nextDailyFires(t *testing.T, before, after time.Time) []time.Time {
	t.Helper()
	parsed, err := schedule.ParseExpression(dailySchedule)
	if err != nil {
		t.Fatalf("ParseExpression(): %v", err)
	}
	var fires []time.Time
	for _, from := range []time.Time{before, after} {
		fire, err := schedule.NextFire(&parsed, time.UTC, from)
		if err != nil {
			t.Fatalf("NextFire(): %v", err)
		}
		fires = append(fires, fire)
	}
	return fires
}

func nextFireKeys(jobID string, fires []time.Time) []string {
	keys := make([]string, 0, len(fires))
	for _, fire := range fires {
		keys = append(keys, scheduleRunKey(jobID, fire))
	}
	return keys
}

func anyRunExists(t *testing.T, rt *durabletest.Fake, keys []string) bool {
	t.Helper()
	return slices.ContainsFunc(keys, func(key string) bool { return runExists(t, rt, key) })
}

func testScheduleModule(t *testing.T, db *sql.DB, starter schedule.Starter, logger *slog.Logger, interval time.Duration) *schedule.Module {
	t.Helper()
	var started []string
	mod, err := schedule.New(&schedule.ModuleDeps{
		Config:       schedule.Default(),
		DB:           db,
		Turns:        &engineTurnRunner{engine: &fakeCronEngine{}, sessions: turnstore.NewSessionService(db)},
		Notify:       &cronNotifier{broadcaster: testCronBroadcaster(t, db, &started)},
		Starter:      starter,
		PassInterval: interval,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("schedule.New(): %v", err)
	}
	return mod
}

func TestResumeScheduleRuns(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	yesterday := time.Now().UTC().Truncate(24 * time.Hour).Add(-3 * time.Hour)
	manual := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Add(7 * time.Nanosecond)
	seedScheduleJobs(t, db, []scheduleSeed{
		{id: "job-idle", state: schedule.JobActive},
		{id: "job-busy", state: schedule.JobActive, fired: yesterday},
		{id: "job-paused-fired", state: schedule.JobPaused, fired: manual},
		{id: "job-paused", state: schedule.JobPaused},
		{id: "job-deleted", state: schedule.JobDeleted},
	})
	rt := durabletest.NewFake()
	rt.RegisterHandler(schedule.HandlerName, func(context.Context, durable.Invocation) error { return nil })
	mod := testScheduleModule(t, db, rt, slog.New(slog.DiscardHandler), 0)
	before := time.Now().UTC()
	count, err := mod.Resume(t.Context())
	if err != nil {
		t.Fatalf("Resume(): %v", err)
	}
	fires := nextDailyFires(t, before, time.Now().UTC())
	if count != 3 {
		t.Errorf("started = %d, want 3", count)
	}
	for _, key := range []string{scheduleRunKey("job-busy", yesterday), scheduleRunKey("job-paused-fired", manual)} {
		if !runExists(t, rt, key) {
			t.Errorf("no recorded run %s", key)
		}
	}
	if !anyRunExists(t, rt, nextFireKeys("job-idle", fires)) {
		t.Errorf("no run for the next fire of the idle job (%v)", fires)
	}
	for _, jobID := range []string{"job-busy", "job-paused-fired", "job-paused", "job-deleted"} {
		if anyRunExists(t, rt, nextFireKeys(jobID, fires)) {
			t.Errorf("%s got a run for its next fire", jobID)
		}
	}

	failingMod := testScheduleModule(t, db, durabletest.NewFake(), slog.New(slog.DiscardHandler), 0)
	if _, err := failingMod.Resume(t.Context()); err == nil {
		t.Error("a failed start was not returned")
	}
}

type passLogs struct {
	mu       sync.Mutex
	warnings []string
}

func (l *passLogs) Enabled(context.Context, slog.Level) bool { return true }

func (l *passLogs) Handle(_ context.Context, record slog.Record) error {
	if record.Level != slog.LevelWarn {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, record.Message)
	return nil
}

func (l *passLogs) WithAttrs([]slog.Attr) slog.Handler { return l }

func (l *passLogs) WithGroup(string) slog.Handler { return l }

func (l *passLogs) warned() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.warnings, "schedule pass failed")
}

func TestSchedulePassPicksUpAManualOccurrence(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	seedScheduleJobs(t, db, []scheduleSeed{{id: "job-1", state: schedule.JobActive}})
	rt := durabletest.NewFake()
	logs := &passLogs{}
	mod := testScheduleModule(t, db, rt, slog.New(logs), 5*time.Millisecond)
	before := time.Now().UTC()
	task := server.Background("schedule_pass", mod.RunPass)
	if err := task.Start(t.Context()); err != nil {
		t.Fatalf("start the pass: %v", err)
	}
	awaitSchedule(t, "a failed pass is logged", logs.warned)

	rt.RegisterHandler(schedule.HandlerName, func(context.Context, durable.Invocation) error { return nil })
	awaitSchedule(t, "a later pass starts the next fire", func() bool {
		return anyRunExists(t, rt, nextFireKeys("job-1", nextDailyFires(t, before, time.Now().UTC())))
	})

	occurrence, err := mod.Service().RunNow(t.Context(), "job-1", time.Now().UTC())
	if err != nil {
		t.Fatalf("RunNow(): %v", err)
	}
	awaitSchedule(t, "a later pass starts the manual occurrence", func() bool {
		return runExists(t, rt, scheduleRunKey("job-1", occurrence.ScheduledForUTC))
	})
	if err := task.Stop(t.Context()); err != nil {
		t.Errorf("stop the pass: %v", err)
	}
}

type countedStarts struct {
	durable.Runtime
	mu     sync.Mutex
	starts int
}

func (c *countedStarts) Start(ctx context.Context, req durable.StartRequest) (durable.RunRef, error) {
	c.mu.Lock()
	c.starts++
	c.mu.Unlock()
	return c.Runtime.Start(ctx, req)
}

func (c *countedStarts) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.starts
}

type failingScheduleHandler struct {
	mu    sync.Mutex
	calls int
}

func (h *failingScheduleHandler) handle(context.Context, durable.Invocation) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	return errors.New("turn transport failed")
}

func (h *failingScheduleHandler) invocations() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

func hostScheduleHandler(t *testing.T, db *sql.DB, handler durable.Handler) *sqlite.Runtime {
	t.Helper()
	rt, err := sqlite.New(&sqlite.Options{DB: db, Logger: slog.New(slog.DiscardHandler), PollInterval: 5 * time.Millisecond, HostTTL: time.Second, StopGrace: 5 * time.Second})
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	rt.RegisterHandler(schedule.HandlerName, handler)
	ctx, stop := context.WithCancel(context.WithoutCancel(t.Context()))
	hosted := make(chan error, 1)
	go func() { hosted <- rt.Run(ctx) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-hosted:
			if err != nil {
				t.Errorf("durable host: %v", err)
			}
		case <-time.After(scheduleWaitDeadline):
			t.Error("the durable host did not stop")
		}
	})
	return rt
}

func runState(t *testing.T, rt durable.Runtime, key string) durable.RunState {
	t.Helper()
	status, err := rt.Status(t.Context(), durable.RunRef{Key: key})
	if err != nil {
		return ""
	}
	return status.State
}

func TestScheduleRunsAreRestartedAtBootOnly(t *testing.T) {
	t.Parallel()
	db := cronTestDB(t)
	manual := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Add(7 * time.Nanosecond)
	seedScheduleJobs(t, db, []scheduleSeed{{id: "job-1", state: schedule.JobActive, fired: manual}})
	handler := &failingScheduleHandler{}
	rt := hostScheduleHandler(t, db, handler.handle)
	key := scheduleRunKey("job-1", manual)
	starts := &countedStarts{Runtime: rt}
	mod := testScheduleModule(t, db, starts, slog.New(slog.DiscardHandler), 10*time.Millisecond)
	task := server.Background("schedule_pass", mod.RunPass)
	if err := task.Start(t.Context()); err != nil {
		t.Fatalf("start the pass: %v", err)
	}
	awaitSchedule(t, "the run the pass started fails", func() bool { return runState(t, rt, key) == durable.RunFailed })
	ended := starts.count()
	awaitSchedule(t, "ten more passes start the ended run", func() bool { return starts.count() >= ended+10 })
	if err := task.Stop(t.Context()); err != nil {
		t.Errorf("stop the pass: %v", err)
	}
	if calls := handler.invocations(); calls != 1 {
		t.Errorf("handler invocations after the passes = %d, want 1", calls)
	}
	if state := runState(t, rt, key); state != durable.RunFailed {
		t.Errorf("run after the passes = %s, want %s", state, durable.RunFailed)
	}

	if _, err := mod.Resume(t.Context()); err != nil {
		t.Fatalf("Resume(): %v", err)
	}
	awaitSchedule(t, "the boot call invokes the handler again", func() bool { return handler.invocations() == 2 })
	awaitSchedule(t, "the restarted run fails", func() bool { return runState(t, rt, key) == durable.RunFailed })
}
