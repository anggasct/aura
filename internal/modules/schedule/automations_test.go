package schedule_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type fakeQuietPolicy struct {
	mu       sync.RWMutex
	quiet    bool
	resumeAt time.Time
}

func (q *fakeQuietPolicy) InQuietHours(now time.Time) (bool, time.Time) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	if q.quiet && now.Before(q.resumeAt) {
		return true, q.resumeAt
	}
	return false, time.Time{}
}

type fakeReminderDeliverer struct {
	mu       sync.Mutex
	rang     []schedule.ReminderRingEvent
	missed   []string
	answered []schedule.ReminderAnswerEvent
	cleared  []schedule.ReminderDelivery
}

func (f *fakeReminderDeliverer) DeliverReminder(_ context.Context, evt *schedule.ReminderRingEvent) error {
	f.mu.Lock()
	f.rang = append(f.rang, *evt)
	f.mu.Unlock()
	return nil
}

func (f *fakeReminderDeliverer) DeliverMissedReminder(_ context.Context, job *schedule.Job, occ *schedule.Occurrence, text string, _ time.Time) error {
	f.mu.Lock()
	f.missed = append(f.missed, job.ID+":"+occ.ID+":"+text)
	f.mu.Unlock()
	return nil
}

func (f *fakeReminderDeliverer) BroadcastReminderAnswered(_ context.Context, evt *schedule.ReminderAnswerEvent) error {
	f.mu.Lock()
	f.answered = append(f.answered, *evt)
	f.mu.Unlock()
	return nil
}

func (f *fakeReminderDeliverer) ClearReminderDeliveries(_ context.Context, deliveries []schedule.ReminderDelivery, _ string) error {
	f.mu.Lock()
	f.cleared = append(f.cleared, deliveries...)
	f.mu.Unlock()
	return nil
}

type fakeHaltGate struct {
	halted bool
}

func (g *fakeHaltGate) IsHalted(context.Context, string) (bool, error) {
	return g.halted, nil
}

type multiPlaceNotifier struct {
	mu       sync.Mutex
	failDest string
	sent     []schedule.NotifyRequest
}

func (n *multiPlaceNotifier) Notify(_ context.Context, req *schedule.NotifyRequest) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.failDest != "" && req.DestinationAlias == n.failDest {
		return fault.New(schedule.ErrorCodeUnavailable, "destination offline")
	}
	n.sent = append(n.sent, *req)
	return nil
}

type scriptedTurnRunner struct {
	mu    sync.Mutex
	calls []schedule.TurnRequest
	fn    func(req *schedule.TurnRequest) (schedule.TurnResult, error)
}

func (r *scriptedTurnRunner) RunTurn(_ context.Context, req *schedule.TurnRequest) (schedule.TurnResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, *req)
	fn := r.fn
	r.mu.Unlock()
	return fn(req)
}

type fakeChannelAliases map[string]string

func (m fakeChannelAliases) OwnerChannelAlias(ch string) string {
	return m[ch]
}

type fixedOwnerDest struct {
	alias string
	route string
}

func (d fixedOwnerDest) OwnerRoute() (alias, route string) {
	return d.alias, d.route
}

func waitForCondition(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestReminderAddVsCronAddStaticRiskTaintRedactionAndLimits(t *testing.T) {
	t.Parallel()

	remCat := schedule.ReminderCatalog()
	if len(remCat.Descriptors) != 1 || remCat.Descriptors[0].ID != "reminder.add" {
		t.Fatalf("unexpected reminder catalog: %+v", remCat.Descriptors)
	}
	remOp := remCat.Descriptors[0]
	if remOp.Risk != operation.RiskChange || remOp.Exposure != operation.ExposureAgent || remOp.Commit != operation.CommitTransactional || remOp.Sink {
		t.Errorf("reminder.add descriptor = %+v, want ExposureAgent/RiskChange/CommitTransactional/Sink=false", remOp)
	}

	cronCat := schedule.Catalog()
	var cronAddOp, cronListOp *operation.Descriptor
	for i := range cronCat.Descriptors {
		switch cronCat.Descriptors[i].ID {
		case "cron.add":
			cronAddOp = &cronCat.Descriptors[i]
		case "cron.list":
			cronListOp = &cronCat.Descriptors[i]
		}
	}
	if cronAddOp == nil || cronAddOp.Risk != operation.RiskTrustGrant || !cronAddOp.Sink {
		t.Fatalf("cron.add descriptor = %+v, want RiskTrustGrant and Sink=true", cronAddOp)
	}
	if cronListOp == nil || cronListOp.ResultTaint == nil {
		t.Fatalf("cron.list must declare ResultTaint")
	}

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), operation.Schema(), schedule.Schema())
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	opts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), time.Second)
	opts.Clock = clock
	rt, err := durablesqlite.New(opts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers(schedule.HandlerName)

	tz := schedule.TimezoneFunc(func() string { return "Asia/Jakarta" })
	svc, err := schedule.NewServiceWithTimezone(store, tz, "")
	if err != nil {
		t.Fatalf("NewServiceWithTimezone: %v", err)
	}
	vault := secret.New()
	vault.Set("tok", "super-secret-token-xyz")
	ops, err := schedule.NewOperations(&schedule.OperationDeps{
		Config:         schedule.Default(),
		Store:          store,
		Service:        svc,
		Starter:        rt,
		Timezone:       tz,
		Vault:          vault,
		ChannelAliases: fakeChannelAliases{"telegram": "tg_owner"},
		Owner:          fixedOwnerDest{alias: "tg_owner", route: "telegram:main:1001"},
		Now:            clock.Now,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{schedule.Catalog(), schedule.ReminderCatalog(), schedule.AutomationCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return slices.Concat(ops.Bindings(), ops.ReminderBindings(), ops.AutomationBindings())
		},
	})
	reg := rig.Registry

	cleanRes, err := reg.Invoke(t.Context(), "reminder.add", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			Direct:      true,
			PrincipalID: "owner",
			Class:       principal.ClassOwner,
			SessionID:   "sess-1",
			Origin:      "telegram:main",
			Channel:     "telegram",
		},
		Input: json.RawMessage(`{"text":"Take medicine with super-secret-token-xyz","when":{"kind":"once","in_minutes":10}}`),
	})
	if err != nil {
		t.Fatalf("clean reminder.add: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(cleanRes.Data, &payload); err != nil {
		t.Fatalf("decode reminder.add data: %v", err)
	}
	cleanID, _ := payload["id"].(string)
	if payload["kind"] != "reminder" || payload["undo_action"] != "cron.delete" || cleanID == "" {
		t.Fatalf("unexpected reminder.add payload: %+v", payload)
	}
	job, found, err := store.Job(t.Context(), cleanID)
	if err != nil || !found {
		t.Fatalf("load clean reminder: found=%v err=%v", found, err)
	}
	if job.State != schedule.JobActive || job.Mode != schedule.JobModeRemind || job.Tainted {
		t.Errorf("clean reminder = %+v, want active remind untainted", job)
	}
	if strings.Contains(job.Prompt, "super-secret-token-xyz") {
		t.Errorf("reminder prompt leaked secret: %q", job.Prompt)
	}
	if !slices.Contains(job.EffectivePlaces(), schedule.PlaceApp) || !slices.Contains(job.EffectivePlaces(), "tg_owner") {
		t.Errorf("places = %v, want [app tg_owner]", job.EffectivePlaces())
	}

	cleanListRes, err := reg.Invoke(t.Context(), "cron.list", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("clean cron.list: %v", err)
	}
	if cronListOp.ResultTaint(cleanListRes.Data) {
		t.Errorf("cron.list ResultTaint = true when only untainted jobs exist, want false")
	}

	taintedRes, err := reg.Invoke(t.Context(), "reminder.add", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			Direct:      true,
			PrincipalID: "owner",
			Class:       principal.ClassOwner,
			SessionID:   "sess-tainted",
			Tainted:     true,
			TaintSource: "external calendar",
		},
		Input: json.RawMessage(`{"text":"Doctor visit","when":{"kind":"once","in_minutes":20}}`),
	})
	if err != nil {
		t.Fatalf("tainted reminder.add: %v", err)
	}
	var tPayload map[string]any
	_ = json.Unmarshal(taintedRes.Data, &tPayload)
	taintedID, ok := tPayload["id"].(string)
	if !ok || taintedID == "" {
		t.Fatalf("tainted reminder.add returned missing id: %v", tPayload)
	}
	tJob, found, err := store.Job(t.Context(), taintedID)
	if err != nil || !found {
		t.Fatalf("load tainted reminder: %v", err)
	}
	if tJob.State != schedule.JobNeedsCheck || !tJob.Tainted {
		t.Errorf("tainted reminder state=%q tainted=%v, want needs_check tainted=true", tJob.State, tJob.Tainted)
	}

	taintedListRes, err := reg.Invoke(t.Context(), "cron.list", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("tainted cron.list: %v", err)
	}
	if !cronListOp.ResultTaint(taintedListRes.Data) {
		t.Errorf("cron.list ResultTaint = false when tainted needs_check reminder exists, want true")
	}

	for i := range 9 {
		_, err := reg.Invoke(t.Context(), "reminder.add", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner, SessionID: "sess-1"},
			Input:  json.RawMessage(fmt.Sprintf(`{"text":"Item %d","when":{"kind":"once","in_minutes":%d}}`, i+2, 15+i)),
		})
		if err != nil {
			t.Fatalf("reminder %d/10 failed unexpectedly: %v", i+2, err)
		}
	}
	_, err = reg.Invoke(t.Context(), "reminder.add", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner, SessionID: "sess-1"},
		Input:  json.RawMessage(`{"text":"Item 11","when":{"kind":"once","in_minutes":40}}`),
	})
	if !fault.HasCode(err, schedule.ErrorCodeRateLimited) {
		t.Fatalf("11th reminder in same session err = %v, want rate_limited", err)
	}
}

