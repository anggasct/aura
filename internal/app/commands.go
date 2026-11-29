package app

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	policyapproval "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/clikit"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/effect"
	effectops "github.com/anggasct/aura/internal/platform/effect/ops"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	principalops "github.com/anggasct/aura/internal/platform/principal/ops"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
	workspaceops "github.com/anggasct/aura/internal/platform/workspace/ops"
)

type GlobalFlags struct {
	ConfigPath string
	LogLevel   string
	LogFormat  string
}

func NewUsageError(err error) error {
	return clikit.NewUsageError(err)
}

func IsInterrupted(err error) bool {
	return errors.Is(err, terminal.ErrInterrupted)
}

func ExitCode(root *cobra.Command, args []string, err error) int {
	if err == nil {
		return 0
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
	root.AddCommand(storage.Commands(storageOpener(gf))...)
	root.AddCommand(shellexec.Commands(NewUsageError)...)
	mountOperationCommands(root, gf)
}

func loadCommandConfig(cmd *cobra.Command, gf *GlobalFlags) (appconfig.LoadResult, *slog.Logger, error) {
	result, err := appconfig.Load(gf.ConfigPath)
	if err != nil {
		return appconfig.LoadResult{}, nil, err
	}
	level, format := resolveLogging(cmd, result.Config)
	logger, err := logging.Setup(level, format, cmd.ErrOrStderr())
	if err != nil {
		return appconfig.LoadResult{}, nil, err
	}
	logConfigResult(cmd.Context(), logger, &result)
	return result, logger, nil
}

func storageOpener(gf *GlobalFlags) storage.CommandOpener {
	return func(cmd *cobra.Command, needDB bool, fn func(ctx context.Context, env *storage.CommandEnv) error) error {
		if !needDB {
			result, logger, err := loadCommandConfig(cmd, gf)
			if err != nil {
				return err
			}
			return fn(cmd.Context(), &storage.CommandEnv{
				Logger:     logger,
				Config:     &result.Config.Storage,
				Migrations: Migrations(),
			})
		}
		result, err := appconfig.Load(gf.ConfigPath)
		if err != nil {
			return err
		}
		return withApp(cmd, &commandInput{result: &result}, func(ctx context.Context, app *App) error {
			return fn(ctx, &storage.CommandEnv{
				Logger:     app.logger,
				Config:     &result.Config.Storage,
				DB:         app.db,
				Migrations: Migrations(),
			})
		})
	}
}

type registryPersonaChecker struct {
	registry *auraagent.Registry
}

func (c registryPersonaChecker) Exists(personaID string) bool {
	_, ok := c.registry.Lookup(personaID)
	return ok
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

func operationCatalogs() []operation.Catalog {
	return []operation.Catalog{
		agentops.AgentsCatalog(),
		principalops.APIKeyCatalog(),
		agentops.BindingsCatalog(),
		broadcast.Catalog(),
		child.Catalog(),
		effectops.Catalog(),
		principalops.GrantsCatalog(),
		handoff.Catalog(),
		codeexec.Catalog(),
		schedule.Catalog(),
		knowledge.Catalog(),
		mcp.Catalog(),
		memory.Catalog(),
		model.Catalog(),
		principalops.OwnerCatalog(),
		principalops.PairingCatalog(),
		personaeval.Catalog(),
		plugin.Catalog(),
		principalops.PrincipalCatalog(),
		profile.Catalog(),
		skills.Catalog(),
		gitsync.Catalog(),
		usage.Catalog(),
		workflow.Catalog(),
		workspaceops.Catalog(),
	}
}

func operationGroupEnabled(cfg *appconfig.Config, group string) bool {
	switch group {
	case child.GroupName:
		return cfg.Children != nil && cfg.Children.Enabled
	case memory.GroupName:
		return cfg.Memory.Enabled
	case profile.GroupName:
		return cfg.Profile != nil && cfg.Profile.Enabled
	case skills.GroupName:
		return cfg.Skills != nil && cfg.Skills.Enabled
	}
	return true
}

func enabledOperationCatalogs(cfg *appconfig.Config) []operation.Catalog {
	catalogs := operationCatalogs()
	return slices.DeleteFunc(catalogs, func(catalog operation.Catalog) bool {
		return !operationGroupEnabled(cfg, catalog.Group.Name)
	})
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
		for i := range catalogs {
			root.AddCommand(refusedGroup(catalogs[i].Group, err))
		}
		return
	}
	root.AddCommand(commands...)
}

func refusedGroup(group operation.Group, cause error) *cobra.Command {
	return &cobra.Command{
		Use:                group.Name,
		Short:              group.Summary,
		DisableFlagParsing: true,
		RunE:               func(*cobra.Command, []string) error { return cause },
	}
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
		result, err := appconfig.Load(gf.ConfigPath)
		if err != nil {
			return err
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

func buildPrincipalOperations(
	cfg *appconfig.Config,
	db *sql.DB,
	logger *slog.Logger,
	turns *turnstore.TurnStore,
	registry *auraagent.Registry,
	liveRuns principal.LiveRunCanceller,
	artifactRoot string,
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
		ArtifactRoot: artifactRoot,
		CollectBlobs: collectErasedBlobs,
	})
}

func (a *App) commandOperations(ctx context.Context) (*operation.Registry, error) {
	cfg := a.result.Config
	jobs, err := schedule.NewSQLiteStore(a.db)
	if err != nil {
		return nil, err
	}
	service, err := schedule.NewService(jobs)
	if err != nil {
		return nil, err
	}
	operations, err := schedule.NewOperations(&schedule.OperationDeps{
		Config:  cfg.Scheduler,
		Store:   jobs,
		Service: service,
		Starter: a.runtime,
		WorkflowChecker: func(ctx context.Context, id string) error {
			return checkScheduledWorkflow(ctx, cfg, a.db, id)
		},
		WebTools: webToolsOfPersona(func() (*auraagent.Registry, error) { return buildAgentRegistry(cfg) }),
		Owner:    &cfg.Broadcast,
	})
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
	memoryOperations := memory.UnavailableOperations()
	if a.memory != nil {
		memoryOperations, err = memory.NewOperations(&memory.OperationDeps{
			Service: a.memory,
			Logger:  a.logger,
		})
		if err != nil {
			return nil, err
		}
	}
	profileOperations := profile.UnavailableOperations()
	if a.profile != nil {
		profileOperations, err = profile.NewOperations(&profile.OperationDeps{Service: a.profile})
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
	reconcilers, err := buildEffectReconcilers(a.db, effects.Journal(), nil)
	if err != nil {
		return nil, err
	}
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
		Secrets: slices.Concat(configuredToolSecrets(cfg.Tools), githubCredentialSecrets(cfg), activePluginSecrets(ctx, cfg, a.db)),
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
	broadcaster, err := newCLIBroadcaster(&cfg.Broadcast, broadcastStore, a.runtime)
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
	handoffDeps := handoffOperationDeps(cfg, a.db, handoffStore, agentRegistry, a.logger)
	handoffOperations, err := handoff.NewOperations(&handoffDeps)
	if err != nil {
		return nil, err
	}
	childOperations := child.UnavailableOperations()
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
		childOperations, err = child.NewOperations(&child.OperationDeps{
			Store:    childStore,
			Registry: childRegistry,
			Runs:     childRuns,
		})
		if err != nil {
			return nil, err
		}
	}
	mcpRegistry, err := mcp.NewSQLiteTrustRegistry(a.db)
	if err != nil {
		return nil, err
	}
	mcpOperations, err := mcp.NewOperations(&mcp.OperationDeps{
		Servers:  configuredMCPServers(cfg),
		Registry: mcpRegistry,
	})
	if err != nil {
		return nil, err
	}
	pluginOperations := plugin.UnavailableOperations()
	if a.plugins != nil {
		pluginOperations, err = plugin.NewOperations(&plugin.OperationDeps{
			Service: a.plugins,
			Audit:   &pluginAuditAdapter{db: a.db},
		})
		if err != nil {
			return nil, err
		}
	}
	skillsOperations := skills.UnavailableOperations()
	if a.skillsEngine != nil {
		skillsOperations, err = skills.NewOperations(&skills.OperationDeps{
			Engine:      a.skillsEngine,
			DefaultRoot: a.skillsRoot,
		})
		if err != nil {
			return nil, err
		}
	}
	workspaceOperations := workspaceops.NewOperations(workspace.NewTaintStore(a.db))
	agentOperations, err := agentops.NewOperations(&agentops.OperationDeps{
		Registry: agentRegistry,
		Accounts: channelAccounts(&cfg.Channels),
		Bindings: cfg.Bindings,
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
	priceReg, err := openPriceRegistry(ctx, a.logger, cfg, a.result.Path)
	if err != nil {
		return nil, err
	}
	usageLedger, err := usage.NewTurnLedger(cfg.Usage, cfg.Access, a.db, priceReg, a.logger)
	if err != nil {
		return nil, err
	}
	usageOperations, err := usage.NewOperations(&usage.OperationDeps{
		Logger: a.logger,
		Ledger: usageLedger,
		Prices: priceReg,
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
	bindings := slices.Concat(
		agentOperations.Bindings(),
		broadcastOperations.Bindings(),
		childOperations.Bindings(),
		effectOperations.Bindings(),
		handoffOperations.Bindings(),
		interpreterOperations.Bindings(),
		operations.Bindings(),
		knowledgeOperations.Bindings(),
		mcpOperations.Bindings(),
		memoryOperations.Bindings(),
		modelOperations.Bindings(),
		personaOperations.Bindings(),
		pluginOperations.Bindings(),
		principalOperations.Bindings(),
		profileOperations.Bindings(),
		skillsOperations.Bindings(),
		syncOperations.Bindings(),
		usageOperations.Bindings(),
		workflowOperations.Bindings(),
		workspaceOperations.Bindings(),
	)
	return operation.NewRegistry(operationCatalogs(), bindings, &operation.Deps{
		DB:        a.db,
		Effects:   effects,
		Tools:     lookup,
		Files:     operationFileDeps(cfg, a.db, artifactRoot),
		Logger:    a.logger,
		Confirmer: confirmer,
	})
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
