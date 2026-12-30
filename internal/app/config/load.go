package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-viper/mapstructure/v2"

	"github.com/anggasct/aura/internal/channels/matrix"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/modules/codemode"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	curatedregistry "github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/speech"
)

const (
	envPrefix        = "AURA_"
	envConfigVar     = "AURA_CONFIG"
	supportedVersion = 1
)

type PersonaToolsPolicyWarning struct {
	PersonaID string `json:"persona_id"`
	Path      string `json:"path"`
	Inferred  string `json:"inferred"`
	Message   string `json:"message"`
}

type LoadResult struct {
	Config               *Config
	Path                 string
	DefaultGenerated     bool
	CapabilityReport     capability.Report
	CapabilityStateError error
	Warnings             []string
	PersonaWarnings      []PersonaToolsPolicyWarning
}

type LoadOptions struct {
	Build        capability.Build
	Registry     capability.Registry
	Dependencies capability.Dependencies
}

var probeHostDependenciesOnce = sync.OnceValue(func() capability.Dependencies {
	return matrix.MatrixNativeDependencies(speech.VoiceNativeDependencies(desktop.HostDependencies(dist.HostDependencies(interpreter.HostDependencies(sandbox.CapabilityDependencies())))))
})

func defaultLoadOptions() (LoadOptions, error) {
	build, err := capability.CurrentBuild()
	if err != nil {
		return LoadOptions{}, fmt.Errorf("config: %w", err)
	}
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		return LoadOptions{}, fmt.Errorf("config: %w", err)
	}
	return LoadOptions{
		Build:        build,
		Registry:     registry,
		Dependencies: maps.Clone(probeHostDependenciesOnce()),
	}, nil
}

func defaultEnabledCapabilities(cfg *Config, options LoadOptions) []string {
	reg := options.Registry
	if len(reg.Definitions()) == 0 {
		builtin, err := capability.BuiltinRegistry()
		if err != nil {
			return nil
		}
		reg = builtin
	}
	build := options.Build
	if build.Profile() == "" {
		current, err := capability.CurrentBuild()
		if err != nil {
			return nil
		}
		build = current
	}
	deps := options.Dependencies
	if cfg != nil && cfg.Security.SandboxMode == security.SandboxModeNone {
		cloned := make(capability.Dependencies, len(deps)+1)
		maps.Copy(cloned, deps)
		cloned[capability.DependencyProcessContainment] = true
		deps = cloned
	}
	report, _ := reg.Resolve(build, nil, deps)
	statuses := report.Statuses()
	enabled := make([]string, 0, len(statuses))
	for _, st := range statuses {
		if st.Compiled && st.Available {
			enabled = append(enabled, st.Name)
		}
	}
	return enabled
}

func ResolveCapabilities(cfg *Config) (report capability.Report, stateErr, err error) {
	options, optErr := defaultLoadOptions()
	if optErr != nil {
		return capability.Report{}, nil, optErr
	}
	return ResolveCapabilitiesWithOptions(cfg, options)
}

func ResolveCapabilitiesWithOptions(cfg *Config, options LoadOptions) (report capability.Report, stateErr, err error) {
	if cfg == nil {
		return capability.Report{}, nil, errors.New("config: config must not be nil")
	}
	deps := options.Dependencies
	if cfg.Security.SandboxMode == security.SandboxModeNone {
		cloned := make(capability.Dependencies, len(options.Dependencies)+1)
		maps.Copy(cloned, options.Dependencies)
		cloned[capability.DependencyProcessContainment] = true
		deps = cloned
	}
	report, resolveErr := options.Registry.Resolve(options.Build, cfg.Capabilities.Enabled, deps)
	if resolveErr != nil && !capability.IsHealthState(resolveErr) {
		return capability.Report{}, nil, resolveErr
	}
	return report, resolveErr, nil
}

func Load(path string) (LoadResult, error) {
	options, err := defaultLoadOptions()
	if err != nil {
		return LoadResult{}, err
	}
	return LoadWithOptions(path, options)
}

func LoadWithOptions(path string, options LoadOptions) (LoadResult, error) {
	res, err := load(path, options)
	if err != nil {
		return LoadResult{}, fmt.Errorf("config: %w", err)
	}
	return res, nil
}

