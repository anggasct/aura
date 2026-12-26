package nodeclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

func (r *Runner) execPlatform(
	ctx context.Context,
	wsPath string,
	readOnly bool,
	containment string,
	timeout time.Duration,
	command string,
	args []string,
	registerKill func(func()),
) (processExecResult, error) {
	var runSandbox func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
	if r != nil {
		runSandbox = r.linuxSandboxRun
	}
	return runPlatformExec(ctx, wsPath, readOnly, containment, timeout, command, args, registerKill, runSandbox)
}

type execOutputBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *execOutputBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		b.limit = MaxTotalOutputBytes
	}
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = b.buf.Write(p[:rem])
		b.truncated = true
		return len(p), nil
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}

type processExecResult struct {
	stdout    string
	stderr    string
	exitCode  int
	timedOut  bool
	truncated bool
	posture   string
}

func runHostProcessExec(
	ctx context.Context,
	wsPath string,
	timeout time.Duration,
	command string,
	args []string,
	registerKill func(func()),
) (processExecResult, error) {
	root, openErr := os.OpenRoot(filepath.Clean(wsPath))
	if openErr != nil {
		return processExecResult{exitCode: -1}, wrapErr(ErrorCodePermissionDenied, "open workspace root", openErr)
	}
	_ = root.Close()

	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(runCtx, command, args...) //nolint:gosec // authorized signed remote exec scoped to approved workspace root
	cmd.Dir = filepath.Clean(wsPath)
	cmd.Env = sanitizedHostEnv()
	configureExecProcessGroup(cmd)
	var outBuf, errBuf execOutputBuffer
	outBuf.limit = MaxTotalOutputBytes
	errBuf.limit = MaxTotalOutputBytes
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	if startErr := cmd.Start(); startErr != nil {
		return processExecResult{exitCode: -1}, wrapErr(ErrorCodeExecutionFailed, "start process", startErr)
	}
	killFn := func() {
		killExecProcessGroup(cmd)
	}
	if registerKill != nil {
		registerKill(killFn)
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			killFn()
		case <-done:
		}
	}()
	waitErr := cmd.Wait()
	close(done)

	out := processExecResult{
		stdout:    outBuf.buf.String(),
		stderr:    errBuf.buf.String(),
		truncated: outBuf.truncated || errBuf.truncated,
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		out.exitCode = -1
		out.timedOut = true
		return out, nil
	}
	if errors.Is(runCtx.Err(), context.Canceled) {
		out.exitCode = -1
		return out, runCtx.Err()
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			out.exitCode = exitErr.ExitCode()
			return out, nil
		}
		out.exitCode = -1
		return out, waitErr
	}
	return out, nil
}

func (r *Runner) findWorkspace(alias string) (*WorkspaceConfig, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	cfg := r.Config
	r.mu.Unlock()
	if cfg == nil {
		return nil, false
	}
	trimmed := strings.TrimSpace(alias)
	for i := range cfg.Workspaces {
		if cfg.Workspaces[i].Alias == trimmed {
			cp := cfg.Workspaces[i]
			return &cp, true
		}
	}
	return nil, false
}

func (r *Runner) hasConfiguredCapability(capID string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	cfg := r.Config
	r.mu.Unlock()
	if cfg == nil {
		return false
	}
	if len(cfg.Capabilities) > 0 {
		return slices.Contains(cfg.Capabilities, capID)
	}
	if cfg.RemoteExecEnabled || cfg.Role == appdevice.RoleExecutor {
		return slices.Contains(DefaultRemoteExecCapabilities(), capID)
	}
	return false
}

