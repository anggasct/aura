package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestMigration173BackfillsPureOneOffRemindersWithoutTouchingGoalWatchers(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "mig173.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	all := Migrations()
	var upTo172 []sqlite.Migration
	for _, m := range all {
		if m.Version <= 172 {
			upTo172 = append(upTo172, m)
		}
	}
	if err := sqlite.Migrate(t.Context(), db, upTo172); err != nil {
		t.Fatalf("Migrate up to 172: %v", err)
	}
	now := "2026-12-26T10:00:00Z"
	future := "2026-12-27T09:00:00Z"

	longPrompt := strings.Repeat("a", 340)
	longTriggerID := "12345678-1234-4123-8123-1234567890ab"
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO proactive_trigger (
			id, name, kind, state, source, condition_json, priority, schedule_expr,
			fire_at, expires_at, cooldown_seconds, last_evaluated_at, last_fired_at,
			fire_count, consumer_ref, delivery_mode, last_state_key, created_at, updated_at
		) VALUES
			(?, ?, 'one_off', 'active', 'personal', '{}', 'info', '', ?, '', 0, '', '', 0, '', 'notify', '', ?, ?),
			('tr_goal_watch', 'Goal watcher', 'one_off', 'active', 'web', '{}', 'info', '', ?, '', 0, '', '', 0, 'goal:g1:slot1', 'handoff', '', ?, ?),
			('tr_cond_rem', 'With predicate', 'one_off', 'active', 'email', '{"predicates":[{"field":"title","op":"contains","value":"x"}]}', 'info', '', ?, '', 0, '', '', 0, '', 'notify', '', ?, ?)
	`, longTriggerID, longPrompt, future, now, now, future, now, now, future, now, now); err != nil {
		t.Fatalf("seed proactive_trigger: %v", err)
	}

	if err := sqlite.Migrate(t.Context(), db, all); err != nil {
		t.Fatalf("Migrate to latest (173): %v", err)
	}

	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	jobs, err := store.ListAllJobs(t.Context())
	if err != nil {
		t.Fatalf("ListAllJobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("migrated jobs count = %d, want exactly 1 pure reminder (got %+v)", len(jobs), jobs)
	}
	if jobs[0].Mode != schedule.JobModeRemind || len([]rune(jobs[0].Prompt)) != 300 {
		t.Errorf("migrated reminder = mode:%q len(prompt):%d, want remind and 300 runes", jobs[0].Mode, len([]rune(jobs[0].Prompt)))
	}
	if len(jobs[0].ID) > 20 || !strings.HasPrefix(jobs[0].ID, "rem_") {
		t.Errorf("migrated reminder id = %q (len %d), want compact <=20 chars starting with rem_", jobs[0].ID, len(jobs[0].ID))
	}
	tgCallback := "rmd:cron-" + jobs[0].ID + "-20261227T090000:l"
	if len(tgCallback) > 64 {
		t.Errorf("migrated reminder Telegram callback_data len = %d (%q), exceeds 64 bytes", len(tgCallback), tgCallback)
	}

	var pureState, goalState, condState string
	_ = db.QueryRowContext(t.Context(), `SELECT state FROM proactive_trigger WHERE id = ?`, longTriggerID).Scan(&pureState)
	_ = db.QueryRowContext(t.Context(), `SELECT state FROM proactive_trigger WHERE id = 'tr_goal_watch'`).Scan(&goalState)
	_ = db.QueryRowContext(t.Context(), `SELECT state FROM proactive_trigger WHERE id = 'tr_cond_rem'`).Scan(&condState)
	if pureState != proactive.TriggerStateFired {
		t.Errorf("pure reminder source trigger state = %q, want fired", pureState)
	}
	if goalState != proactive.TriggerStateActive {
		t.Errorf("goal watcher trigger state = %q, want untouched active", goalState)
	}
	if condState != proactive.TriggerStateActive {
		t.Errorf("predicate trigger state = %q, want untouched active", condState)
	}
}

func TestAppHaltCancellerPreservesReminderRunsAndCancelsAIJobsAndTests(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                "job_rem_keep",
		Name:              "Keep reminder",
		CronExpression:    "0 9 * * *",
		WhenJSON:          `{"kind":"daily","times":["09:00"]}`,
		Prompt:            "Take medicine",
		Mode:              schedule.JobModeRemind,
		Context:           schedule.ContextFull,
		Places:            []string{"app"},
		OriginChannel:     "app",
		OriginDestination: "app",
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobActive,
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatalf("InsertJob remind: %v", err)
	}
	if err := store.InsertJob(t.Context(), &schedule.Job{
		ID:                "job_run_stop",
		Name:              "Stop AI job",
		CronExpression:    "0 9 * * *",
		WhenJSON:          `{"kind":"daily","times":["09:00"]}`,
		Prompt:            "Check site",
		Mode:              schedule.JobModeRun,
		Context:           schedule.ContextFull,
		Access:            schedule.AccessLook,
		Tell:              schedule.TellMatters,
		Places:            []string{"app"},
		OriginChannel:     "app",
		OriginDestination: "app",
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobActive,
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatalf("InsertJob run: %v", err)
	}

	remPayload := []byte(`{"job_id":"job_rem_keep"}`)
	runPayload := []byte(`{"job_id":"job_run_stop"}`)
	malformedPayload := []byte(`not-valid-json{`)
	nowStr := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES
			('schedule/job_rem_keep/1', 'schedule', ?, 'running', ?, ?),
			('schedule/job_run_stop/1', 'schedule', ?, 'running', ?, ?),
			('schedule/malformed/1', 'schedule', ?, 'running', ?, ?)
	`, remPayload, nowStr, nowStr, runPayload, nowStr, nowStr, malformedPayload, nowStr, nowStr); err != nil {
		t.Fatalf("seed durable_run: %v", err)
	}
	testRow, err := store.CreateAutomationTest(t.Context(), principal.OwnerID, `{"prompt":"check"}`, now)
	if err != nil {
		t.Fatalf("CreateAutomationTest: %v", err)
	}

	schedMod, err := schedule.New(&schedule.ModuleDeps{
		Config:  schedule.Default(),
		DB:      db,
		Turns:   noopScheduleTurnRunner{},
		Notify:  noopScheduleNotifier{},
		Starter: noopScheduleStarter{},
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}

	canceller := &appHaltCanceller{
		db:          db,
		scheduleMod: func() *schedule.Module { return schedMod },
		now:         func() time.Time { return now },
	}
	canceller.CancelAll(t.Context(), principal.OwnerID, "owner_halt")

	var remCancelled, runCancelled, badCancelled int
	_ = db.QueryRowContext(t.Context(), `SELECT cancel_requested FROM durable_run WHERE key = 'schedule/job_rem_keep/1'`).Scan(&remCancelled)
	_ = db.QueryRowContext(t.Context(), `SELECT cancel_requested FROM durable_run WHERE key = 'schedule/job_run_stop/1'`).Scan(&runCancelled)
	_ = db.QueryRowContext(t.Context(), `SELECT cancel_requested FROM durable_run WHERE key = 'schedule/malformed/1'`).Scan(&badCancelled)
	if remCancelled != 0 {
		t.Errorf("mode=remind durable_run cancel_requested = %d, want 0 (preserved)", remCancelled)
	}
	if runCancelled != 1 {
		t.Errorf("mode=run durable_run cancel_requested = %d, want 1 (cancelled)", runCancelled)
	}
	if badCancelled != 1 {
		t.Errorf("malformed payload durable_run cancel_requested = %d, want 1 (fail-closed cancelled)", badCancelled)
	}
	gotTest, found, _ := store.GetAutomationTest(t.Context(), testRow.ID)
	if !found || gotTest.State != "cancelled" {
		t.Errorf("automation_test after halt = (%v, %+v), want cancelled", found, gotTest)
	}
}

func TestAppAutomationsSessionIDsBriefAlertGetAndLocalOnlyPrivacy(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	schedMod, err := schedule.New(&schedule.ModuleDeps{
		Config:  schedule.Default(),
		DB:      db,
		Turns:   noopScheduleTurnRunner{},
		Notify:  noopScheduleNotifier{},
		Starter: noopScheduleStarter{},
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}
	proStore, err := proactive.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("proactive.NewSQLiteStore: %v", err)
	}
	proCfg := proactive.Default()
	proCfg.Enabled = true
	proCfg.MorningBriefTime = "08:00"
	proMod, err := proactive.New(&proactive.ModuleDeps{
		Config:   proCfg,
		DB:       db,
		Notifier: noopProactiveNotifier{},
	})
	if err != nil {
		t.Fatalf("proactive.New: %v", err)
	}
	if err := proStore.SaveState(t.Context(), &proactive.State{
		Enabled:          true,
		IntervalSeconds:  300,
		MorningBriefTime: "08:00",
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	alertTrig, err := proMod.Service().AddTrigger(t.Context(), &proactive.AddTriggerInput{
		Name:         "Price drop",
		Kind:         proactive.TriggerKindRecurring,
		Source:       "web",
		Condition:    proactive.Condition{URL: "https://example.com/price"},
		ScheduleExpr: "1h",
	})
	if err != nil {
		t.Fatalf("AddTrigger: %v", err)
	}

	fireAt := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	if err := schedMod.Store().InsertJob(t.Context(), &schedule.Job{
		ID: "job_ai_sess", Name: "AI check", CronExpression: "0 9 * * *", WhenJSON: `{"kind":"daily","times":["09:00"]}`,
		Prompt: "check", Mode: schedule.JobModeRun, Context: schedule.ContextFull, Access: schedule.AccessLook, Tell: schedule.TellAlways,
		Places: []string{"app"}, OriginChannel: "app", OriginDestination: "app", OverlapPolicy: schedule.OverlapSkip,
		State: schedule.JobActive, Version: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("InsertJob ai: %v", err)
	}
	if err := schedMod.Store().InsertJob(t.Context(), &schedule.Job{
		ID: "job_rem_sess", Name: "Take pill", CronExpression: "0 9 * * *", WhenJSON: `{"kind":"daily","times":["09:00"]}`,
		Prompt: "Take pill", Mode: schedule.JobModeRemind, Context: schedule.ContextFull, Access: schedule.AccessLook, Tell: schedule.TellAlways,
		Places: []string{"app"}, OriginChannel: "app", OriginDestination: "app", OverlapPolicy: schedule.OverlapSkip,
		State: schedule.JobActive, Version: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("InsertJob rem: %v", err)
	}
	if _, err := schedMod.Store().RecordScheduledFire(t.Context(), &schedule.ScheduledFireRequest{
		Occurrence: schedule.Occurrence{
			ID: "occ-ai-1", JobID: "job_ai_sess", JobVersion: 1, ScheduledForUTC: fireAt, State: schedule.OccurrenceFired, CreatedAt: now, UpdatedAt: now,
		},
		OverlapPolicy: schedule.OverlapSkip,
	}); err != nil {
		t.Fatalf("RecordScheduledFire ai: %v", err)
	}
	if err := schedMod.Store().SettleOccurrence(t.Context(), "occ-ai-1", schedule.OccurrenceCompleted, "turn-ai-1", "", "", now); err != nil {
		t.Fatalf("SettleOccurrence ai: %v", err)
	}
	if _, err := schedMod.Store().RecordScheduledFire(t.Context(), &schedule.ScheduledFireRequest{
		Occurrence: schedule.Occurrence{
			ID: "occ-rem-1", JobID: "job_rem_sess", JobVersion: 1, ScheduledForUTC: fireAt, State: schedule.OccurrenceFired, CreatedAt: now, UpdatedAt: now,
		},
		OverlapPolicy: schedule.OverlapSkip,
	}); err != nil {
		t.Fatalf("RecordScheduledFire rem: %v", err)
	}
	if err := schedMod.Store().SettleOccurrence(t.Context(), "occ-rem-1", schedule.OccurrenceReminded, "", "", "", now); err != nil {
		t.Fatalf("SettleOccurrence rem: %v", err)
	}

	svc := &appAutomationsService{
		scheduleMod:  schedMod,
		proactiveMod: proMod,
		clock:        func() time.Time { return now },
	}
	aiDetail, err := svc.Get(t.Context(), principal.OwnerID, "job_ai_sess")
	if err != nil {
		t.Fatalf("Get ai: %v", err)
	}
	wantSess := schedule.SessionKey("job_ai_sess", fireAt)
	if aiDetail.Last == nil || aiDetail.Last.SessionID != wantSess {
		t.Fatalf("ai Last.SessionID = %v, want %q", aiDetail.Last, wantSess)
	}
	aiRuns, err := svc.Runs(t.Context(), principal.OwnerID, "job_ai_sess", "", 10)
	if err != nil || len(aiRuns.Items) != 1 || aiRuns.Items[0].SessionID != wantSess {
		t.Fatalf("ai Runs = (%+v, %v), want SessionID=%q", aiRuns, err, wantSess)
	}
	remRuns, err := svc.Runs(t.Context(), principal.OwnerID, "job_rem_sess", "", 10)
	if err != nil || len(remRuns.Items) != 1 || remRuns.Items[0].SessionID != "" {
		t.Fatalf("reminder Runs = (%+v, %v), want empty SessionID", remRuns, err)
	}
	briefDetail, err := svc.Get(t.Context(), principal.OwnerID, "brief:morning")
	if err != nil || briefDetail.Source != "brief" {
		t.Fatalf("Get brief:morning = (%+v, %v), want brief item", briefDetail, err)
	}
	alertDetail, err := svc.Get(t.Context(), principal.OwnerID, "alert:"+alertTrig.ID)
	if err != nil || alertDetail.Source != "alert" {
		t.Fatalf("Get alert:%s = (%+v, %v), want alert item", alertTrig.ID, alertDetail, err)
	}

	reg := &agent.Registry{}
	reg.ReloadDefinitions([]agent.Definition{
		{ID: "main", Name: "Main"},
		{ID: "vault", Name: "Vault", PrivacyMode: string(privacy.ModeLocalOnly)},
	})
	sessions := turnstore.NewSessionService(db)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES
			('sess-local-persona', ?, 'vault', '{}', ?, ?),
			('sess-conf-meta', ?, 'main', '{"confidential":true}', ?, ?),
			('sess-normal', ?, 'main', '{}', ?, ?)
	`, principal.OwnerID, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
		principal.OwnerID, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
		principal.OwnerID, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed sessions: %v", err)
	}
	notifier := &ownerNotifier{db: db, sessions: sessions, registry: reg}
	if !notifier.IsPrivateContext(t.Context(), "sess-local-persona", "") {
		t.Errorf("local_only persona session must report IsPrivateContext=true")
	}
	if !notifier.IsPrivateContext(t.Context(), "sess-conf-meta", "") {
		t.Errorf("confidential metadata session must report IsPrivateContext=true")
	}
	if !notifier.IsPrivateContext(privacy.WithPrivacyMode(t.Context(), string(privacy.ModeLocalOnly)), "sess-normal", "") {
		t.Errorf("local_only context must report IsPrivateContext=true")
	}
	if notifier.IsPrivateContext(t.Context(), "sess-normal", "main") {
		t.Errorf("normal session must report IsPrivateContext=false")
	}

	oldTestSess := schedule.TestSessionPrefix + "test_old_1"
	if !turn.IsReservedSessionID(oldTestSess) {
		t.Errorf("test session %q must be reserved", oldTestSess)
	}
	oldTS := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at)
		VALUES (?, ?, 'main', '{}', ?, ?)
	`, oldTestSess, principal.OwnerID, oldTS, oldTS); err != nil {
		t.Fatalf("seed old test session: %v", err)
	}
	turnStore := turnstore.NewTurnStore(db)
	rep, err := schedule.PruneTestSessions(t.Context(), db, &schedule.SessionRetentionOptions{
		Store:    schedMod.Store(),
		Sessions: turnStore,
		Durable:  noopRetentionDurable{},
		Effects:  noopRetentionEffects{},
	}, now.Add(-schedule.TestSessionRetention), 50)
	if err != nil || rep.DeletedSessions != 1 {
		t.Fatalf("PruneTestSessions = (%+v, %v), want 1 deleted", rep, err)
	}
}

type noopProactiveNotifier struct{}

func (noopProactiveNotifier) Notify(context.Context, *proactive.NotifyRequest) (string, error) {
	return "ok", nil
}

type noopRetentionDurable struct{}

func (noopRetentionDurable) ExistingRunKeys(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

func (noopRetentionDurable) ActiveTurnSessions(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

type noopRetentionEffects struct{}

func (noopRetentionEffects) ProtectedSessions(context.Context, []string, time.Time) (map[string]bool, error) {
	return map[string]bool{}, nil
}

type noopScheduleTurnRunner struct{}

func (noopScheduleTurnRunner) RunTurn(context.Context, *schedule.TurnRequest) (schedule.TurnResult, error) {
	return schedule.TurnResult{Succeeded: true}, nil
}

type noopScheduleNotifier struct{}

func (noopScheduleNotifier) Notify(context.Context, *schedule.NotifyRequest) error { return nil }

type noopScheduleStarter struct{}

func (noopScheduleStarter) Start(context.Context, durable.StartRequest) (durable.RunRef, error) {
	return durable.RunRef{}, nil
}
