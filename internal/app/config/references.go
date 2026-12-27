package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/telegram"
	broadcastpkg "github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/limitation"
	mcpserver "github.com/anggasct/aura/internal/modules/mcp/server"
	"github.com/anggasct/aura/internal/modules/proactive"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func validateReferences(cfg *Config, doc *document) error {
	return errors.Join(
		modelRouteReferenceProblems(cfg.ModelRoutes, cfg.Models),
		adaptiveRoutingReferenceProblems(&cfg.Models, cfg.ModelRoutes, cfg.Agents),
		privacyReferenceProblems(cfg),
		validateRouting(cfg.Models, cfg.ModelRoutes, doc),
		webhookListenProblem(&cfg.Webhook, cfg.Health.Listen),
		appListenProblem(cfg),
		webhookTriggerProblems(&cfg.Webhook, &cfg.Broadcast),
		errors.Join(telegramDiscordTokenProblems(&cfg.Channels.Telegram, &cfg.Channels.Discord)...),
		telegramOwnerProblem(&cfg.Channels.Telegram, cfg.Owner),
		emailOwnerProblem(&cfg.Channels.Email, cfg.Owner),
		errors.Join(bindingAccountProblems(cfg.Bindings, &cfg.Channels)...),
		broadcastDestinationProblems(&cfg.Broadcast, &cfg.Channels, cfg.Owner),
		schedulerBudgetProblem(cfg),
		proactiveDestinationProblem(&cfg.Proactive, &cfg.Broadcast),
		goalsDestinationProblem(&cfg.Goals, &cfg.Broadcast),
		configkit.Under("agents", auraagent.ValidateKnowledgeTools(cfg.Agents, BuiltinToolDefinitions())),
		embeddingReferenceProblems(cfg),
		limitationEvalRouteProblem(cfg, doc),
		reviewerModelRouteProblem(cfg),
		imageGenerationReferenceProblems(cfg),
		mcpServerReferenceProblems(cfg),
		staffChildrenTimeoutProblem(cfg),
		screenOwnerSecrets(cfg.Owner, cfg),
	)
}

func schedulerBudgetProblem(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	daily := cfg.Usage.DailyBudgetMicros
	if daily > 0 && cfg.Scheduler.MaxCostPerRunMicros > daily {
		return configkit.Invalid("scheduler.max_cost_per_run_micros", "must not exceed usage.daily_budget_micros")
	}
	return nil
}

func staffChildrenTimeoutProblem(cfg *Config) error {
	if cfg == nil || cfg.Staff == nil || !cfg.Staff.Enabled || cfg.Children == nil || !cfg.Children.Enabled {
		return nil
	}
	groupDur := time.Duration(cfg.Staff.GroupMaxDuration)
	maxTimeout := time.Duration(cfg.Children.MaxTimeout)
	if groupDur > 0 && maxTimeout > 0 && groupDur > maxTimeout {
		return configkit.Invalid("staff.group_max_duration", "must be less than or equal to children.max_timeout")
	}
	return nil
}

func reviewerModelRouteProblem(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	route := strings.TrimSpace(cfg.Reviewer.ModelRoute)
	if route == "" {
		return nil
	}
	if _, ok := cfg.ModelRoutes[route]; ok {
		return nil
	}
	if def, ok := cfg.Models.Definitions[route]; ok && def.Model != "" {
		return nil
	}
	return configkit.Invalid("reviewer.model_route", "references unknown model definition or model route")
}

func imageGenerationReferenceProblems(cfg *Config) error {
	if cfg == nil || !cfg.ImageGeneration.Enabled {
		return nil
	}
	var problems []error
	primary := strings.TrimSpace(cfg.ImageGeneration.Route.Primary)
	if primary != "" {
		def, ok := cfg.Models.Definitions[primary]
		if !ok {
			problems = append(problems, configkit.Invalid("image_generation.route.primary", "references unknown model definition"))
		} else if !def.Capabilities.ImageGeneration {
			problems = append(problems, configkit.Invalid("image_generation.route.primary", "references model definition without capabilities.image_generation"))
		}
	}
	for i, fb := range cfg.ImageGeneration.Route.Fallbacks {
		trimmed := strings.TrimSpace(fb)
		if trimmed == "" {
			continue
		}
		path := fmt.Sprintf("image_generation.route.fallbacks[%d]", i)
		def, ok := cfg.Models.Definitions[trimmed]
		if !ok {
			problems = append(problems, configkit.Invalid(path, "references unknown model definition"))
		} else if !def.Capabilities.ImageGeneration {
			problems = append(problems, configkit.Invalid(path, "references model definition without capabilities.image_generation"))
		}
	}
	return errors.Join(problems...)
}

