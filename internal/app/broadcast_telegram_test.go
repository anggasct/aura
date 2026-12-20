package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type capturedTelegramSend struct {
	token  string
	chatID int64
	text   string
	mode   string
	noPrev bool
}

type fakeTelegramTransport struct {
	mu       sync.Mutex
	sends    []capturedTelegramSend
	failOn   int
	statusOn int
}

func (f *fakeTelegramTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	bodyBytes, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var payload struct {
		ChatID             int64  `json:"chat_id"`
		Text               string `json:"text"`
		ParseMode          string `json:"parse_mode"`
		LinkPreviewOptions *struct {
			IsDisabled bool `json:"is_disabled"`
		} `json:"link_preview_options"`
	}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return nil, err
	}
	token := strings.TrimPrefix(req.URL.Path, "/bot")
	token = strings.TrimSuffix(token, "/sendMessage")

	f.mu.Lock()
	f.sends = append(f.sends, capturedTelegramSend{
		token:  token,
		chatID: payload.ChatID,
		text:   payload.Text,
		mode:   payload.ParseMode,
		noPrev: payload.LinkPreviewOptions != nil && payload.LinkPreviewOptions.IsDisabled,
	})
	callIdx := len(f.sends)
	failOn := f.failOn
	statusOn := f.statusOn
	f.mu.Unlock()

	if failOn > 0 && callIdx >= failOn {
		code := statusOn
		if code == 0 {
			code = http.StatusBadRequest
		}
		return &http.Response{
			StatusCode: code,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"ok":false,"error_code":403,"description":"forced error"}`)),
		}, nil
	}
	respBody := `{"ok":true,"result":{"message_id":` + strconv.Itoa(100+callIdx) + `}}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(respBody)),
	}, nil
}

func newTestTelegramAdapter(
	t *testing.T,
	cfg *telegram.Config,
	acct *telegram.Account,
	tokenValue string,
	effects *effect.Executor,
	transport http.RoundTripper,
) *telegram.Adapter {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	cursors, err := telegram.NewSQLiteCursorStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteCursorStore: %v", err)
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewSessionEnsurer: %v", err)
	}
	envName := strings.TrimPrefix(acct.BotTokenRef.String(), "env://")
	t.Setenv(envName, tokenValue)
	adapter, err := telegram.New(&telegram.Deps{
		Config:    cfg,
		Account:   acct,
		Cursors:   cursors,
		Effects:   effects,
		Sessions:  sessions,
		Logger:    slog.New(slog.DiscardHandler),
		Transport: transport,
	})
	if err != nil {
		t.Fatalf("telegram.New(%s): %v", acct.Name, err)
	}
	return adapter
}

