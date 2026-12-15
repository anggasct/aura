package codemode

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

//go:embed harness.py
var embeddedHarness []byte

const (
	bridgeStopGrace      = 2 * time.Second
	sandboxFileBytes     = 8 << 20
	sandboxMaxOpenFiles  = 128
	sandboxStderrBytes   = 16 << 10
	sandboxRunDirBytes   = 16 << 20
	defaultSanitizedPath = "/usr/bin:/bin"
)

type bridgeHandle interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Done() <-chan struct{}
	Wait() sandbox.Result
	Stop(ctx context.Context, grace time.Duration) sandbox.Result
}

type bridgeStarter func(ctx context.Context, spec *sandbox.Spec, opts sandbox.BridgeOptions, command string, args ...string) (bridgeHandle, error)

type defaultPythonResolver struct{}

func (defaultPythonResolver) ResolvePython() (binary string, extraReadOnlyPaths []string, err error) {
	bin, lookErr := exec.LookPath("python3")
	if lookErr != nil {
		return "", nil, Wrap(ErrorCodeUnavailable, "python3 is not available", lookErr)
	}
	return bin, nil, nil
}

type RunnerDeps struct {
	Config           *Config
	Broker           Broker
	ToolResolver     ToolResolver
	HostCapabilities []string
	PythonResolver   PythonResolver
	RunRoot          string
	Path             string
	Vault            *secret.Vault
	Observer         Observer
	Logger           *slog.Logger
	startBridge      bridgeStarter
}

type Runner struct {
	cfg            *Config
	broker         Broker
	resolver       ToolResolver
	caps           []string
	pythonResolver PythonResolver
	runRoot        string
	pathEnv        string
	vault          *secret.Vault
	observer       Observer
	logger         *slog.Logger
	sem            chan struct{}
	startBridge    bridgeStarter
}

func NewRunner(deps *RunnerDeps) (*Runner, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "code mode runner deps must not be nil")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	pyResolver := deps.PythonResolver
	if pyResolver == nil {
		pyResolver = defaultPythonResolver{}
	}
	pathEnv := strings.TrimSpace(deps.Path)
	if pathEnv == "" {
		pathEnv = defaultSanitizedPath
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	starter := deps.startBridge
	if starter == nil {
		starter = func(ctx context.Context, spec *sandbox.Spec, opts sandbox.BridgeOptions, command string, args ...string) (bridgeHandle, error) {
			return sandbox.StartBridge(ctx, spec, opts, command, args...)
		}
	}
	maxConcurrent := max(cfg.MaxConcurrentRuns, 1)
	return &Runner{
		cfg:            cfg,
		broker:         deps.Broker,
		resolver:       deps.ToolResolver,
		caps:           deps.HostCapabilities,
		pythonResolver: pyResolver,
		runRoot:        deps.RunRoot,
		pathEnv:        pathEnv,
		vault:          deps.Vault,
		observer:       deps.Observer,
		logger:         logger,
		sem:            make(chan struct{}, maxConcurrent),
		startBridge:    starter,
	}, nil
}

type RunOutput struct {
	OK               bool             `json:"ok"`
	Result           any              `json:"result,omitempty"`
	Logs             string           `json:"logs,omitempty"`
	LogsTruncated    bool             `json:"logs_truncated,omitempty"`
	Tainted          bool             `json:"tainted"`
	WorkspaceTainted bool             `json:"workspace_tainted,omitempty"`
	CallsMade        int              `json:"calls_made"`
	CallsFailed      int              `json:"calls_failed,omitempty"`
	DurationMS       int64            `json:"duration_ms"`
	ToolTrace        []toolTraceEntry `json:"tool_trace,omitempty"`
	ErrorCode        ErrorCode        `json:"error_code,omitempty"`
	Error            string           `json:"error,omitempty"`
}

const (
	sealedDirMode   os.FileMode = 0o500
	writableDirMode os.FileMode = 0o700
)

