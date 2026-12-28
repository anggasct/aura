package schedule_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestSavedViewScheduleAccessLockedLook(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "sched-saved-view.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), operation.Schema(), schedule.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

	badJob := schedule.Job{
		ID:                  "job_sv_bad",
		Name:                "Bad View Schedule",
		CronExpression:      "0 7 * * *",
		Prompt:              "Refresh view",
		OriginChannel:       "app",
		OriginDestination:   "app",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 0,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           now,
		UpdatedAt:           now,
		Context:             schedule.ContextFull,
		WhenJSON:            `{"kind":"daily","times":["07:00"]}`,
		Access:              schedule.AccessAsk,
		Tell:                schedule.TellMatters,
		Places:              []string{"app"},
		Mode:                schedule.JobModeRun,
		SavedViewID:         "sv_locked_1",
	}
	if err := store.InsertJob(ctx, &badJob); !fault.HasCode(err, schedule.ErrorCodeViewScheduleAccessLocked) {
		t.Fatalf("InsertJob(saved_view + ask) err = %v, want view_schedule_access_locked", err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO scheduled_job (
			id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
			overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at,
			when_json, access, tell, places_json, mode, saved_view_id
		) VALUES (
			'job_raw_bad', 'Raw', '0 7 * * *', '', 'Refresh', 'app', 'app',
			'skip', 0, 'active', 1, ?, ?,
			'{"kind":"daily","times":["07:00"]}', 'ask', 'matters', '["app"]', 'run', 'sv_raw_1'
		)`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err == nil {
		t.Fatalf("SQLite CHECK constraint failed to reject saved_view_id with access='ask'")
	}

	goodJob := badJob
	goodJob.ID = "job_sv_ok"
	goodJob.Access = schedule.AccessLook
	goodJob.WhenJSON = `{"kind":"interval","every_minutes":60}`
	if err := store.InsertJob(ctx, &goodJob); err != nil {
		t.Fatalf("InsertJob(saved_view + look): %v", err)
	}

	ask := schedule.AccessAsk
	if _, err := store.UpdateJob(ctx, goodJob.ID, &schedule.JobUpdate{Access: &ask}, 1, false, "", now.Add(time.Minute)); !fault.HasCode(err, schedule.ErrorCodeViewScheduleAccessLocked) {
		t.Fatalf("UpdateJob switching saved_view access to ask err = %v, want view_schedule_access_locked", err)
	}

	cnt, err := store.CountActiveSubdailySavedViewJobs(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("CountActiveSubdailySavedViewJobs = %d, want 1", cnt)
	}

	if err := store.DeleteJobBySavedViewIDTx(ctx, "sv_locked_1"); err != nil {
		t.Fatal(err)
	}
	_, found, err := store.JobBySavedViewID(ctx, "sv_locked_1")
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatalf("expected linked schedule deleted for saved view")
	}
}

func TestConfirmSavedViewJobActivatesTheSchedule(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "confirm.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), operation.Schema(), schedule.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	job := schedule.Job{
		ID: "job_sv_confirm", Name: "Refresh", CronExpression: "0 7 * * *", Prompt: "Refresh saved view sv_confirm",
		OriginChannel: "app", OriginDestination: "app",
		OverlapPolicy: schedule.OverlapSkip, State: schedule.JobNeedsCheck, Version: 1, CreatedAt: now, UpdatedAt: now,
		WhenJSON: `{"kind":"daily","times":["07:00"]}`, Access: schedule.AccessLook, Tell: schedule.TellMatters,
		Places: []string{"app"}, Mode: schedule.JobModeRun, SavedViewID: "sv_confirm", Context: schedule.ContextFull,
	}
	if err := store.InsertJob(ctx, &job); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmSavedViewJob(ctx, "sv_confirm", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, found, err := store.JobBySavedViewID(ctx, "sv_confirm")
	if err != nil || !found || got.State != schedule.JobActive || got.Tainted {
		t.Fatalf("job after confirm = state %q tainted %v found %v err %v", got.State, got.Tainted, found, err)
	}
}
