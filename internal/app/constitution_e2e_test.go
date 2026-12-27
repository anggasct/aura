package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type constitutionTestDurableInv struct {
	durable.Invocation
	key     string
	payload []byte
}

func (i constitutionTestDurableInv) Run() durable.RunRef       { return durable.RunRef{Key: i.key} }
func (i constitutionTestDurableInv) Payload() []byte           { return i.payload }
func (i constitutionTestDurableInv) Sleep(time.Duration) error { return nil }
func (i constitutionTestDurableInv) RunAction(ctx context.Context, _ string, fn func(ctx context.Context) ([]byte, error)) ([]byte, error) {
	return fn(ctx)
}

type constitutionTestTurnRunner struct {
	calls int
}

func (r *constitutionTestTurnRunner) RunTurn(_ context.Context, _ *schedule.TurnRequest) (schedule.TurnResult, error) {
	r.calls++
	return schedule.TurnResult{}, nil
}

type constitutionTestReminderDeliverer struct {
	delivered int
}

func (d *constitutionTestReminderDeliverer) DeliverReminder(_ context.Context, _ *schedule.ReminderRingEvent) error {
	d.delivered++
	return nil
}

func (d *constitutionTestReminderDeliverer) DeliverMissedReminder(_ context.Context, _ *schedule.Job, _ *schedule.Occurrence, _ string, _ time.Time) error {
	return nil
}

func (d *constitutionTestReminderDeliverer) BroadcastReminderAnswered(_ context.Context, _ *schedule.ReminderAnswerEvent) error {
	return nil
}

func (d *constitutionTestReminderDeliverer) ClearReminderDeliveries(_ context.Context, _ []schedule.ReminderDelivery, _ string) error {
	return nil
}

type constitutionTestScheduleNotifier struct{}

func (constitutionTestScheduleNotifier) Notify(_ context.Context, _ *schedule.NotifyRequest) error {
	return nil
}

type constitutionTestStarter struct{}

func (constitutionTestStarter) Start(_ context.Context, _ durable.StartRequest) (durable.RunRef, error) {
	return durable.RunRef{}, nil
}

type constitutionTestProactiveNotifier struct{}

func (constitutionTestProactiveNotifier) Notify(_ context.Context, _ *proactive.NotifyRequest) (string, error) {
	return "ok", nil
}

