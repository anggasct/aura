package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

func seedUnknownEffect(t *testing.T, dataRoot string) (configPath, intentID string) {
	t.Helper()
	ctx := context.Background()
	sqlitetest.Seed(t, filepath.Join(dataRoot, "aura.db"), Schemas()...)
	db, err := sqlite.Open(ctx, filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := turnstore.NewSessionService(db).Create(ctx, &turn.Session{
		ID: "session-cli", OwnerID: "owner-cli", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	j, err := effect.NewJournal(db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("new journal: %v", err)
	}
	intent, err := j.Prepare(ctx, &effect.PrepareRequest{
		SessionID: "session-cli", TurnID: "turn-cli", ToolCallID: "call-cli", IdempotencyKey: "idem-cli",
		Provider: "telegram", Operation: "send_message", Classification: effect.ClassificationEffectful,
		Request: json.RawMessage(`{"chat":"owner","text":"hello"}`), EventSequence: 1,
		EventInvocation: "inv-cli", EventBranch: "main", EventAuthor: "agent",
	})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	started, err := j.Start(ctx, intent.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := j.MarkUnknown(ctx, started.ID, started.LeaseToken); err != nil {
		t.Fatalf("unknown: %v", err)
	}
	return filepath.Join(t.TempDir(), "config.yaml"), intent.ID
}

func TestEffectsListApproveAndMark(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	cfg, id := seedUnknownEffect(t, dataRoot)
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\nstorage:\n  path: %s\n", dataRoot)), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	out, err := execute(t, "effects", "list", "--config", cfg, "--state", "unknown")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out, id) || !strings.Contains(out, "telegram") || strings.Contains(out, "hello") {
		t.Fatalf("unexpected safe list output: %s", out)
	}

	reason := "owner verified the external result"
	out, err = execute(t, "effects", "approve", id, "--config", cfg, "--action", "mark-failed", "--reason", reason)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	const tokenPrefix = "token: "
	lineStart := strings.Index(out, tokenPrefix)
	if lineStart < 0 {
		t.Fatalf("approval output missing token: %s", out)
	}
	token := strings.TrimSpace(strings.Split(strings.TrimPrefix(out[lineStart:], tokenPrefix), "\n")[0])
	if token == "" {
		t.Fatal("approval token is empty")
	}

	tokenFile := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}
	out, err = execute(t, "effects", "mark", id, "--config", cfg, "--failed", "--reason", reason, "--approval-token-file", tokenFile)
	if err != nil {
		t.Fatalf("mark: %v", err)
	}
	if !strings.Contains(out, "state: failed") {
		t.Fatalf("mark output = %s", out)
	}
}

func TestEffectsCommandRequiresExactApprovalInputs(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	cfg, id := seedUnknownEffect(t, dataRoot)
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\nstorage:\n  path: %s\n", dataRoot)), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := execute(t, "effects", "approve", id, "--config", cfg, "--action", "retry"); err == nil || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("approve without reason error = %v", err)
	}
	if _, err := execute(t, "effects", "mark", id, "--config", cfg, "--failed", "--reason", "owner decision"); err == nil || !strings.Contains(err.Error(), "--approval-token-file") {
		t.Fatalf("mark without token error = %v", err)
	}
}

func TestEffectsReconcileCommandIsWired(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	cfg, id := seedUnknownEffect(t, dataRoot)
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\nstorage:\n  path: %s\n", dataRoot)), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	_, err := execute(t, "effects", "reconcile", id, "--config", cfg)
	if err == nil || !strings.Contains(err.Error(), string(effect.ErrorCodeReconciliationUnsupported)) {
		t.Fatalf("reconcile unsupported intent error = %v, want %s", err, effect.ErrorCodeReconciliationUnsupported)
	}
}

func TestEffectsPruneUsesThirtyDayDefault(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	cfg, id := seedUnknownEffect(t, dataRoot)
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\nstorage:\n  path: %s\n", dataRoot)), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	db, err := sqlite.Open(context.Background(), filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db for aging: %v", err)
	}
	if _, err := db.ExecContext(context.Background(), `
		UPDATE effect_intent
		SET state = 'succeeded', finished_at = '2000-01-01T00:00:00Z', updated_at = '2000-01-01T00:00:00Z'
		WHERE id = ?`, id); err != nil {
		_ = db.Close()
		t.Fatalf("age intent: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close aging db: %v", err)
	}

	out, err := execute(t, "effects", "prune", "--config", cfg)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if !strings.Contains(out, "deleted: 1") || !strings.Contains(out, "preserved_audits: 0") {
		t.Fatalf("prune output = %s", out)
	}
}

func TestEffectsPruneRejectsInvalidCutoff(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	cfg, _ := seedUnknownEffect(t, dataRoot)
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\nstorage:\n  path: %s\n", dataRoot)), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := execute(t, "effects", "prune", "--config", cfg, "--before", "not-a-time"); err == nil || !strings.Contains(err.Error(), "RFC3339Nano") {
		t.Fatalf("invalid cutoff error = %v", err)
	}
}

