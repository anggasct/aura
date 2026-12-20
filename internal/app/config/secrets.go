package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/platform/secret"
)

type ConfiguredSecret struct {
	Name     string
	Optional bool
	Resolve  func() (string, error)
}

func referenceSecret(name string, ref secret.Reference) ConfiguredSecret {
	return ConfiguredSecret{Name: name, Resolve: ref.Resolve}
}

func environmentSecret(name, variable string) ConfiguredSecret {
	return ConfiguredSecret{Name: name, Resolve: func() (string, error) {
		value, ok := os.LookupEnv(variable)
		if !ok {
			return "", errors.New("environment variable is not set")
		}
		return value, nil
	}}
}

func fileSecret(name, path string) ConfiguredSecret {
	ref := secret.Reference{File: path}
	return ConfiguredSecret{Name: name, Resolve: func() (string, error) {
		value, err := ref.Resolve()
		return strings.TrimSpace(value), err
	}}
}

func literalSecret(name, value string) ConfiguredSecret {
	return ConfiguredSecret{Name: name, Resolve: func() (string, error) { return value, nil }}
}

func ConfiguredSecrets(cfg *Config) []ConfiguredSecret {
	if cfg == nil {
		return nil
	}
	var secrets []ConfiguredSecret
	for i := range cfg.Channels.Discord.Accounts {
		account := &cfg.Channels.Discord.Accounts[i]
		if ref := account.BotTokenRef.Reference(); ref.IsSet() {
			secrets = append(secrets, referenceSecret("discord_bot_token_"+account.Name, ref))
		}
	}
	for i := range cfg.Channels.Email.Accounts {
		account := &cfg.Channels.Email.Accounts[i]
		if ref := account.IMAP.PasswordRef.Reference(); ref.IsSet() {
			secrets = append(secrets, referenceSecret("email_imap_password_"+account.Name, ref))
		}
		if ref := account.SMTP.PasswordRef.Reference(); ref.IsSet() {
			secrets = append(secrets, referenceSecret("email_smtp_password_"+account.Name, ref))
		}
	}
	for i := range cfg.Channels.Telegram.Accounts {
		account := &cfg.Channels.Telegram.Accounts[i]
		if ref := account.BotTokenRef.Reference(); ref.IsSet() {
			secrets = append(secrets, referenceSecret("telegram_bot_token_"+account.Name, ref))
		}
		if ref := account.WebhookSecretRef.Reference(); ref.IsSet() {
			secrets = append(secrets, referenceSecret("telegram_webhook_secret_"+account.Name, ref))
		}
	}
	if ref := cfg.Channels.Slack.BotTokenRef.Reference(); ref.IsSet() {
		entry := referenceSecret("slack_bot_token_"+cfg.Channels.Slack.Instance, ref)
		entry.Optional = !cfg.Channels.Slack.Enabled
		secrets = append(secrets, entry)
	}
	if ref := cfg.Channels.Slack.AppTokenRef.Reference(); ref.IsSet() {
		entry := referenceSecret("slack_app_token_"+cfg.Channels.Slack.Instance, ref)
		entry.Optional = !cfg.Channels.Slack.Enabled || !cfg.Channels.Slack.SocketMode()
		secrets = append(secrets, entry)
	}
	if ref := cfg.Channels.Slack.SigningSecretRef.Reference(); ref.IsSet() {
		entry := referenceSecret("slack_signing_secret_"+cfg.Channels.Slack.Instance, ref)
		entry.Optional = !cfg.Channels.Slack.Enabled || !cfg.Channels.Slack.HTTPMode()
		secrets = append(secrets, entry)
	}
	if ref := cfg.Channels.App.Push.APNs.PrivateKeyRef.Reference(); ref.IsSet() {
		entry := referenceSecret("app_push_apns_private_key", ref)
		entry.Optional = !cfg.Channels.App.Enabled || !cfg.Channels.App.Push.APNs.Enabled
		secrets = append(secrets, entry)
	}
	if ref := cfg.Channels.App.Push.FCM.ServiceAccountRef.Reference(); ref.IsSet() {
		entry := referenceSecret("app_push_fcm_service_account", ref)
		entry.Optional = !cfg.Channels.App.Enabled || !cfg.Channels.App.Push.FCM.Enabled
		secrets = append(secrets, entry)
	}
	if ref := cfg.Channels.Matrix.AccessTokenRef.Reference(); ref.IsSet() {
		entry := referenceSecret("matrix_access_token", ref)
		entry.Optional = !cfg.Channels.Matrix.Enabled
		secrets = append(secrets, entry)
	}
	if ref := cfg.Channels.Matrix.RefreshTokenRef.Reference(); ref.IsSet() {
		entry := referenceSecret("matrix_refresh_token", ref)
		entry.Optional = !cfg.Channels.Matrix.Enabled
		secrets = append(secrets, entry)
	}
	if ref := cfg.Channels.Matrix.RecoveryKeyRef.Reference(); ref.IsSet() {
		entry := referenceSecret("matrix_recovery_key", ref)
		entry.Optional = !cfg.Channels.Matrix.Enabled
		secrets = append(secrets, entry)
	}
	if cfg.Sync != nil {
		if ref := cfg.Sync.TransportSecretRef.Reference(); ref.IsSet() {
			entry := referenceSecret("sync_transport_secret", ref)
			entry.Optional = !cfg.Sync.Enabled || cfg.Sync.TransportSecretRef == Default().Sync.TransportSecretRef
			secrets = append(secrets, entry)
		}
	}
	for _, key := range cfg.Webhook.Keys {
		if key.SecretEnv != "" {
			secrets = append(secrets, environmentSecret("webhook_"+key.ID, key.SecretEnv))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Models.Definitions)) {
		def := cfg.Models.Definitions[name]
		apiKeyRef := def.APIKeyRef
		if apiKeyRef.IsZero() {
			if resolved, err := cfg.Models.ResolveDefinition(&def); err == nil {
				apiKeyRef = resolved.APIKeyRef
			}
		}
		source := apiKeyRef.Reference()
		if source.Env != "" {
			secrets = append(secrets, environmentSecret("model_"+def.Provider, source.Env))
		}
		if source.File != "" {
			secrets = append(secrets, fileSecret("model_"+def.Provider, source.File))
		}
		if source.Vault != "" {
			secrets = append(secrets, referenceSecret("model_"+def.Provider+"_"+name, source))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Models.Providers)) {
		preset := cfg.Models.Providers[name]
		if ref := preset.APIKeyRef.Reference(); ref.IsSet() {
			entry := referenceSecret("provider_"+name+"_api_key", ref)
			entry.Optional = !providerUsedByDefinition(cfg, name)
			secrets = append(secrets, entry)
		}
		for _, hname := range slices.Sorted(maps.Keys(preset.Headers)) {
			hval := preset.Headers[hname]
			if strings.TrimSpace(hval) == "" {
				continue
			}
			lowered := strings.ToLower(hname)
			if strings.Contains(lowered, "authorization") || strings.Contains(lowered, "api") ||
				strings.Contains(lowered, "token") || strings.Contains(lowered, "secret") {
				secrets = append(secrets, literalSecret("provider_header_"+name+"_"+hname, hval))
			}
		}
	}
	if ref := cfg.Talk.Realtime.OmniWS.APIKeyRef.Reference(); ref.IsSet() {
		entry := referenceSecret("talk_realtime_omni_ws_api_key", ref)
		entry.Optional = cfg.Talk.Realtime.Adapter == "" || cfg.Talk.Realtime.Adapter == "cascade"
		secrets = append(secrets, entry)
	}
	if ref := cfg.SmartHome.TokenRef.Reference(); ref.IsSet() {
		entry := referenceSecret("smarthome_token", ref)
		entry.Optional = !cfg.SmartHome.Enabled
		secrets = append(secrets, entry)
	}
	if ref := cfg.Purchases.Issuer.APIKeyRef.Reference(); ref.IsSet() {
		entry := referenceSecret("purchases_issuer_api_key", ref)
		entry.Optional = !cfg.Purchases.Enabled
		secrets = append(secrets, entry)
	}
	if len(cfg.Speech.Providers) > 0 {
		ids := make([]string, 0, len(cfg.Speech.Providers))
		for id := range cfg.Speech.Providers {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			provider := cfg.Speech.Providers[id]
			if ref := provider.CredentialRef.Reference(); ref.IsSet() {
				entry := referenceSecret("speech_provider_"+id, ref)
				activeSTT := cfg.Speech.VoiceNotes.Enabled && (id == cfg.Speech.STTProvider || slices.Contains(cfg.Speech.STTFallback, id))
				activeTTS := cfg.Speech.TTS.Enabled && (id == cfg.Speech.TTSProvider || slices.Contains(cfg.Speech.TTSFallback, id))
				entry.Optional = !activeSTT && !activeTTS
				secrets = append(secrets, entry)
			}
		}
	}
	return secrets
}