func (r *Runner) HandleExec(ctx context.Context, frame *ExecFrame, emit func(ExecStreamFrame)) ExecResultFrame {
	res := ExecResultFrame{
		Untrusted: true,
	}
	if frame != nil {
		res.CommandID = frame.CommandID
		res.IntentID = frame.IntentID
	}
	if r == nil || r.Creds == nil {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "runner credentials are required"
		return res
	}
	if r.IsPanicHalted() {
		res.Status = "halted"
		res.ErrorCode = string(ErrorCodeNodeHalted)
		res.ErrorMessage = "node is panic halted"
		return res
	}
	if frame == nil {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "exec frame is required"
		return res
	}
	pub, err := r.serverPubKey()
	if err != nil {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeInvalidSignature)
		res.ErrorMessage = err.Error()
		return res
	}
	if r.Creds.DeviceID != "" && frame.DeviceID != r.Creds.DeviceID {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeInvalidSignature)
		res.ErrorMessage = "exec device_id does not match paired device"
		return res
	}
	r.mu.Lock()
	if r.Replay == nil {
		r.Replay = NewReplayCache()
	}
	replay := r.Replay
	r.mu.Unlock()
	if err := VerifyExecLease(frame, pub, r.nowUTC(), replay); err != nil {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeInvalidSignature)
		res.ErrorMessage = err.Error()
		return res
	}
	if !r.hasConfiguredCapability(frame.CapabilityID) {
		res.Status = "denied"
		res.ErrorCode = "remote_node_capability_disabled"
		res.ErrorMessage = fmt.Sprintf("capability %q is not enabled on this node", frame.CapabilityID)
		return res
	}

	switch frame.CapabilityID {
	case CapRemoteWorkspaceRead:
		return r.execWorkspaceRead(ctx, frame, emit)
	case CapRemoteWorkspaceWrite:
		return r.execWorkspaceWrite(ctx, frame, emit)
	case CapRemoteExec:
		return r.execRemoteProcess(ctx, frame, emit)
	case CapRemoteBrowserDesktop:
		return r.execBrowserDesktop(ctx, frame)
	default:
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeActionNotFound)
		res.ErrorMessage = fmt.Sprintf("unsupported remote capability %q", frame.CapabilityID)
		return res
	}
}

func (r *Runner) execWorkspaceRead(ctx context.Context, frame *ExecFrame, emit func(ExecStreamFrame)) ExecResultFrame {
	res := ExecResultFrame{
		CommandID:        frame.CommandID,
		IntentID:         frame.IntentID,
		WorkspaceTainted: true,
		Untrusted:        true,
	}
	ws, ok := r.findWorkspace(frame.WorkspaceAlias)
	if !ok {
		res.Status = "workspace_denied"
		res.ErrorCode = "remote_workspace_unapproved"
		res.ErrorMessage = fmt.Sprintf("workspace %q is not configured on this node", frame.WorkspaceAlias)
		return res
	}
	switch frame.ToolName {
	case "read_file":
		return r.toolReadFile(frame, ws)
	case "list_dir":
		return r.toolListDir(frame, ws)
	case "grep_search":
		return r.toolGrepSearch(frame, ws)
	case "find_files":
		return r.toolFindFiles(frame, ws)
	case "inspect_image":
		return r.toolInspectImage(frame, ws)
	case "git_status", "git_diff", "git_log":
		return r.toolGitRead(ctx, frame, ws, emit)
	case "lsp_query":
		return r.toolLSPQuery(frame, ws)
	default:
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeActionNotFound)
		res.ErrorMessage = fmt.Sprintf("tool %q is not permitted under %s", frame.ToolName, frame.CapabilityID)
		return res
	}
}

func (r *Runner) execWorkspaceWrite(ctx context.Context, frame *ExecFrame, emit func(ExecStreamFrame)) ExecResultFrame {
	res := ExecResultFrame{
		CommandID:        frame.CommandID,
		IntentID:         frame.IntentID,
		WorkspaceTainted: true,
		Untrusted:        true,
	}
	ws, ok := r.findWorkspace(frame.WorkspaceAlias)
	if !ok {
		res.Status = "workspace_denied"
		res.ErrorCode = "remote_workspace_unapproved"
		res.ErrorMessage = fmt.Sprintf("workspace %q is not configured on this node", frame.WorkspaceAlias)
		return res
	}
	if ws.ReadOnly {
		res.Status = "workspace_denied"
		res.ErrorCode = "remote_workspace_read_only"
		res.ErrorMessage = fmt.Sprintf("workspace %q is read-only", ws.Alias)
		return res
	}
	switch frame.ToolName {
	case "write_file":
		return r.toolWriteFile(frame, ws)
	case "edit_file":
		return r.toolEditFile(frame, ws)
	case "multi_edit":
		return r.toolMultiEdit(frame, ws)
	case "delete_file":
		return r.toolDeleteFile(frame, ws)
	case "move_file":
		return r.toolMoveFile(frame, ws)
	case "git_branch", "git_commit", "git_push":
		return r.toolGitWrite(ctx, frame, ws, emit)
	default:
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeActionNotFound)
		res.ErrorMessage = fmt.Sprintf("tool %q is not permitted under %s", frame.ToolName, frame.CapabilityID)
		return res
	}
}