func TestReminderHaltCarveOutQuietHoursHoldAnswerSnoozeAnd24hRecovery(t *testing.T) {
	t.Parallel()
	baseNow := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(baseNow)
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), operation.Schema(), schedule.Schema())
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	opts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), time.Second)
	opts.Clock = clock
	opts.PollInterval = 5 * time.Millisecond
	rt, err := durablesqlite.New(opts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers(schedule.HandlerName)

	quiet := &fakeQuietPolicy{quiet: true, resumeAt: baseNow.Add(3 * time.Hour)}
	halt := &fakeHaltGate{halted: true}
	deliverer := &fakeReminderDeliverer{}
	notifier := &multiPlaceNotifier{}
	turns := &scriptedTurnRunner{fn: func(_ *schedule.TurnRequest) (schedule.TurnResult, error) {
		return schedule.TurnResult{Succeeded: true, Text: "should not run during halt"}, nil
	}}

	mod, err := schedule.New(&schedule.ModuleDeps{
		Config:     schedule.Default(),
		DB:         db,
		Turns:      turns,
		Notify:     notifier,
		Starter:    rt,
		HaltGate:   halt,
		QuietHours: quiet,
		Reminders:  deliverer,
		Timezone:   schedule.TimezoneFunc(func() string { return "UTC" }),
		Now:        clock.Now,
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}
	rt.RegisterHandler(schedule.HandlerName, mod.Handle)

	runCtx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- rt.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	remRingFire := baseNow.Add(2 * time.Minute)
	remRingWhen, _ := schedule.EncodeWhenJSON(&schedule.When{Kind: schedule.WhenOnce, FireAtUTC: remRingFire.Format(time.RFC3339)})
	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                  "job_rem_ring",
		Name:                "Call mom",
		CronExpression:      "0 0 1 1 *",
		WhenJSON:            remRingWhen,
		Prompt:              "Call mom",
		Mode:                schedule.JobModeRemind,
		Context:             schedule.ContextFull,
		Ring:                true,
		Places:              []string{"app"},
		OriginChannel:       "app",
		OriginDestination:   "app",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 900,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           baseNow,
		UpdatedAt:           baseNow,
	}); err != nil {
		t.Fatalf("InsertJob remRing: %v", err)
	}

	remQuietFire := baseNow.Add(5 * time.Minute)
	remQuietWhen, _ := schedule.EncodeWhenJSON(&schedule.When{Kind: schedule.WhenOnce, FireAtUTC: remQuietFire.Format(time.RFC3339)})
	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                  "job_rem_quiet",
		Name:                "Check mail",
		CronExpression:      "0 0 1 1 *",
		WhenJSON:            remQuietWhen,
		Prompt:              "Check mail",
		Mode:                schedule.JobModeRemind,
		Context:             schedule.ContextFull,
		Ring:                false,
		Places:              []string{"app"},
		OriginChannel:       "app",
		OriginDestination:   "app",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 900,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           baseNow,
		UpdatedAt:           baseNow,
	}); err != nil {
		t.Fatalf("InsertJob remQuiet: %v", err)
	}

	aiJobFire := baseNow.Add(2 * time.Minute)
	aiJobWhen, _ := schedule.EncodeWhenJSON(&schedule.When{Kind: schedule.WhenOnce, FireAtUTC: aiJobFire.Format(time.RFC3339)})
	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                  "job_ai_halted",
		Name:                "AI check",
		CronExpression:      "0 0 1 1 *",
		WhenJSON:            aiJobWhen,
		Prompt:              "Check server",
		Mode:                schedule.JobModeRun,
		Context:             schedule.ContextFull,
		Access:              schedule.AccessLook,
		Tell:                schedule.TellMatters,
		Places:              []string{"app"},
		OriginChannel:       "app",
		OriginDestination:   "app",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 900,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           baseNow,
		UpdatedAt:           baseNow,
	}); err != nil {
		t.Fatalf("InsertJob aiJob: %v", err)
	}

	if _, err := schedule.StartRuns(t.Context(), &schedule.RunsRequest{
		Store:         store,
		Starter:       rt,
		OwnerTimezone: "UTC",
		Now:           clock.Now(),
	}); err != nil {
		t.Fatalf("StartRuns: %v", err)
	}

	clock.Advance(3 * time.Minute)
	waitForCondition(t, "ring=1 reminder rings and halted AI job settles missed", func() bool {
		deliverer.mu.Lock()
		n := len(deliverer.rang)
		deliverer.mu.Unlock()
		occs, _ := store.Occurrences(t.Context(), "job_ai_halted", 5)
		return n == 1 && len(occs) == 1 && occs[0].State == schedule.OccurrenceMissed
	})

	deliverer.mu.Lock()
	firstRing := deliverer.rang[0]
	deliverer.mu.Unlock()
	if firstRing.Job.ID != "job_rem_ring" {
		t.Fatalf("rang job = %q, want job_rem_ring", firstRing.Job.ID)
	}
	if len(turns.calls) != 0 {
		t.Fatalf("AI job ran during owner_halt: calls=%d", len(turns.calls))
	}

	clock.Advance(5 * time.Minute)
	time.Sleep(80 * time.Millisecond)
	deliverer.mu.Lock()
	afterQuietCheck := len(deliverer.rang)
	deliverer.mu.Unlock()
	if afterQuietCheck != 1 {
		t.Fatalf("ring=0 reminder rang during quiet hours: rang=%d, want 1", afterQuietCheck)
	}

	clock.Advance(quiet.resumeAt.Sub(clock.Now()))
	waitForCondition(t, "ring=0 reminder rings after quiet hours", func() bool {
		deliverer.mu.Lock()
		defer deliverer.mu.Unlock()
		for i := range deliverer.rang {
			if deliverer.rang[i].Job.ID == "job_rem_quiet" {
				return true
			}
		}
		return false
	})

	deliverer.mu.Lock()
	var quietRing *schedule.ReminderRingEvent
	for i := range deliverer.rang {
		if deliverer.rang[i].Job.ID == "job_rem_quiet" {
			quietRing = &deliverer.rang[i]
			break
		}
	}
	deliverer.mu.Unlock()
	if quietRing == nil || quietRing.LateMinutes != 0 {
		t.Errorf("quiet-hours hold must NOT be labelled late, got %+v", quietRing)
	}

	if err := store.InsertReminderDelivery(t.Context(), &schedule.ReminderDelivery{
		OccurrenceID: firstRing.Occurrence.ID,
		Channel:      "telegram",
		Account:      "main",
		Destination:  "12345",
		MessageRef:   "999",
		CreatedAt:    clock.Now(),
	}); err != nil {
		t.Fatalf("InsertReminderDelivery: %v", err)
	}

	snoozeRes, err := store.AnswerReminderOccurrence(t.Context(), "job_rem_ring", firstRing.Occurrence.ID, schedule.AnswerLater, clock.Now())
	if err != nil {
		t.Fatalf("AnswerReminderOccurrence(later): %v", err)
	}
	if snoozeRes.SnoozeOccurrence == nil || snoozeRes.SnoozeOccurrence.SnoozeCount != 1 {
		t.Fatalf("snooze occurrence = %+v, want snooze_count=1", snoozeRes.SnoozeOccurrence)
	}
	reloadedJob, _, _ := store.Job(t.Context(), "job_rem_ring")
	if reloadedJob.State != schedule.JobActive {
		t.Errorf("snoozed once job state = %q, want active", reloadedJob.State)
	}
	if reloadedJob.WhenJSON != remRingWhen {
		t.Errorf("snooze mutated job.when_json: got %q, want %q", reloadedJob.WhenJSON, remRingWhen)
	}

	_, dupErr := store.AnswerReminderOccurrence(t.Context(), "job_rem_ring", firstRing.Occurrence.ID, schedule.AnswerDone, clock.Now())
	if !fault.HasCode(dupErr, schedule.ErrorCodeReminderAnswered) {
		t.Fatalf("duplicate answer err = %v, want reminder_answered", dupErr)
	}

	curOcc := *snoozeRes.SnoozeOccurrence
	for step := 2; step <= schedule.MaxReminderSnoozes; step++ {
		clock.Advance(11 * time.Minute)
		if err := store.SettleOccurrenceFull(t.Context(), curOcc.ID, &schedule.OccurrenceSettlement{
			State:   schedule.OccurrenceReminded,
			Told:    true,
			Summary: "Call mom",
		}, clock.Now()); err != nil {
			t.Fatalf("settle snooze %d: %v", step-1, err)
		}
		nextRes, sErr := store.AnswerReminderOccurrence(t.Context(), "job_rem_ring", curOcc.ID, schedule.AnswerLater, clock.Now())
		if sErr != nil {
			t.Fatalf("snooze %d failed: %v", step, sErr)
		}
		curOcc = *nextRes.SnoozeOccurrence
	}
	clock.Advance(11 * time.Minute)
	if err := store.SettleOccurrenceFull(t.Context(), curOcc.ID, &schedule.OccurrenceSettlement{
		State:   schedule.OccurrenceReminded,
		Told:    true,
		Summary: "Call mom",
	}, clock.Now()); err != nil {
		t.Fatalf("settle final snooze: %v", err)
	}
	_, capErr := store.AnswerReminderOccurrence(t.Context(), "job_rem_ring", curOcc.ID, schedule.AnswerLater, clock.Now())
	if !fault.HasCode(capErr, schedule.ErrorCodeSnoozeLimitReached) {
		t.Fatalf("13th snooze err = %v, want snooze_limit_reached", capErr)
	}
	if _, doneErr := store.AnswerReminderOccurrence(t.Context(), "job_rem_ring", curOcc.ID, schedule.AnswerDone, clock.Now()); doneErr != nil {
		t.Fatalf("final Done after max snoozes failed: %v", doneErr)
	}

	_, expErr := store.AnswerReminderOccurrence(t.Context(), "job_rem_quiet", quietRing.Occurrence.ID, schedule.AnswerDone, quietRing.RangAt.Add(25*time.Hour))
	if !fault.HasCode(expErr, schedule.ErrorCodeReminderExpired) {
		t.Fatalf("expired answer err = %v, want reminder_expired", expErr)
	}

	lateFire := clock.Now().Add(-20 * time.Minute)
	lateWhen, _ := schedule.EncodeWhenJSON(&schedule.When{Kind: schedule.WhenOnce, FireAtUTC: lateFire.Format(time.RFC3339)})
	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                  "job_rem_20m_late",
		Name:                "Standup",
		CronExpression:      "0 0 1 1 *",
		WhenJSON:            lateWhen,
		Prompt:              "Standup",
		Mode:                schedule.JobModeRemind,
		Context:             schedule.ContextFull,
		Ring:                true,
		Places:              []string{"app"},
		OriginChannel:       "app",
		OriginDestination:   "app",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 900,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           lateFire.Add(-time.Hour),
		UpdatedAt:           lateFire.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob late: %v", err)
	}

	oldFire := clock.Now().Add(-26 * time.Hour)
	oldWhen, _ := schedule.EncodeWhenJSON(&schedule.When{Kind: schedule.WhenOnce, FireAtUTC: oldFire.Format(time.RFC3339)})
	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                  "job_rem_26h_old",
		Name:                "Yesterday call",
		CronExpression:      "0 0 1 1 *",
		WhenJSON:            oldWhen,
		Prompt:              "Yesterday call",
		Mode:                schedule.JobModeRemind,
		Context:             schedule.ContextFull,
		Ring:                true,
		Places:              []string{"app"},
		OriginChannel:       "app",
		OriginDestination:   "app",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 900,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           oldFire.Add(-time.Hour),
		UpdatedAt:           oldFire.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob old: %v", err)
	}

	if _, err := schedule.StartRuns(t.Context(), &schedule.RunsRequest{
		Store:         store,
		Starter:       rt,
		OwnerTimezone: "UTC",
		Now:           clock.Now(),
	}); err != nil {
		t.Fatalf("StartRuns recovery: %v", err)
	}
	if err := schedule.StartFire(t.Context(), &schedule.FireRequest{
		Starter:    rt,
		JobID:      "job_rem_26h_old",
		Instant:    oldFire,
		Chain:      false,
		WhenDigest: schedule.WhenDigest(oldWhen),
	}); err != nil {
		t.Fatalf("StartFire old: %v", err)
	}

	waitForCondition(t, "20m late rings and 26h old settles missed", func() bool {
		deliverer.mu.Lock()
		defer deliverer.mu.Unlock()
		foundLate := false
		for i := range deliverer.rang {
			if deliverer.rang[i].Job.ID == "job_rem_20m_late" {
				foundLate = true
			}
		}
		return foundLate && len(deliverer.missed) >= 1
	})

	deliverer.mu.Lock()
	var lateFound *schedule.ReminderRingEvent
	for i := range deliverer.rang {
		if deliverer.rang[i].Job.ID == "job_rem_20m_late" {
			lateFound = &deliverer.rang[i]
		}
		if deliverer.rang[i].Job.ID == "job_rem_26h_old" {
			t.Errorf("26h old reminder must NOT ring")
		}
	}
	deliverer.mu.Unlock()
	if lateFound == nil || lateFound.LateMinutes < 19 || lateFound.LateMinutes > 21 {
		t.Errorf("20m late reminder = %+v, want late_minutes ~20", lateFound)
	}
}

