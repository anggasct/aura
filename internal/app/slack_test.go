package app

import (
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/slack"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestSlackChannelCompositionRootWiring(t *testing.T) {
	t.Setenv("TEST_APP_SLACK_BOT", "xoxb-app-wiring-bot-1234567890")
	t.Setenv("TEST_APP_SLACK_SIGN", "app-wiring-signing-secret-1234")

	cfg := appconfig.Default()
	cfg.Channels.Slack.Enabled = true
	cfg.Channels.Slack.Mode = slack.ModeHTTP
	cfg.Channels.Slack.TeamID = "T01234567"
	cfg.Channels.Slack.AllowedUserIDs = []string{"U01234567"}
	cfg.Channels.Slack.AllowedConversationIDs = []string{"C01234567"}
	var botRef, signRef secret.Ref
	if err := botRef.UnmarshalText([]byte("env://TEST_APP_SLACK_BOT")); err != nil {
		t.Fatalf("botRef: %v", err)
	}
	if err := signRef.UnmarshalText([]byte("env://TEST_APP_SLACK_SIGN")); err != nil {
		t.Fatalf("signRef: %v", err)
	}
	cfg.Channels.Slack.BotTokenRef = botRef
	cfg.Channels.Slack.SigningSecretRef = signRef

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), storage.Schema())
	reg, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	router, err := auraagent.NewRouter(reg, channelAccounts(&cfg.Channels), cfg.Bindings)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	res, err := buildServerChannelsWithSpeech(t.Context(), &cfg, router, db, t.TempDir(), noop.NewMeterProvider(), nil, nil, slog.New(slog.DiscardHandler), nil, nil, nil, false, nil, nil)
	if err != nil {
		t.Fatalf("buildServerChannelsWithSpeech: %v", err)
	}
	if len(res.ports) != 1 {
		t.Fatalf("ports len = %d, want 1", len(res.ports))
	}
	if len(res.checks) != 1 || res.checks[0].ID != slack.ChannelNamePrefix {
		t.Fatalf("health checks = %+v, want 1 slack check", res.checks)
	}
	if len(res.approvers) != 1 {
		t.Fatalf("approvers len = %d, want 1", len(res.approvers))
	}
	srv, err := buildSlackWebhookServer(&cfg, res.ports)
	if err != nil || srv.Name() != "slack-webhook" {
		t.Fatalf("buildSlackWebhookServer = (%v, %v)", srv, err)
	}
	providers := enabledChannelEffectProviders(&cfg)
	if len(providers) != 1 || providers[0] != slack.ProviderName {
		t.Fatalf("enabledChannelEffectProviders = %v, want [slack]", providers)
	}
}