func (r *Runner) execRemoteProcess(ctx context.Context, frame *ExecFrame, emit func(ExecStreamFrame)) ExecResultFrame {
	res := ExecResultFrame{
		CommandID:        frame.CommandID,
		IntentID:         frame.IntentID,
		WorkspaceTainted: true,
		Untrusted:        true,
	}
	ws, ok := r.findWorkspace(frame.WorkspaceAlias)
	if !ok {
		res.Status = "workspace_denied"
		res.ErrorCode = "remote_workspace_unapproved"
		res.ErrorMessage = fmt.Sprintf("workspace %q is not configured on this node", frame.WorkspaceAlias)
		return res
	}
	if frame.ToolName != "exec" && frame.ToolName != "code_execute" {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeActionNotFound)
		res.ErrorMessage = fmt.Sprintf("tool %q is not permitted under %s", frame.ToolName, frame.CapabilityID)
		return res
	}
	var args struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Code    string   `json:"code"`
		Shell   string   `json:"shell"`
		Lang    string   `json:"language"`
	}
	if len(frame.Args) > 0 {
		if err := json.Unmarshal(frame.Args, &args); err != nil {
			res.Status = "failed"
			res.ErrorCode = string(ErrorCodeInvalidArgument)
			res.ErrorMessage = "invalid exec arguments"
			return res
		}
	}
	command := strings.TrimSpace(args.Command)
	cmdArgs := args.Args
	if frame.ToolName == "code_execute" && command == "" && strings.TrimSpace(args.Code) != "" {
		lang := strings.ToLower(strings.TrimSpace(args.Lang))
		switch lang {
		case "python", "python3":
			command = "python3"
			cmdArgs = []string{"-c", args.Code}
		default:
			if runtime.GOOS == "windows" {
				command = "cmd"
				cmdArgs = []string{"/C", args.Code}
			} else {
				command = "/bin/sh"
				cmdArgs = []string{"-c", args.Code}
			}
		}
	} else if command != "" && len(cmdArgs) == 0 && strings.ContainsAny(command, " \t|&;><$`'\"") {
		if runtime.GOOS == "windows" {
			cmdArgs = []string{"/C", command}
			command = "cmd"
		} else {
			cmdArgs = []string{"-c", command}
			command = "/bin/sh"
		}
	}
	if command == "" {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "command is required"
		return res
	}
	timeout := time.Duration(frame.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if timeout > MaxExecTimeout {
		timeout = MaxExecTimeout
	}
	registerKill := func(fn func()) {
		r.registerActiveKill(frame.CommandID, fn)
	}
	defer r.unregisterActiveKill(frame.CommandID)

	procRes, runErr := r.execPlatform(
		ctx, ws.Path, ws.ReadOnly, frame.Containment, timeout, command, cmdArgs, registerKill,
	)
	seq := 0
	emitChunkedStream(emit, frame.CommandID, frame.IntentID, "stdout", procRes.stdout, &seq)
	emitChunkedStream(emit, frame.CommandID, frame.IntentID, "stderr", procRes.stderr, &seq)

	screenedOut, outTrunc := boundAndScreenOutput(procRes.stdout)
	screenedErr, errTrunc := boundAndScreenOutput(procRes.stderr)
	res.Truncated = procRes.truncated || outTrunc || errTrunc

	if r.IsPanicHalted() {
		res.Status = "halted"
		res.ErrorCode = string(ErrorCodeNodeHalted)
		res.ErrorMessage = "execution aborted by panic halt"
		return res
	}
	switch {
	case fault.HasCode(runErr, ErrorCodeContainmentUnavailable):
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeContainmentUnavailable)
		res.ErrorMessage = screenOutput(runErr.Error())
		return res
	case procRes.timedOut:
		res.Status = "timed_out"
		res.ErrorCode = "execution_timed_out"
		res.ErrorMessage = "remote command timed out"
	case runErr != nil && errors.Is(runErr, context.Canceled):
		res.Status = "halted"
		res.ErrorCode = string(ErrorCodeNodeHalted)
		res.ErrorMessage = "execution cancelled"
	case runErr != nil:
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeExecutionFailed)
		res.ErrorMessage = screenOutput(runErr.Error())
	default:
		res.Status = "succeeded"
	}
	res.Output = mustMarshalJSON(map[string]any{
		"stdout":          screenedOut,
		"stderr":          screenedErr,
		"exit_code":       procRes.exitCode,
		"sandbox_posture": procRes.posture,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) execBrowserDesktop(ctx context.Context, frame *ExecFrame) ExecResultFrame {
	res := ExecResultFrame{
		CommandID: frame.CommandID,
		IntentID:  frame.IntentID,
		Untrusted: true,
	}
	if !frame.VisibleIndicator {
		res.Status = "denied"
		res.ErrorCode = "visible_indicator_required"
		res.ErrorMessage = "remote.browser_desktop requires visible_indicator=true"
		return res
	}
	if !strings.HasPrefix(frame.ToolName, "browser_") && !strings.HasPrefix(frame.ToolName, "desktop_") &&
		!strings.HasPrefix(frame.ToolName, "aura_browser_") && !strings.HasPrefix(frame.ToolName, "aura_desktop_") {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeActionNotFound)
		res.ErrorMessage = fmt.Sprintf("tool %q is not permitted under %s", frame.ToolName, frame.CapabilityID)
		return res
	}
	if r.BrowserDesktopHandler == nil {
		res.Status = "failed"
		res.ErrorCode = "capability_unavailable"
		res.ErrorMessage = "remote browser/desktop handler is not enabled on this node"
		return res
	}
	out, err := r.BrowserDesktopHandler(ctx, frame.ToolName, frame.Args)
	res.VisibleIndicatorShown = true
	if err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeExecutionFailed)
		res.ErrorMessage = screenOutput(err.Error())
		return res
	}
	screened, trunc := boundAndScreenOutput(string(out))
	res.Truncated = trunc
	res.Status = "succeeded"
	if json.Valid([]byte(screened)) {
		res.Output = json.RawMessage(screened)
	} else {
		res.Output = mustMarshalJSON(map[string]any{"output": screened})
	}
	return res
}

