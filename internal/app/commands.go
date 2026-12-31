package app

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/attachments"
	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/modules/bots"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/devices"
	benchmark "github.com/anggasct/aura/internal/modules/eval/benchmark"
	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/handoff"
	imagegenmod "github.com/anggasct/aura/internal/modules/imagegen"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/mcp"
	mcpserver "github.com/anggasct/aura/internal/modules/mcp/server"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/memory"
	memoryconsolidation "github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/voice"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/nodeclient"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	"github.com/anggasct/aura/internal/platform/appdevice"
	policyapproval "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/clikit"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/durable"
	durableops "github.com/anggasct/aura/internal/platform/durable/ops"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	effectops "github.com/anggasct/aura/internal/platform/effect/ops"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/hooks"
	hooksops "github.com/anggasct/aura/internal/platform/hooks/ops"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	principalops "github.com/anggasct/aura/internal/platform/principal/ops"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	securityops "github.com/anggasct/aura/internal/platform/security/ops"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/anggasct/aura/internal/platform/server"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	storageops "github.com/anggasct/aura/internal/platform/storage/ops"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
	workspaceops "github.com/anggasct/aura/internal/platform/workspace/ops"
)

type GlobalFlags struct {
	ConfigPath  string
	LogLevel    string
	LogFormat   string
	SafeMode    bool
	AstralIPCFD int64
}

func NewUsageError(err error) error {
	return clikit.NewUsageError(err)
}

func IsInterrupted(err error) bool {
	return errors.Is(err, terminal.ErrInterrupted)
}

func IsRestartRequested(err error) bool {
	return errors.Is(err, server.ErrRestartRequested)
}

func SignalCause(sig os.Signal) error {
	return &server.SignalCause{Signal: sig}
}

func NonRestartError(err error) error {
	if err == nil {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var rest []error
		for _, sub := range joined.Unwrap() {
			if subErr := NonRestartError(sub); subErr != nil {
				rest = append(rest, subErr)
			}
		}
		return errors.Join(rest...)
	}
	if errors.Is(err, server.ErrRestartRequested) {
		return nil
	}
	return err
}

func ExitCode(root *cobra.Command, args []string, err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, server.ErrRestartRequested) {
		return server.ExitCodeRestartRequested
	}
	if clikit.IsUsageError(err) || command.IsUsageError(err) {
		return 2
	}
	var ue interface{ UsageError() bool }
	if errors.As(err, &ue) && ue.UsageError() {
		return 2
	}
	var flagged interface{ IsUsageError() bool }
	if errors.As(err, &flagged) && flagged.IsUsageError() {
		return 2
	}
	if IsInterrupted(err) {
		return 128 + int(syscall.SIGINT)
	}
	if code, ok := clikit.ExitCodeOf(err); ok {
		return code
	}
	var coded interface{ ExitCode() int }
	if errors.As(err, &coded) {
		return coded.ExitCode()
	}
	if root != nil {
		if _, _, findErr := root.Find(args); findErr != nil {
			return 2
		}
	}
	return 1
}

func MountCommands(root *cobra.Command, gf *GlobalFlags) {
	if gf == nil {
		gf = &GlobalFlags{}
	}
	mountOperationCommands(root, gf)
}

func loadCommandConfig(cmd *cobra.Command, gf *GlobalFlags) (appconfig.LoadResult, *slog.Logger, error) {
	result, err := appconfig.Load(gf.ConfigPath)
	if err != nil {
		return appconfig.LoadResult{}, nil, err
	}
	level, format := resolveLogging(cmd, result.Config)
	logger, err := logging.New(level, format, cmd.ErrOrStderr())
	if err != nil {
		return appconfig.LoadResult{}, nil, err
	}
	logConfigResult(cmd.Context(), logger, &result)
	return result, logger, nil
}

type registryPersonaChecker struct {
	registry *auraagent.Registry
}

func (c registryPersonaChecker) Exists(personaID string) bool {
	_, ok := c.registry.Lookup(personaID)
	// General is a worker; nothing from outside may be bound to it.
	return ok && personaID != auraagent.GeneralID
}

type turnStoreActivityReader struct {
	turns *turnstore.TurnStore
}

func (r turnStoreActivityReader) PrincipalActivity(ctx context.Context) ([]principal.PrincipalActivity, error) {
	rows, err := r.turns.PrincipalActivity(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]principal.PrincipalActivity, 0, len(rows))
	for i := range rows {
		out = append(out, principal.PrincipalActivity{
			PrincipalID: rows[i].PrincipalID,
			Sessions:    rows[i].Sessions,
			LastActive:  rows[i].LastActive,
		})
	}
	return out, nil
}

func configuredMCPServers(cfg *appconfig.Config) []mcp.ServerConfig {
	if cfg == nil || cfg.MCP == nil {
		return nil
	}
	return cfg.MCP.Servers
}

func OperationCatalogs() []operation.Catalog {
	return operationCatalogs()
}

func operationCatalogs() []operation.Catalog {
	return []operation.Catalog{
		agentops.AgentsCatalog(),
		principalops.APIKeyCatalog(),
		durableops.Catalog(),
		archive.Catalog(),
		mesh.Catalog(),
		attachments.Catalog(),
		auraCatalog(),
		agentops.BindingsCatalog(),
		bots.Catalog(),
		benchmark.Catalog(),
		broadcast.Catalog(),
		browser.Catalog(),
		canvas.Catalog(),
		canvas.ViewsCatalog(),
		commandcenter.Catalog(),
		child.Catalog(),
		configCatalog(),
		constitution.Catalog(),
		constitution.LimitsCatalog(),
		secretsCatalog(),
		delegation.Catalog(),
		desktop.Catalog(),
		devices.Catalog(),
		devices.WebCatalog(),
		devices.SetupCatalog(),
		diagnostics.Catalog(),
		effectops.Catalog(),
		capabilityeval.Catalog(),
		shellexec.Catalog(),
		federation.Catalog(),
		goals.Catalog(),
		smarthome.Catalog(),
		ambient.Catalog(),
		principalops.GrantsCatalog(),
		handoff.Catalog(),
		imagegenmod.Catalog(),
		hooksops.Catalog(),
		codeexec.Catalog(),
		schedule.Catalog(),
		schedule.ReminderCatalog(),
		schedule.AutomationCatalog(),
		knowledge.Catalog(),
		limitation.Catalog(),
		mcp.Catalog(),
		meetings.Catalog(),
		memory.Catalog(),
		model.Catalog(),
		nodeclient.Catalog(),
		nodes.Catalog(),
		principalops.OwnerCatalog(),
		principalops.PairingCatalog(),
		personaeval.Catalog(),
		plan.PlanCatalog(),
		plugin.Catalog(),
		principalops.PrincipalCatalog(),
		privacy.Catalog(),
		proactive.Catalog(),
		profile.Catalog(),
		purchases.Catalog(),
		reviewer.Catalog(),
		halt.SafetyCatalog(),
		securityops.Catalog(),
		selfimprove.Catalog(),
		turnops.Catalog(),
		skills.Catalog(),
		staff.Catalog(),
		storageops.Catalog(),
		storageops.BackupCatalog(),
		estateCatalog(),
		gitsync.Catalog(),
		avatar.Catalog(),
		talk.Catalog(),
		telephony.Catalog(),
		plan.TodoCatalog(),
		usage.Catalog(),
		voice.Catalog(),
		workflow.Catalog(),
		workspaceops.Catalog(),
		workspaceops.ProjectsCatalog(),
	}
}

func operationGroupEnabled(cfg *appconfig.Config, group string) bool {
	switch group {
	case child.GroupName:
		return cfg.Children != nil && cfg.Children.Enabled
	case commandcenter.GroupName:
		return cfg.CommandCenter != nil && cfg.CommandCenter.Enabled
	case goals.GroupName:
		return cfg.Goals.Enabled
	case purchases.GroupName:
		return cfg.Purchases.Enabled
	case ambient.GroupName:
		return cfg.Ambient.Enabled
	case limitation.GroupName, capabilityeval.GroupName:
		return cfg.Limitations == nil || cfg.Limitations.Enabled
	case benchmark.GroupName:
		return cfg.Limitations == nil || (cfg.Limitations.Enabled && cfg.Limitations.Benchmark.Enabled)
	case memory.GroupName:
		return cfg.Memory.Enabled
	case plan.PlanGroupName, plan.TodoGroupName:
		return cfg.Plan.Enabled
	case profile.GroupName:
		return cfg.Profile != nil && cfg.Profile.Enabled
	case skills.GroupName:
		return cfg.Skills != nil && cfg.Skills.Enabled
	case staff.GroupName:
		return cfg.Staff != nil && cfg.Staff.Enabled && cfg.Children != nil && cfg.Children.Enabled
	}
	return true
}

func planCapabilityDigestFunc(report capability.Report) func() string {
	active := slices.Clone(report.Active())
	slices.Sort(active)
	digest := string(report.Profile()) + ":" + strings.Join(active, ",")
	return func() string { return digest }
}

func planPolicyVersionFunc(policy *security.Policy) func(ctx context.Context) string {
	return func(ctx context.Context) string {
		if policy == nil {
			return "builtin-tools-v1"
		}
		if st, err := policy.Status(ctx); err == nil {
			return "builtin-tools-v1:" + string(st.ApprovalMode) + ":" + string(st.SandboxMode)
		}
		return "builtin-tools-v1:unavailable"
	}
}

func enabledOperationCatalogs(cfg *appconfig.Config) []operation.Catalog {
	catalogs := operationCatalogs()
	out := make([]operation.Catalog, 0, len(catalogs))
	for _, catalog := range catalogs {
		if !operationGroupEnabled(cfg, catalog.Group.Name) {
			continue
		}
		if catalog.Group.Name == turnops.GroupName && !cfg.Replay.Enabled {
			filtered := make([]operation.Descriptor, 0, len(catalog.Descriptors))
			for i := range catalog.Descriptors {
				switch catalog.Descriptors[i].ID {
				case turnops.OperationFork, turnops.OperationReplay, turnops.OperationTranscript, turnops.OperationExport:
					continue
				default:
					filtered = append(filtered, catalog.Descriptors[i])
				}
			}
			catalog.Descriptors = filtered
		}
		out = append(out, catalog)
	}
	return out
}

func operationToolNames() []string {
	names := []string{tools.OperationSearchToolName}
	for _, catalog := range operationCatalogs() {
		for i := range catalog.Descriptors {
			if catalog.Descriptors[i].GeneratesTool() {
				names = append(names, operation.ToolName(catalog.Descriptors[i].ID))
			}
		}
	}
	slices.Sort(names)
	return names
}

func IsOperationCommand(cmd *cobra.Command) bool {
	return cmd != nil && cmd.Annotations[operation.AnnotationOperation] != ""
}

func mountOperationCommands(root *cobra.Command, gf *GlobalFlags) {
	catalogs := operationCatalogs()
	commands, err := operation.Commands(catalogs, operationOpener(gf))
	if err != nil {
		root.AddCommand(operation.RefusedCommands(catalogs, err)...)
		return
	}
	root.AddCommand(commands...)
}

func commandParts(needs []string) []Part {
	parts := make([]Part, 0, len(needs))
	for _, need := range needs {
		parts = append(parts, Part(need))
	}
	return parts
}