func AdditionalConfiguredSecrets(cfg *Config) []ConfiguredSecret {
	if cfg == nil {
		return nil
	}
	var secrets []ConfiguredSecret
	if cfg.Tools != nil {
		if len(cfg.Tools.WebSearch.Providers) == 0 {
			if ref := cfg.Tools.WebSearch.CredentialRef.Reference(); ref.IsSet() {
				entry := referenceSecret("web_search_credential", ref)
				entry.Optional = cfg.Tools.WebSearch.CredentialRef == search.DefaultCredentialRef(cfg.Tools.WebSearch.Provider)
				secrets = append(secrets, entry)
			}
		} else {
			for i := range cfg.Tools.WebSearch.Providers {
				p := &cfg.Tools.WebSearch.Providers[i]
				if ref := p.CredentialRef.Reference(); ref.IsSet() {
					entry := referenceSecret("web_search_credential_"+strconv.Itoa(i)+"_"+p.Provider, ref)
					entry.Optional = p.CredentialRef == search.DefaultCredentialRef(p.Provider)
					secrets = append(secrets, entry)
				}
			}
		}
	}
	if ref := cfg.Telemetry.CredentialRef.Reference(); ref.IsSet() {
		secrets = append(secrets, referenceSecret("telemetry_credential", ref))
	}
	if ref := cfg.Diagnostics.SentryDSNRef.Reference(); ref.IsSet() {
		entry := referenceSecret("diagnostics_sentry_dsn", ref)
		entry.Optional = true
		secrets = append(secrets, entry)
	}
	if cfg.Knowledge != nil && cfg.Knowledge.Embedding != nil {
		embeddingConfig := cfg.Knowledge.Embedding
		if ref := embeddingConfig.CredentialRef.Reference(); ref.IsSet() {
			entry := referenceSecret("knowledge_embedding_credential", ref)
			entry.Optional = true
			secrets = append(secrets, entry)
		}
	}
	if cfg.Knowledge != nil && cfg.Knowledge.Rerank != nil {
		rerankConfig := cfg.Knowledge.Rerank
		if ref := rerankConfig.CredentialRef.Reference(); ref.IsSet() {
			entry := referenceSecret("knowledge_rerank_credential", ref)
			entry.Optional = true
			secrets = append(secrets, entry)
		}
	}
	if cfg.MCP != nil {
		for i := range cfg.MCP.Servers {
			server := &cfg.MCP.Servers[i]
			if server.Auth == nil {
				continue
			}
			if static := server.Auth.Static; static != nil {
				if ref := static.CredentialRef.Reference(); ref.IsSet() {
					secrets = append(secrets, referenceSecret("mcp_credential_"+server.Name, ref))
				}
			}
			if oauth := server.Auth.OAuth; oauth != nil {
				if ref := oauth.ClientSecretRef.Reference(); ref.IsSet() {
					secrets = append(secrets, referenceSecret("mcp_client_secret_"+server.Name, ref))
				}
			}
		}
	}
	return secrets
}

