package config

import (
	"cmp"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
)

const (
	InspectSectionAll             = "all"
	InspectSectionModels          = "models"
	InspectSectionMemory          = "memory"
	InspectSectionProfile         = "profile"
	InspectSectionCompaction      = "compaction"
	InspectSectionModules         = "modules"
	InspectSectionChannels        = "channels"
	InspectSectionPlugins         = "plugins"
	InspectSectionSandbox         = "sandbox"
	InspectSectionEmbeddings      = "embeddings"
	InspectSectionUsage           = "usage"
	InspectSectionSelfImprovement = "self_improvement"
)

const (
	endpointKindDefault     = "default"
	endpointKindLoopback    = "loopback"
	endpointKindCustomHTTPS = "custom_https"
)

func InspectSections() []string {
	return []string{
		InspectSectionAll,
		InspectSectionModels,
		InspectSectionMemory,
		InspectSectionProfile,
		InspectSectionCompaction,
		InspectSectionModules,
		InspectSectionChannels,
		InspectSectionPlugins,
		InspectSectionSandbox,
		InspectSectionEmbeddings,
		InspectSectionUsage,
		InspectSectionSelfImprovement,
	}
}

type InspectSnapshot struct {
	Memory          *InspectMemory          `json:"memory,omitempty"`
	Profile         *InspectProfile         `json:"profile,omitempty"`
	Compaction      *InspectCompaction      `json:"compaction,omitempty"`
	Models          *InspectModels          `json:"models,omitempty"`
	Modules         *InspectModules         `json:"modules,omitempty"`
	Channels        *InspectChannels        `json:"channels,omitempty"`
	Plugins         *InspectPlugins         `json:"plugins,omitempty"`
	Sandbox         *InspectSandbox         `json:"sandbox,omitempty"`
	Embeddings      *InspectEmbeddings      `json:"embeddings,omitempty"`
	Usage           *InspectUsage           `json:"usage,omitempty"`
	SelfImprovement *InspectSelfImprovement `json:"self_improvement,omitempty"`
}

type InspectMemory struct {
	Enabled           bool               `json:"enabled"`
	EmbeddingEnabled  bool               `json:"embedding_enabled"`
	MaxDocuments      int                `json:"max_documents"`
	RecallTokenBudget int                `json:"recall_token_budget"`
	RecallWindow      configkit.Duration `json:"recall_window"`
	SummaryTTL        configkit.Duration `json:"summary_ttl"`
	EventTTL          configkit.Duration `json:"event_ttl"`
	RangeThreshold    int                `json:"range_threshold"`
	RangeLiveWindow   int                `json:"range_live_window"`
	PurgeInterval     configkit.Duration `json:"purge_interval"`
	PurgeLimit        int                `json:"purge_limit"`
}

type InspectProfile struct {
	Enabled                 bool    `json:"enabled"`
	EmbeddingEnabled        bool    `json:"embedding_enabled"`
	MaxContextFacts         int     `json:"max_context_facts"`
	MaxContextTokens        int     `json:"max_context_tokens"`
	ExtractionQueueCapacity int     `json:"extraction_queue_capacity"`
	CandidateMinConfidence  float64 `json:"candidate_min_confidence"`
	ConsolidationEnabled    bool    `json:"consolidation_enabled"`
	ConsolidationInterval   string  `json:"consolidation_interval,omitempty"`
	ConsolidationBatchSize  int     `json:"consolidation_batch_size,omitempty"`
	FadeAfter               string  `json:"fade_after,omitempty"`
	FadeMaxConfidence       float64 `json:"fade_max_confidence"`
}

type InspectCompaction struct {
	Enabled                    bool    `json:"enabled"`
	RecentCompleteTurns        int     `json:"recent_complete_turns"`
	SafetyMarginTokens         int     `json:"safety_margin_tokens"`
	ConservativeEstimatorRatio float64 `json:"conservative_estimator_ratio"`
	HighWaterRatio             float64 `json:"high_water_ratio"`
	MaxToolExcerptBytes        int     `json:"max_tool_excerpt_bytes"`
	SummaryTask                string  `json:"summary_task"`
	SummaryMaxSourceTokens     int     `json:"summary_max_source_tokens"`
	SummaryMaxOutputTokens     int     `json:"summary_max_output_tokens"`
}