func operationOpener(gf *GlobalFlags) operation.Opener {
	return func(cmd *cobra.Command, descriptor *operation.Descriptor, run func(ctx context.Context, invoker operation.Invoker) error) error {
		switch descriptor.ID {
		case "aura.server":
			return RunServer(cmd, gf)
		case "aura.chat":
			plain, _ := cmd.Flags().GetBool("plain")
			sessionID, _ := cmd.Flags().GetString("session")
			persona, _ := cmd.Flags().GetString("persona")
			projectRef, _ := cmd.Flags().GetString("project")
			return RunChat(cmd, gf, ChatCommandFlags{Plain: plain, SessionID: sessionID, Persona: persona, Project: projectRef})
		case "aura.status":
			asJSON, _ := cmd.Flags().GetBool("json")
			offline, _ := cmd.Flags().GetBool("offline")
			probe, _ := cmd.Flags().GetString("probe")
			return RunStatus(cmd, gf, StatusCommandFlags{AsJSON: asJSON, Offline: offline, Probe: probe})
		case "aura.doctor":
			checkID, _ := cmd.Flags().GetString("check")
			asJSON, _ := cmd.Flags().GetBool("json")
			return RunDoctor(cmd, gf, DoctorCommandFlags{CheckID: checkID, AsJSON: asJSON})
		case "aura.version":
			if asJSON, _ := cmd.Flags().GetBool("json"); !asJSON {
				return writeVersionText(cmd)
			}
			invoker, err := operation.NewOfflineInvoker([]operation.Catalog{auraCatalog()}, auraBindings(nil, nil, capability.Report{}, nil))
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		case "aura.update":
			return runUpdateCommand(cmd, gf)
		case "aura.stop":
			reason, _ := cmd.Flags().GetString("reason")
			return runAuraStopCommand(cmd, gf, reason)
		case "aura.resume":
			return runAuraResumeCommand(cmd, gf)
		case "config.schema":
			return ConfigSchema(cmd.OutOrStdout())
		case "config.init":
			configPath := ""
			if gf != nil {
				configPath = gf.ConfigPath
			}
			invoker, err := operation.NewOfflineInvoker([]operation.Catalog{configCatalog()}, configBindings(nil, configPath, capability.Report{}))
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		case "config.check":
			if asJSON, _ := cmd.Flags().GetBool("json"); !asJSON {
				return ConfigCheck(cmd, gf)
			}
			configPath := ""
			if gf != nil {
				configPath = gf.ConfigPath
			}
			loaded, err := appconfig.Load(configPath)
			if err != nil {
				return err
			}
			invoker, err := operation.NewOfflineInvoker([]operation.Catalog{configCatalog()}, configBindings(loaded.Config, loaded.Path, loaded.CapabilityReport))
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		case "config.inspect", "config.export", "config.rollback":
			configPath := ""
			if gf != nil {
				configPath = gf.ConfigPath
			}
			loaded, err := appconfig.Load(configPath)
			if err != nil {
				return err
			}
			invoker, err := operation.NewOfflineInvoker([]operation.Catalog{configCatalog()}, configBindings(loaded.Config, loaded.Path, loaded.CapabilityReport))
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		case "secrets.rotate-kek":
			configPath := ""
			if gf != nil {
				configPath = gf.ConfigPath
			}
			loaded, err := appconfig.Load(configPath)
			if err != nil {
				return err
			}
			invoker, err := operation.NewOfflineInvoker([]operation.Catalog{secretsCatalog()}, secretsBindings(loaded.Config, loaded.Path, nil))
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		case "storage.upgrade", "storage.verify", "storage.restore", "backup.list", "backup.verify", "backup.restore":
			result, logger, err := loadCommandConfig(cmd, gf)
			if err != nil {
				return err
			}
			storageOps := storageops.NewOperations(&storageops.OperationDeps{
				Logger:      logger,
				Config:      &result.Config.Storage,
				ConfigPath:  result.Path,
				AuraVersion: version,
				Migrations:  Migrations(),
			})
			invoker, err := operation.NewOfflineInvoker(
				[]operation.Catalog{storageops.Catalog(), storageops.BackupCatalog()},
				slices.Concat(storageOps.Bindings(), storageOps.BackupBindings()),
			)
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		case operationEstateOpen:
			result, logger, err := loadCommandConfig(cmd, gf)
			if err != nil {
				return err
			}
			invoker, err := operation.NewOfflineInvoker([]operation.Catalog{estateCatalog()}, estateBindings(result.Config, logger))
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		case "archive.verify":
			result, logger, err := loadCommandConfig(cmd, gf)
			if err != nil {
				return err
			}
			_, artifactRoot, _, err := storage.ResolvePaths(&result.Config.Storage)
			if err != nil {
				return err
			}
			archiveOps, err := archive.NewOfflineVerifyOperations(&result.Config.Archive, artifactRoot, logger)
			if err != nil {
				return err
			}
			invoker, err := operation.NewOfflineInvoker([]operation.Catalog{archive.Catalog()}, archiveOps.Bindings())
			if err != nil {
				return err
			}
			return run(cmd.Context(), invoker)
		}
		result, err := appconfig.Load(gf.ConfigPath)
		if err != nil {
			return err
		}
		if !gf.SafeMode && os.Getenv("AURA_SAFE_MODE") != "1" {
			overlayCleanup := applyReadOnlyConfigOverlay(cmd.Context(), &result)
			defer overlayCleanup()
		}
		input := &commandInput{result: &result, parts: commandParts(descriptor.Needs)}
		if descriptor.ID == "persona.eval" {
			if behavior, err := cmd.Flags().GetBool("behavior"); err == nil && behavior && !slices.Contains(input.parts, PartModels) {
				if args := cmd.Flags().Args(); len(args) > 0 {
					if reg, regErr := buildAgentRegistry(result.Config); regErr == nil {
						if def, ok := reg.Lookup(args[0]); ok && def.EvalBehavior != nil {
							input.parts = append(input.parts, PartModels)
						}
					}
				}
			}
		}
		if descriptor.ID == turnops.OperationCompact && result.Config.Context != nil && result.Config.Context.Enabled && !slices.Contains(input.parts, PartModels) {
			input.parts = append(input.parts, PartModels)
		}
		if descriptor.ID == "profile.consolidate" && !slices.Contains(input.parts, PartModels) {
			if detOnly, flagErr := cmd.Flags().GetBool("deterministic-only"); flagErr != nil || !detOnly {
				input.parts = append(input.parts, PartModels)
			}
		}
		if descriptor.ID == "goals.check" && !slices.Contains(input.parts, PartModels) {
			if detOnly, flagErr := cmd.Flags().GetBool("deterministic-only"); flagErr != nil || !detOnly {
				input.parts = append(input.parts, PartModels)
			}
		}
		if descriptor.ID == "archive.rebuild-indices" {
			if result.Config.Memory.Enabled && !slices.Contains(input.parts, PartMemory) {
				input.parts = append(input.parts, PartMemory)
			}
			if result.Config.Profile != nil && result.Config.Profile.Enabled && !slices.Contains(input.parts, PartProfile) {
				input.parts = append(input.parts, PartProfile)
			}
			if !slices.Contains(input.parts, PartKnowledge) {
				input.parts = append(input.parts, PartKnowledge)
			}
		}
		if strings.HasPrefix(descriptor.ID, goals.GroupName+".") && !operationGroupEnabled(result.Config, goals.GroupName) {
			return errors.New("goals are not enabled")
		}
		if strings.HasPrefix(descriptor.ID, child.GroupName+".") && !operationGroupEnabled(result.Config, child.GroupName) {
			return errors.New("subagent runner is not enabled")
		}
		if slices.Contains(input.parts, PartProfile) && (result.Config.Profile == nil || !result.Config.Profile.Enabled) {
			return errors.New("user profiling is not enabled")
		}
		return withApp(cmd, input, func(ctx context.Context, app *App) error {
			registry, err := app.commandOperations(ctx)
			if err != nil {
				return err
			}
			return run(ctx, registry)
		})
	}
}

type principalOpsExtra struct {
	botsSvc    *bots.Service
	onApproved func(ctx context.Context, req *principal.PairingRequest)
}

func buildPrincipalOperations(
	cfg *appconfig.Config,
	db *sql.DB,
	logger *slog.Logger,
	turns *turnstore.TurnStore,
	registry *auraagent.Registry,
	liveRuns principal.LiveRunCanceller,
	artifactRoot string,
	extra ...*principalOpsExtra,
) (*principalops.Operations, error) {
	owners, err := ownerResolver(cfg)
	if err != nil {
		return nil, err
	}
	pairings, err := principal.NewPairingStore(db, turns)
	if err != nil {
		return nil, err
	}
	erasers, err := erasureParticipants(db)
	if err != nil {
		return nil, err
	}
	rekeyers, err := rekeyParticipants(db)
	if err != nil {
		return nil, err
	}
	var botsSvc *bots.Service
	var onApproved func(ctx context.Context, req *principal.PairingRequest)
	if len(extra) > 0 && extra[0] != nil {
		botsSvc = extra[0].botsSvc
		onApproved = extra[0].onApproved
	}
	blockVisitor := func(ctx context.Context, scope, principalID, blockedBy string) error {
		if botsSvc != nil {
			return botsSvc.Block(ctx, scope, principalID, blockedBy)
		}
		mod, mErr := buildBotsModule(ctx, cfg, db, nil, nil, nil, logger, nil, nil)
		if mErr != nil {
			return mErr
		}
		return mod.Service().Block(ctx, scope, principalID, blockedBy)
	}
	return principalops.NewOperations(&principalops.OperationDeps{
		Logger:   logger,
		DB:       db,
		Owners:   owners,
		Actions:  turnstore.NewOwnerActionRecorder(db),
		Personas: registryPersonaChecker{registry: registry},
		PersonaNotFound: func(personaID string) error {
			return operation.ModuleFailure[auraagent.ErrorCode](fault.New(auraagent.ErrorCodeNotFound, "agent "+personaID+" is not registered"))
		},
		Activity:    turnStoreActivityReader{turns: turns},
		Allowlisted: allowlistedPrincipals(cfg, owners),
		Pairings:    pairings,
		LiveRuns:    liveRuns,
		Erasers:     erasers,
		Rekeyers:    rekeyers,
		RekeyMoves: func(osUser string) ([]principal.OwnerMove, error) {
			return ownerRekeyMoves(cfg, osUser)
		},
		ArtifactRoot:      artifactRoot,
		CollectBlobs:      collectErasedBlobs,
		BlockVisitor:      blockVisitor,
		OnPairingApproved: onApproved,
	})
}

