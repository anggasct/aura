package app

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel/metric"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/httpchat"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/channels/matrix"
	"github.com/anggasct/aura/internal/channels/terminal"
	gatewaywebhook "github.com/anggasct/aura/internal/channels/webhook"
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
	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/devices"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/handoff"
	imagegenmod "github.com/anggasct/aura/internal/modules/imagegen"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/mcp"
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
	nodeclientdesktop "github.com/anggasct/aura/internal/nodeclient/desktop"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	"github.com/anggasct/aura/internal/platform/appdevice"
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
	platformimagegen "github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	auraregistry "github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	securityops "github.com/anggasct/aura/internal/platform/security/ops"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	storageops "github.com/anggasct/aura/internal/platform/storage/ops"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
	"github.com/anggasct/aura/internal/platform/workspace"
	workspaceops "github.com/anggasct/aura/internal/platform/workspace/ops"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

type BuildMetadata struct {
	Version      string
	Commit       string
	Date         string
	Profile      string
	Capabilities []string
}

func BuildInfo() (BuildMetadata, error) {
	info, err := capability.CurrentBuild()
	if err != nil {
		return BuildMetadata{}, fmt.Errorf("capability: %w", err)
	}
	return BuildMetadata{
		Version:      version,
		Commit:       commit,
		Date:         date,
		Profile:      string(info.Profile()),
		Capabilities: info.CompiledCapabilities(),
	}, nil
}

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeStopTimeout     ErrorCode = "stop_timeout"
)

type Surface string

const (
	SurfaceServer  Surface = "server"
	SurfaceChat    Surface = "chat"
	SurfaceCommand Surface = "command"
)

type Part string

const (
	PartDurable   Part = "durable"
	PartWorkflows Part = "workflows"
	PartModels    Part = "models"
	PartKnowledge Part = "knowledge"
	PartMemory    Part = "memory"
	PartProfile   Part = "profile"
	PartPlugins   Part = "plugins"
	PartSkills    Part = "skills"
)

type Options struct {
	Surface   Surface
	Config    *appconfig.LoadResult
	LogLevel  string
	LogFormat string
	LogOutput io.Writer
	SafeMode  bool
	Server    ServerOptions
	Chat      ChatOptions
	Command   CommandOptions
}

type CommandOptions struct {
	Parts []Part
}

type ServerOptions struct {
	Host                sandbox.HostPreparation
	HostErr             error
	AstralIPCFD         int64
	AstralIPCFDSet      bool
	AstralDriver        nodeclientdesktop.NativeDriver
	OnRestoreVerifyFail func(error)
}

type ChatOptions struct {
	In         io.Reader
	Out        io.Writer
	Diag       io.Writer
	SessionID  string
	Persona    string
	Project    string
	Plain      bool
	NoColor    bool
	Interrupts <-chan os.Signal
}

type ChatCommandFlags struct {
	Plain     bool
	SessionID string
	Persona   string
	Project   string
}

type StatusCommandFlags struct {
	AsJSON  bool
	Offline bool
	Probe   string
}

type appState int

const (
	appReady appState = iota
	appRunning
	appRan
	appClosed
)

type App struct {
	surface      Surface
	group        *server.LifecycleGroup
	builtin      *harness.BrokerExecutor
	serve        func(ctx context.Context) error
	logger       *slog.Logger
	db           *sql.DB
	turns        *turnstore.TurnStore
	result       *appconfig.LoadResult
	runtime      durable.Runtime
	interpreter  *workflow.Interpreter
	models       *model.Registry
	knowledge    *knowledge.Service
	memory       *memory.Service
	profile      *profile.Service
	profileStore *profile.SQLiteStore
	plugins      *plugin.Service
	skillsEngine *skills.Engine
	skillsRoot   string
	probe        *health.ProbeServer
	httpChat     *httpchat.Server
	appServer    *appchannel.Server
	appDevices   *appdevice.Store
	desktopSvc   *desktop.Service
	views        *canvas.Service

	mu    sync.Mutex
	state appState
}

func Build(ctx context.Context, opts *Options) (*App, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	b := newBuild(opts)
	for _, step := range b.phases(ctx) {
		if err := step(); err != nil {
			if b.group != nil {
				_ = b.group.Stop(ctx)
			}
			return nil, err
		}
	}
	var probe *health.ProbeServer
	var httpChat *httpchat.Server
	var appServer *appchannel.Server
	var appDevices *appdevice.Store
	var desktopSvc *desktop.Service
	var views *canvas.Service
	if b.server != nil {
		probe = b.server.probe
		httpChat = b.server.httpChat
		appServer = b.server.appServer
		appDevices = b.server.appStore
		if b.server.canvasMod != nil {
			views = b.server.canvasMod.Service()
		}
		if b.server.desktopMod != nil {
			desktopSvc = b.server.desktopMod.Service()
		}
	}
	return &App{
		surface: opts.Surface, group: b.group, builtin: b.builtin, serve: b.serve,
		logger: b.logger, db: b.db, turns: b.turns, result: b.result,
		runtime: b.runtime, interpreter: b.interpreter, models: b.models, knowledge: b.knowledge, memory: b.memory, profile: b.profile, profileStore: b.profileStore,
		plugins: b.plugins, skillsEngine: b.skillsEngine, skillsRoot: b.skillsRoot,
		probe: probe, httpChat: httpChat, appServer: appServer, appDevices: appDevices, desktopSvc: desktopSvc, views: views,
	}, nil
}

func (a *App) Run(ctx context.Context) error {
	if a.surface == SurfaceCommand {
		return fault.New(ErrorCodeInvalidArgument, "surface command has no main loop")
	}
	a.mu.Lock()
	if a.state != appReady {
		a.mu.Unlock()
		return fault.New(ErrorCodeInvalidArgument, "app was already run or closed")
	}
	a.state = appRunning
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.state = appRan
		a.mu.Unlock()
	}()
	if err := a.group.Start(ctx); err != nil {
		return err
	}
	return a.serve(ctx)
}

func (a *App) Close(ctx context.Context) error {
	a.mu.Lock()
	if a.state == appRunning {
		a.mu.Unlock()
		return fault.New(ErrorCodeInvalidArgument, "app is still running")
	}
	a.state = appClosed
	a.mu.Unlock()
	return a.group.Stop(ctx)
}

func RunServer(cmd *cobra.Command, gf *GlobalFlags) error {
	if gf == nil {
		gf = &GlobalFlags{}
	}
	ctx := cmd.Context()
	startup, err := prepareHostThenLoad(gf.ConfigPath, sandbox.PrepareHost, appconfig.Load)
	if err != nil {
		return err
	}
	safeMode := gf.SafeMode || os.Getenv("AURA_SAFE_MODE") == "1"
	dbLock, restoreState, prepErr := PrepareDatabaseBeforeOpen(ctx, &startup.config, &PrepareDBOptions{
		Migrations: Migrations(),
	})
	if prepErr != nil {
		return prepErr
	}
	if dbLock != nil {
		defer func() { _ = dbLock.Release() }()
	}
	earlyVaultCleanup, overlayErr := applyStartupConfigOverlay(ctx, &startup.config, safeMode)
	if overlayErr != nil {
		handleRestoreBootFailure(ctx, &startup.config, restoreState, overlayErr)
		return overlayErr
	}
	defer earlyVaultCleanup()
	runCtx, cancelRun := context.WithCancelCause(ctx)
	defer cancelRun(nil)
	level, format := resolveLogging(cmd, startup.config.Config)
	built, err := Build(ctx, &Options{
		Surface:   SurfaceServer,
		Config:    &startup.config,
		LogLevel:  level,
		LogFormat: format,
		LogOutput: os.Stderr,
		SafeMode:  safeMode,
		Server: ServerOptions{
			Host:                startup.host,
			HostErr:             startup.hostErr,
			AstralIPCFD:         gf.AstralIPCFD,
			AstralIPCFDSet:      gf.AstralIPCFD >= 0,
			OnRestoreVerifyFail: cancelRun,
		},
	})
	if err != nil {
		handleRestoreBootFailure(ctx, &startup.config, restoreState, err)
		return err
	}
	if dbLock != nil {
		_ = dbLock.DowngradeShared()
	}
	runErr := runAndClose(runCtx, built)
	verifyCause := context.Cause(runCtx)
	if fault.HasCode(verifyCause, storage.ErrorCodeRestoreFailed) {
		if dbLock != nil {
			_ = dbLock.UpgradeExclusive()
		}
		handleRestoreBootFailure(ctx, &startup.config, restoreState, verifyCause)
		return verifyCause
	}
	if runErr != nil && !errors.Is(runErr, server.ErrRestartRequested) {
		if dbLock != nil {
			_ = dbLock.UpgradeExclusive()
		}
		handleRestoreBootFailure(ctx, &startup.config, restoreState, runErr)
	}
	return runErr
}

func RunChat(cmd *cobra.Command, gf *GlobalFlags, flags ChatCommandFlags) error {
	if gf == nil {
		gf = &GlobalFlags{}
	}
	ctx := cmd.Context()
	result, err := appconfig.Load(gf.ConfigPath)
	if err != nil {
		return err
	}
	safeMode := gf.SafeMode || os.Getenv("AURA_SAFE_MODE") == "1"
	dbLock, _, prepErr := PrepareDatabaseBeforeOpen(ctx, &result, &PrepareDBOptions{
		Migrations: Migrations(),
	})
	if prepErr != nil {
		return prepErr
	}
	if dbLock != nil {
		defer func() { _ = dbLock.Release() }()
	}
	earlyVaultCleanup, overlayErr := applyStartupConfigOverlay(ctx, &result, safeMode)
	if overlayErr != nil {
		return overlayErr
	}
	defer earlyVaultCleanup()
	level, format := resolveLogging(cmd, result.Config)
	built, err := Build(ctx, &Options{
		Surface:   SurfaceChat,
		Config:    &result,
		LogLevel:  level,
		LogFormat: format,
		LogOutput: os.Stderr,
		SafeMode:  safeMode,
		Chat: ChatOptions{
			In:         os.Stdin,
			Out:        os.Stdout,
			Diag:       os.Stderr,
			SessionID:  flags.SessionID,
			Persona:    flags.Persona,
			Project:    flags.Project,
			Plain:      flags.Plain,
			NoColor:    os.Getenv("NO_COLOR") != "",
			Interrupts: interruptsFromContext(ctx),
		},
	})
	if err != nil {
		return err
	}
	if dbLock != nil {
		_ = dbLock.DowngradeShared()
	}
	return runAndClose(ctx, built)
}

func RunStatus(cmd *cobra.Command, gf *GlobalFlags, flags StatusCommandFlags) error {
	return runStatusCommand(cmd, gf, flags, sandbox.Negotiate)
}

func runStatusCommand(cmd *cobra.Command, gf *GlobalFlags, flags StatusCommandFlags, negotiate func() (sandbox.Primitives, error)) error {
	if gf == nil {
		gf = &GlobalFlags{}
	}
	loaded, err := appconfig.Load(gf.ConfigPath)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	if !gf.SafeMode && os.Getenv("AURA_SAFE_MODE") != "1" {
		cleanup := applyReadOnlyConfigOverlay(cmd.Context(), &loaded)
		defer cleanup()
	}
	if flags.Probe != "" {
		if flags.Offline || flags.AsJSON {
			return clikit.NewExitCodeError(health.ExitCommand, errors.New("--probe cannot be combined with --offline or --json"))
		}
		return health.RunProcessProbe(cmd.Context(), cmd.OutOrStdout(), loaded.Config.Health.Listen, flags.Probe)
	}
	return runStatus(cmd, loaded.Config, loaded.CapabilityReport, negotiate, flags.Offline, flags.AsJSON, defaultProcessProbe)
}

type DoctorCommandFlags struct {
	CheckID string
	AsJSON  bool
}

func RunDoctor(cmd *cobra.Command, gf *GlobalFlags, flags DoctorCommandFlags) error {
	return runDoctorCommand(cmd, gf, flags, sandbox.Negotiate)
}

func runDoctorCommand(cmd *cobra.Command, gf *GlobalFlags, flags DoctorCommandFlags, negotiate func() (sandbox.Primitives, error)) error {
	if gf == nil {
		gf = &GlobalFlags{}
	}
	ctx := cmd.Context()
	loaded, err := appconfig.Load(gf.ConfigPath)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	interpreterChecks, err := interpreterStatusChecks(loaded.Config, loaded.CapabilityReport)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	browserChecks, err := browserStatusChecks(loaded.Config, loaded.CapabilityReport)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	knowledgeChecks, err := knowledgeStatusChecks(loaded.Config)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	interpreterChecks = slices.Concat(interpreterChecks, browserChecks, knowledgeChecks, lspStatusChecks(loaded.Config))
	registry, err := buildHealthRegistry(loaded.Config, mapCapabilityStatuses(loaded.CapabilityReport), localSandboxSupport(negotiate), defaultProcessProbe, interpreterChecks...)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	findings := registry.Evaluate(ctx)
	if flags.CheckID != "" {
		filtered := health.FilterFindingsByCheck(findings, flags.CheckID)
		if len(filtered) == 0 {
			if !registry.HasCheck(flags.CheckID) {
				return clikit.NewExitCodeError(health.ExitCommand, fmt.Errorf("unknown health check %q (available: %s)", flags.CheckID, strings.Join(registry.CheckIDs(), ", ")))
			}
			return clikit.NewExitCodeError(health.ExitCommand, fmt.Errorf("no findings for check %q", flags.CheckID))
		}
		findings = filtered
	}
	out := cmd.OutOrStdout()
	if flags.AsJSON {
		if findings == nil {
			findings = []health.Finding{}
		}
		status := health.WorstStatus(findings)
		if status == "" {
			status = health.StatusUp
		}
		raw, err := json.MarshalIndent(map[string]any{
			"status":   string(status),
			"findings": findings,
		}, "", "  ")
		if err != nil {
			return clikit.NewExitCodeError(health.ExitCommand, err)
		}
		if _, err := out.Write(append(raw, '\n')); err != nil {
			return err
		}
		return health.DoctorExit(findings)
	}
	for i := range findings {
		if _, err := fmt.Fprintln(out, health.FormatDoctorFinding(&findings[i])); err != nil {
			return err
		}
	}
	return health.DoctorExit(findings)
}

func ConfigSchema(out io.Writer) error {
	schema, err := appconfig.Schema()
	if err != nil {
		return err
	}
	_, err = out.Write(schema)
	return err
}

func ValidateConfig(cfg *appconfig.Config) error {
	return validateLoadedConfig(cfg)
}

func validateLoadedConfig(cfg *appconfig.Config) error {
	registry, err := buildAgentRegistry(cfg)
	if err != nil {
		return err
	}
	if _, err := auraagent.NewRouter(registry, channelAccounts(&cfg.Channels), cfg.Bindings); err != nil {
		return err
	}
	return nil
}

