package config

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/secret"
)

func CollectConfigVaultUsages(cfg *Config) map[string][]configcontrol.SecretUsage {
	out := map[string][]configcontrol.SecretUsage{}
	if cfg == nil {
		return out
	}
	seen := map[string]map[string]bool{}
	coveredPaths := map[string]bool{}
	add := func(dotPath, refStr, kind, id, label string) {
		parsed, err := secret.ParseRef(strings.TrimSpace(refStr))
		if err != nil {
			return
		}
		name, isVault := parsed.VaultName()
		if !isVault || name == "" {
			return
		}
		if dotPath != "" {
			coveredPaths[dotPath] = true
		}
		dedupKey := kind + ":" + id
		if seen[name] == nil {
			seen[name] = map[string]bool{}
		}
		if seen[name][dedupKey] {
			return
		}
		seen[name][dedupKey] = true
		out[name] = append(out[name], configcontrol.SecretUsage{
			Kind:  kind,
			ID:    id,
			Label: label,
		})
	}
	addRef := func(dotPath string, ref secret.Ref, kind, id, label string) {
		if ref.IsZero() {
			return
		}
		add(dotPath, ref.String(), kind, id, label)
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.Models.Providers)) {
		p := cfg.Models.Providers[name]
		addRef("models.providers."+name+".api_key_ref", p.APIKeyRef, "model_provider", name, "AI provider: "+name)
		for _, hk := range slices.Sorted(maps.Keys(p.Headers)) {
			add("models.providers."+name+".headers."+hk, p.Headers[hk], "model_provider", name, "AI provider: "+name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Models.Definitions)) {
		d := cfg.Models.Definitions[name]
		addRef("models.definitions."+name+".api_key_ref", d.APIKeyRef, "model", name, "AI model: "+name)
		if d.Custom != nil {
			addRef("models.definitions."+name+".custom.api_key_ref", d.Custom.APIKeyRef, "model", name, "AI model: "+name)
			for _, hk := range slices.Sorted(maps.Keys(d.Custom.Headers)) {
				add("models.definitions."+name+".custom.headers."+hk, d.Custom.Headers[hk], "model", name, "AI model: "+name)
			}
		}
	}

	for i := range cfg.Channels.Telegram.Accounts {
		acc := &cfg.Channels.Telegram.Accounts[i]
		label := "Telegram (" + acc.Name + ")"
		addRef("channels.telegram.accounts.bot_token_ref", acc.BotTokenRef, "channel", "telegram:"+acc.Name, label)
		addRef("channels.telegram.accounts.webhook_secret_ref", acc.WebhookSecretRef, "channel", "telegram:"+acc.Name, label)
	}
	for i := range cfg.Channels.Discord.Accounts {
		acc := &cfg.Channels.Discord.Accounts[i]
		addRef("channels.discord.accounts.bot_token_ref", acc.BotTokenRef, "channel", "discord:"+acc.Name, "Discord ("+acc.Name+")")
	}
	for i := range cfg.Channels.Email.Accounts {
		acc := &cfg.Channels.Email.Accounts[i]
		label := "Email (" + acc.Name + ")"
		addRef("channels.email.accounts.imap.password_ref", acc.IMAP.PasswordRef, "channel", "email:"+acc.Name, label)
		addRef("channels.email.accounts.smtp.password_ref", acc.SMTP.PasswordRef, "channel", "email:"+acc.Name, label)
	}
	addRef("channels.slack.bot_token_ref", cfg.Channels.Slack.BotTokenRef, "channel", "slack", "Slack")
	addRef("channels.slack.app_token_ref", cfg.Channels.Slack.AppTokenRef, "channel", "slack", "Slack")
	addRef("channels.slack.signing_secret_ref", cfg.Channels.Slack.SigningSecretRef, "channel", "slack", "Slack")
	addRef("channels.matrix.access_token_ref", cfg.Channels.Matrix.AccessTokenRef, "channel", "matrix", "Matrix")
	addRef("channels.matrix.refresh_token_ref", cfg.Channels.Matrix.RefreshTokenRef, "channel", "matrix", "Matrix")
	addRef("channels.matrix.recovery_key_ref", cfg.Channels.Matrix.RecoveryKeyRef, "channel", "matrix", "Matrix")
	addRef("channels.app.push.apns.private_key_ref", cfg.Channels.App.Push.APNs.PrivateKeyRef, "push", "apns", "Apple Push Notifications")
	addRef("channels.app.push.fcm.service_account_ref", cfg.Channels.App.Push.FCM.ServiceAccountRef, "push", "fcm", "Firebase Push Notifications")

	if cfg.MCP != nil {
		for i := range cfg.MCP.Servers {
			srv := &cfg.MCP.Servers[i]
			label := "MCP server: " + srv.Name
			if srv.Auth != nil {
				if srv.Auth.Static != nil {
					addRef("mcp.servers.auth.static.credential_ref", srv.Auth.Static.CredentialRef, "mcp", srv.Name, label)
				}
				if srv.Auth.OAuth != nil {
					addRef("mcp.servers.auth.oauth.client_id_ref", srv.Auth.OAuth.ClientIDRef, "mcp", srv.Name, label)
					addRef("mcp.servers.auth.oauth.client_secret_ref", srv.Auth.OAuth.ClientSecretRef, "mcp", srv.Name, label)
				}
			}
			for _, ek := range slices.Sorted(maps.Keys(srv.Environment)) {
				add("mcp.servers.environment."+ek, srv.Environment[ek], "mcp", srv.Name, label)
			}
		}
	}

	for _, id := range slices.Sorted(maps.Keys(cfg.Speech.Providers)) {
		p := cfg.Speech.Providers[id]
		addRef("speech.providers."+id+".credential_ref", p.CredentialRef, "speech", id, "Voice provider: "+id)
	}
	addRef("talk.realtime.omni_ws.api_key_ref", cfg.Talk.Realtime.OmniWS.APIKeyRef, "talk", "omni_ws", "Live Talk")
	addRef("telephony.provider.account_id_ref", cfg.Telephony.Provider.AccountIDRef, "telephony", "provider", "Phone calls")
	addRef("telephony.provider.auth_token_ref", cfg.Telephony.Provider.AuthTokenRef, "telephony", "provider", "Phone calls")
	addRef("telephony.provider.webhook_signing_secret_ref", cfg.Telephony.Provider.WebhookSigningSecretRef, "telephony", "provider", "Phone calls")
	addRef("smarthome.token_ref", cfg.SmartHome.TokenRef, "smarthome", "home_assistant", "Smart home")
	addRef("purchases.issuer.api_key_ref", cfg.Purchases.Issuer.APIKeyRef, "purchases", "issuer", "Buying things")
	addRef("desktop.grounding.local_api_key_ref", cfg.Desktop.Grounding.LocalAPIKeyRef, "desktop", "grounding", "Control a screen")
	if cfg.Knowledge != nil {
		if cfg.Knowledge.Embedding != nil {
			addRef("knowledge.embedding.credential_ref", cfg.Knowledge.Embedding.CredentialRef, "knowledge", "embedding", "Memory search")
		}
		if cfg.Knowledge.Rerank != nil {
			addRef("knowledge.rerank.credential_ref", cfg.Knowledge.Rerank.CredentialRef, "knowledge", "rerank", "Memory search")
		}
	}
	if cfg.Tools != nil {
		addRef("tools.web_search.credential_ref", cfg.Tools.WebSearch.CredentialRef, "web_search", cfg.Tools.WebSearch.Provider, "Web search")
		for i := range cfg.Tools.WebSearch.Providers {
			p := &cfg.Tools.WebSearch.Providers[i]
			addRef("tools.web_search.providers.credential_ref", p.CredentialRef, "web_search", p.Provider, "Web search ("+p.Provider+")")
		}
	}
	addRef("telemetry.credential_ref", cfg.Telemetry.CredentialRef, "telemetry", "exporter", "Telemetry")
	addRef("diagnostics.sentry_dsn_ref", cfg.Diagnostics.SentryDSNRef, "diagnostics", "sentry", "Diagnostics")
	if cfg.Sync != nil {
		addRef("sync.transport_secret_ref", cfg.Sync.TransportSecretRef, "sync", "git", "Sync with Git")
		addRef("sync.known_hosts_ref", cfg.Sync.KnownHostsRef, "sync", "git", "Sync with Git")
	}

	if raw, err := json.Marshal(cfg); err == nil {
		if cfgMap, decErr := unmarshalJSONMapPreserveInts(raw); decErr == nil {
			walkConfigVaultFallback(cfgMap, "", func(dotPath, vaultName string) {
				if coveredPaths[dotPath] {
					return
				}
				label := RowTitleForPath(dotPath)
				if label == "" {
					label = dotPath
				}
				add(dotPath, "vault://"+vaultName, "config", dotPath, label)
			})
		}
	}

	for name := range out {
		sortSecretUsages(out[name])
	}
	return out
}

