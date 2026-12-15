package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

func writeBroadcastCLIConfig(t *testing.T, dataDir string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "version: 1\nstorage:\n  path: " + dataDir + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func seedBroadcastCLIItem(t *testing.T, dbPath, id, state, content string) {
	t.Helper()
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		sqlitetest.Seed(t, dbPath, Schemas()...)
	}
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	now := "2026-09-12T12:00:00Z"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO broadcast_item (id, producer, idempotency_key, content_digest, priority, destination_alias, content_json, state, not_before, attempt_count, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, "cron", "key-"+id, "digest-"+id, "info", "default", content, state, now, 0, now, now); err != nil {
		t.Fatalf("seed item: %v", err)
	}
}

func runBroadcastCommand(t *testing.T, gf *GlobalFlags, args ...string) (string, error) {
	t.Helper()
	restoreDefaultLogger(t)
	root := NewRootCommand()
	full := append([]string{"--config", gf.ConfigPath, "broadcast"}, args...)
	out := &bytes.Buffer{}
	errBuf := &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(errBuf)
	root.SetArgs(full)
	err := root.ExecuteContext(t.Context())
	return out.String(), err
}

func TestBroadcastStatusHidesContentByDefault(t *testing.T) {
	dataDir := t.TempDir()
	seedBroadcastCLIItem(t, filepath.Join(dataDir, "aura.db"), "bcst-1", "scheduled", `{"text":"secret plans"}`)
	gf := &GlobalFlags{ConfigPath: writeBroadcastCLIConfig(t, dataDir)}

	out, err := runBroadcastCommand(t, gf, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"bcst-1", "scheduled", "info", "default"} {
		if !strings.Contains(out, want) {
			t.Errorf("status output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret plans") {
		t.Errorf("status leaks content by default:\n%s", out)
	}

	out, err = runBroadcastCommand(t, gf, "status", "--show-content")
	if err != nil {
		t.Fatalf("status --show-content: %v", err)
	}
	if !strings.Contains(out, "secret plans") {
		t.Errorf("explicit content flag hides content:\n%s", out)
	}
}

func TestBroadcastStatusFiltersState(t *testing.T) {
	dataDir := t.TempDir()
	seedBroadcastCLIItem(t, filepath.Join(dataDir, "aura.db"), "bcst-1", "scheduled", `{"text":"a"}`)
	seedBroadcastCLIItem(t, filepath.Join(dataDir, "aura.db"), "bcst-2", "held", `{"text":"b"}`)
	gf := &GlobalFlags{ConfigPath: writeBroadcastCLIConfig(t, dataDir)}

	out, err := runBroadcastCommand(t, gf, "status", "--state", "held")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(out, "bcst-2") || strings.Contains(out, "bcst-1") {
		t.Errorf("state filter wrong:\n%s", out)
	}
	if _, err := runBroadcastCommand(t, gf, "status", "--state", "flying"); err == nil {
		t.Error("invalid state accepted")
	}
}

func TestBroadcastReconcileReportsNoop(t *testing.T) {
	dataDir := t.TempDir()
	seedBroadcastCLIItem(t, filepath.Join(dataDir, "aura.db"), "bcst-1", "scheduled", `{"text":"a"}`)
	seedBroadcastCLIItem(t, filepath.Join(dataDir, "aura.db"), "bcst-9", "unknown", `{"text":"b"}`)
	gf := &GlobalFlags{ConfigPath: writeBroadcastCLIConfig(t, dataDir)}

	out, err := runBroadcastCommand(t, gf, "reconcile", "bcst-9")
	if err != nil {
		t.Fatalf("reconcile unknown without effect: %v", err)
	}
	if !strings.Contains(out, "unchanged") {
		t.Errorf("reconcile output wrong:\n%s", out)
	}
	if _, err := runBroadcastCommand(t, gf, "reconcile", "missing"); err == nil {
		t.Error("missing item accepted")
	}
}

func TestBroadcastNotifyCLISubmitsToOwnerDestinationWithUrgent(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)

	noOwnerCfg := writeBroadcastCLIConfig(t, dataDir)
	if _, err := runBroadcastCommand(t, &GlobalFlags{ConfigPath: noOwnerCfg}, "notify", "hello"); err == nil || !strings.Contains(err.Error(), "capability_unavailable") {
		t.Fatalf("notify without owner_destination err = %v, want capability_unavailable", err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	content := "version: 1\nstorage:\n  path: " + dataDir + "\nchannels:\n  telegram:\n    enabled: true\n    accounts:\n      - name: owner\n        bot_token_ref: env://TELEGRAM_BOT_TOKEN\n        allowed_user_ids: [\"1065778107\"]\nbroadcast:\n  destinations:\n    me: telegram:owner\n  owner_destination: me\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	out, err := runBroadcastCommand(t, &GlobalFlags{ConfigPath: cfgPath}, "notify", "--priority", "urgent", "backup", "complete")
	if err != nil {
		t.Fatalf("notify urgent: %v\n%s", err, out)
	}
	for _, want := range []string{"priority: urgent", "destination: me"} {
		if !strings.Contains(out, want) {
			t.Errorf("notify output lacks %q:\n%s", want, out)
		}
	}
	db := openDatabaseFile(t, dbPath)
	if n := countRows(t, db, `SELECT COUNT(*) FROM broadcast_item WHERE destination_alias = 'me' AND priority = 'urgent'`); n != 1 {
		t.Fatalf("broadcast_item rows = %d, want 1", n)
	}
}

func TestBroadcastReconcileRestartsAnEndedRun(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "aura.db")
	seedBroadcastCLIItem(t, dbPath, "bcst-1", "scheduled", `{"text":"a"}`)
	db := openDatabaseFile(t, dbPath)
	now := "2026-09-12T12:00:00Z"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO durable_run (key, handler, payload, state, claim, created_at, updated_at) VALUES (?, ?, ?, 'failed', 3, ?, ?)`,
		"bcst-1", broadcast.HandlerName, []byte("bcst-1"), now, now); err != nil {
		t.Fatalf("seed the ended run: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO durable_action (run_key, action_key, outcome, result, created_at) VALUES (?, ?, 'result', ?, ?)`,
		"bcst-1", "send", []byte("{}"), now); err != nil {
		t.Fatalf("seed the journal: %v", err)
	}
	gf := &GlobalFlags{ConfigPath: writeBroadcastCLIConfig(t, dataDir)}

	out, err := runBroadcastCommand(t, gf, "reconcile", "bcst-1")
	if err != nil {
		t.Fatalf("reconcile: %v\n%s", err, out)
	}
	if !strings.Contains(out, "result: run started") {
		t.Errorf("reconcile output wrong:\n%s", out)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM durable_run WHERE key = 'bcst-1' AND state = 'running' AND claim = 3`); n != 1 {
		t.Fatalf("running rows with the claim counter kept = %d, want 1", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM durable_action WHERE run_key = 'bcst-1'`); n != 0 {
		t.Fatalf("journal rows = %d, want 0", n)
	}
}

func TestDiscordBroadcastSenderReportsAStartedIntentAsAmbiguous(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		finish    func(ctx context.Context, journal *effect.Journal, started *effect.Intent) (*effect.Intent, error)
		succeeded bool
		ambiguous bool
	}{
		{name: "an intent an interrupted call left started", ambiguous: true},
		{name: "a failed intent", finish: func(ctx context.Context, journal *effect.Journal, started *effect.Intent) (*effect.Intent, error) {
			return journal.Fail(ctx, started.ID, started.LeaseToken, "discord_rejected")
		}},
		{name: "a succeeded intent", succeeded: true, finish: func(ctx context.Context, journal *effect.Journal, started *effect.Intent) (*effect.Intent, error) {
			return journal.Succeed(ctx, started.ID, started.LeaseToken, json.RawMessage(`{"message_id":"m1"}`))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := sqlitetest.OpenMigrated(t, Schemas()...)
			sessions := turnstore.NewSessionService(db)
			now := time.Now().UTC()
			if err := sessions.Create(t.Context(), &turn.Session{ID: "broadcast:default", OwnerID: "broadcast", Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatalf("Create session: %v", err)
			}
			effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatalf("NewChannelEffects: %v", err)
			}
			payload, err := json.Marshal(discord.SendOperation{ChannelID: "123456", Text: "hello", Previews: true})
			if err != nil {
				t.Fatalf("encode the request: %v", err)
			}
			prepared, err := effects.Journal().Prepare(t.Context(), &effect.PrepareRequest{
				SessionID:      "broadcast:default",
				IdempotencyKey: "bcst:bcst-1:a1",
				Provider:       "discord",
				Operation:      discord.OpSendMessage,
				Classification: effect.ClassificationEffectful,
				Request:        payload,
				EventKind:      effect.EventKindChannelRequested,
			})
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}
			started, err := effects.Journal().Start(t.Context(), prepared.ID)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			if tc.finish != nil {
				if _, err := tc.finish(t.Context(), effects.Journal(), started); err != nil {
					t.Fatalf("finish the intent: %v", err)
				}
			}
			before, err := effects.Journal().Get(t.Context(), prepared.ID)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}

			sender := &discordBroadcastSender{adapter: &discord.Adapter{}, effects: effects, sessions: sessions}
			outcome, err := sender.Send(t.Context(), &broadcast.SendRequest{
				Route:          broadcast.Route{Source: "discord", Instance: "123456"},
				Text:           "hello",
				SessionID:      "broadcast:default",
				IdempotencyKey: "bcst:bcst-1:a1",
			})
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			if outcome.IntentID != prepared.ID || outcome.Succeeded != tc.succeeded || outcome.Ambiguous != tc.ambiguous {
				t.Errorf("outcome = %+v, want intent %s, succeeded %t, ambiguous %t", outcome, prepared.ID, tc.succeeded, tc.ambiguous)
			}
			after, err := effects.Journal().Get(t.Context(), prepared.ID)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if after.State != before.State || !after.UpdatedAt.Equal(before.UpdatedAt) {
				t.Errorf("intent after the send = %s at %s, want %s at %s, not invoked", after.State, after.UpdatedAt, before.State, before.UpdatedAt)
			}
		})
	}
}