func (r *Runner) Run(ctx context.Context, outerReq *toolbroker.ToolRequest, script string, timeout time.Duration) (toolbroker.ToolResult, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultDeadlineExceeded, "code_mode_run cancelled before acquiring concurrency slot")
	}
	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	case <-ctx.Done():
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultDeadlineExceeded, "code_mode_run cancelled while waiting for concurrency slot")
	}

	pyBin, extraRO, err := r.pythonResolver.ResolvePython()
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeUnavailable), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "python3 runtime is unavailable"))
	}

	runDir, roDir, scratchDir, harnessPath, err := stageRunDir(r.runRoot, script)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeSandboxFailed), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "stage code mode run directory"))
	}
	defer func() {
		cleanupRunDir(runDir)
	}()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	runDeadline, _ := runCtx.Deadline()

	roPaths := make([]string, 0, 1+len(extraRO)+5)
	roPaths = append(roPaths, roDir)
	roPaths = append(roPaths, extraRO...)
	roPaths = append(roPaths, existingRuntimeRoots()...)

	spec := &sandbox.Spec{
		Profile:        sandbox.ProfileInterpreter,
		WorkingDir:     scratchDir,
		ReadOnlyPaths:  roPaths,
		ReadWritePaths: nil,
		AllowNetwork:   false,
		AllowEnv: []string{
			"PATH=" + r.pathEnv,
			"HOME=" + scratchDir,
			"TMPDIR=" + scratchDir,
		},
		Limits: sandbox.Limits{
			MemoryBytes:     r.cfg.MemoryBytes,
			CPUTime:         max(time.Second, timeout),
			MaxOutputBytes:  sandboxStderrBytes,
			MaxOpenFiles:    sandboxMaxOpenFiles,
			MaxProcesses:    r.cfg.MaxProcesses,
			MaxCoreSize:     0,
			FileBytes:       sandboxFileBytes,
			Timeout:         timeout,
			NoProcessRlimit: true,
			RunDirBytes:     sandboxRunDirBytes,
		},
	}

	var stderrBuf bytes.Buffer
	bridge, err := r.startBridge(runCtx, spec, sandbox.BridgeOptions{Stderr: &stderrBuf}, pyBin, "-I", "-B", harnessPath)
	if err != nil {
		if fault.HasCode(err, sandbox.ErrorCodeSandboxUnavailable) {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed("sandbox_unavailable", toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "code_mode_run requires Linux sandbox confinement"))
		}
		if fault.HasCode(err, sandbox.ErrorCodeSandboxInitFailed) {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed("sandbox_init_failed", toolbroker.Errorf(toolbroker.ResultExecutionFailed, "code_mode_run sandbox initialization failed"))
		}
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeSandboxFailed), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "start code_mode_run sandbox: %v", err))
	}
	defer func() {
		_ = bridge.Stdout().Close()
	}()
	stopOnCancel := context.AfterFunc(runCtx, func() {
		bridge.Stop(context.WithoutCancel(ctx), bridgeStopGrace)
	})
	defer stopOnCancel()

	session := newRPCSession(r.cfg, r.broker, r.resolver, r.caps, r.observer, outerReq, runDeadline)
	finish, finished, rpcErr := session.serve(runCtx, bridge.Stdout(), bridge.Stdin())
	stopOnCancel()
	sbRes := bridge.Stop(context.WithoutCancel(ctx), bridgeStopGrace)

	duration := time.Since(started)
	out := RunOutput{
		Tainted:          session.runTainted,
		WorkspaceTainted: session.runWorkspaceTainted,
		CallsMade:        session.callsMade,
		CallsFailed:      session.callsFailed,
		DurationMS:       duration.Milliseconds(),
		ToolTrace:        session.toolTrace,
	}

	class := toolbroker.ResultOK

	switch {
	case sbRes.TimedOut || errors.Is(runCtx.Err(), context.DeadlineExceeded):
		class = toolbroker.ResultDeadlineExceeded
		out.ErrorCode = ErrorCodeTimeout
		out.Error = "code_mode_run timed out"
	case errors.Is(ctx.Err(), context.Canceled):
		class = toolbroker.ResultDeadlineExceeded
		out.ErrorCode = ErrorCodeTimeout
		out.Error = "code_mode_run cancelled"
	case sbRes.OOMKilled:
		class = toolbroker.ResultExecutionFailed
		out.ErrorCode = ErrorCodeSandboxFailed
		out.Error = "code_mode_run exceeded memory limit"
	case sbRes.PidsLimited:
		class = toolbroker.ResultExecutionFailed
		out.ErrorCode = ErrorCodeSandboxFailed
		out.Error = "code_mode_run exceeded process limit"
	case rpcErr != nil:
		class = toolbroker.ResultExecutionFailed
		out.ErrorCode = ErrorCodeProtocolError
		if c, ok := fault.CodeOf[ErrorCode](rpcErr); ok {
			out.ErrorCode = c
		}
		out.Error = rpcErr.Error()
	case !finished:
		class = toolbroker.ResultExecutionFailed
		out.ErrorCode = ErrorCodeScriptError
		out.Error = strings.TrimSpace(stderrBuf.String())
		if out.Error == "" {
			out.Error = "script exited without finishing"
		}
	case finish.Error != "":
		class = toolbroker.ResultExecutionFailed
		out.ErrorCode = ErrorCodeScriptError
		out.Error = finish.Error
		out.Logs = finish.Logs
		out.LogsTruncated = finish.LogsTruncated
	default:
		out.OK = true
		out.Result = finish.Result
		out.Logs = finish.Logs
		out.LogsTruncated = finish.LogsTruncated
	}

	out.Logs = secret.RedactSensitive(out.Logs, r.vault)
	out.Error = secret.RedactSensitive(out.Error, r.vault)
	out.Result = redactValue(out.Result, r.vault)

	encoded, encErr := json.Marshal(out)
	if encErr != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "encode code_mode_run output: %v", encErr)
	}
	if int64(len(encoded)) > r.cfg.MaxOutputBytes {
		out.Result = nil
		out.Logs = ""
		out.LogsTruncated = true
		out.OK = false
		out.ErrorCode = ErrorCodeSandboxFailed
		out.Error = "code_mode_run output exceeded maximum byte limit"
		class = toolbroker.ResultExecutionFailed
		encoded, encErr = json.Marshal(out)
		if encErr != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "encode code_mode_run overflow output: %v", encErr)
		}
		if int64(len(encoded)) > r.cfg.MaxOutputBytes {
			out.ToolTrace = nil
			encoded, encErr = json.Marshal(out)
			if encErr != nil {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "encode code_mode_run minimal overflow output: %v", encErr)
			}
		}
	}

	if r.observer != nil {
		outcome := "ok"
		if !out.OK {
			outcome = string(out.ErrorCode)
		}
		r.observer.RecordRun(outcome, out.Tainted, duration.Seconds(), out.CallsMade)
	}

	truncated := out.LogsTruncated
	if !truncated {
		for i := range out.ToolTrace {
			if out.ToolTrace[i].Truncated {
				truncated = true
				break
			}
		}
	}

	res := toolbroker.ToolResult{
		Class:            class,
		Output:           encoded,
		Untrusted:        out.Tainted,
		WorkspaceTainted: out.WorkspaceTainted,
		Truncated:        truncated,
	}
	if class != toolbroker.ResultOK {
		res.ErrorCode = string(out.ErrorCode)
		res.Diagnostic = out.Error
	}
	return res, nil
}