func load(path string, options LoadOptions) (LoadResult, error) {
	resolved, explicit := resolveExplicitPath(path)
	var (
		data      []byte
		generated bool
		err       error
	)
	if explicit {
		data, err = readConfigFile(resolved)
		if err != nil {
			return LoadResult{}, err
		}
	} else {
		defaults := Default()
		data, err = Marshal(&defaults)
		if err != nil {
			return LoadResult{}, fmt.Errorf("failed to marshal default config: %w", err)
		}
		generated = true
	}
	doc, err := parseDocument(data)
	if err != nil {
		return LoadResult{}, err
	}
	if !explicit {
		doc.explicitPaths = map[string]bool{}
	}
	version, err := doc.version()
	if err != nil {
		return LoadResult{}, err
	}
	if err := checkVersion(version); err != nil {
		return LoadResult{}, positionProblems(doc, err)
	}
	cfg, err := decode(doc)
	if err != nil {
		return LoadResult{}, err
	}
	if err := checkVersion(cfg.Version); err != nil {
		return LoadResult{}, positionProblems(doc, err)
	}
	deriveDefaults(cfg, doc)
	if !doc.setByFileOrEnvironment("capabilities.enabled") {
		cfg.Capabilities.Enabled = defaultEnabledCapabilities(cfg, options)
	}
	if !doc.setByFileOrEnvironment("replay.max_transcript_bytes") && cfg.Storage.ArtifactQuota > 0 && cfg.Replay.MaxTranscriptBytes > cfg.Storage.ArtifactQuota {
		cfg.Replay.MaxTranscriptBytes = cfg.Storage.ArtifactQuota
	}
	if err := validateLoaded(cfg, doc, options.Build); err != nil {
		return LoadResult{}, positionProblems(doc, err)
	}
	if err := loadPersonaSouls(cfg, resolved); err != nil {
		return LoadResult{}, positionProblems(doc, err)
	}
	personaWarnings := inferPersonaToolsPolicy(cfg)
	report, resolveErr, err := ResolveCapabilitiesWithOptions(cfg, options)
	if err != nil {
		return LoadResult{}, err
	}
	return LoadResult{
		Config:               cfg,
		Path:                 resolved,
		DefaultGenerated:     generated,
		CapabilityReport:     report,
		CapabilityStateError: resolveErr,
		Warnings:             envWarnings(cfg),
		PersonaWarnings:      personaWarnings,
	}, nil
}

func inferPersonaToolsPolicy(cfg *Config) []PersonaToolsPolicyWarning {
	if cfg == nil || cfg.Agents == nil {
		return nil
	}
	var warnings []PersonaToolsPolicyWarning
	for i := range cfg.Agents.Definitions {
		d := &cfg.Agents.Definitions[i]
		if d.ToolsPolicy != "" {
			continue
		}
		if len(d.Tools) > 0 {
			d.ToolsPolicy = auraagent.ToolsPolicyListed
			continue
		}
		if auraagent.IsBuiltinID(d.ID) || auraagent.IsRetiredBuiltinID(d.ID) {
			continue
		}
		d.ToolsPolicy = auraagent.ToolsPolicyAll
		warnings = append(warnings, PersonaToolsPolicyWarning{
			PersonaID: d.ID,
			Path:      fmt.Sprintf("agents.definitions[%d].tools_policy", i),
			Inferred:  auraagent.ToolsPolicyAll,
			Message:   fmt.Sprintf("persona %q has empty tools without tools_policy; inferring %q", d.ID, auraagent.ToolsPolicyAll),
		})
	}
	return warnings
}