func walkConfigVaultFallback(v any, prefix string, visit func(dotPath, vaultName string)) {
	switch node := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(node)) {
			next := k
			if prefix != "" {
				next = prefix + "." + k
			}
			walkConfigVaultFallback(node[k], next, visit)
		}
	case []any:
		for _, item := range node {
			walkConfigVaultFallback(item, prefix, visit)
		}
	case string:
		if parsed, err := secret.ParseRef(strings.TrimSpace(node)); err == nil {
			if name, isVault := parsed.VaultName(); isVault && name != "" {
				visit(prefix, name)
			}
		}
	}
}

func MergeSecretUsages(base, extra map[string][]configcontrol.SecretUsage) map[string][]configcontrol.SecretUsage {
	out := make(map[string][]configcontrol.SecretUsage, len(base)+len(extra))
	seen := map[string]map[string]bool{}
	addList := func(src map[string][]configcontrol.SecretUsage) {
		for name, items := range src {
			if seen[name] == nil {
				seen[name] = map[string]bool{}
			}
			for _, item := range items {
				key := item.Kind + ":" + item.ID
				if seen[name][key] {
					continue
				}
				seen[name][key] = true
				out[name] = append(out[name], item)
			}
		}
	}
	addList(base)
	addList(extra)
	for name := range out {
		sortSecretUsages(out[name])
	}
	return out
}

func sortSecretUsages(items []configcontrol.SecretUsage) {
	slices.SortFunc(items, func(a, b configcontrol.SecretUsage) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return strings.Compare(a.Label, b.Label)
	})
}