type InspectModels struct {
	Definitions          []InspectModelDefinition `json:"definitions"`
	Routing              []InspectModelRouting    `json:"routing"`
	Routes               []InspectModelRoute      `json:"routes"`
	Adaptive             InspectModelsAdaptive    `json:"adaptive"`
	PromptCaching        InspectPromptCaching     `json:"prompt_caching"`
	RequestTimeout       configkit.Duration       `json:"request_timeout"`
	StreamingIdleTimeout configkit.Duration       `json:"streaming_idle_timeout"`
}

type InspectModelDefinition struct {
	ID            string `json:"id"`
	Provider      string `json:"provider"`
	Protocol      string `json:"protocol"`
	Model         string `json:"model"`
	HasAPIKey     bool   `json:"has_api_key"`
	EndpointKind  string `json:"endpoint_kind"`
	ContextTokens int    `json:"context_tokens"`
	Tokenizer     string `json:"tokenizer"`
	Streaming     bool   `json:"streaming"`
	Tools         bool   `json:"tools"`
	DeferredTools bool   `json:"deferred_tools"`
	Vision        bool   `json:"vision"`
	Audio         bool   `json:"audio"`
	Reasoning     bool   `json:"reasoning"`
}

type InspectModelRouting struct {
	Task   string `json:"task"`
	Target string `json:"target"`
}

type InspectModelRoute struct {
	Name                string             `json:"name"`
	Candidates          []string           `json:"candidates"`
	MaxProviderAttempts int                `json:"max_provider_attempts"`
	RetryDelayBudget    configkit.Duration `json:"retry_delay_budget"`
	CostBudgetUSD       float64            `json:"cost_budget_usd"`
}

type InspectModelsAdaptive struct {
	Enabled               bool   `json:"enabled"`
	EdgeRoute             string `json:"edge_route,omitempty"`
	FastRoute             string `json:"fast_route"`
	DeepRoute             string `json:"deep_route"`
	OfflineFallbackToEdge bool   `json:"offline_fallback_to_edge,omitempty"`
}

type InspectPromptCaching struct {
	EphemeralLayersEnabled   bool `json:"ephemeral_layers_enabled"`
	CachedPrefixPreserved    bool `json:"cached_prefix_preserved"`
	ProviderCachingEnabled   bool `json:"provider_caching_enabled"`
	CacheAccountingEnabled   bool `json:"cache_accounting_enabled"`
	ThinkingRoundTripEnabled bool `json:"thinking_round_trip_enabled"`
}

type InspectModules struct {
	BroadcastEnabled                  bool   `json:"broadcast_enabled"`
	SchedulerEnabled                  bool   `json:"scheduler_enabled"`
	WorkflowsEnabled                  bool   `json:"workflows_enabled"`
	ChildrenEnabled                   bool   `json:"children_enabled"`
	CommandCenterEnabled              bool   `json:"command_center_enabled"`
	StaffEnabled                      bool   `json:"staff_enabled"`
	CodeModeEnabled                   bool   `json:"code_mode_enabled"`
	InterpreterEnabled                bool   `json:"interpreter_enabled"`
	BrowserEnabled                    bool   `json:"browser_enabled"`
	SkillsEnabled                     bool   `json:"skills_enabled"`
	KnowledgeContextMode              string `json:"knowledge_context_mode"`
	KnowledgeCollectionsCount         int    `json:"knowledge_collections_count"`
	LimitationsEnabled                bool   `json:"limitations_enabled"`
	ResilienceToolRetryEnabled        bool   `json:"resilience_tool_retry_enabled"`
	ResilienceQuarantineAlertsEnabled bool   `json:"resilience_quarantine_alerts_enabled"`
	SyncEnabled                       bool   `json:"sync_enabled"`
	WebhookEnabled                    bool   `json:"webhook_enabled"`
	VisionEnabled                     bool   `json:"vision_enabled"`
	ReplayEnabled                     bool   `json:"replay_enabled"`
	RegistryEnabled                   bool   `json:"registry_enabled"`
	ToolsReadCacheEnabled             bool   `json:"tools_read_cache_enabled"`
}

