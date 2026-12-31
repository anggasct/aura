package app

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

const (
	recoveredWebhookTurnID      = "turn-webhook-left"
	recoveredWebhookSessionID   = "sess-webhook-left"
	recoveredWebhookExecutionID = "whex_left"
	recoveredExecutionWait      = 30 * time.Second
	recoveredExecutionPoll      = 20 * time.Millisecond
)

func webhookServerYAML(t *testing.T) string {
	t.Helper()
	t.Setenv("AURA_TEST_WEBHOOK_SECRET", "webhook-secret-0123456789abcdef")
	return "webhook:\n  enabled: true\n  listen_address: 127.0.0.1:8283" +
		"\n  keys:\n    - id: primary\n      secret_env: AURA_TEST_WEBHOOK_SECRET\n"
}

func TestCompositionServerRegistersTheWebhookReconcile(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, webhookServerYAML(t)))
	app := buildApp(t, serverCompositionOptions(result, &syncBuffer{}))
	requireNames(t, "entries", app.group.Names(), []string{
		"sqlite", "telemetry", "legacy_taint", "session_previews", "resilience_dispatcher", "effect_started_sweep", "bot_version_retention", "plugin_connector", "mcp", "memory_purge", "memory_summary", "memory_message_index_backfill", "knowledge_folder_sync", "knowledge", "session_titler", "broadcast_resume", "schedule_resume", "schedule_pass", "nodes_retention", "nodes_lease_sweeper", "proactive_pass", "goals_pass", "smarthome_ambient_migration", "smarthome_ws", "meetings_rehydrate", "meetings_retention", "meetings_watchdog", "talk", "constitution_timelock", "constitution_dead_man", "self_improvement", "reviewer", "turn_recovery", "channels",
		"approval_card_reconcile", "exec_jobs", "durable_host", "turn_engine", "turn_recovery_pass", "plugin_reconciler", "clarification_reconcile", "exec_completion_outbox", "selfupdate_boot_reconciler", "restore_boot_verifier", "workflow_proposal_cards", "webhook_reconcile", "handoff_sweeper", "retention_sweeps", "storage_hygiene", "run_retention", "workflow_completion", "persona_eval_schedules",
	})
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close without Run: %v", err)
	}
}

func admitLeftWebhookTurn(t *testing.T, db *sql.DB) {
	t.Helper()
	now := time.Now().UTC()
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID: recoveredWebhookSessionID, OwnerID: "webhook:primary", Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create the session: %v", err)
	}
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := executions.InsertExecution(t.Context(), &platformwebhook.Execution{
		ID: recoveredWebhookExecutionID, KeyID: "primary", EventID: "evt-left", Nonce: "nonce-left-0123456789", BodyDigest: "digest-left",
		TurnID: recoveredWebhookTurnID, SessionID: recoveredWebhookSessionID, State: platformwebhook.StateAccepted,
		CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("InsertExecution: %v", err)
	}
	sessions, err := sqlite.NewSessionStore(&sqlite.SessionStoreOptions{DB: db, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	admitted, err := sessions.Admit(t.Context(), &runtimesessions.AdmitRequest{Turn: runtimesessions.Descriptor{
		TurnID: recoveredWebhookTurnID, SessionID: recoveredWebhookSessionID, PrincipalID: "webhook:primary",
		PrincipalClass: string(principal.ClassTrusted), Origin: string(turn.OriginWebhook),
		Parts: []runtimesessions.Part{{Text: "hello"}, {Text: `{"k":1}`}}, AgentID: "main",
		IdempotencyKey: "webhook:primary:evt-left",
	}, AcceptedEventID: "evt-webhook-left-accepted", MaxPending: 16})
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	if admitted.ToStart == nil {
		t.Fatal("the left webhook turn was queued, want granted")
	}
}

func awaitExecutionState(t *testing.T, db *sql.DB, want string) platformwebhook.Execution {
	t.Helper()
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	deadline := time.NewTimer(recoveredExecutionWait)
	defer deadline.Stop()
	tick := time.NewTicker(recoveredExecutionPoll)
	defer tick.Stop()
	for {
		execution, err := executions.Execution(t.Context(), recoveredWebhookExecutionID)
		if err != nil {
			t.Fatalf("Execution: %v", err)
		}
		if execution.State == want {
			return execution
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("execution = %s after %s, want %s", execution.State, recoveredExecutionWait, want)
		}
	}
}

func TestServerSettlesTheExecutionOfARecoveredWebhookTurn(t *testing.T) {
	restoreDefaultLogger(t)
	model := newStubModel(t, stubAnswers)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	extra := "runtime:\n  shutdown_timeout: " + serverTurnShutdownTimeout.String() + "\n" + webhookServerYAML(t)
	path := writeCompositionConfig(t, stubModelsYAML(model.url), extra)
	seedConfiguredStorage(t, path)
	db := compositionDatabase(t, path)
	admitLeftWebhookTurn(t, db)
	srv := buildTurnServer(t, path)
	srv.run(t)
	execution := awaitExecutionState(t, db, platformwebhook.StateCompleted)
	var completedEventID string
	if err := db.QueryRowContext(t.Context(), `SELECT id FROM runtime_event WHERE session_id = ? AND turn_id = ? AND kind = ?`,
		recoveredWebhookSessionID, recoveredWebhookTurnID, turn.EventKindTurnCompleted).Scan(&completedEventID); err != nil {
		t.Fatalf("read the completed event: %v", err)
	}
	if execution.ResultEventID != completedEventID {
		t.Fatalf("execution result = %q, want the completed turn event %q", execution.ResultEventID, completedEventID)
	}
	if got := model.calls.Load(); got != 1 {
		t.Fatalf("model calls = %d, want 1", got)
	}
	srv.close(t)
}
