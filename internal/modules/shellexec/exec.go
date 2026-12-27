package shellexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type Options struct {
	Workspace        string
	Timeout          time.Duration
	MaxStdoutBytes   int64
	MaxStderrBytes   int64
	Background       BackgroundConfig
	Jobs             *JobManager
	Environment      []string
	Vault            *secret.Vault
	TaintTracker     *workspace.Tracker
	Unconfined       UnconfinedFunc
	runner           func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
	unconfinedRunner func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

type arguments struct {
	Folder         string   `json:"folder,omitempty"`
	Command        []string `json:"command"`
	Shell          bool     `json:"shell"`
	Cwd            string   `json:"cwd,omitempty"`
	Background     bool     `json:"background,omitempty"`
	TimeoutSeconds *int     `json:"timeout_seconds,omitempty"`
	WaitSeconds    *int     `json:"wait_seconds,omitempty"`
}

type execWorkspacePlan struct {
	workDir            string
	subdir             string
	profile            sandbox.Profile
	workingDirReadOnly bool
	readOnlyPaths      []string
	readWritePaths     []string
	unconfined         bool
}

type backgroundRunningResult struct {
	JobID           string `json:"job_id"`
	State           string `json:"state"`
	Background      bool   `json:"background"`
	Cwd             string `json:"cwd"`
	TimeoutMS       int64  `json:"timeout_ms"`
	StartedAt       string `json:"started_at"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	Tainted         bool   `json:"tainted"`
}

type backgroundFinishedResult struct {
	JobID            string `json:"job_id"`
	State            string `json:"state"`
	Background       bool   `json:"background"`
	ExitCode         int    `json:"exit_code"`
	Signal           int    `json:"signal,omitempty"`
	SignalName       string `json:"signal_name,omitempty"`
	Reason           string `json:"reason,omitempty"`
	DurationMS       int64  `json:"duration_ms"`
	Stdout           string `json:"stdout"`
	Stderr           string `json:"stderr"`
	StdoutTruncated  bool   `json:"stdout_truncated"`
	StderrTruncated  bool   `json:"stderr_truncated"`
	OOMKilled        bool   `json:"oom_killed,omitempty"`
	PidsLimited      bool   `json:"pids_limited,omitempty"`
	DiskLimited      bool   `json:"disk_limited,omitempty"`
	FileLimited      bool   `json:"file_limited,omitempty"`
	Tainted          bool   `json:"tainted"`
	WakeupSuppressed bool   `json:"wakeup_suppressed,omitempty"`
}

type result struct {
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	ExitCode        int    `json:"exit_code"`
	Signal          int    `json:"signal,omitempty"`
	SignalName      string `json:"signal_name,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Duration        int64  `json:"duration_ms"`
	Terminated      bool   `json:"terminated"`
	TimedOut        bool   `json:"timed_out,omitempty"`
	Truncated       bool   `json:"truncated"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
	OOMKilled       bool   `json:"oom_killed,omitempty"`
	PidsLimited     bool   `json:"pids_limited,omitempty"`
	DiskLimited     bool   `json:"disk_limited,omitempty"`
	FileLimited     bool   `json:"file_limited,omitempty"`
}

func normalizeEnvironment(raw []string) []string {
	environment := slices.Clone(raw)
	if len(environment) == 0 {
		path := os.Getenv("PATH")
		if path == "" {
			path = "/usr/bin:/bin"
		}
		environment = []string{"PATH=" + path}
	}
	if !hasEnvironmentKey(environment, "GIT_OPTIONAL_LOCKS") {
		environment = append(environment, "GIT_OPTIONAL_LOCKS=0")
	}
	return environment
}

func NewAdapter(options *Options) (toolbroker.Adapter, error) {
	if options == nil {
		return nil, errors.New("exec: options must not be nil")
	}
	opts := *options
	if opts.Workspace != "" && !filepath.IsAbs(opts.Workspace) {
		return nil, errors.New("exec: workspace must be an absolute path")
	}
	if opts.Timeout <= 0 {
		return nil, errors.New("exec: timeout must be positive")
	}
	if opts.MaxStdoutBytes <= 0 || opts.MaxStderrBytes <= 0 {
		return nil, errors.New("exec: output limits must be positive")
	}
	environment := normalizeEnvironment(opts.Environment)
	for _, entry := range environment {
		if !validEnvironmentEntry(entry) {
			return nil, errors.New("exec: invalid environment entry")
		}
	}
	return func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
		return run(ctx, request, constraints, &opts, environment)
	}, nil
}

func run(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints, options *Options, environment []string) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "exec: request must not be nil"))
	}
	if request.ToolName != "exec" || request.ToolVersion != "v1" {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "exec: unsupported tool request"))
	}
	var args arguments
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "exec: decode arguments: %v", err))
	}
	if len(args.Command) == 0 || strings.TrimSpace(args.Command[0]) == "" {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "exec: command must not be empty"))
	}
	restriction := turn.ToolRestrictionFrom(ctx)
	accessLook := restriction != nil && restriction.AccessLook
	unconfined := !accessLook && allowUnconfined(ctx, options.Unconfined, request)
	if !unconfined && remoteCommandLine(args.Command) {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeRemoteCommandDenied), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "exec: remote command execution is not allowed"))
	}
	if accessLook && args.Background {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "exec: background jobs are not allowed in Only look mode"))
	}
	if accessLook && options.runner == nil && !sandbox.ReadOnlyScratchSupported() {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(sandbox.ErrorCodeSandboxUnavailable), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "exec: read-only OS sandbox containment is unavailable"))
	}
	if !args.Background {
		if args.TimeoutSeconds != nil {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, `argument "timeout_seconds" requires background=true`))
		}
		if args.WaitSeconds != nil {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, `argument "wait_seconds" requires background=true`))
		}
	} else {
		if args.TimeoutSeconds != nil && (*args.TimeoutSeconds < 1 || *args.TimeoutSeconds > maxTimeoutSeconds) {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, `argument "timeout_seconds" must be between 1 and 86400`))
		}
		if args.WaitSeconds != nil && (*args.WaitSeconds < 0 || *args.WaitSeconds > maxWaitSeconds) {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, `argument "wait_seconds" must be between 0 and 15`))
		}
	}
	plan, planErr := resolveExecWorkspacePlan(request, &args, unconfined, options)
	if planErr != nil {
		if args.Background {
			var np *toolbroker.NotPerformedError
			if errors.As(planErr, &np) {
				return toolbroker.ToolResult{}, planErr
			}
			code, _ := fault.InnerCodeString(planErr)
			if code == "" {
				code = string(ErrorCodeInvalidArgument)
			}
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(code, planErr)
		}
		return toolbroker.ToolResult{}, planErr
	}
	if accessLook {
		plan.unconfined = false
		plan.profile = sandbox.ProfileReadOnly
		plan.workingDirReadOnly = true
		for _, rw := range plan.readWritePaths {
			if rw != "" && rw != plan.workDir && !slices.Contains(plan.readOnlyPaths, rw) {
				plan.readOnlyPaths = append(plan.readOnlyPaths, rw)
			}
		}
		plan.readWritePaths = nil
	}
	if args.Background {
		return runBackground(ctx, request, &args, &plan, options)
	}
	command := args.Command[0]
	commandArgs := slices.Clone(args.Command[1:])
	if args.Shell {
		command = "/bin/sh"
		commandArgs = []string{"-c", strings.Join(args.Command, " ")}
	}

	timeout := options.Timeout
	if constraints.Timeout > 0 && constraints.Timeout < timeout {
		timeout = constraints.Timeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if !request.Deadline.IsZero() {
		deadlineCtx, deadlineCancel := context.WithDeadline(runCtx, request.Deadline)
		defer deadlineCancel()
		runCtx = deadlineCtx
	}
	maxOutput := options.MaxStdoutBytes
	if options.MaxStderrBytes > maxOutput {
		maxOutput = options.MaxStderrBytes
	}
	var spec *sandbox.Spec
	var runCmd func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
	if plan.unconfined {
		spec = &sandbox.Spec{
			WorkingDir: plan.workDir,
			AllowEnv:   unconfinedEnvironment(options.Environment, options.Vault),
			Limits: sandbox.Limits{
				Timeout:        timeout,
				MaxOutputBytes: maxOutput,
			},
		}
		runCmd = options.unconfinedRunner
		if runCmd == nil {
			runCmd = sandbox.RunUnconfined
		}
	} else {
		spec = &sandbox.Spec{
			Profile:            plan.profile,
			WorkingDir:         plan.workDir,
			WorkingDirReadOnly: plan.workingDirReadOnly,
			Subdir:             plan.subdir,
			ReadOnlyPaths:      plan.readOnlyPaths,
			ReadWritePaths:     plan.readWritePaths,
			AllowEnv:           environment,
			Limits: sandbox.Limits{
				Timeout:        timeout,
				MaxOutputBytes: maxOutput,
			},
		}
		runCmd = options.runner
		if runCmd == nil {
			runCmd = sandbox.Run
		}
	}
	effectScope := options.TaintTracker.BeginEffect(ctx, request.Tainted, request.TaintSource, request.SessionID)
	started := time.Now()
	sandboxResult, err := runCmd(runCtx, spec, command, commandArgs...)
	outputTainted := options.TaintTracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
	if err != nil {
		return toolbroker.ToolResult{}, wrapPreExecSandboxError(err)
	}
	stdout, outTrunc := capOutput(sandboxResult.Stdout, options.MaxStdoutBytes)
	stderr, errTrunc := capOutput(sandboxResult.Stderr, options.MaxStderrBytes)
	stdoutTruncated := sandboxResult.StdoutTruncated || outTrunc
	stderrTruncated := sandboxResult.StderrTruncated || errTrunc
	res := result{
		Stdout:          stdout,
		Stderr:          stderr,
		ExitCode:        sandboxResult.ExitCode,
		Duration:        time.Since(started).Milliseconds(),
		Terminated:      sandboxResult.Terminated,
		TimedOut:        sandboxResult.TimedOut,
		Truncated:       sandboxResult.Truncated || stdoutTruncated || stderrTruncated,
		StdoutTruncated: stdoutTruncated,
		StderrTruncated: stderrTruncated,
		OOMKilled:       sandboxResult.OOMKilled,
		PidsLimited:     sandboxResult.PidsLimited,
		DiskLimited:     sandboxResult.DiskLimited,
		FileLimited:     sandboxResult.FileLimited,
	}
	if sandboxResult.Signal > 0 {
		res.Signal = sandboxResult.Signal
		res.SignalName = signalName(sandboxResult.Signal)
	}
	class := toolbroker.ResultOK
	var errorCode, diagnostic string
	if sandboxResult.Terminated || sandboxResult.ExitCode != 0 || sandboxResult.Signal > 0 {
		var code ErrorCode
		var reason string
		class, code, reason = classifyExecFailure(&sandboxResult, res.SignalName, args.Shell)
		res.Reason = reason
		errorCode = string(code)
		diagnostic = reason
	}
	output, err := json.Marshal(res)
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("exec: encode result: %w", err)
	}
	return toolbroker.ToolResult{
		Class:            class,
		Output:           output,
		ErrorCode:        errorCode,
		Diagnostic:       diagnostic,
		Untrusted:        outputTainted,
		WorkspaceTainted: outputTainted,
	}, nil
}

func resolveExecWorkspacePlan(request *toolbroker.ToolRequest, args *arguments, unconfined bool, options *Options) (execWorkspacePlan, error) {
	if request != nil && request.Delegation != nil {
		if delegated := strings.TrimSpace(request.Delegation.WorkspaceRoot); delegated != "" && filepath.IsAbs(delegated) {
			effectiveWS := filepath.Clean(delegated)
			if unconfined {
				workDir, err := resolveUnconfinedWorkDir(effectiveWS, args.Cwd)
				if err != nil {
					return execWorkspacePlan{}, err
				}
				return execWorkspacePlan{workDir: workDir, unconfined: true}, nil
			}
			relCwd, err := toolbroker.RelativePathInFolder(effectiveWS, args.Cwd)
			if err != nil {
				return execWorkspacePlan{}, err
			}
			subdir, err := resolveSubdir(effectiveWS, relCwd)
			if err != nil {
				return execWorkspacePlan{}, err
			}
			rwPaths := []string{effectiveWS}
			if commonGitDir, ok := workspace.ResolveWorktreeCommonGitDir(effectiveWS); ok {
				rwPaths = append(rwPaths, commonGitDir)
			}
			return execWorkspacePlan{
				workDir:        effectiveWS,
				subdir:         subdir,
				profile:        sandbox.ProfileBase,
				readWritePaths: rwPaths,
			}, nil
		}
		if confined := strings.TrimSpace(request.Delegation.ConfinedWorkDir); confined != "" && filepath.IsAbs(confined) {
			selected, _, fErr := toolbroker.ResolveStationFolder(request, args.Folder, args.Cwd)
			if fErr != nil {
				return execWorkspacePlan{}, fErr
			}
			relCwd, err := toolbroker.RelativePathInFolder(selected.RootPath, args.Cwd)
			if err != nil {
				return execWorkspacePlan{}, err
			}
			subdir, err := resolveSubdir(selected.RootPath, relCwd)
			if err != nil {
				return execWorkspacePlan{}, err
			}
			return execWorkspacePlan{
				workDir:        selected.RootPath,
				subdir:         subdir,
				profile:        sandbox.ProfileBase,
				readWritePaths: []string{selected.RootPath},
			}, nil
		}
	}
	if request != nil && request.ExecutionTarget != nil {
		if request.ExecutionTarget.HasProject() && !request.ExecutionTarget.HasFolders() {
			return execWorkspacePlan{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project has no attached workspace folders"))
		}
		if request.ExecutionTarget.HasFolders() {
			selected, _, fErr := toolbroker.ResolveStationFolder(request, args.Folder, args.Cwd)
			if fErr != nil {
				var np *toolbroker.NotPerformedError
				if errors.As(fErr, &np) && np.Code == toolbroker.ErrorCodeProjectPathOutsideFolders && unconfined && strings.TrimSpace(args.Folder) == "" && filepath.IsAbs(strings.TrimSpace(args.Cwd)) {
					workDir, err := resolveUnconfinedWorkDir("", args.Cwd)
					if err != nil {
						return execWorkspacePlan{}, err
					}
					return execWorkspacePlan{workDir: workDir, unconfined: true}, nil
				}
				return execWorkspacePlan{}, fErr
			}
			if unconfined && !selected.ReadOnly {
				workDir, err := resolveUnconfinedWorkDir(selected.RootPath, args.Cwd)
				if err != nil {
					return execWorkspacePlan{}, err
				}
				return execWorkspacePlan{workDir: workDir, unconfined: true}, nil
			}
			relCwd, err := toolbroker.RelativePathInFolder(selected.RootPath, args.Cwd)
			if err != nil {
				return execWorkspacePlan{}, err
			}
			subdir, err := resolveSubdir(selected.RootPath, relCwd)
			if err != nil {
				return execWorkspacePlan{}, err
			}
			var roPaths, rwPaths []string
			for i := range request.ExecutionTarget.Folders {
				f := request.ExecutionTarget.Folders[i]
				if f.Location != turn.ExecutionTargetModeStation || strings.TrimSpace(f.RootPath) == "" {
					continue
				}
				if f.RootPath == selected.RootPath {
					continue
				}
				if f.ReadOnly {
					roPaths = append(roPaths, f.RootPath)
				} else {
					rwPaths = append(rwPaths, f.RootPath)
				}
			}
			if selected.ReadOnly && len(rwPaths) == 0 {
				return execWorkspacePlan{
					workDir:            selected.RootPath,
					subdir:             subdir,
					profile:            sandbox.ProfileReadOnly,
					workingDirReadOnly: true,
					readOnlyPaths:      roPaths,
				}, nil
			}
			if !selected.ReadOnly {
				rwPaths = append([]string{selected.RootPath}, rwPaths...)
			}
			return execWorkspacePlan{
				workDir:            selected.RootPath,
				subdir:             subdir,
				profile:            sandbox.ProfileBase,
				workingDirReadOnly: selected.ReadOnly,
				readOnlyPaths:      roPaths,
				readWritePaths:     rwPaths,
			}, nil
		}
	}
	if strings.TrimSpace(options.Workspace) != "" {
		effectiveWS := options.Workspace
		if unconfined {
			workDir, err := resolveUnconfinedWorkDir(effectiveWS, args.Cwd)
			if err != nil {
				return execWorkspacePlan{}, err
			}
			return execWorkspacePlan{workDir: workDir, unconfined: true}, nil
		}
		subdir, err := resolveSubdir(effectiveWS, args.Cwd)
		if err != nil {
			return execWorkspacePlan{}, err
		}
		return execWorkspacePlan{
			workDir:        effectiveWS,
			subdir:         subdir,
			profile:        sandbox.ProfileBase,
			readWritePaths: []string{effectiveWS},
		}, nil
	}
	if unconfined {
		baseDir := ""
		if strings.TrimSpace(args.Cwd) == "" {
			home, hErr := os.UserHomeDir()
			if hErr != nil || !filepath.IsAbs(home) {
				return execWorkspacePlan{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "exec requires an explicit absolute cwd or an attached project folder"))
			}
			baseDir = home
		}
		workDir, err := resolveUnconfinedWorkDir(baseDir, args.Cwd)
		if err != nil {
			return execWorkspacePlan{}, err
		}
		return execWorkspacePlan{workDir: workDir, unconfined: true}, nil
	}
	return execWorkspacePlan{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "exec requires a project with an attached folder"))
}

func runBackground(ctx context.Context, request *toolbroker.ToolRequest, args *arguments, plan *execWorkspacePlan, options *Options) (toolbroker.ToolResult, error) {
	if !options.Background.Enabled {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeExecBackgroundDisabled),
			toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "background exec is disabled in configuration"))
	}
	if options.Jobs == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeExecBackgroundDisabled),
			toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "background exec requires aura server"))
	}
	if request.PrincipalClass != principal.ClassOwner ||
		strings.TrimSpace(request.SessionID) == "" ||
		request.Origin == "" ||
		request.Origin == turn.OriginChild ||
		request.Origin == turn.OriginWorkflow ||
		request.Unattended {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeExecBackgroundDenied),
			toolbroker.Errorf(toolbroker.ResultPolicyDenied, "background exec is available only on attended owner turns"))
	}
	if request.WakeupDepth >= maxExecWakeupDepth {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeExecWakeupDepth),
			toolbroker.Errorf(toolbroker.ResultPolicyDenied, "background exec is not permitted at wakeup depth %d", request.WakeupDepth))
	}

	timeout := time.Duration(options.Background.DefaultDuration)
	if timeout <= 0 {
		timeout = time.Duration(DefaultBackgroundConfig().DefaultDuration)
	}
	maxDur := time.Duration(options.Background.MaxDuration)
	if maxDur <= 0 {
		maxDur = time.Duration(DefaultBackgroundConfig().MaxDuration)
	}
	if args.TimeoutSeconds != nil {
		timeout = time.Duration(*args.TimeoutSeconds) * time.Second
		if timeout > maxDur {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument),
				toolbroker.Errorf(toolbroker.ResultInvalidArgument, "timeout_seconds exceeds configured max_duration (%s)", maxDur))
		}
	}
	waitSec := 0
	if args.WaitSeconds != nil {
		waitSec = *args.WaitSeconds
	}

	ownerID := strings.TrimSpace(request.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}

	launchRes, err := options.Jobs.Launch(ctx, &LaunchJobRequest{
		IdempotencyKey:     request.IdempotencyKey,
		SessionID:          request.SessionID,
		TurnID:             request.TurnID,
		AgentID:            request.AgentID,
		OwnerID:            ownerID,
		Origin:             string(request.Origin),
		ReplyContextJSON:   request.ReplyContext,
		WakeupDepth:        request.WakeupDepth,
		Command:            args.Command,
		Shell:              args.Shell,
		Cwd:                args.Cwd,
		WorkDir:            plan.workDir,
		Subdir:             plan.subdir,
		Profile:            plan.profile,
		WorkingDirReadOnly: plan.workingDirReadOnly,
		ReadOnlyPaths:      plan.readOnlyPaths,
		ReadWritePaths:     plan.readWritePaths,
		Unconfined:         plan.unconfined,
		Timeout:            timeout,
		WaitSeconds:        waitSec,
		Tainted:            request.Tainted,
		TaintSource:        request.TaintSource,
	})
	if err != nil {
		return toolbroker.ToolResult{}, mapBackgroundLaunchErr(err)
	}

	j := launchRes.Job
	if !launchRes.FinishedInline {
		out, err := json.Marshal(backgroundRunningResult{
			JobID:           j.ID,
			State:           JobStateRunning,
			Background:      true,
			Cwd:             j.Cwd,
			TimeoutMS:       j.TimeoutMS,
			StartedAt:       j.StartedAt,
			Stdout:          j.StdoutTail,
			Stderr:          j.StderrTail,
			StdoutTruncated: j.StdoutTruncated,
			StderrTruncated: j.StderrTruncated,
			Tainted:         launchRes.LaunchTainted,
		})
		if err != nil {
			return toolbroker.ToolResult{}, fmt.Errorf("exec: encode background result: %w", err)
		}
		return toolbroker.ToolResult{
			Class:            toolbroker.ResultOK,
			Output:           out,
			Untrusted:        launchRes.LaunchTainted,
			WorkspaceTainted: launchRes.LaunchTainted,
		}, nil
	}

	exitCode := 0
	if j.ExitCode != nil {
		exitCode = *j.ExitCode
	}
	out, err := json.Marshal(backgroundFinishedResult{
		JobID:            j.ID,
		State:            j.State,
		Background:       true,
		ExitCode:         exitCode,
		Signal:           j.Signal,
		SignalName:       j.SignalName,
		Reason:           j.Reason,
		DurationMS:       j.DurationMS,
		Stdout:           j.StdoutTail,
		Stderr:           j.StderrTail,
		StdoutTruncated:  j.StdoutTruncated,
		StderrTruncated:  j.StderrTruncated,
		OOMKilled:        j.OOMKilled,
		PidsLimited:      j.PidsLimited,
		DiskLimited:      j.DiskLimited,
		FileLimited:      j.FileLimited,
		Tainted:          j.Tainted,
		WakeupSuppressed: launchRes.WakeupSuppressed,
	})
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("exec: encode background finished result: %w", err)
	}
	var class toolbroker.ResultClass
	switch j.State {
	case JobStateSucceeded:
		class = toolbroker.ResultOK
	case JobStateTimedOut:
		class = toolbroker.ResultDeadlineExceeded
	default:
		class = toolbroker.ResultExecutionFailed
	}
	return toolbroker.ToolResult{
		Class:            class,
		Output:           out,
		Untrusted:        j.Tainted,
		WorkspaceTainted: j.Tainted,
	}, nil
}

func mapBackgroundLaunchErr(err error) error {
	switch {
	case fault.HasCode(err, sandbox.ErrorCodeSandboxUnavailable):
		return toolbroker.NotPerformed(string(sandbox.ErrorCodeSandboxUnavailable),
			toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "%v", err))
	case fault.HasCode(err, ErrorCodeExecConcurrencyLimit):
		return toolbroker.NotPerformed(string(ErrorCodeExecConcurrencyLimit),
			toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%v", err))
	case fault.HasCode(err, ErrorCodeExecJobUnavailable):
		return toolbroker.NotPerformed(string(ErrorCodeExecJobUnavailable),
			toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "%v", err))
	default:
		code, _ := fault.InnerCodeString(err)
		if code == "" {
			code = string(ErrorCodeExecJobStorageFailed)
		}
		return toolbroker.NotPerformed(code, err)
	}
}

func allowUnconfined(ctx context.Context, fn UnconfinedFunc, request *toolbroker.ToolRequest) bool {
	if fn == nil || request == nil {
		return false
	}
	if !security.OwnerEligible(request.PrincipalClass, request.Origin) {
		return false
	}
	return fn(ctx, request.PrincipalClass, request.Origin)
}

func resolveUnconfinedWorkDir(wsRoot, cwd string) (string, error) {
	if cwd == "" {
		return wsRoot, nil
	}
	if strings.ContainsRune(cwd, 0) {
		return "", toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cwd must not contain NUL bytes"))
	}
	var target string
	if filepath.IsAbs(cwd) {
		target = filepath.Clean(cwd)
	} else {
		target = filepath.Clean(filepath.Join(wsRoot, filepath.FromSlash(cwd)))
	}
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return "", toolbroker.NotPerformed(string(ErrorCodeCwdNotFound), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cwd does not name an existing directory"))
		}
		return "", toolbroker.NotPerformed(string(ErrorCodeCwdOutsideWorkspace), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cwd is not accessible"))
	}
	if !info.IsDir() {
		return "", toolbroker.NotPerformed(string(ErrorCodeCwdNotFound), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cwd does not name a directory"))
	}
	return target, nil
}

func unconfinedEnvironment(explicit []string, vault *secret.Vault) []string {
	env := make([]string, 0, len(explicit)+32)
	seen := make(map[string]int)
	add := func(entry string) {
		key, val, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return
		}
		if strings.HasPrefix(strings.ToUpper(key), "AURA_") {
			return
		}
		if vault != nil && val != "" && vault.Contains(val) {
			return
		}
		if idx, exists := seen[key]; exists {
			env[idx] = entry
			return
		}
		seen[key] = len(env)
		env = append(env, entry)
	}
	for _, entry := range os.Environ() {
		add(entry)
	}
	for _, entry := range explicit {
		add(entry)
	}
	if _, ok := seen["PATH"]; !ok {
		env = append(env, "PATH=/usr/bin:/bin")
	}
	if _, ok := seen["GIT_OPTIONAL_LOCKS"]; !ok {
		env = append(env, "GIT_OPTIONAL_LOCKS=0")
	}
	return env
}

func resolveSubdir(wsRoot, cwd string) (string, error) {
	if cwd == "" {
		return "", nil
	}
	if err := workspace.ValidateRelative(cwd); err != nil {
		var coded *fault.Error[workspace.ErrorCode]
		if errors.As(err, &coded) {
			return "", toolbroker.NotPerformed(string(ErrorCodeCwdOutsideWorkspace), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", coded.Detail))
		}
		return "", toolbroker.NotPerformed(string(ErrorCodeCwdOutsideWorkspace), err)
	}
	clean := filepath.ToSlash(filepath.Clean(cwd))
	if clean == "." {
		return "", nil
	}
	dir, err := workspace.OpenDir(wsRoot, clean)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return "", toolbroker.NotPerformed(string(ErrorCodeCwdOutsideWorkspace), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cwd is outside the workspace or uses a symlink"))
		}
		if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
			return "", toolbroker.NotPerformed(string(ErrorCodeCwdUnavailable), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "workspace cwd confinement requires Linux"))
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return "", toolbroker.NotPerformed(string(ErrorCodeCwdNotFound), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cwd does not name an existing workspace directory"))
		}
		return "", toolbroker.NotPerformed(string(ErrorCodeCwdOutsideWorkspace), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cwd is not accessible"))
	}
	_ = dir.Close()
	return clean, nil
}

func wrapPreExecSandboxError(err error) error {
	code, ok := fault.CodeOf[sandbox.ErrorCode](err)
	if !ok {
		return err
	}
	switch code {
	case sandbox.ErrorCodeSandboxInitFailed, sandbox.ErrorCodeSandboxUnavailable, sandbox.ErrorCodeInvalidArgument, sandbox.ErrorCodeSandboxPathDenied:
		return toolbroker.NotPerformed(string(code), err)
	default:
		return err
	}
}

func classifyExecFailure(r *sandbox.Result, sigName string, shell bool) (toolbroker.ResultClass, ErrorCode, string) {
	switch {
	case r.OOMKilled:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecOOMKilled, "killed by cgroup OOM killer (memory limit exceeded)"
	case r.DiskLimited:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecDiskLimited, "killed after exceeding workspace disk limit"
	case r.FileLimited || isFileSizeSignal(r.Signal):
		return toolbroker.ResultExecutionFailed, ErrorCodeExecFileLimited, "killed after exceeding file size limit"
	case r.PidsLimited:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecPidsLimited, "failed after exceeding process limit (cgroup pids.max)"
	case r.TimedOut:
		return toolbroker.ResultDeadlineExceeded, ErrorCodeExecTimedOut, "killed after exceeding execution timeout"
	case isSeccompExit(r) && shell:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecSeccompDenied, "killed by sandbox seccomp policy (shell subshells are blocked; pass direct argv command without shell: true)"
	case isSeccompSignal(r.Signal):
		return toolbroker.ResultExecutionFailed, ErrorCodeExecSeccompDenied, "killed by sandbox seccomp policy (disallowed syscall)"
	case isSeccompExit(r):
		return toolbroker.ResultExecutionFailed, ErrorCodeExecSeccompDenied, fmt.Sprintf("killed by sandbox seccomp policy (child process killed by SIGSYS / exit %d; pass direct argv command without subshells)", r.ExitCode)
	case isCPULimitSignal(r.Signal):
		return toolbroker.ResultExecutionFailed, ErrorCodeExecCPULimited, "killed after exceeding CPU time limit"
	case syscall.Signal(r.Signal) == syscall.SIGKILL && r.Terminated:
		return toolbroker.ResultDeadlineExceeded, ErrorCodeExecTerminated, "killed after exceeding execution limit"
	case syscall.Signal(r.Signal) == syscall.SIGKILL:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecSignalKilled, "killed by SIGKILL (memory or process limit)"
	case r.Signal > 0:
		return toolbroker.ResultExecutionFailed, ErrorCode("exec_signal_" + strings.ToLower(sigName)), "killed by signal " + sigName
	case r.Terminated:
		return toolbroker.ResultDeadlineExceeded, ErrorCodeExecTerminated, "terminated before completion"
	case r.ExitCode == 127:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecCommandNotFound, "command not found (exit code 127)"
	case r.ExitCode == 126:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecNotExecutable, "command could not be executed (exit code 126)"
	case r.ExitCode < 0:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecAbnormalExit, fmt.Sprintf("command exited abnormally (exit code %d)", r.ExitCode)
	default:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecNonZeroExit, fmt.Sprintf("command exited with status %d", r.ExitCode)
	}
}

func hasEnvironmentKey(entries []string, key string) bool {
	prefix := key + "="
	for _, entry := range entries {
		if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

func capOutput(value string, limit int64) (string, bool) {
	if limit <= 0 || int64(len(value)) <= limit {
		return value, false
	}
	end := int(limit)
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end], true
}

func remoteCommand(command string) bool {
	base := filepath.Base(command)
	switch base {
	case "ssh", "scp", "sftp", "rsh", "telnet", "nc", "netcat":
		return true
	default:
		return false
	}
}

func remoteCommandLine(command []string) bool {
	for _, token := range strings.Fields(strings.Join(command, " ")) {
		if remoteCommand(token) {
			return true
		}
	}
	return false
}

func validEnvironmentEntry(entry string) bool {
	key, _, ok := strings.Cut(entry, "=")
	if !ok || key == "" {
		return false
	}
	for i, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}