func validateLoaded(cfg *Config, doc *document, build capability.Build) error {
	return errors.Join(
		validateBootstrapFields(cfg),
		configkit.Under("capabilities", cfg.Capabilities.Validate()),
		configkit.Under("delegation", cfg.Delegation.Validate()),
		configkit.Under("security", cfg.Security.Validate()),
		configkit.Under("hooks", cfg.Hooks.Validate()),
		configkit.Under("plan", cfg.Plan.Validate()),
		configkit.Under("lsp", cfg.LSP.Validate()),
		configkit.Under("models", cfg.Models.Validate()),
		configkit.Under("model_routes", model.ValidateRoutes(cfg.ModelRoutes)),
		configkit.Under("privacy", cfg.Privacy.Validate()),
		configkit.Under("tools", cfg.Tools.Validate()),
		validateSkills(cfg.Skills),
		validateContext(cfg.Context),
		validateProfile(cfg.Profile),
		validateChildren(cfg.Children),
		validateCommandCenter(cfg.CommandCenter),
		validateStaff(cfg.Staff),
		validateLimitations(cfg.Limitations),
		validateSelfImprovement(cfg.SelfImprovement),
		configkit.Under("reviewer", cfg.Reviewer.Validate()),
		validateResilience(cfg.Resilience),
		validateAccess(cfg.Access),
		validateSync(cfg.Sync),
		validateVision(cfg.Vision),
		configkit.Under("image_generation", cfg.ImageGeneration.Validate()),
		validateKnowledge(cfg.Knowledge),
		configkit.Under("interpreter", cfg.Interpreter.Validate()),
		configkit.Under("browser", cfg.Browser.Validate()),
		configkit.Under("desktop", cfg.Desktop.Validate()),
		validateCodeMode(cfg.CodeMode),
		configkit.Under("runtime", cfg.Runtime.Validate()),
		configkit.Under("replay", cfg.Replay.Validate(cfg.Storage.ArtifactQuota)),
		configkit.Under("server", cfg.Server.Validate()),
		configkit.Under("logging", cfg.Logging.Validate()),
		configkit.Under("storage", cfg.Storage.Validate()),
		configkit.Under("archive", cfg.Archive.Validate()),
		configkit.Under("mesh", cfg.Mesh.Validate()),
		configkit.Under("constitution", cfg.Constitution.Validate()),
		configkit.Under("telemetry", cfg.Telemetry.Validate()),
		configkit.Under("usage", cfg.Usage.Validate()),
		configkit.Under("health", cfg.Health.Validate()),
		configkit.Under("diagnostics", cfg.Diagnostics.Validate()),
		configkit.Under("terminal", cfg.Terminal.Validate()),
		validateWorkflows(cfg.Workflows),
		validateMCP(cfg.MCP),
		configkit.Under("mcp_server", cfg.MCPServer.Validate()),
		configkit.Under("federation", cfg.Federation.Validate()),
		validatePlugins(cfg.Plugins),
		validateRegistry(cfg.Registry),
		configkit.Under("webhook", cfg.Webhook.Validate()),
		configkit.Under("channels.discord", cfg.Channels.Discord.Validate()),
		configkit.Under("channels.telegram", cfg.Channels.Telegram.Validate()),
		configkit.Under("channels.slack", cfg.Channels.Slack.Validate()),
		configkit.Under("channels.email", cfg.Channels.Email.Validate()),
		configkit.Under("channels.http", cfg.Channels.HTTP.Validate()),
		configkit.Under("channels.app", cfg.Channels.App.Validate()),
		configkit.Under("channels.matrix", cfg.Channels.Matrix.Validate()),
		configkit.Under("broadcast", cfg.Broadcast.Validate()),
		configkit.Under("scheduler", cfg.Scheduler.Validate()),
		configkit.Under("proactive", cfg.Proactive.Validate()),
		configkit.Under("smarthome", cfg.SmartHome.Validate()),
		configkit.Under("purchases", cfg.Purchases.Validate()),
		configkit.Under("ambient", cfg.Ambient.Validate()),
		configkit.Under("canvas", cfg.Canvas.Validate()),
		configkit.Under("goals", cfg.Goals.Validate()),
		configkit.Under("nodes", cfg.Nodes.Validate()),
		configkit.Under("memory", cfg.Memory.Validate()),
		configkit.Under("speech", cfg.Speech.Validate()),
		configkit.Under("talk", cfg.Talk.Validate()),
		configkit.Under("telephony", cfg.Telephony.Validate()),
		configkit.Under("meetings", cfg.Meetings.Validate()),
		configkit.Under("owner", principal.ValidateOwner(cfg.Owner)),
		validateAgents(cfg.Agents),
		configkit.Under("bindings", auraagent.ValidateBindings(cfg.Bindings)),
		validateAgainstBuild(cfg, build),
		validateReferences(cfg, doc),
	)
}