func (a *App) commandOperations(ctx context.Context) (*operation.Registry, error) {
	cfg := a.result.Config
	jobs, err := schedule.NewSQLiteStore(a.db)
	if err != nil {
		return nil, err
	}
	ownerTZ := ""
	if cfg != nil && cfg.Owner != nil {
		ownerTZ = cfg.Owner.Timezone
	}
	service, err := schedule.NewServiceWithTimezone(jobs, schedule.TimezoneFunc(func() string { return ownerTZ }), cfg.Scheduler.DefaultTimezone)
	if err != nil {
		return nil, err
	}
	broadcastStoreForSchedule, err := broadcast.NewSQLiteStore(a.db)
	if err != nil {
		return nil, err
	}
	knowledgeOperations := knowledge.UnavailableOperations()
	if a.knowledge != nil {
		knowledgeOperations, err = knowledge.NewOperations(&knowledge.OperationDeps{Service: a.knowledge, Logger: a.logger})
		if err != nil {
			return nil, err
		}
	}
	limitationStore, err := limitation.NewSQLiteStore(a.db, nil)
	if err != nil {
		return nil, err
	}
	capabilityEvalStore, err := capabilityeval.NewSQLiteStore(a.db, nil)
	if err != nil {
		return nil, err
	}
	benchmarkStore, err := benchmark.NewSQLiteStore(a.db, nil)
	if err != nil {
		return nil, err
	}
	secretVault := resolvedAllSecrets(cfg)
	limitationOperations, err := limitation.NewOperations(&limitation.OperationDeps{
		Store:    limitationStore,
		Config:   cfg.Limitations,
		Vault:    secretVault,
		Logger:   a.logger,
		Promoter: &limitationEvalPromoter{store: capabilityEvalStore, vault: secretVault},
	})
	if err != nil {
		return nil, err
	}
	priceReg, err := openPriceRegistry(ctx, a.logger, cfg, a.result.Path)
	if err != nil {
		return nil, err
	}
	usageLedger, err := usage.NewTurnLedger(
		&cfg.Usage, cfg.Access, a.db, priceReg, a.logger,
		usage.WithLocation(ownerLocation(cfg)),
		usage.WithReviewerPoolCaps(cfg.Reviewer.Budget.DailyCapMicros, cfg.Reviewer.Budget.MonthlyCapMicros),
	)
	if err != nil {
		return nil, err
	}
	cliBudgeted := newBudgetedModelSource(modelSourceOrNil(a.models), usageLedger, staticModelConfigFunc(cfg), &usage.Attribution{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolChat,
	}, a.logger)
	operations, err := schedule.NewOperations(&schedule.OperationDeps{
		Config:       cfg.Scheduler,
		Store:        jobs,
		Service:      service,
		Starter:      a.runtime,
		Timezone:     schedule.TimezoneFunc(func() string { return ownerTZ }),
		Draft:        &modelDraftCompleter{models: cliBudgeted, cfg: cfg},
		Vault:        appconfig.BuildSecretVault(cfg),
		SecretSource: &strictSecretSource{cfg: cfg},
		Privacy:      &ownerNotifier{cfg: cfg, db: a.db, sessions: turnstore.NewSessionService(a.db)},
		WorkflowChecker: func(ctx context.Context, id string) error {
			return checkScheduledWorkflow(ctx, cfg, a.db, id)
		},
		Routines:   newCLIWorkflowRoutinePort(a.db, a.interpreter),
		WebTools:   webToolsOfPersona(func() (*auraagent.Registry, error) { return buildAgentRegistry(cfg) }),
		Owner:      &cfg.Broadcast,
		TriggerPin: &skillsScriptSource{engine: a.skillsEngine, cfg: cfg, db: a.db, logger: a.logger},
		RunOutputs: &cronRunOutputReader{broadcasts: broadcastStoreForSchedule, sessions: turnstore.NewSessionService(a.db)},
	})
	if err != nil {
		return nil, err
	}
	memoryOperations := memory.UnavailableOperations()
	if a.memory != nil {
		consModels := cliBudgeted
		if consModels != nil {
			consModels = consModels.WithAttribution(&usage.Attribution{
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolConsolidation,
			})
		}
		consSvc, cerr := buildMemoryConsolidation(cfg, nil, a.db, consModels, usageLedger, secretVault, nil, a.logger)
		if cerr != nil {
			return nil, cerr
		}
		consOps, oerr := memoryconsolidation.NewOperations(&memoryconsolidation.OperationDeps{Service: consSvc})
		if oerr != nil {
			return nil, oerr
		}
		memoryOperations, err = memory.NewOperations(&memory.OperationDeps{
			Service:       a.memory,
			Consolidation: consOps,
			Logger:        a.logger,
		})
		if err != nil {
			return nil, err
		}
	}
	profileOperations := profile.UnavailableOperations()
	if a.profile != nil {
		var scopes profile.RecallScopes
		if reg, regErr := buildAgentRegistry(cfg); regErr == nil {
			scopes = reg
		}
		var consolidator *profile.Consolidator
		if pStore, storeErr := profile.NewSQLiteStore(a.db); storeErr == nil {
			var episodes profile.EpisodeReader
			if mStore, mErr := memory.NewSQLiteStore(a.db, turnstore.NewSessionService(a.db)); mErr == nil {
				episodes = memoryStoreEpisodeAdapter{store: mStore}
			}
			profCfg := profile.Default()
			if cfg.Profile != nil {
				profCfg = *cfg.Profile
			}
			var consCaller profile.ConsolidationCaller
			if cliBudgeted != nil {
				resolved, ok, resolveErr := profile.ResolveConsolidationCaller(ctx, cfg.Models, cfg.ModelRoutes, cliBudgeted)
				if resolveErr != nil {
					a.logger.WarnContext(ctx, "profile consolidation model unavailable", "component", "profile", "error", resolveErr)
				} else if ok {
					consCaller = resolved
				}
			}
			consolidator, err = profile.NewConsolidator(&profile.ConsolidatorDeps{
				Config:   profCfg,
				Store:    pStore,
				Service:  a.profile,
				Episodes: episodes,
				Budget:   usageLedger,
				Caller:   consCaller,
				Scanner:  secretVault,
				Logger:   a.logger,
			})
			if err != nil {
				return nil, err
			}
		}
		profileOperations, err = profile.NewOperations(&profile.OperationDeps{Service: a.profile, Scopes: scopes, Consolidator: consolidator})
		if err != nil {
			return nil, err
		}
	}
	effects, err := newChannelEffects(a.db, a.logger)
	if err != nil {
		return nil, err
	}
	lookup, err := toolbroker.New(&toolbroker.Options{Effects: effects})
	if err != nil {
		return nil, err
	}
	unavailableTool := func(context.Context, *toolbroker.ToolRequest, policyapproval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "tool is not available on the CLI")
	}
	workflowDefs := workflow.ToolDefinitions()
	for i := range workflowDefs {
		d := workflowDefs[i]
		rule := toolbroker.DefaultRule(&d)
		if err := lookup.RegisterTool(&d, unavailableTool, &rule); err != nil {
			return nil, err
		}
	}
	reconcilers, err := buildEffectReconcilersWithFederation(a.db, effects.Journal(), nil, cfg.Federation, a.logger)
	if err != nil {
		return nil, err
	}
	durableRT, err := durablesqlite.New(&durablesqlite.Options{
		DB:     a.db,
		Logger: a.logger,
		Clock:  durable.RealClock(),
	})
	if err != nil {
		return nil, err
	}
	approvalStanding := &durableStandingGrantAdapter{
		recorder: principal.NewStandingGrantRecorder(principal.NewStandingGrantStore(a.db), turnstore.NewOwnerActionRecorder(a.db)),
	}
	approvalScoped := &durableScopedGrantAdapter{
		store: shellexec.NewAllowStore(a.db),
		now:   durable.RealClock().Now,
	}
	approvalCardsStore := durablesqlite.NewApprovalCardStore(a.db)
	cliDataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	var appIdentity *appdevice.ServerIdentity
	if cfg.Channels.App.Enabled {
		appIdentity, err = appdevice.LoadOrCreateIdentity(cliDataRoot)
		if err != nil {
			return nil, err
		}
	} else if _, statErr := os.Stat(filepath.Join(cliDataRoot, appdevice.IdentityFileName)); statErr == nil {
		appIdentity, err = appdevice.LoadOrCreateIdentity(cliDataRoot)
		if err != nil {
			return nil, err
		}
	}
	cfgControlStore, err := configcontrol.NewStore(a.db, configcontrol.StoreOptions{})
	if err != nil {
		return nil, err
	}
	appStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:                 a.db,
		Identity:           appIdentity,
		ApprovalCards:      approvalCardsStore,
		MaxDevices:         cfg.Channels.App.MaxDevices,
		PairingCodeTTL:     time.Duration(cfg.Channels.App.PairingCodeTTL),
		PairingRequestTTL:  time.Duration(cfg.Channels.App.PairingRequestTTL),
		DeviceIdleExpiry:   time.Duration(cfg.Channels.App.DeviceIdleExpiry),
		TokenRotationGrace: time.Duration(cfg.Channels.App.TokenRotationGrace),
		CountOwnerPasskeys: cfgControlStore.CountOwnerWebAuthnCredentials,
	})
	approvalSettlement := &compositeApprovalSettlementHook{
		appDevice: appStore,
	}
	approvalResolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             a.db,
		Runtime:        durableRT,
		Clock:          durable.RealClock(),
		StandingGrants: approvalStanding,
		ScopedGrants:   approvalScoped,
		UnlockVerifier: appStore,
		SettlementHook: approvalSettlement,
	})
	approvalOperations, err := durableops.NewOperations(&durableops.OperationDeps{
		Store:    approvalCardsStore,
		Resolver: approvalResolver,
	})
	if err != nil {
		return nil, err
	}
	devicesMod, err := devices.New(&devices.ModuleDeps{
		Store:                  appStore,
		ConfigStore:            cfgControlStore,
		Identity:               appIdentity,
		DataRoot:               cliDataRoot,
		BootstrapListenAddress: resolveBootstrapListenAddress(cfg),
		ApprovalCards:          approvalCardsStore,
		ApprovalResolver:       approvalResolver,
		Status:                 buildAppDevicesStatus(&cfg.Channels.App),
	})
	if err != nil {
		return nil, err
	}
	nodeSecrets := slices.Concat(configuredToolSecrets(cfg.Tools), emailAccountSecrets(cfg), activePluginSecrets(ctx, cfg, a.db))
	nodesMod, err := buildNodesModule(&nodesModuleWiring{
		cfg:           cfg.Nodes,
		db:            a.db,
		devices:       appStore,
		identity:      appIdentity,
		approvalCards: approvalCardsStore,
		secrets:       func() []string { return nodeSecrets },
		logger:        a.logger,
	})
	if err != nil {
		return nil, err
	}
	approvalSettlement.BindNodes(nodesMod.Service().Store())
	desktopMod, err := desktop.New(&desktop.Deps{
		Config:        cfg.Desktop,
		DB:            a.db,
		NodeBackend:   newRemoteNodeDesktopBackend(nodesMod.Service(), time.Duration(cfg.Desktop.LiveNode.CommandTimeout), nil),
		NodeInspector: &appDesktopNodeInspector{devices: appStore, nodesSvc: nodesMod.Service()},
		NodeDirectory: &appDesktopNodeDirectory{devices: appStore, nodesSvc: nodesMod.Service()},
		RemoteAbort:   &appRemoteAbortBroadcaster{nodesSvc: nodesMod.Service()},
		ApprovalCards: approvalCardsStore,
		SecretSource:  &strictSecretSource{cfg: cfg},
		VaultResolver: desktopVaultResolver{},
		TaintRecorder: &appTalkTaintRecorder{
			sessions: turnstore.NewSessionService(a.db),
			events:   turnstore.NewEventStore(a.db),
		},
		SkillStager: &appDesktopSkillDraftStager{
			engine:       a.skillsEngine,
			root:         a.skillsRoot,
			secretSource: &strictSecretSource{cfg: cfg},
		},
		Logger: a.logger,
	})
	if err != nil {
		return nil, err
	}
	approvalSettlement.BindDesktop(desktopMod.Service())
	effectOperations, err := effectops.NewOperations(&effectops.OperationDeps{
		Journal:     effects.Journal(),
		Executor:    effects,
		Reconcilers: reconcilers,
	})
	if err != nil {
		return nil, err
	}
	workflowStore, err := workflow.NewStore(a.db, a.turns)
	if err != nil {
		return nil, err
	}
	workflowOperations, err := workflow.NewOperations(&workflow.OperationDeps{
		Store:          workflowStore,
		Interpreter:    a.interpreter,
		DefinitionsDir: workflowDefinitionsDir(cfg),
		ValidationDeps: func() (*workflow.ValidationDeps, error) {
			return workflowValidationDepsWithPlugins(ctx, &workflowToolsSource{cfg: cfg, db: a.db})
		},
		Secrets: slices.Concat(configuredToolSecrets(cfg.Tools), emailAccountSecrets(cfg), activePluginSecrets(ctx, cfg, a.db)),
	})
	if err != nil {
		return nil, err
	}
	_, artifactRoot, _, err := storage.ResolvePaths(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	confirmer, err := operationConfirmer(cfg)
	if err != nil {
		return nil, err
	}
	broadcastStore, err := broadcast.NewSQLiteStore(a.db)
	if err != nil {
		return nil, err
	}
	broadcaster, err := newCLIBroadcaster(cfg, broadcastStore, a.runtime)
	if err != nil {
		return nil, err
	}
	broadcastOperations, err := broadcast.NewOperations(&broadcast.OperationDeps{
		Config:      cfg.Broadcast,
		Store:       broadcastStore,
		Broadcaster: broadcaster,
		Runtime:     a.runtime,
		Effects: func() (broadcast.EffectReconciler, error) {
			executor, err := newChannelEffects(a.db, a.logger)
			if err != nil {
				return nil, err
			}
			return &broadcastEffectReconciler{executor: executor}, nil
		},
		EffectProviders: func() (map[string]effect.Provider, error) {
			return broadcastEffectProviders(cfg, a.db, a.logger)
		},
		Logger: a.logger,
	})
	if err != nil {
		return nil, err
	}
	handoffStore, err := handoff.NewSQLiteStore(a.db)
	if err != nil {
		return nil, err
	}
	agentRegistry, err := buildAgentRegistry(cfg)
	if err != nil {
		return nil, err
	}
	if err := restoreSelfImproveOverlays(ctx, a.db, cfg, agentRegistry, a.logger); err != nil {
		return nil, err
	}
	handoffDeps := handoffOperationDeps(cfg, a.db, handoffStore, agentRegistry, a.logger)
	handoffOperations, err := handoff.NewOperations(&handoffDeps)
	if err != nil {
		return nil, err
	}
	childOperations := child.UnavailableOperations()
	commandCenterOperations := commandcenter.UnavailableOperations()
	staffOperations := staff.UnavailableOperations()
	if operationGroupEnabled(cfg, commandcenter.GroupName) {
		ccStore, err := commandcenter.NewSQLiteStore(a.db)
		if err != nil {
			return nil, err
		}
		cliChildStore, err := child.NewSQLiteStore(a.db)
		if err != nil {
			return nil, err
		}
		var cliChildCanceller child.Canceller
		if a.runtime != nil {
			cliChildCanceller, err = child.NewDurableCanceller(a.runtime)
			if err != nil {
				return nil, err
			}
		}
		ccMgr, err := commandcenter.NewManager(&commandcenter.ManagerDeps{
			Config:                 cfg.CommandCenter,
			Store:                  ccStore,
			Launcher:               &childCommandCenterLauncher{childStore: cliChildStore, canceller: cliChildCanceller},
			ClarificationCanceller: newCommandCenterClarificationCanceller(a.db, a.runtime),
			Vault:                  resolvedAllSecrets(cfg),
			Logger:                 a.logger,
		})
		if err != nil {
			return nil, err
		}
		commandCenterOperations = commandcenter.NewOperations(ccMgr)
	}
	if operationGroupEnabled(cfg, child.GroupName) {
		childStore, err := child.NewSQLiteStore(a.db)
		if err != nil {
			return nil, err
		}
		childRegistry, err := child.NewStoreRegistry(childStore, turnstore.NewSessionService(a.db))
		if err != nil {
			return nil, err
		}
		var childRuns child.Canceller
		if a.runtime != nil {
			childRuns, err = child.NewDurableCanceller(a.runtime)
			if err != nil {
				return nil, err
			}
		}
		var cliCheckpoints *workspace.CheckpointManager
		var cliTracker *workspace.Tracker
		if cfg.Tools != nil {
			cliTracker = workspace.NewTracker("", workspace.NewTaintStore(a.db), cfg.Tools.WorkspaceTaintScanEntries, nil, a.logger)
			if cfg.Tools.Checkpoints.Enabled {
				if dataRoot, dErr := storage.ResolveDataRoot(&cfg.Storage); dErr == nil && strings.TrimSpace(dataRoot) != "" {
					if chkMgr, chkErr := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
						DB:                  a.db,
						DataRoot:            dataRoot,
						Config:              cfg.Tools.Checkpoints,
						Tracker:             cliTracker,
						LatestEventSequence: turnstore.NewEventStore(a.db).LastSequence,
						Logger:              a.logger,
					}); chkErr == nil {
						cliCheckpoints = chkMgr
					}
				}
			}
		}
		cliPrivacy := staffPrivacyResolver{cfg: cfg, registry: agentRegistry}
		var cliMergeGuard child.MergeGuard
		var staffSvc *staff.Service
		if operationGroupEnabled(cfg, staff.GroupName) {
			staffStore, err := staff.NewSQLiteStore(a.db)
			if err != nil {
				return nil, err
			}
			staffCatalog := staffSpecialistCatalog{
				registry:     agentRegistry,
				toolResolver: childAgentToolResolver{registry: agentRegistry},
			}
			var staffSignals staff.SignalSender
			if a.runtime != nil {
				staffSignals = staffSignalSender{runtime: a.runtime}
			}
			staffBackend := &staffDelegationBackend{
				childStore:  childStore,
				canceller:   childRuns,
				taintReader: turnstore.NewTaintReader(a.db),
				vault:       resolvedAllSecrets(cfg),
				cfg:         cfg.Children,
				staffCfg:    cfg.Staff,
			}
			clarSvc, err := staff.NewClarificationService(&staff.ClarificationServiceDeps{
				Store:   staffStore,
				Backend: staffBackend,
				Signals: staffSignals,
				Secrets: staticVaultSecretSource{vault: resolvedAllSecrets(cfg)},
				Config:  cfg.Staff,
			})
			if err != nil {
				return nil, err
			}
			cliLedger, err := usage.NewLedger(a.db, &usage.LedgerOptions{Currency: cfg.Usage.Currency})
			if err != nil {
				return nil, err
			}
			staffSvc, err = staff.NewService(&staff.ServiceDeps{
				Config:      cfg.Staff,
				Catalog:     staffCatalog,
				Backend:     staffBackend,
				Store:       staffStore,
				Privacy:     cliPrivacy,
				UsageCaps:   staffUsageGroupCapAdapter{ledger: cliLedger},
				Approvals:   staffApprovalInspector{store: durablesqlite.NewApprovalCardStore(a.db)},
				TaintReader: turnstore.NewTaintReader(a.db),
				Secrets:     staticVaultSecretSource{vault: resolvedAllSecrets(cfg)},
			})
			if err != nil {
				return nil, err
			}
			cliMergeGuard = staffSvc
			staffOperations = staff.NewOperations(staffSvc, clarSvc)
		}
		childOperations, err = child.NewOperations(&child.OperationDeps{
			Store:               childStore,
			Harvests:            childStore,
			Sessions:            turnstore.NewSessionService(a.db),
			Registry:            childRegistry,
			Runs:                childRuns,
			Checkpoints:         cliCheckpoints,
			Tracker:             cliTracker,
			Vault:               resolvedAllSecrets(cfg),
			MergeGuard:          cliMergeGuard,
			PrivacyGuard:        cliPrivacy,
			LatestEventSequence: turnstore.NewEventStore(a.db).LastSequence,
			Logger:              a.logger,
		})
		if err != nil {
			return nil, err
		}
	}
	mcpRegistry, err := mcp.NewSQLiteTrustRegistry(a.db)
	if err != nil {
		return nil, err
	}
	var mcpRegistryRef *operation.Registry
	mcpOperations, err := mcp.NewOperations(&mcp.OperationDeps{
		Servers:  configuredMCPServers(cfg),
		Registry: mcpRegistry,
		Serve:    newMCPServeHandler(cfg, &mcpRegistryRef, a.logger),
	})
	if err != nil {
		return nil, err
	}
	registryClient, err := buildRegistryClient(cfg)
	if err != nil {
		return nil, err
	}
	pluginOperations := plugin.UnavailableOperations()
	if a.plugins != nil {
		pluginOperations, err = plugin.NewOperations(&plugin.OperationDeps{
			Service:           a.plugins,
			Audit:             &pluginAuditAdapter{db: a.db},
			Registry:          registryClient,
			HotReloadDisabled: !plugin.EffectiveHotReload(cfg.Plugins).Enabled,
		})
		if err != nil {
			return nil, err
		}
	}
	skillsOperations := skills.UnavailableOperations()
	if a.skillsEngine != nil {
		skillsOperations, err = skills.NewOperations(&skills.OperationDeps{
			Engine:       a.skillsEngine,
			DefaultRoot:  a.skillsRoot,
			SecretSource: staticSecretSource{screen: secretVault},
			Registry:     registryClient,
		})
		if err != nil {
			return nil, err
		}
	}
	workspaceOperations := workspaceops.NewOperations(workspace.NewTaintStore(a.db))
	cliProjectDataRoot, _ := storage.ResolveDataRoot(&cfg.Storage)
	cliProjectStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              a.db,
		StorageDataRoot: cliProjectDataRoot,
		SecretScreen:    secretVault,
	})
	if err != nil {
		return nil, err
	}
	projectsOperations, err := workspaceops.NewProjectsOperations(&workspaceops.ProjectsOperationsDeps{
		Store: cliProjectStore,
	})
	if err != nil {
		return nil, err
	}
	diagnosticsStore, err := diagnostics.NewStore(a.db, &diagnostics.StoreOptions{Config: &cfg.Diagnostics})
	if err != nil {
		return nil, err
	}
	diagnosticsOperations, err := diagnostics.NewOperations(&diagnostics.OperationDeps{
		Store:         diagnosticsStore,
		SentryEnabled: func() bool { return !cfg.Diagnostics.SentryDSNRef.IsZero() },
	})
	if err != nil {
		return nil, err
	}
	agentOperations, err := agentops.NewOperations(&agentops.OperationDeps{
		Registry:           agentRegistry,
		Accounts:           channelAccounts(&cfg.Channels),
		Bindings:           cfg.Bindings,
		ActiveCapabilities: a.result.CapabilityReport.Active(),
		ToolDefinitions:    appconfig.BuiltinToolDefinitions(),
	})
	if err != nil {
		return nil, err
	}
	modelOperations, err := model.NewOperations(&model.OperationDeps{
		Models: cfg.Models,
		Routes: cfg.ModelRoutes,
		DB:     a.db,
	})
	if err != nil {
		return nil, err
	}
	privacyOperations, err := privacy.NewOperations(&privacy.OperationDeps{
		Config:       cfg.Privacy,
		Models:       cfg.Models,
		Routes:       cfg.ModelRoutes,
		Personas:     privacyPersonaModes(cfg.Agents),
		SecretSource: &strictSecretSource{cfg: cfg},
	})
	if err != nil {
		return nil, err
	}
	usageOperations, err := usage.NewOperations(&usage.OperationDeps{
		Logger:       a.logger,
		Ledger:       usageLedger,
		Prices:       priceReg,
		IsLocalModel: isLocalModelResolver(nil, cfg),
	})
	if err != nil {
		return nil, err
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	syncOperations := gitsync.NewOperations(&gitsync.OperationDeps{
		Config:   cfg.Sync,
		DataRoot: dataRoot,
	})
	interpreterOperations := buildCLIInterpreterOperations(a.result.CapabilityReport, dataRoot, a.logger)
	browserOperations := buildCLIBrowserOperations(cfg, a.result.CapabilityReport, dataRoot, a.logger)
	evalStore, err := personaeval.NewSQLiteStore(a.db)
	if err != nil {
		return nil, err
	}
	evalDeps := &personaeval.ServiceDeps{
		Store:    evalStore,
		Capturer: newPersonaCapturer(cfg).capture,
		Catalog:  appconfig.BuiltinToolDefinitions(),
	}
	if a.models != nil {
		models, err := routedBehaviorModels(cfg, a.models)
		if err != nil {
			return nil, err
		}
		models.ledger = usageLedger
		models.logger = a.logger
		models.judgeModels = budgetedSourceOrNil(newBudgetedModelSource(modelSourceOrNil(a.models), usageLedger, staticModelConfigFunc(cfg), &usage.Attribution{
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			BudgetPool:     usage.PoolChat,
		}, a.logger))
		evalDeps.Converse = models.converse
		evalDeps.JudgeFor = models.judge
	}
	evalSvc, err := personaeval.NewService(evalDeps)
	if err != nil {
		return nil, err
	}
	personaOperations, err := personaeval.NewOperations(&personaeval.OperationDeps{
		Registry:   agentRegistry,
		ConfigPath: a.result.Path,
		Service:    evalSvc,
	})
	if err != nil {
		return nil, err
	}
	var cliBotRoute func(string) (string, error)
	if cfg != nil {
		cliBotRoute = func(route string) (string, error) {
			_, target, rerr := model.ResolveRouteTarget(cfg.Models, cfg.ModelRoutes, route)
			return target, rerr
		}
	}
	botsMod, err := buildBotsModule(ctx, cfg, a.db, nil, secretVault, usageLedger, a.logger, nil, nil, &botsModuleVersionOptions{
		registry:   agentRegistry,
		configPath: a.result.Path,
		models: budgetedSourceOrNil(newBudgetedModelSource(modelSourceOrNil(a.models), usageLedger, staticModelConfigFunc(cfg), &usage.Attribution{
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			BudgetPool:     usage.PoolChat,
		}, a.logger)),
		prices:     priceReg,
		routeModel: cliBotRoute,
	})
	if err != nil {
		return nil, err
	}
	capabilityEvalRunner, err := newCapabilityEvalRunner(cfg, capabilityEvalStore, agentRegistry, modelSourceOrNil(a.models), priceReg, usageLedger, nil, a.logger)
	if err != nil {
		return nil, err
	}
	capabilityEvalOperations, err := capabilityeval.NewOperations(&capabilityeval.OperationDeps{
		Store:  capabilityEvalStore,
		Runner: capabilityEvalRunner,
		Config: capabilityConfigFromLimitation(cfg.Limitations),
		Vault:  secretVault,
		Logger: a.logger,
	})
	if err != nil {
		return nil, err
	}
	benchmarkRecorder, _ := telemetry.NewBenchmarkRecorder(nil)
	benchmarkRunner, err := newBenchmarkRunner(cfg, benchmarkStore, agentRegistry, modelSourceOrNil(a.models), priceReg, usageLedger, benchmarkRecorder, a.logger)
	if err != nil {
		return nil, err
	}
	benchmarkOperations, err := benchmark.NewOperations(&benchmark.OperationDeps{
		Store:       benchmarkStore,
		Runner:      benchmarkRunner,
		Lineage:     &turnstoreLineageAdapter{db: a.db},
		Limitations: &limitationOccurrenceAdapter{store: limitationStore},
		Config:      benchmarkConfigFromLimitation(cfg.Limitations),
		Vault:       secretVault,
		Telemetry:   benchmarkRecorder,
		Logger:      a.logger,
	})
	if err != nil {
		return nil, err
	}
	var liveRuns principal.LiveRunCanceller
	if a.interpreter != nil {
		runs := &erasureRuns{}
		runs.set(a.interpreter)
		liveRuns = &liveRunCancellerAdapter{db: a.db, runs: runs}
	}
	principalOperations, err := buildPrincipalOperations(cfg, a.db, a.logger, a.turns, agentRegistry, liveRuns, artifactRoot)
	if err != nil {
		return nil, err
	}
	dbPath, _, _, _ := storage.ResolvePaths(&cfg.Storage)
	storageOperations := storageops.NewOperations(&storageops.OperationDeps{
		Logger:        a.logger,
		Config:        &cfg.Storage,
		DB:            a.db,
		Migrations:    Migrations(),
		VaultVerifier: buildRestoreVaultVerifier(cfg, dbPath, nil),
	})
	var compactionMod *compaction.Module
	if cfg.Context != nil && cfg.Context.Enabled {
		summaryStore, serr := compaction.NewIndexedEventSummaryStore(turnstore.NewEventKindReader(a.db), turnstore.NewEventStore(a.db))
		if serr != nil {
			return nil, serr
		}
		compactionMod, err = compaction.New(ctx, &compaction.ModuleDeps{
			Config:      *cfg.Context,
			Models:      budgetedSourceOrNil(cliBudgeted),
			ModelConfig: cfg.Models,
			ModelRoutes: cfg.ModelRoutes,
			Store:       summaryStore,
			Events:      turnstore.NewSessionService(a.db),
			Logger:      a.logger,
		})
		if err != nil {
			return nil, err
		}
	}
	securityPolicy, err := security.NewPolicyWithScope(
		cfg.Security,
		security.NewStore(a.db, nil),
		newSecurityScopeResolver(a.db, cliProjectStore),
		nil,
	)
	if err != nil {
		return nil, err
	}
	securityOperations := securityops.NewOperationsWithOptions(securityPolicy, &securityops.Options{
		OwnerLocation: func() *time.Location {
			return ownerLocation(cfg)
		},
	})
	cliHaltStore := halt.NewStore(a.db, time.Now)
	cliHaltSvc, haltErr := halt.NewService(&halt.ServiceOptions{
		Store: cliHaltStore,
	})
	if haltErr != nil {
		return nil, haltErr
	}
	safetyOperations := halt.NewSafetyOperations(cliHaltSvc, nil)
	hooksEngine, err := hooks.NewEngine(&hooks.EngineConfig{
		Config:        cfg.Hooks,
		Scripts:       &skillsScriptSource{engine: a.skillsEngine, cfg: cfg, db: a.db, logger: a.logger},
		WorkspaceRoot: "",
		Vault:         resolvedAllSecrets(cfg),
	})
	if err != nil {
		return nil, err
	}
	hooksOperations := hooksops.NewOperations(hooksEngine)
	planMod, err := plan.New(&plan.ServiceOptions{
		Config:           cfg.Plan,
		Store:            turnstore.NewTurnStore(a.db),
		PolicyVersion:    planPolicyVersionFunc(securityPolicy),
		CapabilityDigest: planCapabilityDigestFunc(a.result.CapabilityReport),
	})
	if err != nil {
		return nil, err
	}
	proactiveScheduleStore, err := schedule.NewSQLiteStore(a.db)
	if err != nil {
		return nil, err
	}
	proactiveMod, err := buildProactiveModule(&proactiveModuleWiring{
		cfg:           cfg,
		db:            a.db,
		broadcaster:   broadcaster,
		ledger:        usageLedger,
		workflowStore: workflowStore,
		scheduleStore: proactiveScheduleStore,
		logger:        a.logger,
	})
	if err != nil {
		return nil, err
	}
	goalFallbackDefs := goalFallbackToolDefinitions(ctx, cfg, a.db, lookup)
	goalWorkflows := &lateGoalWorkflowPort{
		cfg:      cfg,
		db:       a.db,
		store:    workflowStore,
		broker:   lookup,
		fallback: goalFallbackDefs,
	}
	if a.interpreter != nil {
		goalWorkflows.set(a.interpreter)
	}
	var goalCircuits func() *model.CircuitManager
	if a.models != nil {
		goalCircuits = a.models.Circuits
	}
	goalsMod, err := buildGoalsModule(ctx, &goalsModuleWiring{
		cfg:           cfg,
		db:            a.db,
		workflowPort:  goalWorkflows,
		proactiveSvc:  proactiveMod.Service(),
		broadcaster:   broadcaster,
		ledger:        usageLedger,
		broker:        lookup,
		fallbackTools: goalFallbackDefs,
		models: budgetedSourceOrNil(cliBudgeted.WithAttribution(&usage.Attribution{
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			BudgetPool:     usage.PoolProactive,
		})),
		circuits: goalCircuits,
		logger:   a.logger,
	})
	if err != nil {
		return nil, err
	}
	if operationGroupEnabled(cfg, goals.GroupName) {
		proactiveMod.RegisterSource(&goalsProactiveSource{service: goalsMod.Service()})
	}
	cliScriptSource := &skillsScriptSource{engine: a.skillsEngine, cfg: cfg, db: a.db, logger: a.logger}
	smarthomeMod, err := buildSmartHomeModule(&smarthomeModuleWiring{
		cfg:         cfg,
		db:          a.db,
		broadcaster: broadcaster,
		effects:     effects,
		sessions:    turnstore.NewSessionService(a.db),
		triggerPin:  cliScriptSource,
		vault:       resolvedAllSecrets(cfg),
		logger:      a.logger,
	})
	if err != nil {
		return nil, err
	}
	if err := registerSmartHomeReconcilers(reconcilers, smarthomeMod); err != nil {
		return nil, err
	}
	if operationGroupEnabled(cfg, smarthome.GroupName) {
		proactiveMod.RegisterSource(&smarthomeProactiveSource{service: smarthomeMod.Service()})
	}
	var cliTurnCheckpoints *workspace.CheckpointManager
	if cfg.Tools != nil && cfg.Tools.Checkpoints.Enabled {
		if dataRoot, dErr := storage.ResolveDataRoot(&cfg.Storage); dErr == nil && strings.TrimSpace(dataRoot) != "" {
			cliTracker := workspace.NewTracker("", workspace.NewTaintStore(a.db), cfg.Tools.WorkspaceTaintScanEntries, nil, a.logger)
			if chkMgr, chkErr := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
				DB:                  a.db,
				DataRoot:            dataRoot,
				Config:              cfg.Tools.Checkpoints,
				Tracker:             cliTracker,
				LatestEventSequence: turnstore.NewEventStore(a.db).LastSequence,
				Logger:              a.logger,
			}); chkErr == nil {
				cliTurnCheckpoints = chkMgr
			}
		}
	}
	var cliHasActiveTurn func(ctx context.Context, sessionID string) (bool, error)
	if durableSessions, dErr := durablesqlite.NewSessionStore(&durablesqlite.SessionStoreOptions{DB: a.db}); dErr == nil {
		cliHasActiveTurn = func(ctx context.Context, sessionID string) (bool, error) {
			status, sErr := durableSessions.Status(ctx, sessionID)
			if sErr != nil {
				return false, sErr
			}
			return status.ActiveTurnID != "" || status.QueueDepth > 0, nil
		}
	}
	ambientMod, err := buildAmbientModule(&ambientModuleWiring{
		cfg:         cfg,
		db:          a.db,
		broadcaster: broadcaster,
		effects:     effects,
		sessions:    turnstore.NewSessionService(a.db),
		triggerPin:  cliScriptSource,
		logger:      a.logger,
	})
	if err != nil {
		return nil, err
	}
	if err := registerAmbientReconcilers(reconcilers, ambientMod); err != nil {
		return nil, err
	}
	turnOperations := turnops.NewOperations(&turnops.OperationDeps{
		DB:                  a.db,
		Config:              &cfg.Replay,
		DefaultDeliveryMode: cfg.Runtime.DeliveryMode,
		Vault:               resolvedAllSecrets(cfg),
		Compactor:           sessionCompactorOrNil(compactionMod),
		Checkpoints:         cliTurnCheckpoints,
		HasActiveTurn:       cliHasActiveTurn,
		Logger:              a.logger,
	})
	voiceMod, _, speechSvc, err := buildSpeechAndVoice(cfg, a.db, artifactRoot, usageLedger, nil, nil, voiceNativeCapabilityStatus(a.result.CapabilityReport), a.logger)
	if err != nil {
		return nil, err
	}
	var cliSkillsStore *skills.SQLiteStore
	if store, serr := skills.NewSQLiteStore(a.db); serr == nil {
		cliSkillsStore = store
	}
	selfImproveMod, err := buildSelfImproveModule(&selfImproveModuleWiring{
		cfg:            cfg,
		configPath:     a.result.Path,
		db:             a.db,
		registry:       agentRegistry,
		broadcaster:    broadcaster,
		ledger:         usageLedger,
		prices:         priceReg,
		models:         modelSourceOrNil(a.models),
		skillsEngine:   a.skillsEngine,
		skillsStore:    cliSkillsStore,
		skillsRoot:     a.skillsRoot,
		workflowStore:  workflowStore,
		getInterpreter: func() *workflow.Interpreter { return a.interpreter },
		scheduleStore:  proactiveScheduleStore,
		approvalStore:  approvalCardsStore,
		vault:          resolvedAllSecrets(cfg),
		logger:         a.logger,
	})
	if err != nil {
		return nil, err
	}
	canvasMod, err := canvas.New(&canvas.ModuleDeps{
		DB:     a.db,
		Logger: a.logger,
	})
	if err != nil {
		return nil, err
	}
	imageGenOps := imagegenmod.UnavailableOperations()
	var cliCircuits *model.CircuitManager
	if a.models != nil {
		cliCircuits = a.models.Circuits()
	}
	if imageGenMod, ok, igErr := buildImageGenModule(&imageGenModuleWiring{
		cfg:      cfg,
		db:       a.db,
		circuits: cliCircuits,
		now:      time.Now,
		logger:   a.logger,
	}); igErr == nil && ok && imageGenMod != nil {
		imageGenOps, _ = imagegenmod.NewOperations(imageGenMod.Service())
	}
	talkMod, err := talk.New(&talk.ModuleDeps{
		DB:           a.db,
		SpeechConfig: cfg.Speech,
		STT:          speechSvc,
		TTS:          speechSvc,
		Logger:       a.logger,
	})
	if err != nil {
		return nil, err
	}
	telephonyMod, err := telephony.New(&telephony.ModuleDeps{
		DB:     a.db,
		Config: cfg.Telephony,
		Logger: a.logger,
	})
	if err != nil {
		return nil, err
	}
	appDeviceStore := appdevice.NewStore(&appdevice.StoreOptions{DB: a.db})
	avatarMod, err := avatar.New(&avatar.ModuleDeps{
		DB:         a.db,
		DeviceKeys: &appAvatarDeviceKeyLookup{store: appDeviceStore},
		Logger:     a.logger,
	})
	if err != nil {
		return nil, err
	}
	var cliMeetingLocalLLM llm.LLM
	var cliMeetingCloudLLM llm.LLM
	if a.models != nil {
		cliMeetingBudgeted := newBudgetedModelSource(modelSourceOrNil(a.models), usageLedger, staticModelConfigFunc(cfg), &usage.Attribution{AgentID: auraagent.DefaultID, PrincipalID: principal.OwnerID, PrincipalClass: string(principal.ClassOwner)}, a.logger)
		if cliMeetingBudgeted != nil {
			for _, name := range slices.Sorted(maps.Keys(cfg.Models.Definitions)) {
				def := cfg.Models.Definitions[name]
				if def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal {
					if resolved, mErr := cliMeetingBudgeted.LLM(ctx, name); mErr == nil {
						cliMeetingLocalLLM = resolved
						break
					}
				}
			}
			if defID, target, ok := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); ok {
				if resolved, mErr := cliMeetingBudgeted.LLM(ctx, target); mErr == nil {
					if def, exists := cfg.Models.Definitions[defID]; exists && def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal {
						if cliMeetingLocalLLM == nil {
							cliMeetingLocalLLM = resolved
						}
					} else {
						cliMeetingCloudLLM = resolved
					}
				}
			}
		}
	}
	meetingsMod, err := buildMeetingsModule(&meetingsModuleWiring{
		cfg:           cfg,
		db:            a.db,
		stt:           speechSvc,
		localLLM:      cliMeetingLocalLLM,
		cloudLLM:      cliMeetingCloudLLM,
		nodesSvc:      nodesMod.Service(),
		appStore:      appDeviceStore,
		broker:        lookup,
		approvalCards: approvalCardsStore,
		goalsMod:      goalsMod,
		broadcaster:   broadcaster,
		memorySvc:     a.memory,
		profileSvc:    a.profile,
		now:           time.Now,
		logger:        a.logger,
	})
	if err != nil {
		return nil, err
	}
	federationMod, err := federation.New(&federation.ModuleDeps{
		Config:  cfg.Federation,
		DB:      a.db,
		Secrets: &strictSecretSource{cfg: cfg},
		Logger:  a.logger,
	})
	if err != nil {
		return nil, err
	}
	delegationStore, err := delegation.NewStore(&delegation.StoreOptions{
		DB:     a.db,
		Config: cfg.Delegation,
		Logger: a.logger,
	})
	if err != nil {
		return nil, err
	}
	purchasesMod, err := buildPurchasesModule(&purchasesModuleWiring{
		cfg:             cfg,
		db:              a.db,
		broadcaster:     broadcaster,
		delegationStore: delegationStore,
		effects:         effects,
		vault:           resolvedAllSecrets(cfg),
		logger:          a.logger,
	})
	if err != nil {
		return nil, err
	}
	if operationGroupEnabled(cfg, purchases.GroupName) {
		proactiveMod.RegisterSource(&purchasesProactiveSource{service: purchasesMod.Service()})
	}
	attachmentsMod, err := buildAttachmentsModule(&attachmentsModuleWiring{
		db:            a.db,
		artifactRoot:  artifactRoot,
		workspaceRoot: "",
		logger:        a.logger,
	})
	if err != nil {
		return nil, err
	}
	reviewerDataDir, _ := storage.ResolveDataRoot(&cfg.Storage)
	reviewerMod, err := buildReviewerModule(&reviewerModuleWiring{
		cfg:           cfg,
		db:            a.db,
		broadcaster:   broadcaster,
		ledger:        usageLedger,
		models:        budgetedSourceOrNil(newBudgetedModelSource(modelSourceOrNil(a.models), usageLedger, staticModelConfigFunc(cfg), &usage.Attribution{AgentID: auraagent.DefaultID, PrincipalID: principal.OwnerID, PrincipalClass: string(principal.ClassOwner), BudgetPool: usage.PoolReviewer}, a.logger)),
		staticCatalog: newStaticReviewerCatalog(),
		dataDir:       reviewerDataDir,
		logger:        a.logger,
	})
	if err != nil {
		return nil, err
	}
	archiveMod, err := buildArchiveModule(&archiveModuleWiring{
		cfg:          cfg.Archive,
		artifactRoot: artifactRoot,
		db:           a.db,
		memorySvc:    a.memory,
		profileStore: a.profileStore,
		knowledgeSvc: a.knowledge,
		vault:        resolvedAllSecrets(cfg),
		logger:       a.logger,
	})
	if err != nil {
		return nil, err
	}
	meshMod, err := mesh.New(&mesh.ModuleDeps{
		Config:   cfg.Mesh,
		DataRoot: artifactRoot,
		DB:       a.db,
		Logger:   a.logger,
	})
	if err != nil {
		return nil, err
	}
	constitutionMod, err := buildConstitutionModule(&constitutionModuleWiring{
		cfg:          cfg.Constitution,
		fullCfg:      cfg,
		artifactRoot: artifactRoot,
		db:           a.db,
		archiveSvc:   archiveMod.Service(),
		purchasesMod: purchasesMod,
		models:       budgetedSourceOrNil(cliBudgeted),
		loc:          ownerLocation(cfg),
		logger:       a.logger,
	})
	if err != nil {
		return nil, err
	}
	cliHaltSvc.AttachConstitution(&appConstitutionHaltBridge{svc: constitutionMod.Service()})
	approvalSettlement.BindSelfImprove(&selfImproveApprovalHook{mod: selfImproveMod})
	bindings := slices.Concat(
		agentOperations.Bindings(),
		botsMod.Bindings(),
		approvalOperations.Bindings(),
		archiveMod.Bindings(),
		meshMod.Bindings(),
		attachmentsMod.Bindings(),
		auraBindings(cfg, a.db, a.result.CapabilityReport, nil),
		broadcastOperations.Bindings(),
		canvasMod.Bindings(),
		canvasMod.ViewsBindings(),
		commandCenterOperations.Bindings(),
		childOperations.Bindings(),
		configBindings(cfg, a.result.Path, a.result.CapabilityReport),
		constitutionMod.Bindings(),
		constitutionMod.LimitsBindings(),
		secretsBindings(cfg, a.result.Path, a.db),
		delegationStore.Bindings(),
		devicesMod.Bindings(),
		diagnosticsOperations.Bindings(),
		effectOperations.Bindings(),
		capabilityEvalOperations.Bindings(),
		benchmarkOperations.Bindings(),
		shellexec.NewOperations(a.db, nil).Bindings(),
		federationMod.Bindings(),
		goalsMod.Bindings(),
		smarthomeMod.Bindings(),
		purchasesMod.Bindings(),
		ambientMod.Bindings(),
		handoffOperations.Bindings(),
		imageGenOps.Bindings(),
		interpreterOperations.Bindings(),
		browserOperations.Bindings(),
		operations.Bindings(),
		operations.ReminderBindings(),
		operations.AutomationBindings(),
		knowledgeOperations.Bindings(),
		limitationOperations.Bindings(),
		mcpOperations.Bindings(),
		meetingsMod.Bindings(),
		memoryOperations.Bindings(),
		modelOperations.Bindings(),
		privacyOperations.Bindings(),
		nodeclient.Bindings(),
		nodesMod.Bindings(),
		desktopMod.Bindings(),
		personaOperations.Bindings(),
		planMod.Bindings(),
		pluginOperations.Bindings(),
		principalOperations.Bindings(),
		proactiveMod.Bindings(),
		profileOperations.Bindings(),
		reviewerMod.Bindings(),
		safetyOperations.Bindings(),
		securityOperations.Bindings(),
		hooksOperations.Bindings(),
		selfImproveMod.Bindings(),
		turnOperations.Bindings(),
		skillsOperations.Bindings(),
		staffOperations.Bindings(),
		storageOperations.Bindings(),
		storageOperations.BackupBindings(),
		estateBindings(cfg, a.logger),
		syncOperations.Bindings(),
		avatarMod.Bindings(),
		talkMod.Bindings(),
		telephonyMod.Bindings(),
		usageOperations.Bindings(),
		voiceMod.Bindings(),
		workflowOperations.Bindings(),
		workspaceOperations.Bindings(),
		projectsOperations.Bindings(),
	)
	reg, err := operation.NewRegistry(operationCatalogs(), bindings, &operation.Deps{
		DB:        a.db,
		Effects:   effects,
		Tools:     lookup,
		Files:     operationFileDeps(cfg, a.db, artifactRoot),
		Logger:    a.logger,
		Confirmer: confirmer,
	})
	if err != nil {
		return nil, err
	}
	mcpRegistryRef = reg
	return reg, nil
}