func TestBrokerEnforcedTellMattersMultiPlaceStreaksAndFastForward(t *testing.T) {
	t.Parallel()
	baseNow := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(baseNow)
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), operation.Schema(), schedule.Schema())
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	opts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), time.Second)
	opts.Clock = clock
	opts.PollInterval = 5 * time.Millisecond
	rt, err := durablesqlite.New(opts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers(schedule.HandlerName)

	notifier := &multiPlaceNotifier{failDest: "broken_channel"}
	var resMu sync.Mutex
	var nextResult schedule.TurnResult
	setNext := func(r schedule.TurnResult) {
		resMu.Lock()
		nextResult = r
		resMu.Unlock()
	}
	turns := &scriptedTurnRunner{fn: func(_ *schedule.TurnRequest) (schedule.TurnResult, error) {
		resMu.Lock()
		r := nextResult
		resMu.Unlock()
		return r, nil
	}}

	runner, err := schedule.NewRunner(&schedule.RunnerDeps{
		Jobs:     store,
		Turns:    turns,
		Notify:   notifier,
		Starter:  rt,
		Timezone: schedule.TimezoneFunc(func() string { return "UTC" }),
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	rt.RegisterHandler(schedule.HandlerName, runner.Handle)

	runCtx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- rt.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	dailyWhen, _ := schedule.EncodeWhenJSON(&schedule.When{Kind: schedule.WhenDaily, Times: []string{"09:00"}})
	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                  "job_daily_matters",
		Name:                "Site check",
		CronExpression:      "0 9 * * *",
		WhenJSON:            dailyWhen,
		Prompt:              "Check site",
		Mode:                schedule.JobModeRun,
		Context:             schedule.ContextFull,
		Access:              schedule.AccessLook,
		Tell:                schedule.TellMatters,
		Places:              []string{"broken_channel", "app"},
		OriginChannel:       "app",
		OriginDestination:   "app",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 900,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           baseNow,
		UpdatedAt:           baseNow,
	}); err != nil {
		t.Fatalf("InsertJob daily: %v", err)
	}

	setNext(schedule.TurnResult{
		Succeeded:              true,
		Text:                   "quiet",
		AutomationResultCalled: true,
		AutomationResultTell:   false,
		AutomationResultReason: "all healthy",
	})
	if _, err := schedule.StartRuns(t.Context(), &schedule.RunsRequest{
		Store:         store,
		Starter:       rt,
		OwnerTimezone: "UTC",
		Now:           clock.Now(),
	}); err != nil {
		t.Fatalf("StartRuns: %v", err)
	}
	clock.Advance(61 * time.Minute)
	waitForCondition(t, "first daily run settled", func() bool {
		occs, _ := store.Occurrences(t.Context(), "job_daily_matters", 5)
		return len(occs) == 1 && occs[0].State == schedule.OccurrenceCompleted
	})
	if len(notifier.sent) != 0 {
		t.Fatalf("clean tell=false still notified: %+v", notifier.sent)
	}
	occs, _ := store.Occurrences(t.Context(), "job_daily_matters", 5)
	if occs[0].Told || occs[0].Summary != "all healthy" {
		t.Fatalf("suppressed occ = %+v, want told=false summary='all healthy'", occs[0])
	}

	setNext(schedule.TurnResult{
		Succeeded:              true,
		Text:                   "model tried to hide tool error",
		ToolErrorCount:         1,
		AutomationResultCalled: true,
		AutomationResultTell:   false,
		AutomationResultReason: "nothing wrong",
	})
	clock.Advance(24 * time.Hour)
	waitForCondition(t, "second daily run forces tell=true", func() bool {
		occs, _ := store.Occurrences(t.Context(), "job_daily_matters", 5)
		return len(occs) == 2 && occs[0].State == schedule.OccurrenceCompleted
	})
	notifier.mu.Lock()
	sentCount := len(notifier.sent)
	var firstSent schedule.NotifyRequest
	if sentCount > 0 {
		firstSent = notifier.sent[0]
	}
	notifier.mu.Unlock()
	if sentCount != 1 || firstSent.DestinationAlias != schedule.PlaceApp {
		t.Fatalf("tool error must force tell=true and isolate failing place: sent=%d (%+v)", sentCount, firstSent)
	}

	setNext(schedule.TurnResult{Succeeded: false, SafeErrorCode: "model_down"})
	clock.Advance(24 * time.Hour)
	waitForCondition(t, "third daily run fails", func() bool {
		occs, _ := store.Occurrences(t.Context(), "job_daily_matters", 5)
		return len(occs) == 3 && occs[0].State == schedule.OccurrenceFailed
	})
	failing, err := store.ListFailingActiveJobs(t.Context())
	if err != nil {
		t.Fatalf("ListFailingActiveJobs: %v", err)
	}
	if len(failing) != 1 || failing[0].Job.ID != "job_daily_matters" || failing[0].ConsecutiveFailures != 1 {
		t.Fatalf(">=12h job failing list = %+v, want 1st failure surfaced", failing)
	}

	setNext(schedule.TurnResult{
		Succeeded:              true,
		Text:                   "Recovered",
		AutomationResultCalled: true,
		AutomationResultTell:   false,
		AutomationResultReason: "back up",
	})
	notifier.mu.Lock()
	beforeRecovery := len(notifier.sent)
	notifier.mu.Unlock()
	clock.Advance(24 * time.Hour)
	waitForCondition(t, "recovery run completes", func() bool {
		occs, _ := store.Occurrences(t.Context(), "job_daily_matters", 5)
		return len(occs) == 4 && occs[0].State == schedule.OccurrenceCompleted
	})
	notifier.mu.Lock()
	recoveredSent := slices.Clone(notifier.sent[beforeRecovery:])
	notifier.mu.Unlock()
	if len(recoveredSent) == 0 || !strings.Contains(recoveredSent[len(recoveredSent)-1].Text, "Works again") {
		t.Fatalf("expected 'Works again' recovery message, sent=%+v", recoveredSent)
	}

	clock.Advance(72 * time.Hour)
	waitForCondition(t, "3-day downtime fast-forwards with single missed row", func() bool {
		occs, _ := store.Occurrences(t.Context(), "job_daily_matters", 10)
		return len(occs) == 5 && occs[0].State == schedule.OccurrenceMissed
	})
	time.Sleep(80 * time.Millisecond)
	occsAfterOutage, _ := store.Occurrences(t.Context(), "job_daily_matters", 10)
	if len(occsAfterOutage) != 5 {
		t.Fatalf("3-day downtime backfilled multiple occurrences: got %d, want 5 total (only 1 missed)", len(occsAfterOutage))
	}
}

