package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/telegram"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/storage"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func validateReferences(cfg *Config, doc *document) error {
	return errors.Join(
		modelRouteReferenceProblems(cfg.ModelRoutes, cfg.Models),
		validateRouting(cfg.Models, doc),
		webhookListenProblem(&cfg.Webhook, cfg.Health.Listen),
		errors.Join(telegramDiscordTokenProblems(&cfg.Channels.Telegram, &cfg.Channels.Discord)...),
		telegramOwnerProblem(&cfg.Channels.Telegram, cfg.Owner),
		emailOwnerProblem(&cfg.Channels.Email, cfg.Owner),
		errors.Join(bindingAccountProblems(cfg.Bindings, &cfg.Channels)...),
		configkit.Under("agents", auraagent.ValidateKnowledgeTools(cfg.Agents, BuiltinToolDefinitions())),
		embeddingReferenceProblems(cfg),
		codingReferenceProblems(cfg),
		screenOwnerSecrets(cfg.Owner, cfg),
	)
}

func codingReferenceProblems(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	var problems []error
	knownRepos := map[string]struct{}{}
	if cfg.Coding != nil {
		knownRepos = make(map[string]struct{}, len(cfg.Coding.Repos))
		_, artifactRoot, backupDir, pathsErr := storage.ResolvePaths(&cfg.Storage)
		vault := configuredSecretVault(cfg)
		for i := range cfg.Coding.Repos {
			repo := &cfg.Coding.Repos[i]
			knownRepos[repo.Alias] = struct{}{}
			if pathsErr == nil && repo.Path != "" {
				if ContainsPath(repo.Path, artifactRoot) || ContainsPath(artifactRoot, repo.Path) {
					problems = append(problems, configkit.Invalid(fmt.Sprintf("coding.repos[%d].path", i), "must not equal, enclose, or lie inside the storage data directory"))
				}
				if ContainsPath(repo.Path, backupDir) || ContainsPath(backupDir, repo.Path) {
					problems = append(problems, configkit.Invalid(fmt.Sprintf("coding.repos[%d].path", i), "must not equal, enclose, or lie inside the storage backup directory"))
				}
			}
			if repo.Description != "" {
				if _, matched := secret.MatchSensitive(repo.Description, vault); matched {
					problems = append(problems, configkit.Invalid(fmt.Sprintf("coding.repos[%d].description", i), "must not contain a secret or credential"))
				}
			}
		}
	}
	if cfg.Agents != nil {
		for i := range cfg.Agents.Definitions {
			def := &cfg.Agents.Definitions[i]
			for j, alias := range def.Repos {
				if _, ok := knownRepos[alias]; !ok {
					problems = append(problems, configkit.Invalid(fmt.Sprintf("agents.definitions[%d].repos[%d]", i, j), "references unknown coding repository alias"))
				}
			}
		}
	}
	return errors.Join(problems...)
}

func embeddingReferenceProblems(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	hasEmbedding := cfg.Knowledge != nil && cfg.Knowledge.Embedding != nil
	var problems []error
	if cfg.Memory.EmbeddingEnabled && !hasEmbedding {
		problems = append(problems, configkit.Invalid("memory.embedding_enabled", "requires knowledge.embedding to be configured"))
	}
	if cfg.Profile != nil && cfg.Profile.EmbeddingEnabled && !hasEmbedding {
		problems = append(problems, configkit.Invalid("profile.embedding_enabled", "requires knowledge.embedding to be configured"))
	}
	return errors.Join(problems...)
}

func modelRouteReferenceProblems(routes model.Routes, models model.Config) error {
	if len(models.Definitions) == 0 {
		return nil
	}
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(routes)) {
		for _, candidate := range routes[name].Candidates {
			if _, ok := models.Definitions[candidate]; !ok {
				problems = append(problems, configkit.Invalid("model_routes."+name, "references unknown model definition"))
			}
		}
	}
	return errors.Join(problems...)
}

func webhookListenProblem(webhook *platformwebhook.Config, healthListen string) error {
	if webhook == nil {
		return configkit.Invalid("webhook", "must not be nil")
	}
	if webhook.Enabled && webhook.Listen == healthListen {
		return configkit.Invalid("webhook.listen_address", "must differ from health.listen")
	}
	return nil
}