func ConfigCheck(cmd *cobra.Command, gf *GlobalFlags) error {
	if gf == nil {
		gf = &GlobalFlags{}
	}
	result, err := appconfig.Load(gf.ConfigPath)
	if err != nil {
		return err
	}
	if err := validateLoadedConfig(result.Config); err != nil {
		return err
	}
	level, format := resolveLogging(cmd, result.Config)
	logger, err := logging.Setup(level, format, cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	logConfigResult(cmd.Context(), logger, &result)
	registry, err := buildAgentRegistry(result.Config)
	if err != nil {
		return err
	}
	logRetiredConfigRefs(cmd.Context(), result.Config, registry, logger)
	label := "defaults"
	if result.Path != "" {
		label = filepath.Base(result.Path)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "config ok: %s\n", label)
	return err
}

func runAndClose(ctx context.Context, app *App) error {
	return closeAfter(ctx, app, app.Run(ctx))
}

func closeAfter(ctx context.Context, app *App, err error) error {
	closeErr := app.Close(ctx)
	if errors.Is(err, server.ErrRestartRequested) {
		if closeErr != nil && app.logger != nil {
			app.logger.ErrorContext(ctx, "app close failed during restart", "component", "app", "error", closeErr)
		}
		if ctx.Err() != nil {
			return closeErr
		}
	}
	switch {
	case closeErr == nil:
		return err
	case err == nil:
		return closeErr
	default:
		return errors.Join(err, closeErr)
	}
}

type commandInput struct {
	result *appconfig.LoadResult
	parts  []Part
}

func withApp(cmd *cobra.Command, in *commandInput, body func(ctx context.Context, app *App) error) error {
	if in == nil || in.result == nil || in.result.Config == nil {
		return invalidOptions("command input must carry a loaded config")
	}
	ctx := cmd.Context()
	level, format := resolveLogging(cmd, in.result.Config)
	built, err := Build(ctx, &Options{
		Surface:   SurfaceCommand,
		Config:    in.result,
		LogLevel:  level,
		LogFormat: format,
		LogOutput: cmd.ErrOrStderr(),
		Command:   CommandOptions{Parts: in.parts},
	})
	if err != nil {
		return err
	}
	return closeAfter(ctx, built, body(ctx, built))
}

func validateOptions(opts *Options) error {
	switch {
	case opts == nil:
		return invalidOptions("options must not be nil")
	case opts.Config == nil || opts.Config.Config == nil:
		return invalidOptions("config must not be nil")
	case opts.Surface != SurfaceServer && opts.Surface != SurfaceChat && opts.Surface != SurfaceCommand:
		return invalidOptions("surface " + string(opts.Surface) + " is not supported")
	case opts.LogOutput == nil:
		return invalidOptions("log output must not be nil")
	case opts.Surface == SurfaceChat && opts.Chat.In == nil:
		return invalidOptions("chat input must not be nil")
	case opts.Surface == SurfaceChat && opts.Chat.Out == nil:
		return invalidOptions("chat output must not be nil")
	case opts.Surface == SurfaceChat && opts.Chat.Diag == nil:
		return invalidOptions("chat diagnostics output must not be nil")
	case opts.Surface != SurfaceCommand && len(opts.Command.Parts) > 0:
		return invalidOptions("parts are only valid on the command surface")
	}
	return validateParts(opts.Command.Parts)
}

func validateParts(parts []Part) error {
	var seen []Part
	for _, part := range parts {
		switch part {
		case PartDurable, PartWorkflows, PartModels, PartKnowledge, PartMemory, PartProfile, PartPlugins, PartSkills:
		default:
			return invalidOptions("part " + string(part) + " is not supported")
		}
		if slices.Contains(seen, part) {
			return invalidOptions("part " + string(part) + " is listed twice")
		}
		seen = append(seen, part)
	}
	return nil
}

func invalidOptions(detail string) error {
	return fault.New(ErrorCodeInvalidArgument, detail)
}

func logConfigResult(ctx context.Context, logger *slog.Logger, result *appconfig.LoadResult) {
	if result.DefaultGenerated {
		logger.InfoContext(ctx, "using in-memory default configuration", "component", "config")
	}
	for _, key := range result.Warnings {
		logger.WarnContext(ctx, "unrecognized environment variable is ignored", "component", "config", "env", key)
	}
	for _, w := range result.PersonaWarnings {
		logger.WarnContext(ctx, "persona omits tools_policy; inferring all plain tools", "component", "config", "persona_id", w.PersonaID, "path", w.Path, "inferred", w.Inferred)
	}
}

func resolveLogging(cmd *cobra.Command, cfg *appconfig.Config) (level, format string) {
	level, format = cfg.Logging.Level, cfg.Logging.Format
	if cmd == nil {
		return level, format
	}
	if f := cmd.Flags().Lookup("log-level"); f != nil && f.Changed {
		level = f.Value.String()
	}
	if f := cmd.Flags().Lookup("log-format"); f != nil && f.Changed {
		format = f.Value.String()
	}
	return level, format
}

func openStorage(ctx context.Context, cfg *appconfig.Config) (*sql.DB, error) {
	return openStorageWithPath(ctx, cfg, "")
}

func openStorageWithPath(ctx context.Context, cfg *appconfig.Config, configPath string) (*sql.DB, error) {
	kekSource := storage.BackupKEKSourceIdentity
	var extKEKFn func() ([]byte, error)
	if cfg != nil && (!cfg.MasterKeyRef.IsZero() || strings.TrimSpace(os.Getenv(secret.MasterKeyFileEnvVar)) != "") {
		kekSource = storage.BackupKEKSourceExternal
		extKEKFn = func() ([]byte, error) {
			return secret.ResolveMasterKEKWithDefault(cfg.MasterKeyRef, nil)
		}
	}
	db, _, err := storage.OpenAndMigrateWithBackup(ctx, &cfg.Storage, Migrations(), &storage.UpgradeBackupOptions{
		ConfigPath:          configPath,
		AuraVersion:         version,
		KEKSource:           kekSource,
		ExternalKEKResolver: extKEKFn,
		SkipDiskPreflight:   false,
	})
	return db, err
}

func openPriceRegistry(ctx context.Context, logger *slog.Logger, cfg *appconfig.Config, configPath string) (*usage.PriceRegistry, error) {
	reg := usage.NewPriceRegistry()
	if cfg != nil {
		for name := range cfg.Models.Definitions {
			def := cfg.Models.Definitions[name]
			if price, ok := model.PriceFromCapabilities(name, &def.Capabilities); ok {
				if err := reg.Put(price); err != nil {
					return nil, err
				}
			}
		}
		if err := speech.RegisterPrices(&cfg.Speech, reg, time.Unix(0, 0)); err != nil {
			return nil, err
		}
	}
	if err := usage.LoadPrices(ctx, logger, configPath, "", reg); err != nil {
		return nil, err
	}
	return reg, nil
}

type toolWiring struct {
	observer                 toolbroker.Observer
	decider                  toolbroker.ApprovalDecider
	durableApprovals         toolbroker.DurableApprovalBridge
	access                   toolbroker.AccessPolicy
	reachable                func(sessionID string) bool
	fullViewLimit            func(sessionID string) int
	observeTaintRelief       func(ctx context.Context, toolName, relief, outcome string)
	observeTaintedTrustGrant func(ctx context.Context, outcome string)
	resilience               *telemetry.ResilienceRecorder
	observeReadCache         func(ctx context.Context, outcome, domain string)
	actionReviewer           toolbroker.ActionReviewer
	policyPreGate            toolbroker.PolicyPreGate
	remoteExecutor           toolbroker.RemoteExecutor
	observeOutputOffloaded   func(ctx context.Context, toolName string, stored bool)
	observeArtifactInspect   func(ctx context.Context, toolName, outcome string)
}

type toolExecutorInput struct {
	result          *appconfig.LoadResult
	db              *sql.DB
	artifactRoot    string
	logger          *slog.Logger
	wiring          *toolWiring
	events          *turn.EventBus
	clock           durable.Clock
	securityPolicy  *security.Policy
	planReadOnly    func(ctx context.Context, sessionID string) bool
	delegationStore *delegation.Store
	checkpoints     *workspace.CheckpointManager
	projectResolver toolbroker.ProjectResolver
	leaderGate      durable.LeaderGate
}

func newToolBroker(in *toolExecutorInput) (*toolbroker.Broker, *harness.BrokerExecutor, storage.ArtifactStore, error) {
	if in == nil || in.result == nil || in.result.Config == nil || in.wiring == nil {
		return nil, nil, nil, invalidOptions("tool executor input must carry a config result and wiring")
	}
	if in.events == nil {
		return nil, nil, nil, fault.New(turn.ErrorCodeInvalidArgument, "live events publisher must not be nil")
	}
	if in.result.Config.Tools == nil {
		return nil, nil, nil, errors.New("tools configuration is required")
	}
	if in.db == nil {
		return nil, nil, nil, errors.New("storage database is required")
	}
	if in.artifactRoot == "" {
		return nil, nil, nil, errors.New("artifact root is required")
	}
	logger := in.logger
	if logger == nil {
		logger = slog.Default()
	}
	retainedOwners, err := newDurableEffectOwners(in.db)
	if err != nil {
		return nil, nil, nil, err
	}
	journalOpts := []effect.JournalOption{effect.WithRetainedOwners(retainedOwners)}
	if in.result.Config.Delegation.Enabled && in.delegationStore != nil {
		journalOpts = append(journalOpts, effect.WithSettlementHook(&delegationReceiptHook{store: in.delegationStore}))
	}
	if in.leaderGate != nil {
		journalOpts = append(journalOpts, effect.WithLeaderGate(in.leaderGate))
	}
	journal, err := effect.NewJournal(in.db, effect.Options{Logger: logger, Events: in.events, Turns: turnstore.NewTurnStore(in.db)}, journalOpts...)
	if err != nil {
		return nil, nil, nil, err
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		return nil, nil, nil, err
	}
	host := in.result.CapabilityReport.Active()
	artifacts := storage.NewArtifactStore(in.db, in.artifactRoot, int64(in.result.Config.Storage.ArtifactQuota))
	wiring := in.wiring
	var retryCfg toolbroker.RetryConfig
	if in.result.Config.Resilience != nil {
		retryCfg = toolbroker.RetryConfigFromResilience(in.result.Config.Resilience.ToolRetry)
	}
	brokerOpts := &toolbroker.Options{
		Secrets:               configuredToolSecrets(in.result.Config.Tools),
		MaxInlineResultBytes:  in.result.Config.Tools.MaxInlineResultBytes,
		Artifacts:             artifacts,
		Effects:               effects,
		Observer:              wiring.observer,
		ApprovalDecider:       wiring.decider,
		DurableApprovals:      wiring.durableApprovals,
		Access:                wiring.access,
		HostCapabilities:      host,
		ApprovalReachable:     wiring.reachable,
		ApprovalFullViewLimit: wiring.fullViewLimit,
		Clock:                 in.clock,
		Retry:                 retryCfg,
		Resilience:            wiring.resilience,
		WebOnly: toolbroker.WebOnlyLimits{
			Fetches: in.result.Config.Tools.Fetch.WebOnlyFetchesPerRun,
			Queries: in.result.Config.Tools.WebSearch.WebOnlyQueriesPerRun,
		},
		Tainted: toolbroker.TaintedLimits{
			Fetches: in.result.Config.Tools.Fetch.TaintedFetchesPerTurn,
			Queries: in.result.Config.Tools.WebSearch.TaintedQueriesPerTurn,
		},
		ObserveTaintRelief:       wiring.observeTaintRelief,
		ObserveTaintedTrustGrant: wiring.observeTaintedTrustGrant,
		ReadCache:                in.result.Config.Tools.ReadCache,
		ObserveReadCache:         wiring.observeReadCache,
		ActionReviewer:           wiring.actionReviewer,
		PolicyPreGate:            wiring.policyPreGate,
		RemoteExecutor:           wiring.remoteExecutor,
		ProjectResolver:          in.projectResolver,
		SpillPreview:             in.result.Config.Tools.SpillPreview,
		ObserveOutputOffloaded:   wiring.observeOutputOffloaded,
	}
	if in.securityPolicy != nil {
		brokerOpts.ApprovalMode = in.securityPolicy.ApprovalModeFor
		brokerOpts.Unconfined = in.securityPolicy.UnconfinedFor
	}
	if in.db != nil {
		var nowFn func() time.Time
		if in.clock != nil {
			nowFn = in.clock.Now
		}
		brokerOpts.Exceptions = &securityExceptionBrokerAdapter{
			store: security.NewExceptionStore(in.db, nowFn),
		}
	}
	if in.result.Config.Access != nil {
		brokerOpts.StandingGrantTTL = time.Duration(in.result.Config.Access.StandingGrantTTL)
	}
	if in.planReadOnly != nil {
		brokerOpts.PlanningReadOnly = in.planReadOnly
	}
	if in.checkpoints != nil && in.checkpoints.Enabled() {
		turnStore := turnstore.NewTurnStore(in.db)
		checkpoints := in.checkpoints
		brokerOpts.BeforeFirstWorkspaceMutation = func(ctx context.Context, req *toolbroker.ToolRequest) error {
			targets := toolbroker.ResolveCheckpointTargets(req)
			if len(targets) == 0 {
				return nil
			}
			seq, _, seqErr := turnStore.TurnAcceptedSequence(ctx, req.SessionID, req.TurnID)
			if seqErr != nil {
				logger.WarnContext(ctx, "workspace checkpoint turn sequence lookup failed",
					"component", "workspace",
					"session_id", req.SessionID,
					"turn_id", req.TurnID,
					"error", seqErr,
				)
			}
			for i := range targets {
				target := targets[i]
				if target.RootPath == "" {
					continue
				}
				if _, capErr := checkpoints.Capture(ctx, &workspace.CaptureCheckpointRequest{
					SessionID:     req.SessionID,
					TurnID:        req.TurnID,
					ProjectID:     target.ProjectID,
					FolderID:      target.FolderID,
					EventSequence: seq,
					Kind:          workspace.CheckpointKindPreTurn,
					WorkspaceRoot: target.RootPath,
					Label:         "before " + req.ToolName,
				}); capErr != nil {
					logger.WarnContext(ctx, "workspace pre-turn checkpoint capture failed",
						"component", "workspace",
						"session_id", req.SessionID,
						"turn_id", req.TurnID,
						"project_id", target.ProjectID,
						"folder_id", target.FolderID,
						"error", capErr,
					)
				}
			}
			return nil
		}
	}
	broker, err := toolbroker.New(brokerOpts)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, value := range emailAccountSecrets(in.result.Config) {
		broker.RegisterSecret(value)
	}
	if in.result.Config != nil {
		if token, err := in.result.Config.SmartHome.TokenRef.Reference().Resolve(); err == nil {
			if trimmed := strings.TrimRight(token, "\r\n"); trimmed != "" {
				broker.RegisterSecret(trimmed)
			}
		}
	}
	executor, err := harness.NewBrokerExecutor(broker, host)
	if err != nil {
		return nil, nil, nil, err
	}
	return broker, executor, artifacts, nil
}

func emailAccountSecrets(cfg *appconfig.Config) []string {
	if cfg == nil {
		return nil
	}
	return cfg.Channels.Email.SecretValues()
}

type lifecycleStage struct {
	name  string
	start func(ctx context.Context) error
	stop  func(ctx context.Context) error
}

func (s *lifecycleStage) Name() string { return s.name }

func (s *lifecycleStage) Start(ctx context.Context) error {
	if s.start == nil {
		return nil
	}
	return s.start(ctx)
}

func (s *lifecycleStage) Stop(ctx context.Context) error {
	if s.stop == nil {
		return nil
	}
	return s.stop(ctx)
}

type build struct {
	opts        *Options
	result      *appconfig.LoadResult
	cfg         *appconfig.Config
	liveCfg     *atomic.Pointer[appconfig.Config]
	secretVault *secret.Vault
	logCtrl     *logging.Controller
	logger      *slog.Logger
	group       *server.LifecycleGroup

	db               *sql.DB
	turns            *turnstore.TurnStore
	pipeline         *telemetry.Pipeline
	prices           *usage.PriceRegistry
	models           *model.Registry
	runtime          durable.Runtime
	meshMod          *mesh.Module
	workflowMod      *workflow.Module
	childMod         *child.Module
	commandCenterMod *commandcenter.Module
	staffMod         *staff.Module
	limitationMod    *limitation.Module
	shellMod         *shellexec.Module
	personaEvalMod   *personaeval.Module
	codeExecMod      *codeexec.Module
	browserMod       *browser.Module
	compaction       *compaction.Module
	interpreter      *workflow.Interpreter
	knowledge        *knowledge.Service
	memory           *memory.Service
	profile          *profile.Service
	profileStore     *profile.SQLiteStore
	plugins          *plugin.Service
	pluginMod        *plugin.Module
	registryClient   *auraregistry.Client
	skillsEngine     *skills.Engine
	skillsRoot       string
	quarantined      []workflow.Quarantined
	artifactRoot     string
	visionService    *vision.Service
	speechIntake     *speech.Intake
	speechService    *speech.Service
	voiceMod         *voice.Module
	liveVoiceRouter  *discordLiveVoiceRouter

	registry             *auraagent.Registry
	servingDir           *auraagent.ServingDirectory
	botVersionResolver   *lateBotVersionResolver
	readCachePurger      *lateReadCachePurger
	docExclusion         *lateBotDocExclusion
	sessions             turnstore.SessionService
	events               turnstore.EventStore
	taintRecorder        *telemetry.TaintRecorder
	doomLoopRecorder     *telemetry.DoomLoopRecorder
	effortPolicy         *model.EffortPolicyConfig
	effortObserver       func(context.Context, model.EffortDecision)
	microCompactRecorder *telemetry.MicroCompactRecorder
	privacyStats         *privacy.Stats
	privacyLiveCfg       *privacy.LiveConfig
	privacyRecorder      *telemetry.PrivacyRecorder
	microCompactor       harness.MicroCompactor
	workspaceTracker     *workspace.Tracker
	checkpoints          *workspace.CheckpointManager
	projectStore         *workspace.ProjectStore
	projectResolver      *projectTargetResolver
	securityPolicy       *security.Policy
	haltStore            *halt.Store
	haltGate             *halt.CompositeGate
	hooksEngine          *hooks.Engine
	planMod              *plan.Module
	delegationStore      *delegation.Store
	wiring               toolWiring
	liveEvents           *turn.EventBus
	broker               *toolbroker.Broker
	clock                durable.Clock
	bindings             []operation.Binding
	behaviors            []operation.Behavior
	artifacts            storage.ArtifactStore
	builtin              *harness.BrokerExecutor
	routeModel           func(route string) (string, error)
	ledger               *usage.Ledger

	execOpts      []harness.ExecutorOption
	turnHooks     []turn.TurnHook
	outcomeHooks  []turn.OutcomeHook
	toolObservers []toolbroker.ToolObserver
	modules       moduleParts

	executor *harness.Executor

	operationPort  *harness.OperationPort
	engine         *runtimeengine.Engine
	presenceBridge *commandCenterPresenceBridge

	serve func(ctx context.Context) error

	server *serverBuild
	chat   *chatBuild
}

type serverBuild struct {
	channels                 []runtimechannelhost.ChannelPort
	checks                   []health.RegisteredCheck
	approvalAdapters         []approvalAdapter
	durableApprovals         *durableApprovalBridge
	appHub                   *turn.SessionHub
	appIdentity              *appdevice.ServerIdentity
	appVAPID                 *appdevice.VAPIDKey
	appStore                 *appdevice.Store
	appPush                  *appdevice.PushDispatcher
	pushQuietHours           *broadcastQuietHoursPolicy
	appNotifier              *ownerNotifier
	inboxUpdates             *inbox.UpdateStore
	inboxHooks               *inbox.SourceHooks
	appServer                *appchannel.Server
	unclaimedSetupMode       bool
	devicesMod               *devices.Module
	nodesMod                 *nodes.Module
	desktopMod               *desktop.Module
	nodeTransport            *deferredAppNodeTransport
	canvasMod                *canvas.Module
	imageGenMod              *imagegenmod.Module
	talkMod                  *talk.Module
	telephonyMod             *telephony.Module
	avatarMod                *avatar.Module
	federationMod            *federation.Module
	delegationStore          *delegation.Store
	operations               *operation.Registry
	archiveMod               *archive.Module
	constitutionMod          *constitution.Module
	constitutionPreGate      *lateConstitutionPreGate
	constitutionHaltGate     *lateConstitutionHaltGate
	constitutionToolObserver *lateConstitutionToolObserver
	constitutionCeiling      *lateConstitutionCeilingPort
	delegationCancelHook     *lateDelegationCancelHook
	haltSvc                  *halt.Service
	safetySvc                *appSafetyService
	remoteExecutor           *lateRemoteExecutor
	meshMod                  *mesh.Module
	attachmentsMod           *attachments.Module
	emailMailboxes           []*email.Adapter
	matrixAdapter            *matrix.Adapter
	ownerRoute               *approval.OwnerRoute
	workflowRoute            *approval.OwnerRoute
	accessRecorder           *telemetry.AccessRecorder
	commandTurns             *deferredCommandTurns
	commandSkills            *deferredCommandSkills
	hygieneRunnerRef         *atomic.Pointer[storage.HygieneRunner]
	commandOperations        *deferredCommandOperations
	commandDispatcher        *command.Dispatcher
	appOperations            *deferredAppOperations
	mcp                      *mcp.Module
	pluginReconciler         *plugin.PluginReconciler
	personaRecorder          *telemetry.PersonaRecorder
	resilienceRecorder       *telemetry.ResilienceRecorder
	resilienceAlerts         *resilienceAlertBridge
	resilienceEscalation     *resilienceEscalationBridge
	resilienceDispatcher     *resilience.TransitionDispatcher
	resilienceOnTransition   func(resilience.TransitionEvent)
	durableConfig            *runtimeengine.DurableConfig
	host                     *runtimeengine.Host
	broadcastRuntime         durable.Runtime
	hostedHandlers           []string
	broadcastMod             *broadcast.Module
	scheduleMod              *schedule.Module
	proactiveMod             *proactive.Module
	smarthomeMod             *smarthome.Module
	smarthomeConfigCtrlRef   atomic.Pointer[appconfig.ControlService]
	homeCoalescer            *appchannel.HomeEventCoalescer
	purchasesMod             *purchases.Module
	ambientMod               *ambient.Module
	meetingsMod              *meetings.Module
	selfImproveMod           *selfimprove.Module
	reviewerMod              *reviewer.Module
	actionReviewer           *lateActionReviewer
	reviewerUndo             *lateReviewerUndo
	reminderAnswerer         *lateReminderAnswerer
	appServerRef             atomic.Pointer[appchannel.Server]
	approvalSettlement       *compositeApprovalSettlementHook
	goalsMod                 *goals.Module
	goalWorkflows            *lateGoalWorkflowPort
	scheduleRoutines         *lateScheduleRoutinePort
	savedViewRenewal         *lateSavedViewRenewal
	scheduledWorkflows       *scheduleWorkflows
	erasureRuns              *erasureRuns
	listeners                *server.Server
	probe                    *health.ProbeServer
	httpChat                 *httpchat.Server
	clarificationStore       *durablesqlite.ClarificationStore
	clarificationResolver    *durablesqlite.ClarificationResolver
	clarificationBridge      *durableClarificationBridge
	botsMod                  *bots.Module
	handoffMod               *handoff.Module
	handoffGate              *lateHandoffGate
	handoffMessages          *lateHandoffMessageStore
}

type chatPresentation struct {
	plain   bool
	noColor bool
}

func shouldUseTTY(present chatPresentation, inTTY, outTTY bool) bool {
	if present.plain {
		return false
	}
	return inTTY && outTTY
}

type chatBuild struct {
	inFile         *os.File
	outFile        *os.File
	useTTY         bool
	approvals      *terminal.ApprovalBridge
	clarifications *terminal.ClarificationBridge
	agentID        string
}

func (b *build) phases(ctx context.Context) []func() error {
	setup := []func() error{
		func() error { return b.setupLogging(ctx) },
		func() error { return b.openStorage(ctx) },
	}
	if b.opts.Surface == SurfaceCommand {
		return append(setup, func() error { return b.buildCommandParts(ctx) })
	}
	return append(setup,
		b.startTelemetry,
		func() error { return b.buildModelRegistry(ctx) },
		func() error { return b.buildKernel(ctx) },
		func() error { return b.buildModules(ctx) },
		b.buildTurnRuntime,
		func() error { return b.buildSurface(ctx) },
	)
}

func (b *build) buildCommandParts(ctx context.Context) error {
	parts := b.opts.Command.Parts
	if slices.Contains(parts, PartDurable) {
		if _, err := b.durableRuntime(); err != nil {
			return err
		}
	}
	if slices.Contains(parts, PartWorkflows) {
		if err := b.buildWorkflows(ctx, false); err != nil {
			return err
		}
	}
	if slices.Contains(parts, PartModels) {
		if err := b.newModelRegistry(ctx, evaluationModelOptions(b.cfg, b.db)); err != nil {
			return err
		}
	}
	if slices.Contains(parts, PartKnowledge) {
		service, err := newKnowledgeService(b.cfg, b.db, nil)
		if err != nil {
			return err
		}
		b.knowledge = service
	}
	if slices.Contains(parts, PartMemory) {
		if !b.cfg.Memory.Enabled {
			return errors.New("memory is not enabled")
		}
		memStore, err := memory.NewSQLiteStore(b.db, turnstore.NewSessionService(b.db))
		if err != nil {
			return err
		}
		embedClient, embedSettings, err := buildMemoryEmbedding(b.cfg, nil)
		if err != nil {
			return err
		}
		consStore, err := memoryconsolidation.NewSQLiteStore(b.db)
		if err != nil {
			return err
		}
		service, err := memory.NewService(memStore, b.sharedSecretVault(), &memory.ServiceOptions{
			MaxDocuments:     b.cfg.Memory.MaxDocuments,
			TokenBudget:      b.cfg.Memory.RecallTokenBudget,
			SummaryTTL:       time.Duration(b.cfg.Memory.SummaryTTL),
			SummaryTTLSet:    true,
			EventTTL:         time.Duration(b.cfg.Memory.EventTTL),
			RangeThreshold:   b.cfg.Memory.RangeThreshold,
			RangeLiveWindow:  b.cfg.Memory.RangeLiveWindow,
			TaintMarks:       turnstore.NewTaintReader(b.db),
			EmbeddingEnabled: b.cfg.Memory.EmbeddingEnabled,
			Embedder:         embedClient,
			Embedding:        embedSettings,
			SecretSource:     b.liveStrictSecretSource(),
			Vectors:          memStore,
			OnForget: func(fctx context.Context, ownerID string, docIDs, sessionIDs []string) error {
				now := time.Now().UTC()
				if _, ferr := consStore.CascadeForgetDocuments(fctx, ownerID, docIDs, now); ferr != nil {
					return ferr
				}
				_, ferr := consStore.CascadeForgetSessions(fctx, ownerID, sessionIDs, now)
				return ferr
			},
		})
		if err != nil {
			return err
		}
		b.memory = service
	}
	if slices.Contains(parts, PartProfile) {
		scanner := b.sharedSecretVault()
		var embedOpts *profile.EmbeddingOptions
		if b.cfg.Profile != nil && b.cfg.Profile.EmbeddingEnabled {
			embedClient, embedSettings, err := buildProfileEmbedding(b.cfg, nil)
			if err != nil {
				return err
			}
			embedOpts = &profile.EmbeddingOptions{
				Enabled:      true,
				Embedder:     embedClient,
				Settings:     embedSettings,
				Scanner:      scanner,
				SecretSource: b.liveStrictSecretSource(),
				Logger:       b.logger,
			}
		}
		store, err := profile.NewSQLiteStoreWithEmbedding(b.db, embedOpts)
		if err != nil {
			return err
		}
		sink, err := profile.NewActionSink(turnstore.NewSessionService(b.db), turnstore.NewEventStore(b.db))
		if err != nil {
			return err
		}
		minConfidence := profile.Default().CandidateMinConfidence
		if b.cfg.Profile != nil {
			minConfidence = b.cfg.Profile.CandidateMinConfidence
		}
		service, err := profile.NewService(store, profile.ServiceOptions{
			MinConfidence: minConfidence,
			Scanner:       scanner,
			Actions:       sink,
		})
		if err != nil {
			return err
		}
		b.profile = service
		b.profileStore = store
	}
	if slices.Contains(parts, PartPlugins) {
		service, err := openPluginService(b.cfg, b.db, discardRedactor{})
		if err != nil {
			return err
		}
		b.plugins = service
	}
	if slices.Contains(parts, PartSkills) {
		if b.cfg.Skills == nil || !b.cfg.Skills.Enabled {
			return errors.New("skills are not enabled")
		}
		mod, err := skills.New(ctx, &skills.ModuleDeps{
			Config:      b.cfg.Skills,
			DB:          b.db,
			Activations: &skillActivationLog{events: turnstore.NewEventKindReader(b.db)},
			Logger:      b.logger,
		})
		if err != nil {
			return err
		}
		b.skillsEngine = mod.Engine()
		if len(b.cfg.Skills.Roots) > 0 {
			b.skillsRoot = b.cfg.Skills.Roots[0]
		}
	}
	return nil
}

type runHandlerDeclarer interface {
	DeclareHandlers(names ...string)
}

func declareRunHandlers(runtime runHandlerDeclarer) {
	runtime.DeclareHandlers(broadcast.HandlerName, schedule.HandlerName, child.HandlerName, workflow.HandlerName)
}

func durableRuntimeForConfig(cfg *appconfig.Config, db *sql.DB, logger *slog.Logger, leaderGate durable.LeaderGate) (durable.Runtime, error) {
	if cfg == nil || db == nil {
		return nil, invalidOptions("the durable runtime needs a config and open storage")
	}
	opts := durablesqlite.HostOptions(db, logger, time.Duration(cfg.Runtime.ShutdownTimeout))
	opts.LeaderGate = leaderGate
	runtime, err := durablesqlite.New(opts)
	if err != nil {
		return nil, err
	}
	declareRunHandlers(runtime)
	return runtime, nil
}

func (b *build) meshModule() (*mesh.Module, error) {
	if b.meshMod != nil {
		return b.meshMod, nil
	}
	dataRoot := strings.TrimSpace(b.artifactRoot)
	mod, err := mesh.New(&mesh.ModuleDeps{
		Config:   b.cfg.Mesh,
		DataRoot: dataRoot,
		DB:       b.db,
		Now:      b.clock.Now,
		Logger:   b.logger,
	})
	if err != nil {
		return nil, err
	}
	b.meshMod = mod
	return mod, nil
}

func (b *build) meshLeaderGate() (durable.LeaderGate, error) {
	if b.cfg == nil || !b.cfg.Mesh.Enabled {
		return durable.LeaderGate(nil), nil
	}
	mod, err := b.meshModule()
	if err != nil {
		return nil, err
	}
	return mod.LeaderGate(), nil
}

func (b *build) durableRuntime() (durable.Runtime, error) {
	if b.runtime != nil {
		return b.runtime, nil
	}
	gate, err := b.meshLeaderGate()
	if err != nil {
		return nil, err
	}
	runtime, err := durableRuntimeForConfig(b.cfg, b.db, b.logger, gate)
	if err != nil {
		return nil, err
	}
	b.runtime = runtime
	return runtime, nil
}

func newBuild(opts *Options) *build {
	liveCfg := &atomic.Pointer[appconfig.Config]{}
	if opts != nil && opts.Config != nil && opts.Config.Config != nil {
		liveCfg.Store(opts.Config.Config)
	}
	b := &build{
		opts:        opts,
		result:      opts.Config,
		cfg:         opts.Config.Config,
		liveCfg:     liveCfg,
		secretVault: resolvedAllSecrets(opts.Config.Config),
		clock:       durable.RealClock(),
	}
	switch opts.Surface {
	case SurfaceServer:
		b.server = &serverBuild{
			erasureRuns:      &erasureRuns{},
			hygieneRunnerRef: &atomic.Pointer[storage.HygieneRunner]{},
		}
	case SurfaceChat:
		b.chat = &chatBuild{}
	case SurfaceCommand:
	}
	return b
}

func (b *build) sharedSecretVault() *secret.Vault {
	if b.secretVault == nil {
		b.secretVault = resolvedAllSecrets(b.cfg)
	}
	return b.secretVault
}

func (b *build) liveStrictSecretSource() *strictSecretSource {
	return &strictSecretSource{
		liveCfg: b.liveCfg,
		cfg:     b.cfg,
		vault:   b.sharedSecretVault(),
	}
}

func (b *build) liveModelConfigFunc() func() (model.Config, map[string]model.ModelRoute) {
	liveCfg := b.liveCfg
	fallback := b.cfg
	return func() (model.Config, map[string]model.ModelRoute) {
		cfg := fallback
		if liveCfg != nil {
			if cur := liveCfg.Load(); cur != nil {
				cfg = cur
			}
		}
		if cfg == nil {
			return model.Config{}, nil
		}
		return cfg.Models, cfg.ModelRoutes
	}
}

func (b *build) onServer() bool { return b.opts != nil && b.opts.Surface == SurfaceServer }

func (b *build) primaryModel() string {
	if _, target, ok := model.ResolveDefaultTarget(b.cfg.Models, b.cfg.ModelRoutes); ok {
		return target
	}
	return ""
}

func childModelResolver(registry *auraagent.Registry, cfg *appconfig.Config) func(agentID string) (string, string) {
	return childModelResolverLive(registry, nil, cfg)
}

func childModelResolverLive(registry *auraagent.Registry, liveCfg *atomic.Pointer[appconfig.Config], fallback *appconfig.Config) func(agentID string) (string, string) {
	if liveCfg == nil && fallback == nil {
		return nil
	}
	return func(agentID string) (string, string) {
		cfg := fallback
		if liveCfg != nil {
			if cur := liveCfg.Load(); cur != nil {
				cfg = cur
			}
		}
		if cfg == nil {
			return "", ""
		}
		var route string
		if registry != nil {
			var prefer *string
			if trimmed := strings.TrimSpace(agentID); trimmed != "" {
				prefer = &trimmed
			}
			if def, err := registry.Resolve(nil, prefer); err == nil {
				route = def.ModelRoute
			}
		}
		if defID, modelName, err := model.ResolveRouteTarget(cfg.Models, cfg.ModelRoutes, route); err == nil {
			return defID, modelName
		}
		return "primary", cfg.Models.Definitions["primary"].Model
	}
}

func (b *build) repliesToRequester(toolName string) bool {
	if b.broker == nil {
		return false
	}
	definition, ok := b.broker.Definition(toolName, tools.Version)
	return ok && definition.RepliesToRequester
}

func (b *build) meters() metric.MeterProvider {
	if b.pipeline == nil {
		return nil
	}
	return b.pipeline.MeterProvider()
}

func (b *build) setupLogging(ctx context.Context) error {
	logCtrl, err := logging.NewController(b.opts.LogLevel, b.opts.LogFormat, b.opts.LogOutput)
	if err != nil {
		return err
	}
	logger := logCtrl.Logger()
	if b.opts.Surface == SurfaceServer {
		slog.SetDefault(logger)
	}
	b.logCtrl = logCtrl
	b.logger = logger
	b.group = server.NewLifecycleGroup(server.LifecycleOptions{
		StopTimeout: time.Duration(b.cfg.Runtime.ShutdownTimeout),
		Logger:      logger,
	})
	logConfigResult(ctx, logger, b.result)
	switch b.opts.Surface {
	case SurfaceServer:
		logSandboxHost(ctx, logger, b.opts.Server.Host, b.opts.Server.HostErr)
		return b.result.CapabilityStateError
	case SurfaceChat:
		return chatCapabilityGate(ctx, logger, b.result)
	case SurfaceCommand:
	}
	return nil
}

func chatCapabilityGate(ctx context.Context, logger *slog.Logger, result *appconfig.LoadResult) error {
	if result.CapabilityStateError == nil {
		return nil
	}
	if !capability.IsMissingDependency(result.CapabilityStateError) {
		return result.CapabilityStateError
	}
	logger.WarnContext(ctx, "capability dependency is missing; tools that need it are not offered",
		"component", "chat",
		"error", result.CapabilityStateError,
	)
	return nil
}

func (b *build) openStorage(ctx context.Context) error {
	configPath := ""
	if b.result != nil {
		configPath = b.result.Path
	}
	db, err := openStorageWithPath(ctx, b.cfg, configPath)
	if err != nil {
		return err
	}
	b.db = db
	b.turns = turnstore.NewTurnStore(db)
	haltClock := func() time.Time {
		if b.clock != nil {
			return b.clock.Now()
		}
		return time.Now().UTC()
	}
	b.haltStore = halt.NewStore(db, haltClock)
	b.haltGate = halt.NewCompositeGate(b.haltStore, nil)
	return b.group.Defer("sqlite", func(context.Context) error {
		return db.Close()
	})
}

func (b *build) startTelemetry() error {
	if !b.onServer() {
		return nil
	}
	pipeline, err := telemetry.NewPipeline(b.cfg.Telemetry, b.logger)
	if err != nil {
		return err
	}
	b.pipeline = pipeline
	logger := b.logger
	return b.group.Defer("telemetry", func(ctx context.Context) error {
		if err := pipeline.Shutdown(ctx); err != nil {
			logger.WarnContext(ctx, "telemetry shutdown", "component", "telemetry", "error", err)
		}
		return nil
	})
}

func (b *build) buildModelRegistry(ctx context.Context) error {
	prices, err := openPriceRegistry(ctx, b.logger, b.cfg, b.result.Path)
	if err != nil {
		return err
	}
	b.prices = prices
	_, artifactRoot, _, err := storage.ResolvePaths(&b.cfg.Storage)
	if err != nil {
		return err
	}
	b.artifactRoot = artifactRoot
	return b.newModelRegistry(ctx, &model.RegistryOptions{
		Logger:     b.logger,
		Models:     b.cfg.Models,
		Routes:     b.cfg.ModelRoutes,
		Checkpoint: model.NewSQLiteCircuitCheckpointStore(b.db),
		Prices:     prices,
		Vision:     visionWiringForConfig(b.cfg, b.db, artifactRoot),
		HaltGate:   b.haltGate,
	})
}

func evaluationModelOptions(cfg *appconfig.Config, db *sql.DB) *model.RegistryOptions {
	return &model.RegistryOptions{
		Logger:     slog.New(slog.DiscardHandler),
		Models:     cfg.Models,
		Routes:     cfg.ModelRoutes,
		Checkpoint: model.NewSQLiteCircuitCheckpointStore(db),
	}
}

func (b *build) newModelRegistry(ctx context.Context, opts *model.RegistryOptions) error {
	models, err := model.NewRegistry(ctx, opts)
	if err != nil {
		return err
	}
	b.models = models
	return nil
}

func visionWiringForConfig(cfg *appconfig.Config, db *sql.DB, artifactRoot string) model.VisionWiring {
	if cfg == nil || db == nil {
		return model.VisionWiring{}
	}
	policy := model.NewVisionPolicy(cfg.Vision)
	if policy == nil {
		return model.VisionWiring{}
	}
	if strings.TrimSpace(artifactRoot) == "" {
		return model.VisionWiring{}
	}
	blobs := storage.NewArtifactStore(db, artifactRoot, int64(cfg.Storage.ArtifactQuota))
	return model.VisionWiring{
		Policy: policy,
		Blobs: vision.NewBlobReader(func(ctx context.Context, refID string) (io.ReadCloser, error) {
			stream, _, err := blobs.Open(ctx, refID)
			return stream, err
		}),
	}
}

func (b *build) sharedVisionService() *vision.Service {
	if b.visionService == nil {
		b.visionService = newVisionService(b.cfg, b.db, b.artifactRoot)
	}
	return b.visionService
}

func newVisionService(cfg *appconfig.Config, db *sql.DB, artifactRoot string) *vision.Service {
	if cfg == nil || cfg.Vision == nil || !cfg.Vision.Enabled {
		return nil
	}
	if db == nil || strings.TrimSpace(artifactRoot) == "" {
		return nil
	}
	limits := vision.LimitsFromConfig(cfg.Vision)
	stores := storage.NewVisionStore(storage.NewArtifactStore(db, artifactRoot, int64(cfg.Storage.ArtifactQuota)))
	opts := []vision.Option{vision.WithStore(stores)}
	if recorder, err := telemetry.NewVisionRecorder(nil); err == nil && recorder != nil {
		opts = append(opts, vision.WithObserver(recorder.VisionObserver()))
	}
	svc, err := vision.NewService(&limits, opts...)
	if err != nil {
		return nil
	}
	return svc
}

const ownerContextWarnBytes = 4096

func ownerContextOption(ctx context.Context, owner *principal.Owner, logger *slog.Logger) harness.ExecutorOption {
	if logger == nil {
		logger = slog.Default()
	}
	if owner == nil {
		return harness.WithOwnerContext("")
	}
	block := harness.RenderOwnerContext(&harness.OwnerContext{
		Name:        owner.Name,
		Language:    owner.Language,
		Timezone:    owner.Timezone,
		Preferences: owner.Preferences,
	})
	if block == "" {
		return harness.WithOwnerContext("")
	}
	logger.InfoContext(ctx, "owner context attached",
		"component", "owner",
		"digest", harness.OwnerContextDigest(block),
		"bytes", len(block),
	)
	if len(block) > ownerContextWarnBytes {
		logger.WarnContext(ctx, "owner context exceeds the size guideline",
			"component", "owner",
			"bytes", len(block),
			"limit", ownerContextWarnBytes,
		)
	}
	return harness.WithOwnerContext(block)
}

func (b *build) buildKernel(ctx context.Context) error {
	registry, err := buildAgentRegistry(b.cfg)
	if err != nil {
		return err
	}
	if err := restoreSelfImproveOverlays(ctx, b.db, b.cfg, registry, b.logger); err != nil {
		return err
	}
	b.registry = registry
	b.botVersionResolver = &lateBotVersionResolver{}
	b.readCachePurger = &lateReadCachePurger{}
	b.docExclusion = &lateBotDocExclusion{}
	b.servingDir = auraagent.NewServingDirectory(registry, b.botVersionResolver)
	b.sessions = turnstore.NewSessionService(b.db)
	b.events = turnstore.NewEventStore(b.db)
	b.liveEvents = turn.NewEventBus(b.logger)
	taintRecorder, err := telemetry.NewTaintRecorder(b.meters())
	if err != nil {
		return err
	}
	b.taintRecorder = taintRecorder
	if b.db != nil {
		dataRoot, _ := storage.ResolveDataRoot(&b.cfg.Storage)
		ps, psErr := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
			DB:              b.db,
			StorageDataRoot: dataRoot,
			SecretScreen:    b.sharedSecretVault(),
			Clock:           b.clock.Now,
		})
		if psErr != nil {
			return psErr
		}
		b.projectStore = ps
		b.projectResolver = &projectTargetResolver{
			store:    b.projectStore,
			sessions: b.sessions,
			registry: b.registry,
			nodesSvc: func() *nodes.Service {
				if b.server != nil && b.server.nodesMod != nil {
					return b.server.nodesMod.Service()
				}
				return nil
			},
		}
	}
	secPolicy, err := security.NewPolicyWithOptions(security.PolicyOptions{
		Configured: b.cfg.Security,
		Store:      security.NewStore(b.db, b.clock.Now),
		Resolver:   newSecurityScopeResolver(b.db, b.projectStore),
		Now:        b.clock.Now,
		OnExpired: func(_ context.Context, notice security.ExpiredNotice) {
			if b.server == nil || b.server.appHub == nil {
				return
			}
			ownerID := cmp.Or(strings.TrimSpace(notice.OwnerID), principal.OwnerID)
			raw, mErr := json.Marshal(struct {
				Scope        string `json:"scope"`
				SessionID    string `json:"session_id,omitempty"`
				ProjectID    string `json:"project_id,omitempty"`
				Kind         string `json:"kind"`
				PreviousMode string `json:"previous_mode"`
				FallbackMode string `json:"fallback_mode"`
				ExpiredAt    string `json:"expired_at"`
			}{
				Scope:        notice.Scope,
				SessionID:    notice.SessionID,
				ProjectID:    notice.ProjectID,
				Kind:         notice.Kind,
				PreviousMode: notice.PreviousMode,
				FallbackMode: notice.FallbackMode,
				ExpiredAt:    notice.ExpiredAt.UTC().Format(time.RFC3339Nano),
			})
			if mErr != nil {
				return
			}
			if notice.SessionID != "" {
				b.server.appHub.Publish(ownerID, &turn.HubFrame{
					Stream:    turn.HubStreamChat,
					Type:      turn.EventKindSecurityModeExpired,
					SessionID: notice.SessionID,
					Payload:   raw,
				})
			}
			b.server.appHub.Publish(ownerID, &turn.HubFrame{
				Stream:  turn.HubStreamSystem,
				Type:    "safety.changed",
				Payload: raw,
			})
		},
	})
	if err != nil {
		return err
	}
	b.securityPolicy = secPolicy
	if operationGroupEnabled(b.cfg, plan.PlanGroupName) {
		planMod, planErr := plan.New(&plan.ServiceOptions{
			Config:           b.cfg.Plan,
			Store:            turnstore.NewTurnStore(b.db),
			PolicyVersion:    planPolicyVersionFunc(b.securityPolicy),
			CapabilityDigest: planCapabilityDigestFunc(b.result.CapabilityReport),
			Now:              b.clock.Now,
		})
		if planErr != nil {
			return planErr
		}
		b.planMod = planMod
	}
	if b.cfg.Tools != nil {
		b.workspaceTracker = workspace.NewTracker(
			"",
			workspace.NewTaintStore(b.db),
			b.cfg.Tools.WorkspaceTaintScanEntries,
			func(ctx context.Context, kind string) {
				taintRecorder.RecordWorkspaceRecord(ctx, kind)
			},
			b.logger,
		)
		if b.cfg.Tools.Checkpoints.Enabled {
			if dataRoot, dErr := storage.ResolveDataRoot(&b.cfg.Storage); dErr == nil && strings.TrimSpace(dataRoot) != "" {
				chkMgr, chkErr := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
					DB:                  b.db,
					DataRoot:            dataRoot,
					Config:              b.cfg.Tools.Checkpoints,
					Tracker:             b.workspaceTracker,
					LatestEventSequence: turnstore.NewEventStore(b.db).LastSequence,
					Logger:              b.logger,
					Clock:               b.clock.Now,
				})
				if chkErr != nil {
					return chkErr
				}
				b.checkpoints = chkMgr
			}
		}
	}
	if err := b.registerLegacyTaint(); err != nil {
		return err
	}
	ledger, err := usage.NewTurnLedger(
		&b.cfg.Usage, b.cfg.Access, b.db, b.prices, b.logger,
		usage.WithLocation(ownerLocation(b.cfg)),
		usage.WithReviewerPoolCaps(b.cfg.Reviewer.Budget.DailyCapMicros, b.cfg.Reviewer.Budget.MonthlyCapMicros),
		usage.WithImageGenPoolCaps(
			b.cfg.ImageGeneration.DailyBudgetMicros,
			b.cfg.ImageGeneration.MonthlyBudgetMicros,
			b.cfg.ImageGeneration.MaxMicrosPerImage,
			b.cfg.ImageGeneration.MaxImagesPerDay,
			b.cfg.ImageGeneration.MaxImagesPerRequest,
		),
	)
	if err != nil {
		return err
	}
	b.ledger = ledger
	b.liveVoiceRouter = newDiscordLiveVoiceRouter()
	var liveVoiceCtrl voice.LiveVoiceController
	if voiceNativeActive(b.result.CapabilityReport) && b.cfg.Speech.DiscordLive.Enabled {
		liveVoiceCtrl = b.liveVoiceRouter
	}
	voiceMod, speechIntake, speechService, err := buildSpeechAndVoice(b.cfg, b.db, b.artifactRoot, b.ledger, b.meters(), liveVoiceCtrl, voiceNativeCapabilityStatus(b.result.CapabilityReport), b.logger, b.haltGate)
	if err != nil {
		return err
	}
	b.voiceMod = voiceMod
	b.speechIntake = speechIntake
	b.speechService = speechService
	if b.onServer() {
		auraagent.LogPersonas(ctx, b.logger, registry)
		logRetiredConfigRefs(ctx, b.cfg, registry, b.logger)
		reconcileRetiredPersonas(ctx, b.db, registry, b.logger)
		if err := b.group.Add(server.Background("session_previews", func(ctx context.Context) {
			if _, err := turnstore.BackfillSessionPreviews(ctx, b.db); err != nil && ctx.Err() == nil {
				b.logger.WarnContext(ctx, "chat previews could not be filled in", "component", "turn", "error", err)
			}
		})); err != nil {
			return err
		}
		b.wiring, err = b.serverToolWiring(ctx)
	} else {
		b.wiring, err = b.chatToolWiring(ctx)
	}
	if err != nil {
		return err
	}
	if b.onServer() {
		s := b.server
		if s != nil {
			s.constitutionHaltGate = &lateConstitutionHaltGate{ownerHalt: b.haltGate, required: b.cfg.Constitution.Required}
			s.constitutionToolObserver = &lateConstitutionToolObserver{}
			s.constitutionCeiling = &lateConstitutionCeilingPort{}
			s.delegationCancelHook = &lateDelegationCancelHook{}
			b.toolObservers = append(b.toolObservers, s.constitutionToolObserver)
		}
	}
	if b.onServer() || b.cfg.Tools != nil {
		var planReadOnly func(ctx context.Context, sessionID string) bool
		if b.planMod != nil {
			planReadOnly = b.planMod.IsReadOnlyPlanning
		}
		if b.delegationStore == nil {
			var haltGate delegation.ConstitutionGate
			var cancelHook delegation.RevocationCancelHook
			if b.server != nil {
				if b.server.constitutionHaltGate != nil {
					haltGate = b.server.constitutionHaltGate
				}
				if b.server.delegationCancelHook != nil {
					cancelHook = b.server.delegationCancelHook
				}
			}
			delStore, delErr := delegation.NewStore(&delegation.StoreOptions{
				DB:         b.db,
				Config:     b.cfg.Delegation,
				HaltGate:   haltGate,
				CancelHook: cancelHook,
				Clock:      b.clock.Now,
				Logger:     b.logger,
			})
			if delErr != nil {
				return delErr
			}
			b.delegationStore = delStore
		}
		leaderGate, gateErr := b.meshLeaderGate()
		if gateErr != nil {
			return gateErr
		}
		broker, builtin, artifacts, err := newToolBroker(&toolExecutorInput{
			result: b.result, db: b.db, artifactRoot: b.artifactRoot, logger: b.logger, wiring: &b.wiring,
			events: b.liveEvents, clock: b.clock, securityPolicy: b.securityPolicy,
			planReadOnly: planReadOnly, delegationStore: b.delegationStore, checkpoints: b.checkpoints,
			projectResolver: b.projectResolver,
			leaderGate:      leaderGate,
		})
		if err != nil {
			return err
		}
		b.broker = broker
		if b.readCachePurger != nil {
			b.readCachePurger.bind(broker)
		}
		b.builtin = builtin
		b.artifacts = artifacts
		if b.server != nil && b.server.constitutionToolObserver != nil {
			b.server.constitutionToolObserver.BindBroker(broker)
		}
	}
	if err := b.buildBrowser(ctx); err != nil {
		return err
	}
	if b.planMod != nil {
		if err := b.registerModule("plan", b.planMod); err != nil {
			return err
		}
	}
	if b.voiceMod != nil {
		if err := b.registerModule("voice", b.voiceMod); err != nil {
			return err
		}
	}
	if b.onServer() {
		if err := b.buildServerTools(ctx); err != nil {
			return err
		}
	} else if b.broker != nil && b.chat != nil {
		if err := b.broker.RegisterProvider(clarify.NewToolProvider(clarify.NewAdapter(&clarify.AdapterDeps{
			Bridge:  b.chat.clarifications,
			Secrets: b.liveStrictSecretSource(),
			Timeout: func(string) time.Duration { return time.Duration(b.cfg.Access.ClarificationTimeout) },
			Clock:   b.clock,
		}))); err != nil {
			return err
		}
	}
	var routeModel func(route string) (string, error)
	var routeModelDef func(route string) (string, error)
	if b.onServer() {
		liveModels := b.liveModelConfigFunc()
		routeModel = func(route string) (string, error) {
			modelsCfg, routesCfg := liveModels()
			_, target, rerr := model.ResolveRouteTarget(modelsCfg, routesCfg, route)
			return target, rerr
		}
		routeModelDef = func(route string) (string, error) {
			modelsCfg, routesCfg := liveModels()
			defID, _, rerr := model.ResolveRouteTarget(modelsCfg, routesCfg, route)
			return defID, rerr
		}
	} else {
		var rerr error
		routeModel, rerr = model.RouteModelName(b.cfg.Models, b.cfg.ModelRoutes, b.primaryModel())
		if rerr != nil {
			return rerr
		}
		routeModelDef = func(route string) (string, error) {
			defID, _, derr := model.RouteModelDefinition(b.cfg.Models, b.cfg.ModelRoutes, route)
			return defID, derr
		}
	}
	b.routeModel = routeModel
	adaptiveRecorder, err := telemetry.NewAdaptiveRecorder(b.meters())
	if err != nil {
		return err
	}
	doomLoopRecorder, err := telemetry.NewDoomLoopRecorder(b.meters())
	if err != nil {
		return err
	}
	b.doomLoopRecorder = doomLoopRecorder
	microCompactRecorder, err := telemetry.NewMicroCompactRecorder(b.meters())
	if err != nil {
		return err
	}
	b.microCompactRecorder = microCompactRecorder
	if b.privacyStats == nil {
		b.privacyStats = privacy.NewStats()
	}
	if b.privacyLiveCfg == nil {
		b.privacyLiveCfg = privacy.NewLiveConfig(&b.cfg.Privacy)
	}
	privacyRecorder, err := telemetry.NewPrivacyRecorder(b.meters())
	if err != nil {
		return err
	}
	b.privacyRecorder = privacyRecorder
	adaptiveObserver := func(ctx context.Context, d model.AdaptiveDecision) {
		adaptiveRecorder.RecordDecision(ctx, string(d.Tier), d.Reason, d.Escalated)
		if d.Tier == model.TierHintEdge {
			privacyRecorder.RecordEdgeRoute(ctx, model.EgressZoneLocal, d.Reason)
		}
	}
	effortObserver := func(ctx context.Context, d model.EffortDecision) {
		adaptiveRecorder.RecordEffortDecision(ctx, string(d.Level), d.Reason, d.Escalated)
	}
	var effortPolicy *model.EffortPolicyConfig
	if b.cfg.Models.Adaptive != nil {
		effortPolicy = b.cfg.Models.Adaptive.Effort
	}
	b.effortPolicy = effortPolicy
	b.effortObserver = effortObserver
	b.execOpts = append(b.execOpts,
		harness.WithBudgetLedger(b.ledger, "primary"),
		harness.WithAgentResolver(b.servingDir, routeModel),
		harness.WithModelDefinitionResolver(routeModelDef),
		harness.WithAdaptiveModelResolver(adaptiveModelResolver(b.cfg, b.liveCfg, b.liveStrictSecretSource(), b.models, routeModel, b.logger, adaptiveObserver, effortObserver, b.privacyLiveCfg, b.privacyStats, func(ctx context.Context, class string, count int) {
			privacyRecorder.RecordScrubReplacements(ctx, class, count)
		}, b.broker)),
		harness.WithEffortPolicy(effortPolicy),
		harness.WithEffortObserver(effortObserver),
		harness.WithTaintObserver(func(ctx context.Context, source turn.TaintSource) {
			b.taintRecorder.RecordMark(ctx, string(source))
		}),
		harness.WithDoomLoopObserver(func(ctx context.Context, stage, kind string) {
			doomLoopRecorder.RecordEvent(ctx, stage, kind)
		}),
		harness.WithMicroCompactObserver(microCompactRecorder),
		harness.WithProjectResolver(b.projectResolver),
		harness.WithBotBudgetResolver(ownerLocation(b.cfg), func(ctx context.Context, botID string, now time.Time) (int64, int) {
			if b.server != nil && b.server.botsMod != nil && b.server.botsMod.Service() != nil {
				baseSpend := auraagent.DefaultBotSpendPerDayMicros
				if b.servingDir != nil {
					if def, _, ok, err := b.servingDir.LookupServing(ctx, botID, principal.ClassTrusted, ""); err == nil && ok {
						baseSpend = def.BotSpendPerDayMicros()
					}
				} else if def, ok := registry.Lookup(botID); ok {
					baseSpend = def.BotSpendPerDayMicros()
				}
				if capMicros, unpriced, err := b.server.botsMod.Service().EffectiveSpendCap(ctx, botID, baseSpend, now); err == nil {
					return capMicros, unpriced
				}
			}
			return 0, 0
		}),
		ownerContextOption(ctx, b.cfg.Owner, b.logger))
	return nil
}