type InspectChannels struct {
	Discord  InspectChannelAccounts `json:"discord"`
	Telegram InspectChannelAccounts `json:"telegram"`
	Slack    InspectChannelSlack    `json:"slack"`
	Email    InspectChannelAccounts `json:"email"`
	HTTP     InspectChannelHTTP     `json:"http"`
	App      InspectChannelApp      `json:"app"`
	Matrix   InspectChannelMatrix   `json:"matrix"`
	Terminal InspectChannelTerminal `json:"terminal"`
}

type InspectChannelSlack struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
}

type InspectChannelMatrix struct {
	Enabled                bool `json:"enabled"`
	RequireVerifiedDevices bool `json:"require_verified_devices"`
	AllowedUsersCount      int  `json:"allowed_users_count"`
	AllowedRoomsCount      int  `json:"allowed_rooms_count"`
}

type InspectChannelApp struct {
	Enabled            bool `json:"enabled"`
	TLSConfigured      bool `json:"tls_configured"`
	GatewayAllowed     bool `json:"gateway_allowed"`
	APNsEnabled        bool `json:"apns_enabled"`
	FCMEnabled         bool `json:"fcm_enabled"`
	UnifiedPushEnabled bool `json:"unifiedpush_enabled"`
}

type InspectChannelAccounts struct {
	Enabled       bool `json:"enabled"`
	AccountsCount int  `json:"accounts_count"`
}

type InspectChannelHTTP struct {
	Enabled bool `json:"enabled"`
}

type InspectChannelTerminal struct {
	PlainApproval string `json:"plain_approval"`
}

type InspectPlugins struct {
	HotReloadEnabled      bool               `json:"hot_reload_enabled"`
	HotReloadPollInterval configkit.Duration `json:"hot_reload_poll_interval"`
	HotReloadDrainGrace   configkit.Duration `json:"hot_reload_drain_grace"`
	DesiredPluginIDs      []string           `json:"desired_plugin_ids"`
	MCPServers            []InspectMCPServer `json:"mcp_servers"`
}

type InspectMCPServer struct {
	Name      string `json:"name"`
	Transport string `json:"transport"`
}

type InspectSandbox struct {
	BuildProfile            string   `json:"build_profile"`
	ConfiguredApprovalMode  string   `json:"configured_approval_mode"`
	ConfiguredSandboxMode   string   `json:"configured_sandbox_mode"`
	CompiledCapabilities    []string `json:"compiled_capabilities"`
	EnabledCapabilities     []string `json:"enabled_capabilities"`
	ActiveCapabilities      []string `json:"active_capabilities"`
	UnavailableCapabilities []string `json:"unavailable_capabilities"`
}

type InspectEmbeddings struct {
	MemoryEmbeddingEnabled       bool   `json:"memory_embedding_enabled"`
	ProfileEmbeddingEnabled      bool   `json:"profile_embedding_enabled"`
	KnowledgeEmbeddingConfigured bool   `json:"knowledge_embedding_configured"`
	KnowledgeEmbeddingModel      string `json:"knowledge_embedding_model"`
	KnowledgeRerankConfigured    bool   `json:"knowledge_rerank_configured"`
}

type InspectUsage struct {
	Currency            string             `json:"currency"`
	DailyBudgetMicros   int64              `json:"daily_budget_micros"`
	MonthlyBudgetMicros int64              `json:"monthly_budget_micros"`
	ReservationTTL      configkit.Duration `json:"reservation_ttl"`
}

type InspectSelfImprovement struct {
	Enabled                   bool               `json:"enabled"`
	CycleInterval             configkit.Duration `json:"cycle_interval"`
	CurationInterval          configkit.Duration `json:"curation_interval"`
	PassInterval              configkit.Duration `json:"pass_interval"`
	ApprovalTTL               configkit.Duration `json:"approval_ttl"`
	ProposerModelRoute        string             `json:"proposer_model_route"`
	ReviewerModelRoute        string             `json:"reviewer_model_route"`
	PerProposalBudgetMicros   int64              `json:"per_proposal_budget_micros"`
	MaxProposalsPerCycle      int                `json:"max_proposals_per_cycle"`
	StaleSkillDays            int                `json:"stale_skill_days"`
	StaleRoutineDays          int                `json:"stale_routine_days"`
	RejectCooldownOccurrences int                `json:"reject_cooldown_occurrences"`
	Zones                     map[string]string  `json:"zones"`
}