func telegramDiscordTokenProblems(tg *telegram.Config, discordCfg *discord.Config) []error {
	if tg == nil {
		return []error{configkit.Invalid("channels.telegram", "must not be nil")}
	}
	if discordCfg == nil {
		return []error{configkit.Invalid("channels.discord", "must not be nil")}
	}
	discordRefs := make(map[secret.Ref]bool, len(discordCfg.Accounts))
	for i := range discordCfg.Accounts {
		discordRefs[discordCfg.Accounts[i].BotTokenRef] = true
	}
	var problems []error
	telegramRefs := make(map[secret.Ref]bool, len(tg.Accounts))
	for i := range tg.Accounts {
		ref := tg.Accounts[i].BotTokenRef
		if ref.IsZero() {
			continue
		}
		if discordRefs[ref] && !telegramRefs[ref] {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("channels.telegram.accounts[%d].bot_token_ref", i), "is shared with another account"))
		}
		telegramRefs[ref] = true
	}
	for i := range tg.Accounts {
		account := &tg.Accounts[i]
		ref := account.WebhookSecretRef
		if account.Mode == telegram.ModeWebhook && !ref.IsZero() && discordRefs[ref] && !telegramRefs[ref] {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("channels.telegram.accounts[%d].webhook_secret_ref", i), "must differ from every bot token reference"))
		}
	}
	return problems
}

func telegramOwnerProblem(tg *telegram.Config, owner *principal.Owner) error {
	if tg == nil {
		return configkit.Invalid("channels.telegram", "must not be nil")
	}
	if !tg.Enabled || hasOwnerChannel(owner, principal.ChannelTelegram) {
		return nil
	}
	for i := range tg.Accounts {
		if len(tg.Accounts[i].AllowedUserIDs) == 0 {
			return configkit.Invalid("channels.telegram.enabled", "requires a telegram:<user_id> entry in owner.identities or an allowed_user_ids entry on every account")
		}
	}
	return nil
}

func emailOwnerProblem(cfg *email.Config, owner *principal.Owner) error {
	if cfg == nil {
		return configkit.Invalid("channels.email", "must not be nil")
	}
	if !cfg.Enabled || hasOwnerChannel(owner, principal.ChannelEmail) {
		return nil
	}
	for i := range cfg.Accounts {
		if len(cfg.Accounts[i].AllowedSenders) == 0 {
			return configkit.Invalid("channels.email.enabled", "requires an email:<address> entry in owner.identities or an allowed_senders entry on every account")
		}
	}
	return nil
}

func hasOwnerChannel(owner *principal.Owner, channel string) bool {
	if owner == nil {
		return false
	}
	for _, identity := range owner.Identities {
		if identityChannel, _, found := strings.Cut(identity, ":"); found && identityChannel == channel {
			return true
		}
	}
	return false
}

func bindingAccountProblems(bindings auraagent.Bindings, channels *Channels) []error {
	if channels == nil {
		return []error{configkit.Invalid("channels", "must not be nil")}
	}
	accounts := map[string]map[string]bool{
		auraagent.BindingChannelDiscord:  make(map[string]bool, len(channels.Discord.Accounts)),
		auraagent.BindingChannelTelegram: make(map[string]bool, len(channels.Telegram.Accounts)),
	}
	for i := range channels.Discord.Accounts {
		accounts[auraagent.BindingChannelDiscord][channels.Discord.Accounts[i].Name] = true
	}
	for i := range channels.Telegram.Accounts {
		accounts[auraagent.BindingChannelTelegram][channels.Telegram.Accounts[i].Name] = true
	}
	var problems []error
	for i := range bindings {
		names, supported := accounts[bindings[i].Channel]
		if supported && !names[bindings[i].Account] {
			problems = append(problems, configkit.Field(fmt.Sprintf("bindings[%d].account", i), fault.New(auraagent.ErrorCodeBindingInvalid, fmt.Sprintf("%q is not a configured channels.%s.accounts name", bindings[i].Account, bindings[i].Channel))))
		}
	}
	return problems
}
