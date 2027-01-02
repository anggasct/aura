package app

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestADatabaseWithCommandCenterRunsMigrates(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	before := slices.DeleteFunc(Migrations(), func(m sqlite.Migration) bool { return m.Version >= retiredCommandCenterDropVersion })
	if err := sqlite.Migrate(ctx, db, before); err != nil {
		t.Fatalf("migrate to the release before: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	turns := turnstore.NewTurnStore(db)
	for _, id := range []string{"owner/app/chat-1", "child:ch-1"} {
		if err := turns.CreateSession(ctx, &turn.Session{ID: id, OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
			t.Fatalf("create session %s: %v", id, err)
		}
	}
	if err := turns.AppendEvent(ctx, &turn.Event{
		ID: "ev-taint", SessionID: "owner/app/chat-1", Sequence: 1, TurnID: "t1", InvocationID: "i1", Author: principal.OwnerID,
		Kind: turn.EventKindSessionTainted, SchemaVersion: 1, Payload: json.RawMessage(`{"source":"command_center"}`), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("append the stored mark: %v", err)
	}
	exec(`INSERT INTO child_run (id, idempotency_key, parent_session_id, parent_turn_id, parent_invocation_id, child_session_id, durable_key, context_digest, grants_json, budget_json, state, deadline, created_at, updated_at)
		VALUES ('ch-1', 'k1', 'owner/app/chat-1', 't1', 'i1', 'child:ch-1', 'child/ch-1', 'd', '[]', '{}', 'succeeded', ?, ?, ?)`, now, now, now)
	exec(`INSERT INTO command_run (id, session_id, parent_turn_id, parent_agent_id, title, state, max_workers, max_messages, max_tokens, max_cost_micros, deadline_at, created_at, updated_at)
		VALUES ('cc-1', 'owner/app/chat-1', 't1', 'main', 'Old run', 'running', 4, 64, 1000, 1000, ?, ?, ?)`, now, now, now)
	exec(`INSERT INTO command_run_worker (run_id, worker_name, role, child_id, child_session_id, agent_id, state, created_at, updated_at)
		VALUES ('cc-1', 'w1', 'specialist', 'ch-1', 'child:ch-1', 'main', 'succeeded', ?, ?)`, now, now)
	exec(`INSERT INTO command_run_step (run_id, position, title, status, updated_at) VALUES ('cc-1', 1, 'Look', 'done', ?)`, now)
	exec(`INSERT INTO command_run_message (run_id, seq, sender_role, sender_name, body, created_at) VALUES ('cc-1', 1, 'worker', 'w1', 'found it', ?)`, now)
	exec(`INSERT INTO command_run_outbox (run_id, seq, target_kind, target_name, created_at) VALUES ('cc-1', 1, 'coordinator', 'main', ?)`, now)

	if err := sqlite.Migrate(ctx, db, Migrations()); err != nil {
		t.Fatalf("migrate to this release: %v", err)
	}

	count := func(query string) (n int) {
		t.Helper()
		if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM sqlite_schema WHERE name LIKE 'command\_%' ESCAPE '\'`); n != 0 {
		t.Errorf("%d command_* objects are left", n)
	}
	if n := count(`SELECT COUNT(*) FROM child_run WHERE id = 'ch-1'`); n != 1 {
		t.Errorf("the worker of the run is gone")
	}
	if n := count(`SELECT COUNT(*) FROM session WHERE id IN ('owner/app/chat-1', 'child:ch-1')`); n != 2 {
		t.Errorf("sessions left = %d, want 2", n)
	}
	if n := count(`SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("%d broken references", n)
	}
	mark, tainted, err := turns.SessionTaint(ctx, "owner/app/chat-1", "", principal.OwnerID)
	if err != nil || !tainted || mark.Source != turn.TaintSourceParentChild {
		t.Errorf("stored mark = (%+v, %v, %v), want it to keep its effect", mark, tainted, err)
	}
}

func TestAConfigurationThatNamesCommandCenterStarts(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	configPath := filepath.Join(dir, "aura.yaml")
	file := "version: 1\nstorage:\n  path: " + dir + "\ncommand_center:\n  enabled: true\n  max_workers_per_run: 99\nmcp_server:\n  allow_operations: [memory.search, center.status]\n"
	if err := os.WriteFile(configPath, []byte(file), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	snapshot := `{
		"command_center": {"enabled": true},
		"mcp_server": {"allow_operations": ["memory.search", "center.log"]},
		"agents": {"definitions": [
			{"id": "main", "tools": ["cc_start_run", "cc_spawn_worker"]},
			{"id": "lead", "description": "Leads", "instructions": "Lead.", "tools": ["cc_start_run", "aura_center_status"]},
			{"id": "writer", "description": "Writes", "instructions": "Write.", "tools": ["read_file", "cc_read_board"], "core_tools": ["cc_read_board"]}
		]}
	}`
	db := openMigratedTestDB(t, dbPath)
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if _, _, err := store.CommitRevision(ctx, &configcontrol.CommitRequest{
		MeshScope: configcontrol.MeshScopeNodeLocal, PatchJSON: snapshot, SnapshotJSON: snapshot, TierApplied: 2, ActorPrincipalID: principal.OwnerID,
	}); err != nil {
		t.Fatalf("CommitRevision: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	for _, start := range []string{"first start", "restart"} {
		t.Run(start, func(t *testing.T) {
			loaded, err := appconfig.Load(configPath)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			cleanup, err := applyStartupConfigOverlay(ctx, &loaded, false)
			if err != nil {
				t.Fatalf("applyStartupConfigOverlay: %v", err)
			}
			defer cleanup()
			if got := loaded.Config.MCPServer.AllowOperations; !slices.Equal(got, []string{"memory.search"}) {
				t.Errorf("operations offered over MCP = %v, want only the one that still exists", got)
			}
			registry, err := buildAgentRegistry(loaded.Config)
			if err != nil {
				t.Fatalf("buildAgentRegistry: %v", err)
			}
			main, _ := registry.Lookup(auraagent.DefaultID)
			if !main.Enabled || main.ToolsInherited || !slices.Equal(main.Tools, auraagent.MainReadOnlyTools()) {
				t.Errorf("main = enabled %v inherited %v tools %v, want the read-only tools", main.Enabled, main.ToolsInherited, main.Tools)
			}
			lead, ok := registry.Lookup("lead")
			if !ok || lead.Enabled {
				t.Errorf("lead = (%v, enabled %v), want it present and switched off", ok, lead.Enabled)
			}
			if allowed, ok := lead.ListedTools(principal.ClassOwner); ok || len(allowed) != 0 {
				t.Errorf("lead may use (%v, %v), want nothing", allowed, ok)
			}
			writer, _ := registry.Lookup("writer")
			if !writer.Enabled || !slices.Equal(writer.Tools, []string{"read_file"}) || len(writer.CoreTools) != 0 {
				t.Errorf("writer = enabled %v tools %v core %v", writer.Enabled, writer.Tools, writer.CoreTools)
			}
			var logs bytes.Buffer
			logConfigResult(ctx, slog.New(slog.NewTextHandler(&logs, nil)), &loaded)
			if n := strings.Count(logs.String(), "settings that no longer exist"); n != 1 {
				t.Errorf("warnings = %d, want 1\n%s", n, logs.String())
			}
			for _, want := range []string{"command_center", "definitions[1].tools", "switched off", "center.status", "center.log"} {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("the warning does not say %q\n%s", want, logs.String())
				}
			}
		})
	}
}

// TestCommandCenterNamesAreGone keeps removed names out of everything but the
// lists that read old data.
func TestCommandCenterNamesAreGone(t *testing.T) {
	names := []string{
		"cc_start_run", "cc_spawn_worker", "cc_update_steps", "cc_verify_proposal", "cc_finish_run", "cc_post_message", "cc_read_board",
		"aura_center_", "center.status", "center.log", "center.steer", "center.cancel", `"center."`, "command_center", "/v1/app/activity", "activity.child.updated",
	}
	allowed := []string{"internal/app/migrations.go", "internal/platform/configcontrol/retired.go", "internal/platform/turn/taint.go"}
	root := filepath.Join("..", "..")
	for _, dir := range []string{"cmd", "internal", "docs", "deploy", "testdata", "web/workspace/src", "clients/mobile/composeApp/src"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if entry.Name() == "node_modules" || entry.Name() == "dist" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if slices.Contains(allowed, rel) || strings.HasSuffix(rel, "_test.go") || strings.Contains(rel, "/src/test/") || strings.Contains(rel, "UnitTest/") {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, name := range names {
				if bytes.Contains(raw, []byte(name)) {
					t.Errorf("%s still names %q", rel, name)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}
