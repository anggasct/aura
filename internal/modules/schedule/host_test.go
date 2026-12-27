package schedule

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	hostPoll    = 10 * time.Millisecond
	hostTTL     = time.Second
	hostGrace   = 5 * time.Second
	hostTimeout = 20 * time.Second
	hostTick    = 2 * time.Millisecond
	hostSteady  = 200 * time.Millisecond
)

func hourly(spec *JobSpec) {
	spec.CronExpression = "0 * * * *"
}

type invocationLog struct {
	mu   sync.Mutex
	keys []string
}

func (l *invocationLog) add(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keys = append(l.keys, key)
}

func (l *invocationLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keys = nil
}

func (l *invocationLog) invoked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.keys, key)
}

type scheduleHost struct {
	t       *testing.T
	db      *sql.DB
	clock   *durabletest.ManualClock
	store   *fakeJobStore
	turns   *fakeTurnRunner
	notify  *fakeNotifier
	job     Job
	log     *invocationLog
	runtime *sqlite.Runtime
	stop    context.CancelFunc
	stopped chan error
}

func newScheduleHost(t *testing.T, mutate func(*JobSpec)) *scheduleHost {
	t.Helper()
	spec := defaultRunSpec()
	if mutate != nil {
		mutate(spec)
	}
	h := &scheduleHost{
		t: t, db: sqlitetest.OpenMigrated(t, turnstore.Schema(), sqlite.Schema(), operation.Schema(), Schema()), clock: durabletest.NewManualClock(time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)),
		store: newFakeJobStore(), turns: &fakeTurnRunner{}, notify: &fakeNotifier{}, log: &invocationLog{},
	}
	service, err := NewService(h.store)
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}
	h.job, err = service.Create(t.Context(), spec)
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	h.startHost()
	t.Cleanup(h.stopHost)
	return h
}

