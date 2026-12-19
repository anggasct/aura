package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type proactiveTestChannels map[string]bool

func (c proactiveTestChannels) Registered(source string) bool { return c[source] }

func TestProactiveWiringObservesLiveSourcesAndSubmitsBroadcasts(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Now().UTC()

	ts := now.Add(-5 * time.Minute).UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`,
		"run-1", ts, ts); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	if err := approvalStore.CreateCard(t.Context(), &durable.ApprovalCard{
		TokenID:         "tok-proactive-1",
		ApprovalID:      "appr-proactive-1",
		RunKey:          "run-1",
		SignalName:      "approval/1",
		SessionID:       "sess-1",
		TurnID:          "turn-1",
		ToolName:        "shell_exec",
		ToolVersion:     "1",
		ArgumentsDigest: strings.Repeat("a", 64),
		PreviewDigest:   strings.Repeat("b", 64),
		Requester:       "owner",
		RequesterClass:  "owner",
		PersonaID:       "main",
		Channel:         "telegram",
		AccountName:     "main",
		OwnerActor:      "owner",
		State:           durable.ApprovalCardStatePending,
		ExpiresAt:       now.Add(time.Hour),
		CreatedAt:       now.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("create approval card: %v", err)
	}

	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(t.Context(), &turn.Session{
		ID:        "email-sess-1",
		OwnerID:   "owner",
		AgentID:   "main",
		CreatedAt: now.Add(-10 * time.Minute),
		UpdatedAt: now.Add(-10 * time.Minute),
	}); err != nil {
		t.Fatalf("create email session: %v", err)
	}
	payload, err := json.Marshal(map[string]string{
		"origin":    "email:personal",
		"principal": "alice@example.com",
	})
	if err != nil {
		t.Fatalf("marshal event payload: %v", err)
	}
	events := turnstore.NewEventStore(db)
	if err := events.Append(t.Context(), &turn.Event{
		ID:            "ev-email-1",
		SessionID:     "email-sess-1",
		Sequence:      1,
		TurnID:        "turn-email-1",
		InvocationID:  "inv-1",
		Author:        "user",
		Kind:          turn.EventKindTurnAccepted,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     now.Add(-2 * time.Minute),
	}); err != nil {
		t.Fatalf("append email event: %v", err)
	}

	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule store: %v", err)
	}
	if err := schedStore.InsertJob(t.Context(), &schedule.Job{
		ID:                  "job-fail-1",
		Name:                "Nightly Backup",
		CronExpression:      "0 3 * * *",
		Timezone:            "UTC",
		Prompt:              "Check backup",
		Context:             schedule.ContextFull,
		OriginChannel:       "telegram:main",
		OriginDestination:   "me",
		OverlapPolicy:       schedule.OverlapSkip,
		CatchUpGraceSeconds: 900,
		State:               schedule.JobActive,
		Version:             1,
		CreatedAt:           now.Add(-time.Hour),
		UpdatedAt:           now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if err := schedStore.RecordFire(t.Context(), &schedule.Occurrence{
		ID:              "occ-fail-1",
		JobID:           "job-fail-1",
		JobVersion:      1,
		ScheduledForUTC: now.Add(-3 * time.Minute),
		State:           schedule.OccurrenceFired,
		CreatedAt:       now.Add(-3 * time.Minute),
		UpdatedAt:       now.Add(-3 * time.Minute),
	}); err != nil {
		t.Fatalf("record fire: %v", err)
	}
	if err := schedStore.SettleOccurrence(t.Context(), "occ-fail-1", schedule.OccurrenceFailed, "", "", "turn_failed", now.Add(-2*time.Minute)); err != nil {
		t.Fatalf("settle occurrence: %v", err)
	}

	bcStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast store: %v", err)
	}
	cfg := appconfig.Default()
	cfg.Broadcast.QuietHours.Enabled = false
	cfg.Broadcast.Destinations = map[string]string{"me": "telegram:owner"}
	cfg.Broadcast.OwnerDestination = "me"
	cfg.Proactive.Enabled = true
	cfg.Proactive.DestinationAlias = "me"

	var started []string
	broadcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   cfg.Broadcast.Destinations,
			Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
			MaxDigestItems: cfg.Broadcast.MaxDigestItems,
			MaxDigestBytes: cfg.Broadcast.MaxDigestBytes,
		},
		proactiveTestChannels{"telegram": true},
		bcStore,
		func(_ context.Context, itemID string) error {
			started = append(started, itemID)
			return nil
		},
		nil,
	)
	if err != nil {
		t.Fatalf("broadcaster: %v", err)
	}

	ledger, err := usage.NewTurnLedger(&cfg.Usage, nil, db, usage.NewPriceRegistry(), nil)
	if err != nil {
		t.Fatalf("usage ledger: %v", err)
	}

	mod, err := buildProactiveModule(&proactiveModuleWiring{
		cfg:           &cfg,
		db:            db,
		broadcaster:   broadcaster,
		ledger:        ledger,
		scheduleStore: schedStore,
	})
	if err != nil {
		t.Fatalf("buildProactiveModule: %v", err)
	}

	logEntry, err := mod.Service().RunNow(t.Context(), proactive.CheckKindPeriodic)
	if err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	if logEntry.Outcome != proactive.OutcomeNotified {
		t.Fatalf("outcome = %q, want notified (reason: %s)", logEntry.Outcome, logEntry.Reason)
	}
	if logEntry.NotifiedCount != 3 {
		t.Fatalf("notified_count = %d, want 3 (approval + email + failed schedule)", logEntry.NotifiedCount)
	}
	if len(started) != 1 {
		t.Fatalf("started broadcasts = %d, want 1 bundled broadcast", len(started))
	}
	item, err := bcStore.Item(t.Context(), started[0])
	if err != nil {
		t.Fatalf("load broadcast item: %v", err)
	}
	if !item.Tainted {
		t.Fatal("broadcast containing inbound email observation must be marked tainted")
	}
	if item.Priority != broadcast.PriorityWarning {
		t.Fatalf("broadcast priority = %q, want warning", item.Priority)
	}
	if !strings.Contains(item.ContentJSON, "shell_exec") || !strings.Contains(item.ContentJSON, "Nightly Backup") || !strings.Contains(item.ContentJSON, "email:personal") {
		t.Fatalf("bundled content missing expected live source findings: %s", item.ContentJSON)
	}
}

func TestProactiveOperationsThroughRegistrySuppressListBudgetAndRun(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, broadcast.Schema(), usage.Schema(), proactive.Schema())
	bcStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast store: %v", err)
	}
	cfg := appconfig.Default()
	cfg.Broadcast.QuietHours.Enabled = false
	cfg.Broadcast.Destinations = map[string]string{"me": "telegram:owner"}
	cfg.Broadcast.OwnerDestination = "me"
	broadcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   cfg.Broadcast.Destinations,
			Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
			MaxDigestItems: cfg.Broadcast.MaxDigestItems,
			MaxDigestBytes: cfg.Broadcast.MaxDigestBytes,
		},
		proactiveTestChannels{"telegram": true},
		bcStore,
		func(_ context.Context, _ string) error { return nil },
		nil,
	)
	if err != nil {
		t.Fatalf("broadcaster: %v", err)
	}
	ledger, err := usage.NewTurnLedger(&cfg.Usage, nil, db, usage.NewPriceRegistry(), nil)
	if err != nil {
		t.Fatalf("usage ledger: %v", err)
	}
	mod, err := buildProactiveModule(&proactiveModuleWiring{
		cfg:         &cfg,
		db:          db,
		broadcaster: broadcaster,
		ledger:      ledger,
	})
	if err != nil {
		t.Fatalf("buildProactiveModule: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{proactive.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})

	cliCaller := operation.Caller{Surface: operation.SurfaceCLI}
	if _, err := rig.Registry.Invoke(t.Context(), "proactive.budget", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"daily_micros":1500000,"monthly_micros":30000000}`),
	}); err != nil {
		t.Fatalf("proactive.budget via registry: %v", err)
	}
	addRes, err := rig.Registry.Invoke(t.Context(), "proactive.suppress", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"action":"add","pattern":"noise"}`),
	})
	if err != nil {
		t.Fatalf("proactive.suppress add: %v", err)
	}
	var added struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(addRes.Data, &added); err != nil || added.ID == "" {
		t.Fatalf("decode added suppression: %s (%v)", addRes.Data, err)
	}
	listRes, err := rig.Registry.Invoke(t.Context(), "proactive.suppress", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"action":"list"}`),
	})
	if err != nil {
		t.Fatalf("proactive.suppress list via registry: %v", err)
	}
	if !strings.Contains(string(listRes.Data), added.ID) {
		t.Fatalf("proactive.suppress list missing %q: %s", added.ID, listRes.Data)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "proactive.suppress", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"action":"delete","id":"` + added.ID + `"}`),
	}); err != nil {
		t.Fatalf("proactive.suppress delete: %v", err)
	}
	runRes, err := rig.Registry.Invoke(t.Context(), "proactive.run", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"kind":"periodic"}`),
	})
	if err != nil {
		t.Fatalf("proactive.run via registry: %v", err)
	}
	if !strings.Contains(string(runRes.Data), `"outcome":"silent"`) {
		t.Fatalf("unexpected proactive.run output: %s", runRes.Data)
	}
}