func TestBroadcastReconcileCLIOperatorResolution(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	content := "version: 1\nstorage:\n  path: " + dataDir + "\nchannels:\n  telegram:\n    enabled: true\n    accounts:\n      - name: owner\n        bot_token_ref: env://TELEGRAM_BOT_TOKEN\n        allowed_user_ids: [\"1065778107\"]\nbroadcast:\n  destinations:\n    me: telegram:owner\n  owner_destination: me\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	gf := &GlobalFlags{ConfigPath: cfgPath}

	db := openDatabaseFile(t, dbPath)
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	if err := sessions.Create(t.Context(), &turn.Session{ID: "broadcast:me", OwnerID: "broadcast", Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	prepared, err := effects.Journal().Prepare(t.Context(), &effect.PrepareRequest{
		SessionID:      "broadcast:me",
		IdempotencyKey: "bcst:bcst-cli-1:a1",
		Provider:       "telegram",
		Operation:      "send_message",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{"text":"cli resend test"}`),
		EventKind:      effect.EventKindChannelRequested,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	started, err := effects.Journal().Start(t.Context(), prepared.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := effects.Journal().MarkUnknown(t.Context(), started.ID, started.LeaseToken); err != nil {
		t.Fatalf("MarkUnknown: %v", err)
	}
	store, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if _, _, err := store.Insert(t.Context(), &broadcast.ItemRecord{
		ID:               "bcst-cli-1",
		Producer:         "cron",
		IdempotencyKey:   "key-cli-1",
		ContentDigest:    "digest-cli-1",
		Priority:         broadcast.PriorityWarning,
		DestinationAlias: "me",
		ContentJSON:      `{"text":"cli resend test"}`,
		State:            broadcast.StateUnknown,
		EffectID:         started.ID,
		NotBefore:        now,
		CreatedAt:        now,
		UpdatedAt:        now,
		Tainted:          true,
	}); err != nil {
		t.Fatalf("Insert broadcast_item: %v", err)
	}

	if _, err := runBroadcastCommand(t, gf, "reconcile", "bcst-cli-1", "--action", "resend"); err == nil {
		t.Fatal("resend without --reason succeeded")
	}

	out, err := runBroadcastCommand(t, gf, "reconcile", "bcst-cli-1", "--action", "resend", "--reason", "verified missing in telegram", "--json")
	if err != nil {
		t.Fatalf("reconcile resend: %v\n%s", err, out)
	}
	var payload struct {
		ID       string `json:"id"`
		Result   string `json:"result"`
		State    string `json:"state"`
		EffectID string `json:"effect_id"`
		ResendID string `json:"resend_id"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("unmarshal json output %q: %v", out, err)
	}
	if payload.ID != "bcst-cli-1" || payload.Result != "resent" || payload.State != broadcast.StateCancelled || payload.EffectID != started.ID || payload.ResendID == "" {
		t.Fatalf("json payload = %+v", payload)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM effect_approval WHERE intent_id = ? AND action = 'mark_failed'`, started.ID); n != 1 {
		t.Fatalf("effect_approval rows = %d, want 1", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM durable_run WHERE key = ? AND handler = ?`, payload.ResendID, broadcast.HandlerName); n != 1 {
		t.Fatalf("durable_run rows for resend = %d, want 1", n)
	}
	resent, err := store.Item(t.Context(), payload.ResendID)
	if err != nil {
		t.Fatalf("load resent item: %v", err)
	}
	if !resent.Tainted || resent.Producer != "broadcast-reconcile" || resent.IdempotencyKey != "resend:bcst-cli-1" {
		t.Fatalf("resent item = %+v", resent)
	}
}