func (h *scheduleHost) prepareHost() {
	h.t.Helper()
	rt, err := sqlite.New(&sqlite.Options{DB: h.db, Logger: slog.New(slog.DiscardHandler), Clock: h.clock, PollInterval: hostPoll, HostTTL: hostTTL, StopGrace: hostGrace})
	if err != nil {
		h.t.Fatalf("sqlite.New: %v", err)
	}
	runner, err := NewRunner(&RunnerDeps{Jobs: h.store, Turns: h.turns, Notify: h.notify, Starter: rt, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		h.t.Fatalf("NewRunner(): %v", err)
	}
	runner.now = h.clock.Now
	rt.RegisterHandler(HandlerName, func(ctx context.Context, inv durable.Invocation) error {
		h.log.add(inv.Run().Key)
		return runner.Handle(ctx, inv)
	})
	h.runtime = rt
}

func (h *scheduleHost) runHost() {
	ctx, stop := context.WithCancel(context.WithoutCancel(h.t.Context()))
	stopped := make(chan error, 1)
	rt := h.runtime
	go func() { stopped <- rt.Run(ctx) }()
	h.stop, h.stopped = stop, stopped
}

func (h *scheduleHost) startHost() {
	h.t.Helper()
	h.prepareHost()
	h.runHost()
}

func (h *scheduleHost) stopHost() {
	h.t.Helper()
	if h.stop == nil {
		return
	}
	h.stop()
	h.stop = nil
	select {
	case err := <-h.stopped:
		if err != nil {
			h.t.Errorf("stop the durable host: %v", err)
		}
	case <-time.After(hostTimeout):
		h.t.Error("the durable host did not stop")
	}
}

func (h *scheduleHost) startFire(instant time.Time) string {
	h.t.Helper()
	if err := StartFire(h.t.Context(), &FireRequest{
		Starter: h.runtime, JobID: h.job.ID, Instant: instant, Chain: true,
		Expression: h.job.CronExpression, Timezone: h.job.Timezone,
	}); err != nil {
		h.t.Fatalf("StartFire(): %v", err)
	}
	return fireKey(h.job.ID, instant)
}

const runsByKey = `SELECT COUNT(*) FROM durable_run WHERE key = ?`

func (h *scheduleHost) count(ctx context.Context, query, key string) int {
	h.t.Helper()
	var n int
	if err := h.db.QueryRowContext(ctx, query, key).Scan(&n); err != nil {
		h.t.Fatalf("count %s: %v", key, err)
	}
	return n
}

func (h *scheduleHost) timers(key string) int {
	return h.count(h.t.Context(), `SELECT COUNT(*) FROM durable_timer WHERE run_key = ?`, key)
}

func (h *scheduleHost) actions(key string) int {
	return h.count(h.t.Context(), `SELECT COUNT(*) FROM durable_action WHERE run_key = ?`, key)
}

func (h *scheduleHost) runs(handler string) int {
	return h.count(h.t.Context(), `SELECT COUNT(*) FROM durable_run WHERE handler = ?`, handler)
}

func (h *scheduleHost) exists(key string) bool {
	return h.count(h.t.Context(), runsByKey, key) > 0
}

func (h *scheduleHost) state(key string) durable.RunState {
	h.t.Helper()
	status, err := h.runtime.Status(h.t.Context(), durable.RunRef{Key: key})
	if err != nil {
		h.t.Fatalf("status of %s: %v", key, err)
	}
	return status.State
}

func (h *scheduleHost) await(what string, reached func() bool) {
	h.t.Helper()
	deadline := time.NewTimer(hostTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(hostTick)
	defer tick.Stop()
	for !reached() {
		select {
		case <-tick.C:
		case <-deadline.C:
			h.t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func (h *scheduleHost) steady(what string, holds func() bool) {
	h.t.Helper()
	window := time.NewTimer(hostSteady)
	defer window.Stop()
	tick := time.NewTicker(hostTick)
	defer tick.Stop()
	for {
		if !holds() {
			h.t.Fatalf("%s did not hold", what)
		}
		select {
		case <-tick.C:
		case <-window.C:
			return
		}
	}
}

func (h *scheduleHost) awaitSleeping(key string, timers int) {
	h.t.Helper()
	h.await(key+" records its timers", func() bool { return h.timers(key) >= timers })
}

func (h *scheduleHost) awaitState(key string, state durable.RunState) {
	h.t.Helper()
	h.await(key+" reaches "+string(state), func() bool { return h.state(key) == state })
}

func awaitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(hostTimeout):
		t.Fatalf("timed out waiting until %s", what)
	}
}

type hostObservation struct {
	mu                sync.Mutex
	successorExisted  bool
	stateAtNotify     string
	stateAtNotifySeen bool
}

func TestOccurrenceRunHandlesItsFireAndStartsTheNext(t *testing.T) {
	cases := []struct {
		name     string
		result   TurnResult
		state    string
		priority string
	}{
		{name: "a completed turn", result: TurnResult{TurnID: "turn-1", Text: "done", Succeeded: true}, state: OccurrenceCompleted, priority: PriorityInfo},
		{name: "a failed turn", result: TurnResult{TurnID: "turn-1", Text: "broke", SafeErrorCode: "model_failed"}, state: OccurrenceFailed, priority: PriorityWarning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newScheduleHost(t, func(spec *JobSpec) { spec.CronExpression = "*/10 * * * *" })
			fire := h.clock.Now().Add(20 * time.Minute)
			nextKey := fireKey(h.job.ID, fire.Add(10*time.Minute))
			seen := &hostObservation{}
			h.turns.setRespond(func(ctx context.Context, _ int) (TurnResult, error) {
				seen.mu.Lock()
				defer seen.mu.Unlock()
				seen.successorExisted = h.count(ctx, runsByKey, nextKey) > 0
				return tc.result, nil
			})
			h.notify.setRespond(func(context.Context, int) error {
				seen.mu.Lock()
				defer seen.mu.Unlock()
				seen.stateAtNotify, seen.stateAtNotifySeen = h.store.stateAt(h.job.ID, fire), true
				return nil
			})
			key := h.startFire(fire)
			h.awaitSleeping(key, 1)
			h.clock.Advance(21 * time.Minute)
			h.awaitState(key, durable.RunSucceeded)

			requests := h.turns.requests()
			if len(requests) != 1 {
				t.Fatalf("turn requests = %d, want 1", len(requests))
			}
			want := TurnRequest{
				SessionID: "cron:" + h.job.ID + ":" + fire.UTC().Format("20060102T150405.000000000"), JobID: h.job.ID, PrincipalID: principal.OwnerID,
				Origin: "schedule", Prompt: "summarize", Context: ContextFull, Timezone: "UTC", IdempotencyKey: turnKey(h.job.ID, fire),
				Access: AccessAsk, Tell: TellAlways, MaxCostMicros: DefaultMaxCostPerRunMicros, NextFireUTC: fire.Add(10 * time.Minute),
			}
			if requests[0] != want {
				t.Errorf("turn request = %+v, want %+v", requests[0], want)
			}
			if state := h.store.stateAt(h.job.ID, fire); state != tc.state {
				t.Errorf("occurrence = %q, want %q", state, tc.state)
			}
			notices := h.notify.notices()
			if len(notices) != 1 || notices[0].Priority != tc.priority || notices[0].Text != tc.result.Text || notices[0].DestinationAlias != "default" || notices[0].Producer != "cron" {
				t.Errorf("notifications = %+v, want one %s notice", notices, tc.priority)
			}
			seen.mu.Lock()
			defer seen.mu.Unlock()
			if !seen.successorExisted {
				t.Error("the next fire was not started before the turn ran")
			}
			if !seen.stateAtNotifySeen || seen.stateAtNotify != OccurrenceFired {
				t.Errorf("occurrence at the notification = %q, want %q", seen.stateAtNotify, OccurrenceFired)
			}
			if state := h.state(nextKey); state != durable.RunRunning {
				t.Errorf("next fire run = %s, want running", state)
			}
		})
	}
}

func TestOccurrenceRunSleepsOnOneTimer(t *testing.T) {
	h := newScheduleHost(t, hourly)
	fire := h.clock.Now().Add(3 * time.Hour)
	key := h.startFire(fire)
	h.awaitSleeping(key, 1)
	reads := h.store.reads()
	for range 12 {
		h.clock.Advance(5 * time.Minute)
	}
	h.steady("one timer and no action while the run sleeps", func() bool {
		return h.timers(key) == 1 && h.actions(key) == 0 && h.state(key) == durable.RunRunning
	})
	if got := h.store.reads(); got != reads {
		t.Errorf("job reads while sleeping = %d, want %d", got, reads)
	}
	if h.exists(h.job.ID) {
		t.Error("a run is keyed by the bare job id")
	}

	manual := h.clock.Now().Add(-time.Minute).Truncate(time.Second).Add(11 * time.Nanosecond)
	h.store.seed(&Occurrence{ID: "cron-manual", JobID: h.job.ID, ScheduledForUTC: manual, State: OccurrenceFired, CreatedAt: h.clock.Now(), UpdatedAt: h.clock.Now()})
	if err := StartFire(t.Context(), &FireRequest{Starter: h.runtime, JobID: h.job.ID, Instant: manual}); err != nil {
		t.Fatalf("StartFire(): %v", err)
	}
	recorded := fireKey(h.job.ID, manual)
	h.awaitState(recorded, durable.RunSucceeded)
	if timers := h.timers(recorded); timers != 1 {
		t.Errorf("timers of the recorded run = %d, want 1", timers)
	}
}

func TestOccurrenceRunResumesItsSleepAfterTheHostStops(t *testing.T) {
	h := newScheduleHost(t, hourly)
	fire := h.clock.Now().Add(time.Hour)
	key := h.startFire(fire)
	h.awaitSleeping(key, 1)
	h.stopHost()

	h.startHost()
	h.clock.Advance(time.Hour)
	h.awaitState(key, durable.RunSucceeded)
	if calls := h.turns.callCount(); calls != 1 {
		t.Errorf("turn submissions = %d, want 1", calls)
	}
	if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceCompleted {
		t.Errorf("occurrence = %q, want completed", state)
	}
}

func blocksOnceUntilItsContextEnds(entered chan struct{}) func(ctx context.Context, call int) (TurnResult, error) {
	return func(ctx context.Context, call int) (TurnResult, error) {
		if call > 1 {
			return TurnResult{TurnID: "turn-2", Text: "done", Succeeded: true}, nil
		}
		close(entered)
		<-ctx.Done()
		return TurnResult{TurnID: "turn-1", SafeErrorCode: "turn_failed"}, nil
	}
}

func (h *scheduleHost) preemptTheTurn() (string, time.Time) {
	h.t.Helper()
	entered := make(chan struct{})
	h.turns.setRespond(blocksOnceUntilItsContextEnds(entered))
	fire := h.clock.Now().Add(time.Hour)
	nextKey := fireKey(h.job.ID, fire.Add(time.Hour))
	key := h.startFire(fire)
	h.awaitSleeping(key, 1)
	h.clock.Advance(time.Hour)
	awaitSignal(h.t, entered, "the turn runs")
	h.awaitSleeping(nextKey, 1)
	h.stopHost()
	if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceFired {
		h.t.Errorf("occurrence after the stop = %q, want fired", state)
	}
	if count := settles(h.store.recordedWrites()); count != 0 {
		h.t.Errorf("settles after the stop = %d, want 0", count)
	}
	if notices := h.notify.notices(); len(notices) != 0 {
		h.t.Errorf("notifications after the stop = %+v, want none", notices)
	}
	if runs := h.runs(HandlerName); runs != 2 {
		h.t.Errorf("schedule runs after the stop = %d, want 2 (active fire + sleeping successor)", runs)
	}
	if timers := h.timers(nextKey); timers != 1 {
		h.t.Errorf("successor timers after the stop = %d, want 1", timers)
	}
	if state := h.state(key); state != durable.RunRunning {
		h.t.Errorf("durable run after the stop = %s, want running", state)
	}
	return key, fire
}

func TestOccurrenceRunLeavesAFireItsHostPreemptedUnsettled(t *testing.T) {
	t.Run("a new host submits the turn again", func(t *testing.T) {
		h := newScheduleHost(t, hourly)
		key, fire := h.preemptTheTurn()
		nextKey := fireKey(h.job.ID, fire.Add(time.Hour))

		h.startHost()
		h.awaitState(key, durable.RunSucceeded)
		requests := h.turns.requests()
		if len(requests) != 2 || requests[0].IdempotencyKey != requests[1].IdempotencyKey {
			t.Errorf("turn requests = %+v, want two with one key", requests)
		}
		if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceCompleted {
			t.Errorf("occurrence = %q, want completed", state)
		}
		if notices := h.notify.notices(); len(notices) != 1 {
			t.Errorf("notifications = %d, want 1", len(notices))
		}
		if runs := h.runs(HandlerName); runs != 2 {
			t.Errorf("schedule runs after replay = %d, want 2 (no duplicate successor)", runs)
		}
		if timers := h.timers(nextKey); timers != 1 {
			t.Errorf("successor timers after replay = %d, want 1", timers)
		}
	})
	t.Run("a new host after the grace expires the fire", func(t *testing.T) {
		h := newScheduleHost(t, hourly)
		key, fire := h.preemptTheTurn()

		h.clock.Advance(time.Duration(h.job.CatchUpGraceSeconds)*time.Second + time.Minute)
		h.startHost()
		h.awaitState(key, durable.RunSucceeded)
		if calls := h.turns.callCount(); calls != 1 {
			t.Errorf("turn submissions = %d, want 1", calls)
		}
		if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceExpired {
			t.Errorf("occurrence = %q, want expired", state)
		}
	})
	t.Run("a preempted permanent turn error stays fired without settling", func(t *testing.T) {
		h := newScheduleHost(t, hourly)
		entered := make(chan struct{})
		h.turns.setRespond(func(ctx context.Context, _ int) (TurnResult, error) {
			close(entered)
			<-ctx.Done()
			return TurnResult{}, Errorf(ErrorCodeTurnPermanent, "workflow removed")
		})
		fire := h.clock.Now().Add(time.Hour)
		nextKey := fireKey(h.job.ID, fire.Add(time.Hour))
		key := h.startFire(fire)
		h.awaitSleeping(key, 1)
		h.clock.Advance(time.Hour)
		awaitSignal(t, entered, "the turn runs")
		h.awaitSleeping(nextKey, 1)
		h.stopHost()

		if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceFired {
			t.Errorf("occurrence after the stop = %q, want fired", state)
		}
		if count := settles(h.store.recordedWrites()); count != 0 {
			t.Errorf("settles after the stop = %d, want 0", count)
		}
		if notices := h.notify.notices(); len(notices) != 0 {
			t.Errorf("notifications after the stop = %+v, want none", notices)
		}
		if runs := h.runs(HandlerName); runs != 2 {
			t.Errorf("schedule runs after the stop = %d, want 2 (active fire + sleeping successor)", runs)
		}
		if state := h.state(key); state != durable.RunRunning {
			t.Errorf("durable run after the stop = %s, want running", state)
		}
	})
}

func blocksOnceUntilTheContextEnds(entered chan struct{}) func(ctx context.Context) error {
	var once sync.Once
	return func(ctx context.Context) error {
		first := false
		once.Do(func() { first = true })
		if !first {
			return nil
		}
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
}

func TestOccurrenceRunSettlesAfterAStopAroundTheNotification(t *testing.T) {
	cases := []struct {
		name    string
		block   func(h *scheduleHost, entered chan struct{})
		notices int
	}{
		{name: "a stop inside the notification", notices: 2, block: func(h *scheduleHost, entered chan struct{}) {
			blocks := blocksOnceUntilTheContextEnds(entered)
			h.notify.setRespond(func(ctx context.Context, _ int) error { return blocks(ctx) })
		}},
		{name: "a stop inside the settle", notices: 1, block: func(h *scheduleHost, entered chan struct{}) {
			h.store.setSettleHook(blocksOnceUntilTheContextEnds(entered))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newScheduleHost(t, hourly)
			entered := make(chan struct{})
			tc.block(h, entered)
			fire := h.clock.Now().Add(time.Hour)
			key := h.startFire(fire)
			h.awaitSleeping(key, 1)
			h.clock.Advance(time.Hour)
			awaitSignal(t, entered, "the run blocks")
			h.stopHost()
			if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceFired {
				t.Errorf("occurrence after the stop = %q, want fired", state)
			}

			h.startHost()
			h.awaitState(key, durable.RunSucceeded)
			if calls := h.turns.callCount(); calls != 1 {
				t.Errorf("turn submissions = %d, want 1", calls)
			}
			if notices := h.notify.notices(); len(notices) != tc.notices {
				t.Errorf("notifier calls = %d, want %d", len(notices), tc.notices)
			}
			if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceCompleted {
				t.Errorf("occurrence = %q, want completed", state)
			}
		})
	}
}

func TestOccurrenceRunIsNotInvokedAgainOnceItEnded(t *testing.T) {
	h := newScheduleHost(t, func(spec *JobSpec) { spec.CronExpression = "*/10 * * * *" })
	first := h.clock.Now().Add(10 * time.Minute)
	fires := []time.Time{first, first.Add(10 * time.Minute)}
	h.startFire(first)
	for _, fire := range fires {
		key := fireKey(h.job.ID, fire)
		h.awaitSleeping(key, 1)
		h.clock.Advance(10 * time.Minute)
		h.awaitState(key, durable.RunSucceeded)
	}
	third := fireKey(h.job.ID, first.Add(20*time.Minute))
	h.awaitSleeping(third, 1)
	for _, fire := range fires {
		h.store.remove(h.job.ID, fire)
	}
	h.stopHost()

	h.prepareHost()
	h.log.reset()
	if _, err := StartRuns(t.Context(), &RunsRequest{Starter: h.runtime, Store: h.store, Now: h.clock.Now()}); err != nil {
		t.Fatalf("StartRuns(): %v", err)
	}
	for _, fire := range fires {
		h.startFire(fire)
	}
	h.runHost()
	h.await("the sleeping run is invoked again", func() bool { return h.log.invoked(third) })
	for _, fire := range fires {
		key := fireKey(h.job.ID, fire)
		if h.log.invoked(key) {
			t.Errorf("ended run %s was invoked again", key)
		}
		if state := h.state(key); state != durable.RunSucceeded {
			t.Errorf("ended run %s = %s, want succeeded", key, state)
		}
	}
	if calls := h.turns.callCount(); calls != 2 {
		t.Errorf("turn submissions = %d, want 2", calls)
	}
}

func TestOccurrenceRunHandlesEachMissedFire(t *testing.T) {
	h := newScheduleHost(t, func(spec *JobSpec) {
		spec.CronExpression, spec.CatchUpGraceSeconds = "*/10 * * * *", 60
	})
	first := h.clock.Now().Add(10 * time.Minute)
	key := h.startFire(first)
	h.awaitSleeping(key, 1)
	h.clock.Advance(35 * time.Minute)
	pending := fireKey(h.job.ID, first.Add(30*time.Minute))
	h.await("the first fire that is not due sleeps", func() bool { return h.exists(pending) && h.timers(pending) == 1 })
	if state := h.store.stateAt(h.job.ID, first); state != OccurrenceMissed {
		t.Errorf("occurrence %v = %q, want missed", first, state)
	}
	for i := 1; i < 3; i++ {
		fire := first.Add(time.Duration(i) * 10 * time.Minute)
		if state := h.store.stateAt(h.job.ID, fire); state != "" {
			t.Errorf("intermediate occurrence %v = %q, want empty after fast-forward", fire, state)
		}
	}
	if calls := h.turns.callCount(); calls != 0 {
		t.Errorf("turn submissions = %d, want 0", calls)
	}
	if state := h.state(pending); state != durable.RunRunning {
		t.Errorf("run of the fire that is not due = %s, want running", state)
	}
}

func TestOverloadOutcomeSurvivesAReplay(t *testing.T) {
	h := newScheduleHost(t, hourly)
	h.turns.scripts = []turnScript{
		{err: Errorf(ErrorCodeRuntimeOverloaded, "pending turn queue is full")},
		{result: TurnResult{TurnID: "turn-2", Text: "recovered", Succeeded: true}},
	}
	fire := h.clock.Now().Add(time.Hour)
	key := h.startFire(fire)
	h.awaitSleeping(key, 1)
	h.clock.Advance(time.Hour)
	h.awaitSleeping(key, 2)
	h.stopHost()

	h.startHost()
	h.clock.Advance(overlapPollInterval + time.Second)
	h.awaitState(key, durable.RunSucceeded)
	if calls := h.turns.callCount(); calls != 2 {
		t.Errorf("turn submissions = %d, want 2", calls)
	}
	if state := h.store.stateAt(h.job.ID, fire); state != OccurrenceCompleted {
		t.Errorf("occurrence = %q, want completed", state)
	}
}

func TestStartFireStartsOneRunPerInstant(t *testing.T) {
	h := newScheduleHost(t, hourly)
	fire := h.clock.Now().Add(24 * time.Hour)
	h.startFire(fire)
	h.startFire(fire)
	if runs := h.runs(HandlerName); runs != 1 {
		t.Errorf("runs after two starts of one instant = %d, want 1", runs)
	}
	h.startFire(fire.Add(time.Minute))
	if runs := h.runs(HandlerName); runs != 2 {
		t.Errorf("runs after a second instant = %d, want 2", runs)
	}
}

type capturedLogRecord struct {
	level   slog.Level
	message string
	attrs   map[string]string
}

type capturedLogHandler struct {
	mu      sync.Mutex
	records []capturedLogRecord
}

func (h *capturedLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *capturedLogHandler) Handle(_ context.Context, record slog.Record) error {
	attrs := make(map[string]string, record.NumAttrs())
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, capturedLogRecord{level: record.Level, message: record.Message, attrs: attrs})
	h.mu.Unlock()
	return nil
}

func (h *capturedLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *capturedLogHandler) WithGroup(string) slog.Handler { return h }

func (h *capturedLogHandler) snapshot() []capturedLogRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.records)
}

