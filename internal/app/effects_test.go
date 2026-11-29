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

func TestEffectsReconcileStubIsGone(t *testing.T) {
	if code := exitCodeOf(t, "effects", "reconcile", "eff-1"); code != 2 {
		t.Fatalf("exitCodeOf(effects reconcile) = %d, want 2", code)
	}
}

func TestEffectsPruneUsesThirtyDayDefault(t *testing.T) {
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
	dataRoot := t.TempDir()
	cfg, _ := seedUnknownEffect(t, dataRoot)
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\nstorage:\n  path: %s\n", dataRoot)), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := execute(t, "effects", "prune", "--config", cfg, "--before", "not-a-time"); err == nil || !strings.Contains(err.Error(), "RFC3339Nano") {
		t.Fatalf("invalid cutoff error = %v", err)
	}
}