type operationRegistryExecutor struct {
	registry *operation.Registry
}

func (e *operationRegistryExecutor) Execute(ctx context.Context, opID string, call *operation.Call) (operation.Result, error) {
	if e == nil || e.registry == nil {
		return operation.Result{}, fault.New(mcpserver.ErrorCodeInternal, "operation registry is not initialized")
	}
	return e.registry.Invoke(ctx, opID, call)
}

func (e *operationRegistryExecutor) ReadResource(ctx context.Context, uri string, caller *operation.Caller) (json.RawMessage, error) {
	if e == nil || e.registry == nil {
		return nil, fault.New(mcpserver.ErrorCodeInternal, "operation registry is not initialized")
	}
	var opID string
	var input json.RawMessage
	switch uri {
	case mcpserver.ResourceURIBlockGoals:
		opID = "goals.list"
		input = json.RawMessage(`{}`)
	case mcpserver.ResourceURIBlockMemoryRecent:
		opID = "memory.search"
		input = json.RawMessage(`{"query":"recent"}`)
	case mcpserver.ResourceURIProjects:
		res, err := e.registry.Invoke(ctx, workspaceops.OpProjectsList, &operation.Call{
			Caller: *caller,
			Input:  json.RawMessage(`{"include_archived":true}`),
		})
		if err != nil {
			return nil, err
		}
		return sanitizeProjectsResource(res.Data)
	default:
		return nil, fault.New(mcpserver.ErrorCodeOperationForbidden, "resource uri is not allowlisted")
	}
	res, err := e.registry.Invoke(ctx, opID, &operation.Call{
		Caller: *caller,
		Input:  input,
	})
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

func newMCPServeHandler(cfg *appconfig.Config, regRef **operation.Registry, logger *slog.Logger) operation.Handler {
	return func(ctx context.Context, call *operation.Call) (operation.Result, error) {
		if cfg == nil || !cfg.MCPServer.Enabled {
			return operation.Result{}, fault.New(mcpserver.ErrorCodeOperationForbidden, "mcp_server is disabled in config")
		}
		if call == nil || call.Terminal == nil || call.Terminal.In == nil || call.Terminal.Out == nil {
			return operation.Result{}, fault.New(mcpserver.ErrorCodeInvalidArgument, "mcp.serve requires interactive stdio")
		}
		var reg *operation.Registry
		if regRef != nil {
			reg = *regRef
		}
		opMap := appconfig.OperationDescriptors()
		descs := make([]operation.Descriptor, 0, len(opMap))
		for id := range opMap {
			descs = append(descs, opMap[id])
		}
		opExec := &operationRegistryExecutor{registry: reg}
		srv, err := mcpserver.New(&mcpserver.Options{
			Config:      cfg.MCPServer,
			Descriptors: descs,
			Executor:    opExec,
			Resources:   opExec,
			DaemonProxy: &mcpserver.HTTPDaemonProxy{
				URL:         cfg.MCPServer.DaemonURL,
				BearerToken: strings.TrimSpace(os.Getenv("AURA_MCP_DAEMON_TOKEN")),
			},
			Logger: logger,
		})
		if err != nil {
			return operation.Result{}, err
		}
		if err := srv.ServeStdio(ctx, call.Terminal.In, call.Terminal.Out); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{"status": "stopped"})
	}
}