func ResolvePath(flagPath string) (path string, explicit bool, err error) {
	return resolvePath(flagPath)
}

func resolveExplicitPath(flagPath string) (path string, explicit bool) {
	if flagPath != "" {
		return flagPath, true
	}
	if fromEnv := os.Getenv(envConfigVar); fromEnv != "" {
		return fromEnv, true
	}
	return "", false
}

func resolvePath(flagPath string) (path string, explicit bool, err error) {
	if resolved, ok := resolveExplicitPath(flagPath); ok {
		return resolved, true, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", false, fmt.Errorf("cannot resolve config directory: set HOME or XDG_CONFIG_HOME: %w", err)
	}
	return filepath.Join(base, "aura", "config.yaml"), false, nil
}

func readConfigFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("file not found: %s", path)
		}
		if errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("cannot read %s: permission denied", path)
		}
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory, not a file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("cannot read %s: permission denied", path)
		}
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	return data, nil
}

func validateRouting(models model.Config, routes model.Routes, doc *document) error {
	for task, role := range models.Routing {
		if role != "primary" && role != "auxiliary" {
			return configkit.Invalid("models.routing."+task, "role is not supported (must be primary or auxiliary)")
		}
		if doc.setByFileOrEnvironment(joinPath("models.routing", task)) && len(models.Definitions) > 0 {
			_, inDefs := models.Definitions[role]
			route, inRoutes := routes[role]
			if !inDefs && (!inRoutes || len(route.Candidates) == 0) {
				return configkit.Invalid("models.routing."+task, "references an undefined model")
			}
		}
	}
	return nil
}

func decode(doc *document) (*Config, error) {
	if duplicates := duplicateKeys(doc.root, ""); len(duplicates) > 0 {
		sortProblems(duplicates)
		return nil, errors.Join(duplicates...)
	}
	var collector envCollector
	input, err := loadLayers(doc, &collector)
	if err != nil {
		return nil, err
	}
	configcontrol.StripDeprecatedConfigFields(input)
	documentProblems := doc.valueProblems()
	problems := slices.Concat(documentProblems, collector.errors(), reportUnknownKeys(doc, input))
	applyDefaultModelCapabilities(input)
	var cfg Config
	problems = append(problems, withoutReportedPaths(decodeProblems(doc, decodeInput(input, &cfg)), documentProblems)...)
	if len(problems) > 0 {
		sortProblems(problems)
		return nil, errors.Join(problems...)
	}
	normalizeModelBaseURLs(&cfg)
	applyInheritedTimezones(&cfg, doc)
	return &cfg, nil
}

func applyInheritedTimezones(cfg *Config, doc *document) {
	if cfg == nil {
		return
	}
	fallback := ""
	if cfg.Owner != nil {
		fallback = strings.TrimSpace(cfg.Owner.Timezone)
	}
	if fallback == "" {
		fallback = "UTC"
	}
	if strings.TrimSpace(cfg.Scheduler.DefaultTimezone) == "" && (doc == nil || !doc.setByFileOrEnvironment("scheduler.default_timezone")) {
		cfg.Scheduler.DefaultTimezone = fallback
	}
	if strings.TrimSpace(cfg.Proactive.Timezone) == "" && (doc == nil || !doc.setByFileOrEnvironment("proactive.timezone")) {
		cfg.Proactive.Timezone = fallback
	}
	if strings.TrimSpace(cfg.Broadcast.Timezone) == "" && (doc == nil || !doc.setByFileOrEnvironment("broadcast.timezone")) {
		cfg.Broadcast.Timezone = fallback
	}
}

var defaultCapabilityTrueFlags = []string{
	"streaming",
	"tools",
	"structured_output",
	"usage_reporting",
}

