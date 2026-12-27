package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	defaultScriptTimeout        = 30 * time.Second
	defaultScriptMaxStdoutBytes = 64 << 10
	defaultScriptMaxStderrBytes = 64 << 10
	defaultScriptMemoryBytes    = 512 << 20
	defaultScriptMaxProcesses   = 64
	defaultScriptFileBytes      = 64 << 20
	defaultScriptMaxOpenFiles   = 256
	defaultScriptRunDirBytes    = 1 << 30
	defaultScriptPath           = "/usr/bin:/bin"
)

type ScriptRunnerConfig struct {
	Workspace      string
	StagingDir     string
	Timeout        time.Duration
	MaxStdoutBytes int64
	MaxStderrBytes int64
	Path           string
	TaintTracker   *workspace.Tracker
	runner         func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

type scriptExecutionMeta struct {
	SessionID           string
	Tainted             bool
	TaintSource         string
	AcceptedTaintSource string
	Cwd                 string
	Stdin               string
	Deadline            time.Time
	Constraints         approval.Constraints
	ExecutionTarget     *turn.ExecutionTarget
	Delegation          *turn.DelegationContext
}

type scriptOutputPayload struct {
	SkillID         string `json:"skill_id"`
	Script          string `json:"script"`
	Interpreter     string `json:"interpreter"`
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

type sandboxScriptBroker struct {
	cfg ScriptRunnerConfig
}

func newSandboxScriptBroker(cfg *ScriptRunnerConfig) (*sandboxScriptBroker, error) {
	if cfg == nil {
		return nil, errNilArgument("script runner config")
	}
	copied := *cfg
	if copied.Workspace != "" && !filepath.IsAbs(copied.Workspace) {
		return nil, Errorf(ErrorCodeInvalidArgument, "script runner workspace must be absolute")
	}
	if !filepath.IsAbs(copied.StagingDir) || filepath.Clean(copied.StagingDir) != copied.StagingDir {
		return nil, Errorf(ErrorCodeInvalidArgument, "script runner staging dir must be absolute and clean")
	}
	if copied.Timeout <= 0 {
		copied.Timeout = defaultScriptTimeout
	}
	if copied.MaxStdoutBytes <= 0 {
		copied.MaxStdoutBytes = defaultScriptMaxStdoutBytes
	}
	if copied.MaxStderrBytes <= 0 {
		copied.MaxStderrBytes = defaultScriptMaxStderrBytes
	}
	copied.Path = sanitizeScriptPath(copied.Path)
	return &sandboxScriptBroker{cfg: copied}, nil
}

func (b *sandboxScriptBroker) RunScriptTool(ctx context.Context, call *ScriptCall) (ScriptResult, error) {
	if ctx == nil {
		return ScriptResult{}, errNilArgument("ctx")
	}
	if call == nil {
		return ScriptResult{}, errNilArgument("call")
	}
	meta, ok := call.Approval.(*scriptExecutionMeta)
	if !ok || meta == nil {
		return ScriptResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "skill script execution metadata is required"))
	}
	content, err := os.ReadFile(call.Script)
	if err != nil {
		return ScriptResult{}, codedError(ErrorCodeSkillUnavailable, "read staged script", err)
	}
	interpreter, cmd, argv, err := resolveScriptCommand(call.RelPath, content, call.Script, call.Args)
	if err != nil {
		return ScriptResult{}, err
	}
	effectiveWS := b.cfg.Workspace
	workingDirRO := false
	extraRO := make([]string, 0)
	extraRW := make([]string, 0)
	switch {
	case meta.Delegation != nil && strings.TrimSpace(meta.Delegation.WorkspaceRoot) != "":
		effectiveWS = filepath.Clean(strings.TrimSpace(meta.Delegation.WorkspaceRoot))
	case meta.Delegation != nil && strings.TrimSpace(meta.Delegation.ConfinedWorkDir) != "":
		tmpReq := &toolbroker.ToolRequest{Delegation: meta.Delegation}
		selected, _, fErr := toolbroker.ResolveStationFolder(tmpReq, "", meta.Cwd)
		if fErr != nil {
			return ScriptResult{}, fErr
		}
		effectiveWS = selected.RootPath
	case meta.ExecutionTarget != nil:
		if meta.ExecutionTarget.HasProject() && !meta.ExecutionTarget.HasFolders() {
			return ScriptResult{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project has no attached workspace folders"))
		}
		if meta.ExecutionTarget.HasFolders() {
			tmpReq := &toolbroker.ToolRequest{ExecutionTarget: meta.ExecutionTarget}
			selected, _, fErr := toolbroker.ResolveStationFolder(tmpReq, "", meta.Cwd)
			if fErr != nil {
				return ScriptResult{}, fErr
			}
			effectiveWS = selected.RootPath
			workingDirRO = selected.ReadOnly
			for i := range meta.ExecutionTarget.Folders {
				f := meta.ExecutionTarget.Folders[i]
				if f.Location != turn.ExecutionTargetModeStation || f.RootPath == effectiveWS || strings.TrimSpace(f.RootPath) == "" {
					continue
				}
				if f.ReadOnly {
					extraRO = append(extraRO, f.RootPath)
				} else {
					extraRW = append(extraRW, f.RootPath)
				}
			}
		}
	}
	if strings.TrimSpace(effectiveWS) == "" {
		return ScriptResult{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "skill scripts require a project with an attached folder"))
	}
	relCwd, rErr := toolbroker.RelativePathInFolder(effectiveWS, meta.Cwd)
	if rErr != nil {
		return ScriptResult{}, rErr
	}
	subdir, err := resolveScriptSubdir(effectiveWS, relCwd)
	if err != nil {
		return ScriptResult{}, err
	}
	timeout := b.cfg.Timeout
	if meta.Constraints.Timeout > 0 && meta.Constraints.Timeout < timeout {
		timeout = meta.Constraints.Timeout
	}
	if !meta.Deadline.IsZero() {
		remaining := time.Until(meta.Deadline)
		if remaining <= 0 {
			return ScriptResult{}, toolbroker.NotPerformed("deadline_exceeded", context.DeadlineExceeded)
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	maxOutput := max(b.cfg.MaxStdoutBytes, b.cfg.MaxStderrBytes)
	readOnly := make([]string, 0, 6+len(extraRO))
	if call.RunDir != "" {
		readOnly = append(readOnly, call.RunDir)
	}
	readOnly = append(readOnly, existingRuntimeRoots()...)
	readOnly = append(readOnly, extraRO...)
	rwPaths := make([]string, 0, 1+len(extraRW))
	if !workingDirRO {
		rwPaths = append(rwPaths, effectiveWS)
	}
	rwPaths = append(rwPaths, extraRW...)
	spec := &sandbox.Spec{
		Profile:            sandbox.ProfileInterpreter,
		WorkingDir:         effectiveWS,
		WorkingDirReadOnly: workingDirRO,
		Subdir:             subdir,
		ReadOnlyPaths:      readOnly,
		ReadWritePaths:     rwPaths,
		AllowNetwork:       false,
		AllowEnv: []string{
			"PATH=" + b.cfg.Path,
			"GIT_OPTIONAL_LOCKS=0",
			"AURA_SKILL_ID=" + call.SkillID,
			"AURA_SKILL_SCRIPT=" + call.RelPath,
		},
		Stdin: []byte(meta.Stdin),
		Limits: sandbox.Limits{
			Timeout:         timeout,
			CPUTime:         max(time.Second, timeout),
			MemoryBytes:     defaultScriptMemoryBytes,
			MaxProcesses:    defaultScriptMaxProcesses,
			NoProcessRlimit: true,
			FileBytes:       defaultScriptFileBytes,
			MaxOpenFiles:    defaultScriptMaxOpenFiles,
			MaxOutputBytes:  maxOutput,
			RunDirBytes:     defaultScriptRunDirBytes,
			MaxCoreSize:     0,
		},
	}

	effectiveTainted := meta.Tainted || meta.AcceptedTaintSource != ""
	effectiveSource := meta.TaintSource
	if effectiveSource == "" {
		effectiveSource = meta.AcceptedTaintSource
	}

	runCmd := b.cfg.runner
	if runCmd == nil {
		runCmd = sandbox.Run
	}
	effectScope := b.cfg.TaintTracker.BeginEffect(ctx, effectiveTainted, effectiveSource, meta.SessionID)
	started := time.Now()
	sandboxResult, err := runCmd(runCtx, spec, cmd, argv...)
	outputTainted := b.cfg.TaintTracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
	if err != nil {
		return ScriptResult{}, mapSandboxScriptError(err)
	}

	stdout, outTrunc := trimScriptOutput(sandboxResult.Stdout, b.cfg.MaxStdoutBytes)
	stderr, errTrunc := trimScriptOutput(sandboxResult.Stderr, b.cfg.MaxStderrBytes)
	stdoutTruncated := sandboxResult.StdoutTruncated || outTrunc
	stderrTruncated := sandboxResult.StderrTruncated || errTrunc
	payload := scriptOutputPayload{
		SkillID:         call.SkillID,
		Script:          call.RelPath,
		Interpreter:     interpreter,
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
		payload.Signal = sandboxResult.Signal
		payload.SignalName = scriptSignalName(sandboxResult.Signal)
	}
	class, reason := classifyScriptOutcome(&sandboxResult, payload.SignalName)
	payload.Reason = reason

	encoded, err := json.Marshal(payload)
	if err != nil {
		return ScriptResult{}, fmt.Errorf("skills: encode script output: %w", err)
	}
	return ScriptResult{
		Output:           encoded,
		Truncated:        payload.Truncated,
		Class:            string(class),
		WorkspaceTainted: outputTainted,
		Diagnostic:       reason,
	}, nil
}

func resolveScriptCommand(relPath string, content []byte, stagedPath string, args []string) (interpreter, command string, argv []string, err error) {
	if !filepath.IsAbs(stagedPath) {
		return "", "", nil, Errorf(ErrorCodeSkillInvalid, "staged script path must be absolute")
	}
	interpreter = classifyScriptInterpreter(relPath, content)
	switch interpreter {
	case "sh":
		return interpreter, "/bin/sh", append([]string{stagedPath}, args...), nil
	case "bash":
		return interpreter, "bash", append([]string{stagedPath}, args...), nil
	case "python3":
		argv = make([]string, 0, len(args)+2)
		argv = append(argv, "-I", stagedPath)
		argv = append(argv, args...)
		return interpreter, "python3", argv, nil
	case "node":
		return interpreter, "node", append([]string{stagedPath}, args...), nil
	default:
		return "", "", nil, Errorf(ErrorCodeSkillInvalid, "script interpreter is not allowed")
	}
}

func resolveScriptSubdir(wsRoot, cwd string) (string, error) {
	if cwd == "" {
		return "", nil
	}
	if err := workspace.ValidateRelative(cwd); err != nil {
		var coded *fault.Error[workspace.ErrorCode]
		if errors.As(err, &coded) {
			return "", toolbroker.NotPerformed("cwd_outside_workspace", toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", coded.Detail))
		}
		return "", toolbroker.NotPerformed("cwd_outside_workspace", err)
	}
	clean := filepath.ToSlash(filepath.Clean(cwd))
	if clean == "." {
		return "", nil
	}
	dir, err := workspace.OpenDir(wsRoot, clean)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return "", toolbroker.NotPerformed("cwd_outside_workspace", toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cwd is outside the workspace or uses a symlink"))
		}
		if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
			return "", toolbroker.NotPerformed("sandbox_unavailable", toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "workspace cwd confinement requires Linux"))
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return "", toolbroker.NotPerformed("cwd_not_found", toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cwd does not name an existing workspace directory"))
		}
		return "", toolbroker.NotPerformed("cwd_outside_workspace", toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cwd is not accessible"))
	}
	_ = dir.Close()
	return clean, nil
}

func mapSandboxScriptError(err error) error {
	code, ok := fault.CodeOf[sandbox.ErrorCode](err)
	if !ok {
		return err
	}
	switch code {
	case sandbox.ErrorCodeSandboxUnavailable:
		return toolbroker.NotPerformed(string(code), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "skill script execution requires Linux sandbox confinement"))
	case sandbox.ErrorCodeSandboxInitFailed, sandbox.ErrorCodeInvalidArgument, sandbox.ErrorCodeSandboxPathDenied:
		return toolbroker.NotPerformed(string(code), err)
	default:
		return err
	}
}

func classifyScriptOutcome(r *sandbox.Result, sigName string) (class toolbroker.ResultClass, reason string) {
	if !r.TimedOut && !r.OOMKilled && !r.PidsLimited && !r.DiskLimited && !r.FileLimited && !r.Terminated && r.ExitCode == 0 && r.Signal == 0 {
		return toolbroker.ResultOK, ""
	}
	switch {
	case r.TimedOut:
		return toolbroker.ResultDeadlineExceeded, "killed after exceeding execution timeout"
	case r.OOMKilled:
		return toolbroker.ResultExecutionFailed, "killed by cgroup OOM killer (memory limit exceeded)"
	case r.DiskLimited:
		return toolbroker.ResultExecutionFailed, "killed after exceeding workspace disk limit"
	case r.FileLimited || isScriptFileSizeSignal(r.Signal):
		return toolbroker.ResultExecutionFailed, "killed after exceeding file size limit"
	case r.PidsLimited:
		return toolbroker.ResultExecutionFailed, "failed after exceeding process limit (cgroup pids.max)"
	case isScriptSeccompSignal(r.Signal):
		return toolbroker.ResultExecutionFailed, "killed by sandbox seccomp policy (disallowed syscall)"
	case isScriptCPULimitSignal(r.Signal):
		return toolbroker.ResultExecutionFailed, "killed after exceeding CPU time limit"
	case r.Signal > 0:
		return toolbroker.ResultExecutionFailed, "killed by signal " + sigName
	case r.Terminated:
		return toolbroker.ResultExecutionFailed, "terminated before completion"
	default:
		return toolbroker.ResultExecutionFailed, fmt.Sprintf("script exited with status %d", r.ExitCode)
	}
}

func sanitizeScriptPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 4096 {
		return defaultScriptPath
	}
	for i := range len(trimmed) {
		if trimmed[i] < 0x20 || trimmed[i] > 0x7e {
			return defaultScriptPath
		}
	}
	return trimmed
}

func existingRuntimeRoots() []string {
	candidates := []string{"/usr", "/bin", "/lib", "/lib64", "/sbin"}
	roots := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		info, err := os.Stat(dir)
		if err == nil && info.IsDir() {
			roots = append(roots, dir)
		}
	}
	return roots
}

func trimScriptOutput(value string, limit int64) (string, bool) {
	if limit <= 0 || int64(len(value)) <= limit {
		return value, false
	}
	end := int(limit)
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end], true
}