func Inspect(cfg *Config, report capability.Report, section string) (*InspectSnapshot, error) {
	if cfg == nil {
		return nil, fault.New(ErrorCodeInvalidInspectInput, "config must not be nil")
	}
	target := strings.TrimSpace(section)
	if target == "" {
		target = InspectSectionAll
	}
	if !slices.Contains(InspectSections(), target) {
		return nil, fault.New(ErrorCodeInvalidInspectInput, "section must be one of "+strings.Join(InspectSections(), ", "))
	}

	snap := &InspectSnapshot{}
	includeAll := target == InspectSectionAll
	if includeAll || target == InspectSectionMemory {
		snap.Memory = projectInspectMemory(cfg)
	}
	if includeAll || target == InspectSectionProfile {
		snap.Profile = projectInspectProfile(cfg)
	}
	if includeAll || target == InspectSectionCompaction {
		snap.Compaction = projectInspectCompaction(cfg)
	}
	if includeAll || target == InspectSectionModels {
		snap.Models = projectInspectModels(cfg)
	}
	if includeAll || target == InspectSectionModules {
		snap.Modules = projectInspectModules(cfg, report)
	}
	if includeAll || target == InspectSectionChannels {
		snap.Channels = projectInspectChannels(cfg)
	}
	if includeAll || target == InspectSectionPlugins {
		snap.Plugins = projectInspectPlugins(cfg)
	}
	if includeAll || target == InspectSectionSandbox {
		snap.Sandbox = projectInspectSandbox(cfg, report)
	}
	if includeAll || target == InspectSectionEmbeddings {
		snap.Embeddings = projectInspectEmbeddings(cfg)
	}
	if includeAll || target == InspectSectionUsage {
		snap.Usage = projectInspectUsage(cfg)
	}
	if includeAll || target == InspectSectionSelfImprovement {
		snap.SelfImprovement = projectInspectSelfImprovement(cfg)
	}
	return snap, nil
}

func projectInspectMemory(cfg *Config) *InspectMemory {
	return &InspectMemory{
		Enabled:           cfg.Memory.Enabled,
		EmbeddingEnabled:  cfg.Memory.EmbeddingEnabled,
		MaxDocuments:      cfg.Memory.MaxDocuments,
		RecallTokenBudget: cfg.Memory.RecallTokenBudget,
		RecallWindow:      cfg.Memory.RecallWindow,
		SummaryTTL:        cfg.Memory.SummaryTTL,
		EventTTL:          cfg.Memory.EventTTL,
		RangeThreshold:    cfg.Memory.RangeThreshold,
		RangeLiveWindow:   cfg.Memory.RangeLiveWindow,
		PurgeInterval:     cfg.Memory.PurgeInterval,
		PurgeLimit:        cfg.Memory.PurgeLimit,
	}
}

func projectInspectProfile(cfg *Config) *InspectProfile {
	if cfg.Profile == nil {
		return &InspectProfile{}
	}
	return &InspectProfile{
		Enabled:                 cfg.Profile.Enabled,
		EmbeddingEnabled:        cfg.Profile.EmbeddingEnabled,
		MaxContextFacts:         cfg.Profile.MaxContextFacts,
		MaxContextTokens:        cfg.Profile.MaxContextTokens,
		ExtractionQueueCapacity: cfg.Profile.ExtractionQueueCapacity,
		CandidateMinConfidence:  cfg.Profile.CandidateMinConfidence,
		ConsolidationEnabled:    cfg.Profile.ConsolidationEnabled,
		ConsolidationInterval:   time.Duration(cfg.Profile.ConsolidationInterval).String(),
		ConsolidationBatchSize:  cfg.Profile.ConsolidationBatchSize,
		FadeAfter:               time.Duration(cfg.Profile.FadeAfter).String(),
		FadeMaxConfidence:       cfg.Profile.FadeMaxConfidence,
	}
}