func buildCLIInterpreterOperations(report capability.Report, dataRoot string, logger *slog.Logger) *codeexec.Operations {
	if err := requireInterpreterCapability(report, interpreter.HostSupported()); err != nil {
		return codeexec.UnavailableOperations(err)
	}
	manifest, err := interpreter.DefaultManifest()
	if err != nil {
		return codeexec.UnavailableOperations(err)
	}
	store, err := interpreter.NewStore(dataRoot, manifest)
	if err != nil {
		return codeexec.UnavailableOperations(err)
	}
	return codeexec.NewOperations(&codeexec.OperationDeps{Store: store, Logger: logger})
}

func requireInterpreterCapability(report capability.Report, platformSupported bool) error {
	status, ok := report.Status(codeexec.CapabilityName)
	if !ok || !status.Compiled {
		return fault.New(capability.ErrorCodeCapabilityUnavailable, codeexec.CapabilityName+": capability is absent from this artifact")
	}
	if !platformSupported {
		return fault.New(capability.ErrorCodeCapabilityUnavailable, codeexec.CapabilityName+": runtimes need linux/amd64")
	}
	return nil
}

func buildCLIBrowserOperations(cfg *appconfig.Config, report capability.Report, dataRoot string, logger *slog.Logger) *browser.Operations {
	if err := requireBrowserCapability(report, dist.HostSupported()); err != nil {
		return browser.UnavailableOperations(err)
	}
	store, err := dist.NewStore(dist.StoreOptions{DataRoot: dataRoot})
	if err != nil {
		return browser.UnavailableOperations(err)
	}
	mod, err := browser.New(&browser.Deps{
		Config:           cfg.Browser,
		Store:            store,
		CapabilityActive: browserEnabled(report),
		Logger:           logger,
	})
	if err != nil {
		return browser.UnavailableOperations(err)
	}
	return mod.Operations()
}