func applyDefaultModelCapabilities(input map[string]any) {
	modelsMap, ok := input["models"].(map[string]any)
	if !ok {
		return
	}
	defsMap, ok := modelsMap["definitions"].(map[string]any)
	if !ok {
		return
	}
	for _, rawDef := range defsMap {
		defMap, ok := rawDef.(map[string]any)
		if !ok {
			continue
		}
		rawCaps, hasCaps := defMap["capabilities"]
		var capsMap map[string]any
		if !hasCaps || rawCaps == nil {
			capsMap = make(map[string]any, len(defaultCapabilityTrueFlags))
			defMap["capabilities"] = capsMap
		} else if existing, isMap := rawCaps.(map[string]any); isMap {
			capsMap = existing
		} else {
			continue
		}
		for _, flag := range defaultCapabilityTrueFlags {
			if _, present := capsMap[flag]; !present {
				capsMap[flag] = true
			}
		}
	}
}

func normalizeModelBaseURLs(cfg *Config) {
	if cfg == nil {
		return
	}
	for name, preset := range cfg.Models.Providers {
		if strings.TrimSpace(preset.BaseURL) != "" {
			preset.BaseURL = model.NormalizeBaseURL(preset.Protocol, preset.BaseURL)
			cfg.Models.Providers[name] = preset
		}
	}
	builtins := model.BuiltinProviders()
	for name := range cfg.Models.Definitions {
		def := cfg.Models.Definitions[name]
		if def.Custom != nil && strings.TrimSpace(def.Custom.BaseURL) != "" {
			def.Custom.BaseURL = model.NormalizeBaseURL(def.Custom.Protocol, def.Custom.BaseURL)
		}
		if strings.TrimSpace(def.BaseURL) != "" {
			proto := def.Protocol
			if proto == "" && def.Provider != "" {
				if p, ok := cfg.Models.Providers[def.Provider]; ok {
					proto = p.Protocol
				} else if p, ok := builtins[def.Provider]; ok {
					proto = p.Protocol
				}
			}
			def.BaseURL = model.NormalizeBaseURL(proto, def.BaseURL)
		}
		cfg.Models.Definitions[name] = def
	}
}

func decodeInput(input map[string]any, cfg *Config) error {
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:           cfg,
		TagName:          "json",
		WeaklyTypedInput: false,
		ErrorUnused:      true,
		MatchName:        func(mapKey, fieldName string) bool { return mapKey == fieldName },
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			textValue(),
			integerValue(),
		),
	})
	if err != nil {
		return err
	}
	return decoder.Decode(input)
}

func screenOwnerSecrets(owner *principal.Owner, cfg *Config) error {
	if owner == nil {
		return nil
	}
	vault := configuredSecretVault(cfg)
	var problems []error
	for _, field := range []struct {
		path  string
		value string
	}{
		{"owner.name", owner.Name},
		{"owner.language", owner.Language},
		{"owner.timezone", owner.Timezone},
	} {
		if field.value != "" && vault.Contains(field.value) {
			problems = append(problems, configkit.Field(field.path, fault.New(ErrorCodeOwnerSecret, "must not repeat a configured secret value")))
		}
	}
	for key, value := range owner.Preferences {
		if (key != "" && vault.Contains(key)) || (value != "" && vault.Contains(value)) {
			problems = append(problems, configkit.Field("owner.preferences", fault.New(ErrorCodeOwnerSecret, "must not repeat a configured secret value")))
			break
		}
	}
	return errors.Join(problems...)
}

func configuredSecretVault(cfg *Config) *secret.Vault {
	vault := secret.New()
	for i, value := range configuredSecretValues(cfg) {
		vault.Set(fmt.Sprintf("configured-secret-%d", i), value)
	}
	return vault
}

