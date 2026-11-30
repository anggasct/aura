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
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code"`
	Signal     int    `json:"signal,omitempty"`
	SignalName string `json:"signal_name,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Duration   int64  `json:"duration_ms"`
	Terminated bool   `json:"terminated"`
	Truncated  bool   `json:"truncated"`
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
		return toolbroker.ToolResult{}, errors.New("exec: request must not be nil")
	}
	if request.ToolName != "exec" || request.ToolVersion != "v1" {
		return toolbroker.ToolResult{}, errors.New("exec: unsupported tool request")
	}
	var args arguments
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("exec: decode arguments: %w", err)
	}
	if len(args.Command) == 0 || strings.TrimSpace(args.Command[0]) == "" {
		return toolbroker.ToolResult{}, errors.New("exec: command must not be empty")
	}
	if remoteCommandLine(args.Command) {
		return toolbroker.ToolResult{}, errors.New("exec: remote command execution is not allowed")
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
		return toolbroker.ToolResult{}, err
	}
	res := result{
		Stdout:     capOutput(sandboxResult.Stdout, options.MaxStdoutBytes),
		Stderr:     capOutput(sandboxResult.Stderr, options.MaxStderrBytes),
		ExitCode:   sandboxResult.ExitCode,
		Duration:   time.Since(started).Milliseconds(),
		Terminated: sandboxResult.Terminated,
		Truncated:  sandboxResult.Truncated,
	}
	if sandboxResult.Signal > 0 {
		res.Signal = sandboxResult.Signal
		res.SignalName = signalName(sandboxResult.Signal)
		res.Reason = signalReason(sandboxResult.Signal, res.SignalName, sandboxResult.Terminated)
	}
	output, err := json.Marshal(res)
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("exec: encode result: %w", err)
	}
	class := toolbroker.ResultOK
	if sandboxResult.Terminated {
		class = toolbroker.ResultDeadlineExceeded
	} else if sandboxResult.ExitCode != 0 {
		class = toolbroker.ResultExecutionFailed
	}
	return toolbroker.ToolResult{
		Class:            class,
		Output:           output,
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
			return "", toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", coded.Detail)
		}
		return "", err
	}
	clean := filepath.ToSlash(filepath.Clean(cwd))
	if clean == "." {
		return "", nil
	}
	dir, err := workspace.OpenDir(wsRoot, clean)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return "", toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cwd is outside the workspace or uses a symlink")
		}
		if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
			return "", toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "workspace cwd confinement requires Linux")
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return "", toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cwd does not name an existing workspace directory")
		}
		return "", toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cwd is not accessible")
	}
	_ = dir.Close()
	return clean, nil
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

func capOutput(value string, limit int64) string {
	if limit <= 0 || int64(len(value)) <= limit {
		return value
	}
	return value[:int(limit)]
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

func signalReason(sig int, name string, terminated bool) string {
	switch syscall.Signal(sig) {
	case syscall.SIGSYS:
		return "killed by sandbox seccomp policy (disallowed syscall)"
	case syscall.SIGKILL:
		if terminated {
			return "killed after exceeding execution limit"
		}
		return "killed by SIGKILL (memory or process limit)"
	case syscall.SIGXCPU:
		return "killed after exceeding CPU time limit"
	case syscall.SIGXFSZ:
		return "killed after exceeding file size limit"
	default:
		return "killed by signal " + name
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