func projectInspectCompaction(cfg *Config) *InspectCompaction {
	if cfg.Context == nil {
		return &InspectCompaction{}
	}
	return &InspectCompaction{
		Enabled:                    cfg.Context.Enabled,
		RecentCompleteTurns:        cfg.Context.RecentCompleteTurns,
		SafetyMarginTokens:         cfg.Context.SafetyMarginTokens,
		ConservativeEstimatorRatio: cfg.Context.ConservativeEstimatorRatio,
		HighWaterRatio:             cfg.Context.HighWaterRatio,
		MaxToolExcerptBytes:        cfg.Context.MaxToolExcerptBytes,
		SummaryTask:                cfg.Context.Summary.Task,
		SummaryMaxSourceTokens:     cfg.Context.Summary.MaxSourceTokens,
		SummaryMaxOutputTokens:     cfg.Context.Summary.MaxOutputTokens,
	}
}

func projectInspectModels(cfg *Config) *InspectModels {
	builtins := model.BuiltinProviders()
	defs := make([]InspectModelDefinition, 0, len(cfg.Models.Definitions))
	for id := range cfg.Models.Definitions {
		def := cfg.Models.Definitions[id]
		provider, protocol, resolvedURL := resolveModelMetadata(&cfg.Models, &def)
		hasAPIKey := !def.APIKeyRef.IsZero()
		if !hasAPIKey {
			if resolved, err := cfg.Models.ResolveDefinition(&def); err == nil {
				hasAPIKey = !resolved.APIKeyRef.IsZero()
			}
		}
		defs = append(defs, InspectModelDefinition{
			ID:            id,
			Provider:      provider,
			Protocol:      protocol,
			Model:         def.Model,
			HasAPIKey:     hasAPIKey,
			EndpointKind:  classifyEndpointKind(&def, resolvedURL, builtins),
			ContextTokens: def.Capabilities.ContextTokens,
			Tokenizer:     def.Capabilities.Tokenizer,
			Streaming:     def.Capabilities.Streaming,
			Tools:         def.Capabilities.Tools,
			DeferredTools: def.Capabilities.DeferredTools,
			Vision:        def.Capabilities.Vision,
			Audio:         def.Capabilities.Audio,
			Reasoning:     def.Capabilities.Reasoning,
		})
	}
	slices.SortFunc(defs, func(a, b InspectModelDefinition) int {
		return cmp.Compare(a.ID, b.ID)
	})

	routing := make([]InspectModelRouting, 0, len(cfg.Models.Routing))
	for task, target := range cfg.Models.Routing {
		routing = append(routing, InspectModelRouting{
			Task:   task,
			Target: target,
		})
	}
	slices.SortFunc(routing, func(a, b InspectModelRouting) int {
		return cmp.Compare(a.Task, b.Task)
	})

	routes := make([]InspectModelRoute, 0, len(cfg.ModelRoutes))
	for name, route := range cfg.ModelRoutes {
		candidates := slices.Clone(route.Candidates)
		if candidates == nil {
			candidates = []string{}
		}
		routes = append(routes, InspectModelRoute{
			Name:                name,
			Candidates:          candidates,
			MaxProviderAttempts: route.MaxProviderAttempts,
			RetryDelayBudget:    route.RetryDelayBudget,
			CostBudgetUSD:       route.CostBudgetUSD,
		})
	}
	slices.SortFunc(routes, func(a, b InspectModelRoute) int {
		return cmp.Compare(a.Name, b.Name)
	})

	adaptive := InspectModelsAdaptive{}
	if cfg.Models.Adaptive != nil {
		adaptive = InspectModelsAdaptive{
			Enabled:               cfg.Models.Adaptive.Enabled,
			EdgeRoute:             cfg.Models.Adaptive.EdgeRoute,
			FastRoute:             cfg.Models.Adaptive.FastRoute,
			DeepRoute:             cfg.Models.Adaptive.DeepRoute,
			OfflineFallbackToEdge: cfg.Models.Adaptive.OfflineFallbackToEdge,
		}
	}

	providerCachingEnabled := false
	cacheAccountingEnabled := false
	thinkingRoundTripEnabled := false
	for name := range cfg.Models.Definitions {
		def := cfg.Models.Definitions[name]
		provider, protocol, resolvedURL := resolveModelMetadata(&cfg.Models, &def)
		if model.PromptCachingEnabled(protocol, provider, resolvedURL, def.Capabilities.PromptCaching) {
			providerCachingEnabled = true
		}
		if def.Capabilities.UsageReporting ||
			def.Capabilities.MicrosPerMillionInputTokens > 0 ||
			def.Capabilities.MicrosPerMillionOutputTokens > 0 ||
			def.Capabilities.MicrosPerMillionCacheTokens > 0 ||
			def.Capabilities.MicrosPerMillionCacheWriteTokens > 0 ||
			def.Capabilities.MicrosPerMillionReasoningTokens > 0 {
			cacheAccountingEnabled = true
		}
		if def.Capabilities.Reasoning {
			thinkingRoundTripEnabled = true
		}
	}

	return &InspectModels{
		Definitions: defs,
		Routing:     routing,
		Routes:      routes,
		Adaptive:    adaptive,
		PromptCaching: InspectPromptCaching{
			EphemeralLayersEnabled:   true,
			CachedPrefixPreserved:    true,
			ProviderCachingEnabled:   providerCachingEnabled,
			CacheAccountingEnabled:   cacheAccountingEnabled,
			ThinkingRoundTripEnabled: thinkingRoundTripEnabled,
		},
		RequestTimeout:       cfg.Models.RequestTimeout,
		StreamingIdleTimeout: cfg.Models.StreamingIdleTimeout,
	}
}