type legacyTurnEventReader struct {
	db *sql.DB
}

func (r legacyTurnEventReader) ListSessionEventsFrom(ctx context.Context, sessionID string, fromSeq uint64) ([]workspace.LegacyEvent, error) {
	events, err := turnstore.ListSessionEventsFrom(ctx, r.db, sessionID, fromSeq, []string{turnstore.EventKindMessage, "tool.completed"})
	if err != nil {
		return nil, err
	}
	out := make([]workspace.LegacyEvent, len(events))
	for i := range events {
		out[i] = workspace.LegacyEvent{Kind: events[i].Kind, Payload: events[i].Payload}
	}
	return out, nil
}

func (b *build) registerLegacyTaint() error {
	db, logger := b.db, b.logger
	if db == nil {
		return nil
	}
	workspaceRoot := ""
	return b.group.Add(&lifecycleStage{name: "legacy_taint", start: func(ctx context.Context) error {
		toolMayTaint := func(name string) bool {
			if b.broker == nil || name == "" {
				return true
			}
			def, ok := b.broker.Definition(name, tools.Version)
			if !ok {
				return true
			}
			return def.ResultMayTaint()
		}
		marked, err := turnstore.MarkLegacySessions(ctx, db, toolMayTaint)
		if err != nil {
			return err
		}
		recorded := 0
		if len(marked) > 0 {
			legacy := make([]workspace.LegacySession, 0, len(marked))
			for _, m := range marked {
				legacy = append(legacy, workspace.LegacySession{
					SessionID:       m.SessionID,
					FirstTaintedSeq: m.AtSequence,
				})
			}
			recorded, err = workspace.DeriveLegacyWorkspace(ctx, db, legacyTurnEventReader{db: db}, workspaceRoot, legacy)
			if err != nil {
				return err
			}
		}
		relabelled, err := memory.RelabelUnlabelled(ctx, db, &memory.RelabelOptions{
			TaintMarks:   turnstore.NewTaintReader(db),
			ToolMayTaint: toolMayTaint,
		})
		if err != nil {
			return err
		}
		if len(marked) > 0 || relabelled > 0 {
			logger.InfoContext(ctx, "legacy taint derived", "component", "taint", "sessions", len(marked), "workspace_records", recorded, "memory_relabelled", relabelled)
		}
		return nil
	}})
}

func toolObserver(recorder *telemetry.ToolRecorder) toolbroker.Observer {
	return func(ctx context.Context, observation toolbroker.Observation) {
		observed := telemetry.ToolObservation{
			Name:          observation.ToolName + "@" + observation.ToolVersion,
			Status:        string(observation.Class),
			PolicyOutcome: observation.PolicyOutcome,
			Approval:      observation.Approval,
			Executor:      observation.Executor,
			Duration:      observation.Duration,
			OutputBytes:   observation.OutputBytes,
			OperationID:   observation.OperationID,
		}
		if call, ok := workflow.StepCallFrom(ctx); ok {
			observed.WorkflowRunID, observed.WorkflowStepID = call.RunID, call.StepID
		}
		recorder.Record(ctx, &observed)
	}
}

func (b *build) serverToolWiring(ctx context.Context) (toolWiring, error) {
	cfg, db, s, meters := b.cfg, b.db, b.server, b.meters()
	toolRecorder, err := telemetry.NewToolRecorder(b.pipeline.TracerProvider(), meters)
	if err != nil {
		return toolWiring{}, err
	}
	resilienceRecorder, err := telemetry.NewResilienceRecorder(meters)
	if err != nil {
		return toolWiring{}, err
	}
	s.resilienceRecorder = resilienceRecorder
	quarantineAlertsEnabled := cfg.Resilience == nil || cfg.Resilience.QuarantineAlerts.Enabled
	s.resilienceAlerts = newResilienceAlertBridge(quarantineAlertsEnabled, b.sharedSecretVault(), resilienceRecorder, b.logger)
	s.resilienceEscalation = &resilienceEscalationBridge{}
	resilienceCtx := context.WithoutCancel(ctx)
	s.resilienceDispatcher = resilience.NewTransitionDispatcher(resilienceCtx, s.resilienceAlerts, s.resilienceEscalation, 5*time.Second)
	resilienceDispatcher := s.resilienceDispatcher
	if err := b.group.Defer("resilience_dispatcher", func(context.Context) error {
		resilienceDispatcher.Close()
		return nil
	}); err != nil {
		resilienceDispatcher.Close()
		return toolWiring{}, err
	}
	s.resilienceOnTransition = func(ev resilience.TransitionEvent) {
		resilienceRecorder.RecordCircuitTransition(resilienceCtx, string(ev.Kind), string(ev.FromState), string(ev.ToState), ev.Quarantined)
		resilienceDispatcher.Dispatch(&ev)
	}
	personaRecorder, err := telemetry.NewPersonaRecorder(meters)
	if err != nil {
		return toolWiring{}, err
	}
	s.personaRecorder = personaRecorder
	personaRouter, err := auraagent.NewRouterWithDirectory(b.servingDir, channelAccounts(&cfg.Channels), cfg.Bindings)
	if err != nil {
		return toolWiring{}, err
	}
	channelRetry, err := recoverChannelEffects(ctx, cfg, db, b.logger)
	if err != nil {
		return toolWiring{}, err
	}
	if channelRetry.pending() {
		if err := b.group.Add(server.Background("channel_effect_recovery", channelRetry.run)); err != nil {
			return toolWiring{}, err
		}
	}
	sweepJournal, err := effect.NewJournal(db, effect.Options{Turns: b.turns, Clock: b.clock})
	if err != nil {
		return toolWiring{}, err
	}
	sweeper, err := effect.NewSweeper(sweepJournal, effect.SweepOptions{
		ActiveCheck: activeOperationIntents(db),
		Logger:      b.logger,
	})
	if err != nil {
		return toolWiring{}, err
	}
	if _, err := sweeper.SweepOnce(ctx); err != nil {
		return toolWiring{}, err
	}
	if err := b.group.Add(server.Background("effect_started_sweep", sweeper.Run)); err != nil {
		return toolWiring{}, err
	}
	commandRecorder, err := telemetry.NewCommandRecorder(b.pipeline.TracerProvider(), meters)
	if err != nil {
		return toolWiring{}, err
	}
	s.commandTurns = &deferredCommandTurns{}
	s.commandSkills = &deferredCommandSkills{}
	s.commandOperations = &deferredCommandOperations{}
	s.appOperations = &deferredAppOperations{}
	dispatcher, err := newChatCommandDispatcher(&chatCommandDeps{
		sessions:   b.sessions,
		events:     b.events,
		pointers:   turnstore.NewConversationSessionStore(db),
		turns:      s.commandTurns,
		skills:     s.commandSkills,
		operations: s.commandOperations,
		texts:      commandTexts{registry: b.registry},
		recorder:   commandRecorder,
		catalogs:   enabledOperationCatalogs(cfg),
	})
	if err != nil {
		return toolWiring{}, err
	}
	s.commandDispatcher = dispatcher
	s.reviewerUndo = &lateReviewerUndo{}
	s.inboxHooks = inbox.NewSourceHooks()
	s.handoffGate = &lateHandoffGate{}
	s.handoffMessages = &lateHandoffMessageStore{}
	s.reminderAnswerer = &lateReminderAnswerer{}
	botLeaderGate, _ := b.meshLeaderGate()
	liveModelsForBots := b.liveModelConfigFunc()
	botRouteModel := func(route string) (string, error) {
		modelsCfg, routesCfg := liveModelsForBots()
		_, target, rerr := model.ResolveRouteTarget(modelsCfg, routesCfg, route)
		return target, rerr
	}
	botsMod, err := buildBotsModule(
		ctx,
		cfg,
		db,
		nil,
		b.sharedSecretVault(),
		b.ledger,
		b.logger,
		func(nCtx context.Context, botID, principalID, displayName string, until time.Time) {
			if s.inboxHooks != nil {
				s.inboxHooks.Emit(principal.OwnerID)
			}
			if s.appPush != nil {
				label := cmp.Or(displayName, principalID)
				_ = s.appPush.Notify(nCtx, &appdevice.NotifyRequest{
					OwnerID:     principal.OwnerID,
					EventType:   appdevice.PushEventProactiveAlert,
					RefID:       "bot-silent:" + botID + ":" + principalID,
					Title:       label + " muted for 24h",
					Text:        "Sent over 100 messages past the limit on " + botID + ".",
					Priority:    appdevice.PushPriorityNormal,
					CollapseKey: "bot-silent:" + botID + ":" + principalID,
				})
			}
		},
		func(nCtx context.Context, botID string, capMicros int64) {
			if s.inboxHooks != nil {
				s.inboxHooks.Emit(principal.OwnerID)
			}
			if s.appPush != nil {
				_ = s.appPush.Notify(nCtx, &appdevice.NotifyRequest{
					OwnerID:     principal.OwnerID,
					EventType:   appdevice.PushEventProactiveAlert,
					RefID:       "bot-spend:" + botID + ":" + usage.DayWindow(b.clock.Now(), ownerLocation(cfg)),
					Title:       botID + " reached its daily limit",
					Text:        "Daily spending limit reached for this bot.",
					Priority:    appdevice.PushPriorityNormal,
					CollapseKey: "bot-spend:" + botID,
				})
			}
		},
		&botsModuleVersionOptions{
			registry:    b.registry,
			configPath:  b.result.Path,
			models:      budgetedSourceOrNil(b.budgetedModels()),
			prices:      b.prices,
			routeModel:  botRouteModel,
			cachePurger: b.readCachePurger,
			leader:      durableBotLeaderAdapter{gate: botLeaderGate},
			onAutoLive: func(autoCtx context.Context, botID string, version int) {
				if s.inboxHooks != nil {
					s.inboxHooks.Emit(principal.OwnerID)
				}
				if b.logger != nil {
					b.logger.InfoContext(autoCtx, "bot document version went live automatically", "component", "bots", "bot_id", botID, "version", version)
				}
			},
		},
	)
	if err != nil {
		return toolWiring{}, err
	}
	s.botsMod = botsMod
	if b.botVersionResolver != nil {
		b.botVersionResolver.bind(botsMod.Versions())
	}
	if b.docExclusion != nil {
		b.docExclusion.bind(botsMod.Versions())
	}
	built, err := buildServerChannelsWithOptions(ctx, cfg, personaRouter, db, b.artifactRoot, meters, s.erasureRuns, dispatcher, b.logger, &serverChannelExtra{
		sharedVision:     b.sharedVisionService(),
		speechIntake:     b.speechIntake,
		speechService:    b.speechService,
		liveVoiceActive:  voiceNativeActive(b.result.CapabilityReport),
		liveVoiceRouter:  b.liveVoiceRouter,
		reviewerUndo:     s.reviewerUndo.Handle,
		reminderAnswerer: s.reminderAnswerer.Handle,
		haltGate:         b.haltGate,
		botsGate:         newBotGateAdapter(botsMod.Service()),
		botsVersions:     botsMod.Versions(),
		handoffGate:      s.handoffGate,
		handoffMessages:  s.handoffMessages,
	})
	if err != nil {
		return toolWiring{}, err
	}
	s.channels, s.checks, s.approvalAdapters = built.ports, built.checks, built.approvers
	s.ownerRoute, s.workflowRoute, s.accessRecorder = built.ownerRoute, built.workflowRoute, built.accessRecorder
	s.emailMailboxes = built.emailMailboxes
	s.matrixAdapter = built.matrixAdapter
	s.durableApprovals = newDurableApprovalBridge(
		durablesqlite.NewApprovalCardStore(db),
		built.approvers,
		b.registry,
		cfg.Access,
		b.events,
		b.clock,
		b.logger,
	)
	s.durableApprovals.httpEnabled = cfg.Channels.HTTP.Enabled
	if applyAppChannelBootstrapPolicy(ctx, db, b.result, cfg) {
		s.unclaimedSetupMode = true
	}
	s.durableApprovals.appEnabled = cfg.Channels.App.Enabled
	s.durableApprovals.vault = b.sharedSecretVault()
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return toolWiring{}, err
	}
	if cfg.Channels.App.Enabled {
		dataEpoch, _ := storage.GetDataEpoch(ctx, db)
		s.appHub = turn.NewSessionHub(turn.SessionHubOptions{DataEpoch: dataEpoch})
		s.durableApprovals.hub = s.appHub
		appIdentity, idErr := appdevice.LoadOrCreateIdentity(dataRoot)
		if idErr != nil {
			return toolWiring{}, idErr
		}
		s.appIdentity = appIdentity
		vapidKey, vapidErr := appdevice.LoadOrCreateVAPIDKey(dataRoot, appIdentity)
		if vapidErr != nil {
			return toolWiring{}, vapidErr
		}
		s.appVAPID = vapidKey
	}
	rpID, webAuthnOrigins := configcontrol.ResolveWebAuthnOrigin(cfg.Channels.App.PublicBaseURL, cfg.Channels.App.ListenAddress)
	ccStore, ccErr := configcontrol.NewStore(db, configcontrol.StoreOptions{
		Clock: b.clock.Now,
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    rpID,
			Origins: webAuthnOrigins,
		},
	})
	if ccErr != nil {
		return toolWiring{}, ccErr
	}
	var pushAuthVaultKey []byte
	if s.appIdentity != nil {
		kek, kekErr := secret.ResolveMasterKEKWithDefault(cfg.MasterKeyRef, s.appIdentity.DeriveSecretVaultKEK)
		if kekErr != nil {
			return toolWiring{}, fmt.Errorf("resolve push auth vault key: %w", kekErr)
		}
		pushAuthVaultKey = kek
	}
	s.appStore = appdevice.NewStore(&appdevice.StoreOptions{
		DB:                 db,
		Identity:           s.appIdentity,
		PushAuthVaultKey:   pushAuthVaultKey,
		ApprovalCards:      durablesqlite.NewApprovalCardStore(db),
		Clock:              b.clock.Now,
		MaxDevices:         cfg.Channels.App.MaxDevices,
		PairingCodeTTL:     time.Duration(cfg.Channels.App.PairingCodeTTL),
		PairingRequestTTL:  time.Duration(cfg.Channels.App.PairingRequestTTL),
		DeviceIdleExpiry:   time.Duration(cfg.Channels.App.DeviceIdleExpiry),
		TokenRotationGrace: time.Duration(cfg.Channels.App.TokenRotationGrace),
		WebSessionPolicy: func() (int, int) {
			if b.liveCfg != nil {
				if cur := b.liveCfg.Load(); cur != nil {
					return cur.Channels.App.Web.StayDays, cur.Channels.App.Web.MaxDays
				}
			}
			return cfg.Channels.App.Web.StayDays, cfg.Channels.App.Web.MaxDays
		},
		WebAuthnVerifier: ccStore,
		HasPasskeyEnrolled: func(pCtx context.Context, deviceID string) (bool, error) {
			creds, err := ccStore.ListWebAuthnCredentials(pCtx, deviceID)
			if err != nil {
				return false, err
			}
			return len(creds) > 0, nil
		},
		CountOwnerPasskeys: ccStore.CountOwnerWebAuthnCredentials,
		OnDeviceRevoked: func(deviceID string) {
			if s.appServer != nil && s.appServer.Handler() != nil {
				s.appServer.Handler().CloseDeviceConnectionsWithNotice(context.WithoutCancel(ctx), deviceID, "", time.Time{})
			}
		},
		OnDeviceRevokedNotice: func(deviceID, byLabel string, revokedAt time.Time) {
			if s.appServer != nil && s.appServer.Handler() != nil {
				s.appServer.Handler().CloseDeviceConnectionsWithNotice(context.WithoutCancel(ctx), deviceID, byLabel, revokedAt)
			}
		},
		MeshEnabled: func() bool {
			return s.meshMod != nil && s.meshMod.Service() != nil && s.meshMod.Service().Enabled()
		},
		MeshEnrollValidator: func(vCtx context.Context, req *appdevice.MeshEnrollRequest) error {
			if s.meshMod == nil || s.meshMod.Service() == nil || !s.meshMod.Service().Enabled() {
				return fault.New(mesh.ErrorCodeDisabled, "mesh is disabled on this station")
			}
			return s.meshMod.Service().ValidateEnrollRequest(vCtx, principal.OwnerID, req.NodeID, req.SigAlg, req.PubKeySigB64, req.KEMAlg, req.PubKeyKEMB64)
		},
		OnPairingSettled: func(txCtx context.Context, ev *appdevice.PairingSettledEvent) (*appdevice.MeshBootstrapBundle, error) {
			return settleUnifiedDevicePairing(txCtx, s.nodesMod, s.meshMod, ev)
		},
	})
	if cfg.Channels.App.Enabled && b.liveEvents != nil && s.appHub != nil {
		hub := s.appHub
		sessionLookup := turnstore.NewSessionService(db)
		ownerCache := newSessionOwnerCache(maxSessionOwnerCacheEntries)
		_ = b.liveEvents.Subscribe(func(ev *turn.Event) {
			if ev == nil || ev.SessionID == "" {
				return
			}
			ownerID, ok := ownerCache.resolve(ctx, ev.SessionID, sessionLookup)
			if !ok || ownerID != principal.OwnerID {
				return
			}
			hub.Publish(principal.OwnerID, &turn.HubFrame{
				Stream:     turn.HubStreamChat,
				Type:       ev.Kind,
				SessionID:  ev.SessionID,
				SessionSeq: ev.Sequence,
				TurnID:     ev.TurnID,
				Payload:    ev.Payload,
			})
		})
	}
	approvalTargets := approvalChannels(built.approvers, built.ownerRoute, built.workflowRoute)
	var onGrantUsed func(context.Context)
	if built.accessRecorder != nil {
		onGrantUsed = built.accessRecorder.StandingGrantUsed
	}
	var actionReviewer toolbroker.ActionReviewer
	if cfg.Reviewer.Enabled {
		s.actionReviewer = &lateActionReviewer{}
		actionReviewer = s.actionReviewer
	}
	s.constitutionPreGate = &lateConstitutionPreGate{ownerHalt: b.haltGate, required: cfg.Constitution.Required}
	s.remoteExecutor = &lateRemoteExecutor{}
	return toolWiring{
		observer:                 b.fanoutToolObserver(toolObserver(toolRecorder)),
		decider:                  approval.Decider(approvalTargets),
		durableApprovals:         s.durableApprovals,
		access:                   auraagent.NewVersionedAccessPolicy(b.servingDir, principal.NewStandingGrantStore(db), onGrantUsed),
		reachable:                approval.Reachable(approvalTargets),
		fullViewLimit:            approval.FullViewLimit(approvalTargets),
		observeTaintRelief:       toolRecorder.RecordTaintRelief,
		observeTaintedTrustGrant: toolRecorder.RecordTaintedTrustGrant,
		resilience:               resilienceRecorder,
		observeReadCache:         toolRecorder.RecordReadCacheEvent,
		actionReviewer:           actionReviewer,
		policyPreGate:            s.constitutionPreGate,
		remoteExecutor:           s.remoteExecutor,
		observeOutputOffloaded:   toolRecorder.RecordOutputOffloaded,
		observeArtifactInspect:   toolRecorder.RecordArtifactInspect,
	}, nil
}

