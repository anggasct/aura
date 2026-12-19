package config

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func mustSecretRef(t *testing.T, raw string) secret.Ref {
	t.Helper()
	var ref secret.Ref
	if err := ref.UnmarshalText([]byte(raw)); err != nil {
		t.Fatalf("unmarshal secret ref %q: %v", raw, err)
	}
	return ref
}

func buildCanaryFullConfig(t *testing.T) (*Config, capability.Report, []string) {
	t.Helper()
	cfg := Default()

	canaries := []string{
		"CANARY_PRIMARY_KEY_ENV",
		"CANARY_CUSTOM_KEY_FILE",
		"/canary/private/model.key",
		"canary_url_user",
		"canary_url_pass",
		"canary-model-host.internal",
		"canary_query_token",
		"canary_provider_hdr_secret",
		"canary-preset-host.internal",
		"canary_custom_hdr_secret",
		"canary-custom-host.internal",
		"CANARY_DISCORD_BOT_TOKEN",
		"canary_discord_user_991",
		"canary_discord_guild_882",
		"canary_discord_chan_773",
		"CANARY_TELEGRAM_BOT_TOKEN",
		"CANARY_TELEGRAM_WEBHOOK_SEC",
		"canary_telegram_user_664",
		"canary_telegram_chat_555",
		"canary-tg-webhook.internal",
		"canary-email@private.example",
		"canary-imap.private.example",
		"canary_imap_user",
		"CANARY_IMAP_PASS_REF",
		"canary-smtp.private.example",
		"canary_smtp_user",
		"CANARY_SMTP_PASS_REF",
		"canary-sender@private.example",
		"CANARY_WEBHOOK_HMAC_ENV",
		"/canary/bin/mcp-server",
		"canary_mcp_secret_arg",
		"CANARY_MCP_ENV_VAL",
		"canary-mcp-remote.internal",
		"CANARY_MCP_STATIC_CRED",
		"CANARY_MCP_OAUTH_ID",
		"CANARY_MCP_OAUTH_SECRET",
		"canary-embed.internal",
		"CANARY_EMBED_KEY_REF",
		"canary-rerank.internal",
		"CANARY_RERANK_KEY_REF",
		"canary-sync-remote.internal",
		"CANARY_SYNC_SSH_REF",
		"CANARY_SYNC_HOSTS_REF",
		"canary_owner_identity_42",
		"/canary/private/storage/root",
		"/canary/private/backup/dir",
		"/canary/private/workspace/dir",
		"/canary/private/workflows/dir",
		"/canary/private/skills/root",
		"canary_broadcast_dest_alias",
		"telegram:main:canary_chat_999",
		"canary-app.private.example",
		"CANARY_APNS_KEY_REF",
		"canary-fcm-project",
		"CANARY_FCM_SA_REF",
	}

	cfg.Storage.Path = "/canary/private/storage/root"
	cfg.Storage.BackupDirectory = "/canary/private/backup/dir"
	cfg.Tools.Workspace = "/canary/private/workspace/dir"
	cfg.Tools.ReadCache = &toolbroker.ReadCacheConfig{Enabled: true}
	cfg.Workflows.DefinitionsDir = "/canary/private/workflows/dir"
	cfg.Skills.Roots = []string{"/canary/private/skills/root"}
	cfg.Owner = &principal.Owner{Identities: []string{"telegram:canary_owner_identity_42"}}

	cfg.Memory.Enabled = true
	cfg.Memory.EmbeddingEnabled = true
	cfg.Memory.MaxDocuments = 15
	cfg.Memory.RecallTokenBudget = 3000

	cfg.Profile.Enabled = true
	cfg.Profile.EmbeddingEnabled = true
	cfg.Profile.MaxContextFacts = 25

	cfg.Context.Enabled = true
	cfg.Context.RecentCompleteTurns = 8

	cfg.Models.Providers = map[string]model.ProviderPreset{
		"corp": {
			Protocol:        model.ProtocolOpenAIChatCompat,
			BaseURL:         "https://canary-preset-host.internal/v1",
			AuthScheme:      model.ProviderAuthBearer,
			Headers:         map[string]string{"Authorization": "Bearer canary_provider_hdr_secret"},
			SessionBehavior: model.ProviderSessionNone,
		},
	}
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {
			Provider:  "openai",
			Model:     "gpt-5",
			APIKeyRef: mustSecretRef(t, "env://CANARY_PRIMARY_KEY_ENV"),
			Capabilities: model.Capabilities{
				Streaming:     true,
				Tools:         true,
				DeferredTools: true,
				Vision:        true,
				Reasoning:     true,
				ContextTokens: 200000,
				Tokenizer:     "o200k_base",
			},
		},
		"local": {
			Provider:  "openai",
			Model:     "qwen-local",
			BaseURL:   "http://127.0.0.1:11434/v1",
			APIKeyRef: mustSecretRef(t, "file:///canary/private/model.key"),
			Capabilities: model.Capabilities{
				Streaming:     true,
				Tools:         true,
				ContextTokens: 32768,
				Tokenizer:     "cl100k_base",
			},
		},
		"custom_ep": {
			Model:     "custom-model",
			APIKeyRef: mustSecretRef(t, "env://CANARY_CUSTOM_KEY_FILE"),
			Custom: &model.CustomProvider{
				Protocol:        model.ProtocolOpenAIResponses,
				BaseURL:         "https://canary_url_user:canary_url_pass@canary-custom-host.internal/v1?token=canary_query_token",
				AuthScheme:      model.ProviderAuthBearer,
				Headers:         map[string]string{"X-Api-Key": "canary_custom_hdr_secret"},
				SessionBehavior: model.ProviderSessionNone,
			},
			Capabilities: model.Capabilities{
				Streaming:     true,
				ContextTokens: 64000,
				Tokenizer:     "cl100k_base",
			},
		},
		"corp_model": {
			Provider: "corp",
			Model:    "corp-llm",
			BaseURL:  "https://canary-model-host.internal/v1",
			Capabilities: model.Capabilities{
				ContextTokens: 128000,
				Tokenizer:     "cl100k_base",
			},
		},
	}
	cfg.Models.Routing = map[string]string{
		"agent":     "primary",
		"summarize": "local",
	}
	cfg.ModelRoutes = map[string]model.ModelRoute{
		"fast": {
			Candidates:          []string{"local", "primary"},
			MaxProviderAttempts: 3,
			RetryDelayBudget:    configkit.Duration(10 * time.Second),
			CostBudgetUSD:       0.25,
		},
		"deep": {
			Candidates:          []string{"primary", "corp_model"},
			MaxProviderAttempts: 4,
			RetryDelayBudget:    configkit.Duration(20 * time.Second),
			CostBudgetUSD:       1.50,
		},
	}
	cfg.Models.Adaptive = &model.AdaptiveConfig{
		Enabled:   true,
		FastRoute: "fast",
		DeepRoute: "deep",
	}

	cfg.Broadcast.Destinations = map[string]string{
		"canary_broadcast_dest_alias": "telegram:main:canary_chat_999",
	}
	cfg.Broadcast.OwnerDestination = "canary_broadcast_dest_alias"

	cfg.Channels.Discord = discord.Config{
		Enabled: true,
		Accounts: []discord.Account{
			{
				Name:              "main",
				BotTokenRef:       mustSecretRef(t, "env://CANARY_DISCORD_BOT_TOKEN"),
				AllowedUserIDs:    []string{"canary_discord_user_991"},
				AllowedGuildIDs:   []string{"canary_discord_guild_882"},
				AllowedChannelIDs: []string{"canary_discord_chan_773"},
			},
		},
	}
	cfg.Channels.Telegram = telegram.Config{
		Enabled: true,
		Accounts: []telegram.Account{
			{
				Name:             "main",
				BotTokenRef:      mustSecretRef(t, "env://CANARY_TELEGRAM_BOT_TOKEN"),
				WebhookSecretRef: mustSecretRef(t, "env://CANARY_TELEGRAM_WEBHOOK_SEC"),
				AllowedUserIDs:   []string{"canary_telegram_user_664"},
				AllowedChatIDs:   []string{"canary_telegram_chat_555"},
			},
		},
		Webhook: telegram.WebhookConfig{
			PublicBaseURL: "https://canary-tg-webhook.internal/hook",
		},
	}
	cfg.Channels.Email = email.Config{
		Enabled: true,
		Accounts: []email.Account{
			{
				Name:    "inbox",
				Address: "canary-email@private.example",
				IMAP: email.IMAPConfig{
					Host:        "canary-imap.private.example",
					Port:        993,
					Username:    "canary_imap_user",
					PasswordRef: mustSecretRef(t, "env://CANARY_IMAP_PASS_REF"),
				},
				SMTP: email.SMTPConfig{
					Host:        "canary-smtp.private.example",
					Port:        465,
					Username:    "canary_smtp_user",
					PasswordRef: mustSecretRef(t, "env://CANARY_SMTP_PASS_REF"),
				},
				AllowedSenders: []string{"canary-sender@private.example"},
			},
		},
	}
	cfg.Channels.HTTP.Enabled = true
	cfg.Channels.HTTP.ListenAddress = "127.0.0.1:18888"
	cfg.Channels.App.Enabled = true
	cfg.Channels.App.ListenAddress = "127.0.0.1:18890"
	cfg.Channels.App.PublicBaseURL = "https://canary-app.private.example"
	cfg.Channels.App.Push.APNs.Enabled = true
	cfg.Channels.App.Push.APNs.TeamID = "TEAM123456"
	cfg.Channels.App.Push.APNs.KeyID = "KEY1234567"
	cfg.Channels.App.Push.APNs.BundleID = "com.example.aura"
	cfg.Channels.App.Push.APNs.PrivateKeyRef = mustSecretRef(t, "env://CANARY_APNS_KEY_REF")
	cfg.Channels.App.Push.FCM.Enabled = true
	cfg.Channels.App.Push.FCM.ProjectID = "canary-fcm-project"
	cfg.Channels.App.Push.FCM.ServiceAccountRef = mustSecretRef(t, "env://CANARY_FCM_SA_REF")

	cfg.Webhook = platformwebhook.Config{
		Enabled: true,
		Listen:  "127.0.0.1:18889",
		Keys: []platformwebhook.Key{
			{ID: "k1", SecretEnv: "CANARY_WEBHOOK_HMAC_ENV"},
		},
	}

	cfg.Plugins = &plugin.Config{
		Desired: []plugin.Desired{
			{ID: "zeta-plugin", Version: "1.0.0", Enabled: true},
			{ID: "alpha-plugin", Version: "2.1.0", Enabled: true},
		},
		HotReload: &plugin.HotReloadConfig{
			Enabled:      true,
			PollInterval: configkit.Duration(5 * time.Second),
			DrainGrace:   configkit.Duration(10 * time.Second),
		},
	}
	cfg.MCP = &mcp.Config{
		Servers: []mcp.ServerConfig{
			{
				Name:        "zeta_stdio",
				Transport:   mcp.TransportStdio,
				Command:     "/canary/bin/mcp-server",
				Args:        []string{"--token", "canary_mcp_secret_arg"},
				Environment: map[string]string{"SECRET_KEY": "CANARY_MCP_ENV_VAL"},
			},
			{
				Name:      "alpha_http",
				Transport: mcp.TransportStreamableHTTP,
				URL:       "https://canary-mcp-remote.internal/mcp",
				Auth: &mcp.AuthConfig{
					Static: &mcp.StaticAuthConfig{
						CredentialRef: mustSecretRef(t, "env://CANARY_MCP_STATIC_CRED"),
					},
				},
			},
			{
				Name:      "beta_oauth",
				Transport: mcp.TransportStreamableHTTP,
				URL:       "https://canary-mcp-remote.internal/oauth",
				Auth: &mcp.AuthConfig{
					OAuth: &mcp.OAuthConfig{
						ClientIDRef:     mustSecretRef(t, "env://CANARY_MCP_OAUTH_ID"),
						ClientSecretRef: mustSecretRef(t, "env://CANARY_MCP_OAUTH_SECRET"),
					},
				},
			},
		},
	}

	cfg.Knowledge = &knowledge.Config{
		ContextMode: knowledge.ContextModeOnDemand,
		Embedding: &knowledge.EmbeddingConfig{
			BaseURL:       "https://canary-embed.internal/v1",
			Model:         "text-embedding-3-small",
			CredentialRef: mustSecretRef(t, "env://CANARY_EMBED_KEY_REF"),
		},
		Rerank: &knowledge.RerankConfig{
			BaseURL:       "https://canary-rerank.internal/v1",
			Model:         "rerank-v3",
			CredentialRef: mustSecretRef(t, "env://CANARY_RERANK_KEY_REF"),
			Collections:   []string{"docs", "faq"},
		},
	}

	cfg.Sync = &gitsync.Config{
		Enabled:            true,
		Remote:             "ssh://git@canary-sync-remote.internal/aura.git",
		TransportSecretRef: mustSecretRef(t, "env://CANARY_SYNC_SSH_REF"),
		KnownHostsRef:      mustSecretRef(t, "env://CANARY_SYNC_HOSTS_REF"),
	}

	cfg.Capabilities.Enabled = []string{"public-web", "code-interpreter"}
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	build, err := capability.NewBuild(string(capability.ProfileExecLinux), []string{"public-web", "code-interpreter", "workspace-read"}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	report, err := reg.Resolve(build, cfg.Capabilities.Enabled, capability.Dependencies{
		capability.DependencyInterpreterRuntime: true,
		capability.DependencyProcessContainment: true,
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	return &cfg, report, canaries
}

func TestInspectFullConfigAllSections(t *testing.T) {
	cfg, report, _ := buildCanaryFullConfig(t)
	snap, err := Inspect(cfg, report, InspectSectionAll)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}

	if snap.Memory == nil || !snap.Memory.Enabled || !snap.Memory.EmbeddingEnabled || snap.Memory.MaxDocuments != 15 {
		t.Fatalf("unexpected memory snapshot: %+v", snap.Memory)
	}
	if snap.Profile == nil || !snap.Profile.Enabled || !snap.Profile.EmbeddingEnabled || snap.Profile.MaxContextFacts != 25 {
		t.Fatalf("unexpected profile snapshot: %+v", snap.Profile)
	}
	if snap.Compaction == nil || !snap.Compaction.Enabled || snap.Compaction.RecentCompleteTurns != 8 || snap.Compaction.SummaryTask != "compression" {
		t.Fatalf("unexpected compaction snapshot: %+v", snap.Compaction)
	}
	if snap.Models == nil {
		t.Fatal("models snapshot is nil")
	}
	if len(snap.Models.Definitions) != 4 {
		t.Fatalf("definitions len = %d, want 4", len(snap.Models.Definitions))
	}
	wantDefs := []struct {
		id           string
		endpointKind string
		hasAPIKey    bool
	}{
		{"corp_model", endpointKindCustomHTTPS, false},
		{"custom_ep", endpointKindCustomHTTPS, true},
		{"local", endpointKindLoopback, true},
		{"primary", endpointKindDefault, true},
	}
	for i, want := range wantDefs {
		got := snap.Models.Definitions[i]
		if got.ID != want.id || got.EndpointKind != want.endpointKind || got.HasAPIKey != want.hasAPIKey {
			t.Errorf("definition[%d] = %+v, want id=%s endpoint_kind=%s has_api_key=%v", i, got, want.id, want.endpointKind, want.hasAPIKey)
		}
	}
	if !snap.Models.PromptCaching.EphemeralLayersEnabled || !snap.Models.PromptCaching.CachedPrefixPreserved {
		t.Errorf("prompt_caching = %+v, want both true", snap.Models.PromptCaching)
	}
	if !snap.Models.Adaptive.Enabled || snap.Models.Adaptive.FastRoute != "fast" || snap.Models.Adaptive.DeepRoute != "deep" {
		t.Errorf("adaptive = %+v, want enabled fast/deep", snap.Models.Adaptive)
	}

	if snap.Modules == nil || !snap.Modules.BroadcastEnabled || !snap.Modules.InterpreterEnabled || !snap.Modules.ToolsReadCacheEnabled || !snap.Modules.WorkspaceConfigured {
		t.Fatalf("unexpected modules snapshot: %+v", snap.Modules)
	}
	if snap.Modules.KnowledgeContextMode != knowledge.ContextModeOnDemand || snap.Modules.KnowledgeCollectionsCount != 2 {
		t.Errorf("modules knowledge = mode:%q count:%d, want on_demand / 2", snap.Modules.KnowledgeContextMode, snap.Modules.KnowledgeCollectionsCount)
	}

	if snap.Channels == nil || !snap.Channels.Discord.Enabled || snap.Channels.Discord.AccountsCount != 1 || !snap.Channels.Telegram.Enabled || snap.Channels.Telegram.AccountsCount != 1 || !snap.Channels.Email.Enabled || snap.Channels.Email.AccountsCount != 1 || !snap.Channels.HTTP.Enabled || !snap.Channels.App.Enabled {
		t.Fatalf("unexpected channels snapshot: %+v", snap.Channels)
	}

	if snap.Plugins == nil || !snap.Plugins.HotReloadEnabled {
		t.Fatalf("unexpected plugins snapshot: %+v", snap.Plugins)
	}
	if !slices.Equal(snap.Plugins.DesiredPluginIDs, []string{"alpha-plugin", "zeta-plugin"}) {
		t.Errorf("desired_plugin_ids = %v, want sorted", snap.Plugins.DesiredPluginIDs)
	}
	if len(snap.Plugins.MCPServers) != 3 || snap.Plugins.MCPServers[0].Name != "alpha_http" || snap.Plugins.MCPServers[2].Name != "zeta_stdio" {
		t.Errorf("mcp_servers = %+v, want sorted", snap.Plugins.MCPServers)
	}

	if snap.Sandbox == nil || snap.Sandbox.BuildProfile != string(capability.ProfileExecLinux) {
		t.Fatalf("unexpected sandbox snapshot: %+v", snap.Sandbox)
	}
	if !slices.Equal(snap.Sandbox.ActiveCapabilities, []string{"code-interpreter", "public-web"}) {
		t.Errorf("active_capabilities = %v, want [code-interpreter public-web]", snap.Sandbox.ActiveCapabilities)
	}

	if snap.Embeddings == nil || !snap.Embeddings.MemoryEmbeddingEnabled || !snap.Embeddings.ProfileEmbeddingEnabled || !snap.Embeddings.KnowledgeEmbeddingConfigured || snap.Embeddings.KnowledgeEmbeddingModel != "text-embedding-3-small" || !snap.Embeddings.KnowledgeRerankConfigured {
		t.Fatalf("unexpected embeddings snapshot: %+v", snap.Embeddings)
	}

	if snap.Usage == nil || snap.Usage.Currency != "USD" || snap.Usage.DailyBudgetMicros != 10000000 {
		t.Fatalf("unexpected usage snapshot: %+v", snap.Usage)
	}
}

func TestInspectMinimalAndNilOptionalSections(t *testing.T) {
	cfg := &Config{
		Version: 1,
		Usage:   Default().Usage,
	}
	snap, err := Inspect(cfg, capability.Report{}, "")
	if err != nil {
		t.Fatalf("Inspect minimal: %v", err)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if bytes.Contains(raw, []byte("null")) {
		t.Fatalf("minimal snapshot JSON contains null: %s", raw)
	}
	if snap.Modules.WorkspaceConfigured {
		t.Errorf("workspace_configured = true on nil tools")
	}
	if snap.Modules.KnowledgeContextMode != knowledge.ContextModeAuto {
		t.Errorf("knowledge_context_mode = %q, want auto", snap.Modules.KnowledgeContextMode)
	}
	if snap.Embeddings.KnowledgeEmbeddingConfigured || snap.Embeddings.KnowledgeEmbeddingModel != "" {
		t.Errorf("unexpected embeddings on nil knowledge: %+v", snap.Embeddings)
	}
}

func TestInspectSectionFilteringAndValidation(t *testing.T) {
	cfg, report, _ := buildCanaryFullConfig(t)

	if _, err := Inspect(nil, report, InspectSectionAll); !fault.HasCode(err, ErrorCodeInvalidInspectInput) {
		t.Fatalf("Inspect(nil) err = %v, want %s", err, ErrorCodeInvalidInspectInput)
	}
	for _, bad := range []string{"secrets", "storage", "owner", "unknown"} {
		if _, err := Inspect(cfg, report, bad); !fault.HasCode(err, ErrorCodeInvalidInspectInput) {
			t.Fatalf("Inspect(%q) err = %v, want %s", bad, err, ErrorCodeInvalidInspectInput)
		}
	}

	for _, section := range InspectSections() {
		if section == InspectSectionAll {
			continue
		}
		snap, err := Inspect(cfg, report, section)
		if err != nil {
			t.Fatalf("Inspect(%q): %v", section, err)
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", section, err)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("Unmarshal(%q): %v", section, err)
		}
		if len(obj) != 1 {
			t.Errorf("section %q produced %d keys (%v), want 1", section, len(obj), obj)
		}
		if _, ok := obj[section]; !ok {
			t.Errorf("section %q missing expected key in %s", section, raw)
		}
	}
}

func TestInspectEndpointKindClassification(t *testing.T) {
	builtins := model.BuiltinProviders()
	cases := []struct {
		name string
		def  model.Definition
		url  string
		want string
	}{
		{
			name: "empty url",
			def:  model.Definition{},
			url:  "",
			want: endpointKindDefault,
		},
		{
			name: "builtin preset default",
			def:  model.Definition{Provider: "openai"},
			url:  "https://api.openai.com/v1",
			want: endpointKindDefault,
		},
		{
			name: "loopback ipv4",
			def:  model.Definition{Provider: "openai", BaseURL: "http://127.0.0.1:8080/v1"},
			url:  "http://127.0.0.1:8080/v1",
			want: endpointKindLoopback,
		},
		{
			name: "loopback subnet",
			def:  model.Definition{BaseURL: "http://127.42.0.1:9000/v1"},
			url:  "http://127.42.0.1:9000/v1",
			want: endpointKindLoopback,
		},
		{
			name: "loopback ipv6",
			def:  model.Definition{BaseURL: "http://[::1]:11434/v1"},
			url:  "http://[::1]:11434/v1",
			want: endpointKindLoopback,
		},
		{
			name: "loopback localhost",
			def:  model.Definition{BaseURL: "http://LOCALHOST:8000/v1"},
			url:  "http://LOCALHOST:8000/v1",
			want: endpointKindLoopback,
		},
		{
			name: "custom https",
			def:  model.Definition{Provider: "openai", BaseURL: "https://proxy.example.com/v1"},
			url:  "https://proxy.example.com/v1",
			want: endpointKindCustomHTTPS,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyEndpointKind(&tc.def, tc.url, builtins)
			if got != tc.want {
				t.Errorf("classifyEndpointKind(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestInspectDeterministicJSON(t *testing.T) {
	cfg, report, _ := buildCanaryFullConfig(t)
	firstSnap, err := Inspect(cfg, report, InspectSectionAll)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	firstJSON, err := json.Marshal(firstSnap)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for range 50 {
		snap, err := Inspect(cfg, report, InspectSectionAll)
		if err != nil {
			t.Fatalf("Inspect repeat: %v", err)
		}
		got, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("Marshal repeat: %v", err)
		}
		if !bytes.Equal(got, firstJSON) {
			t.Fatalf("non-deterministic JSON:\ngot:  %s\nwant: %s", got, firstJSON)
		}
	}
}

func TestInspectCanaryZeroLeak(t *testing.T) {
	cfg, report, canaries := buildCanaryFullConfig(t)
	for _, section := range InspectSections() {
		snap, err := Inspect(cfg, report, section)
		if err != nil {
			t.Fatalf("Inspect(%q): %v", section, err)
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", section, err)
		}
		lower := strings.ToLower(string(raw))
		for _, canary := range canaries {
			if strings.Contains(string(raw), canary) || strings.Contains(lower, strings.ToLower(canary)) {
				t.Fatalf("section %q leaked canary %q in output:\n%s", section, canary, raw)
			}
		}
	}
}

func TestInspectPromptCachingReflectsConfiguredCapabilities(t *testing.T) {
	cfg, report, _ := buildCanaryFullConfig(t)
	snap, err := Inspect(cfg, report, InspectSectionModels)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !snap.Models.PromptCaching.ProviderCachingEnabled {
		t.Error("ProviderCachingEnabled = false, want true when openai definition is configured")
	}
	if !snap.Models.PromptCaching.ThinkingRoundTripEnabled {
		t.Error("ThinkingRoundTripEnabled = false, want true when reasoning capability is enabled")
	}

	disabled := false
	minimal := Default()
	minimal.Models.Definitions = map[string]model.Definition{
		"plain": {
			Protocol: model.ProtocolOpenAIChatCompat,
			Model:    "local-llm",
			BaseURL:  "http://127.0.0.1:11434/v1",
			Capabilities: model.Capabilities{
				PromptCaching: &disabled,
				ContextTokens: 8192,
				Tokenizer:     "cl100k_base",
			},
		},
	}
	snapMin, err := Inspect(&minimal, report, InspectSectionModels)
	if err != nil {
		t.Fatalf("Inspect minimal: %v", err)
	}
	if snapMin.Models.PromptCaching.ProviderCachingEnabled {
		t.Error("minimal ProviderCachingEnabled = true, want false")
	}
	if snapMin.Models.PromptCaching.CacheAccountingEnabled {
		t.Error("minimal CacheAccountingEnabled = true, want false")
	}
	if snapMin.Models.PromptCaching.ThinkingRoundTripEnabled {
		t.Error("minimal ThinkingRoundTripEnabled = true, want false")
	}
}