func resolveModelMetadata(modelsCfg *model.Config, def *model.Definition) (provider, protocol, resolvedURL string) {
	resolved, err := modelsCfg.ResolveDefinition(def)
	if err == nil {
		return resolved.ProviderName, resolved.Protocol, resolved.BaseURL
	}
	if def.Custom != nil {
		return "custom", def.Custom.Protocol, def.Custom.BaseURL
	}
	return def.Provider, def.Protocol, def.BaseURL
}

func classifyEndpointKind(def *model.Definition, resolvedURL string, builtins map[string]model.ProviderPreset) string {
	trimmed := strings.TrimSpace(resolvedURL)
	if trimmed == "" {
		return endpointKindDefault
	}
	if def.Custom == nil && strings.TrimSpace(def.BaseURL) == "" && def.Provider != "" {
		if builtin, ok := builtins[def.Provider]; ok && strings.TrimRight(trimmed, "/") == strings.TrimRight(builtin.BaseURL, "/") {
			return endpointKindDefault
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return endpointKindDefault
	}
	if isInspectLoopbackHost(parsed.Hostname()) {
		return endpointKindLoopback
	}
	return endpointKindCustomHTTPS
}

func isInspectLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func projectInspectModules(cfg *Config, report capability.Report) *InspectModules {
	interpreterStatus, hasInterpreter := report.Status(codeexec.CapabilityName)
	browserStatus, hasBrowser := report.Status(browser.CapabilityName)
	knowledgeCollections := 0
	if cfg.Knowledge != nil && cfg.Knowledge.Rerank != nil {
		knowledgeCollections = len(cfg.Knowledge.Rerank.Collections)
	}
	return &InspectModules{
		BroadcastEnabled:                  len(cfg.Broadcast.Destinations) > 0 || strings.TrimSpace(cfg.Broadcast.OwnerDestination) != "",
		SchedulerEnabled:                  cfg.Scheduler.Enabled,
		WorkflowsEnabled:                  cfg.Workflows != nil,
		ChildrenEnabled:                   cfg.Children != nil && cfg.Children.Enabled,
		CommandCenterEnabled:              cfg.CommandCenter != nil && cfg.CommandCenter.Enabled,
		StaffEnabled:                      cfg.Staff != nil && cfg.Staff.Enabled,
		CodeModeEnabled:                   cfg.CodeMode != nil && cfg.CodeMode.Enabled,
		InterpreterEnabled:                hasInterpreter && interpreterStatus.Enabled && interpreterStatus.Available,
		BrowserEnabled:                    hasBrowser && browserStatus.Enabled && browserStatus.Available,
		SkillsEnabled:                     cfg.Skills != nil && cfg.Skills.Enabled,
		KnowledgeContextMode:              cfg.Knowledge.EffectiveContextMode(),
		KnowledgeCollectionsCount:         knowledgeCollections,
		LimitationsEnabled:                cfg.Limitations == nil || cfg.Limitations.Enabled,
		ResilienceToolRetryEnabled:        cfg.Resilience == nil || cfg.Resilience.ToolRetry.Enabled,
		ResilienceQuarantineAlertsEnabled: cfg.Resilience == nil || cfg.Resilience.QuarantineAlerts.Enabled,
		SyncEnabled:                       cfg.Sync != nil && cfg.Sync.Enabled,
		WebhookEnabled:                    cfg.Webhook.Enabled,
		VisionEnabled:                     cfg.Vision != nil && cfg.Vision.Enabled,
		ReplayEnabled:                     cfg.Replay.Enabled,
		RegistryEnabled:                   cfg.Registry != nil && cfg.Registry.Enabled,
		ToolsReadCacheEnabled:             cfg.Tools != nil && cfg.Tools.ReadCache != nil && cfg.Tools.ReadCache.Enabled,
	}
}

func projectInspectChannels(cfg *Config) *InspectChannels {
	return &InspectChannels{
		Discord: InspectChannelAccounts{
			Enabled:       cfg.Channels.Discord.Enabled,
			AccountsCount: len(cfg.Channels.Discord.Accounts),
		},
		Telegram: InspectChannelAccounts{
			Enabled:       cfg.Channels.Telegram.Enabled,
			AccountsCount: len(cfg.Channels.Telegram.Accounts),
		},
		Slack: InspectChannelSlack{
			Enabled: cfg.Channels.Slack.Enabled,
			Mode:    cfg.Channels.Slack.Mode,
		},
		Email: InspectChannelAccounts{
			Enabled:       cfg.Channels.Email.Enabled,
			AccountsCount: len(cfg.Channels.Email.Accounts),
		},
		HTTP: InspectChannelHTTP{
			Enabled: cfg.Channels.HTTP.Enabled,
		},
		App: InspectChannelApp{
			Enabled:            cfg.Channels.App.Enabled,
			TLSConfigured:      strings.TrimSpace(cfg.Channels.App.TLSCertFile) != "" && strings.TrimSpace(cfg.Channels.App.TLSKeyFile) != "",
			GatewayAllowed:     cfg.Channels.App.Push.GatewayAllowed,
			APNsEnabled:        cfg.Channels.App.Push.APNs.Enabled,
			FCMEnabled:         cfg.Channels.App.Push.FCM.Enabled,
			UnifiedPushEnabled: true,
		},
		Matrix: InspectChannelMatrix{
			Enabled:                cfg.Channels.Matrix.Enabled,
			RequireVerifiedDevices: cfg.Channels.Matrix.RequireVerifiedDevices,
			AllowedUsersCount:      len(cfg.Channels.Matrix.AllowedUserIDs),
			AllowedRoomsCount:      len(cfg.Channels.Matrix.AllowedRoomIDs),
		},
		Terminal: InspectChannelTerminal{
			PlainApproval: cfg.Terminal.PlainApproval,
		},
	}
}

func projectInspectPlugins(cfg *Config) *InspectPlugins {
	hotReload := plugin.EffectiveHotReload(cfg.Plugins)
	desiredIDs := make([]string, 0)
	if cfg.Plugins != nil {
		for i := range cfg.Plugins.Desired {
			desiredIDs = append(desiredIDs, cfg.Plugins.Desired[i].ID)
		}
	}
	slices.Sort(desiredIDs)

	mcpServers := make([]InspectMCPServer, 0)
	if cfg.MCP != nil {
		for i := range cfg.MCP.Servers {
			mcpServers = append(mcpServers, InspectMCPServer{
				Name:      cfg.MCP.Servers[i].Name,
				Transport: cfg.MCP.Servers[i].Transport,
			})
		}
	}
	slices.SortFunc(mcpServers, func(a, b InspectMCPServer) int {
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.Transport, b.Transport)
	})

	return &InspectPlugins{
		HotReloadEnabled:      hotReload.Enabled,
		HotReloadPollInterval: hotReload.PollInterval,
		HotReloadDrainGrace:   hotReload.DrainGrace,
		DesiredPluginIDs:      desiredIDs,
		MCPServers:            mcpServers,
	}
}