func (b *build) buildServerTools(ctx context.Context) error {
	cfg, db, s := b.cfg, b.db, b.server
	notifiers := handoffNotifiers(s.channels)
	if cfg.Channels.HTTP.Enabled {
		httpNotifier, err := newHTTPHandoffNotifier(s.ownerRoute, s.approvalAdapters)
		if err != nil {
			return err
		}
		notifiers = append(notifiers, httpNotifier)
	}
	var handoffTimeout time.Duration
	if cfg.Access != nil {
		handoffTimeout = time.Duration(cfg.Access.HandoffTimeout)
	}
	handoffLeaderGate, _ := b.meshLeaderGate()
	handoffOps := handoffOperationDeps(cfg, db, nil, b.registry, b.logger)
	handoffMod, err := handoff.New(&handoff.ModuleDeps{
		DB:            db,
		Notifiers:     notifiers,
		LeaderGate:    handoffLeaderGate,
		Timeout:       handoffTimeout,
		Deliver:       handoffOps.Deliver,
		PersonaAuthor: handoffOps.PersonaAuthor,
		ClosedMessage: handoffOps.ClosedMessage,
		TimeoutMessage: func(agentID string) string {
			definition, _ := b.registry.Lookup(agentID)
			return definition.Message(auraagent.MessageHandoffTimeoutClosed)
		},
		AppendReply:  handoffOps.AppendReply,
		RecordAction: handoffOps.RecordAction,
		OnChanged: func(context.Context) {
			if s.inboxHooks != nil {
				s.inboxHooks.Emit(principal.OwnerID)
			}
		},
		OnTimedOut: func(nCtx context.Context, h *handoff.Handoff) {
			if s.inboxHooks != nil {
				s.inboxHooks.Emit(principal.OwnerID)
			}
			if s.appPush != nil && h != nil {
				label := h.PrincipalID
				if s.botsMod != nil && s.botsMod.Store() != nil {
					if person, ok, pErr := s.botsMod.Store().GetPerson(nCtx, h.AgentID, h.PrincipalID); pErr == nil && ok {
						label = cmp.Or(person.DisplayName, person.Username, label)
					}
				}
				_ = s.appPush.Notify(nCtx, &appdevice.NotifyRequest{
					OwnerID:     principal.OwnerID,
					EventType:   appdevice.PushEventProactiveAlert,
					RefID:       "handoff-timeout:" + h.SessionID,
					Title:       label + " waited for a day",
					Text:        "The bot took back over after 24 hours without a reply.",
					Priority:    appdevice.PushPriorityNormal,
					CollapseKey: "visitor:" + h.SessionID,
				})
			}
		},
		OnVisitorMessage: func(nCtx context.Context, msg *handoff.VisitorMessage, _ *handoff.Handoff) {
			if s.inboxHooks != nil {
				s.inboxHooks.Emit(principal.OwnerID)
			}
			if s.appPush != nil && msg != nil {
				label := cmp.Or(msg.DisplayName, msg.PrincipalID, "Visitor")
				_ = s.appPush.Notify(nCtx, &appdevice.NotifyRequest{
					OwnerID:     principal.OwnerID,
					EventType:   appdevice.PushEventProactiveAlert,
					RefID:       "visitor-msg:" + msg.SessionID,
					Title:       "New message from " + label,
					Text:        principal.TruncatePreview(msg.Text, 160),
					Priority:    appdevice.PushPriorityTimeSensitive,
					CollapseKey: "visitor:" + msg.SessionID,
				})
			}
		},
		HasConnectedApp: func(cCtx context.Context) bool {
			return hasConnectedAppDevice(cCtx, s.appStore, b.clock.Now())
		},
		Logger: handoffOps.Logger,
	})
	if err != nil {
		return err
	}
	s.handoffMod = handoffMod
	if s.handoffGate != nil {
		s.handoffGate.bind(handoffMod.Gate())
	}
	if s.handoffMessages != nil {
		s.handoffMessages.bind(handoffMod.Messages())
	}
	if err := b.registerModule("handoff", handoffMod); err != nil {
		return err
	}
	if s.botsMod != nil {
		if err := b.registerModule("bots", s.botsMod); err != nil {
			return err
		}
		if err := b.group.Add(server.Background("bot_version_retention", func(bgCtx context.Context) {
			_ = s.botsMod.RunVersionRetention(bgCtx)
		})); err != nil {
			return err
		}
	}
	if err := b.broker.RegisterProvider(email.NewToolProvider(s.emailMailboxes...)); err != nil {
		return err
	}
	regClient, err := b.ensureRegistryClient()
	if err != nil {
		return err
	}
	pluginMod, err := buildPluginModule(ctx, cfg, db, b.broker, b.result.CapabilityReport, b.workspaceTracker, regClient, newBrowserOpenerAdapter(b.browserMod), s.resilienceOnTransition, b.sharedSecretVault(), s.appIdentity, b.logger)
	if err != nil {
		return err
	}
	b.pluginMod = pluginMod
	b.plugins = pluginMod.Service()
	if err := b.registerModule("plugin", pluginMod); err != nil {
		return err
	}
	pluginMod.WarnUnavailable(ctx, b.registry.Definitions())
	if pluginMod.HasConnectors() {
		logger := b.logger
		if err := b.group.Defer("plugin_connector", func(ctx context.Context) error {
			if err := pluginMod.Close(ctx); err != nil {
				logger.WarnContext(ctx, "connector plugin shutdown", "component", "plugin_connector", "error", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if err := b.startMCPServers(ctx, pluginMod); err != nil {
		return err
	}
	if pluginMod.HotReloadEnabled() {
		reloadRecorder, err := telemetry.NewPluginReloadRecorder(b.meters())
		if err != nil {
			return err
		}
		var mcpRuntime plugin.MCPPluginRuntime
		if s.mcp != nil {
			mcpRuntime = &mcpPluginRuntimeAdapter{cfg: cfg, mod: s.mcp}
		}
		reconciler := pluginMod.NewReconciler(mcpRuntime, reloadRecorder)
		if err := reconciler.SeedApplied(ctx); err != nil {
			return err
		}
		s.pluginReconciler = reconciler
	}
	pluginCheck, pluginChecked, err := pluginHealthCheck(pluginMod, s.mcp, time.Duration(cfg.Health.CheckTimeout))
	if err != nil {
		return err
	}
	if pluginChecked {
		b.addHealthCheck(&pluginCheck)
	}
	return nil
}

func (b *build) startMCPServers(ctx context.Context, plugins *plugin.Module) error {
	cfg, logger := b.cfg, b.logger
	mcpPlugins := mcpPluginsFromBackends(plugins.MCPBackends())
	allowEmpty := plugins != nil && plugins.HotReloadEnabled()
	if !allowEmpty && len(configuredMCPServers(cfg)) == 0 && len(mcpPlugins) == 0 {
		return nil
	}
	if err := checkMCPWorkingDir(cfg, mcpPlugins); err != nil {
		return err
	}
	var circuitCfg *resilience.CircuitConfig
	if cfg.Resilience != nil {
		c := cfg.Resilience.DependencyCircuit
		circuitCfg = &c
	}
	vaultStore, err := openVaultStoreAdapter(ctx, cfg, b.db, b.server.appIdentity, b.sharedSecretVault())
	if err != nil {
		return fmt.Errorf("open secret vault for mcp: %w", err)
	}
	mod, err := mcp.New(ctx, &mcp.ModuleDeps{
		Config:       cfg.MCP,
		Plugins:      mcpPlugins,
		Broker:       b.broker,
		DB:           b.db,
		Vault:        vaultStore,
		Meters:       b.meters(),
		Capabilities: b.result.CapabilityReport,
		Personas:     b.registry.Definitions(),
		CheckTimeout: time.Duration(cfg.Health.CheckTimeout),
		TaintTracker: b.workspaceTracker,
		Circuit:      circuitCfg,
		OnTransition: b.server.resilienceOnTransition,
		AllowEmpty:   allowEmpty,
		Logger:       logger,
	})
	if err != nil {
		return err
	}
	b.server.mcp = mod
	if err := b.registerModule("mcp", mod); err != nil {
		_ = mod.Close(context.WithoutCancel(ctx))
		return err
	}
	return b.group.Defer("mcp", func(ctx context.Context) error {
		if err := mod.Close(ctx); err != nil {
			logger.WarnContext(ctx, "mcp shutdown", "component", "mcp", "error", err)
		}
		return nil
	})
}

func (b *build) buildServerDurable() error {
	runtime, err := b.durableRuntime()
	if err != nil {
		return err
	}
	sessions, err := durablesqlite.NewSessionStore(&durablesqlite.SessionStoreOptions{DB: b.db, Turns: b.turns})
	if err != nil {
		return err
	}
	approvalCards := durablesqlite.NewApprovalCardStore(b.db)
	clarifications := durablesqlite.NewClarificationStore(b.db)
	bridge := newDurableClarificationBridge(b.server.channels)
	bridge.appEnabled = b.cfg.Channels.App.Enabled
	bridge.hub = b.server.appHub
	resolver := durablesqlite.NewClarificationResolver(b.db, runtime, b.clock, bridge, bridge)
	bridge.bind(clarifications, resolver)
	b.server.clarificationStore = clarifications
	b.server.clarificationResolver = resolver
	b.server.clarificationBridge = bridge
	if b.broker != nil {
		if err := b.broker.RegisterProvider(clarify.NewToolProvider(clarify.NewAdapter(&clarify.AdapterDeps{
			Store:         clarifications,
			Opener:        bridge,
			Closer:        bridge,
			Secrets:       b.liveStrictSecretSource(),
			Timeout:       func(string) time.Duration { return time.Duration(b.cfg.Access.ClarificationTimeout) },
			Clock:         b.clock,
			ScopeResolver: resolveClarificationScope,
		}))); err != nil {
			return err
		}
	}
	b.server.durableConfig = &runtimeengine.DurableConfig{
		Sessions:      sessions,
		Runtime:       runtime,
		ApprovalCards: approvalCards,
		PendingWaits:  durable.CompositePendingWaitSource(approvalCards, clarifications),
	}
	if b.server.durableApprovals != nil {
		standingRecorder := &durableStandingGrantAdapter{
			recorder: principal.NewStandingGrantRecorder(principal.NewStandingGrantStore(b.db), turnstore.NewOwnerActionRecorder(b.db)),
		}
		scopedRecorder := &durableScopedGrantAdapter{
			store: shellexec.NewAllowStore(b.db),
			now:   b.clock.Now,
		}
		b.server.approvalSettlement = &compositeApprovalSettlementHook{
			appDevice: b.server.appStore,
		}
		requireBiometricPurchase := b.result.Config.Purchases.RequireBiometricAppApproval
		resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
			DB:                          b.db,
			Runtime:                     runtime,
			Clock:                       b.clock,
			StandingGrants:              standingRecorder,
			ScopedGrants:                scopedRecorder,
			Closer:                      b.server.durableApprovals,
			UnlockVerifier:              b.server.appStore,
			SettlementHook:              b.server.approvalSettlement,
			RequireBiometricForPurchase: &requireBiometricPurchase,
		})
		b.server.durableApprovals.BindResolver(resolver)
	}
	b.server.hostedHandlers = append(b.server.hostedHandlers, runtimeengine.HandlerName)
	return nil
}

func (b *build) buildTurnRuntime() error {
	if b.liveEvents == nil {
		return invalidOptions("the turn runtime requires the live event bus")
	}
	var durableConfig *runtimeengine.DurableConfig
	var countTurn func(context.Context, *turn.TurnRequest)
	var channels []runtimechannelhost.ChannelPort
	if b.onServer() {
		if err := b.buildServerDurable(); err != nil {
			return err
		}
		durableConfig = b.server.durableConfig
		recorder := b.server.personaRecorder
		countTurn = func(ctx context.Context, req *turn.TurnRequest) {
			recorder.Turn(ctx, req.AgentID)
		}
		channels = b.server.channels
		if b.commandCenterMod != nil || b.staffMod != nil {
			b.presenceBridge = newCommandCenterPresenceBridge()
			channels = b.presenceBridge.WrapChannels(channels)
		}
	}
	hooksEngine, err := hooks.NewEngine(&hooks.EngineConfig{
		Config:        b.cfg.Hooks,
		Scripts:       &skillsScriptSource{engine: b.skillsEngine},
		WorkspaceRoot: "",
		Vault:         b.sharedSecretVault(),
	})
	if err != nil {
		return err
	}
	b.hooksEngine = hooksEngine
	var broker turn.ToolBroker = terminal.DenyPolicy{}
	b.operationPort = harness.NewOperationPort()
	execOpts := append([]harness.ExecutorOption{harness.WithToolBudget(toolBudgetFromRuntime(&b.cfg.Runtime)), harness.WithOperations(b.operationPort), harness.WithHooks(b.hooksEngine)}, b.execOpts...)
	if dd := deferredDiscoveryFromTools(b.cfg.Tools); dd != nil {
		execOpts = append(execOpts, harness.WithDeferredDiscovery(*dd))
	}
	if b.builtin != nil {
		broker = b.builtin
		execOpts = append(execOpts, harness.WithBuiltinToolExecutor(b.builtin))
	}
	executor, err := harness.NewExecutor(
		"aura", b.primaryModel(), b.models, b.sessions, broker, nil, b.logger, execOpts...,
	)
	if err != nil {
		return err
	}
	b.executor = executor
	turnHooks := slices.Clone(b.turnHooks)
	if b.onServer() && b.db != nil {
		titler, tErr := buildSessionTitler(b.cfg, b.liveCfg, b.db, budgetedSourceOrNil(b.budgetedModels()), b.server.appHub, b.logger)
		if tErr != nil {
			return tErr
		}
		if err := b.group.Add(server.Background("session_titler", titler.Run)); err != nil {
			return err
		}
		turnHooks = append(turnHooks, titler)
	}
	outcomeHooks := slices.Clone(b.outcomeHooks)
	if b.onServer() && b.db != nil {
		if updStore, uErr := inbox.NewUpdateStore(b.db, b.clock.Now); uErr == nil {
			b.server.inboxUpdates = updStore
		}
		if b.server.inboxHooks == nil {
			b.server.inboxHooks = inbox.NewSourceHooks()
		}
		var updSink appdevice.InboxUpdateSink
		if b.server.inboxUpdates != nil {
			updSink = &inboxUpdateSinkAdapter{
				store: b.server.inboxUpdates,
				hooks: b.server.inboxHooks,
				vault: b.sharedSecretVault(),
			}
		}
		b.server.appNotifier = &ownerNotifier{
			db:            b.db,
			cfg:           b.cfg,
			liveCfg:       b.liveCfg,
			registry:      b.registry,
			vault:         b.sharedSecretVault(),
			sessions:      b.sessions,
			approvalCards: durablesqlite.NewApprovalCardStore(b.db),
			clarStore:     durablesqlite.NewClarificationStore(b.db),
			inboxSink:     updSink,
			clock:         b.clock.Now,
		}
		outcomeHooks = append(outcomeHooks, longJobPushOutcomeHook{notifier: b.server.appNotifier})
	}
	var onTurnCancel func(context.Context, *turn.TurnRequest)
	if b.childMod != nil || b.commandCenterMod != nil || b.staffMod != nil {
		childMod := b.childMod
		ccMod := b.commandCenterMod
		staffMod := b.staffMod
		logger := b.logger
		onTurnCancel = func(ctx context.Context, req *turn.TurnRequest) {
			if req == nil || strings.TrimSpace(req.SessionID) == "" {
				return
			}
			cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			now := time.Now().UTC()
			if staffMod != nil && strings.TrimSpace(req.TurnID) != "" {
				if err := staffMod.CancelGroupsByTurn(cancelCtx, req.SessionID, req.TurnID); err != nil && logger != nil {
					logger.WarnContext(cancelCtx, "cancel staff groups on parent turn cancel", "component", "staff", "session_id", req.SessionID, "turn_id", req.TurnID, "error", err)
				}
			}
			if childMod != nil {
				if strings.TrimSpace(req.TurnID) != "" {
					if _, err := childMod.CancelByParentTurn(cancelCtx, req.SessionID, req.TurnID, now); err != nil && logger != nil {
						logger.WarnContext(cancelCtx, "cancel turn child delegations on parent turn cancel", "component", "child", "session_id", req.SessionID, "turn_id", req.TurnID, "error", err)
					}
				}
				if _, err := childMod.CancelTree(cancelCtx, req.SessionID, now, true); err != nil && logger != nil {
					logger.WarnContext(cancelCtx, "cancel child tree on parent turn cancel", "component", "child", "session_id", req.SessionID, "error", err)
				}
			}
			if ccMod != nil && strings.TrimSpace(req.TurnID) != "" {
				if _, err := ccMod.Manager().CancelRunsByParentTurn(cancelCtx, req.SessionID, req.TurnID); err != nil && logger != nil {
					logger.WarnContext(cancelCtx, "cancel command center runs on parent turn cancel", "component", "commandcenter", "session_id", req.SessionID, "turn_id", req.TurnID, "error", err)
				}
			}
			if staffMod != nil && strings.TrimSpace(req.TurnID) != "" {
				if err := staffMod.CancelClarificationsByParentTurn(cancelCtx, req.SessionID, req.TurnID); err != nil && logger != nil {
					logger.WarnContext(cancelCtx, "cancel staff clarifications on parent turn cancel", "component", "staff", "session_id", req.SessionID, "turn_id", req.TurnID, "error", err)
				}
			}
		}
	}
	defaultOwnerCollection := ""
	if b.knowledge != nil {
		defaultOwnerCollection = knowledge.DefaultCollectionID
	}
	engine, err := runtimeengine.New(&runtimeengine.Deps{
		Events:         b.events,
		Dedupe:         turnstore.NewDedupeStore(b.db),
		Executor:       executor,
		TaintReader:    turnstore.NewTaintReader(b.db),
		Logger:         b.logger,
		Config:         b.cfg.Runtime,
		DefaultAgentID: auraagent.DefaultID,
		Personas: auraagent.RegistryPersonas{
			Registry:                    b.registry,
			Directory:                   b.servingDir,
			DefaultKnowledgeContextMode: b.cfg.Knowledge.EffectiveContextMode(),
			DefaultOwnerCollection:      defaultOwnerCollection,
		},
		ProviderDisplayName:    b.providerDisplayName,
		RepliesToRequester:     b.repliesToRequester,
		Skills:                 b.modules.skillRenderer,
		Durable:                durableConfig,
		PostTurnHook:           composeTurnHooks(turnHooks),
		PostTurnOutcomeHook:    composeOutcomeHooks(outcomeHooks),
		OnTurnCancel:           onTurnCancel,
		CountTurn:              countTurn,
		LiveEvents:             b.liveEvents,
		Channels:               channels,
		SpeechReplySynthesizer: b.voiceMod.SpeechReplySynthesizer(),
		HaltGate:               b.haltGate,
		OwnerHeard: func(hCtx context.Context) {
			switch {
			case b.server != nil && b.server.constitutionMod != nil:
				recordEstateActivity(hCtx, b.server.constitutionMod.Service(), principal.OwnerID, b.logger)
			case b.chat != nil:
				if err := constitution.TouchOwnerActivity(hCtx, b.db, principal.OwnerID, time.Now()); err != nil {
					b.logger.WarnContext(hCtx, "record owner activity failed", "component", "constitution", "err", err)
				}
			}
		},
		BotSpendExceeded: func(sCtx context.Context, agentID, principalID string, limitMicros int64) (string, bool) {
			if b.server == nil || b.server.botsMod == nil || b.server.botsMod.Service() == nil {
				return "", false
			}
			def, ok := b.registry.Lookup(agentID)
			if !ok || !def.IsBot() {
				return "", false
			}
			reply, _, err := b.server.botsMod.Service().HandleSpendExceeded(sCtx, agentID, principalID, limitMicros)
			if err != nil {
				return "", false
			}
			return reply, true
		},
	})
	if err != nil {
		return err
	}
	b.engine = engine
	if b.onServer() && b.server.commandTurns != nil {
		b.server.commandTurns.bind(engine)
	}
	return nil
}

func (b *build) buildSurface(ctx context.Context) error {
	if b.onServer() {
		return b.buildServerSurface(ctx)
	}
	return b.buildChatSurface(ctx)
}

func (b *build) buildServerSurface(ctx context.Context) error {
	steps := []func() error{
		b.buildChannelHost,
		b.buildBroadcast,
		func() error { return b.buildSchedule(ctx) },
		b.wireChildParts,
		b.buildOperations,
		func() error { return b.buildWorkflowHost(ctx) },
		b.registerExecJobsStage,
		b.buildDurableHost,
		b.wireExecWakeup,
		b.wireCommandCenterParts,
		b.wireStaffParts,
		b.buildProbe,
		b.wireWorkflowParts,
		b.bindErasureRuns,
		b.addEdgeListeners,
		b.registerSweeps,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func (b *build) buildChannelHost() error {
	var err error
	b.server.host, err = runtimeengine.NewHost(b.engine, b.logger)
	return err
}

func (b *build) buildBroadcast() error {
	cfg, db, logger, s := b.cfg, b.db, b.logger, b.server
	broadcastEffects, err := newChannelEffects(db, logger)
	if err != nil {
		return err
	}
	senders := buildBroadcastSenders(cfg, s.channels, broadcastEffects, b.sessions, &appBroadcastDeps{
		hub: s.appHub,
		push: func() *appdevice.PushDispatcher {
			return s.appPush
		},
		notifier: s.appNotifier,
		now:      b.clock.Now,
		logger:   logger,
	})
	broadcastRecorder, err := telemetry.NewBroadcastRecorder(b.meters())
	if err != nil {
		return err
	}
	s.broadcastRuntime, err = b.durableRuntime()
	if err != nil {
		return err
	}
	s.broadcastMod, err = broadcast.New(&broadcast.ModuleDeps{
		Config:  cfg.Broadcast,
		DB:      db,
		Senders: senders,
		Runtime: s.broadcastRuntime,
		Clock:   b.clock,
		Effects: func() (broadcast.EffectReconciler, error) {
			return &broadcastEffectReconciler{executor: broadcastEffects}, nil
		},
		EffectProviders: func() (map[string]effect.Provider, error) {
			return broadcastEffectProviders(cfg, db, logger)
		},
		Logger:   logger,
		Observer: broadcastRecorderObserver(broadcastRecorder),
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("broadcast", s.broadcastMod); err != nil {
		return err
	}
	if s.resilienceAlerts != nil {
		s.resilienceAlerts.set(s.broadcastMod.Broadcaster())
	}
	registrar, ok := s.broadcastRuntime.(durable.HandlerRegistrar)
	if !ok || registrar == nil {
		return errors.New("broadcast handler target does not accept handlers")
	}
	registrar.RegisterHandler(broadcast.HandlerName, s.broadcastMod.Handle)
	s.hostedHandlers = append(s.hostedHandlers, broadcast.HandlerName)
	broadcastMod := s.broadcastMod
	return b.group.Add(&lifecycleStage{name: "broadcast_resume", start: func(ctx context.Context) error {
		resumed, err := broadcastMod.Resume(ctx)
		if err != nil {
			return err
		}
		if resumed > 0 {
			logger.InfoContext(ctx, "resumed broadcast runs", "component", "broadcast", "count", resumed)
		}
		return nil
	}})
}

func (b *build) buildSchedule(ctx context.Context) error {
	cfg, db, logger, s := b.cfg, b.db, b.logger, b.server
	scheduleRecorder, err := telemetry.NewScheduleRecorder(b.meters())
	if err != nil {
		return err
	}
	s.scheduledWorkflows = &scheduleWorkflows{}
	scriptSource := &skillsScriptSource{engine: b.skillsEngine}
	triggerRunner := trigger.NewSandboxRunner(&trigger.SandboxRunnerConfig{
		Scripts:     scriptSource,
		StagingRoot: triggerStagingRoot(cfg),
		Vault:       b.sharedSecretVault(),
	})
	leaderGate, err := b.meshLeaderGate()
	if err != nil {
		return err
	}
	if s.pushQuietHours == nil {
		s.pushQuietHours = newBroadcastQuietHoursPolicy(&cfg.Broadcast)
		if cfg.Owner != nil {
			s.pushQuietHours.Apply(&cfg.Broadcast, cfg.Owner.Timezone)
		}
	}
	s.scheduleMod, err = schedule.New(&schedule.ModuleDeps{
		Config: cfg.Scheduler,
		DB:     db,
		Turns: &engineTurnRunner{
			engine:           b.engine,
			sessions:         b.sessions,
			taintReader:      turnstore.NewTaintReader(db),
			workflows:        s.scheduledWorkflows,
			webTools:         webToolsOfPersona(func() (*auraagent.Registry, error) { return b.registry, nil }),
			personas:         b.registry,
			ledger:           b.ledger,
			liveCfg:          b.liveCfg,
			securityPolicy:   b.securityPolicy,
			sandboxSupported: sandbox.ReadOnlyScratchSupported(),
			clock:            b.clock.Now,
		},
		Notify:     &cronNotifier{broadcaster: s.broadcastMod.Broadcaster(), notifier: s.appNotifier},
		Starter:    s.broadcastRuntime,
		Logger:     logger,
		Observer:   scheduleRecorderObserver(scheduleRecorder),
		Trigger:    triggerRunner,
		TriggerPin: scriptSource,
		HaltGate:   s.constitutionHaltGate,
		QuietHours: s.pushQuietHours,
		Reminders: &appReminderDeliverer{
			notifier:     s.appNotifier,
			appServerRef: &s.appServerRef,
			channels:     func() []runtimechannelhost.ChannelPort { return s.channels },
			broadcaster:  s.broadcastMod.Broadcaster(),
			store: func() *schedule.SQLiteStore {
				if s.scheduleMod == nil {
					return nil
				}
				return s.scheduleMod.Store()
			},
			logger: logger,
			now:    b.clock.Now,
		},
		Changes: &appAutomationsChangeNotifier{appServerRef: &s.appServerRef},
		SavedViewRenewal: func() schedule.SavedViewRenewalRunner {
			s.savedViewRenewal = &lateSavedViewRenewal{}
			return s.savedViewRenewal
		}(),
		Timezone:       &liveOwnerTimezone{liveCfg: b.liveCfg, cfg: cfg},
		Draft:          &modelDraftCompleter{models: b.budgetedModels(), liveCfg: b.liveCfg, cfg: cfg},
		Vault:          b.sharedSecretVault(),
		SecretSource:   b.liveStrictSecretSource(),
		Privacy:        s.appNotifier,
		ChannelAliases: &broadcastAliasResolver{broadcaster: s.broadcastMod.Broadcaster()},

		WorkflowChecker: func(ctx context.Context, id string) error {
			return checkScheduledWorkflow(ctx, cfg, db, id)
		},
		Routines: func() schedule.RoutinePort {
			s.scheduleRoutines = &lateScheduleRoutinePort{db: db, turns: turnstore.NewTurnStore(db)}
			return s.scheduleRoutines
		}(),
		WebTools:   webToolsOfPersona(func() (*auraagent.Registry, error) { return b.registry, nil }),
		Owner:      s.broadcastMod.Broadcaster(),
		LeaderGate: leaderGate,
		RunOutputs: &cronRunOutputReader{broadcasts: s.broadcastMod.Store(), sessions: b.sessions},
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("schedule", s.scheduleMod); err != nil {
		return err
	}
	b.bindings = append(b.bindings, s.scheduleMod.ReminderBindings()...)
	b.bindings = append(b.bindings, s.scheduleMod.AutomationBindings()...)
	if s.reminderAnswerer != nil {
		s.reminderAnswerer.Bind(s.scheduleMod)
	}
	registrar, ok := s.broadcastRuntime.(durable.HandlerRegistrar)
	if !ok || registrar == nil {
		return errors.New("schedule handler target does not accept handlers")
	}
	registrar.RegisterHandler(schedule.HandlerName, s.scheduleMod.Handle)
	s.hostedHandlers = append(s.hostedHandlers, schedule.HandlerName)
	scheduleMod, host := s.scheduleMod, s.host
	if err := b.group.Add(&lifecycleStage{name: "schedule_resume", start: func(ctx context.Context) error {
		resumed, err := scheduleMod.Resume(ctx)
		if err != nil {
			return err
		}
		if resumed > 0 {
			logger.InfoContext(ctx, "resumed schedule runs", "component", "schedule", "count", resumed)
		}
		return nil
	}}); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("schedule_pass", scheduleMod.RunPass)); err != nil {
		return err
	}
	workflowStore, wfStoreErr := workflow.NewStore(db, b.turns)
	if wfStoreErr != nil {
		return wfStoreErr
	}
	var nodeApprovalCards durable.ApprovalCardStore
	var onExternalApprovalOpened func(context.Context, *durable.ApprovalCard)
	if s.durableApprovals != nil {
		nodeApprovalCards = s.durableApprovals.Store()
		onExternalApprovalOpened = s.durableApprovals.NotifyExternalCardOpened
	}
	s.nodeTransport = &deferredAppNodeTransport{}
	nodeSecrets := slices.Concat(configuredToolSecrets(cfg.Tools), emailAccountSecrets(cfg), activePluginSecrets(ctx, cfg, db))
	var presencePub func(ownerID string, frame *turn.HubFrame)
	if s.appHub != nil {
		hub := s.appHub
		presencePub = func(ownerID string, frame *turn.HubFrame) {
			hub.Publish(ownerID, frame)
		}
	}
	nodesMod, err := buildNodesModule(&nodesModuleWiring{
		cfg:               cfg.Nodes,
		db:                db,
		devices:           s.appStore,
		identity:          s.appIdentity,
		transport:         s.nodeTransport,
		approvalCards:     nodeApprovalCards,
		onApprovalOpened:  onExternalApprovalOpened,
		artifacts:         b.artifacts,
		registry:          b.registry,
		haltGate:          s.constitutionHaltGate,
		presencePublisher: presencePub,
		meshStatusLookup: func(lookupCtx context.Context, ownerID, meshNodeID string) string {
			if s.meshMod == nil || s.meshMod.Service() == nil {
				return ""
			}
			return s.meshMod.Service().PeerStatus(lookupCtx, ownerID, meshNodeID)
		},
		onDevicePanic: func(panicCtx context.Context, ownerID, deviceID string) {
			if s.desktopMod != nil && s.desktopMod.Service() != nil {
				if _, pErr := s.desktopMod.Service().AbortDeviceSessions(panicCtx, ownerID, deviceID, "device panic halted"); pErr != nil {
					logger.WarnContext(panicCtx, "abort desktop sessions on device panic failed", "device_id", deviceID, "err", pErr)
				}
			}
		},
		secrets: func() []string { return nodeSecrets },
		clock:   b.clock.Now,
		logger:  logger,
	})
	if err != nil {
		return err
	}
	s.nodesMod = nodesMod
	if s.remoteExecutor != nil {
		s.remoteExecutor.Bind(s.nodesMod.Service().RemoteExecutor())
	}
	if s.approvalSettlement != nil {
		s.approvalSettlement.BindNodes(s.nodesMod.Service().Store())
	}
	if err := b.registerModule("nodes", s.nodesMod); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("nodes_retention", s.nodesMod.Service().RunRetentionLoop)); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("nodes_lease_sweeper", s.nodesMod.Service().RunLeaseSweeper)); err != nil {
		return err
	}
	if err := b.maybeStartStandaloneNodeTunnel(ctx, cfg, logger); err != nil {
		return err
	}
	var desktopMeter metric.Meter
	if mp := b.meters(); mp != nil {
		desktopMeter = mp.Meter("aura.desktop")
	}
	remoteDesktopBackend := newRemoteNodeDesktopBackend(s.nodesMod.Service(), time.Duration(cfg.Desktop.LiveNode.CommandTimeout), b.clock.Now)
	remoteDesktopInspector := &appDesktopNodeInspector{
		devices:  s.appStore,
		nodesSvc: s.nodesMod.Service(),
		meshService: func() *mesh.Service {
			if s.meshMod == nil {
				return nil
			}
			return s.meshMod.Service()
		},
	}
	var desktopNodeBackend desktop.DesktopBackend = remoteDesktopBackend
	var desktopNodeInspector desktop.NodeDeviceInspector = remoteDesktopInspector
	var localAstralAbort *localAstralAbortHook
	var localAstralBackend *localAstralNodeBackend
	var localInspector desktop.NodeDeviceInspector

	astralDriver := b.opts.Server.AstralDriver
	var ownedAstralIPC *nodeclientdesktop.IPCDriver
	if astralDriver == nil && (b.opts.Server.AstralIPCFDSet || b.opts.Server.AstralIPCFD > 0) {
		boot, bootErr := nodeclientdesktop.ReadIPCBootstrapFromFD(b.opts.Server.AstralIPCFD)
		if bootErr != nil {
			return fmt.Errorf("read local astral ipc bootstrap: %w", bootErr)
		}
		ipcDrv, dialErr := nodeclientdesktop.DialIPCDriver(ctx, boot)
		if dialErr != nil {
			return fmt.Errorf("dial local astral ipc bridge: %w", dialErr)
		}
		astralDriver = ipcDrv
		ownedAstralIPC = ipcDrv
	}
	if astralDriver != nil {
		astralDataDir, dataDirErr := storage.ResolveDataRoot(&cfg.Storage)
		if dataDirErr != nil {
			if ownedAstralIPC != nil {
				_ = ownedAstralIPC.Close()
			}
			return fmt.Errorf("resolve local astral data root: %w", dataDirErr)
		}
		privKey, keyErr := loadOrCreateLocalAstralKeypair(astralDataDir)
		if keyErr != nil {
			if ownedAstralIPC != nil {
				_ = ownedAstralIPC.Close()
			}
			return fmt.Errorf("initialize local astral keypair: %w", keyErr)
		}
		localAstralAbort = &localAstralAbortHook{}
		liveAdapter, adapterErr := nodeclientdesktop.NewLiveAdapter(astralDriver, privKey, localAstralAbort.onAbort)
		if adapterErr != nil {
			if ownedAstralIPC != nil {
				_ = ownedAstralIPC.Close()
			}
			return fmt.Errorf("build local astral live adapter: %w", adapterErr)
		}
		localAstralBackend = &localAstralNodeBackend{
			adapter:         liveAdapter,
			cfg:             cfg.Desktop,
			now:             b.clock.Now,
			onOverlayAction: localAstralAbort.onOverlayAction,
		}
		localInspector = &localAstralNodeInspector{
			devices: s.appStore,
			driver:  astralDriver,
			pubKey:  privKey.PublicKey().Bytes(),
		}
		desktopNodeBackend = NewCompositeDesktopNodeBackend(localAstralBackend, "", remoteDesktopBackend)
		desktopNodeInspector = NewCompositeDesktopNodeInspector(
			localInspector,
			"",
			remoteDesktopInspector,
			s.nodesMod.Service(),
		)
	}

	pairedPeerIPsFn := func(lookupCtx context.Context) []netip.Addr {
		if s.meshMod == nil || s.meshMod.Service() == nil {
			return nil
		}
		endpoints, pErr := s.meshMod.Service().ActivePeerEndpoints(lookupCtx)
		if pErr != nil {
			return nil
		}
		return extractPeerIPsFromEndpoints(endpoints)
	}
	var localGrounder desktop.UIGrounder
	if strings.TrimSpace(cfg.Desktop.Grounding.GrounderNodeID) != "" {
		localGrounder = desktop.NewRemoteNodeGrounder(
			&cfg.Desktop.Grounding,
			&appNodeGrounderTransport{nodesSvc: s.nodesMod.Service()},
			principal.OwnerID,
		)
	} else {
		localGrounder = desktop.NewOpenAICompatLocalGrounder(
			&cfg.Desktop.Grounding,
			nil,
			&appGroundingSecretResolver{vault: b.sharedSecretVault()},
			nil,
		).WithPairedPeerIPsProvider(pairedPeerIPsFn)
	}
	var cloudGrounder desktop.UIGrounder
	if budgeted := b.budgetedModels(); budgeted != nil {
		cloudGrounder = &appCloudVisionGrounder{
			models:  budgeted,
			liveCfg: b.liveCfg,
			cfg:     cfg,
		}
	}
	desktopMod, err := desktop.New(&desktop.Deps{
		Config:           cfg.Desktop,
		DB:               db,
		NodeBackend:      desktopNodeBackend,
		NodeInspector:    desktopNodeInspector,
		HaltGate:         s.constitutionHaltGate,
		NodeDirectory:    &appDesktopNodeDirectory{devices: s.appStore, nodesSvc: s.nodesMod.Service(), localInspector: localInspector},
		RemoteAbort:      &appRemoteAbortBroadcaster{nodesSvc: s.nodesMod.Service()},
		Artifacts:        b.artifacts,
		ApprovalCards:    nodeApprovalCards,
		OnApprovalOpened: onExternalApprovalOpened,
		SecretSource:     b.liveStrictSecretSource(),
		VaultResolver:    desktopVaultResolver{},
		TaintRecorder: &appTalkTaintRecorder{
			sessions: b.sessions,
			events:   b.events,
			now:      b.clock.Now,
		},
		TalkBridge: &appDesktopTalkBridge{
			manager: func() *talk.Manager {
				if s.talkMod == nil {
					return nil
				}
				return s.talkMod.Manager()
			},
		},
		EgressChecker: &appLocalOnlyEgressChecker{
			liveCfg:   b.liveCfg,
			cfg:       cfg,
			peerIPsFn: pairedPeerIPsFn,
			nodesSvc:  s.nodesMod.Service(),
		},
		Grounder: desktop.NewGroundingRouter(
			&cfg.Desktop.Grounding,
			localGrounder,
			cloudGrounder,
		),
		SkillStager: &appDesktopSkillDraftStager{
			engine:       b.skillsEngine,
			root:         b.skillsRoot,
			secretSource: b.liveStrictSecretSource(),
		},
		Hub:    s.appHub,
		Meter:  desktopMeter,
		Logger: logger,
		Now:    b.clock.Now,
	})
	if err != nil {
		if ownedAstralIPC != nil {
			_ = ownedAstralIPC.Close()
		}
		return err
	}
	if localAstralAbort != nil {
		localAstralAbort.attachService(desktopMod.Service())
	}
	if localAstralBackend != nil {
		if err := b.group.Add(server.Background("astral_local_events", localAstralBackend.RunEvents)); err != nil {
			if ownedAstralIPC != nil {
				_ = ownedAstralIPC.Close()
			}
			return err
		}
	}
	if ownedAstralIPC != nil {
		if err := b.group.Defer("astral_local_ipc", func(_ context.Context) error {
			return ownedAstralIPC.Close()
		}); err != nil {
			_ = ownedAstralIPC.Close()
			return err
		}
	}
	s.desktopMod = desktopMod
	if s.approvalSettlement != nil {
		s.approvalSettlement.BindDesktop(s.desktopMod.Service())
	}
	if err := b.registerModule("desktop", s.desktopMod); err != nil {
		return err
	}
	if cfg.Desktop.Enabled {
		if err := b.group.Defer("desktop", func(ctx context.Context) error {
			return s.desktopMod.Close(ctx)
		}); err != nil {
			return err
		}
	}
	s.proactiveMod, err = buildProactiveModule(&proactiveModuleWiring{
		cfg:           cfg,
		db:            db,
		broadcaster:   s.broadcastMod.Broadcaster(),
		ledger:        b.ledger,
		engine:        b.engine,
		sessions:      b.sessions,
		broker:        b.broker,
		workflowStore: workflowStore,
		scheduleStore: s.scheduleMod.Store(),
		nodesMod:      s.nodesMod,
		leaderGate:    leaderGate,
		haltGate:      s.constitutionHaltGate,
		logger:        logger,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("proactive", s.proactiveMod); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("proactive_pass", s.proactiveMod.Run)); err != nil {
		return err
	}
	goalFallbackDefs := goalFallbackToolDefinitions(ctx, cfg, db, b.broker)
	s.goalWorkflows = &lateGoalWorkflowPort{
		cfg:      cfg,
		db:       db,
		store:    workflowStore,
		broker:   b.broker,
		fallback: goalFallbackDefs,
	}
	s.goalsMod, err = buildGoalsModule(ctx, &goalsModuleWiring{
		cfg:           cfg,
		db:            db,
		workflowPort:  s.goalWorkflows,
		proactiveSvc:  s.proactiveMod.Service(),
		broadcaster:   s.broadcastMod.Broadcaster(),
		appNotifier:   s.appNotifier,
		ledger:        b.ledger,
		broker:        b.broker,
		fallbackTools: goalFallbackDefs,
		models:        budgetedSourceOrNil(b.budgetedModelsFor(&usage.Attribution{PrincipalID: principal.OwnerID, PrincipalClass: string(principal.ClassOwner), BudgetPool: usage.PoolProactive})),
		healthChecks:  func() []health.RegisteredCheck { return s.checks },
		channels:      func() []runtimechannelhost.ChannelPort { return s.channels },
		circuits:      func() *model.CircuitManager { return b.models.Circuits() },
		haltGate:      s.constitutionHaltGate,
		now:           b.clock.Now,
		logger:        logger,
	})
	if err != nil {
		return err
	}
	if operationGroupEnabled(cfg, goals.GroupName) {
		s.proactiveMod.RegisterSource(&goalsProactiveSource{service: s.goalsMod.Service()})
		if err := b.registerModule("goals", s.goalsMod); err != nil {
			return err
		}
		if err := b.group.Add(server.Background("goals_pass", s.goalsMod.Run)); err != nil {
			return err
		}
	}
	var skillsStore *skills.SQLiteStore
	if store, serr := skills.NewSQLiteStore(db); serr == nil {
		skillsStore = store
	}
	s.selfImproveMod, err = buildSelfImproveModule(&selfImproveModuleWiring{
		cfg:            cfg,
		liveCfg:        b.liveCfg,
		configPath:     b.result.Path,
		db:             db,
		registry:       b.registry,
		broadcaster:    s.broadcastMod.Broadcaster(),
		appNotifier:    s.appNotifier,
		ledger:         b.ledger,
		prices:         b.prices,
		models:         modelSourceOrNil(b.models),
		budgeted:       b.budgetedModels(),
		engine:         b.engine,
		sessions:       b.sessions,
		skillsEngine:   b.skillsEngine,
		skillsStore:    skillsStore,
		skillsRoot:     b.skillsRoot,
		workflowStore:  workflowStore,
		getInterpreter: func() *workflow.Interpreter { return b.interpreter },
		scheduleStore:  s.scheduleMod.Store(),
		approvalStore:  durablesqlite.NewApprovalCardStore(db),
		approvalBridge: b.server.durableApprovals,
		vault:          b.sharedSecretVault(),
		haltGate:       s.constitutionHaltGate,
		logger:         logger,
	})
	if err != nil {
		return err
	}
	if s.approvalSettlement != nil {
		s.approvalSettlement.BindSelfImprove(&selfImproveApprovalHook{mod: s.selfImproveMod})
	}
	if err := b.registerModule("self_improvement", s.selfImproveMod); err != nil {
		return err
	}
	reviewerDataDir, _ := storage.ResolveDataRoot(&cfg.Storage)
	s.reviewerMod, err = buildReviewerModule(&reviewerModuleWiring{
		cfg:         cfg,
		db:          db,
		broadcaster: s.broadcastMod.Broadcaster(),
		ledger:      b.ledger,
		prices:      b.prices,
		models:      budgetedSourceOrNil(b.budgetedModelsFor(&usage.Attribution{AgentID: auraagent.DefaultID, PrincipalID: principal.OwnerID, PrincipalClass: string(principal.ClassOwner), BudgetPool: usage.PoolReviewer})),
		broker:      b.broker,
		approvers:   s.approvalAdapters,
		dataDir:     reviewerDataDir,
		onChange: func(context.Context) {
			publishSystemChangedEvent(s.appHub, principal.OwnerID, "reviewer.changed", "updated")
		},
		clock:  b.clock,
		logger: logger,
	})
	if err != nil {
		return err
	}
	if s.actionReviewer != nil {
		s.actionReviewer.Bind(s.reviewerMod)
	}
	if s.reviewerUndo != nil {
		s.reviewerUndo.Bind(s.reviewerMod)
	}
	if err := b.registerModule("reviewer", s.reviewerMod); err != nil {
		return err
	}
	canvasMod, err := buildCanvasModule(&canvasModuleWiring{
		db:        db,
		cfg:       &cfg.Canvas,
		hub:       s.appHub,
		engine:    b.engine,
		registry:  b.registry,
		turnStore: b.turns,
		mcpMgr: func() *mcp.Manager {
			if s.mcp == nil {
				return nil
			}
			return s.mcp.Manager()
		},
		ops: func() *operation.Registry {
			return s.operations
		},
		schedules: &appViewScheduleAdapter{mod: s.scheduleMod, now: b.clock.Now},
		renewalExec: &appViewRenewalExecutor{
			engine:   b.engine,
			sessions: b.sessions,
			ledger:   b.ledger,
			logger:   logger,
		},
		notifier: &appViewNotifier{
			inboxUpdates: s.inboxUpdates,
			hub:          s.appHub,
			now:          b.clock.Now,
		},
		toolUse:        &appViewToolUseReader{sessions: b.sessions, broker: b.broker},
		monthlyBudget:  &appOwnerMonthlyBudgetReader{liveCfg: b.liveCfg, cfg: cfg},
		sessionCreator: &appViewSessionCreator{sessions: b.sessions, now: b.clock.Now},
		now:            b.clock.Now,
		logger:         logger,
	})
	if err != nil {
		return err
	}
	s.canvasMod = canvasMod
	if s.savedViewRenewal != nil {
		s.savedViewRenewal.set(s.canvasMod.Service())
	}
	if err := s.canvasMod.Service().ReconcileOnBoot(ctx); err != nil {
		return err
	}
	RegisterCanvasSessionDeleteHook(b.turns, s.canvasMod.Store())
	if b.modules.memoryMod != nil {
		RegisterMessageIndexSessionDeleteHook(b.turns, b.modules.memoryMod.MessageIndex())
	}
	if err := b.registerModule("canvas", s.canvasMod); err != nil {
		return err
	}
	b.bindings = append(b.bindings, s.canvasMod.ViewsBindings()...)
	var imgCircuits *model.CircuitManager
	if b.models != nil {
		imgCircuits = b.models.Circuits()
	}
	imageGenMod, imageGenReady, err := buildImageGenModule(&imageGenModuleWiring{
		cfg:       cfg,
		db:        db,
		hub:       s.appHub,
		artifacts: b.artifacts,
		ledger:    b.ledger,
		identity:  s.appIdentity,
		circuits:  imgCircuits,
		now:       b.clock.Now,
		logger:    logger,
	})
	if err != nil {
		return err
	}
	if imageGenReady && imageGenMod != nil {
		s.imageGenMod = imageGenMod
		if err := b.registerModule("imagegen", s.imageGenMod); err != nil {
			return err
		}
	} else if err := b.registerModule("imagegen", imagegenmod.UnavailableOperations()); err != nil {
		return err
	}
	if cfg.SmartHome.CanvasPanelEnabled {
		logger.WarnContext(ctx, "smarthome.canvas_panel_enabled is deprecated and ignored", "component", "smarthome")
	}
	var ambientSvcRef atomic.Pointer[ambient.Service]
	var smarthomeSvcRef atomic.Pointer[smarthome.Service]
	s.homeCoalescer = appchannel.NewHomeEventCoalescer(s.appHub, b.clock.Now)
	var ruleDrafter smarthome.RuleDrafter
	if budgeted := b.budgetedModels(); budgeted != nil {
		if _, target, ok := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); ok {
			if resolved, mErr := budgeted.LLM(ctx, target); mErr == nil {
				ruleDrafter = &smarthomeRuleDrafterAdapter{llm: resolved}
			}
		}
	}
	s.smarthomeMod, err = buildSmartHomeModule(&smarthomeModuleWiring{
		cfg:         cfg,
		db:          db,
		broadcaster: s.broadcastMod.Broadcaster(),
		effects:     b.broker.Effects(),
		sessions:    b.sessions,
		engine:      b.engine,
		scripts:     triggerRunner,
		triggerPin:  scriptSource,
		haltGate:    s.constitutionHaltGate,
		keepRulesWhilePaused: func(hCtx context.Context) bool {
			if s.constitutionMod == nil || b.haltStore == nil {
				return false
			}
			// A stop the owner asked for stops the home rules too.
			stopped, err := b.haltStore.IsHalted(hCtx, principal.OwnerID)
			return err == nil && !stopped && s.constitutionMod.Service().EstatePauseKeepsHomeRules(hCtx, principal.OwnerID)
		},
		vault:         b.sharedSecretVault(),
		stateDir:      b.artifactRoot,
		ambientRef:    &ambientSvcRef,
		configCtrlRef: &s.smarthomeConfigCtrlRef,
		eventSink:     &smarthomeHubEventSink{coalescer: s.homeCoalescer, svcRef: &smarthomeSvcRef},
		telephony:     s.telephonyMod.Service(),
		ruleDrafter:   ruleDrafter,
		now:           b.clock.Now,
		logger:        logger,
	})
	if err != nil {
		return err
	}
	smarthomeSvcRef.Store(s.smarthomeMod.Service())
	s.proactiveMod.RegisterSource(&smarthomeProactiveSource{service: s.smarthomeMod.Service()})
	if err := b.registerModule("smarthome", s.smarthomeMod); err != nil {
		return err
	}
	s.purchasesMod, err = buildPurchasesModule(&purchasesModuleWiring{
		cfg:             cfg,
		db:              db,
		broadcaster:     s.broadcastMod.Broadcaster(),
		browserMod:      b.browserMod,
		delegationStore: b.delegationStore,
		effects:         b.broker.Effects(),
		vault:           b.sharedSecretVault(),
		ceiling:         s.constitutionCeiling,
		onChange: func(context.Context) {
			publishSystemChangedEvent(s.appHub, principal.OwnerID, "purchases.changed", "updated")
		},
		clock:  b.clock,
		logger: logger,
	})
	if err != nil {
		return err
	}
	if operationGroupEnabled(cfg, purchases.GroupName) {
		s.proactiveMod.RegisterSource(&purchasesProactiveSource{service: s.purchasesMod.Service()})
		if err := b.registerModule("purchases", s.purchasesMod); err != nil {
			return err
		}
		if err := b.group.Add(server.Background("purchases_sweep", func(ctx context.Context) {
			_ = s.purchasesMod.Run(ctx)
		})); err != nil {
			return err
		}
	}
	s.ambientMod, err = buildAmbientModule(&ambientModuleWiring{
		cfg:          cfg,
		db:           db,
		broadcaster:  s.broadcastMod.Broadcaster(),
		effects:      b.broker.Effects(),
		sessions:     b.sessions,
		engine:       b.engine,
		scripts:      triggerRunner,
		triggerPin:   scriptSource,
		smarthomeRef: &smarthomeSvcRef,
		now:          b.clock.Now,
		logger:       logger,
	})
	if err != nil {
		return err
	}
	ambientSvcRef.Store(s.ambientMod.Service())
	if err := b.group.Add(&lifecycleStage{name: "smarthome_ambient_migration", start: func(startCtx context.Context) error {
		if err := s.ambientMod.Service().BackfillMaxHazardClass(startCtx); err != nil {
			return err
		}
		return migrateLegacyAmbientRulesToHomeRules(startCtx, db, s.ambientMod, s.smarthomeMod)
	}}); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("smarthome_ws", func(runCtx context.Context) {
		_ = s.smarthomeMod.Run(runCtx)
	})); err != nil {
		return err
	}
	if operationGroupEnabled(cfg, ambient.GroupName) {
		if err := b.registerModule("ambient", s.ambientMod); err != nil {
			return err
		}
		if err := b.group.Add(server.Background("ambient_bus", func(ctx context.Context) {
			_ = s.ambientMod.Run(ctx)
		})); err != nil {
			return err
		}
	}
	var meetingLocalLLM llm.LLM
	var meetingCloudLLM llm.LLM
	if budgeted := b.budgetedModels(); budgeted != nil {
		for _, name := range slices.Sorted(maps.Keys(cfg.Models.Definitions)) {
			def := cfg.Models.Definitions[name]
			if def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal {
				if resolved, mErr := budgeted.LLM(ctx, name); mErr == nil {
					meetingLocalLLM = resolved
					break
				}
			}
		}
		if defID, target, ok := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); ok {
			if resolved, mErr := budgeted.LLM(ctx, target); mErr == nil {
				if def, exists := cfg.Models.Definitions[defID]; exists && def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal {
					if meetingLocalLLM == nil {
						meetingLocalLLM = resolved
					}
				} else {
					meetingCloudLLM = resolved
				}
			}
		}
	}
	var meetingApprovalCards *durablesqlite.ApprovalCardStore
	if db != nil {
		meetingApprovalCards = durablesqlite.NewApprovalCardStore(db)
	}
	var meetingsBroadcaster *broadcast.Broadcaster
	if s.broadcastMod != nil {
		meetingsBroadcaster = s.broadcastMod.Broadcaster()
	}
	s.meetingsMod, err = buildMeetingsModule(&meetingsModuleWiring{
		cfg:            cfg,
		liveCfg:        b.liveCfg,
		db:             db,
		stt:            b.speechService,
		localLLM:       meetingLocalLLM,
		cloudLLM:       meetingCloudLLM,
		hub:            s.appHub,
		nodesSvc:       s.nodesMod.Service(),
		appStore:       s.appStore,
		broker:         b.broker,
		approvalCards:  meetingApprovalCards,
		approvalBridge: s.durableApprovals,
		goalsMod:       s.goalsMod,
		broadcaster:    meetingsBroadcaster,
		memorySvc:      b.memory,
		profileSvc:     b.profile,
		durableRuntime: s.broadcastRuntime,
		now:            b.clock.Now,
		logger:         logger,
	})
	if err != nil {
		return err
	}
	if s.approvalSettlement != nil {
		s.approvalSettlement.BindMeetings(&meetingsApprovalHook{mod: s.meetingsMod})
	}
	if registrar, ok := s.broadcastRuntime.(durable.HandlerRegistrar); ok && registrar != nil {
		registrar.RegisterHandler(meetings.SynthesisHandlerName, s.meetingsMod.HandleSynthesis)
		registrar.RegisterHandler(meetings.FollowUpDispatchHandlerName, s.meetingsMod.HandleFollowUpDispatch)
		s.hostedHandlers = append(s.hostedHandlers, meetings.SynthesisHandlerName, meetings.FollowUpDispatchHandlerName)
	}
	if err := b.registerModule("meetings", s.meetingsMod); err != nil {
		return err
	}
	meetingsMod := s.meetingsMod
	if err := b.group.Add(&lifecycleStage{name: "meetings_rehydrate", start: func(ctx context.Context) error {
		activeCount, synthCount, rErr := meetingsMod.RehydrateOnStartup(ctx)
		if rErr != nil {
			return rErr
		}
		if activeCount > 0 || synthCount > 0 {
			logger.InfoContext(ctx, "rehydrated meetings state on startup", "component", "meetings", "active_count", activeCount, "synthesizing_count", synthCount)
		}
		return nil
	}}); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("meetings_retention", func(ctx context.Context) {
		_ = meetingsMod.RunRetentionReaper(ctx)
	})); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("meetings_watchdog", func(ctx context.Context) {
		_ = meetingsMod.RunWatchdog(ctx)
	})); err != nil {
		return err
	}
	var talkModel llm.LLM
	talkDefID, talkTarget, hasTalkModel := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes)
	if budgeted := b.budgetedModels(); budgeted != nil && hasTalkModel {
		if resolved, mErr := budgeted.LLM(ctx, talkTarget); mErr == nil {
			talkModel = resolved
		}
	}
	talkMod, err := buildTalkModule(&talkModuleWiring{
		db:                       db,
		talkCfg:                  cfg.Talk,
		speechCfg:                cfg.Speech,
		modelsCfg:                cfg.Models,
		desktopGroundingPreset:   cfg.Desktop.Grounding.Preset,
		desktopAllowLANLocalHTTP: cfg.Desktop.Grounding.AllowLANLocalHTTP,
		pairedPeerIPs:            pairedPeerIPsFn(ctx),
		stt:                      b.speechService,
		tts:                      b.speechService,
		model:                    talkModel,
		modelDefID:               talkDefID,
		broker:                   b.broker,
		usageLedger:              b.ledger,
		hub:                      s.appHub,
		engine:                   b.engine,
		registry:                 b.registry,
		onBargeIn: func(talkID, convSessionID string) {
			if s.desktopMod != nil && s.desktopMod.Service() != nil {
				s.desktopMod.Service().CancelActiveBatchesForTalk(talkID, convSessionID)
			}
		},
		haltGate: s.constitutionHaltGate,
		now:      b.clock.Now,
		logger:   logger,
	})
	if err != nil {
		return err
	}
	s.talkMod = talkMod
	if err := b.registerModule("talk", s.talkMod); err != nil {
		return err
	}
	if err := b.group.Defer("talk", func(context.Context) error {
		s.talkMod.Close()
		return nil
	}); err != nil {
		return err
	}
	telephonyMod, err := buildTelephonyModule(&telephonyModuleWiring{
		db:               db,
		cfg:              cfg.Telephony,
		broadcastCfg:     cfg.Broadcast,
		tts:              b.speechService,
		constitutionGate: s.constitutionHaltGate,
		usageLedger:      b.ledger,
		notifier:         s.appNotifier,
		now:              b.clock.Now,
		logger:           logger,
	})
	if err != nil {
		return err
	}
	s.telephonyMod = telephonyMod
	if err := b.registerModule("telephony", s.telephonyMod); err != nil {
		return err
	}
	if cfg.Telephony.Enabled {
		if err := b.group.Defer("telephony", func(context.Context) error {
			s.telephonyMod.Close()
			return nil
		}); err != nil {
			return err
		}
	}
	avatarMod, err := buildAvatarModule(&avatarModuleWiring{
		db:       db,
		appStore: s.appStore,
		hub:      s.appHub,
		now:      b.clock.Now,
		logger:   logger,
	})
	if err != nil {
		return err
	}
	s.avatarMod = avatarMod
	if err := b.registerModule("avatar", s.avatarMod); err != nil {
		return err
	}
	if b.delegationStore == nil {
		delStore, delErr := delegation.NewStore(&delegation.StoreOptions{
			DB:         db,
			Config:     cfg.Delegation,
			CancelHook: s.delegationCancelHook,
			Clock:      b.clock.Now,
			Logger:     logger,
		})
		if delErr != nil {
			return delErr
		}
		b.delegationStore = delStore
	}
	s.delegationStore = b.delegationStore
	federationMod, err := federation.New(&federation.ModuleDeps{
		Config:     cfg.Federation,
		DB:         db,
		Journal:    b.broker.Effects().Journal(),
		Secrets:    b.liveStrictSecretSource(),
		Delegation: &appFederationDelegationAdapter{store: s.delegationStore},
		OnChange: func(context.Context) {
			publishSystemChangedEvent(s.appHub, principal.OwnerID, "agents.changed", "updated")
		},
		Logger: logger,
	})
	if err != nil {
		return err
	}
	s.federationMod = federationMod
	if err := b.registerModule("federation", s.federationMod); err != nil {
		return err
	}
	if err := b.registerModule("delegation", s.delegationStore); err != nil {
		return err
	}
	attachmentsMod, err := buildAttachmentsModule(&attachmentsModuleWiring{
		db:            db,
		artifacts:     b.artifacts,
		artifactRoot:  b.artifactRoot,
		hub:           s.appHub,
		workspaceRoot: "",
		now:           b.clock.Now,
		logger:        logger,
	})
	if err != nil {
		return err
	}
	s.attachmentsMod = attachmentsMod
	if err := b.registerModule("attachments", s.attachmentsMod); err != nil {
		return err
	}
	archiveMod, err := buildArchiveModule(&archiveModuleWiring{
		cfg:          cfg.Archive,
		artifactRoot: b.artifactRoot,
		db:           db,
		memorySvc:    b.memory,
		profileStore: b.profileStore,
		knowledgeSvc: b.knowledge,
		vault:        b.sharedSecretVault(),
		now:          b.clock.Now,
		logger:       logger,
	})
	if err != nil {
		return err
	}
	s.archiveMod = archiveMod
	if err := b.registerModule("archive", s.archiveMod); err != nil {
		return err
	}
	meshMod, err := b.meshModule()
	if err != nil {
		return err
	}
	s.meshMod = meshMod
	if err := b.registerModule("mesh", s.meshMod); err != nil {
		return err
	}
	if cfg.Mesh.Enabled {
		if err := s.meshMod.Bootstrap(ctx); err != nil {
			return err
		}
		if err := b.group.Add(server.Background("mesh_sync", s.meshMod.Run)); err != nil {
			return err
		}
	}
	var constExecJobs *shellexec.JobManager
	if b.shellMod != nil {
		constExecJobs = b.shellMod.Jobs()
	}
	var constDesktopSvc *desktop.Service
	if s.desktopMod != nil {
		constDesktopSvc = s.desktopMod.Service()
	}
	haltSvc, err := halt.NewService(&halt.ServiceOptions{
		Store: b.haltStore,
		Gate:  b.haltGate,
		Canceller: &appHaltCanceller{
			db: db,
			engine: func() *runtimeengine.Engine {
				return b.engine
			},
			durableRuntime: func() durable.Runtime {
				return s.broadcastRuntime
			},
			scheduleMod: func() *schedule.Module {
				return s.scheduleMod
			},
			execJobs: func() *shellexec.JobManager {
				if b.shellMod != nil {
					return b.shellMod.Jobs()
				}
				return nil
			},
			interpreter: func() *workflow.Interpreter {
				return b.interpreter
			},
			talkMgr: func() *talk.Manager {
				if s.talkMod != nil {
					return s.talkMod.Manager()
				}
				return nil
			},
			telephonySvc: func() *telephony.Service {
				if s.telephonyMod != nil {
					return s.telephonyMod.Service()
				}
				return nil
			},
			desktopSvc: func() *desktop.Service {
				if s.desktopMod != nil {
					return s.desktopMod.Service()
				}
				return nil
			},
			approvalCards: func() durable.ApprovalCardStore {
				if s.durableApprovals != nil {
					return s.durableApprovals.Store()
				}
				return nil
			},
			clarificationStore: func() durable.ClarificationStore {
				return s.clarificationStore
			},
			now:    b.clock.Now,
			logger: logger,
		},
		Waiting: &appHaltWaitingLister{db: db},
		OnChange: func(_ context.Context, ownerID string) {
			if s.appHub == nil {
				return
			}
			raw, mErr := json.Marshal(struct {
				Action string `json:"action"`
			}{Action: "halt_changed"})
			if mErr != nil {
				return
			}
			s.appHub.Publish(ownerID, &turn.HubFrame{
				Stream:  turn.HubStreamSystem,
				Type:    "safety.changed",
				Payload: raw,
			})
		},
	})
	if err != nil {
		return err
	}
	s.haltSvc = haltSvc
	s.safetySvc = &appSafetyService{
		securityPolicy: b.securityPolicy,
		haltSvc:        haltSvc,
		exceptions:     security.NewExceptionStore(db, b.clock.Now),
		execAllow:      shellexec.NewAllowStore(db),
		reviewerMod:    s.reviewerMod,
		grants:         principal.NewStandingGrantStore(db),
		now:            b.clock.Now,
	}
	constitutionMod, err := buildConstitutionModule(&constitutionModuleWiring{
		cfg:            cfg.Constitution,
		fullCfg:        cfg,
		liveCfg:        b.liveCfg,
		artifactRoot:   b.artifactRoot,
		db:             db,
		archiveSvc:     archiveMod.Service(),
		purchasesMod:   s.purchasesMod,
		models:         budgetedSourceOrNil(b.budgetedModels()),
		broadcaster:    s.broadcastMod.Broadcaster(),
		broadcastCfg:   &cfg.Broadcast,
		appNotifier:    s.appNotifier,
		inboxUpdates:   s.inboxUpdates,
		appHub:         s.appHub,
		configCtrlRef:  &s.smarthomeConfigCtrlRef,
		durableRuntime: s.broadcastRuntime,
		execJobs:       constExecJobs,
		desktopSvc:     constDesktopSvc,
		meshService: func() *mesh.Service {
			if s.meshMod == nil {
				return nil
			}
			return s.meshMod.Service()
		},
		onChange: func(context.Context) {
			publishSystemChangedEvent(s.appHub, principal.OwnerID, "limits.changed", "updated")
		},
		loc:    ownerLocation(cfg),
		now:    b.clock.Now,
		logger: logger,
	})
	if err != nil {
		return err
	}
	if cfg.Constitution.Enabled || cfg.Constitution.Required {
		if err := constitutionMod.Service().VerifyBoot(ctx, principal.OwnerID); err != nil {
			return err
		}
	}
	_, _ = constitutionMod.Service().PromoteDuePendingChanges(ctx, principal.OwnerID)
	s.constitutionMod = constitutionMod
	if s.constitutionPreGate != nil {
		s.constitutionPreGate.Bind(constitutionMod)
	}
	if s.constitutionHaltGate != nil {
		s.constitutionHaltGate.Bind(constitutionMod)
	}
	if s.haltSvc != nil {
		s.haltSvc.AttachConstitution(&appConstitutionHaltBridge{svc: constitutionMod.Service()})
	}
	if s.constitutionToolObserver != nil {
		s.constitutionToolObserver.Bind(constitutionMod)
	}
	if s.constitutionCeiling != nil {
		s.constitutionCeiling.Bind(constitutionMod)
	}
	if err := b.registerModule("constitution", s.constitutionMod); err != nil {
		return err
	}
	constSvc := constitutionMod.Service()
	if err := b.group.Add(server.Background("constitution_timelock", func(ctx context.Context) {
		_ = constSvc.RunTimelockLoop(ctx)
	})); err != nil {
		return err
	}
	// Runs also while limits are off: setting up the estate turns them on
	// without a restart.
	if err := b.group.Add(server.Background("constitution_dead_man", func(ctx context.Context) {
		runEstateClock(ctx, constSvc, logger)
	})); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("self_improvement", func(ctx context.Context) {
		_ = s.selfImproveMod.Run(ctx)
	})); err != nil {
		return err
	}
	if s.reviewerMod != nil {
		if err := b.group.Add(server.Background("reviewer", func(ctx context.Context) {
			_ = s.reviewerMod.Run(ctx)
		})); err != nil {
			return err
		}
	}
	recovery := runtimeengine.NewRecovery(b.engine, logger, runtimeengine.DefaultRecoveryInterval)
	if err := b.group.Add(&lifecycleStage{name: "turn_recovery", start: recovery.Start}); err != nil {
		return err
	}
	if err := b.group.Add(&lifecycleStage{name: "channels", start: host.Start, stop: host.Shutdown}); err != nil {
		return err
	}
	if b.server.durableApprovals != nil {
		return b.group.Add(server.Background("approval_card_reconcile", b.server.durableApprovals.RunReconciler))
	}
	return nil
}