func (r *Runner) toolReadFile(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid read_file arguments"
		return res
	}
	rel, err := cleanWorkspaceRelPath(args.Path, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, false); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	f, err := root.Open(rel)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, MaxTotalOutputBytes+1))
	if err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeExecutionFailed)
		res.ErrorMessage = err.Error()
		return res
	}
	truncated := len(raw) > MaxTotalOutputBytes
	if truncated {
		raw = raw[:MaxTotalOutputBytes]
	}
	content := string(raw)
	if args.StartLine > 0 || args.EndLine > 0 {
		lines := strings.Split(content, "\n")
		start := max(args.StartLine-1, 0)
		end := len(lines)
		if args.EndLine > 0 && args.EndLine < end {
			end = args.EndLine
		}
		if start > len(lines) {
			start = len(lines)
		}
		if end < start {
			end = start
		}
		content = strings.Join(lines[start:end], "\n")
	}
	screened, outTrunc := boundAndScreenOutput(content)
	res.Truncated = truncated || outTrunc
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"path":            rel,
		"content":         screened,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolListDir(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Path string `json:"path"`
	}
	if len(frame.Args) > 0 {
		_ = json.Unmarshal(frame.Args, &args)
	}
	rel, err := cleanWorkspaceRelPath(args.Path, true)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, false); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	entries, err := fs.ReadDir(root.FS(), rel)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	items := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		childRel := e.Name()
		if rel != "." {
			childRel = path.Join(rel, e.Name())
		}
		if isDeniedSecretPath(childRel) {
			continue
		}
		var size int64
		if info, iErr := e.Info(); iErr == nil {
			size = info.Size()
		}
		items = append(items, map[string]any{
			"name":   e.Name(),
			"is_dir": e.IsDir(),
			"size":   size,
		})
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"path":            rel,
		"entries":         items,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolGrepSearch(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Query   string `json:"query"`
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Limit   int    `json:"limit"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid grep_search arguments"
		return res
	}
	q := strings.TrimSpace(args.Query)
	if q == "" {
		q = strings.TrimSpace(args.Pattern)
	}
	if q == "" {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "query or pattern is required"
		return res
	}
	re, err := regexp.Compile(q)
	if err != nil {
		re = regexp.MustCompile(regexp.QuoteMeta(q))
	}
	rel, err := cleanWorkspaceRelPath(args.Path, true)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	limit := args.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, false); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	type matchItem struct {
		Path string `json:"path"`
		Line int    `json:"line"`
		Text string `json:"text"`
	}
	var matches []matchItem
	_ = fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fs.SkipDir
		}
		if len(matches) >= limit {
			res.Truncated = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || isDeniedSecretPath(p) {
			return nil
		}
		raw, rErr := root.ReadFile(p)
		if rErr != nil {
			return nil //nolint:nilerr // skip unreadable files during workspace grep walk
		}
		if len(raw) > 512*1024 {
			return nil
		}
		lines := strings.Split(string(raw), "\n")
		for idx, line := range lines {
			if re.MatchString(line) {
				matches = append(matches, matchItem{
					Path: p,
					Line: idx + 1,
					Text: screenOutput(line),
				})
				if len(matches) >= limit {
					res.Truncated = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if matches == nil {
		matches = []matchItem{}
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"matches":         matches,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolFindFiles(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Limit   int    `json:"limit"`
	}
	if len(frame.Args) > 0 {
		_ = json.Unmarshal(frame.Args, &args)
	}
	rel, err := cleanWorkspaceRelPath(args.Path, true)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	limit := args.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, false); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	pattern := strings.TrimSpace(args.Pattern)
	var files []string
	_ = fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fs.SkipDir
		}
		if len(files) >= limit {
			res.Truncated = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || isDeniedSecretPath(p) {
			return nil
		}
		if pattern != "" {
			matched, _ := path.Match(pattern, d.Name())
			if !matched && !strings.Contains(strings.ToLower(p), strings.ToLower(pattern)) {
				return nil
			}
		}
		files = append(files, p)
		return nil
	})
	if files == nil {
		files = []string{}
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"files":           files,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolInspectImage(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid inspect_image arguments"
		return res
	}
	rel, err := cleanWorkspaceRelPath(args.Path, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, false); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	imgFile, err := root.Open(rel)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = imgFile.Close() }()
	raw, err := io.ReadAll(io.LimitReader(imgFile, MaxTotalOutputBytes+1))
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	if len(raw) > MaxTotalOutputBytes {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = "image exceeds maximum allowed size"
		return res
	}
	mediaType := http.DetectContentType(raw)
	if !strings.HasPrefix(mediaType, "image/") {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = fmt.Sprintf("file %q is not a supported image (%s)", rel, mediaType)
		return res
	}
	payload := map[string]any{
		"path":            rel,
		"media_type":      mediaType,
		"size_bytes":      len(raw),
		"workspace_alias": ws.Alias,
	}
	if len(raw) <= 64*1024 {
		payload["data_b64"] = base64.StdEncoding.EncodeToString(raw)
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(payload)
	return res
}

func (r *Runner) toolGitRead(ctx context.Context, frame *ExecFrame, ws *WorkspaceConfig, emit func(ExecStreamFrame)) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	gitArgs := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}
	switch frame.ToolName {
	case "git_status":
		gitArgs = append(gitArgs, "status", "--porcelain=v1", "-b")
	case "git_diff":
		var args struct {
			Staged bool   `json:"staged"`
			Path   string `json:"path"`
		}
		_ = json.Unmarshal(frame.Args, &args)
		gitArgs = append(gitArgs, "diff", "--no-ext-diff", "--no-textconv")
		if args.Staged {
			gitArgs = append(gitArgs, "--staged")
		}
		if strings.TrimSpace(args.Path) != "" {
			rel, err := cleanWorkspaceRelPath(args.Path, false)
			if err != nil {
				res.Status = "workspace_denied"
				res.ErrorCode = "workspace_path_denied"
				res.ErrorMessage = err.Error()
				return res
			}
			root, oErr := openWorkspaceRoot(ws)
			if oErr != nil {
				res.Status = "workspace_denied"
				res.ErrorCode = "workspace_path_denied"
				res.ErrorMessage = oErr.Error()
				return res
			}
			vErr := verifyResolvedWorkspacePath(ws, root, rel, false)
			_ = root.Close()
			if vErr != nil {
				res.Status = "workspace_denied"
				res.ErrorCode = "workspace_path_denied"
				res.ErrorMessage = vErr.Error()
				return res
			}
			gitArgs = append(gitArgs, "--", rel)
		}
	case "git_log":
		var args struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal(frame.Args, &args)
		limit := args.Limit
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		gitArgs = append(gitArgs, "log", fmt.Sprintf("-n%d", limit), "--oneline")
	}
	registerKill := func(fn func()) { r.registerActiveKill(frame.CommandID, fn) }
	defer r.unregisterActiveKill(frame.CommandID)
	var procRes processExecResult
	var err error
	if frame.Containment == ContainmentLocked {
		procRes, err = r.execPlatform(ctx, ws.Path, true, frame.Containment, 30*time.Second, "git", gitArgs, registerKill)
	} else {
		procRes, err = runHostProcessExec(ctx, ws.Path, 30*time.Second, "git", gitArgs, registerKill)
	}
	seq := 0
	emitChunkedStream(emit, frame.CommandID, frame.IntentID, "stdout", procRes.stdout, &seq)
	screenedOut, outTrunc := boundAndScreenOutput(procRes.stdout)
	screenedErr, errTrunc := boundAndScreenOutput(procRes.stderr)
	res.Truncated = procRes.truncated || outTrunc || errTrunc
	switch {
	case fault.HasCode(err, ErrorCodeContainmentUnavailable):
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeContainmentUnavailable)
		res.ErrorMessage = screenOutput(err.Error())
		return res
	case procRes.timedOut:
		res.Status = "timed_out"
		res.ErrorCode = "execution_timed_out"
		res.ErrorMessage = "git command timed out"
	case err != nil:
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeExecutionFailed)
		res.ErrorMessage = screenOutput(err.Error())
	default:
		res.Status = "succeeded"
	}
	res.Output = mustMarshalJSON(map[string]any{
		"stdout":          screenedOut,
		"stderr":          screenedErr,
		"exit_code":       procRes.exitCode,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolLSPQuery(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	var args struct {
		Symbol string `json:"symbol"`
		Query  string `json:"query"`
		Path   string `json:"path"`
	}
	_ = json.Unmarshal(frame.Args, &args)
	q := strings.TrimSpace(args.Symbol)
	if q == "" {
		q = strings.TrimSpace(args.Query)
	}
	grepArgs := mustMarshalJSON(map[string]any{
		"query": q,
		"path":  args.Path,
		"limit": 50,
	})
	copied := *frame
	copied.Args = grepArgs
	return r.toolGrepSearch(&copied, ws)
}

func (r *Runner) toolWriteFile(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid write_file arguments"
		return res
	}
	rel, err := cleanWorkspaceRelPath(args.Path, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, true); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	if dir := path.Dir(rel); dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			res.Status = "workspace_denied"
			res.ErrorCode = "workspace_path_denied"
			res.ErrorMessage = err.Error()
			return res
		}
	}
	if err := root.WriteFile(rel, []byte(args.Content), 0o644); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"path":            rel,
		"bytes_written":   len(args.Content),
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolEditFile(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Path        string `json:"path"`
		OldString   string `json:"old_string"`
		NewString   string `json:"new_string"`
		Target      string `json:"target"`
		Replacement string `json:"replacement"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid edit_file arguments"
		return res
	}
	oldText := args.OldString
	newText := args.NewString
	if oldText == "" {
		oldText = args.Target
		newText = args.Replacement
	}
	if oldText == "" {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "old_string or target is required"
		return res
	}
	rel, err := cleanWorkspaceRelPath(args.Path, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, true); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	raw, err := root.ReadFile(rel)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	content := string(raw)
	if !strings.Contains(content, oldText) {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "target text not found in file"
		return res
	}
	updated := strings.Replace(content, oldText, newText, 1)
	if err := root.WriteFile(rel, []byte(updated), 0o644); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"path":            rel,
		"updated":         true,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolMultiEdit(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Path  string `json:"path"`
		Edits []struct {
			OldString   string `json:"old_string"`
			NewString   string `json:"new_string"`
			Target      string `json:"target"`
			Replacement string `json:"replacement"`
		} `json:"edits"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil || len(args.Edits) == 0 {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid multi_edit arguments"
		return res
	}
	rel, err := cleanWorkspaceRelPath(args.Path, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, true); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	raw, err := root.ReadFile(rel)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	content := string(raw)
	for i, e := range args.Edits {
		oldText := e.OldString
		newText := e.NewString
		if oldText == "" {
			oldText = e.Target
			newText = e.Replacement
		}
		if oldText == "" || !strings.Contains(content, oldText) {
			res.Status = "failed"
			res.ErrorCode = string(ErrorCodeInvalidArgument)
			res.ErrorMessage = fmt.Sprintf("edit %d target not found", i)
			return res
		}
		content = strings.Replace(content, oldText, newText, 1)
	}
	if err := root.WriteFile(rel, []byte(content), 0o644); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"path":            rel,
		"edits_applied":   len(args.Edits),
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolDeleteFile(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid delete_file arguments"
		return res
	}
	rel, err := cleanWorkspaceRelPath(args.Path, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, rel, true); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	if err := root.Remove(rel); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"path":            rel,
		"deleted":         true,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolMoveFile(frame *ExecFrame, ws *WorkspaceConfig) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	var args struct {
		Source      string `json:"source"`
		Destination string `json:"destination"`
		From        string `json:"from"`
		To          string `json:"to"`
	}
	if err := json.Unmarshal(frame.Args, &args); err != nil {
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeInvalidArgument)
		res.ErrorMessage = "invalid move_file arguments"
		return res
	}
	src := args.Source
	if src == "" {
		src = args.From
	}
	dst := args.Destination
	if dst == "" {
		dst = args.To
	}
	srcRel, err := cleanWorkspaceRelPath(src, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	dstRel, err := cleanWorkspaceRelPath(dst, false)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	defer func() { _ = root.Close() }()
	if err := verifyResolvedWorkspacePath(ws, root, srcRel, true); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	if err := verifyResolvedWorkspacePath(ws, root, dstRel, true); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	if dir := path.Dir(dstRel); dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			res.Status = "workspace_denied"
			res.ErrorCode = "workspace_path_denied"
			res.ErrorMessage = err.Error()
			return res
		}
	}
	if err := root.Rename(srcRel, dstRel); err != nil {
		res.Status = "workspace_denied"
		res.ErrorCode = "workspace_path_denied"
		res.ErrorMessage = err.Error()
		return res
	}
	res.Status = "succeeded"
	res.Output = mustMarshalJSON(map[string]any{
		"source":          srcRel,
		"destination":     dstRel,
		"workspace_alias": ws.Alias,
	})
	return res
}

func (r *Runner) toolGitWrite(ctx context.Context, frame *ExecFrame, ws *WorkspaceConfig, emit func(ExecStreamFrame)) ExecResultFrame {
	res := ExecResultFrame{CommandID: frame.CommandID, IntentID: frame.IntentID, WorkspaceTainted: true, Untrusted: true}
	gitArgs := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}
	switch frame.ToolName {
	case "git_branch":
		var args struct {
			Name   string `json:"name"`
			Create bool   `json:"create"`
		}
		_ = json.Unmarshal(frame.Args, &args)
		switch {
		case strings.TrimSpace(args.Name) == "":
			gitArgs = append(gitArgs, "branch", "--list")
		case args.Create:
			name, vErr := validateGitRefArg(args.Name)
			if vErr != nil {
				res.Status = "workspace_denied"
				res.ErrorCode = "workspace_path_denied"
				res.ErrorMessage = vErr.Error()
				return res
			}
			gitArgs = append(gitArgs, "checkout", "-b", name, "--")
		default:
			name, vErr := validateGitRefArg(args.Name)
			if vErr != nil {
				res.Status = "workspace_denied"
				res.ErrorCode = "workspace_path_denied"
				res.ErrorMessage = vErr.Error()
				return res
			}
			gitArgs = append(gitArgs, "checkout", name, "--")
		}
	case "git_commit":
		var args struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(frame.Args, &args)
		if strings.TrimSpace(args.Message) == "" {
			res.Status = "failed"
			res.ErrorCode = string(ErrorCodeInvalidArgument)
			res.ErrorMessage = "commit message is required"
			return res
		}
		gitArgs = append(gitArgs, "commit", "-m", args.Message)
	case "git_push":
		var args struct {
			Remote string `json:"remote"`
			Branch string `json:"branch"`
		}
		_ = json.Unmarshal(frame.Args, &args)
		gitArgs = append(gitArgs, "push", "--receive-pack=git-receive-pack", "--")
		if strings.TrimSpace(args.Remote) != "" {
			remote, vErr := validateGitRefArg(args.Remote)
			if vErr != nil {
				res.Status = "workspace_denied"
				res.ErrorCode = "workspace_path_denied"
				res.ErrorMessage = vErr.Error()
				return res
			}
			gitArgs = append(gitArgs, remote)
		}
		if strings.TrimSpace(args.Branch) != "" {
			branch, vErr := validateGitRefArg(args.Branch)
			if vErr != nil {
				res.Status = "workspace_denied"
				res.ErrorCode = "workspace_path_denied"
				res.ErrorMessage = vErr.Error()
				return res
			}
			gitArgs = append(gitArgs, branch)
		}
	}
	if frame.Containment == ContainmentLocked && frame.ToolName == "git_push" {
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeContainmentUnavailable)
		res.ErrorMessage = "git_push requires network access and cannot run under locked containment"
		return res
	}
	registerKill := func(fn func()) { r.registerActiveKill(frame.CommandID, fn) }
	defer r.unregisterActiveKill(frame.CommandID)
	var procRes processExecResult
	var err error
	if frame.Containment == ContainmentLocked {
		procRes, err = r.execPlatform(ctx, ws.Path, ws.ReadOnly, frame.Containment, 30*time.Second, "git", gitArgs, registerKill)
	} else {
		procRes, err = runHostProcessExec(ctx, ws.Path, 30*time.Second, "git", gitArgs, registerKill)
	}
	seq := 0
	emitChunkedStream(emit, frame.CommandID, frame.IntentID, "stdout", procRes.stdout, &seq)
	screenedOut, outTrunc := boundAndScreenOutput(procRes.stdout)
	screenedErr, errTrunc := boundAndScreenOutput(procRes.stderr)
	res.Truncated = procRes.truncated || outTrunc || errTrunc
	switch {
	case fault.HasCode(err, ErrorCodeContainmentUnavailable):
		res.Status = "denied"
		res.ErrorCode = string(ErrorCodeContainmentUnavailable)
		res.ErrorMessage = screenOutput(err.Error())
		return res
	case procRes.timedOut:
		res.Status = "timed_out"
		res.ErrorCode = "execution_timed_out"
		res.ErrorMessage = "git command timed out"
	case err != nil:
		res.Status = "failed"
		res.ErrorCode = string(ErrorCodeExecutionFailed)
		res.ErrorMessage = screenOutput(err.Error())
	default:
		res.Status = "succeeded"
	}
	res.Output = mustMarshalJSON(map[string]any{
		"stdout":          screenedOut,
		"stderr":          screenedErr,
		"exit_code":       procRes.exitCode,
		"workspace_alias": ws.Alias,
	})
	return res
}

func mustMarshalJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}