func TestTelegramBroadcastSenderDeliverNamedNumericMultiAccountAndTaint(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	transport := &fakeTelegramTransport{}

	tgCfg := telegram.Default()
	tgCfg.Enabled = true
	tgCfg.Accounts = []telegram.Account{
		{
			Name:               "primary",
			BotTokenRef:        secrettest.Ref("env://TG_BCST_PRIMARY"),
			Mode:               telegram.ModePolling,
			AcceptPrivateChats: true,
			LinkPreviews:       true,
			AllowedUserIDs:     []string{"1065778107"},
			AllowedChatIDs:     []string{"-1001111111111"},
		},
		{
			Name:               "secondary",
			BotTokenRef:        secrettest.Ref("env://TG_BCST_SECONDARY"),
			Mode:               telegram.ModePolling,
			AcceptPrivateChats: true,
			LinkPreviews:       true,
			AllowedUserIDs:     []string{"200200200"},
		},
	}
	cfg := &appconfig.Config{
		Channels: appconfig.Channels{Telegram: tgCfg},
		Owner:    &principal.Owner{Identities: []string{"telegram:1065778107"}},
	}
	a1 := newTestTelegramAdapter(t, &cfg.Channels.Telegram, &cfg.Channels.Telegram.Accounts[0], "tok-primary", effects, transport)
	a2 := newTestTelegramAdapter(t, &cfg.Channels.Telegram, &cfg.Channels.Telegram.Accounts[1], "tok-secondary", effects, transport)

	senders := buildBroadcastSenders(cfg, []runtimechannelhost.ChannelPort{a1, a2}, effects, sessions, nil)
	sender, ok := senders["telegram"]
	if !ok {
		t.Fatal("buildBroadcastSenders did not wire telegram sender")
	}

	outcome, err := sender.Send(t.Context(), &broadcast.SendRequest{
		Route:          broadcast.Route{Source: "telegram", Instance: "primary"},
		Text:           "hello owner https://example.com",
		SessionID:      "broadcast:me",
		IdempotencyKey: "bcst:1:a1",
		Tainted:        false,
	})
	if err != nil || !outcome.Succeeded || outcome.Ambiguous || outcome.IntentID == "" {
		t.Fatalf("named send = (%+v, %v), want succeeded", outcome, err)
	}

	outcome2, err := sender.Send(t.Context(), &broadcast.SendRequest{
		Route:          broadcast.Route{Source: "telegram", Instance: "200200200"},
		Text:           "tainted link https://evil.example",
		SessionID:      "broadcast:sec",
		IdempotencyKey: "bcst:2:a1",
		Tainted:        true,
	})
	if err != nil || !outcome2.Succeeded || outcome2.Ambiguous {
		t.Fatalf("secondary numeric send = (%+v, %v), want succeeded", outcome2, err)
	}

	outcome3, err := sender.Send(t.Context(), &broadcast.SendRequest{
		Route:          broadcast.Route{Source: "telegram", Instance: "-1001111111111"},
		Text:           "group alert",
		SessionID:      "broadcast:grp",
		IdempotencyKey: "bcst:3:a1",
	})
	if err != nil || !outcome3.Succeeded {
		t.Fatalf("group send = (%+v, %v), want succeeded", outcome3, err)
	}

	transport.mu.Lock()
	defer transport.mu.Unlock()
	if len(transport.sends) != 3 {
		t.Fatalf("sends = %d, want 3", len(transport.sends))
	}
	if transport.sends[0].token != "tok-primary" || transport.sends[0].chatID != 1065778107 || transport.sends[0].noPrev {
		t.Errorf("send[0] = %+v, want tok-primary chat 1065778107 previews enabled", transport.sends[0])
	}
	if transport.sends[1].token != "tok-secondary" || transport.sends[1].chatID != 200200200 || !transport.sends[1].noPrev {
		t.Errorf("send[1] = %+v, want tok-secondary chat 200200200 previews disabled (tainted)", transport.sends[1])
	}
	if transport.sends[2].token != "tok-primary" || transport.sends[2].chatID != -1001111111111 {
		t.Errorf("send[2] = %+v, want tok-primary group chat -1001111111111", transport.sends[2])
	}
}

func TestTelegramBroadcastSenderMultiChunkPartialFailureReturnsAmbiguous(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	transport := &fakeTelegramTransport{failOn: 2, statusOn: http.StatusForbidden}

	tgCfg := telegram.Default()
	tgCfg.Enabled = true
	tgCfg.Accounts = []telegram.Account{
		{
			Name:               "owner",
			BotTokenRef:        secrettest.Ref("env://TG_BCST_CHUNK"),
			Mode:               telegram.ModePolling,
			AcceptPrivateChats: true,
			AllowedUserIDs:     []string{"1065778107"},
		},
	}
	cfg := &appconfig.Config{Channels: appconfig.Channels{Telegram: tgCfg}}
	adapter := newTestTelegramAdapter(t, &cfg.Channels.Telegram, &cfg.Channels.Telegram.Accounts[0], "tok-chunk", effects, transport)
	senders := buildBroadcastSenders(cfg, []runtimechannelhost.ChannelPort{adapter}, effects, sessions, nil)

	longText := strings.Repeat("digest line item\n", 350)
	if len(telegram.SplitMessage(longText)) < 2 {
		t.Fatal("test payload must split into at least 2 chunks")
	}

	outcome, err := senders["telegram"].Send(t.Context(), &broadcast.SendRequest{
		Route:          broadcast.Route{Source: "telegram", Instance: "owner"},
		Text:           longText,
		SessionID:      "broadcast:me",
		IdempotencyKey: "bcst:digest:a1",
	})
	if err != nil {
		t.Fatalf("partial multi-chunk Send returned err = %v, want nil with Ambiguous=true", err)
	}
	if !outcome.Ambiguous || outcome.Succeeded || outcome.IntentID == "" {
		t.Fatalf("partial multi-chunk outcome = %+v, want Ambiguous=true Succeeded=false with IntentID", outcome)
	}
}