func adaptiveRoutingReferenceProblems(models *model.Config, routes model.Routes, agents *auraagent.Config) error {
	if models == nil {
		return nil
	}
	routeKnown := func(name string) bool {
		if _, ok := routes[name]; ok {
			return true
		}
		if def, ok := models.Definitions[name]; ok && def.Model != "" {
			return true
		}
		return false
	}
	routeIsLocal := func(name string) bool {
		if r, ok := routes[name]; ok && len(r.Candidates) > 0 {
			for _, candidate := range r.Candidates {
				def, exists := models.Definitions[candidate]
				if !exists || def.Capabilities.EffectiveEgressZone() != model.EgressZoneLocal {
					return false
				}
			}
			return true
		}
		if def, ok := models.Definitions[name]; ok && def.Model != "" {
			return def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal
		}
		return false
	}
	var problems []error
	if models.Adaptive != nil {
		if edge := strings.TrimSpace(models.Adaptive.EdgeRoute); edge != "" {
			if !routeKnown(edge) {
				problems = append(problems, configkit.Invalid("models.adaptive.edge_route", "references unknown model route or definition"))
			} else if !routeIsLocal(edge) {
				problems = append(problems, configkit.Invalid("models.adaptive.edge_route", "must reference a model route or definition with egress_zone: local"))
			}
		}
	}
	globalEnabled := models.Adaptive != nil && models.Adaptive.Enabled
	globalFast := ""
	if globalEnabled {
		globalFast = strings.TrimSpace(models.Adaptive.FastRoute)
		if globalFast != "" && !routeKnown(globalFast) {
			problems = append(problems, configkit.Invalid("models.adaptive.fast_route", "references unknown model route or definition"))
		}
		if deep := strings.TrimSpace(models.Adaptive.DeepRoute); deep != "" && !routeKnown(deep) {
			problems = append(problems, configkit.Invalid("models.adaptive.deep_route", "references unknown model route or definition"))
		}
	}
	if agents == nil {
		return errors.Join(problems...)
	}
	for i := range agents.Definitions {
		persona := &agents.Definitions[i]
		ar := persona.AdaptiveRouting
		if ar == nil {
			continue
		}
		effectiveEnabled := globalEnabled
		if ar.Enabled != nil {
			effectiveEnabled = *ar.Enabled
		}
		if !effectiveEnabled {
			continue
		}
		prefix := fmt.Sprintf("agents.definitions[%d].adaptive_routing", i)
		fast := strings.TrimSpace(ar.FastRoute)
		if fast == "" {
			fast = globalFast
		}
		if fast == "" {
			problems = append(problems, configkit.Invalid(prefix+".fast_route", "is required when adaptive routing is enabled"))
		} else if !routeKnown(fast) {
			problems = append(problems, configkit.Invalid(prefix+".fast_route", "references unknown model route or definition"))
		}
		if deep := strings.TrimSpace(ar.DeepRoute); deep != "" && !routeKnown(deep) {
			problems = append(problems, configkit.Invalid(prefix+".deep_route", "references unknown model route or definition"))
		}
	}
	return errors.Join(problems...)
}

func privacyReferenceProblems(cfg *Config) error {
	if cfg == nil || !cfg.Privacy.LocalNEREnabled {
		return nil
	}
	edge := ""
	if cfg.Models.Adaptive != nil {
		edge = strings.TrimSpace(cfg.Models.Adaptive.EdgeRoute)
	}
	if edge == "" {
		return configkit.Invalid("privacy.local_ner_enabled", "requires models.adaptive.edge_route to be configured with egress_zone: local")
	}
	return nil
}

func limitationEvalRouteProblem(cfg *Config, doc *document) error {
	if cfg == nil || cfg.Limitations == nil || !cfg.Limitations.Enabled {
		return nil
	}
	route := strings.TrimSpace(cfg.Limitations.Eval.JudgeRoute)
	if route == "" {
		return nil
	}
	if doc != nil && route == limitation.DefaultEvalJudgeRoute && !doc.setByFileOrEnvironment("limitations.eval.judge_route") {
		return nil
	}
	if len(cfg.Models.Definitions) == 0 && route == limitation.DefaultEvalJudgeRoute {
		return nil
	}
	if _, ok := cfg.Models.Definitions[route]; ok {
		return nil
	}
	if _, ok := cfg.ModelRoutes[route]; ok {
		return nil
	}
	return configkit.Invalid("limitations.eval.judge_route", "references unknown model definition or model route")
}

func webhookTriggerProblems(wh *platformwebhook.Config, bc *broadcastpkg.Config) error {
	if wh == nil || len(wh.Triggers) == 0 {
		return nil
	}
	keys := make(map[string]bool, len(wh.Keys))
	for i := range wh.Keys {
		keys[wh.Keys[i].ID] = true
	}
	var problems []error
	for i := range wh.Triggers {
		r := &wh.Triggers[i]
		field := fmt.Sprintf("webhook.triggers[%d]", i)
		if r.KeyID != "" && !keys[r.KeyID] {
			problems = append(problems, configkit.Invalid(field+".key_id", fmt.Sprintf("references unknown webhook key %q", r.KeyID)))
		}
		if r.Destination != "" {
			if bc == nil || bc.Destinations[r.Destination] == "" {
				problems = append(problems, configkit.Invalid(field+".destination", fmt.Sprintf("references unknown broadcast destination %q", r.Destination)))
			}
		} else if r.AlertOnFailure {
			hasOwner := bc != nil && bc.OwnerDestination != "" && bc.Destinations[bc.OwnerDestination] != ""
			hasDefault := bc != nil && bc.Destinations["default"] != ""
			if !hasOwner && !hasDefault {
				problems = append(problems, configkit.Invalid(field+".alert_on_failure", "requires broadcast.owner_destination or broadcast.destinations.default when destination is empty"))
			}
		}
	}
	return errors.Join(problems...)
}