func TestConstitutionHaltBlocksScheduleProactiveNodesAndCancelsInFlight(t *testing.T) {
	db, err := sqlite.OpenAndMigrate(t.Context(), filepath.Join(t.TempDir(), "app-constitution.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mod, err := buildConstitutionModule(&constitutionModuleWiring{
		cfg:      constitution.Config{Enabled: true, DeadManGraceHours: 72},
		dataRoot: t.TempDir(),
		db:       db,
	})
	if err != nil {
		t.Fatalf("buildConstitutionModule: %v", err)
	}
	svc := mod.Service()
	ctx := t.Context()

	// Seed an active durable_run to verify real SQLite in-flight cancellation on halt.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO durable_run (key, handler, payload, state, detail, cancel_requested, created_at, updated_at)
		VALUES ('run-halt-1', 'schedule', X'7B7D', 'running', '', 0, '2026-12-19T00:00:00Z', '2026-12-19T00:00:00Z')
	`); err != nil {
		t.Fatalf("seed durable_run: %v", err)
	}

	haltRes, err := svc.Halt(ctx, principal.OwnerID, &constitution.HaltRequest{Reason: "e2e_halt"})
	if err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if haltRes.DurableRunsCancelled != 1 {
		t.Fatalf("DurableRunsCancelled = %d, want 1", haltRes.DurableRunsCancelled)
	}

	var cancelRequested int
	if err := db.QueryRowContext(ctx, `SELECT cancel_requested FROM durable_run WHERE key = 'run-halt-1'`).Scan(&cancelRequested); err != nil {
		t.Fatalf("query durable_run: %v", err)
	}
	if cancelRequested != 1 {
		t.Fatalf("durable_run.cancel_requested = %d, want 1", cancelRequested)
	}

	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule.NewSQLiteStore: %v", err)
	}
	fireAt := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	if err := schedStore.InsertJob(ctx, &schedule.Job{
		ID:                "job-halt-ai",
		Name:              "Halted AI check",
		CronExpression:    "0 9 * * *",
		WhenJSON:          `{"kind":"daily","times":["09:00"]}`,
		Timezone:          "UTC",
		Prompt:            "check inbox",
		Mode:              schedule.JobModeRun,
		Context:           schedule.ContextFull,
		Access:            schedule.AccessLook,
		Tell:              schedule.TellAlways,
		Places:            []string{"app"},
		OriginChannel:     "app",
		OriginDestination: "app",
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobActive,
		Version:           1,
		CreatedAt:         fireAt.Add(-time.Hour),
		UpdatedAt:         fireAt.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob ai: %v", err)
	}
	if err := schedStore.InsertJob(ctx, &schedule.Job{
		ID:                "job-halt-rem",
		Name:              "Take medicine",
		CronExpression:    "0 9 19 12 *",
		WhenJSON:          `{"kind":"once","date":"2026-12-19","time":"09:00","fire_at_utc":"2026-12-19T09:00:00Z"}`,
		Timezone:          "UTC",
		Prompt:            "Take medicine",
		Mode:              schedule.JobModeRemind,
		Ring:              true,
		Context:           schedule.ContextFull,
		Access:            schedule.AccessLook,
		Tell:              schedule.TellAlways,
		Places:            []string{"app"},
		OriginChannel:     "app",
		OriginDestination: "app",
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobActive,
		Version:           1,
		CreatedAt:         fireAt.Add(-time.Hour),
		UpdatedAt:         fireAt.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob remind: %v", err)
	}
	turns := &constitutionTestTurnRunner{}
	reminders := &constitutionTestReminderDeliverer{}
	schedRunner, err := schedule.NewRunner(&schedule.RunnerDeps{
		Jobs:      schedStore,
		Turns:     turns,
		Notify:    constitutionTestScheduleNotifier{},
		Starter:   constitutionTestStarter{},
		Reminders: reminders,
		HaltGate:  svc,
		Now:       func() time.Time { return fireAt },
	})
	if err != nil {
		t.Fatalf("schedule.NewRunner: %v", err)
	}
	if err := schedRunner.Handle(ctx, constitutionTestDurableInv{
		key:     "cron:job-halt-ai:20261219T090000",
		payload: []byte(`{"job_id":"job-halt-ai","instant":"2026-12-19T09:00:00Z","chain":false}`),
	}); err != nil {
		t.Fatalf("schedule.Runner.Handle(ai) while halted: %v", err)
	}
	if turns.calls != 0 {
		t.Fatalf("AI scheduled turn ran %d times while halted, want 0", turns.calls)
	}
	var aiOccState, aiSafeCode string
	if err := db.QueryRowContext(ctx, `SELECT state, safe_error_code FROM scheduled_occurrence WHERE job_id = 'job-halt-ai'`).Scan(&aiOccState, &aiSafeCode); err != nil {
		t.Fatalf("query halted ai occurrence: %v", err)
	}
	if aiOccState != schedule.OccurrenceMissed || aiSafeCode != "stopped" {
		t.Fatalf("halted ai occurrence = (%q, %q), want (missed, stopped)", aiOccState, aiSafeCode)
	}
	if err := schedRunner.Handle(ctx, constitutionTestDurableInv{
		key:     "cron:job-halt-rem:20261219T090000",
		payload: []byte(`{"job_id":"job-halt-rem","instant":"2026-12-19T09:00:00Z","expression":"0 9 19 12 *","chain":true}`),
	}); err != nil {
		t.Fatalf("schedule.Runner.Handle(remind) while halted: %v", err)
	}
	if reminders.delivered != 1 {
		t.Fatalf("reminder delivered count while halted = %d, want 1", reminders.delivered)
	}

	proStore, err := proactive.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("proactive.NewSQLiteStore: %v", err)
	}
	proSvc, err := proactive.NewService(&proactive.ServiceDeps{
		Config:   proactive.Default(),
		Store:    proStore,
		Notifier: constitutionTestProactiveNotifier{},
		HaltGate: svc,
	})
	if err != nil {
		t.Fatalf("proactive.NewService: %v", err)
	}
	if err := proSvc.Tick(ctx); err == nil {
		t.Fatal("proactive.Service.Tick succeeded while halted")
	}

	nodeStore, err := nodes.NewStore(db, nodes.StoreOptions{})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	nodeSvc, err := nodes.NewService(&nodes.ServiceOptions{
		Config:   nodes.Default(),
		Store:    nodeStore,
		HaltGate: svc,
	})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	if _, err := nodeSvc.DispatchCommand(ctx, &nodes.DispatchRequest{
		OwnerID:      principal.OwnerID,
		DeviceID:     "dev-1",
		CapabilityID: "home.light",
		Action:       "direct_actuate",
	}); err == nil {
		t.Fatal("nodes.Service.DispatchCommand succeeded while halted")
	}
}

func TestConstitutionEstateExportPreserveCirclesFiltersMemoryDocuments(t *testing.T) {
	db, err := sqlite.OpenAndMigrate(t.Context(), filepath.Join(t.TempDir(), "estate-export.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	dataRoot := t.TempDir()
	archMod, err := archive.New(&archive.ModuleDeps{DB: db, DataRoot: dataRoot})
	if err != nil {
		t.Fatalf("archive.New: %v", err)
	}
	mod, err := buildConstitutionModule(&constitutionModuleWiring{
		cfg:        constitution.Config{Enabled: true, DeadManGraceHours: 72},
		dataRoot:   dataRoot,
		db:         db,
		archiveSvc: archMod.Service(),
	})
	if err != nil {
		t.Fatalf("buildConstitutionModule: %v", err)
	}
	svc := mod.Service()
	ctx := t.Context()

	if _, err := svc.SetConstitution(ctx, principal.OwnerID, &constitution.SetRequest{
		Document: constitution.OwnerConstitution{
			FormatVersion:    constitution.DocumentFormatVersion,
			NeverCrossCircle: true,
		},
	}); err != nil {
		t.Fatalf("SetConstitution: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO session (id, owner_id, created_at, updated_at)
		VALUES ('sess-estate-1', ?, '2026-12-19T00:00:00Z', '2026-12-19T00:00:00Z')
	`, principal.OwnerID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, created_at)
		VALUES
			('mem-family-1', ?, 'sess-estate-1', 'event_text', 1, 1, 'family heirloom safe combination', 'owner_input', '2026-12-19T00:00:00Z'),
			('mem-private-1', ?, 'sess-estate-1', 'event_text', 2, 2, 'strictly private journal entry', 'owner_input', '2026-12-19T00:00:00Z'),
			('mem-untagged-1', ?, 'sess-estate-1', 'event_text', 3, 3, 'untagged default private_self secret', 'owner_input', '2026-12-19T00:00:00Z')
	`, principal.OwnerID, principal.OwnerID, principal.OwnerID); err != nil {
		t.Fatalf("seed memory_document: %v", err)
	}

	if err := svc.BindResourceCircle(ctx, principal.OwnerID, constitution.ResourceKindMemoryDoc, "mem-family-1", constitution.CircleSpouseFamily); err != nil {
		t.Fatalf("BindResourceCircle family: %v", err)
	}
	if err := svc.BindResourceCircle(ctx, principal.OwnerID, constitution.ResourceKindMemoryDoc, "mem-private-1", constitution.CirclePrivateSelf); err != nil {
		t.Fatalf("BindResourceCircle private: %v", err)
	}

	estRes, err := svc.ConfigureEstate(ctx, principal.OwnerID, &constitution.EstateConfigureRequest{
		ThresholdK:      2,
		TotalN:          3,
		PreserveCircles: []string{constitution.CircleSpouseFamily},
		ShredCircles:    []string{constitution.CirclePrivateSelf},
	})
	if err != nil {
		t.Fatalf("ConfigureEstate: %v", err)
	}

	exportFile := filepath.Join(t.TempDir(), "preserve.json")
	recRes, err := svc.EstateRecover(ctx, principal.OwnerID, &constitution.EstateRecoverRequest{
		Shares:     []constitution.ShareEnvelope{estRes.Shares[0], estRes.Shares[2]},
		ExportPath: exportFile,
	})
	if err != nil {
		t.Fatalf("EstateRecover: %v", err)
	}
	raw, err := os.ReadFile(recRes.ExportOutput)
	if err != nil {
		t.Fatalf("ReadFile export: %v", err)
	}
	body := string(raw)
	if !strings.Contains(body, "family heirloom safe combination") {
		t.Fatalf("export missing spouse_family memory content: %s", body)
	}
	if strings.Contains(body, "strictly private journal entry") || strings.Contains(body, "untagged default private_self secret") {
		t.Fatalf("export leaked private_self or untagged memory content: %s", body)
	}
}