func requireBrowserCapability(report capability.Report, platformSupported bool) error {
	status, ok := report.Status(browser.CapabilityName)
	if !ok || !status.Compiled {
		return fault.New(capability.ErrorCodeCapabilityUnavailable, browser.CapabilityName+": capability is absent from this artifact")
	}
	if !platformSupported {
		return fault.New(capability.ErrorCodeCapabilityUnavailable, browser.CapabilityName+": runtimes need linux/amd64")
	}
	return nil
}

func browserUnavailableReason(report capability.Report, platformSupported bool) error {
	if err := requireBrowserCapability(report, platformSupported); err != nil {
		return err
	}
	status, ok := report.Status(browser.CapabilityName)
	if ok && strings.TrimSpace(status.UnavailableReason) != "" {
		return fault.New(capability.ErrorCodeCapabilityUnavailable, browser.CapabilityName+": "+status.UnavailableReason)
	}
	return fault.New(capability.ErrorCodeCapabilityUnavailable, browser.CapabilityName+": capability is not enabled or available")
}

func auraCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    "aura",
			Summary: "Process lifecycle, status, diagnostics, and build metadata",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          "aura.server",
				Summary:     "Start the daemon with all listeners",
				Description: "Start the Aura server process and its configured listeners.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Output:      operation.Output{Kind: operation.OutputText},
			},
			{
				ID:          "aura.stop",
				Summary:     "Stop everything Aura is doing",
				Description: "Persist the owner emergency stop state so Aura halts all turns, jobs, routines, and model calls.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "reason", Kind: operation.KindString, Summary: "optional reason for stopping Aura"},
				},
				Output: operation.Output{Kind: operation.OutputText},
			},
			{
				ID:          "aura.resume",
				Summary:     "Resume Aura after an emergency stop",
				Description: "Clear the owner emergency stop state from the host terminal.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Output:      operation.Output{Kind: operation.OutputText},
			},
			{
				ID:          "aura.chat",
				Summary:     "Interactive terminal console",
				Description: "Open an interactive terminal chat session with Aura.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "plain", Kind: operation.KindBoolean, Summary: "force non-TTY plain output"},
					{Name: "session", Kind: operation.KindString, Summary: "resume an existing session"},
					{Name: "persona", Kind: operation.KindString, Summary: "run turns as this persona (default main; a resumed session keeps its own)"},
					{Name: "project", Kind: operation.KindString, Summary: "bind the chat session to an owner project by id or slug"},
				},
				Output: operation.Output{Kind: operation.OutputText},
			},
			{
				ID:          "aura.status",
				Summary:     "Report system and sandbox health",
				Description: "Report current system, capability, and sandbox health.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "offline", Kind: operation.KindBoolean, Surfaces: []operation.Surface{operation.SurfaceCLI}, Summary: "skip the live process probe and use local stores only"},
					{Name: "probe", Kind: operation.KindString, Surfaces: []operation.Surface{operation.SurfaceCLI}, Summary: "query the running process's live or ready probe and exit 0 only when it passes (container health check)"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "status"},
						{Name: "findings"},
					},
				},
			},
			{
				ID:          "aura.doctor",
				Summary:     "Run local diagnostics and print detailed findings",
				Description: "Run health and configuration diagnostics and return detailed findings.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "check", Kind: operation.KindString, Summary: "report only the named check"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "status"},
						{Name: "findings"},
					},
				},
			},
			{
				ID:          "aura.version",
				Summary:     "Print build metadata",
				Description: "Report version, commit, build date, Go runtime, platform, profile, and compiled capabilities.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "version"},
						{Name: "commit"},
						{Name: "built"},
						{Name: "go"},
						{Name: "platform"},
						{Name: "profile"},
						{Name: "capabilities"},
					},
				},
			},
			{
				ID:             "aura.update",
				Summary:        "Check for, install, or roll back Aura binary updates",
				Description:    "Download and verify the latest Aura release archive via Minisign Ed25519 signature and SHA-256, swap the binary atomically with backup retention, restart systemd if active, and roll back automatically on failed readiness checks.",
				Exposure:       operation.ExposureHost,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitNone,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "check", Kind: operation.KindBoolean, Summary: "check if a newer release is available without modifying files"},
					{Name: "version", Kind: operation.KindString, Default: json.RawMessage(`"latest"`), Summary: "target release tag (latest, server-latest, or vX.Y.Z)"},
					{Name: "rollback", Kind: operation.KindBoolean, Summary: "restore the most recent backup binary and restart the service if active"},
					{Name: "force", Kind: operation.KindBoolean, Summary: "reinstall even when the current build already matches the target release"},
					{Name: "no_restart", Kind: operation.KindBoolean, Summary: "replace the binary without restarting the systemd user service"},
					{Name: "finalize_job", Kind: operation.KindBoolean, Summary: "finalize a pending self-update job from storage state"},
					{Name: "service", Kind: operation.KindString, Default: json.RawMessage(`"aura.service"`), Summary: "systemd user unit name to restart if active"},
					{Name: "ready_timeout", Kind: operation.KindDuration, Default: json.RawMessage(`"20s"`), Summary: "readiness probe timeout after service restart"},
					{Name: "keep_backups", Kind: operation.KindInteger, Default: json.RawMessage(`3`), Summary: "number of .bak.<sha> binary backups to retain"},
					{Name: "repo", Kind: operation.KindString, Default: json.RawMessage(`"anggasct/aura"`), Summary: "GitHub repository (owner/name)"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "status"},
						{Name: "previous_version"},
						{Name: "previous_commit"},
						{Name: "target_tag"},
						{Name: "target_version"},
						{Name: "target_commit"},
						{Name: "binary_path"},
						{Name: "backup_path"},
						{Name: "service_restarted"},
						{Name: "rolled_back"},
						{Name: "update_available"},
					},
				},
			},
		},
	}
}

func configCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    "config",
			Summary: "Inspect and validate the configuration",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          "config.check",
				Summary:     "Load and validate the configuration without starting anything",
				Description: "Validate the configuration file and report findings only, never configuration values.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "ok"},
						{Name: "file"},
						{Name: "warnings"},
					},
				},
			},
			{
				ID:          "config.init",
				Summary:     "Write an annotated starter Aura configuration file",
				Description: "Create an annotated, valid version-1 Aura configuration file on the host with 0600 permissions without overwriting existing files unless --overwrite is set.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "out",
						Kind:      operation.KindString,
						MaxLength: 4096,
						Summary:   "destination config file path (defaults to --config, AURA_CONFIG, or standard user config path)",
					},
					{
						Name:    "overwrite",
						Kind:    operation.KindBoolean,
						Summary: "overwrite an existing regular destination file",
					},
					{
						Name:    "profile",
						Kind:    operation.KindEnum,
						Enum:    []operation.EnumValue{{Value: appconfig.InitProfileMinimal}, {Value: appconfig.InitProfileFull}},
						Default: json.RawMessage(`"minimal"`),
						Summary: "starter template profile (minimal or full)",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "path"},
						{Name: "profile"},
						{Name: "bytes_written"},
						{Name: "overwritten"},
					},
				},
			},
			{
				ID:          "config.inspect",
				Summary:     "Inspect a redacted summary of the effective host runtime configuration",
				Description: "Return a deterministic, secret-free summary of effective runtime settings (models, routing, memory, profile, compaction, modules, channels, plugins, sandbox, embeddings, usage, self_improvement). Never emits secrets, tokens, URLs, headers, or private host paths.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "section",
						Kind:    operation.KindEnum,
						Enum:    inspectSectionEnumValues(),
						Default: json.RawMessage(`"all"`),
						Summary: "configuration section to inspect (all or a specific section)",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: appconfig.InspectSectionMemory},
						{Name: appconfig.InspectSectionProfile},
						{Name: appconfig.InspectSectionCompaction},
						{Name: appconfig.InspectSectionModels},
						{Name: appconfig.InspectSectionModules},
						{Name: appconfig.InspectSectionChannels},
						{Name: appconfig.InspectSectionPlugins},
						{Name: appconfig.InspectSectionSandbox},
						{Name: appconfig.InspectSectionEmbeddings},
						{Name: appconfig.InspectSectionUsage},
						{Name: appconfig.InspectSectionSelfImprovement},
					},
				},
			},
			{
				ID:          "config.schema",
				Summary:     "Print the JSON Schema of the configuration file",
				Description: "Return the JSON Schema describing the Aura configuration file.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      operation.Output{Kind: operation.OutputText},
			},
			{
				ID:          "config.export",
				Summary:     "Export deterministic effective configuration YAML with secret references only",
				Description: "Render the effective configuration as deterministic YAML containing vault://, env://, or file:// references and never raw secret material.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      operation.Output{Kind: operation.OutputText},
			},
			{
				ID:          "config.rollback",
				Summary:     "Roll back the SQLite configuration overlay to a prior revision",
				Description: "Append a forward configuration revision restoring the snapshot of a target revision without deleting revision history.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:     "revision",
						Kind:     operation.KindInteger,
						Required: true,
						Summary:  "target configuration revision number to restore (0 resets overlay)",
					},
					{
						Name:      "reason",
						Kind:      operation.KindString,
						MaxLength: 256,
						Summary:   "audit reason recorded on the forward rollback revision",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "revision"},
						{Name: "target_revision"},
					},
				},
			},
		},
	}
}

func secretsCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    "secrets",
			Summary: "Manage encrypted vault secret key wrapping on the host",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          "secrets.rotate-kek",
				Summary:     "Re-wrap encrypted vault DEKs under a new host master key reference",
				Description: "Transactionally re-wrap every secret_vault DEK under the new master_key_ref (or default app-identity.key HKDF KEK) at key_version + 1.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "new_master_key_ref",
						Kind:      operation.KindString,
						MaxLength: 4096,
						Summary:   "new master_key_ref (env:// or file://) to wrap vault DEKs with",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "rotated"},
					},
				},
			},
			{
				ID:           "secrets.shred-legacy",
				Summary:      "Securely overwrite and delete migrated legacy file:// secret files on the host",
				Description:  "Verifies target legacy secret files are no longer referenced in active effective config or aura.yaml, rejects symlinks, overwrites bytes with zeros and random data, syncs, and deletes them.",
				Exposure:     operation.ExposureHost,
				Risk:         operation.RiskDestructive,
				Commit:       operation.CommitExternalIdempotent,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{
						Name:      "path",
						Kind:      operation.KindString,
						MaxLength: 4096,
						Summary:   "explicit legacy secret file path to shred (defaults to previously migrated unreferenced files)",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "shredded"},
						{Name: "count"},
					},
				},
			},
		},
	}
}

func writeVersionText(cmd *cobra.Command) error {
	info, err := BuildInfo()
	if err != nil {
		return err
	}
	compiled := strings.Join(info.Capabilities, ", ")
	if compiled == "" {
		compiled = "none"
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), `aura %s
  commit:   %s
  built:    %s
  go:       %s
  platform: %s/%s
  profile:  %s
  capabilities: %s
`, info.Version, info.Commit, info.Date, runtime.Version(), runtime.GOOS, runtime.GOARCH, info.Profile, compiled)
	return err
}

type UpdateCommandFlags struct {
	CheckOnly       bool
	Version         string
	Rollback        bool
	Force           bool
	NoRestart       bool
	FinalizeJob     bool
	ServiceName     string
	ReadyTimeout    time.Duration
	KeepBackups     int
	Repo            string
	AsJSON          bool
	PinnedPublicKey string
}

func runUpdateCommand(cmd *cobra.Command, gf *GlobalFlags) error {
	checkOnly, _ := cmd.Flags().GetBool("check")
	version, _ := cmd.Flags().GetString("version")
	rollback, _ := cmd.Flags().GetBool("rollback")
	force, _ := cmd.Flags().GetBool("force")
	noRestart, _ := cmd.Flags().GetBool("no-restart")
	finalizeJob, _ := cmd.Flags().GetBool("finalize-job")
	serviceName, _ := cmd.Flags().GetString("service")
	repo, _ := cmd.Flags().GetString("repo")
	asJSON, _ := cmd.Flags().GetBool("json")

	readyTimeout := 20 * time.Second
	if finalizeJob {
		readyTimeout = 30 * time.Second
	}
	if rawTimeout, changed := flagValueText(cmd, "ready-timeout"); changed {
		parsed, err := time.ParseDuration(rawTimeout)
		if err != nil || parsed <= 0 {
			return NewUsageError(fmt.Errorf("invalid --ready-timeout %q", rawTimeout))
		}
		readyTimeout = parsed
	}
	keepBackups := selfupdate.DefaultKeepBackups
	if rawKeep, changed := flagValueText(cmd, "keep-backups"); changed {
		parsed, err := strconv.Atoi(rawKeep)
		if err != nil || parsed <= 0 {
			return NewUsageError(fmt.Errorf("invalid --keep-backups %q", rawKeep))
		}
		keepBackups = parsed
	}

	return RunUpdate(cmd, gf, &UpdateCommandFlags{
		CheckOnly:    checkOnly,
		Version:      version,
		Rollback:     rollback,
		Force:        force,
		NoRestart:    noRestart,
		FinalizeJob:  finalizeJob,
		ServiceName:  serviceName,
		ReadyTimeout: readyTimeout,
		KeepBackups:  keepBackups,
		Repo:         repo,
		AsJSON:       asJSON,
	})
}