func projectInspectSandbox(cfg *Config, report capability.Report) *InspectSandbox {
	buildProfile := string(report.Profile())
	if buildProfile == "" {
		if b, err := capability.CurrentBuild(); err == nil {
			buildProfile = string(b.Profile())
		}
	}

	compiled := make([]string, 0)
	enabled := make([]string, 0)
	active := make([]string, 0)
	unavailable := make([]string, 0)
	statuses := report.Statuses()
	for _, status := range statuses {
		if status.Compiled {
			compiled = append(compiled, status.Name)
		}
		if status.Enabled {
			enabled = append(enabled, status.Name)
		}
		if status.Available && status.Enabled {
			active = append(active, status.Name)
		}
		if !status.Available {
			unavailable = append(unavailable, status.Name)
		}
	}
	if len(statuses) == 0 && len(cfg.Capabilities.Enabled) > 0 {
		enabled = append(enabled, cfg.Capabilities.Enabled...)
	}
	slices.Sort(compiled)
	slices.Sort(enabled)
	slices.Sort(active)
	slices.Sort(unavailable)

	return &InspectSandbox{
		BuildProfile:            buildProfile,
		ConfiguredApprovalMode:  string(cfg.Security.ApprovalMode),
		ConfiguredSandboxMode:   string(cfg.Security.SandboxMode),
		CompiledCapabilities:    compiled,
		EnabledCapabilities:     enabled,
		ActiveCapabilities:      active,
		UnavailableCapabilities: unavailable,
	}
}