func broadcastDestinationProblems(bc *broadcastpkg.Config, channels *Channels, owner *principal.Owner) error {
	if bc == nil || channels == nil {
		return nil
	}
	var problems []error
	validateMap := func(prefix string, routes map[string]string, skipEmpty bool) {
		for _, alias := range slices.Sorted(maps.Keys(routes)) {
			route := routes[alias]
			if skipEmpty && route == "" {
				continue
			}
			source, instance, err := broadcastpkg.ParseRoute(route)
			if err != nil {
				continue
			}
			field := fmt.Sprintf("%s[%s]", prefix, alias)
			switch source {
			case "app":
				if !channels.App.Enabled {
					problems = append(problems, configkit.Invalid(field, "requires channels.app.enabled"))
				} else if instance != "" && instance != "owner" {
					problems = append(problems, configkit.Invalid(field, "app broadcast route instance must be empty or \"owner\""))
				}
			case "telegram":
				if _, err := telegram.ResolveBroadcastTarget(&channels.Telegram, owner, instance); err != nil {
					problems = append(problems, configkit.Invalid(field, err.Error()))
				}
			case "discord":
				if !channels.Discord.Enabled || len(channels.Discord.Accounts) == 0 {
					problems = append(problems, configkit.Invalid(field, "requires channels.discord.enabled with at least one account"))
				} else if !isDiscordSnowflakeID(instance) {
					problems = append(problems, configkit.Invalid(field, "discord broadcast route instance must be a numeric channel id"))
				}
			default:
				problems = append(problems, configkit.Invalid(field, "unsupported broadcast channel; supported channels are app, discord, and telegram"))
			}
		}
	}
	validateMap("broadcast.destinations", bc.Destinations, false)
	validateMap("broadcast.fallback", bc.Fallback, true)
	return errors.Join(problems...)
}

func isDiscordSnowflakeID(id string) bool {
	if id == "" || len(id) > 20 {
		return false
	}
	nonZero := false
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
		if id[i] != '0' {
			nonZero = true
		}
	}
	return nonZero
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

func appListenProblem(cfg *Config) error {
	if cfg == nil || !cfg.Channels.App.Enabled {
		return nil
	}
	addr := strings.TrimSpace(cfg.Channels.App.ListenAddress)
	var problems []error
	if addr == strings.TrimSpace(cfg.Health.Listen) {
		problems = append(problems, configkit.Invalid("channels.app.listen_address", "must differ from health.listen"))
	}
	if cfg.Webhook.Enabled && addr == strings.TrimSpace(cfg.Webhook.Listen) {
		problems = append(problems, configkit.Invalid("channels.app.listen_address", "must differ from webhook.listen_address"))
	}
	if cfg.Channels.HTTP.Enabled && addr == strings.TrimSpace(cfg.Channels.HTTP.ListenAddress) {
		problems = append(problems, configkit.Invalid("channels.app.listen_address", "must differ from channels.http.listen_address"))
	}
	return errors.Join(problems...)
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

func proactiveDestinationProblem(cfg *proactive.Config, bc *broadcastpkg.Config) error {
	if cfg == nil {
		return nil
	}
	alias := strings.TrimSpace(cfg.DestinationAlias)
	if alias == "" {
		return nil
	}
	if bc == nil {
		return configkit.Invalid("proactive.destination_alias", "references unknown broadcast destination")
	}
	if _, ok := bc.Destinations[alias]; !ok {
		return configkit.Invalid("proactive.destination_alias", "references unknown broadcast destination")
	}
	return nil
}

func goalsDestinationProblem(cfg *goals.Config, bc *broadcastpkg.Config) error {
	if cfg == nil {
		return nil
	}
	alias := strings.TrimSpace(cfg.DestinationAlias)
	if alias == "" {
		return nil
	}
	if bc == nil {
		return configkit.Invalid("goals.destination_alias", "references unknown broadcast destination")
	}
	if _, ok := bc.Destinations[alias]; !ok {
		return configkit.Invalid("goals.destination_alias", "references unknown broadcast destination")
	}
	return nil
}

func mcpServerReferenceProblems(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	var problems []error
	if err := mcpserver.ValidateAllowOperations(cfg.MCPServer.AllowOperations, OperationDescriptors()); err != nil {
		problems = append(problems, configkit.Under("mcp_server", err))
	}
	if cfg.MCPServer.Enabled && cfg.MCPServer.HTTPEnabled && !cfg.MCPServer.AllowNonLoopback {
		if !mcpserver.IsLoopbackListenAddress(cfg.Channels.HTTP.ListenAddress) {
			problems = append(problems, configkit.Invalid("mcp_server.allow_non_loopback", "must be true when channels.http.listen_address is not loopback"))
		}
	}
	return errors.Join(problems...)
}