func BuildStrictSecretVault(cfg *Config) (*secret.Vault, error) {
	vault := secret.New()
	var unresolved []string
	for _, entry := range append(ConfiguredSecrets(cfg), AdditionalConfiguredSecrets(cfg)...) {
		value, err := entry.Resolve()
		if err != nil || strings.TrimSpace(value) == "" {
			if !entry.Optional {
				unresolved = append(unresolved, entry.Name)
			}
			continue
		}
		vault.Set(entry.Name, value)
	}
	if len(unresolved) > 0 {
		slices.Sort(unresolved)
		return nil, fmt.Errorf("unresolved secret references: %s", strings.Join(slices.Compact(unresolved), ", "))
	}
	return vault, nil
}

func BuildSecretVault(cfg *Config) *secret.Vault {
	vault := secret.New()
	for _, entry := range ConfiguredSecrets(cfg) {
		if value, err := entry.Resolve(); err == nil && strings.TrimSpace(value) != "" {
			vault.Set(entry.Name, value)
		}
	}
	return vault
}

func providerUsedByDefinition(cfg *Config, providerName string) bool {
	if cfg == nil {
		return false
	}
	for name := range cfg.Models.Definitions {
		if strings.EqualFold(cfg.Models.Definitions[name].Provider, providerName) {
			return true
		}
	}
	return false
}