func stageRunDir(runRoot, script string) (runDir, roDir, scratchDir, harnessPath string, err error) {
	base := runRoot
	if base != "" {
		if err := os.MkdirAll(base, 0o700); err != nil {
			return "", "", "", "", err
		}
	}
	runDir, err = os.MkdirTemp(base, "cm-run-*")
	if err != nil {
		return "", "", "", "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			cleanupRunDir(runDir)
		}
	}()
	roDir = filepath.Join(runDir, "ro")
	scratchDir = filepath.Join(runDir, "scratch")
	if err := os.Mkdir(roDir, writableDirMode); err != nil {
		return "", "", "", "", err
	}
	if err := os.Mkdir(scratchDir, writableDirMode); err != nil {
		return "", "", "", "", err
	}
	harnessPath = filepath.Join(roDir, "aura_harness.py")
	scriptPath := filepath.Join(roDir, "user_script.py")
	if err := os.WriteFile(harnessPath, embeddedHarness, 0o400); err != nil {
		return "", "", "", "", err
	}
	if err := os.WriteFile(scriptPath, []byte(script), 0o400); err != nil {
		return "", "", "", "", err
	}
	root, err := os.OpenRoot(runDir)
	if err != nil {
		return "", "", "", "", err
	}
	defer func() { _ = root.Close() }()
	if err := root.Chmod("ro", sealedDirMode); err != nil {
		return "", "", "", "", err
	}
	cleanup = false
	return runDir, roDir, scratchDir, harnessPath, nil
}

func cleanupRunDir(runDir string) {
	if root, err := os.OpenRoot(runDir); err == nil {
		_ = root.Chmod("ro", writableDirMode)
		_ = root.Close()
	}
	_ = os.RemoveAll(runDir)
}

func existingRuntimeRoots() []string {
	var roots []string
	for _, dir := range []string{"/usr", "/bin", "/lib", "/lib64", "/sbin"} {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			roots = append(roots, dir)
		}
	}
	return roots
}

func redactValue(v any, vault *secret.Vault) any {
	switch val := v.(type) {
	case string:
		return secret.RedactSensitive(val, vault)
	case []any:
		out := make([]any, len(val))
		for i := range val {
			out[i] = redactValue(val[i], vault)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, elem := range val {
			redactedKey := secret.RedactSensitive(k, vault)
			out[redactedKey] = redactValue(elem, vault)
		}
		return out
	default:
		return v
	}
}