func TestEffectsPruneRetainsProductionWorkflowChannelAndBroadcastDigestOwners(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339Nano)
	for _, sessID := range []string{"sess-main", "wf-run-dur1", "wf-run-sched1", "wf-run-agent1-step1-1"} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, 'owner-1', '{}', ?, ?)`,
			sessID, nowStr, nowStr,
		); err != nil {
			t.Fatalf("insert session %s: %v", sessID, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at) VALUES ('def-1', 1, 'goal', 'defined', '{}', 'sha', ?)`,
		nowStr,
	); err != nil {
		t.Fatalf("insert workflow_definition: %v", err)
	}
	for _, wf := range []struct {
		id         string
		durableKey string
		state      string
	}{
		{id: "run-dur1", durableKey: "dur-abc123", state: "running"},
		{id: "run-sched1", durableKey: "scheduled/cron:daily:1", state: "succeeded"},
		{id: "run-agent1", durableKey: "dur-agent456", state: "running"},
	} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO workflow_run (id, definition_id, definition_version, durable_key, goal, input_json, status, created_at, updated_at, principal_id, principal_class, agent_id, origin_session_id)
			 VALUES (?, 'def-1', 1, ?, 'goal', '{}', 'running', ?, ?, 'owner-1', 'owner', 'main', 'sess-main')`,
			wf.id, wf.durableKey, nowStr, nowStr,
		); err != nil {
			t.Fatalf("insert workflow_run %s: %v", wf.id, err)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'workflow', X'', ?, ?, ?)`,
			wf.durableKey, wf.state, nowStr, nowStr,
		); err != nil {
			t.Fatalf("insert durable_run %s: %v", wf.durableKey, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('turn-live', 'turn.execute', X'', 'running', ?, ?)`,
		nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert turn-live durable_run: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO broadcast_destination (alias, next_eligible_at, updated_at) VALUES ('dest-1', ?, ?)`,
		nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert broadcast_destination: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO broadcast_item (id, producer, idempotency_key, content_digest, priority, destination_alias, content_json, state, not_before, created_at, updated_at)
		 VALUES ('bcst-parent', 'digest', 'k-parent', 'd-parent', 'info', 'dest-1', '{}', 'scheduled', ?, ?, ?)`,
		nowStr, nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert broadcast parent: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO broadcast_item (id, producer, idempotency_key, content_digest, priority, destination_alias, content_json, state, not_before, digest_parent_id, created_at, updated_at)
		 VALUES ('bcst-member', 'sched', 'k-member', 'd-member', 'info', 'dest-1', '{}', 'cancelled', ?, 'bcst-parent', ?, ?)`,
		nowStr, nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert broadcast member: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('bcst-member', 'broadcast.deliver', X'', 'running', ?, ?)`,
		nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert broadcast member durable_run: %v", err)
	}

	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	j := effects.Journal()
	seedAged := func(req *effect.PrepareRequest) {
		t.Helper()
		intent, err := j.Prepare(ctx, req)
		if err != nil {
			t.Fatalf("Prepare %s: %v", req.IdempotencyKey, err)
		}
		if _, err := db.ExecContext(ctx,
			`UPDATE effect_intent SET state = 'succeeded', finished_at = '2000-01-01T00:00:00Z', updated_at = '2000-01-01T00:00:00Z' WHERE id = ?`,
			intent.ID,
		); err != nil {
			t.Fatalf("age %s: %v", req.IdempotencyKey, err)
		}
	}
	seedAged(&effect.PrepareRequest{
		SessionID: "wf-run-dur1", TurnID: "turn-wf-1", ToolCallID: "c1", IdempotencyKey: "wf/run-dur1/step1",
		Provider: "github", Operation: "comment", Classification: effect.ClassificationEffectful,
		Request: json.RawMessage(`{"a":1}`), AllocateSequence: true, EventInvocation: "i1", EventBranch: "main", EventAuthor: "workflow",
	})
	seedAged(&effect.PrepareRequest{
		SessionID: "wf-run-sched1", TurnID: "turn-wf-2", ToolCallID: "c2", IdempotencyKey: "wf/run-sched1/step1",
		Provider: "github", Operation: "comment", Classification: effect.ClassificationEffectful,
		Request: json.RawMessage(`{"a":2}`), AllocateSequence: true, EventInvocation: "i2", EventBranch: "main", EventAuthor: "workflow",
	})
	seedAged(&effect.PrepareRequest{
		SessionID: "wf-run-agent1-step1-1", TurnID: "wf-run-agent1-step1-1", ToolCallID: "c3", IdempotencyKey: "k-agent-step",
		Provider: "telegram", Operation: "send", Classification: effect.ClassificationEffectful,
		Request: json.RawMessage(`{"a":3}`), AllocateSequence: true, EventInvocation: "i3", EventBranch: "main", EventAuthor: "agent",
	})
	seedAged(&effect.PrepareRequest{
		SessionID: "sess-main", TurnID: "", ToolCallID: "", IdempotencyKey: "telegram:turn-live:c0:deadbeef",
		Provider: "telegram", Operation: "send_message", Classification: effect.ClassificationEffectful,
		Request: json.RawMessage(`{"a":4}`), EventKind: effect.EventKindChannelRequested,
	})
	seedAged(&effect.PrepareRequest{
		SessionID: "sess-main", TurnID: "", ToolCallID: "", IdempotencyKey: "bcst:bcst-parent:a1",
		Provider: "discord", Operation: "send_message", Classification: effect.ClassificationEffectful,
		Request: json.RawMessage(`{"a":5}`), EventKind: effect.EventKindChannelRequested,
	})
	seedAged(&effect.PrepareRequest{
		SessionID: "sess-main", TurnID: "turn-gone", ToolCallID: "c6", IdempotencyKey: "k-gone",
		Provider: "telegram", Operation: "send", Classification: effect.ClassificationEffectful,
		Request: json.RawMessage(`{"a":6}`), AllocateSequence: true, EventInvocation: "i6", EventBranch: "main", EventAuthor: "agent",
	})

	report, err := j.Prune(ctx, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if report.Deleted != 1 || report.PreservedRetained != 5 {
		t.Fatalf("Prune report = %+v, want Deleted=1 PreservedRetained=5", report)
	}
}
