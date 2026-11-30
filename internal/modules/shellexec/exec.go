package shellexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type Options struct {
	Workspace      string
	Timeout        time.Duration
	MaxStdoutBytes int64
	MaxStderrBytes int64
	Environment    []string
	TaintTracker   *workspace.Tracker
	runner         func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

type arguments struct {
	Command []string `json:"command"`
	Shell   bool     `json:"shell"`
	Cwd     string   `json:"cwd,omitempty"`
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

func NewAdapter(options *Options) (toolbroker.Adapter, error) {
	if options == nil {
		return nil, errors.New("exec: options must not be nil")
	}
	opts := *options
	if !filepath.IsAbs(opts.Workspace) {
		return nil, errors.New("exec: workspace must be an absolute path")
	}
	if opts.Timeout <= 0 {
		return nil, errors.New("exec: timeout must be positive")
	}
	if opts.MaxStdoutBytes <= 0 || opts.MaxStderrBytes <= 0 {
		return nil, errors.New("exec: output limits must be positive")
	}
	environment := slices.Clone(opts.Environment)
	if len(environment) == 0 {
		path := os.Getenv("PATH")
		if path == "" {
			path = "/usr/bin:/bin"
		}
		environment = []string{"PATH=" + path}
	}
	for _, entry := range environment {
		if !validEnvironmentEntry(entry) {
			return nil, errors.New("exec: invalid environment entry")
		}
	}
	if !hasEnvironmentKey(environment, "GIT_OPTIONAL_LOCKS") {
		environment = append(environment, "GIT_OPTIONAL_LOCKS=0")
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
	if remoteCommandLine(args.Command) {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeRemoteCommandDenied), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "exec: remote command execution is not allowed"))
	}
	subdir, err := resolveSubdir(options.Workspace, args.Cwd)
	if err != nil {
		return toolbroker.ToolResult{}, err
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
	spec := &sandbox.Spec{
		WorkingDir:     options.Workspace,
		Subdir:         subdir,
		ReadWritePaths: []string{options.Workspace},
		AllowEnv:       environment,
		Limits: sandbox.Limits{
			Timeout:        timeout,
			MaxOutputBytes: maxOutput,
		},
	}
	runCmd := options.runner
	if runCmd == nil {
		runCmd = sandbox.Run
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
		class, code, reason = classifyExecFailure(&sandboxResult, res.SignalName)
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

func classifyExecFailure(r *sandbox.Result, sigName string) (toolbroker.ResultClass, ErrorCode, string) {
	switch {
	case r.OOMKilled:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecOOMKilled, "killed by cgroup OOM killer (memory limit exceeded)"
	case r.DiskLimited:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecDiskLimited, "killed after exceeding workspace disk limit"
	case r.FileLimited || syscall.Signal(r.Signal) == syscall.SIGXFSZ:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecFileLimited, "killed after exceeding file size limit"
	case r.PidsLimited:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecPidsLimited, "failed after exceeding process limit (cgroup pids.max)"
	case r.TimedOut:
		return toolbroker.ResultDeadlineExceeded, ErrorCodeExecTimedOut, "killed after exceeding execution timeout"
	case syscall.Signal(r.Signal) == syscall.SIGSYS:
		return toolbroker.ResultExecutionFailed, ErrorCodeExecSeccompDenied, "killed by sandbox seccomp policy (disallowed syscall)"
	case syscall.Signal(r.Signal) == syscall.SIGXCPU:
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

func signalName(sig int) string {
	switch syscall.Signal(sig) {
	case syscall.SIGABRT:
		return "SIGABRT"
	case syscall.SIGALRM:
		return "SIGALRM"
	case syscall.SIGBUS:
		return "SIGBUS"
	case syscall.SIGFPE:
		return "SIGFPE"
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGILL:
		return "SIGILL"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGPIPE:
		return "SIGPIPE"
	case syscall.SIGQUIT:
		return "SIGQUIT"
	case syscall.SIGSEGV:
		return "SIGSEGV"
	case syscall.SIGSYS:
		return "SIGSYS"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGXCPU:
		return "SIGXCPU"
	case syscall.SIGXFSZ:
		return "SIGXFSZ"
	default:
		return "SIG" + strconv.Itoa(sig)
	}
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