func operationConfirmer(cfg *appconfig.Config) (*operation.Confirmer, error) {
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	return operation.NewConfirmer(dataRoot)
}

func buildEffectReconcilers(db *sql.DB, journal *effect.Journal, clock durable.Clock) (*effect.ReconcilerRegistry, error) {
	return buildEffectReconcilersWithFederation(db, journal, clock, federation.Default(), nil)
}

func buildEffectReconcilersWithFederation(db *sql.DB, journal *effect.Journal, clock durable.Clock, fedCfg federation.Config, logger *slog.Logger) (*effect.ReconcilerRegistry, error) {
	reg := effect.NewReconcilerRegistry()
	opRec, err := operation.NewReconciler(db, operationCatalogs(), clock)
	if err != nil {
		return nil, err
	}
	if err := reg.Register("operation", "", nil, opRec); err != nil {
		return nil, err
	}
	emailRec, err := email.NewSendToolReconciler(journal)
	if err != nil {
		return nil, err
	}
	if err := reg.Register("builtin-tools", email.SendToolName, nil, emailRec); err != nil {
		return nil, err
	}
	fedStore, err := federation.NewStore(db)
	if err != nil {
		return nil, err
	}
	var nowFn func() time.Time
	if clock != nil {
		nowFn = clock.Now
	}
	if _, err := federation.NewClient(&federation.ClientOptions{
		Store:           fedStore,
		Journal:         journal,
		Reconcilers:     reg,
		MaxPayloadBytes: fedCfg.MaxPayloadBytes,
		DefaultTimeout:  time.Duration(fedCfg.DefaultTaskTimeout),
		Now:             nowFn,
		Logger:          logger,
	}); err != nil {
		return nil, err
	}
	return reg, nil
}