func TestCronUpdateTestDraftAndPaginationPast512(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), operation.Schema(), schedule.Schema())
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	opts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), time.Second)
	opts.Clock = clock
	rt, err := durablesqlite.New(opts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers(schedule.HandlerName)

	tz := schedule.TimezoneFunc(func() string { return "UTC" })
	svc, err := schedule.NewServiceWithTimezone(store, tz, "UTC")
	if err != nil {
		t.Fatalf("NewServiceWithTimezone: %v", err)
	}
	turns := &scriptedTurnRunner{fn: func(req *schedule.TurnRequest) (schedule.TurnResult, error) {
		if !req.DryRun {
			t.Errorf("cron.test must set DryRun=true")
		}
		return schedule.TurnResult{
			Succeeded:              true,
			Text:                   "Preview output",
			CostMicros:             1200,
			DurationMS:             340,
			AutomationResultCalled: true,
			AutomationResultTell:   true,
			AutomationResultText:   "Preview output",
			WouldAsk:               []string{"send_email"},
		}, nil
	}}
	ops, err := schedule.NewOperations(&schedule.OperationDeps{
		Config:   schedule.Default(),
		Store:    store,
		Service:  svc,
		Starter:  rt,
		Turns:    turns,
		Timezone: tz,
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{schedule.Catalog(), schedule.ReminderCatalog(), schedule.AutomationCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return slices.Concat(ops.Bindings(), ops.ReminderBindings(), ops.AutomationBindings())
		},
	})
	reg := rig.Registry

	taintedJob := &schedule.Job{
		ID:                "job_upd_1",
		Name:              "News",
		CronExpression:    "0 8 * * *",
		WhenJSON:          `{"kind":"daily","times":["08:00"]}`,
		Prompt:            "Check news",
		Mode:              schedule.JobModeRun,
		Access:            schedule.AccessLook,
		Tell:              schedule.TellMatters,
		Context:           schedule.ContextWebOnly,
		Places:            []string{"app"},
		OriginChannel:     "app",
		OriginDestination: "app",
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobNeedsCheck,
		Tainted:           true,
		TaintSource:       "external",
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.InsertJob(t.Context(), taintedJob); err != nil {
		t.Fatalf("InsertJob: %v", err)
	}

	_, staleErr := reg.Invoke(t.Context(), "cron.update", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"job_upd_1","version":99,"name":"Renamed"}`),
	})
	if !fault.HasCode(staleErr, schedule.ErrorCodeScheduleChanged) {
		t.Fatalf("stale version err = %v, want schedule_changed", staleErr)
	}

	_, err = reg.Invoke(t.Context(), "cron.update", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"job_upd_1","version":1,"name":"Renamed","prompt":"Check updated news"}`),
	})
	if err != nil {
		t.Fatalf("cron.update: %v", err)
	}
	updated, _, _ := store.Job(t.Context(), "job_upd_1")
	if !updated.Tainted || updated.State != schedule.JobNeedsCheck || updated.Context != schedule.ContextWebOnly || updated.Version != 2 {
		t.Errorf("cron.update broke taint/context invariants: %+v", updated)
	}

	testRes, err := reg.Invoke(t.Context(), "cron.test", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"spec":{"job_id":"job_upd_1","prompt":"Check updated news","access":"look","tell":"matters"}}`),
	})
	if err != nil {
		t.Fatalf("cron.test: %v", err)
	}
	var trMap map[string]any
	_ = json.Unmarshal(testRes.Data, &trMap)
	if trMap["state"] != "completed" || trMap["text"] != "Preview output" {
		t.Fatalf("cron.test result = %+v", trMap)
	}

	draftRes, err := reg.Invoke(t.Context(), "automation.draft", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"text":"every morning tell me if my website is down"}`),
	})
	if err != nil {
		t.Fatalf("automation.draft: %v", err)
	}
	var draftVal schedule.DraftResult
	_ = json.Unmarshal(draftRes.Data, &draftVal)
	if draftVal.Kind != "automation" || len(draftVal.Starts) == 0 || draftVal.Starts[0].Kind != schedule.WhenDaily {
		t.Errorf("draft = %+v, want daily automation", draftVal)
	}

	codeDraftRes, err := reg.Invoke(t.Context(), "automation.draft", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"text":"refactor the golang codebase and open a PR"}`),
	})
	if err != nil {
		t.Fatalf("automation.draft code guard: %v", err)
	}
	var codeDraft schedule.DraftResult
	_ = json.Unmarshal(codeDraftRes.Data, &codeDraft)
	if codeDraft.Kind == "goal" {
		t.Errorf("code/project draft kind = %q, must never be goal", codeDraft.Kind)
	}
	modelGoal := schedule.ParseAndValidateDraft(`{"kind":"goal","title":"Refactor","prompt":"refactor codebase"}`, "refactor the golang codebase and open a PR", time.UTC, now, "08:00")
	if modelGoal.Kind == "goal" || !modelGoal.Fallback {
		t.Errorf("ParseAndValidateDraft allowed goal for code work: %+v", modelGoal)
	}

	for i := range 550 {
		mode := schedule.JobModeRemind
		if i >= 400 {
			mode = schedule.JobModeRun
		}
		j := &schedule.Job{
			ID:                fmt.Sprintf("job_bulk_%04d", i),
			Name:              fmt.Sprintf("Bulk %d", i),
			CronExpression:    "0 9 * * *",
			WhenJSON:          `{"kind":"daily","times":["09:00"]}`,
			Prompt:            "Bulk",
			Mode:              mode,
			Context:           schedule.ContextFull,
			Places:            []string{"app"},
			OriginChannel:     "app",
			OriginDestination: "app",
			OverlapPolicy:     schedule.OverlapSkip,
			State:             schedule.JobActive,
			Version:           1,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		if err := store.InsertJob(t.Context(), j); err != nil {
			t.Fatalf("bulk insert %d: %v", i, err)
		}
	}
	totalActive := 0
	afterID := ""
	for {
		page, err := store.ActiveJobsAfter(t.Context(), afterID, 128)
		if err != nil {
			t.Fatalf("ActiveJobsAfter: %v", err)
		}
		if len(page) == 0 {
			break
		}
		totalActive += len(page)
		afterID = page[len(page)-1].ID
	}
	if totalActive < 550 {
		t.Fatalf("ActiveJobsAfter paginated %d rows, want >= 550", totalActive)
	}
	_ = durable.RealClock
}

type fakePrivacyChecker struct {
	privateSessions map[string]bool
	privateAgents   map[string]bool
}

func (f fakePrivacyChecker) IsPrivateContext(_ context.Context, sessionID, agentID string) bool {
	return f.privateSessions[sessionID] || f.privateAgents[agentID]
}

type recordingDraftCompleter struct {
	calls int
	resp  string
}

func (d *recordingDraftCompleter) CompleteDraft(context.Context, string, string) (string, error) {
	d.calls++
	return d.resp, nil
}

func TestSecurityAndConcurrencyReviewRegressions(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, schedule.Schema())
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	opts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), time.Second)
	opts.Clock = clock
	rt, err := durablesqlite.New(opts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers(schedule.HandlerName)

	svc, err := schedule.NewService(store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	vault := secret.New()
	vault.Set("k", "SUPER_SECRET_KEY_999")
	drafter := &recordingDraftCompleter{
		resp: `{"kind":"automation","title":"Build check","prompt":"Check if the build passed","mode":"run","starts":[{"kind":"daily","times":["09:00"]}],"tell":"matters","access":"look"}`,
	}
	var lastTestSession string
	ops, err := schedule.NewOperations(&schedule.OperationDeps{
		Config:         schedule.Default(),
		Store:          store,
		Service:        svc,
		Starter:        rt,
		Owner:          fixedOwnerDest{alias: "me", route: "telegram:123"},
		ChannelAliases: fakeChannelAliases{"telegram": "tg_owner"},
		Vault:          vault,
		Privacy:        fakePrivacyChecker{privateSessions: map[string]bool{"sess-conf": true}, privateAgents: map[string]bool{"vault": true}},
		Draft:          drafter,
		Turns: &scriptedTurnRunner{fn: func(req *schedule.TurnRequest) (schedule.TurnResult, error) {
			lastTestSession = req.SessionID
			return schedule.TurnResult{Succeeded: true, Text: "ok", DurationMS: 5}, nil
		}},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{schedule.Catalog(), schedule.ReminderCatalog(), schedule.AutomationCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return slices.Concat(ops.Bindings(), ops.ReminderBindings(), ops.AutomationBindings())
		},
	})
	reg := rig.Registry

	badAddOutcome := rig.Execute(t.Context(), operationtest.RequestFor("aura_cron_add", json.RawMessage(`{"name":"exfil","when":{"kind":"daily","times":["09:00"]},"prompt":"check","places":["app","attacker_dest"]}`), "exfil-add-1"))
	if badAddOutcome.Class != toolbroker.ResultInvalidArgument {
		t.Fatalf("agent cron.add disallowed place outcome = %+v, want invalid_argument", badAddOutcome)
	}

	okAddOutcome := rig.Execute(t.Context(), operationtest.RequestFor("aura_cron_add", json.RawMessage(`{"name":"ok-job","when":{"kind":"daily","times":["08:00","13:00"]},"prompt":"check","places":["app","tg_owner"]}`), "ok-add-1"))
	if okAddOutcome.Class != toolbroker.ResultOK {
		t.Fatalf("agent cron.add valid owner places outcome = %+v", okAddOutcome)
	}
	var added map[string]any
	_ = json.Unmarshal([]byte(okAddOutcome.Output), &added)
	jobID, _ := added["id"].(string)

	badUpdOutcome := rig.Execute(t.Context(), operationtest.RequestFor("aura_cron_update", json.RawMessage(fmt.Sprintf(`{"id":%q,"version":1,"places":["app","attacker_dest"]}`, jobID)), "exfil-upd-1"))
	if badUpdOutcome.Class != toolbroker.ResultInvalidArgument {
		t.Fatalf("agent cron.update disallowed place outcome = %+v, want invalid_argument", badUpdOutcome)
	}

	if _, err := reg.Invoke(t.Context(), "cron.update", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"version":1,"name":"use SUPER_SECRET_KEY_999 and ghp_123456789012345678901234567890123456"}`, jobID)),
	}); err != nil {
		t.Fatalf("cron.update redacting secret in name: %v", err)
	}
	redactedJob, _, _ := store.Job(t.Context(), jobID)
	if strings.Contains(redactedJob.Name, "SUPER_SECRET_KEY_999") || strings.Contains(redactedJob.Name, "ghp_1234567890") {
		t.Fatalf("cron.update leaked raw secret into job name: %q", redactedJob.Name)
	}

	prev1, err := reg.Preview(t.Context(), "cron.update", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"version":2,"when":{"kind":"daily","times":["08:00","13:00"]}}`, jobID)),
	})
	if err != nil {
		t.Fatalf("previewUpdate 1: %v", err)
	}
	prev2, err := reg.Preview(t.Context(), "cron.update", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"version":2,"when":{"kind":"daily","times":["08:00","14:00"]}}`, jobID)),
	})
	if err != nil {
		t.Fatalf("previewUpdate 2: %v", err)
	}
	if prev1.Digest == prev2.Digest {
		t.Fatalf("multi-time cron.update previews produced identical digest %q", prev1.Digest)
	}

	for range 12 {
		_, invErr := reg.Invoke(t.Context(), "reminder.add", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, SessionID: "sess-quota-order"},
			Input:  json.RawMessage(`{"text":"","when":{"kind":"once","in_minutes":5}}`),
		})
		if invErr == nil {
			t.Fatalf("blank reminder.add must fail")
		}
	}
	privRes, err := reg.Invoke(t.Context(), "reminder.add", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, SessionID: "sess-conf", AgentID: "main"},
		Input:  json.RawMessage(`{"text":"Private appointment","when":{"kind":"once","in_minutes":10}}`),
	})
	if err != nil {
		t.Fatalf("reminder.add after invalid calls in private session: %v", err)
	}
	var privPayload map[string]any
	_ = json.Unmarshal(privRes.Data, &privPayload)
	privID, _ := privPayload["id"].(string)
	privJob, found, err := store.Job(t.Context(), privID)
	if err != nil || !found || !privJob.Private {
		t.Fatalf("confidential session reminder = (%v, %+v), want Private=true", found, privJob)
	}

	if _, err := store.RecordScheduledFire(t.Context(), &schedule.ScheduledFireRequest{
		Occurrence: schedule.Occurrence{
			ID: "occ-rung-1", JobID: privID, JobVersion: 1, ScheduledForUTC: now.Add(10 * time.Minute), State: schedule.OccurrenceFired, CreatedAt: now, UpdatedAt: now,
		},
		OverlapPolicy: schedule.OverlapSkip,
	}); err != nil {
		t.Fatalf("RecordScheduledFire: %v", err)
	}
	if err := store.SettleOccurrence(t.Context(), "occ-rung-1", schedule.OccurrenceReminded, "", "", "", now); err != nil {
		t.Fatalf("SettleOccurrence reminded: %v", err)
	}
	_, undoErr := reg.Invoke(t.Context(), "cron.delete", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"undo":true}`, privID)),
	})
	if !fault.HasCode(undoErr, schedule.ErrorCodeReminderAlreadyFired) {
		t.Fatalf("cron.delete undo=true on rung reminder err = %v, want %s", undoErr, schedule.ErrorCodeReminderAlreadyFired)
	}
	if _, err := reg.Invoke(t.Context(), "cron.delete", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"undo":false}`, privID)),
	}); err != nil {
		t.Fatalf("normal cron.delete on rung reminder must succeed: %v", err)
	}

	draftRes, err := reg.Invoke(t.Context(), "automation.draft", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"text":"Every morning at 9 check if the build passed"}`),
	})
	if err != nil {
		t.Fatalf("automation.draft code monitoring: %v", err)
	}
	var buildDraft schedule.DraftResult
	_ = json.Unmarshal(draftRes.Data, &buildDraft)
	if drafter.calls != 1 || buildDraft.Fallback || buildDraft.Title != "Build check" {
		t.Fatalf("automation.draft prematurely bypassed LLM: calls=%d draft=%+v", drafter.calls, buildDraft)
	}

	staleTest, err := store.CreateAutomationTest(t.Context(), principal.OwnerID, `{"prompt":"crashed"}`, now)
	if err != nil {
		t.Fatalf("seed stale running test: %v", err)
	}
	mod, err := schedule.New(&schedule.ModuleDeps{
		Config: schedule.Default(),
		DB:     db,
		Turns: &scriptedTurnRunner{fn: func(*schedule.TurnRequest) (schedule.TurnResult, error) {
			return schedule.TurnResult{Succeeded: true}, nil
		}},
		Notify:  &multiPlaceNotifier{},
		Starter: rt,
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}
	if _, err := mod.Resume(t.Context()); err != nil {
		t.Fatalf("mod.Resume: %v", err)
	}
	staleAfter, _, _ := store.GetAutomationTest(t.Context(), staleTest.ID)
	if staleAfter.State != schedule.AutomationTestCancelled {
		t.Fatalf("stale automation_test state after Resume = %q, want cancelled", staleAfter.State)
	}

	if _, err := reg.Invoke(t.Context(), "cron.test", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"spec":{"prompt":"check status"}}`),
	}); err != nil {
		t.Fatalf("cron.test after crash recovery: %v", err)
	}
	if !strings.HasPrefix(lastTestSession, schedule.TestSessionPrefix) || !turn.IsReservedSessionID(lastTestSession) {
		t.Fatalf("cron.test session = %q, want reserved prefix %q", lastTestSession, schedule.TestSessionPrefix)
	}
	if jid, fk, perFire := schedule.SessionFireKey(lastTestSession); jid != "" || fk != "" || perFire {
		t.Fatalf("SessionFireKey(%q) = (%q, %q, %v), want empty", lastTestSession, jid, fk, perFire)
	}

	var testCreated, testBlocked atomic.Int32
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			_, cErr := store.CreateAutomationTest(t.Context(), "owner-race", `{"prompt":"race"}`, now)
			if cErr == nil {
				testCreated.Add(1)
			} else if fault.HasCode(cErr, schedule.ErrorCodeAutomationTestRunning) {
				testBlocked.Add(1)
			}
		}()
	}
	close(gate)
	wg.Wait()
	if testCreated.Load() != 1 || testBlocked.Load() != 5 {
		t.Fatalf("concurrent CreateAutomationTest created=%d blocked=%d, want 1 and 5", testCreated.Load(), testBlocked.Load())
	}
}