func TestBroadcastEffectProvidersWiresTelegramForReconcile(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	tgCfg := telegram.Default()
	tgCfg.Enabled = true
	tgCfg.Accounts = []telegram.Account{
		{Name: "primary", BotTokenRef: secrettest.Ref("env://TG_REC_1"), Mode: telegram.ModePolling, AcceptPrivateChats: true, AllowedUserIDs: []string{"1001"}},
		{Name: "secondary", BotTokenRef: secrettest.Ref("env://TG_REC_2"), Mode: telegram.ModePolling, AcceptPrivateChats: true, AllowedUserIDs: []string{"2002"}},
	}
	cfg := &appconfig.Config{Channels: appconfig.Channels{Telegram: tgCfg}}
	providers, err := broadcastEffectProviders(cfg, db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("broadcastEffectProviders: %v", err)
	}
	for _, key := range []string{"telegram", "telegram:primary", "telegram:secondary"} {
		if providers[key] == nil {
			t.Errorf("provider %q not wired", key)
		}
	}

	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	seedDB := openDatabaseFile(t, dbPath)
	effects, err := newChannelEffects(seedDB, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	if err := ensureBroadcastSession(t.Context(), turnstore.NewSessionService(seedDB), "broadcast:me"); err != nil {
		t.Fatalf("ensureBroadcastSession: %v", err)
	}
	intent, err := effects.Journal().Prepare(t.Context(), &effect.PrepareRequest{
		SessionID:      "broadcast:me",
		IdempotencyKey: "bcst:tg-unk:a1",
		Provider:       "telegram",
		Operation:      telegram.OpSendMessage,
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{"chat_id":1001,"text":"hi"}`),
		EventKind:      effect.EventKindChannelRequested,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	started, err := effects.Journal().Start(t.Context(), intent.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := effects.Journal().MarkUnknown(t.Context(), started.ID, started.LeaseToken); err != nil {
		t.Fatalf("MarkUnknown: %v", err)
	}
	now := "2026-09-12T12:00:00Z"
	if _, err := seedDB.ExecContext(t.Context(), `INSERT INTO broadcast_item (id, producer, idempotency_key, content_digest, priority, destination_alias, content_json, state, not_before, attempt_count, effect_id, created_at, updated_at) VALUES (?, 'cron', 'k-tg-unk', 'd-tg-unk', 'urgent', 'me', '{"text":"hi"}', 'unknown', ?, 1, ?, ?, ?)`,
		"bcst-tg-unk", now, intent.ID, now, now); err != nil {
		t.Fatalf("seed broadcast_item: %v", err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	content := "version: 1\nstorage:\n  path: " + dataDir + "\nchannels:\n  telegram:\n    enabled: true\n    accounts:\n      - name: owner\n        bot_token_ref: env://TG_REC_CLI\n        allowed_user_ids: [\"1001\"]\nbroadcast:\n  destinations:\n    me: telegram:owner\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	out, err := runBroadcastCommand(t, &GlobalFlags{ConfigPath: cfgPath}, "reconcile", "bcst-tg-unk")
	if err != nil {
		t.Fatalf("reconcile: %v\n%s", err, out)
	}
	if !strings.Contains(out, "reconciliation_unsupported") || strings.Contains(out, "not wired") {
		t.Fatalf("reconcile output = %q, want reconciliation_unsupported and not provider-not-wired", out)
	}
}

func TestDiscordBroadcastSenderRejectsNonNumericInstance(t *testing.T) {
	t.Parallel()
	sender := &discordBroadcastSender{adapter: &discord.Adapter{}}
	_, err := sender.Send(context.Background(), &broadcast.SendRequest{
		Route:          broadcast.Route{Source: "discord", Instance: "owner"},
		Text:           "hello",
		SessionID:      "broadcast:default",
		IdempotencyKey: "bcst:bad:a1",
	})
	if err == nil || !fault.HasCode(err, broadcast.ErrorCodeInvalidArgument) {
		t.Fatalf("Send(non-numeric) err = %v, want broadcast invalid_argument", err)
	}
}

func TestCLIBroadcastChannelsMatchesEnabledConfig(t *testing.T) {
	t.Parallel()
	ch := cliBroadcastChannels{
		channels: &appconfig.Channels{
			Telegram: telegram.Config{
				Enabled:  true,
				Accounts: []telegram.Account{{Name: "owner"}},
			},
			Discord: discord.Config{
				Enabled:  false,
				Accounts: []discord.Account{{Name: "owner"}},
			},
		},
	}
	if !ch.Registered("telegram") {
		t.Error("expected enabled telegram to be registered")
	}
	if ch.Registered("discord") {
		t.Error("expected disabled discord not to be registered")
	}
	if ch.Registered("slack") {
		t.Error("expected unsupported channel not to be registered")
	}
}