func activeOperationIntents(db *sql.DB) effect.ActiveIntentCheck {
	return func(ctx context.Context, candidates []effect.Intent) (map[string]bool, error) {
		var keys []string
		for i := range candidates {
			if candidates[i].Provider == "operation" && candidates[i].TurnID != "" {
				keys = append(keys, candidates[i].TurnID)
			}
		}
		if len(keys) == 0 {
			return nil, nil
		}
		running, err := durablesqlite.RunningKeys(ctx, db, keys)
		if err != nil {
			return nil, err
		}
		active := make(map[string]bool)
		for i := range candidates {
			if candidates[i].Provider == "operation" && candidates[i].TurnID != "" && running[candidates[i].TurnID] {
				active[candidates[i].ID] = true
			}
		}
		return active, nil
	}
}

func (b *build) buildOperations() error {
	recorder, err := telemetry.NewOperationRecorder(b.meters())
	if err != nil {
		return err
	}
	owners, err := ownerResolver(b.cfg)
	if err != nil {
		return err
	}
	confirmer, err := operationConfirmer(b.cfg)
	if err != nil {
		return err
	}
	reconcilers, err := buildEffectReconcilersWithFederation(b.db, b.broker.Effects().Journal(), b.clock, b.cfg.Federation, b.logger)
	if err != nil {
		return err
	}
	if b.server != nil {
		if err := registerSmartHomeReconcilers(reconcilers, b.server.smarthomeMod); err != nil {
			return err
		}
		if err := registerAmbientReconcilers(reconcilers, b.server.ambientMod); err != nil {
			return err
		}
		if err := registerMatrixReconcilers(reconcilers, b.server.matrixAdapter); err != nil {
			return err
		}
	}
	var approvalResolver durable.ApprovalResolver
	if b.server != nil && b.server.durableApprovals != nil {
		approvalResolver = b.server.durableApprovals.Resolver()
	}
	approvalOperations, err := durableops.NewOperations(&durableops.OperationDeps{
		Store:    durablesqlite.NewApprovalCardStore(b.db),
		Resolver: approvalResolver,
	})
	if err != nil {
		return err
	}
	effectOperations, err := effectops.NewOperations(&effectops.OperationDeps{
		Journal:     b.broker.Effects().Journal(),
		Executor:    b.broker.Effects(),
		Reconcilers: reconcilers,
		Clock:       b.clock,
	})
	if err != nil {
		return err
	}
	workspaceOperations := workspaceops.NewOperations(workspace.NewTaintStore(b.db))
	projectsOperations, err := workspaceops.NewProjectsOperations(&workspaceops.ProjectsOperationsDeps{
		Store: b.projectStore,
		NodeChecker: &appProjectNodeChecker{
			nodesSvc: func() *nodes.Service {
				if b.server != nil && b.server.nodesMod != nil {
					return b.server.nodesMod.Service()
				}
				return nil
			},
		},
	})
	if err != nil {
		return err
	}
	diagnosticsStore, err := diagnostics.NewStore(b.db, &diagnostics.StoreOptions{Config: &b.cfg.Diagnostics, Clock: b.clock.Now})
	if err != nil {
		return err
	}
	diagnosticsOperations, err := diagnostics.NewOperations(&diagnostics.OperationDeps{
		Store:         diagnosticsStore,
		SentryEnabled: func() bool { return !b.cfg.Diagnostics.SentryDSNRef.IsZero() },
	})
	if err != nil {
		return err
	}
	agentOperations, err := agentops.NewOperations(&agentops.OperationDeps{
		Registry:           b.registry,
		Accounts:           channelAccounts(&b.cfg.Channels),
		Bindings:           b.cfg.Bindings,
		ActiveCapabilities: b.result.CapabilityReport.Active(),
		ToolDefinitions:    appconfig.BuiltinToolDefinitions(),
	})
	if err != nil {
		return err
	}
	modelOperations, err := model.NewOperations(&model.OperationDeps{
		Models:   b.cfg.Models,
		Routes:   b.cfg.ModelRoutes,
		DB:       b.db,
		Circuits: b.models.Circuits(),
	})
	if err != nil {
		return err
	}
	privacyOperations, err := privacy.NewOperations(&privacy.OperationDeps{
		Config:       b.cfg.Privacy,
		LiveConfig:   b.privacyLiveCfg,
		Models:       b.cfg.Models,
		Routes:       b.cfg.ModelRoutes,
		Circuits:     b.models.Circuits(),
		Personas:     privacyPersonaModes(b.cfg.Agents),
		Stats:        b.privacyStats,
		SecretSource: b.liveStrictSecretSource(),
	})
	if err != nil {
		return err
	}
	usageOperations, err := usage.NewOperations(&usage.OperationDeps{
		Logger:       b.logger,
		Ledger:       b.ledger,
		Prices:       b.prices,
		IsLocalModel: isLocalModelResolver(b.liveCfg, b.cfg),
	})
	if err != nil {
		return err
	}
	dataRoot, err := storage.ResolveDataRoot(&b.cfg.Storage)
	if err != nil {
		return err
	}
	syncOperations := gitsync.NewOperations(&gitsync.OperationDeps{
		Config:   b.cfg.Sync,
		DataRoot: dataRoot,
	})
	var liveRuns principal.LiveRunCanceller
	if b.server != nil && b.server.erasureRuns != nil {
		liveRuns = &liveRunCancellerAdapter{db: b.db, runs: b.server.erasureRuns}
	}
	var principalExtra *principalOpsExtra
	if b.server != nil {
		var botsSvc *bots.Service
		if b.server.botsMod != nil {
			botsSvc = b.server.botsMod.Service()
		}
		principalExtra = &principalOpsExtra{
			botsSvc: botsSvc,
			onApproved: func(aCtx context.Context, req *principal.PairingRequest) {
				deliverApprovedPairingFirstMessage(aCtx, b.cfg, b.registry, botsSvc, b.engine, b.db, b.logger, req, nil)
			},
		}
	}
	principalOperations, err := buildPrincipalOperations(b.cfg, b.db, b.logger, b.turns, b.registry, liveRuns, b.artifactRoot, principalExtra)
	if err != nil {
		return err
	}
	var storageIdentity *appdevice.ServerIdentity
	if b.server != nil {
		storageIdentity = b.server.appIdentity
	}
	storageDBPath, _, _, _ := storage.ResolvePaths(&b.cfg.Storage)
	storageOperations := storageops.NewOperations(&storageops.OperationDeps{
		Logger:        b.logger,
		Config:        &b.cfg.Storage,
		DB:            b.db,
		Migrations:    Migrations(),
		VaultVerifier: buildRestoreVaultVerifier(b.cfg, storageDBPath, storageIdentity),
	})
	var hasActiveTurn func(ctx context.Context, sessionID string) (bool, error)
	var hasActiveWorkspaceTurn func(ctx context.Context, workspaceRoot, projectID string) (bool, error)
	if b.engine != nil {
		hasActiveTurn = b.engine.HasActiveTurn
		hasActiveWorkspaceTurn = b.engine.HasActiveWorkspaceTurn
	}
	turnOperations := turnops.NewOperations(&turnops.OperationDeps{
		DB:                     b.db,
		Config:                 &b.cfg.Replay,
		DefaultDeliveryMode:    b.cfg.Runtime.DeliveryMode,
		Vault:                  b.sharedSecretVault(),
		Compactor:              sessionCompactorOrNil(b.compaction),
		Checkpoints:            b.checkpoints,
		HasActiveTurn:          hasActiveTurn,
		HasActiveWorkspaceTurn: hasActiveWorkspaceTurn,
		Logger:                 b.logger,
		Clock:                  b.clock,
	})
	var extraChecks func() []health.RegisteredCheck
	if b.server != nil {
		extraChecks = func() []health.RegisteredCheck { return b.server.checks }
	}
	var devicesBindings []operation.Binding
	if b.server != nil && b.server.appStore != nil {
		var onGrantOpened func(context.Context, *durable.ApprovalCard)
		if b.server.durableApprovals != nil {
			onGrantOpened = b.server.durableApprovals.NotifyExternalCardOpened
		}
		liveCfg := b.liveCfg
		fallbackCfg := b.cfg
		cfgControlStore, cfgStoreErr := configcontrol.NewStore(b.db, configcontrol.StoreOptions{Clock: b.clock.Now})
		if cfgStoreErr != nil {
			return cfgStoreErr
		}
		devicesMod, err := devices.New(&devices.ModuleDeps{
			Store:                  b.server.appStore,
			ConfigStore:            cfgControlStore,
			Identity:               b.server.appIdentity,
			BootstrapListenAddress: resolveBootstrapListenAddress(b.cfg),
			ApprovalCards:          durablesqlite.NewApprovalCardStore(b.db),
			ApprovalResolver:       approvalResolver,
			Status:                 buildAppDevicesStatus(&b.cfg.Channels.App),
			StatusFunc: func() devices.StatusInfo {
				if liveCfg != nil {
					if cur := liveCfg.Load(); cur != nil {
						return buildAppDevicesStatus(&cur.Channels.App)
					}
				}
				return buildAppDevicesStatus(&fallbackCfg.Channels.App)
			},
			ActiveWSCount: func() int {
				if b.server.appServer != nil && b.server.appServer.Handler() != nil {
					return b.server.appServer.Handler().ActiveWSCount()
				}
				return 0
			},
			OnGrantOpened: onGrantOpened,
			Clock:         b.clock.Now,
		})
		if err != nil {
			return err
		}
		b.server.devicesMod = devicesMod
		devicesBindings = devicesMod.Bindings()
	}
	bindings := slices.Concat(
		b.bindings,
		agentOperations.Bindings(),
		approvalOperations.Bindings(),
		auraBindings(b.cfg, b.db, b.result.CapabilityReport, extraChecks),
		configBindings(b.cfg, b.result.Path, b.result.CapabilityReport),
		secretsBindings(b.cfg, b.result.Path, b.db),
		devicesBindings,
		diagnosticsOperations.Bindings(),
		effectOperations.Bindings(),
		modelOperations.Bindings(),
		privacyOperations.Bindings(),
		nodeclient.Bindings(),
		principalOperations.Bindings(),
		halt.NewSafetyOperations(b.server.haltSvc, b.server.safetySvc).Bindings(),
		securityops.NewOperationsWithOptions(b.securityPolicy, &securityops.Options{
			OwnerLocation: func() *time.Location {
				if b.liveCfg != nil {
					if loaded := b.liveCfg.Load(); loaded != nil {
						return ownerLocation(loaded)
					}
				}
				return ownerLocation(b.cfg)
			},
			OnChange: func(_ context.Context, st security.Status) {
				if b.server == nil || b.server.appHub == nil {
					return
				}
				raw, mErr := json.Marshal(st)
				if mErr != nil {
					return
				}
				b.server.appHub.Publish(principal.OwnerID, &turn.HubFrame{
					Stream:  turn.HubStreamSystem,
					Type:    "security.changed",
					Payload: raw,
				})
			},
		}).Bindings(),
		hooksops.NewOperations(b.hooksEngine).Bindings(),
		turnOperations.Bindings(),
		storageOperations.Bindings(),
		storageOperations.BackupBindings(),
		estateBindings(b.cfg, b.logger),
		syncOperations.Bindings(),
		usageOperations.Bindings(),
		workspaceOperations.Bindings(),
		projectsOperations.Bindings(),
	)
	if b.server != nil && b.server.constitutionMod != nil {
		bindings = slices.Concat(bindings, b.server.constitutionMod.LimitsBindings())
	}
	if b.cfg.Tools == nil {
		bindings = slices.Concat(bindings, shellexec.NewOperations(b.db, b.clock.Now).Bindings())
	}
	if !interpreterEnabled(b.result.CapabilityReport) {
		bindings = slices.Concat(bindings, codeexec.UnavailableOperations(requireInterpreterCapability(b.result.CapabilityReport, interpreter.HostSupported())).Bindings())
	}
	if !browserEnabled(b.result.CapabilityReport) {
		bindings = slices.Concat(bindings, browser.UnavailableOperations(browserUnavailableReason(b.result.CapabilityReport, dist.HostSupported())).Bindings())
	}
	if b.server.mcp == nil {
		mcpRegistry, err := mcp.NewSQLiteTrustRegistry(b.db)
		if err != nil {
			return err
		}
		mcpOperations, err := mcp.NewOperations(&mcp.OperationDeps{
			Servers:  configuredMCPServers(b.cfg),
			Registry: mcpRegistry,
		})
		if err != nil {
			return err
		}
		bindings = slices.Concat(bindings, mcpOperations.Bindings())
	}
	registry, err := operation.NewRegistry(enabledOperationCatalogs(b.cfg), bindings, &operation.Deps{
		Confirmer:      confirmer,
		Files:          b.operationFiles(),
		DB:             b.db,
		Effects:        b.broker.Effects(),
		Tools:          b.broker,
		Clock:          b.clock,
		Logger:         b.logger,
		Telemetry:      recorder,
		TaintTelemetry: b.taintRecorder,
	})
	if err != nil {
		return err
	}
	b.server.operations = registry
	if err := b.broker.RegisterProvider(registry); err != nil {
		return err
	}
	discovery, err := operation.NewDiscovery(&operation.DiscoveryDeps{
		Registry:  registry,
		Behaviors: b.behaviors,
		DynamicBehaviors: func() []operation.Behavior {
			if b.server.smarthomeMod == nil {
				return nil
			}
			return b.server.smarthomeMod.Behaviors()
		},
		Available: func(d *operation.Descriptor) bool {
			if d != nil && strings.HasPrefix(d.ID, smarthome.GroupName+".") && b.server.smarthomeMod != nil {
				return b.server.smarthomeMod.Service().CanUseTools()
			}
			return true
		},
		Capabilities: b.result.CapabilityReport.Active(),
		Withholdable: b.executor.WithholdableTools(),
		ChatCommands: ownerReachableInChat(b.cfg, owners),
		Telemetry:    recorder,
	})
	if err != nil {
		return err
	}
	if err := b.broker.RegisterProvider(discovery); err != nil {
		return err
	}
	if b.builtin == nil {
		return invalidOptions("the operation tools need the builtin tool executor")
	}
	if err := b.operationPort.Bind(discovery, b.builtin); err != nil {
		return err
	}
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: registry, Capabilities: b.result.CapabilityReport.Active()})
	if err != nil {
		return err
	}
	if err := b.server.commandOperations.bind(chat); err != nil {
		return err
	}
	return b.server.appOperations.bind(chat)
}

func (b *build) operationFiles() *operation.FileDeps {
	return operationFileDeps(b.cfg, b.db, b.artifactRoot)
}

func operationFileDeps(cfg *appconfig.Config, db *sql.DB, artifactRoot string) *operation.FileDeps {
	files := &operation.FileDeps{}
	if artifactRoot != "" {
		files.Artifacts = storage.NewArtifactStore(db, artifactRoot, int64(cfg.Storage.ArtifactQuota))
	}
	return files
}

func (b *build) buildWorkflowHost(ctx context.Context) error {
	if b.workflowMod == nil {
		if err := b.buildWorkflows(ctx, true); err != nil {
			return err
		}
	}
	s := b.server
	s.hostedHandlers = append(s.hostedHandlers, workflow.HandlerName)
	return nil
}

type execJobsStage struct {
	jobs   *shellexec.JobManager
	logger *slog.Logger
}

func (s *execJobsStage) Name() string { return "exec_jobs" }

func (s *execJobsStage) Start(ctx context.Context) error {
	if s == nil || s.jobs == nil {
		return errors.New("exec jobs stage is not initialized")
	}
	reconciled, err := s.jobs.ReconcileOnStart(ctx)
	if err != nil {
		return err
	}
	if reconciled > 0 && s.logger != nil {
		s.logger.InfoContext(ctx, "reconciled interrupted background exec jobs", "component", "shellexec", "count", reconciled)
	}
	return nil
}

func (s *execJobsStage) Stop(ctx context.Context) error {
	if s == nil || s.jobs == nil {
		return nil
	}
	return s.jobs.Shutdown(ctx)
}

func (b *build) registerExecJobsStage() error {
	if b.shellMod == nil || b.shellMod.Jobs() == nil {
		return nil
	}
	return b.group.Add(&execJobsStage{jobs: b.shellMod.Jobs(), logger: b.logger})
}

func (b *build) wireExecWakeup() error {
	if b.shellMod == nil {
		return nil
	}
	if b.engine != nil {
		b.shellMod.BindWakeup(&execWakeupAdmitter{engine: b.engine, sessions: b.sessions})
	}
	if run := b.shellMod.OutboxRunner(); run != nil {
		return b.group.Add(server.Background("exec_completion_outbox", run))
	}
	return nil
}

func (b *build) buildDurableHost() error {
	s := b.server
	host, ok := s.broadcastRuntime.(durablesqlite.RunHost)
	if !ok {
		return invalidOptions("the durable runtime cannot host runs")
	}
	stage := durablesqlite.NewHostStage(host, s.hostedHandlers, b.logger)
	if err := b.group.Add(stage); err != nil {
		return err
	}
	if check, ok := durableHostHealthCheck(s.broadcastRuntime, time.Duration(b.cfg.Health.CheckTimeout)); ok {
		s.checks = append(s.checks, check)
	}
	if err := b.group.Add(&lifecycleStage{name: "turn_engine", stop: b.engine.Shutdown}); err != nil {
		return err
	}
	recovery := runtimeengine.NewRecovery(b.engine, b.logger, runtimeengine.DefaultRecoveryInterval)
	if err := b.group.Add(server.Background("turn_recovery_pass", recovery.Run)); err != nil {
		return err
	}
	if s.pluginReconciler != nil {
		if err := b.group.Add(server.Background("plugin_reconciler", s.pluginReconciler.Run)); err != nil {
			return err
		}
	}
	clarifyReconciler := durablesqlite.NewClarificationReconciler(b.db, b.server.clarificationBridge, b.clock)
	return b.group.Add(server.Background("clarification_reconcile", clarificationReconcileLoop(clarifyReconciler, clarificationReconcileInterval, b.logger)))
}