func projectInspectEmbeddings(cfg *Config) *InspectEmbeddings {
	var embeddingConfigured bool
	var embeddingModel string
	var rerankConfigured bool
	if cfg.Knowledge != nil {
		if cfg.Knowledge.Embedding != nil {
			embeddingConfigured = true
			embeddingModel = cfg.Knowledge.Embedding.Model
		}
		rerankConfigured = cfg.Knowledge.Rerank != nil
	}
	return &InspectEmbeddings{
		MemoryEmbeddingEnabled:       cfg.Memory.EmbeddingEnabled,
		ProfileEmbeddingEnabled:      cfg.Profile != nil && cfg.Profile.EmbeddingEnabled,
		KnowledgeEmbeddingConfigured: embeddingConfigured,
		KnowledgeEmbeddingModel:      embeddingModel,
		KnowledgeRerankConfigured:    rerankConfigured,
	}
}

func projectInspectUsage(cfg *Config) *InspectUsage {
	return &InspectUsage{
		Currency:            cfg.Usage.Currency,
		DailyBudgetMicros:   cfg.Usage.DailyBudgetMicros,
		MonthlyBudgetMicros: cfg.Usage.MonthlyBudgetMicros,
		ReservationTTL:      cfg.Usage.ReservationTTL,
	}
}

func projectInspectSelfImprovement(cfg *Config) *InspectSelfImprovement {
	si := selfimprove.Default()
	if cfg.SelfImprovement != nil {
		si = *cfg.SelfImprovement
	}
	return &InspectSelfImprovement{
		Enabled:                   si.Enabled,
		CycleInterval:             si.CycleInterval,
		CurationInterval:          si.CurationInterval,
		PassInterval:              si.PassInterval,
		ApprovalTTL:               si.ApprovalTTL,
		ProposerModelRoute:        si.ProposerModelRoute,
		ReviewerModelRoute:        si.ReviewerModelRoute,
		PerProposalBudgetMicros:   si.PerProposalBudgetMicros,
		MaxProposalsPerCycle:      si.MaxProposalsPerCycle,
		StaleSkillDays:            si.StaleSkillDays,
		StaleRoutineDays:          si.StaleRoutineDays,
		RejectCooldownOccurrences: si.RejectCooldownOccurrences,
		Zones:                     si.Zones.Map(),
	}
}