type sqliteScheduleHost struct {
	db      *sql.DB
	clock   *durabletest.ManualClock
	store   *SQLiteStore
	service *Service
	turns   *fakeTurnRunner
	notify  *fakeNotifier
	logs    *capturedLogHandler
	job     Job
	runtime *sqlite.Runtime
	stop    context.CancelFunc
	stopped chan error
	obsMu   sync.Mutex
	obs     []Observation
}

func newSQLiteScheduleHost(t testing.TB, mutate func(*JobSpec)) *sqliteScheduleHost {
	t.Helper()
	spec := defaultRunSpec()
	if mutate != nil {
		mutate(spec)
	}
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), sqlite.Schema(), operation.Schema(), Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	service, err := NewService(store)
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}
	job, err := service.Create(t.Context(), spec)
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	h := &sqliteScheduleHost{
		db:      db,
		clock:   durabletest.NewManualClock(time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)),
		store:   store,
		service: service,
		turns:   &fakeTurnRunner{},
		notify:  &fakeNotifier{},
		logs:    &capturedLogHandler{},
		job:     job,
	}
	h.startHost(t)
	t.Cleanup(func() { h.stopHost(t) })
	return h
}

func (h *sqliteScheduleHost) startHost(t testing.TB) {
	t.Helper()
	rt, err := sqlite.New(&sqlite.Options{
		DB: h.db, Logger: slog.New(slog.DiscardHandler), Clock: h.clock,
		PollInterval: hostPoll, HostTTL: hostTTL, StopGrace: hostGrace,
	})
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	runner, err := NewRunner(&RunnerDeps{
		Jobs:    h.store,
		Turns:   h.turns,
		Notify:  h.notify,
		Starter: rt,
		Logger:  slog.New(h.logs),
		Observer: func(_ context.Context, observation *Observation) {
			if observation == nil {
				return
			}
			h.obsMu.Lock()
			h.obs = append(h.obs, *observation)
			h.obsMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewRunner(): %v", err)
	}
	runner.now = h.clock.Now
	rt.RegisterHandler(HandlerName, runner.Handle)
	ctx, stop := context.WithCancel(context.WithoutCancel(t.Context()))
	stopped := make(chan error, 1)
	go func() { stopped <- rt.Run(ctx) }()
	h.runtime, h.stop, h.stopped = rt, stop, stopped
}

func (h *sqliteScheduleHost) stopHost(t testing.TB) {
	t.Helper()
	if h.stop == nil {
		return
	}
	h.stop()
	h.stop = nil
	select {
	case err := <-h.stopped:
		if err != nil {
			t.Errorf("stop sqlite durable host: %v", err)
		}
	case <-time.After(hostTimeout):
		t.Error("sqlite durable host did not stop")
	}
}

func (h *sqliteScheduleHost) startFire(t testing.TB, instant time.Time) string {
	t.Helper()
	if err := StartFire(t.Context(), &FireRequest{
		Starter: h.runtime, JobID: h.job.ID, Instant: instant, Chain: true,
		Expression: h.job.CronExpression, Timezone: h.job.Timezone,
	}); err != nil {
		t.Fatalf("StartFire(): %v", err)
	}
	return fireKey(h.job.ID, instant)
}

func (h *sqliteScheduleHost) count(t testing.TB, query, key string) int {
	t.Helper()
	var n int
	if err := h.db.QueryRowContext(t.Context(), query, key).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", key, err)
	}
	return n
}

func (h *sqliteScheduleHost) timers(t testing.TB, key string) int {
	t.Helper()
	return h.count(t, `SELECT COUNT(*) FROM durable_timer WHERE run_key = ?`, key)
}

func (h *sqliteScheduleHost) exists(t testing.TB, key string) bool {
	t.Helper()
	return h.count(t, runsByKey, key) > 0
}

func (h *sqliteScheduleHost) state(t testing.TB, key string) durable.RunState {
	t.Helper()
	status, err := h.runtime.Status(t.Context(), durable.RunRef{Key: key})
	if err != nil {
		t.Fatalf("status of %s: %v", key, err)
	}
	return status.State
}

func (h *sqliteScheduleHost) await(t testing.TB, what string, reached func() bool) {
	t.Helper()
	deadline := time.NewTimer(hostTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(hostTick)
	defer tick.Stop()
	for !reached() {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func (h *sqliteScheduleHost) awaitSleeping(t testing.TB, key string, timers int) {
	t.Helper()
	h.await(t, key+" records its timers", func() bool { return h.timers(t, key) >= timers })
}

func (h *sqliteScheduleHost) awaitState(t testing.TB, key string, state durable.RunState) {
	t.Helper()
	h.await(t, key+" reaches "+string(state), func() bool { return h.state(t, key) == state })
}

func (h *sqliteScheduleHost) observed() []Observation {
	h.obsMu.Lock()
	defer h.obsMu.Unlock()
	return slices.Clone(h.obs)
}

func (h *sqliteScheduleHost) occurrence(t testing.TB, instant time.Time) (Occurrence, bool) {
	t.Helper()
	occ, found, err := h.store.OccurrenceByFire(t.Context(), h.job.ID, instant)
	if err != nil {
		t.Fatalf("OccurrenceByFire(%v): %v", instant, err)
	}
	return occ, found
}

func TestScheduledFireSkipsOverlapDuringLongTurn(t *testing.T) {
	const secretPrompt = "summarize private quarterly numbers"
	const secretResult = "confidential turn output"
	h := newSQLiteScheduleHost(t, func(spec *JobSpec) {
		spec.CronExpression = "*/10 * * * *"
		spec.OverlapPolicy = OverlapSkip
		spec.Prompt = secretPrompt
	})

	t1 := h.clock.Now().Add(10 * time.Minute)
	t2 := t1.Add(10 * time.Minute)
	t3 := t2.Add(10 * time.Minute)
	t4 := t3.Add(10 * time.Minute)

	t1Entered := make(chan struct{})
	releaseT1 := make(chan struct{})
	h.turns.setRespond(func(ctx context.Context, call int) (TurnResult, error) {
		if call == 1 {
			close(t1Entered)
			select {
			case <-releaseT1:
				return TurnResult{TurnID: "turn-t1", Text: secretResult, Succeeded: true}, nil
			case <-ctx.Done():
				return TurnResult{}, ctx.Err()
			}
		}
		return TurnResult{TurnID: "turn-t4", Text: secretResult, Succeeded: true}, nil
	})

	k1 := h.startFire(t, t1)
	k2 := fireKey(h.job.ID, t2)
	k3 := fireKey(h.job.ID, t3)
	k4 := fireKey(h.job.ID, t4)

	h.awaitSleeping(t, k1, 1)
	h.clock.Advance(10 * time.Minute)
	awaitSignal(t, t1Entered, "T1 enters RunTurn")
	h.awaitSleeping(t, k2, 1)

	h.clock.Advance(10 * time.Minute)
	h.awaitState(t, k2, durable.RunSucceeded)
	h.awaitSleeping(t, k3, 1)

	occ2, found2 := h.occurrence(t, t2)
	if !found2 || occ2.State != OccurrenceSkippedOverlap {
		t.Fatalf("T2 occurrence = (%+v, %v), want skipped_overlap", occ2, found2)
	}
	if calls := h.turns.callCount(); calls != 1 {
		t.Fatalf("turn calls after T2 skip = %d, want 1", calls)
	}

	h.clock.Advance(10 * time.Minute)
	h.awaitState(t, k3, durable.RunSucceeded)
	h.awaitSleeping(t, k4, 1)

	occ3, found3 := h.occurrence(t, t3)
	if !found3 || occ3.State != OccurrenceSkippedOverlap {
		t.Fatalf("T3 occurrence = (%+v, %v), want skipped_overlap", occ3, found3)
	}
	if calls := h.turns.callCount(); calls != 1 {
		t.Fatalf("turn calls after T3 skip = %d, want 1", calls)
	}

	close(releaseT1)
	h.awaitState(t, k1, durable.RunSucceeded)
	occ1, found1 := h.occurrence(t, t1)
	if !found1 || occ1.State != OccurrenceCompleted {
		t.Fatalf("T1 occurrence = (%+v, %v), want completed", occ1, found1)
	}

	h.clock.Advance(10 * time.Minute)
	h.awaitState(t, k4, durable.RunSucceeded)
	occ4, found4 := h.occurrence(t, t4)
	if !found4 || occ4.State != OccurrenceCompleted {
		t.Fatalf("T4 occurrence = (%+v, %v), want completed", occ4, found4)
	}
	if calls := h.turns.callCount(); calls != 2 {
		t.Fatalf("total turn calls = %d, want 2 (T1 and T4)", calls)
	}

	skippedSettled := 0
	for _, obs := range h.observed() {
		if obs.State == OccurrenceSkippedOverlap && obs.Result == ResultSettled {
			skippedSettled++
		}
	}
	if skippedSettled != 2 {
		t.Errorf("skipped_overlap settled observations = %d, want 2", skippedSettled)
	}

	wantActiveID := occurrenceID(h.job.ID, t1)
	wantSkipped := map[string]string{
		occurrenceID(h.job.ID, t2): t2.UTC().Format(time.RFC3339Nano),
		occurrenceID(h.job.ID, t3): t3.UTC().Format(time.RFC3339Nano),
	}
	seenSkipped := map[string]bool{}
	for _, rec := range h.logs.snapshot() {
		for k, v := range rec.attrs {
			if strings.Contains(v, secretPrompt) || strings.Contains(v, secretResult) {
				t.Errorf("log attr %s leaked prompt/result text", k)
			}
		}
		if rec.message != "schedule fire skipped due to overlap" {
			continue
		}
		if rec.level != slog.LevelInfo {
			t.Errorf("skip log level = %v, want info", rec.level)
		}
		if rec.attrs["component"] != "schedule" || rec.attrs["job_id"] != h.job.ID || rec.attrs["active_occurrence_id"] != wantActiveID {
			t.Errorf("skip log attrs = %+v, want component=schedule job_id=%s active_occurrence_id=%s", rec.attrs, h.job.ID, wantActiveID)
		}
		occID := rec.attrs["occurrence_id"]
		wantTime, ok := wantSkipped[occID]
		if !ok || rec.attrs["scheduled_for"] != wantTime {
			t.Errorf("skip log occurrence/time = (%q, %q), want one of %+v", occID, rec.attrs["scheduled_for"], wantSkipped)
		}
		seenSkipped[occID] = true
	}
	if len(seenSkipped) != 2 {
		t.Errorf("skip log records seen = %+v, want 2", seenSkipped)
	}
}

func TestScheduledFireQueueOneWaitsForLongTurn(t *testing.T) {
	t.Run("waits and executes with fresh created_at after active turn settles", func(t *testing.T) {
		h := newSQLiteScheduleHost(t, func(spec *JobSpec) {
			spec.CronExpression = "0 * * * *"
			spec.OverlapPolicy = OverlapQueueOne
			spec.CatchUpGraceSeconds = 900
		})

		t1 := h.clock.Now().Add(time.Hour)
		t2 := t1.Add(time.Hour)
		t3 := t2.Add(time.Hour)

		t1Entered := make(chan struct{})
		releaseT1 := make(chan struct{})
		h.turns.setRespond(func(ctx context.Context, call int) (TurnResult, error) {
			if call == 1 {
				close(t1Entered)
				select {
				case <-releaseT1:
					return TurnResult{TurnID: "turn-t1", Text: "done-1", Succeeded: true}, nil
				case <-ctx.Done():
					return TurnResult{}, ctx.Err()
				}
			}
			return TurnResult{TurnID: "turn-t2", Text: "done-2", Succeeded: true}, nil
		})

		k1 := h.startFire(t, t1)
		k2 := fireKey(h.job.ID, t2)
		k3 := fireKey(h.job.ID, t3)

		h.awaitSleeping(t, k1, 1)
		h.clock.Advance(time.Hour)
		awaitSignal(t, t1Entered, "T1 enters RunTurn")
		h.awaitSleeping(t, k2, 1)

		h.clock.Advance(time.Hour)
		h.awaitSleeping(t, k2, 2)

		if _, found := h.occurrence(t, t2); found {
			t.Fatal("T2 recorded an occurrence row while T1 was still active")
		}
		if h.exists(t, k3) {
			t.Fatal("T2 started T3 while still waiting in queue_one")
		}

		h.clock.Advance(20 * time.Minute)
		h.awaitSleeping(t, k2, 3)

		close(releaseT1)
		h.awaitState(t, k1, durable.RunSucceeded)

		h.clock.Advance(overlapPollInterval + time.Second)
		h.awaitState(t, k2, durable.RunSucceeded)
		h.awaitSleeping(t, k3, 1)

		occ2, found2 := h.occurrence(t, t2)
		if !found2 || occ2.State != OccurrenceCompleted {
			t.Fatalf("T2 occurrence = (%+v, %v), want completed (not expired)", occ2, found2)
		}
		if calls := h.turns.callCount(); calls != 2 {
			t.Errorf("turn calls = %d, want 2", calls)
		}
	})

	for _, targetState := range []string{JobPaused, JobDeleted} {
		t.Run("exits cleanly when job is "+targetState+" during wait", func(t *testing.T) {
			h := newSQLiteScheduleHost(t, func(spec *JobSpec) {
				spec.CronExpression = "*/10 * * * *"
				spec.OverlapPolicy = OverlapQueueOne
			})

			t1 := h.clock.Now().Add(10 * time.Minute)
			t2 := t1.Add(10 * time.Minute)
			t3 := t2.Add(10 * time.Minute)

			t1Entered := make(chan struct{})
			releaseT1 := make(chan struct{})
			t.Cleanup(func() {
				select {
				case <-releaseT1:
				default:
					close(releaseT1)
				}
			})
			h.turns.setRespond(func(ctx context.Context, _ int) (TurnResult, error) {
				close(t1Entered)
				select {
				case <-releaseT1:
					return TurnResult{TurnID: "turn-t1", Text: "done", Succeeded: true}, nil
				case <-ctx.Done():
					return TurnResult{}, ctx.Err()
				}
			})

			k1 := h.startFire(t, t1)
			k2 := fireKey(h.job.ID, t2)
			k3 := fireKey(h.job.ID, t3)

			h.awaitSleeping(t, k1, 1)
			h.clock.Advance(10 * time.Minute)
			awaitSignal(t, t1Entered, "T1 enters RunTurn")
			h.awaitSleeping(t, k2, 1)

			h.clock.Advance(10 * time.Minute)
			h.awaitSleeping(t, k2, 2)

			if err := h.service.SetState(t.Context(), h.job.ID, targetState); err != nil {
				t.Fatalf("SetState(%s): %v", targetState, err)
			}

			h.clock.Advance(overlapPollInterval + time.Second)
			h.awaitState(t, k2, durable.RunSucceeded)

			if occ, found := h.occurrence(t, t2); found {
				t.Errorf("T2 recorded occurrence %+v after job became %s, want none", occ, targetState)
			}
			if h.exists(t, k3) {
				t.Errorf("T3 was started after job became %s, want none", targetState)
			}

			close(releaseT1)
			h.awaitState(t, k1, durable.RunSucceeded)
		})
	}
}

func TestScheduledFireSuccessorStopsCleanlyWhenJobPausedDuringTurn(t *testing.T) {
	for _, targetState := range []string{JobPaused, JobDeleted} {
		t.Run(targetState, func(t *testing.T) {
			h := newSQLiteScheduleHost(t, func(spec *JobSpec) {
				spec.CronExpression = "*/10 * * * *"
				spec.OverlapPolicy = OverlapSkip
			})

			t1 := h.clock.Now().Add(10 * time.Minute)
			t2 := t1.Add(10 * time.Minute)
			t3 := t2.Add(10 * time.Minute)

			t1Entered := make(chan struct{})
			releaseT1 := make(chan struct{})
			t.Cleanup(func() {
				select {
				case <-releaseT1:
				default:
					close(releaseT1)
				}
			})
			h.turns.setRespond(func(ctx context.Context, _ int) (TurnResult, error) {
				close(t1Entered)
				select {
				case <-releaseT1:
					return TurnResult{TurnID: "turn-t1", Text: "done", Succeeded: true}, nil
				case <-ctx.Done():
					return TurnResult{}, ctx.Err()
				}
			})

			k1 := h.startFire(t, t1)
			k2 := fireKey(h.job.ID, t2)
			k3 := fireKey(h.job.ID, t3)

			h.awaitSleeping(t, k1, 1)
			h.clock.Advance(10 * time.Minute)
			awaitSignal(t, t1Entered, "T1 enters RunTurn")
			h.awaitSleeping(t, k2, 1)

			if err := h.service.SetState(t.Context(), h.job.ID, targetState); err != nil {
				t.Fatalf("SetState(%s): %v", targetState, err)
			}

			h.clock.Advance(10 * time.Minute)
			h.awaitState(t, k2, durable.RunSucceeded)

			if occ, found := h.occurrence(t, t2); found {
				t.Errorf("T2 wrote occurrence %+v after job %s, want none", occ, targetState)
			}
			if h.exists(t, k3) {
				t.Errorf("T2 enqueued T3 after job %s, want none", targetState)
			}

			close(releaseT1)
			h.awaitState(t, k1, durable.RunSucceeded)
			occ1, found1 := h.occurrence(t, t1)
			if !found1 || occ1.State != OccurrenceCompleted {
				t.Errorf("T1 occurrence = (%+v, %v), want completed", occ1, found1)
			}
		})
	}
}