func (b *build) buildProbe() error {
	cfg, s := b.cfg, b.server
	s.listeners = server.New(server.Options{
		Logger:          b.logger,
		ShutdownTimeout: time.Duration(cfg.Runtime.ShutdownTimeout),
	})
	var approvalCardsForTeam durable.ApprovalCardStore
	if s.durableApprovals != nil {
		approvalCardsForTeam = s.durableApprovals.Store()
	}
	var teamSvc *appTeamService
	if b.childMod != nil {
		teamSvc = newAppTeamService(b.db, b.childMod, b.staffMod, b.registry, b.ledger, approvalCardsForTeam, b.sharedSecretVault(), b.clock.Now)
	}
	httpChat, httpChatChecks, err := buildHTTPChat(cfg, b.db, b.engine, b.registry, s.accessRecorder, s.ownerRoute, b.logger, func(deps *httpchat.Deps) {
		deps.HaltGate = s.constitutionHaltGate
		if b.servingDir != nil {
			deps.Personas = b.servingDir
		}
		if s.botsMod != nil {
			deps.Access.Bots = newBotGateAdapter(s.botsMod.Service())
			deps.Access.Evals = newBotServingEvalGate(s.botsMod.Versions(), deps.Access.Evals)
		}
		if s.handoffGate != nil {
			deps.Access.Handoffs = s.handoffGate
		}
		if s.handoffMessages != nil {
			deps.Access.HandoffMessages = s.handoffMessages
		}
		if s.durableApprovals != nil {
			deps.ApprovalCards = s.durableApprovals.Store()
			deps.ApprovalResolver = s.durableApprovals.Resolver()
		}
		deps.ClarificationStore = s.clarificationStore
		deps.ClarificationResolver = s.clarificationResolver
		if (cfg.Delegation.Enabled || cfg.Federation.A2AServerEnabled) && s.delegationStore != nil {
			deps.Capabilities = s.delegationStore
		}
		if b.commandCenterMod != nil {
			deps.CommandCenter = b.commandCenterMod.Control()
		}
		if teamSvc != nil {
			deps.Team = newHTTPTeamServiceAdapter(teamSvc, b.staffMod, b.childMod)
		}
		if cfg.MCPServer.Enabled && cfg.MCPServer.HTTPEnabled && s.operations != nil {
			if transport, tErr := httpchat.NewMCPTransport(&httpchat.MCPTransportOptions{
				Backend:              &appMCPBackend{cfg: cfg, registry: s.operations},
				ListenAddress:        cfg.Channels.HTTP.ListenAddress,
				AllowNonLoopback:     cfg.MCPServer.AllowNonLoopback,
				AllowApprovalGated:   cfg.MCPServer.AllowApprovalGated,
				MaxRequestsPerMinute: cfg.MCPServer.MaxRequestsPerMinute,
				MaxBodyBytes:         cfg.Channels.HTTP.MaxBodyBytes,
			}); tErr == nil {
				deps.MCP = transport
			}
		}
		if cfg.Federation.A2AServerEnabled && s.federationMod != nil {
			var a2aPersonas httpchat.A2APersonas = b.registry
			if b.servingDir != nil {
				a2aPersonas = b.servingDir
			}
			var canvasSvc *canvas.Service
			if s.canvasMod != nil {
				canvasSvc = s.canvasMod.Service()
			}
			if a2aTransport, aErr := httpchat.NewA2ATransport(&httpchat.A2ATransportOptions{
				Personas:   a2aPersonas,
				Runtime:    b.engine,
				Sessions:   deps.Sessions,
				Budgets:    deps.Access.Budgets,
				KeyBudgets: deps.KeyBudgets,
				Bots:       deps.Access.Bots,
				Evals:      deps.Access.Evals,
				Ledger:     &a2aTaskLedgerAdapter{store: s.federationMod.Store()},
				ScopedData: &appA2AScopedDataAdapter{
					projects:     b.projectStore,
					canvasSvc:    canvasSvc,
					inboxUpdates: s.inboxUpdates,
					appNotifier:  s.appNotifier,
					hub:          s.appHub,
					now:          b.clock.Now,
				},
				Location:        ownerLocation(cfg),
				AnswerTexts:     deps.AnswerTexts,
				MaxPayloadBytes: cfg.Federation.MaxPayloadBytes,
			}); aErr == nil {
				deps.A2A = a2aTransport
				if s.delegationCancelHook != nil {
					s.delegationCancelHook.Bind(a2aTransport)
				}
			}
			if s.federationMod.Grants() != nil {
				deps.A2ATokens = &appA2ATokenExchangerAdapter{grants: s.federationMod.Grants()}
			}
		}
		if b.speechIntake != nil && b.speechService != nil {
			deps.Speech = &httpchat.SpeechDeps{
				Intake:          b.speechIntake,
				STT:             b.speechService,
				Artifacts:       b.artifacts,
				VoiceNotes:      cfg.Speech.VoiceNotes.Enabled,
				DefaultLanguage: cfg.Speech.VoiceNotes.DefaultLanguage,
			}
		}
	})
	if err != nil {
		return err
	}
	s.httpChat = httpChat
	s.checks = append(s.checks, httpChatChecks...)
	if cfg.Channels.App.Enabled && s.appStore != nil {
		var fb appdevice.FallbackNotifier
		if s.broadcastMod != nil && s.broadcastMod.Broadcaster() != nil {
			fb = &broadcastFallbackNotifier{
				broadcaster:      s.broadcastMod.Broadcaster(),
				ownerDestination: cfg.Broadcast.OwnerDestination,
			}
		}
		if s.pushQuietHours == nil {
			s.pushQuietHours = newBroadcastQuietHoursPolicy(&cfg.Broadcast)
			if cfg.Owner != nil {
				s.pushQuietHours.Apply(&cfg.Broadcast, cfg.Owner.Timezone)
			}
		}
		var pushInboxSink appdevice.InboxUpdateSink
		if s.inboxUpdates != nil {
			pushInboxSink = &inboxUpdateSinkAdapter{
				store: s.inboxUpdates,
				hooks: s.inboxHooks,
				vault: b.sharedSecretVault(),
			}
		}
		s.appPush = appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
			DB:            b.db,
			Store:         s.appStore,
			Sender:        buildAppPushSender(&cfg.Channels.App, b.liveCfg, s.appIdentity, s.appVAPID, &s.appServerRef),
			QuietHours:    s.pushQuietHours,
			Fallback:      fb,
			FallbackGuard: &appPushFallbackGuard{db: b.db},
			Foreground:    &appPushForegroundTracker{appServerRef: &s.appServerRef},
			Observer:      &appPushEventObserver{appServerRef: &s.appServerRef},
			InboxSink:     pushInboxSink,
			Clock:         b.clock.Now,
			Logger:        b.logger,
		})
		if s.appNotifier != nil {
			s.appNotifier.staffMod = b.staffMod
			s.appNotifier.pushRef.Store(s.appPush)
		}
		if s.durableApprovals != nil {
			s.durableApprovals.push = s.appPush
			s.durableApprovals.notifier = s.appNotifier
		}
		if s.clarificationBridge != nil {
			s.clarificationBridge.push = s.appPush
			s.clarificationBridge.notifier = s.appNotifier
		}
		var onPairingOpened func(context.Context, *durable.ApprovalCard)
		var onPairingCancelled func(context.Context, *durable.ApprovalCard)
		if s.durableApprovals != nil {
			onPairingOpened = s.durableApprovals.NotifyExternalCardOpened
			onPairingCancelled = func(cCtx context.Context, card *durable.ApprovalCard) {
				_ = s.durableApprovals.CloseCard(cCtx, card)
			}
		}
		var approvalCards durable.ApprovalCardStore
		var approvalResolver durable.ApprovalResolver
		if s.durableApprovals != nil {
			approvalCards = s.durableApprovals.Store()
			approvalResolver = s.durableApprovals.Resolver()
		}
		var nodesSvc *nodes.Service
		if s.nodesMod != nil && cfg.Nodes.EffectiveEnabled(cfg.Channels.App.Enabled) {
			nodesSvc = s.nodesMod.Service()
		}
		var desktopSvc *desktop.Service
		if s.desktopMod != nil && cfg.Desktop.Enabled {
			desktopSvc = s.desktopMod.Service()
		}
		appEffects, effErr := newChannelEffects(b.db, b.logger)
		if effErr != nil {
			return effErr
		}
		activityVault := b.sharedSecretVault()
		activitySvc := newAppActivityService(b.db, b.childMod, b.staffMod, b.commandCenterMod, b.registry, activityVault, nil)
		staffClarifications := newAppStaffClarificationAdapter(b.db, b.staffMod, b.registry, activityVault, s.appNotifier)
		activityEmitter := appchannel.NewActivityEmitter(s.appHub, 0)
		activityBridge := newAppActivityBridge(activitySvc, activityEmitter, s.appNotifier)
		if err := b.group.Defer("app_activity", func(context.Context) error {
			activityBridge.Close()
			return nil
		}); err != nil {
			activityBridge.Close()
			return err
		}
		var teamSvcPort appchannel.TeamService
		if teamSvc != nil {
			teamSvcPort = teamSvc
			teamBridge := newAppTeamBridge(teamSvc, activityEmitter, s.appNotifier)
			if s.durableApprovals != nil {
				s.durableApprovals.onCardSessionChanged = teamBridge.OnApprovalCardSession
			}
			if err := b.group.Defer("app_team", func(context.Context) error {
				teamBridge.Close()
				return nil
			}); err != nil {
				teamBridge.Close()
				return err
			}
		}
		diagStore, diagErr := diagnostics.NewStore(b.db, &diagnostics.StoreOptions{
			Config: &cfg.Diagnostics,
			Clock:  b.clock.Now,
		})
		if diagErr != nil {
			return diagErr
		}
		diagScrubber := diagnostics.NewScrubber(activityVault)
		diagForwarder, fwdErr := diagnostics.NewSentryForwarder(&diagnostics.SentryForwarderOptions{
			Config:   diagnostics.Config{Enabled: cfg.Diagnostics.Enabled, RetentionDays: cfg.Diagnostics.RetentionDays, MaxGroups: cfg.Diagnostics.MaxGroups},
			Scrubber: diagScrubber,
			Clock:    b.clock.Now,
			Logger:   b.logger,
		})
		if fwdErr != nil {
			return fwdErr
		}
		safeMode := b.opts.SafeMode || os.Getenv("AURA_SAFE_MODE") == "1"
		configCtrl, cfgCleanup, cfgCtrlErr := buildConfigControlService(
			context.Background(), &configControlWiring{
				cfg:              cfg,
				liveCfg:          b.liveCfg,
				vault:            b.sharedSecretVault(),
				configPath:       b.result.Path,
				safeMode:         safeMode,
				db:               b.db,
				identity:         s.appIdentity,
				appStore:         s.appStore,
				logCtrl:          b.logCtrl,
				ledger:           b.ledger,
				broadcastMod:     s.broadcastMod,
				pushQuiet:        s.pushQuietHours,
				appPush:          s.appPush,
				agentReg:         b.registry,
				knowledgeMod:     b.modules.knowledgeMod,
				modelReg:         b.models,
				prices:           b.prices,
				artifactRoot:     b.artifactRoot,
				securityPolicy:   b.securityPolicy,
				appHub:           s.appHub,
				selfImproveMod:   s.selfImproveMod,
				reviewerMod:      s.reviewerMod,
				scheduleMod:      s.scheduleMod,
				proactiveMod:     s.proactiveMod,
				meetingsMod:      s.meetingsMod,
				smarthomeMod:     s.smarthomeMod,
				speechSvc:        b.speechService,
				broker:           b.broker,
				resilienceAlerts: s.resilienceAlerts,
				privacyLiveCfg:   b.privacyLiveCfg,
				diagStore:        diagStore,
				diagForwarder:    diagForwarder,
				appServerRef:     &s.appServerRef,
				hygieneRunnerRef: s.hygieneRunnerRef,
				requestRestart:   s.listeners.RequestRestart,
				logger:           b.logger,
			},
		)
		if cfgCtrlErr != nil {
			return cfgCtrlErr
		}
		s.smarthomeConfigCtrlRef.Store(configCtrl)
		if err := diagForwarder.UpdateConfig(cfg.Diagnostics); err != nil {
			b.logger.WarnContext(context.Background(), "diagnostics sentry forwarder configuration skipped", "component", "diagnostics", "error", err.Error())
		}
		if err := b.group.Add(server.Background("diagnostics_sentry_forwarder", func(runCtx context.Context) {
			_ = diagForwarder.Run(runCtx)
		})); err != nil {
			cfgCleanup()
			return err
		}
		var diagLimStore *limitation.SQLiteStore
		if b.limitationMod != nil {
			if ls, lsErr := limitation.NewSQLiteStore(b.db, b.clock.Now); lsErr == nil {
				diagLimStore = ls
			}
		}
		diagFindingsFn := func(fCtx context.Context) []health.Finding {
			reg, regErr := buildHealthRegistryWithDB(cfg, b.db, mapCapabilityStatuses(b.result.CapabilityReport), sandboxSupport(sandbox.Negotiate), defaultProcessProbe, s.checks...)
			if regErr != nil {
				return []health.Finding{}
			}
			return reg.Evaluate(fCtx)
		}
		diagnosticsSvc := newAppDiagnosticsService(diagStore, diagScrubber, diagForwarder, diagLimStore, activityVault, diagFindingsFn)
		if err := b.group.Add(&lifecycleStage{
			name: "config-control-vault",
			stop: func(context.Context) error {
				cfgCleanup()
				return nil
			},
		}); err != nil {
			cfgCleanup()
			return err
		}
		var setupCtrl appchannel.SetupControl
		if s.unclaimedSetupMode {
			var setupErr error
			setupCtrl, setupErr = buildSetupControlService(
				context.Background(), cfg, b.db, s.appStore, s.appIdentity, b.clock.Now, b.logger,
			)
			if setupErr != nil {
				return setupErr
			}
		}
		var meetingsSvc *meetings.Service
		if s.meetingsMod != nil {
			meetingsSvc = s.meetingsMod.Service()
		}
		var imagesSvc platformimagegen.Service
		if s.imageGenMod != nil {
			imagesSvc = s.imageGenMod.Service()
		}
		var purchasesSvc *purchases.Service
		if s.purchasesMod != nil {
			purchasesSvc = s.purchasesMod.Service()
		}
		var closeSelfUpdateJobs func(context.Context) error
		var closeInbox func(context.Context) error
		appSrv, appChecks, appErr := buildAppChannel(
			cfg, b.db, s.appIdentity, s.appStore, b.engine, b.registry, s.appHub,
			approvalCards, approvalResolver, s.clarificationStore, s.clarificationResolver,
			b.artifacts, b.sharedVisionService(), b.speechIntake, b.speechService,
			s.canvasMod.Service(), imagesSvc, s.talkMod.Manager(), s.telephonyMod.Service(), s.avatarMod.Service(), meetingsSvc, s.reviewerMod, nodesSvc, purchasesSvc, desktopSvc,
			activitySvc, teamSvcPort, staffClarifications, activityEmitter, configCtrl, setupCtrl, onPairingOpened,
			&appCommandWiring{dispatcher: s.commandDispatcher, effects: appEffects, skills: s.commandSkills, operations: s.appOperations},
			&appWorkspaceWiring{
				checkpoints:    b.checkpoints,
				projects:       b.projectStore,
				securityPolicy: b.securityPolicy,
				haltGate:       s.constitutionHaltGate,
				safetyService:  s.safetySvc,
				chatOptions:    newAppChatOptionsCatalog(cfg, b.liveCfg, b.registry),
				ownerLoc: func() *time.Location {
					if b.liveCfg != nil {
						if loaded := b.liveCfg.Load(); loaded != nil {
							return ownerLocation(loaded)
						}
					}
					return ownerLocation(cfg)
				},
				profile:             string(b.result.CapabilityReport.Profile()),
				configPath:          b.result.Path,
				safeMode:            safeMode,
				meshMod:             s.meshMod,
				diagnostics:         diagnosticsSvc,
				vapidKey:            s.appVAPID,
				pushDispatcher:      s.appPush,
				onPhoneBackgrounded: s.appNotifier.NotifyOpenItemsForBackgroundedPhone,
				onPairingCancelled:  onPairingCancelled,
				onSelfUpdateJobManager: func(closeFn func(context.Context) error) {
					closeSelfUpdateJobs = closeFn
				},
				staffMod:     b.staffMod,
				inboxUpdates: s.inboxUpdates,
				inboxHooks:   s.inboxHooks,
				onInboxCleanup: func(closeFn func(context.Context) error) {
					closeInbox = closeFn
				},
				secretVault:        b.sharedSecretVault(),
				liveCfg:            b.liveCfg,
				ledger:             b.ledger,
				activeCapabilities: b.result.CapabilityReport.Active(),
				plugins:            b.plugins,
				pluginMod:          b.pluginMod,
				registryClient:     b.registryClient,
				skillsEngine:       b.skillsEngine,
				agentRegistry:      b.registry,
				mcpMod:             s.mcp,
				knowledgeSvc:       b.knowledge,
				ownerHaltGate:      s.constitutionHaltGate,
				smarthomeMod:       s.smarthomeMod,
				ambientMod:         s.ambientMod,
				homeCoalescer:      s.homeCoalescer,
				scheduleMod:        s.scheduleMod,
				proactiveMod:       s.proactiveMod,
				goalsMod:           s.goalsMod,
				workflowMod:        b.workflowMod,
				memoryMod:          b.modules.memoryMod,
				memoryConsSvc:      b.modules.memoryConsSvc,
				profileMod:         b.modules.profileMod,
				limitationMod:      b.limitationMod,
				archiveMod:         s.archiveMod,
				storageDataRoot:    b.projectStore.StorageDataRoot(),
				artifactRoot:       b.artifactRoot,
				requestRestart:     s.listeners.RequestRestart,
				botsMod:            s.botsMod,
				constitutionMod:    s.constitutionMod,
				federationMod:      s.federationMod,
				delegationStore:    s.delegationStore,
				a2aServerEnabled:   cfg.Federation.A2AServerEnabled,
			},
			b.logger,
		)
		if appErr != nil {
			return appErr
		}
		if closeSelfUpdateJobs != nil {
			if err := b.group.Add(&lifecycleStage{
				name: "selfupdate_jobs",
				stop: closeSelfUpdateJobs,
			}); err != nil {
				return err
			}
		}
		if closeInbox != nil {
			if err := b.group.Add(&lifecycleStage{
				name: "app_inbox",
				stop: closeInbox,
			}); err != nil {
				return err
			}
		}
		s.appServer = appSrv
		s.appServerRef.Store(appSrv)
		if s.nodeTransport != nil {
			s.nodeTransport.srv.Store(appSrv)
		}
		s.checks = append(s.checks, appChecks...)
	}
	probeServer, err := buildProbeServer(cfg, b.db, mapCapabilityStatuses(b.result.CapabilityReport), b.events, b.sessions, s.checks...)
	if err != nil {
		return err
	}
	s.probe = probeServer
	if dataRoot, rootErr := storage.ResolveDataRoot(&cfg.Storage); rootErr == nil && strings.TrimSpace(dataRoot) != "" {
		reconciler := &selfUpdateBootReconciler{
			storagePath: dataRoot,
			probe:       probeServer,
			hub:         s.appHub,
			notifier:    s.appNotifier,
			logger:      b.logger,
			now:         b.clock.Now,
		}
		if err := b.group.Add(server.Background("selfupdate_boot_reconciler", reconciler.Run)); err != nil {
			return err
		}
		restoreVerifier := &restoreBootVerifier{
			dataRoot: dataRoot,
			probe:    probeServer,
			logger:   b.logger,
			onFail:   b.opts.Server.OnRestoreVerifyFail,
		}
		if err := b.group.Add(server.Background("restore_boot_verifier", restoreVerifier.Run)); err != nil {
			return err
		}
	}
	return s.listeners.Add(probeServer)
}

func (b *build) addEdgeListeners() error {
	cfg, s := b.cfg, b.server
	if cfg.Webhook.Enabled {
		runtime, err := b.durableRuntime()
		if err != nil {
			return err
		}
		executions, err := platformwebhook.NewSQLiteStore(b.db)
		if err != nil {
			return err
		}
		turns := turnstore.NewTurnStore(b.db)
		runs, err := workflow.NewStore(b.db, turns)
		if err != nil {
			return err
		}
		githubAdapter, err := workflow.NewGitHubWebhookAdapter(runs, runtime, b.logger)
		if err != nil {
			return err
		}
		sessions := turnstore.NewSessionService(b.db)
		handlers := make([]gatewaywebhook.EventHandler, 0, 2)
		if len(cfg.Webhook.Triggers) > 0 {
			webhookRecorder, err := telemetry.NewWebhookRecorder(b.meters())
			if err != nil {
				return err
			}
			scriptSource := &skillsScriptSource{engine: b.skillsEngine}
			triggerRunner := trigger.NewSandboxRunner(&trigger.SandboxRunnerConfig{
				Scripts:     scriptSource,
				StagingRoot: triggerStagingRoot(cfg),
				Vault:       b.sharedSecretVault(),
			})
			var notifier gatewaywebhook.TriggerNotifier
			if s.broadcastMod != nil && s.broadcastMod.Broadcaster() != nil {
				notifier = &webhookTriggerNotifier{broadcaster: s.broadcastMod.Broadcaster()}
			}
			triggerHandler, err := gatewaywebhook.NewTriggerEventHandler(&gatewaywebhook.TriggerHandlerDeps{
				Routes:                  cfg.Webhook.Triggers,
				Evaluator:               triggerRunner,
				Sessions:                sessions,
				Events:                  turns,
				Executions:              executions,
				Runtime:                 b.engine,
				Notifier:                notifier,
				DefaultAlertDestination: cfg.Broadcast.OwnerDestination,
				Retention:               time.Duration(cfg.Webhook.ReplayRetention),
				Logger:                  b.logger,
				Recorder:                webhookRecorder,
			})
			if err != nil {
				return err
			}
			handlers = append(handlers, triggerHandler)
		}
		handlers = append(handlers, githubAdapter)
		ch, err := gatewaywebhook.New(&gatewaywebhook.Deps{
			Config:     &cfg.Webhook,
			Sessions:   sessions,
			Executions: executions,
			Events:     turns,
			Runtime:    b.engine,
			Keys:       gatewaywebhook.EnvKeySource,
			Handlers:   handlers,
			HaltGate:   s.constitutionHaltGate,
			Logger:     b.logger,
		})
		if err != nil {
			return err
		}
		if err := s.listeners.Add(ch.Listener()); err != nil {
			return err
		}
		if err := b.group.Add(server.Background("webhook_reconcile", ch.RunReconcile)); err != nil {
			return err
		}
	}
	if cfg.Channels.Telegram.Enabled && cfg.Channels.Telegram.UsesWebhook() {
		telegramWebhook, err := buildTelegramWebhookServer(cfg, s.channels)
		if err != nil {
			return err
		}
		if err := s.listeners.Add(telegramWebhook); err != nil {
			return err
		}
	}
	if cfg.Channels.Slack.Enabled && cfg.Channels.Slack.HTTPMode() {
		slackWebhook, err := buildSlackWebhookServer(cfg, s.channels)
		if err != nil {
			return err
		}
		if err := s.listeners.Add(slackWebhook); err != nil {
			return err
		}
	}
	if s.httpChat != nil {
		if err := s.listeners.Add(s.httpChat); err != nil {
			return err
		}
	}
	if s.appServer != nil {
		if err := s.listeners.Add(s.appServer); err != nil {
			return err
		}
		if s.appServer.Handler() != nil && s.appServer.Handler().RelayManager() != nil {
			relayMgr := s.appServer.Handler().RelayManager()
			if err := b.group.Add(server.Background("app_relay_tunnel", func(ctx context.Context) {
				_ = relayMgr.Run(ctx)
			})); err != nil {
				return err
			}
		}
	}
	if s.appPush != nil {
		if err := b.group.Add(server.Background("app_push_dispatcher", func(ctx context.Context) {
			_ = s.appPush.Run(ctx)
		})); err != nil {
			return err
		}
	}
	b.serve = serveListeners(s.listeners, b.logger, cfg)
	return nil
}

func (b *build) wireWorkflowParts() error {
	s := b.server
	if b.workflowMod == nil || b.interpreter == nil || b.builtin == nil || b.builtin.Broker() == nil {
		return invalidOptions("the server's workflow parts need an interpreter and the surface tool executor")
	}
	stepExecutor, err := b.newAgentStepExecutor()
	if err != nil {
		return err
	}
	if err := b.workflowMod.BindAgentTurns(stepExecutor, b.events); err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "the server's workflow module cannot run agent steps", err)
	}
	var proposalCards func(context.Context)
	if run := b.workflowMod.ProposalCardsRunner(); run != nil {
		proposalCards = func(ctx context.Context) {
			shutdownCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
			stop := context.AfterFunc(ctx, func() { cancel(server.ErrShutdown) })
			defer stop()
			defer cancel(server.ErrShutdown)
			run(shutdownCtx)
		}
	}
	if err := b.group.Add(server.Background("workflow_proposal_cards", proposalCards)); err != nil {
		return err
	}
	s.scheduledWorkflows.set(b.interpreter)
	if s.scheduleRoutines != nil {
		s.scheduleRoutines.set(b.interpreter)
	}
	if s.goalWorkflows != nil {
		s.goalWorkflows.set(b.interpreter)
	}
	if s.goalsMod != nil && s.goalsMod.Reconciler() != nil {
		if err := b.workflowMod.BindCompletionObserver(&goalsWorkflowCompletionAdapter{reconciler: s.goalsMod.Reconciler()}); err != nil {
			return err
		}
	}
	return nil
}

func (b *build) wireChildParts() error {
	if b.childMod == nil {
		return nil
	}
	if b.executor != nil {
		childExec, err := b.newChildExecutor()
		if err != nil {
			return err
		}
		if err := b.childMod.BindTurns(childExec); err != nil {
			return err
		}
	}
	if b.engine != nil {
		b.childMod.BindParentWakeup(&childWakeupAdmitter{engine: b.engine, sessions: b.sessions, registry: b.registry})
	}
	if b.cfg.Children != nil && b.cfg.Children.Enabled {
		if run := b.childMod.OutboxRunner(); run != nil {
			if err := b.group.Add(server.Background("child_completion_outbox", run)); err != nil {
				return err
			}
		}
	}
	registrar, ok := b.server.broadcastRuntime.(durable.HandlerRegistrar)
	if !ok || registrar == nil {
		return errors.New("child handler target does not accept handlers")
	}
	if err := b.childMod.Register(registrar); err != nil {
		return err
	}
	b.server.hostedHandlers = append(b.server.hostedHandlers, child.HandlerName)
	return nil
}

type commandCenterReconcileStage struct {
	mgr    *commandcenter.Manager
	bridge *commandCenterPresenceBridge
	logger *slog.Logger

	mu          sync.Mutex
	unsubBridge func()
}

func (s *commandCenterReconcileStage) Name() string { return "commandcenter_reconcile" }

func (s *commandCenterReconcileStage) Start(ctx context.Context) error {
	if s == nil || s.mgr == nil {
		return errors.New("command center reconcile stage is not initialized")
	}
	if err := s.mgr.ReconcileOnStart(ctx); err != nil && ctx.Err() == nil && s.logger != nil {
		s.logger.WarnContext(ctx, "command center startup reconciliation failed", "component", "commandcenter", "error", err)
	}
	if s.bridge != nil {
		unsubBridge := s.mgr.Subscribe("", s.bridge)
		s.mu.Lock()
		s.unsubBridge = unsubBridge
		s.mu.Unlock()
	}
	return nil
}

func (s *commandCenterReconcileStage) Stop(context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	unsubBridge := s.unsubBridge
	s.unsubBridge = nil
	s.mu.Unlock()
	if unsubBridge != nil {
		unsubBridge()
	}
	return nil
}

func (b *build) wireCommandCenterParts() error {
	if b.commandCenterMod == nil {
		return nil
	}
	mgr := b.commandCenterMod.Manager()
	if err := b.group.Add(&commandCenterReconcileStage{mgr: mgr, bridge: b.presenceBridge, logger: b.logger}); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("commandcenter_settlement_sync", mgr.RunSettlementSync)); err != nil {
		return err
	}
	if err := b.group.Add(server.Background("commandcenter_outbox", func(ctx context.Context) {
		_ = mgr.Sweeper().Run(ctx)
	})); err != nil {
		return err
	}
	return b.group.Add(server.Background("commandcenter_retention", func(ctx context.Context) {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = mgr.PruneExpired(ctx)
			}
		}
	}))
}

func (b *build) wireStaffParts() error {
	if b.staffMod == nil {
		return nil
	}
	if b.presenceBridge != nil {
		unsubPresence := b.presenceBridge.AttachStaff(b.staffMod, b.childMod, b.registry, b.sharedSecretVault())
		if err := b.group.Defer("staff_presence_bridge", func(context.Context) error {
			unsubPresence()
			return nil
		}); err != nil {
			unsubPresence()
			return err
		}
	}
	ownerClarBridge := newStaffOwnerClarificationBridge(b.staffMod, b.server.channels, b.registry, b.sharedSecretVault(), nil)
	if err := b.group.Defer("staff_owner_clarification_bridge", func(context.Context) error {
		ownerClarBridge.Close()
		return nil
	}); err != nil {
		ownerClarBridge.Close()
		return err
	}
	if run := b.staffMod.DispatchRunner(); run != nil {
		if err := b.group.Add(server.Background("staff_group_dispatcher", func(ctx context.Context) {
			_ = run(ctx)
		})); err != nil {
			return err
		}
	}
	if run := b.staffMod.WakeupRunner(); run != nil {
		if err := b.group.Add(server.Background("staff_clarification_wakeup", func(ctx context.Context) {
			_ = run(ctx)
		})); err != nil {
			return err
		}
	}
	if run := b.staffMod.ReconcileRunner(); run != nil {
		if err := b.group.Add(server.Background("staff_reconcile", func(ctx context.Context) {
			_ = run(ctx)
		})); err != nil {
			return err
		}
	}
	return b.group.Add(server.Background("staff_retention", func(ctx context.Context) {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = b.staffMod.RetentionSweep(ctx)
			}
		}
	}))
}

func (b *build) bindErasureRuns() error {
	if b.interpreter != nil {
		b.server.erasureRuns.set(b.interpreter)
	}
	return nil
}

func (b *build) registerSweeps() error {
	cfg, db, logger, artifactRoot := b.cfg, b.db, b.logger, b.artifactRoot
	if b.server != nil && b.server.handoffMod != nil && b.server.handoffMod.Sweeper() != nil {
		sweeper := b.server.handoffMod.Sweeper()
		if err := b.group.Add(server.Background("handoff_sweeper", func(ctx context.Context) {
			_ = sweeper.Run(ctx)
		})); err != nil {
			return err
		}
	}
	if err := b.group.Add(server.Background("retention_sweeps", func(ctx context.Context) {
		runRetentionSweeps(ctx, cfg, db, artifactRoot, logger)
	})); err != nil {
		return err
	}
	dbPath, resolvedArtifactRoot, backupDir, pathErr := storage.ResolvePaths(&cfg.Storage)
	if pathErr == nil {
		var identity *appdevice.ServerIdentity
		if b.server != nil {
			identity = b.server.appIdentity
		}
		var backupLoc *time.Location
		if cfg.Owner != nil {
			if tz := strings.TrimSpace(cfg.Owner.Timezone); tz != "" {
				if loadedLoc, tzErr := time.LoadLocation(tz); tzErr == nil {
					backupLoc = loadedLoc
				}
			}
		}
		configPath := ""
		if b.result != nil {
			configPath = b.result.Path
		}
		kekSource := storage.BackupKEKSourceIdentity
		if !cfg.MasterKeyRef.IsZero() || strings.TrimSpace(os.Getenv(secret.MasterKeyFileEnvVar)) != "" {
			kekSource = storage.BackupKEKSourceExternal
		}
		serverID := ""
		if identity != nil {
			serverID = identity.Fingerprint()
		}
		liveCfgRef := b.liveCfg
		scheduleProvider := func() (backupAt, backupEvery string, loc *time.Location, retention int) {
			active := cfg
			if liveCfgRef != nil {
				if loaded := liveCfgRef.Load(); loaded != nil {
					active = loaded
				}
			}
			var activeLoc *time.Location
			if active.Owner != nil {
				if tz := strings.TrimSpace(active.Owner.Timezone); tz != "" {
					if loadedLoc, tzErr := time.LoadLocation(tz); tzErr == nil {
						activeLoc = loadedLoc
					}
				}
			}
			return active.Storage.BackupAt, active.Storage.BackupEvery, activeLoc, active.Storage.BackupRetention
		}
		hygieneRunner, hygieneErr := storage.NewHygieneRunner(&storage.HygieneOptions{
			DB:                   db,
			DBPath:               dbPath,
			DataRoot:             filepath.Dir(dbPath),
			ConfigPath:           configPath,
			ArtifactRoot:         resolvedArtifactRoot,
			BackupDir:            backupDir,
			AuraVersion:          version,
			ServerID:             serverID,
			KEKSource:            kekSource,
			VaultVerifier:        buildRestoreVaultVerifier(cfg, dbPath, identity),
			Logger:               logger,
			CheckpointInterval:   storage.DefaultWALCheckpointInterval,
			RestoreDrillInterval: storage.DefaultRestoreDrillInterval,
			BackupAt:             cfg.Storage.BackupAt,
			BackupEvery:          cfg.Storage.BackupEvery,
			BackupTimezone:       backupLoc,
			BackupRetention:      cfg.Storage.BackupRetention,
			ScheduleProvider:     scheduleProvider,
		})
		if hygieneErr != nil {
			return hygieneErr
		}
		if b.server != nil && b.server.hygieneRunnerRef != nil {
			b.server.hygieneRunnerRef.Store(hygieneRunner)
		}
		if err := b.group.Add(server.Background("storage_hygiene", func(ctx context.Context) {
			_ = hygieneRunner.Run(ctx)
		})); err != nil {
			return err
		}
	}
	if err := b.registerRunRetention(); err != nil {
		return err
	}
	if b.workflowMod != nil {
		if run := b.workflowMod.CompletionRunner(); run != nil {
			if err := b.group.Add(server.Background("workflow_completion", run)); err != nil {
				return err
			}
		}
	}
	if b.personaEvalMod == nil {
		return invalidOptions("the server's persona evaluation module is not initialized")
	}
	return b.group.Add(server.Background("persona_eval_schedules", b.personaEvalMod.RunSchedules))
}