func flagValueText(cmd *cobra.Command, name string) (string, bool) {
	f := cmd.Flags().Lookup(name)
	if f == nil || !f.Changed {
		return "", false
	}
	return strings.TrimSpace(f.Value.String()), true
}

func RunUpdate(cmd *cobra.Command, gf *GlobalFlags, flags *UpdateCommandFlags) error {
	if cmd == nil {
		return fault.New(selfupdate.ErrorCodeInvalidArgument, "command must not be nil")
	}
	if flags == nil {
		return fault.New(selfupdate.ErrorCodeInvalidArgument, "update flags must not be nil")
	}
	if flags.FinalizeJob {
		if flags.CheckOnly || flags.Rollback {
			return NewUsageError(fault.New(selfupdate.ErrorCodeInvalidArgument, "--finalize-job cannot be combined with --check or --rollback"))
		}
		return runFinalizeUpdateJob(cmd, gf, flags)
	}
	info, err := BuildInfo()
	if err != nil {
		return err
	}
	probeURL := strings.TrimSpace(os.Getenv("AURA_PROBE_URL"))
	if probeURL == "" && !flags.CheckOnly && !flags.NoRestart {
		probeURL = resolveConfiguredProbeURL(gf)
	}
	updater, err := selfupdate.New(&selfupdate.Deps{
		APIBaseURL:      strings.TrimSpace(os.Getenv("AURA_API_BASE_URL")),
		BinaryPath:      strings.TrimSpace(os.Getenv("AURA_UPDATE_BINARY")),
		PinnedPublicKey: strings.TrimSpace(flags.PinnedPublicKey),
		Current: selfupdate.BuildMeta{
			Version:  info.Version,
			Commit:   info.Commit,
			Built:    info.Date,
			Platform: runtime.GOOS + "/" + runtime.GOARCH,
			Profile:  info.Profile,
		},
	})
	if err != nil {
		return err
	}
	res, runErr := updater.Run(cmd.Context(), &selfupdate.Request{
		Repo:         flags.Repo,
		Version:      flags.Version,
		CheckOnly:    flags.CheckOnly,
		Rollback:     flags.Rollback,
		Force:        flags.Force,
		NoRestart:    flags.NoRestart,
		ServiceName:  flags.ServiceName,
		ProbeURL:     probeURL,
		ReadyTimeout: flags.ReadyTimeout,
		KeepBackups:  flags.KeepBackups,
	})
	if runErr != nil {
		if flags.AsJSON && res.Status != "" {
			_ = writeUpdateJSON(cmd, &res)
		}
		if fault.HasCode(runErr, selfupdate.ErrorCodeInvalidArgument) {
			return NewUsageError(runErr)
		}
		return runErr
	}
	if flags.AsJSON {
		return writeUpdateJSON(cmd, &res)
	}
	return writeUpdateText(cmd, &res)
}

func runFinalizeUpdateJob(cmd *cobra.Command, gf *GlobalFlags, flags *UpdateCommandFlags) error {
	storagePath, liveDBPath, artifactRoot, err := resolveFinalizeStoragePaths(gf)
	if err != nil {
		return err
	}
	return selfupdate.RunFinalizeJob(cmd.Context(), &selfupdate.FinalizeOptions{
		StoragePath:  storagePath,
		LiveDBPath:   liveDBPath,
		ArtifactRoot: artifactRoot,
		ReadyTimeout: flags.ReadyTimeout,
	})
}

func resolveFinalizeStoragePaths(gf *GlobalFlags) (storagePath, liveDBPath, artifactRoot string, err error) {
	configPath := ""
	if gf != nil {
		configPath = strings.TrimSpace(gf.ConfigPath)
	}
	if loaded, loadErr := appconfig.Load(configPath); loadErr == nil && loaded.Config != nil {
		dataRoot, rootErr := storage.ResolveDataRoot(&loaded.Config.Storage)
		if rootErr != nil {
			return "", "", "", rootErr
		}
		dbPath, artRoot, _, pathErr := storage.ResolvePaths(&loaded.Config.Storage)
		if pathErr != nil {
			return "", "", "", pathErr
		}
		return dataRoot, dbPath, artRoot, nil
	} else if configPath != "" {
		return "", "", "", loadErr
	}
	if envPath := strings.TrimSpace(os.Getenv("AURA_STORAGE_PATH")); envPath != "" {
		cfg := &storage.Config{Path: envPath}
		dbPath, artRoot, _, pathErr := storage.ResolvePaths(cfg)
		if pathErr != nil {
			return "", "", "", pathErr
		}
		return envPath, dbPath, artRoot, nil
	}
	dataRoot, rootErr := storage.DefaultDataRoot()
	if rootErr != nil {
		return "", "", "", rootErr
	}
	return dataRoot, filepath.Join(dataRoot, storage.LiveDatabaseFilename), dataRoot, nil
}

func resolveConfiguredProbeURL(gf *GlobalFlags) string {
	configPath := ""
	if gf != nil {
		configPath = gf.ConfigPath
	}
	loaded, err := appconfig.Load(configPath)
	if err != nil || loaded.Config == nil {
		return selfupdate.DefaultProbeURL
	}
	addr := strings.TrimSpace(loaded.Config.Health.Listen)
	if addr == "" {
		return selfupdate.DefaultProbeURL
	}
	return "http://" + addr + "/readyz"
}

func writeUpdateJSON(cmd *cobra.Command, res *selfupdate.Result) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}

func writeUpdateText(cmd *cobra.Command, res *selfupdate.Result) error {
	out := cmd.OutOrStdout()
	switch res.Status {
	case selfupdate.StatusUpToDate:
		_, err := fmt.Fprintf(out, "Aura is already up to date (%s, commit %s).\n", res.PreviousVersion, res.PreviousCommit)
		return err
	case selfupdate.StatusUpdateAvailable:
		_, err := fmt.Fprintf(out, "Update available: %s (%s) -> %s (%s)\nRun `aura update` to install.\n", res.PreviousVersion, res.PreviousCommit, res.TargetTag, res.TargetCommit)
		return err
	case selfupdate.StatusRolledBack:
		_, err := fmt.Fprintf(out, "Rolled back Aura to %s (%s) at %s (service restarted: %t).\n", res.TargetVersion, res.TargetCommit, res.BinaryPath, res.ServiceRestarted)
		return err
	default:
		_, err := fmt.Fprintf(out, "Updated Aura: %s (%s) -> %s (%s)\n  binary:  %s\n  backup:  %s\n  service restarted: %t\n", res.PreviousVersion, res.PreviousCommit, res.TargetVersion, res.TargetCommit, res.BinaryPath, res.BackupPath, res.ServiceRestarted)
		return err
	}
}

func auraBindings(cfg *appconfig.Config, db *sql.DB, report capability.Report, extra func() []health.RegisteredCheck) []operation.Binding {
	hostOnly := func(_ context.Context, _ *operation.Call) (operation.Result, error) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeNotExposed, "operation is only available from the host CLI")
	}
	resolveExtra := func() []health.RegisteredCheck {
		if extra == nil {
			return nil
		}
		return extra()
	}
	return []operation.Binding{
		{ID: "aura.server", Handle: hostOnly},
		{ID: "aura.stop", Handle: hostOnly},
		{ID: "aura.resume", Handle: hostOnly},
		{ID: "aura.chat", Handle: hostOnly},
		{ID: "aura.update", Handle: hostOnly},
		{
			ID: "aura.status",
			Handle: func(ctx context.Context, _ *operation.Call) (operation.Result, error) {
				return evaluateHealthRecord(ctx, cfg, db, report, resolveExtra(), "")
			},
		},
		{
			ID: "aura.doctor",
			Handle: func(ctx context.Context, call *operation.Call) (operation.Result, error) {
				var in struct {
					Check string `json:"check"`
				}
				if len(call.Input) > 0 {
					if err := json.Unmarshal(call.Input, &in); err != nil {
						return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid doctor input")
					}
				}
				return evaluateHealthRecord(ctx, cfg, db, report, resolveExtra(), in.Check)
			},
		},
		{
			ID: "aura.version",
			Handle: func(_ context.Context, _ *operation.Call) (operation.Result, error) {
				info, err := BuildInfo()
				if err != nil {
					return operation.Result{}, err
				}
				raw, err := json.Marshal(map[string]any{
					"version":      info.Version,
					"commit":       info.Commit,
					"built":        info.Date,
					"go":           runtime.Version(),
					"platform":     runtime.GOOS + "/" + runtime.GOARCH,
					"profile":      info.Profile,
					"capabilities": info.Capabilities,
				})
				if err != nil {
					return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode version metadata")
				}
				return operation.Result{Data: raw}, nil
			},
		},
	}
}

func evaluateHealthRecord(ctx context.Context, cfg *appconfig.Config, db *sql.DB, report capability.Report, extra []health.RegisteredCheck, checkID string) (operation.Result, error) {
	if cfg == nil {
		raw, err := json.Marshal(map[string]any{"status": string(health.StatusUp), "findings": []health.Finding{}})
		if err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode health status")
		}
		return operation.Result{Data: raw}, nil
	}
	registry, err := buildHealthRegistryWithDB(cfg, db, mapCapabilityStatuses(report), localSandboxSupport(sandbox.Negotiate), defaultProcessProbe, extra...)
	if err != nil {
		return operation.Result{}, err
	}
	findings := registry.Evaluate(ctx)
	if checkID != "" {
		filtered := health.FilterFindingsByCheck(findings, checkID)
		if len(filtered) == 0 {
			if !registry.HasCheck(checkID) {
				return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("unknown health check %q (available: %s)", checkID, strings.Join(registry.CheckIDs(), ", ")))
			}
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("no findings for check %q", checkID))
		}
		findings = filtered
	}
	if findings == nil {
		findings = []health.Finding{}
	}
	status := health.WorstStatus(findings)
	if status == "" {
		status = health.StatusUp
	}
	raw, err := json.Marshal(map[string]any{
		"status":   string(status),
		"findings": findings,
	})
	if err != nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode health findings")
	}
	return operation.Result{Data: raw}, nil
}

func inspectSectionEnumValues() []operation.EnumValue {
	sections := appconfig.InspectSections()
	values := make([]operation.EnumValue, 0, len(sections))
	for _, s := range sections {
		values = append(values, operation.EnumValue{Value: s})
	}
	return values
}

func configBindings(cfg *appconfig.Config, configPath string, report capability.Report) []operation.Binding {
	return []operation.Binding{
		{
			ID: "config.check",
			Handle: func(_ context.Context, _ *operation.Call) (operation.Result, error) {
				var file string
				var target *appconfig.Config
				var warnings []appconfig.PersonaToolsPolicyWarning
				switch {
				case configPath != "":
					loaded, err := appconfig.Load(configPath)
					if err != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
					}
					target = loaded.Config
					file = filepath.Base(loaded.Path)
					warnings = loaded.PersonaWarnings
				case cfg != nil:
					target = cfg
				}
				if target != nil {
					if err := validateLoadedConfig(target); err != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
					}
				}
				payload := map[string]any{"ok": true, "file": file}
				if len(warnings) > 0 {
					payload["warnings"] = warnings
				}
				raw, err := json.Marshal(payload)
				if err != nil {
					return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode config check result")
				}
				return operation.Result{Data: raw}, nil
			},
		},
		{
			ID: "config.init",
			Handle: func(_ context.Context, call *operation.Call) (operation.Result, error) {
				var in struct {
					Out       *string `json:"out"`
					Overwrite bool    `json:"overwrite"`
					Profile   string  `json:"profile"`
				}
				if err := call.Decode(&in); err != nil {
					return operation.Result{}, err
				}
				var targetPath string
				if in.Out != nil {
					targetPath = *in.Out
				} else {
					resolved, _, err := appconfig.ResolvePath(configPath)
					if err != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
					}
					targetPath = resolved
				}
				res, err := appconfig.WriteStarterConfig(targetPath, in.Profile, in.Overwrite)
				if err != nil {
					if fault.HasCode(err, appconfig.ErrorCodeInvalidInitInput) {
						return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
					}
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				return operation.JSONResult(res)
			},
		},
		{
			ID: "config.inspect",
			Handle: func(_ context.Context, call *operation.Call) (operation.Result, error) {
				var in struct {
					Section string `json:"section"`
				}
				if err := call.Decode(&in); err != nil {
					return operation.Result{}, err
				}
				target := cfg
				effectiveReport := report
				if target == nil {
					loaded, err := appconfig.Load(configPath)
					if err != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
					}
					target = loaded.Config
					effectiveReport = loaded.CapabilityReport
				}
				snap, err := appconfig.Inspect(target, effectiveReport, in.Section)
				if err != nil {
					if fault.HasCode(err, appconfig.ErrorCodeInvalidInspectInput) {
						return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
					}
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				return operation.JSONResult(snap)
			},
		},
		{
			ID: "config.schema",
			Handle: func(_ context.Context, _ *operation.Call) (operation.Result, error) {
				schema, err := appconfig.Schema()
				if err != nil {
					return operation.Result{}, err
				}
				raw, err := json.Marshal(map[string]any{"text": string(schema)})
				if err != nil {
					return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode config schema")
				}
				return operation.Result{Data: raw}, nil
			},
		},
		{
			ID: "config.export",
			Handle: func(ctx context.Context, _ *operation.Call) (operation.Result, error) {
				target := cfg
				if target == nil {
					loaded, err := appconfig.Load(configPath)
					if err != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
					}
					target = loaded.Config
				}
				dbPath, _, _, err := storage.ResolvePaths(&target.Storage)
				if err == nil && dbPath != "" {
					if _, statErr := os.Stat(dbPath); statErr == nil {
						if db, openErr := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{BusyTimeout: time.Duration(target.Storage.BusyTimeout), MaxOpenConnections: 1}); openErr == nil {
							defer func() { _ = db.Close() }()
							if st, stErr := configcontrol.NewStore(db, configcontrol.StoreOptions{}); stErr == nil {
								if svc, svcErr := appconfig.NewControlService(&appconfig.ControlServiceOptions{BaseYAMLPath: configPath, Store: st}); svcErr == nil {
									if out, _, expErr := svc.ExportYAML(ctx); expErr == nil {
										raw, mErr := json.Marshal(map[string]any{"text": string(out)})
										if mErr != nil {
											return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode exported config")
										}
										return operation.Result{Data: raw}, nil
									}
								}
							}
						}
					}
				}
				out, err := appconfig.ExportDeterministicYAML(target)
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				raw, err := json.Marshal(map[string]any{"text": string(out)})
				if err != nil {
					return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode exported config")
				}
				return operation.Result{Data: raw}, nil
			},
		},
		{
			ID: "config.rollback",
			Handle: func(ctx context.Context, call *operation.Call) (operation.Result, error) {
				var in struct {
					Revision int64  `json:"revision"`
					Reason   string `json:"reason"`
				}
				if err := call.Decode(&in); err != nil {
					return operation.Result{}, err
				}
				if in.Revision < 0 {
					return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "revision must be non-negative")
				}
				target := cfg
				if target == nil {
					loaded, err := appconfig.Load(configPath)
					if err != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
					}
					target = loaded.Config
				}
				dbLock, _, prepErr := PrepareDatabaseBeforeOpen(ctx, &appconfig.LoadResult{Config: target, Path: configPath}, &PrepareDBOptions{
					Migrations: Migrations(),
				})
				if prepErr != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, prepErr.Error(), prepErr)
				}
				if dbLock != nil {
					defer func() { _ = dbLock.Release() }()
				}
				db, _, err := storage.OpenAndMigrateWithBackup(ctx, &target.Storage, Migrations(), &storage.UpgradeBackupOptions{
					ConfigPath:         configPath,
					AuraVersion:        version,
					MaxOpenConnections: 1,
				})
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				defer func() { _ = db.Close() }()
				st, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				active, _, err := st.Active(ctx)
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				targetSnapshot := "{}"
				if in.Revision > 0 {
					rev, revErr := st.GetRevision(ctx, in.Revision)
					if revErr != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, revErr.Error(), revErr)
					}
					targetSnapshot = rev.SnapshotJSON
				}
				reason := strings.TrimSpace(in.Reason)
				if reason == "" {
					reason = fmt.Sprintf("host cli rollback to revision %d", in.Revision)
				}
				committed, _, err := st.CommitRevision(ctx, &configcontrol.CommitRequest{
					BaseRevision:         active.ActiveRevision,
					MeshScope:            configcontrol.MeshScopeGlobal,
					PatchJSON:            "{}",
					SnapshotJSON:         targetSnapshot,
					TierApplied:          2,
					RestartRequired:      true,
					Reason:               reason,
					ActorPrincipalID:     "host",
					RollbackFromRevision: in.Revision,
				})
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				return operation.JSONResult(map[string]any{
					"revision":        committed.Revision,
					"target_revision": in.Revision,
				})
			},
		},
	}
}