func configuredSecretValues(cfg *Config) []string {
	var values []string
	add := func(value string) {
		if value = strings.TrimRight(value, "\r\n"); value != "" {
			values = append(values, value)
		}
	}
	for name := range cfg.Models.Definitions {
		definition := cfg.Models.Definitions[name]
		add(resolveSecretRef(definition.APIKeyRef))
	}
	for name := range cfg.Models.Providers {
		add(resolveSecretRef(cfg.Models.Providers[name].APIKeyRef))
	}
	if cfg.Tools != nil {
		for _, entry := range cfg.Tools.WebSearch.EffectiveProviders() {
			add(resolveSecretRef(entry.CredentialRef))
		}
	}
	for i := range cfg.Channels.Discord.Accounts {
		add(resolveSecretRef(cfg.Channels.Discord.Accounts[i].BotTokenRef))
	}
	add(resolveSecretRef(cfg.Channels.Slack.BotTokenRef))
	add(resolveSecretRef(cfg.Channels.Slack.AppTokenRef))
	add(resolveSecretRef(cfg.Channels.Slack.SigningSecretRef))
	add(resolveSecretRef(cfg.Channels.App.Push.APNs.PrivateKeyRef))
	add(resolveSecretRef(cfg.Channels.App.Push.FCM.ServiceAccountRef))
	for _, key := range cfg.Webhook.Keys {
		if key.SecretEnv != "" {
			add(os.Getenv(key.SecretEnv))
		}
	}
	add(resolveSecretRef(cfg.Telemetry.CredentialRef))
	add(resolveSecretRef(cfg.Diagnostics.SentryDSNRef))
	if cfg.Knowledge != nil && cfg.Knowledge.Rerank != nil {
		add(resolveSecretRef(cfg.Knowledge.Rerank.CredentialRef))
	}
	if cfg.Sync != nil {
		add(resolveSecretRef(cfg.Sync.TransportSecretRef))
	}
	for id := range cfg.Speech.Providers {
		add(resolveSecretRef(cfg.Speech.Providers[id].CredentialRef))
	}
	add(resolveSecretRef(cfg.Talk.Realtime.OmniWS.APIKeyRef))
	add(resolveSecretRef(cfg.SmartHome.TokenRef))
	add(resolveSecretRef(cfg.Purchases.Issuer.APIKeyRef))
	if cfg.MCP != nil {
		for i := range cfg.MCP.Servers {
			auth := cfg.MCP.Servers[i].Auth
			if auth == nil {
				continue
			}
			if oauth := auth.OAuth; oauth != nil {
				add(resolveSecretRef(oauth.ClientIDRef))
				add(resolveSecretRef(oauth.ClientSecretRef))
			}
			if static := auth.Static; static != nil {
				add(resolveSecretRef(static.CredentialRef))
			}
		}
	}
	return values
}

func resolveSecretRef(ref secret.Ref) string {
	value, _ := ref.Reference().Resolve()
	return value
}

func validateMCP(section *mcp.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("mcp", section.Validate())
}

func checkVersion(v int) error {
	if v != supportedVersion {
		return configkit.Field("version", fault.New(ErrorCodeVersionUnsupported, fmt.Sprintf("unsupported version %d (supported: %d)", v, supportedVersion)))
	}
	return nil
}

func validateKnowledge(section *knowledge.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("knowledge", section.Validate())
}

func validateContext(section *compaction.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("context", section.Validate())
}

func validatePlugins(section *plugin.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("plugins", section.Validate())
}

func validateRegistry(section *curatedregistry.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("registry", section.Validate())
}

func validateSkills(section *skills.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("skills", section.Validate())
}

func validateCodeMode(section *codemode.Config) error {
	if section == nil {
		return nil
	}
	return section.Validate()
}

func validateProfile(section *profile.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("profile", section.Validate())
}

func validateWorkflows(section *workflow.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("workflows", section.Validate())
}

func validateSync(section *gitsync.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("sync", section.Validate())
}

func validateChildren(section *child.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("children", section.Validate())
}

func validateCommandCenter(section *commandcenter.Config) error {
	if section == nil {
		return nil
	}
	return section.Validate()
}

func validateStaff(section *staff.Config) error {
	if section == nil {
		return nil
	}
	return section.Validate()
}

func validateLimitations(section *limitation.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("limitations", section.Validate())
}

func validateSelfImprovement(section *selfimprove.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("self_improvement", section.Validate())
}

func validateResilience(section *resilience.Config) error {
	if section == nil {
		return nil
	}
	return configkit.Under("resilience", section.Validate())
}

func validateBootstrapFields(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	var errs []error
	switch cfg.ConfigMode {
	case "", ConfigModeUI, ConfigModeGitOpsLocked:
	default:
		errs = append(errs, configkit.Invalid("config_mode", "must be \"ui\" or \"gitops_locked\""))
	}
	if !cfg.MasterKeyRef.IsZero() && cfg.MasterKeyRef.Reference().Vault != "" {
		errs = append(errs, configkit.Invalid("master_key_ref", "must not use vault:// scheme"))
	}
	return errors.Join(errs...)
}