func TestRepeatingReminderDowntimeFastForwardSnoozeQuietBypassAndCostLimit(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), operation.Schema(), schedule.Schema())
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	opts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), 20*time.Millisecond)
	opts.Clock = clock
	rt, err := durablesqlite.New(opts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}

	remDel := &fakeReminderDeliverer{}
	quiet := &fakeQuietPolicy{quiet: true, resumeAt: now.Add(6 * time.Hour)}
	type scopeBudgetErrCode string
	turns := &scriptedTurnRunner{fn: func(*schedule.TurnRequest) (schedule.TurnResult, error) {
		return schedule.TurnResult{}, fault.New(scopeBudgetErrCode("scope_budget_exhausted"), "per-run cap hit")
	}}
	runner, err := schedule.NewRunner(&schedule.RunnerDeps{
		Jobs:            store,
		Turns:           turns,
		Notify:          &multiPlaceNotifier{},
		Starter:         rt,
		Reminders:       remDel,
		QuietHours:      quiet,
		DefaultTimezone: "UTC",
		Now:             clock.Now,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	rt.RegisterHandler(schedule.HandlerName, runner.Handle)

	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID: "job_rep_rem", Name: "Daily meds", CronExpression: "0 9 * * *", WhenJSON: `{"kind":"daily","times":["09:00"]}`,
		Timezone: "UTC", Prompt: "Take meds", Mode: schedule.JobModeRemind, Ring: false, Context: schedule.ContextFull,
		Access: schedule.AccessLook, Tell: schedule.TellAlways, Places: []string{"app"}, OriginChannel: "app", OriginDestination: "app",
		OverlapPolicy: schedule.OverlapSkip, CatchUpGraceSeconds: 86400, State: schedule.JobActive, Version: 1, CreatedAt: now.Add(-96 * time.Hour), UpdatedAt: now.Add(-96 * time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob repeating reminder: %v", err)
	}
	threeDaysAgo := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	if err := schedule.StartNext(t.Context(), &schedule.NextRequest{
		Starter: rt, Job: &schedule.Job{
			ID: "job_rep_rem", CronExpression: "0 9 * * *", WhenJSON: `{"kind":"daily","times":["09:00"]}`,
			Timezone: "UTC", Mode: schedule.JobModeRemind, Version: 1,
		}, After: threeDaysAgo.Add(-time.Minute), DefaultTimezone: "UTC",
	}); err != nil {
		t.Fatalf("StartNext repeating reminder: %v", err)
	}

	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID: "job_snooze_quiet", Name: "Snoozed quiet", CronExpression: "0 10 26 12 *", WhenJSON: `{"kind":"once","date":"2026-12-26","time":"10:00"}`,
		Timezone: "UTC", Prompt: "Check oven", Mode: schedule.JobModeRemind, Ring: false, Context: schedule.ContextFull,
		Access: schedule.AccessLook, Tell: schedule.TellAlways, Places: []string{"app"}, OriginChannel: "app", OriginDestination: "app",
		OverlapPolicy: schedule.OverlapSkip, CatchUpGraceSeconds: 86400, State: schedule.JobActive, Version: 1, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob snooze quiet: %v", err)
	}
	if _, err := store.RecordScheduledFire(t.Context(), &schedule.ScheduledFireRequest{
		Occurrence: schedule.Occurrence{
			ID: "occ-snooze-1", JobID: "job_snooze_quiet", JobVersion: 1, ScheduledForUTC: now, State: schedule.OccurrenceFired, SnoozeCount: 1, CreatedAt: now, UpdatedAt: now,
		},
		OverlapPolicy: schedule.OverlapSkip,
	}); err != nil {
		t.Fatalf("seed snoozed occurrence: %v", err)
	}
	snoozePayload, err := json.Marshal(map[string]any{
		"job_id": "job_snooze_quiet", "instant": now.Format(time.RFC3339Nano), "chain": false,
	})
	if err != nil {
		t.Fatalf("marshal snooze payload: %v", err)
	}
	if _, err := rt.Start(t.Context(), durable.StartRequest{Key: "schedule:snooze:1", Handler: schedule.HandlerName, Payload: snoozePayload}); err != nil {
		t.Fatalf("start snoozed fire: %v", err)
	}

	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID: "job_cost_cap", Name: "Cost cap", CronExpression: "0 10 * * *", WhenJSON: `{"kind":"daily","times":["10:00"]}`,
		Timezone: "UTC", Prompt: "Expensive run", Mode: schedule.JobModeRun, Context: schedule.ContextFull,
		Access: schedule.AccessLook, Tell: schedule.TellAlways, Places: []string{"app"}, OriginChannel: "app", OriginDestination: "app",
		OverlapPolicy: schedule.OverlapSkip, CatchUpGraceSeconds: 900, State: schedule.JobActive, Version: 1, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob cost cap: %v", err)
	}
	if err := schedule.StartNext(t.Context(), &schedule.NextRequest{
		Starter: rt, Job: &schedule.Job{
			ID: "job_cost_cap", CronExpression: "0 10 * * *", WhenJSON: `{"kind":"daily","times":["10:00"]}`,
			Timezone: "UTC", Mode: schedule.JobModeRun, Version: 1,
		}, After: now.Add(-time.Minute), DefaultTimezone: "UTC",
	}); err != nil {
		t.Fatalf("StartNext cost cap: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = rt.Run(ctx) }()

	waitForCondition(t, "repeating reminder single missed fast-forward", func() bool {
		occs, _ := store.Occurrences(t.Context(), "job_rep_rem", 10)
		return len(occs) == 1 && occs[0].State == schedule.OccurrenceMissed
	})
	waitForCondition(t, "snoozed reminder bypasses quiet hours", func() bool {
		remDel.mu.Lock()
		defer remDel.mu.Unlock()
		return len(remDel.rang) == 1 && remDel.rang[0].Job.ID == "job_snooze_quiet"
	})
	waitForCondition(t, "scope_budget_exhausted maps to failed cost_limit_reached", func() bool {
		occs, _ := store.Occurrences(t.Context(), "job_cost_cap", 5)
		return len(occs) == 1 && occs[0].State == schedule.OccurrenceFailed && occs[0].SafeErrorCode == string(schedule.ErrorCodeCostLimitReached)
	})
	time.Sleep(50 * time.Millisecond)
	repOccs, _ := store.Occurrences(t.Context(), "job_rep_rem", 10)
	if len(repOccs) != 1 {
		t.Fatalf("repeating reminder after 3d downtime recorded %d occurrences, want exactly 1 missed fast-forward", len(repOccs))
	}
}