func secretsBindings(cfg *appconfig.Config, configPath string, db *sql.DB) []operation.Binding {
	return []operation.Binding{
		{
			ID: "secrets.rotate-kek",
			Handle: func(ctx context.Context, call *operation.Call) (operation.Result, error) {
				var in struct {
					NewMasterKeyRef string `json:"new_master_key_ref"`
				}
				if err := call.Decode(&in); err != nil {
					return operation.Result{}, err
				}
				if cfg == nil {
					return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "config is required")
				}
				dbLock, _, prepErr := PrepareDatabaseBeforeOpen(ctx, &appconfig.LoadResult{Config: cfg, Path: configPath}, &PrepareDBOptions{
					Migrations: Migrations(),
				})
				if prepErr != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, prepErr.Error(), prepErr)
				}
				if dbLock != nil {
					defer func() { _ = dbLock.Release() }()
				}
				dbPath, _, backupDir, err := storage.ResolvePaths(&cfg.Storage)
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				db, _, err := storage.OpenAndMigrateWithBackup(ctx, &cfg.Storage, Migrations(), &storage.UpgradeBackupOptions{
					ConfigPath:         configPath,
					AuraVersion:        version,
					MaxOpenConnections: 1,
				})
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				defer func() { _ = db.Close() }()
				identity, err := appdevice.LoadOrCreateIdentity(filepath.Dir(dbPath))
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				oldKEK, err := secret.ResolveMasterKEKWithDefault(cfg.MasterKeyRef, identity.DeriveSecretVaultKEK)
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				newRef, err := secret.ParseRef(strings.TrimSpace(in.NewMasterKeyRef))
				if err != nil {
					return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
				}
				newKEK, err := secret.ResolveMasterKEKWithDefault(newRef, identity.DeriveSecretVaultKEK)
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				ss, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: oldKEK})
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				rotated, err := ss.RotateKEK(ctx, newKEK, "host:cli")
				if err != nil {
					return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
				}
				_ = storage.RevokeBackupKeys(backupDir, "", false)
				return operation.JSONResult(map[string]any{"rotated": rotated})
			},
		},
		{
			ID: "secrets.shred-legacy",
			Preview: func(ctx context.Context, call *operation.Call) (operation.Preview, error) {
				var in struct {
					Path string `json:"path"`
				}
				if err := call.Decode(&in); err != nil {
					return operation.Preview{}, err
				}
				var store *configcontrol.Store
				if db != nil {
					st, stErr := configcontrol.NewStore(db, configcontrol.StoreOptions{})
					if stErr != nil {
						return operation.Preview{}, fault.Wrap(operation.ErrorCodeFailed, stErr.Error(), stErr)
					}
					store = st
				}
				shredPlan, err := appconfig.PlanLegacySecretShred(ctx, configPath, store, in.Path)
				if err != nil {
					return operation.Preview{}, operation.ModuleFailure[configcontrol.ErrorCode](err)
				}
				lines := make([]string, 0, len(shredPlan.Candidates)+1)
				lines = append(lines, fmt.Sprintf("Shred %d legacy secret file(s)", len(shredPlan.Candidates)))
				for i := range shredPlan.Candidates {
					lines = append(lines, shredPlan.Candidates[i].DisplayPath)
				}
				return operation.Preview{
					Lines:  lines,
					Digest: shredPlan.Digest,
					Empty:  len(shredPlan.Candidates) == 0,
				}, nil
			},
			Handle: func(ctx context.Context, call *operation.Call) (operation.Result, error) {
				var in struct {
					Path string `json:"path"`
				}
				if err := call.Decode(&in); err != nil {
					return operation.Result{}, err
				}
				var store *configcontrol.Store
				if db != nil {
					st, stErr := configcontrol.NewStore(db, configcontrol.StoreOptions{})
					if stErr != nil {
						return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, stErr.Error(), stErr)
					}
					store = st
				}
				res, err := appconfig.ExecuteLegacySecretShred(ctx, configPath, store, in.Path)
				if err != nil {
					return operation.Result{}, operation.ModuleFailure[configcontrol.ErrorCode](err)
				}
				if db != nil {
					recorder := turnstore.NewOwnerActionRecorder(db)
					_ = recorder.RecordOwnerAction(ctx, &principal.OwnerAction{
						Action:    "secrets.shred-legacy",
						Principal: principal.OwnerID,
						Tool:      "secrets.shred-legacy",
						Account:   strings.Join(res.Shredded, ","),
					}, fmt.Sprintf("count-%d", res.Count), time.Now().UTC())
				}
				return operation.JSONResult(res)
			},
		},
	}
}

func buildRestoreVaultVerifier(cfg *appconfig.Config, dbPath string, identity *appdevice.ServerIdentity) storage.VaultVerifier {
	if cfg == nil {
		return nil
	}
	return func(ctx context.Context, restoredDB *sql.DB) (int, error) {
		return configcontrol.VerifyVaultDBWithKEK(ctx, restoredDB, func() ([]byte, error) {
			id := identity
			if id == nil && dbPath != "" {
				loaded, err := appdevice.LoadOrCreateIdentity(filepath.Dir(dbPath))
				if err != nil {
					return nil, err
				}
				id = loaded
			}
			var derive func() ([]byte, error)
			if id != nil {
				derive = id.DeriveSecretVaultKEK
			}
			return secret.ResolveMasterKEKWithDefault(cfg.MasterKeyRef, derive)
		})
	}
}

func openCLIHaltService(cfg *appconfig.Config, db *sql.DB) (*halt.Service, error) {
	if cfg == nil || db == nil {
		return nil, invalidOptions("halt service requires a config and database")
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	constMod, err := buildConstitutionModule(&constitutionModuleWiring{
		cfg:      cfg.Constitution,
		dataRoot: dataRoot,
		db:       db,
		loc:      ownerLocation(cfg),
		now:      time.Now,
		logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return nil, err
	}
	return halt.NewService(&halt.ServiceOptions{
		Store:        halt.NewStore(db, time.Now),
		Constitution: &appConstitutionHaltBridge{svc: constMod.Service()},
	})
}

func runAuraStopCommand(cmd *cobra.Command, gf *GlobalFlags, reason string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	configPath := ""
	if gf != nil {
		configPath = gf.ConfigPath
	}
	loaded, err := appconfig.Load(configPath)
	if err != nil {
		return err
	}
	db, err := openStorage(ctx, loaded.Config)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	svc, err := openCLIHaltService(loaded.Config, db)
	if err != nil {
		return err
	}
	reason = cmp.Or(strings.TrimSpace(reason), "cli_stop")
	if _, err := svc.Stop(ctx, principal.OwnerID, "cli", reason); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "Aura is stopped. Resume it with 'aura resume' or in Settings, Safety.")
	return err
}

func runAuraResumeCommand(cmd *cobra.Command, gf *GlobalFlags) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	configPath := ""
	if gf != nil {
		configPath = gf.ConfigPath
	}
	loaded, err := appconfig.Load(configPath)
	if err != nil {
		return err
	}
	db, err := openStorage(ctx, loaded.Config)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	svc, err := openCLIHaltService(loaded.Config, db)
	if err != nil {
		return err
	}
	res, err := svc.Resume(ctx, principal.OwnerID)
	if err != nil {
		return err
	}
	if res.ConstitutionStillHalted {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "Owner stop cleared, but constitution halt is still active.")
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "Aura has resumed.")
	return err
}

const operationEstateOpen = "estate.open"

func estateCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: "estate", Summary: "Open the data left for trusted people"},
		Descriptors: []operation.Descriptor{{
			ID:          operationEstateOpen,
			Summary:     "Save the chosen data from a backup with the printed parts",
			Description: "Reads a copy of a backup, checks the parts the owner handed out and saves what was chosen for those people to a file. Nothing is changed or erased.",
			Exposure:    operation.ExposureHost,
			Risk:        operation.RiskRead,
			Commit:      operation.CommitNone,
			Params: []operation.Param{
				{Name: "backup", Kind: operation.KindString, Required: true, Summary: "backup folder to read"},
				{Name: "parts", Kind: operation.KindString, Required: true, Summary: "text file with one printed part per line"},
				{Name: "out", Kind: operation.KindString, Required: true, Summary: "new file to save the data in (.tar)"},
			},
			Output: operation.Output{
				Kind:   operation.OutputRecord,
				Fields: []operation.OutputField{{Name: "file"}, {Name: "bytes"}},
			},
		}},
	}
}

func estateBindings(cfg *appconfig.Config, logger *slog.Logger) []operation.Binding {
	return []operation.Binding{{ID: operationEstateOpen, Handle: func(ctx context.Context, call *operation.Call) (operation.Result, error) {
		var in struct {
			Backup string `json:"backup"`
			Parts  string `json:"parts"`
			Out    string `json:"out"`
		}
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid input")
		}
		if cfg == nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "opening needs a configuration")
		}
		size, err := openEstateBackup(ctx, cfg, logger, in.Backup, in.Parts, in.Out)
		if err != nil {
			return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
		}
		data, err := json.Marshal(map[string]any{"file": in.Out, "bytes": size})
		if err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode result")
		}
		return operation.Result{Data: data}, nil
	}}}
}

const maxEstatePartsFileBytes = 64 << 10

func readEstateParts(path string) ([]constitution.ShareEnvelope, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxEstatePartsFileBytes {
		return nil, fault.New(constitution.ErrorCodeInvalidArgument, "the parts file must be a small text file")
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the person on the host names the file
	if err != nil {
		return nil, err
	}
	var texts []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			texts = append(texts, line)
		}
	}
	return parseEstateShares(texts)
}

// openEstateBackup works on a throwaway copy of the backup, so neither the
// backup nor the live data is touched. The files themselves are not part of a
// backup and are read from the data folder.
func openEstateBackup(ctx context.Context, cfg *appconfig.Config, logger *slog.Logger, backupDir, partsPath, outPath string) (size int64, err error) {
	shares, err := readEstateParts(partsPath)
	if err != nil {
		return 0, err
	}
	_, artifactRoot, _, err := storage.ResolvePaths(&cfg.Storage)
	if err != nil {
		return 0, err
	}
	// The working copy holds the whole database and its keys, so it stays off
	// whatever drive the result is written to.
	work, err := os.MkdirTemp("", "estate-open-*")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(work) }()

	copyCfg := cfg.Storage
	copyCfg.Path = work
	copyCfg.BackupDirectory = filepath.Join(work, "backups")
	if _, err := storage.Restore(ctx, backupDir, artifactRoot, filepath.Join(work, storage.LiveDatabaseFilename), storage.RestoreOptions{Exact: true}); err != nil {
		return 0, err
	}
	db, err := storage.OpenAndMigrate(ctx, &copyCfg, Migrations())
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()

	archiveMod, err := buildArchiveModule(&archiveModuleWiring{
		cfg: cfg.Archive, dataRoot: work, artifactRoot: artifactRoot, db: db, now: time.Now, logger: logger,
		vault: resolvedAllSecrets(cfg),
	})
	if err != nil {
		return 0, err
	}
	mod, err := constitution.New(&constitution.ModuleDeps{
		Config: cfg.Constitution, DB: db, DataRoot: work, Logger: logger, Now: time.Now,
		EstateData: &appEstateData{db: db, archive: archiveMod.Service(), logger: logger, workDir: work},
	})
	if err != nil {
		return 0, err
	}

	out, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the person on the host names the file
	if err != nil {
		return 0, err
	}
	defer func() {
		err = errors.Join(err, out.Close())
		if err != nil {
			_ = os.Remove(outPath)
		}
	}()
	if err := mod.Service().OpenEstateOffline(ctx, principal.OwnerID, shares, out); err != nil {
		return 0, err
	}
	info, err := out.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