func (b *build) registerRunRetention() error {
	prune, ok := b.server.broadcastRuntime.(durablesqlite.Pruner)
	if !ok {
		return invalidOptions("the durable runtime cannot prune ended runs")
	}
	runs, ok := b.server.broadcastRuntime.(runtimeengine.TurnRunStore)
	if !ok {
		return invalidOptions("the durable runtime cannot list and delete turn runs")
	}
	db := b.db
	turns := b.turns
	runRetention := time.Duration(b.cfg.Runtime.RunRetention)
	occurrenceRetention := time.Duration(b.cfg.Scheduler.OccurrenceRetention)
	afterPrune, err := runSessionRetentionAfterPrune(db, turns, b.artifactRoot, runRetention, occurrenceRetention)
	if err != nil {
		return err
	}
	sweeper, err := durablesqlite.NewRetentionSweeper(&durablesqlite.RetentionSweeperOptions{
		Pruner:   prune,
		Handlers: []string{broadcast.HandlerName, schedule.HandlerName, child.HandlerName, workflow.HandlerName, runtimeengine.HandlerName},
		Orphans: func(ctx context.Context) (int, error) {
			return runtimeengine.DeleteOrphanedTurnRuns(ctx, db, runs, turns)
		},
		AfterPrune: afterPrune,
		Retention:  runRetention,
		Batch:      durablesqlite.DefaultRetentionBatch,
		Interval:   durablesqlite.DefaultRetentionInterval,
		Logger:     b.logger,
	})
	if err != nil {
		return err
	}
	return b.group.Add(server.Background("run_retention", sweeper.Run))
}

func serveListeners(listeners *server.Server, logger *slog.Logger, cfg *appconfig.Config) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		logger.InfoContext(ctx, "starting server",
			"component", "server",
			"host", cfg.Server.Host,
			"port", cfg.Server.Port,
		)
		return listeners.Run(ctx)
	}
}

type serverStartup struct {
	config  appconfig.LoadResult
	host    sandbox.HostPreparation
	hostErr error
}

func prepareHostThenLoad(path string, prepare func() (sandbox.HostPreparation, error), load func(string) (appconfig.LoadResult, error)) (serverStartup, error) {
	host, hostErr := prepare()
	result, err := load(path)
	if err != nil {
		return serverStartup{}, err
	}
	return serverStartup{config: result, host: host, hostErr: hostErr}, nil
}

func logSandboxHost(ctx context.Context, logger *slog.Logger, prepared sandbox.HostPreparation, err error) {
	if err != nil {
		logger.WarnContext(ctx, "sandbox host not prepared", "component", "sandbox", "error", err)
		return
	}
	logger.InfoContext(ctx, "sandbox host prepared", "component", "sandbox", "cgroup_root", prepared.CgroupRoot, "mode", prepared.Mode)
}

type sessionAgentGetter struct {
	sessions turnstore.SessionService
}

func (g sessionAgentGetter) GetSessionAgent(ctx context.Context, sessionID string) (agentID string, found bool, err error) {
	sess, err := g.sessions.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return sess.AgentID, true, nil
}

func (b *build) chatToolWiring(ctx context.Context) (toolWiring, error) {
	chat, opts := b.chat, &b.opts.Chat
	inFile, inOk := opts.In.(*os.File)
	outFile, outOk := opts.Out.(*os.File)
	if inOk && outOk {
		chat.inFile, chat.outFile = inFile, outFile
		chat.useTTY = shouldUseTTY(chatPresentation{plain: opts.Plain, noColor: opts.NoColor}, terminal.IsTerminal(int(inFile.Fd())), terminal.IsTerminal(int(outFile.Fd())))
	}
	agentID, err := auraagent.ResolveChatPersona(ctx, b.registry, sessionAgentGetter{sessions: b.sessions}, opts.SessionID, opts.Persona)
	if err != nil {
		return toolWiring{}, err
	}
	chat.agentID = agentID
	if b.cfg.Tools != nil && chat.useTTY {
		chat.approvals = terminal.NewApprovalBridge()
		chat.clarifications = terminal.NewClarificationBridge()
	}
	var scopedGrants approval.ScopedGrantRecorder
	if b.db != nil {
		scopedGrants = &execScopedGrantRecorder{store: shellexec.NewAllowStore(b.db), now: b.clock.Now}
	}
	return toolWiring{
		observer:      b.fanoutToolObserver(nil),
		decider:       terminal.ApprovalDeciderWithScopedGrants(chat.approvals, scopedGrants, b.logger),
		reachable:     terminal.ApprovalReachable(chat.approvals),
		fullViewLimit: terminal.ApprovalFullViewLimit(chat.approvals),
	}, nil
}

func (b *build) fanoutToolObserver(base toolbroker.Observer) toolbroker.Observer {
	return func(ctx context.Context, obs toolbroker.Observation) {
		if base != nil {
			base(ctx, obs)
		}
		for _, observer := range b.toolObservers {
			func(o toolbroker.ToolObserver) {
				defer func() {
					if r := recover(); r != nil && b.logger != nil {
						b.logger.ErrorContext(ctx, "tool observer panicked", "component", "toolbroker", "panic", r, "stack", string(debug.Stack()))
					}
				}()
				o.ObserveTool(ctx, &obs)
			}(observer)
		}
	}
}

func (b *build) buildChatSurface(ctx context.Context) error {
	cfg, chat, opts := b.cfg, b.chat, &b.opts.Chat
	sessionID := strings.TrimSpace(opts.SessionID)
	if projectRef := strings.TrimSpace(opts.Project); projectRef != "" {
		if b.projectStore == nil {
			return fault.New(workspace.ErrorCodeProjectNotFound, "projects store is unavailable")
		}
		proj, pErr := b.projectStore.ResolveProjectRef(ctx, principal.OwnerID, projectRef)
		if pErr != nil {
			return pErr
		}
		if proj.Archived {
			return fault.New(workspace.ErrorCodeProjectArchived, fmt.Sprintf("project %q is archived", proj.Slug))
		}
		if sessionID == "" {
			newSessID, idErr := newChatSessionID()
			if idErr != nil {
				return idErr
			}
			now := b.clock.Now().UTC()
			if err := b.sessions.Create(ctx, &turn.Session{
				ID:        newSessID,
				OwnerID:   principal.OwnerID,
				AgentID:   chat.agentID,
				ProjectID: proj.ID,
				Metadata:  json.RawMessage(`{}`),
				CreatedAt: now,
				UpdatedAt: now,
			}); err != nil {
				return err
			}
			sessionID = newSessID
		} else {
			existing, getErr := b.sessions.Get(ctx, sessionID)
			if getErr != nil {
				return getErr
			}
			if existing.OwnerID != principal.OwnerID {
				return fmt.Errorf("terminal: session %s is not owned by %s", sessionID, principal.OwnerID)
			}
			if err := b.turns.SetSessionProject(ctx, principal.OwnerID, sessionID, proj.ID); err != nil {
				return err
			}
		}
	}
	runner, err := terminal.NewRuntimeRunner(b.engine, chat.agentID)
	if err != nil {
		return err
	}
	sessions, err := terminal.NewTurnSessions(b.sessions, chat.agentID)
	if err != nil {
		return err
	}
	commandRecorder, err := telemetry.NewCommandRecorder(nil, nil)
	if err != nil {
		return err
	}
	var skillList command.Skills
	if b.modules.skills != nil {
		skillList = b.modules.skills
	}
	var closeInput func()
	if closer, ok := opts.In.(io.Closer); ok {
		closeInput = func() { _ = closer.Close() }
	}
	var tty *terminal.TTYRenderer
	var approvals *terminal.ApprovalBridge
	var clarifications *terminal.ClarificationBridge
	if chat.useTTY {
		outFile := chat.outFile
		outFD := int(outFile.Fd())
		tty = terminal.NewTTYRenderer(terminal.TTYOptions{
			Out:     terminal.NewTTYOutput(outFile),
			Width:   func() int { w, _ := terminal.TerminalSize(outFD); return w },
			Hz:      cfg.Terminal.RenderHz,
			Styling: !opts.NoColor,
			Stdin:   chat.inFile,
			Stdout:  outFile,
		})
		approvals = chat.approvals
		clarifications = chat.clarifications
	}
	var commandCenter terminal.CommandCenterSubscriber
	if b.commandCenterMod != nil {
		commandCenter = b.commandCenterMod.Control()
	}
	var teamChecklists terminal.TeamChecklistSubscriber
	var staffClarBridge *terminal.StaffClarificationBridge
	if b.staffMod != nil {
		teamChecklists = newStaffTerminalChecklistSubscriber(b.staffMod, b.registry, b.sharedSecretVault())
		staffClarBridge = terminal.NewStaffClarificationBridge(nil)
		ownerBridge := newStaffOwnerClarificationBridge(b.staffMod, nil, b.registry, b.sharedSecretVault(), staffClarBridge)
		staffClarBridge.BindResolver(ownerBridge)
		if err := b.group.Defer("terminal_staff_clarification_bridge", func(context.Context) error {
			ownerBridge.Close()
			return nil
		}); err != nil {
			ownerBridge.Close()
			return err
		}
	}
	var chatOps command.Operations
	var opGroups []command.Definition
	if b.db != nil {
		var hasActiveTurn func(ctx context.Context, sessionID string) (bool, error)
		var hasActiveWorkspaceTurn func(ctx context.Context, workspaceRoot, projectID string) (bool, error)
		if b.engine != nil {
			hasActiveTurn = b.engine.HasActiveTurn
			hasActiveWorkspaceTurn = b.engine.HasActiveWorkspaceTurn
		}
		turnOperations := turnops.NewOperations(&turnops.OperationDeps{
			DB:                     b.db,
			Config:                 &cfg.Replay,
			DefaultDeliveryMode:    cfg.Runtime.DeliveryMode,
			Vault:                  b.sharedSecretVault(),
			Compactor:              sessionCompactorOrNil(b.compaction),
			Checkpoints:            b.checkpoints,
			HasActiveTurn:          hasActiveTurn,
			HasActiveWorkspaceTurn: hasActiveWorkspaceTurn,
			Logger:                 b.logger,
			Clock:                  b.clock,
		})
		catalogs := []operation.Catalog{turnops.Catalog()}
		bindings := append([]operation.Binding(nil), turnOperations.Bindings()...)
		if b.staffMod != nil {
			catalogs = append(catalogs, staff.Catalog())
			bindings = append(bindings, b.staffMod.Bindings()...)
		}
		if opReg, opErr := operation.NewRegistry(catalogs, bindings, &operation.Deps{
			DB:     b.db,
			Files:  b.operationFiles(),
			Clock:  b.clock,
			Logger: b.logger,
		}); opErr == nil {
			if opChat, cErr := operation.NewChat(&operation.ChatDeps{
				Registry:     opReg,
				Capabilities: b.result.CapabilityReport.Active(),
			}); cErr == nil {
				chatOps = opChat
				opGroups = operation.ChatGroups(catalogs)
			}
		}
	}
	console, err := terminal.New(&terminal.Deps{
		Runner:              runner,
		Sessions:            sessions,
		Renderer:            terminal.PlainRenderer{},
		In:                  opts.In,
		Out:                 opts.Out,
		Diag:                opts.Diag,
		Config:              cfg.Terminal,
		Principal:           principal.OwnerID,
		SessionID:           sessionID,
		AgentID:             chat.agentID,
		Skills:              skillList,
		Operations:          chatOps,
		OperationGroups:     opGroups,
		CommandRecorder:     commandRecorder,
		CloseInput:          closeInput,
		TTY:                 tty,
		Approvals:           approvals,
		Clarifications:      clarifications,
		StaffClarifications: staffClarBridge,
		CommandCenter:       commandCenter,
		TeamChecklists:      teamChecklists,
	})
	if err != nil {
		return err
	}
	b.serve = serveConsole(console, opts.Interrupts)
	return nil
}

func serveConsole(console *terminal.Console, signals <-chan os.Signal) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		interrupts, stopInterrupts := terminal.ForwardInterrupts(ctx, signals)
		defer stopInterrupts()
		return console.RunWithInterrupts(ctx, interrupts)
	}
}

type interruptContextKey struct{}

func WithInterrupts(ctx context.Context, signals <-chan os.Signal) context.Context {
	return context.WithValue(ctx, interruptContextKey{}, signals)
}

func interruptsFromContext(ctx context.Context) <-chan os.Signal {
	signals, _ := ctx.Value(interruptContextKey{}).(<-chan os.Signal)
	return signals
}

func defaultProcessProbe() (health.ProcessStatus, bool) {
	return health.ProcessProbe(sandbox.AccountingCgroup)
}

type healthEventStoreAdapter struct {
	events   turnstore.EventStore
	sessions turnstore.SessionService
}

func (a healthEventStoreAdapter) LastSequence(ctx context.Context, sessionID string) (uint64, error) {
	return a.events.LastSequence(ctx, sessionID)
}

func (a healthEventStoreAdapter) Append(ctx context.Context, record *health.EventRecord) error {
	return a.events.Append(ctx, &turn.Event{
		ID:            record.ID,
		SessionID:     record.SessionID,
		Sequence:      record.Sequence,
		Author:        record.Author,
		Kind:          record.Kind,
		SchemaVersion: record.SchemaVersion,
		Payload:       record.Payload,
		CreatedAt:     record.CreatedAt,
	})
}

func (a healthEventStoreAdapter) EnsureSystemSession(ctx context.Context, sessionID, ownerID string) error {
	_, err := a.sessions.Get(ctx, sessionID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := a.sessions.Create(ctx, &turn.Session{ID: sessionID, OwnerID: ownerID}); err != nil {
		if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok && code == turnstore.ErrorCodeSessionIDConflict {
			return nil
		}
		return err
	}
	return nil
}

func (a healthEventStoreAdapter) ListSessionEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]health.StoredEvent, bool, error) {
	listed, err := a.sessions.ListEvents(ctx, sessionID, afterSequence, limit)
	if err != nil {
		if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok && code == turnstore.ErrorCodeSessionNotFound {
			return nil, false, nil
		}
		return nil, false, err
	}
	out := make([]health.StoredEvent, 0, len(listed))
	for i := range listed {
		out = append(out, health.StoredEvent{
			ID:       listed[i].ID,
			Sequence: listed[i].Sequence,
			Kind:     listed[i].Kind,
			Payload:  listed[i].Payload,
		})
	}
	return out, true, nil
}

type leaseHealthReporter interface {
	LeaseHealthy() bool
}

func durableHostHealthCheck(runtime any, checkTimeout time.Duration) (health.RegisteredCheck, bool) {
	reporter, ok := runtime.(leaseHealthReporter)
	if !ok || reporter == nil {
		return health.RegisteredCheck{}, false
	}
	return health.RegisteredCheck{
		ID:          health.ComponentDurableHost,
		Checker:     health.DurableHostChecker{LeaseHealthy: reporter.LeaseHealthy},
		Timeout:     checkTimeout,
		Remediation: health.RemediationRepairStorage,
	}, true
}

func buildProbeServer(cfg *appconfig.Config, db *sql.DB, capabilities []health.CapabilityStatus, events turnstore.EventStore, sessions turnstore.SessionService, extra ...health.RegisteredCheck) (*health.ProbeServer, error) {
	if cfg == nil {
		return nil, errors.New("probe listener requires configuration")
	}
	allExtra := make([]health.RegisteredCheck, 0, len(extra)+1)
	allExtra = append(allExtra, extra...)
	if dbPath, _, _, pathErr := storage.ResolvePaths(&cfg.Storage); pathErr == nil {
		allExtra = append(allExtra, health.RegisteredCheck{
			ID: health.ComponentWAL,
			Checker: health.NewWALChecker(health.WALCheckerOptions{
				SizeBytes: func(context.Context) (int64, error) {
					return sqlite.WALSizeBytes(dbPath)
				},
			}),
			Timeout:     time.Duration(cfg.Health.CheckTimeout),
			Scope:       health.ScopeDaemon,
			Remediation: health.RemediationRepairStorage,
		})
	}
	registry, err := buildHealthRegistryWithDB(cfg, db, capabilities, sandboxSupport(sandbox.Negotiate), defaultProcessProbe, allExtra...)
	if err != nil {
		return nil, err
	}
	var tracker *health.StateTracker
	if events != nil && sessions != nil {
		adapter := healthEventStoreAdapter{events: events, sessions: sessions}
		log := health.NewEventLog(adapter, adapter)
		policy := health.TransitionPolicy{
			StableFor: time.Duration(cfg.Health.CheckInterval),
			Cooldown:  max(2*time.Duration(cfg.Health.CheckInterval), time.Minute),
		}
		tracker, err = health.NewStateTracker(policy, log.Sink, log.History)
		if err != nil {
			return nil, err
		}
	}
	return health.NewProbeServer(&health.ProbeServerOptions{
		Listen:        cfg.Health.Listen,
		Version:       version,
		Commit:        commit,
		Registry:      registry,
		CheckTimeout:  time.Duration(cfg.Health.CheckTimeout),
		CheckInterval: time.Duration(cfg.Health.CheckInterval),
		Tracker:       tracker,
	})
}

func runStatus(cmd *cobra.Command, cfg *appconfig.Config, report capability.Report, negotiate func() (sandbox.Primitives, error), offline, asJSON bool, processProbe func() (health.ProcessStatus, bool)) error {
	ctx := cmd.Context()
	if fb, ok := health.LiveFindings(ctx, offline, cfg.Health.Listen); ok {
		live := health.ProbeBody{
			Status:    fb.Status,
			Code:      fb.Code,
			Version:   fb.Version,
			Commit:    fb.Commit,
			CheckedAt: fb.CheckedAt,
		}
		findings := health.ProbeFindingsToFindings(fb.Findings)
		sandboxText, sandboxAvailable := daemonSandboxLine(findings, &live)
		if asJSON {
			return health.WriteStatusJSON(cmd.OutOrStdout(), sandboxAvailable, findings, &live, true)
		}
		return health.WriteStatusText(cmd.OutOrStdout(), sandboxText, sandboxAvailable, findings, &live, true)
	}
	live, liveReachable := health.LiveReadiness(ctx, offline, cfg.Health.Listen)
	daemon := health.DaemonSandboxState(&live, liveReachable)
	interpreterChecks, err := interpreterStatusChecks(cfg, report)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	browserChecks, err := browserStatusChecks(cfg, report)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	knowledgeChecks, err := knowledgeStatusChecks(cfg)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	interpreterChecks = slices.Concat(interpreterChecks, browserChecks, knowledgeChecks, lspStatusChecks(cfg))
	capabilities := reconcileDaemonCapabilities(mapCapabilityStatuses(report), daemon, interpreter.HostSupported(), dist.HostSupported(), desktop.HostSupported())
	registry, err := buildHealthRegistry(cfg, capabilities, statusSandboxSupport(daemon, negotiate), processProbe, interpreterChecks...)
	if err != nil {
		return clikit.NewExitCodeError(health.ExitCommand, err)
	}
	findings := registry.Evaluate(ctx)
	primitives, negotiateErr := negotiate()
	sandboxText, sandboxAvailable := statusSandboxLine(primitives, negotiateErr, daemon)
	if asJSON {
		return health.WriteStatusJSON(cmd.OutOrStdout(), sandboxAvailable, findings, &live, liveReachable)
	}
	return health.WriteStatusText(cmd.OutOrStdout(), sandboxText, sandboxAvailable, findings, &live, liveReachable)
}

func daemonSandboxLine(findings []health.Finding, live *health.ProbeBody) (text string, available bool) {
	for i := range findings {
		if findings[i].Component == health.ComponentSandbox {
			if findings[i].Status == health.StatusUp {
				return "sandbox: available", true
			}
			return "sandbox: unavailable\nreason: reported by running daemon", false
		}
	}
	if live != nil && live.Status == health.ProbeStatusReady {
		return "sandbox: available", true
	}
	return "sandbox: unavailable\nreason: reported by running daemon", false
}

func reconcileDaemonCapabilities(statuses []health.CapabilityStatus, daemon health.DaemonSandbox, interpreterHostSupported, browserHostSupported, desktopHostSupported bool) []health.CapabilityStatus {
	if daemon != health.DaemonSandboxUp {
		return statuses
	}
	reconciled := make([]health.CapabilityStatus, len(statuses))
	copy(reconciled, statuses)
	for i := range reconciled {
		s := &reconciled[i]
		if !s.Compiled || s.Available {
			continue
		}
		if s.MissingDependency == capability.DependencyProcessContainment ||
			(s.MissingDependency == capability.DependencyInterpreterRuntime && interpreterHostSupported) ||
			(s.MissingDependency == capability.DependencyBrowserRuntime && browserHostSupported) ||
			(s.MissingDependency == capability.DependencyDesktopRuntime && desktopHostSupported) {
			s.Available = true
			s.MissingDependency = ""
			s.UnavailableReason = ""
		}
	}
	return reconciled
}

func buildHealthRegistry(cfg *appconfig.Config, capabilities []health.CapabilityStatus, sandboxCheck func() (supported bool, detail string), processProbe func() (health.ProcessStatus, bool), extra ...health.RegisteredCheck) (*health.Registry, error) {
	return buildHealthRegistryWithDB(cfg, nil, capabilities, sandboxCheck, processProbe, extra...)
}

func buildHealthRegistryWithDB(cfg *appconfig.Config, db *sql.DB, capabilities []health.CapabilityStatus, sandboxCheck func() (supported bool, detail string), processProbe func() (health.ProcessStatus, bool), extra ...health.RegisteredCheck) (*health.Registry, error) {
	dbPath, artifactRoot, backupDir, err := storage.ResolvePaths(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	checkTimeout := time.Duration(cfg.Health.CheckTimeout)
	versionCheck := func(ctx context.Context) (applied, latest int, err error) {
		if db != nil {
			return sqlite.SchemaVersions(ctx, db, Migrations())
		}
		return schemaVersionsReadOnly(ctx, dbPath)
	}
	checks := make([]health.RegisteredCheck, 0, 9+len(extra))
	checks = append(checks,
		health.RegisteredCheck{
			ID:          "migration",
			Checker:     health.MigrationChecker{Versions: versionCheck},
			Timeout:     checkTimeout,
			Remediation: health.RemediationRunMigrations,
		},
		health.RegisteredCheck{
			ID: "backup",
			Checker: health.BackupChecker{
				LastBackup:              func(context.Context) (time.Time, error) { return health.LastBackupTime(backupDir) },
				MaxAge:                  time.Duration(cfg.Health.BackupMaxAge),
				LastRestoreVerification: func(context.Context) (time.Time, error) { return health.LastRestoreDrillTime(backupDir) },
				RestoreMaxAge:           time.Duration(cfg.Health.RestoreVerificationMaxAge),
			},
			Timeout:     checkTimeout,
			Remediation: health.RemediationRestoreBackup,
		},
		health.RegisteredCheck{
			ID:          "storage",
			Checker:     health.StorageChecker{Intake: health.StorageIntakeProbe(dbPath, storage.WritableProbe, storage.ClassifyOpenError, storage.DiskFreeBytes)},
			Timeout:     checkTimeout,
			Remediation: health.RemediationRepairStorage,
		},
		health.RegisteredCheck{
			ID: "disk",
			Checker: health.DiskChecker{
				Targets: func(context.Context) []health.FilesystemTarget {
					return health.DiskTargets(dbPath, artifactRoot, backupDir)
				},
				Usage: func(_ context.Context, path string) (health.DiskUsage, error) {
					free, total, inodes, err := storage.DiskUsage(path)
					return health.DiskUsage{FreeBytes: free, TotalBytes: total, FreeInodes: inodes}, err
				},
				WarningPercent:  cfg.Health.DiskWarningPercent,
				CriticalPercent: cfg.Health.DiskCriticalPercent,
				FloorBytes:      int64(cfg.Health.DiskCriticalFloorBytes),
			},
			Timeout:     checkTimeout,
			Remediation: health.RemediationRepairStorage,
		},
		health.RegisteredCheck{
			ID:          "capability",
			Checker:     health.CapabilityChecker{Statuses: func(context.Context) []health.CapabilityStatus { return capabilities }},
			Timeout:     checkTimeout,
			Remediation: health.RemediationReviewProfile,
		},
		health.RegisteredCheck{
			ID:          "process",
			Checker:     health.ProcessChecker{Probe: func(context.Context) (health.ProcessStatus, bool) { return processProbe() }},
			Timeout:     checkTimeout,
			Remediation: health.RemediationRelieveLimits,
		},
		health.RegisteredCheck{
			ID:          "sandbox",
			Checker:     health.SandboxChecker{Support: sandboxCheck},
			Timeout:     checkTimeout,
			Remediation: health.RemediationReviewSandbox,
		},
		health.RegisteredCheck{
			ID:          "provider",
			Checker:     health.ProviderChecker{Probe: func(context.Context) error { return providerConfigured(cfg) }},
			Timeout:     checkTimeout,
			Remediation: health.RemediationConfigureModels,
		},
	)
	if db != nil && cfg.Diagnostics.Enabled {
		if diagStore, diagErr := diagnostics.NewStore(db, &diagnostics.StoreOptions{Config: &cfg.Diagnostics}); diagErr == nil {
			checks = append(checks, health.RegisteredCheck{
				ID: "client_errors",
				Checker: health.ClientErrorChecker{
					RecentFatal: diagStore.CountRecentFatalOpen,
					Window:      15 * time.Minute,
				},
				Timeout:     checkTimeout,
				Remediation: health.RemediationReviewDiagnostics,
			})
		}
	}
	return health.NewRegistry(append(checks, extra...)...)
}

func mapCapabilityStatuses(report capability.Report) []health.CapabilityStatus {
	reported := report.Statuses()
	mapped := make([]health.CapabilityStatus, 0, len(reported))
	for _, s := range reported {
		mapped = append(mapped, health.CapabilityStatus{
			Name:              s.Name,
			Compiled:          s.Compiled,
			Available:         s.Available,
			Enabled:           s.Enabled,
			MissingDependency: s.MissingDependency,
			UnavailableReason: s.UnavailableReason,
		})
	}
	return mapped
}

func schemaVersionsReadOnly(ctx context.Context, dbPath string) (applied, latest int, err error) {
	if _, err := os.Stat(dbPath); err != nil {
		return 0, 0, err
	}
	if err := sqlite.CheckCompatibility(ctx, dbPath); err != nil {
		return 0, 0, err
	}
	db, err := sqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = db.Close() }()
	return sqlite.SchemaVersions(ctx, db, Migrations())
}

func sandboxSupport(negotiate func() (sandbox.Primitives, error)) func() (bool, string) {
	return func() (bool, string) {
		primitives, err := negotiate()
		if err != nil {
			return false, err.Error()
		}
		if missing := sandbox.MissingMandatory(primitives); len(missing) > 0 {
			return false, withCgroupDetail("missing: "+strings.Join(missing, ", "), primitives.CgroupDetail)
		}
		return true, withCgroupDetail("all containment primitives available", primitives.CgroupDetail)
	}
}

func withCgroupDetail(detail, cgroupDetail string) string {
	if cgroupDetail == "" {
		return detail
	}
	return detail + " (" + cgroupDetail + ")"
}

func localSandboxSupport(negotiate func() (sandbox.Primitives, error)) func() (bool, string) {
	support := sandboxSupport(negotiate)
	return func() (bool, string) {
		supported, detail := support()
		return supported, "scope=cli: " + detail
	}
}

func statusSandboxSupport(daemon health.DaemonSandbox, negotiate func() (sandbox.Primitives, error)) func() (bool, string) {
	local := localSandboxSupport(negotiate)
	return func() (bool, string) {
		switch daemon {
		case health.DaemonSandboxUp:
			return true, "verified by running daemon"
		case health.DaemonSandboxDown:
			return false, "reported by running daemon"
		default:
			return local()
		}
	}
}

func statusSandboxLine(have sandbox.Primitives, negotiateErr error, daemon health.DaemonSandbox) (string, bool) {
	if daemon == health.DaemonSandboxUp {
		return "sandbox: available", true
	}
	return formatSandboxStatus(have, negotiateErr)
}

func formatSandboxStatus(have sandbox.Primitives, negotiateErr error) (string, bool) {
	if negotiateErr != nil {
		return "sandbox: unavailable\nreason: " + negotiateErr.Error(), false
	}
	missing := sandbox.MissingMandatory(have)
	if len(missing) == 0 {
		return "sandbox: available", true
	}
	return "sandbox: unavailable\nmissing: " + strings.Join(missing, ", "), false
}

func providerConfigured(cfg *appconfig.Config) error {
	if cfg == nil {
		return errors.New("no primary model definition")
	}
	if _, _, ok := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); !ok {
		return errors.New("no primary model definition")
	}
	return nil
}

const maxSessionOwnerCacheEntries = 4096

type sessionOwnerLookup interface {
	Get(ctx context.Context, sessionID string) (turn.Session, error)
}

type sessionOwnerCache struct {
	mu      sync.RWMutex
	cap     int
	entries map[string]string
	ring    []string
	next    int
}

func newSessionOwnerCache(capacity int) *sessionOwnerCache {
	if capacity <= 0 {
		capacity = maxSessionOwnerCacheEntries
	}
	return &sessionOwnerCache{
		cap:     capacity,
		entries: make(map[string]string, min(capacity, 64)),
		ring:    make([]string, 0, min(capacity, 64)),
	}
}

func (c *sessionOwnerCache) get(sessionID string) (string, bool) {
	c.mu.RLock()
	ownerID, ok := c.entries[sessionID]
	c.mu.RUnlock()
	return ownerID, ok
}

func (c *sessionOwnerCache) put(sessionID, ownerID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[sessionID]; exists {
		c.entries[sessionID] = ownerID
		return
	}
	if len(c.ring) < c.cap {
		c.ring = append(c.ring, sessionID)
	} else {
		delete(c.entries, c.ring[c.next])
		c.ring[c.next] = sessionID
		c.next = (c.next + 1) % c.cap
	}
	c.entries[sessionID] = ownerID
}

func (c *sessionOwnerCache) resolve(ctx context.Context, sessionID string, lookup sessionOwnerLookup) (string, bool) {
	if ownerID, ok := c.get(sessionID); ok {
		return ownerID, true
	}
	if lookup == nil {
		return "", false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	sess, err := lookup.Get(lookupCtx, sessionID)
	cancel()
	if err != nil {
		return "", false
	}
	c.put(sessionID, sess.OwnerID)
	return sess.OwnerID, true
}
