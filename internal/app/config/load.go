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

type LoadResult struct {
	Config               *Config
	Path                 string
	DefaultGenerated     bool
	CapabilityReport     capability.Report
	CapabilityStateError error
	Warnings             []string
}

type LoadOptions struct {
	Build        capability.Build
	Registry     capability.Registry
	Dependencies capability.Dependencies
}

func Load(path string) (LoadResult, error) {
	build, err := capability.CurrentBuild()
	if err != nil {
		return LoadResult{}, fmt.Errorf("config: %w", err)
	}
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		return LoadResult{}, fmt.Errorf("config: %w", err)
	}
	return LoadWithOptions(path, LoadOptions{
		Build:        build,
		Registry:     registry,
		Dependencies: matrix.MatrixNativeDependencies(speech.VoiceNativeDependencies(desktop.HostDependencies(dist.HostDependencies(interpreter.HostDependencies(sandbox.CapabilityDependencies()))))),
	})
}

func LoadWithOptions(path string, options LoadOptions) (LoadResult, error) {
	res, err := load(path, options)
	if err != nil {
		return LoadResult{}, fmt.Errorf("config: %w", err)
	}
	return res, nil
}

func load(path string, options LoadOptions) (LoadResult, error) {
	resolved, explicit, err := resolvePath(path)
	if err != nil {
		return LoadResult{}, err
	}
	data, generated, err := loadBytes(resolved, explicit)
	if err != nil {
		return LoadResult{}, err
	}
	doc, err := parseDocument(data)
	if err != nil {
		return LoadResult{}, err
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
	deriveDefaults(cfg)
	if !doc.setByFileOrEnvironment("replay.max_transcript_bytes") && cfg.Storage.ArtifactQuota > 0 && cfg.Replay.MaxTranscriptBytes > cfg.Storage.ArtifactQuota {
		cfg.Replay.MaxTranscriptBytes = cfg.Storage.ArtifactQuota
	}
	if err := validateLoaded(cfg, doc, options.Build); err != nil {
		return LoadResult{}, positionProblems(doc, err)
	}
	if err := loadPersonaSouls(cfg, resolved); err != nil {
		return LoadResult{}, positionProblems(doc, err)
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
		return LoadResult{}, resolveErr
	}
	return LoadResult{
		Config:               cfg,
		Path:                 resolved,
		DefaultGenerated:     generated,
		CapabilityReport:     report,
		CapabilityStateError: resolveErr,
		Warnings:             envWarnings(cfg),
	}, nil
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

func resolvePath(flagPath string) (path string, explicit bool, err error) {
	if flagPath != "" {
		return flagPath, true, nil
	}
	if fromEnv := os.Getenv(envConfigVar); fromEnv != "" {
		return fromEnv, true, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", false, fmt.Errorf("cannot resolve config directory: set HOME or XDG_CONFIG_HOME: %w", err)
	}
	return filepath.Join(base, "aura", "config.yaml"), false, nil
}

func loadBytes(path string, explicit bool) (data []byte, generated bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			if explicit {
				return nil, false, fmt.Errorf("file not found: %s", path)
			}
			data, err := writeDefault(path)
			return data, true, err
		}
		if errors.Is(err, fs.ErrPermission) {
			return nil, false, fmt.Errorf("cannot read %s: permission denied", path)
		}
		return nil, false, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, false, fmt.Errorf("%s is a directory, not a file", path)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, false, fmt.Errorf("cannot read %s: permission denied", path)
		}
		return nil, false, fmt.Errorf("cannot read %s: %w", path, err)
	}
	return data, false, nil
}

func writeDefault(path string) ([]byte, error) {
	defaults := Default()
	data, err := Marshal(&defaults)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal default config: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("cannot create config directory: %w", err)
	}
	// Atomic write: the config only becomes visible at its final path once
	// fully written and fsynced, so a crash cannot leave a truncated file.
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, fmt.Errorf("cannot create temporary config: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("cannot write default config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("cannot fsync default config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("cannot close default config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return nil, fmt.Errorf("cannot move default config into place: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return nil, fmt.Errorf("cannot fsync config directory: %w", err)
	}
	return data, nil
}

func syncDir(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}

func validateRouting(models model.Config, doc *document) error {
	for task, role := range models.Routing {
		if role != "primary" && role != "auxiliary" {
			return configkit.Invalid("models.routing."+task, "role is not supported (must be primary or auxiliary)")
		}
		if doc.setByFileOrEnvironment(joinPath("models.routing", task)) && len(models.Definitions) > 0 {
			if _, ok := models.Definitions[role]; !ok {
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
	documentProblems := doc.valueProblems()
	problems := slices.Concat(documentProblems, collector.errors(), reportUnknownKeys(doc, input))
	var cfg Config
	problems = append(problems, withoutReportedPaths(decodeProblems(doc, decodeInput(input, &cfg)), documentProblems)...)
	if len(problems) > 0 {
		sortProblems(problems)
		return nil, errors.Join(problems...)
	}
	return &cfg, nil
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
