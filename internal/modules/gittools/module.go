package gittools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type UnconfinedFunc func(ctx context.Context, class principal.Class, origin turn.Origin) bool

const (
	maxPreviewLines      = 24
	maxAheadPreviewItems = 10
)

type Deps struct {
	Workspace    string
	Config       *Config
	TaintTracker *workspace.Tracker
	Vault        *secret.Vault
	Resolver     egress.Resolver
	Logger       *slog.Logger
	Unconfined   UnconfinedFunc
	runner       gitRunner
}

type Module struct {
	workspace    string
	cfg          *Config
	taintTracker *workspace.Tracker
	vault        *secret.Vault
	resolver     egress.Resolver
	logger       *slog.Logger
	unconfined   UnconfinedFunc
	runner       gitRunner
}

var _ toolbroker.ToolProvider = (*Module)(nil)

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "gittools deps must not be nil")
	}
	if strings.TrimSpace(deps.Workspace) != "" && !filepath.IsAbs(deps.Workspace) {
		return nil, Errorf(ErrorCodeInvalidArgument, "gittools workspace must be an absolute path")
	}
	cfg := Default()
	if deps.Config != nil {
		copied := *deps.Config
		cfg = &copied
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	runner := deps.runner
	if runner == nil {
		runner = newDefaultGitRunner()
	}
	return &Module{
		workspace:    deps.Workspace,
		cfg:          cfg,
		taintTracker: deps.TaintTracker,
		vault:        deps.Vault,
		resolver:     deps.Resolver,
		logger:       logger,
		unconfined:   deps.Unconfined,
		runner:       runner,
	}, nil
}

func (m *Module) allowUnconfined(ctx context.Context, request *toolbroker.ToolRequest) bool {
	if m == nil || m.unconfined == nil || request == nil {
		return false
	}
	if !security.OwnerEligible(request.PrincipalClass, request.Origin) {
		return false
	}
	return m.unconfined(ctx, request.PrincipalClass, request.Origin)
}

func (m *Module) resolveRequestRepo(ctx context.Context, request *toolbroker.ToolRequest, repoPath string, timeout time.Duration) (resolvedRepo, error) {
	if request != nil && request.Delegation != nil {
		if delegated := strings.TrimSpace(request.Delegation.WorkspaceRoot); delegated != "" && filepath.IsAbs(delegated) {
			rel, rErr := toolbroker.RelativePathInFolder(filepath.Clean(delegated), repoPath)
			if rErr != nil {
				return resolvedRepo{}, rErr
			}
			return resolveRepo(ctx, m.runner, filepath.Clean(delegated), rel, timeout, m.cfg.MaxOutputBytes, false, true)
		}
		if confined := strings.TrimSpace(request.Delegation.ConfinedWorkDir); confined != "" && filepath.IsAbs(confined) {
			var folderHolder struct {
				Folder string `json:"folder"`
			}
			if len(request.Arguments) > 0 {
				_ = json.Unmarshal(request.Arguments, &folderHolder)
			}
			folder, _, err := toolbroker.ResolveStationFolder(request, folderHolder.Folder, repoPath)
			if err != nil {
				return resolvedRepo{}, err
			}
			rel, rErr := toolbroker.RelativePathInFolder(folder.RootPath, repoPath)
			if rErr != nil {
				return resolvedRepo{}, rErr
			}
			return resolveRepo(ctx, m.runner, folder.RootPath, rel, timeout, m.cfg.MaxOutputBytes, false, false)
		}
	}
	var folderHolder struct {
		Folder string `json:"folder"`
	}
	if request != nil && len(request.Arguments) > 0 {
		_ = json.Unmarshal(request.Arguments, &folderHolder)
	}
	if request != nil && request.ExecutionTarget != nil {
		if request.ExecutionTarget.HasProject() && !request.ExecutionTarget.HasFolders() {
			return resolvedRepo{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project has no attached workspace folders"))
		}
		if request.ExecutionTarget.HasFolders() {
			folder, _, err := toolbroker.ResolveStationFolder(request, folderHolder.Folder, repoPath)
			if err != nil {
				return resolvedRepo{}, err
			}
			if toolbroker.IsWorkspaceReadOnlyBlockedTool(request.ToolName) && folder.ReadOnly {
				return resolvedRepo{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectReadOnly, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project folder %q is read-only", folder.Alias))
			}
			rel, rErr := toolbroker.RelativePathInFolder(folder.RootPath, repoPath)
			if rErr != nil {
				return resolvedRepo{}, rErr
			}
			return resolveRepo(ctx, m.runner, folder.RootPath, rel, timeout, m.cfg.MaxOutputBytes, false, false)
		}
	}
	if strings.TrimSpace(m.workspace) != "" {
		return resolveRepo(ctx, m.runner, m.workspace, repoPath, timeout, m.cfg.MaxOutputBytes, m.allowUnconfined(ctx, request), false)
	}
	return resolvedRepo{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "git tools require a project with an attached folder"))
}

func (m *Module) runLocal(ctx context.Context, repo *resolvedRepo, req *localRunRequest) (runOutput, error) {
	req.Workspace = repo.canonicalWorkspace
	req.Subdir = repo.subdir
	req.RepoDir = repo.repoDir
	req.ExtraGitDir = repo.extraGitDir
	req.Unconfined = repo.unconfined
	req.CeilingDir = repo.ceilingDir
	return m.runner.RunLocal(ctx, req)
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil {
		return nil
	}
	defs := ToolDefinitions()
	regs := make([]toolbroker.ToolRegistration, 0, len(defs))
	for i := range defs {
		def := defs[i]
		if def.Name == PushToolName && !m.cfg.AllowPush {
			continue
		}
		reg := toolbroker.ToolRegistration{
			Definition: def,
			Rule:       toolbroker.DefaultRule(&def),
		}
		switch def.Name {
		case StatusToolName:
			reg.Adapter = m.handleStatus
		case DiffToolName:
			reg.Adapter = m.handleDiff
		case LogToolName:
			reg.Adapter = m.handleLog
		case BranchToolName:
			reg.Adapter = m.handleBranch
			reg.ApprovalScoper = localGitApprovalScoper
		case CommitToolName:
			reg.Adapter = m.handleCommit
			reg.Preview = m.previewCommit
			reg.ApprovalScoper = localGitApprovalScoper
		case PushToolName:
			reg.Adapter = m.handlePush
			reg.Preview = m.previewPush
		default:
			continue
		}
		regs = append(regs, reg)
	}
	return regs
}

func localGitApprovalScoper(_ context.Context, request *toolbroker.ToolRequest) (toolbroker.ApprovalScope, error) {
	if request == nil {
		return toolbroker.ApprovalScope{}, nil
	}
	switch request.ToolName {
	case BranchToolName, CommitToolName:
		return toolbroker.ApprovalScope{AutoOnClean: true}, nil
	default:
		return toolbroker.ApprovalScope{}, nil
	}
}

type statusArgs struct {
	RepoPath         string `json:"repo_path,omitempty"`
	IncludeUntracked *bool  `json:"include_untracked,omitempty"`
}

type diffArgs struct {
	RepoPath string   `json:"repo_path,omitempty"`
	Staged   bool     `json:"staged,omitempty"`
	BaseRef  string   `json:"base_ref,omitempty"`
	HeadRef  string   `json:"head_ref,omitempty"`
	Paths    []string `json:"paths,omitempty"`
	MaxBytes *int64   `json:"max_bytes,omitempty"`
	MaxLines *int     `json:"max_lines,omitempty"`
}

type logArgs struct {
	RepoPath string `json:"repo_path,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Limit    *int   `json:"limit,omitempty"`
	Path     string `json:"path,omitempty"`
}

type branchArgs struct {
	RepoPath string `json:"repo_path,omitempty"`
	Action   string `json:"action"`
	Name     string `json:"name"`
	FromRef  string `json:"from_ref,omitempty"`
}

type commitArgs struct {
	RepoPath   string   `json:"repo_path,omitempty"`
	Message    string   `json:"message"`
	Paths      []string `json:"paths,omitempty"`
	StagedOnly bool     `json:"staged_only,omitempty"`
}

type pushArgs struct {
	RepoPath    string `json:"repo_path,omitempty"`
	Remote      string `json:"remote"`
	Branch      string `json:"branch"`
	SetUpstream bool   `json:"set_upstream,omitempty"`
}

func (m *Module) effectiveTimeout(base time.Duration, constraints approval.Constraints) time.Duration {
	timeout := base
	if constraints.Timeout > 0 && constraints.Timeout < timeout {
		timeout = constraints.Timeout
	}
	return timeout
}

func (m *Module) workspaceTainted(ctx context.Context) bool {
	if m.taintTracker == nil {
		return false
	}
	tainted, err := m.taintTracker.HasRecords(ctx)
	if err != nil {
		return true
	}
	return tainted
}

func (m *Module) handleStatus(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	var args statusArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	timeout := m.effectiveTimeout(time.Duration(m.cfg.Timeout), constraints)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	untrackedFlag := "--untracked-files=normal"
	if args.IncludeUntracked != nil && !*args.IncludeUntracked {
		untrackedFlag = "--untracked-files=no"
	}
	out, err := m.runLocal(ctx, &repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"status", "--porcelain=v2", "--branch", untrackedFlag},
	})
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if err := m.checkExit(&out, "git status"); err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	parsed := parsePorcelainV2Status(redactText(out.Stdout, m.vault), out.Truncated || out.StdoutTruncated)
	encoded, err := json.Marshal(parsed)
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("encode git_status result: %w", err)
	}
	tainted := m.workspaceTainted(ctx)
	return toolbroker.ToolResult{
		Class:            toolbroker.ResultOK,
		Output:           encoded,
		Untrusted:        tainted,
		WorkspaceTainted: tainted,
	}, nil
}

func (m *Module) handleDiff(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	var args diffArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	timeout := m.effectiveTimeout(time.Duration(m.cfg.Timeout), constraints)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	maxBytes := m.cfg.MaxDiffBytes
	if args.MaxBytes != nil && *args.MaxBytes > 0 && *args.MaxBytes < maxBytes {
		maxBytes = *args.MaxBytes
	}
	maxLines := m.cfg.MaxDiffLines
	if args.MaxLines != nil && *args.MaxLines > 0 && *args.MaxLines < maxLines {
		maxLines = *args.MaxLines
	}

	gitArgs := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color"}
	if args.Staged {
		gitArgs = append(gitArgs, "--cached")
	} else if args.BaseRef != "" {
		gitArgs = append(gitArgs, args.BaseRef)
		if args.HeadRef != "" {
			gitArgs = append(gitArgs, args.HeadRef)
		}
	}
	gitArgs = append(gitArgs, "--")
	for _, p := range args.Paths {
		clean, err := validatePathspec(p, "paths")
		if err != nil {
			return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "%v", err))
		}
		gitArgs = append(gitArgs, clean)
	}

	out, err := m.runLocal(ctx, &repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: maxBytes + 1024,
		Args:           gitArgs,
	})
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if err := m.checkExit(&out, "git diff"); err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	scrubbed := redactText(out.Stdout, m.vault)
	capped := capDiffOutput(scrubbed, maxBytes, maxLines, out.Truncated || out.StdoutTruncated)
	encoded, err := json.Marshal(capped)
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("encode git_diff result: %w", err)
	}
	tainted := m.workspaceTainted(ctx)
	return toolbroker.ToolResult{
		Class:            toolbroker.ResultOK,
		Output:           encoded,
		Untrusted:        tainted,
		WorkspaceTainted: tainted,
	}, nil
}

func (m *Module) handleLog(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	var args logArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	timeout := m.effectiveTimeout(time.Duration(m.cfg.Timeout), constraints)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	limit := min(defaultLogLimit, m.cfg.MaxLogEntries)
	if args.Limit != nil && *args.Limit > 0 {
		limit = min(*args.Limit, m.cfg.MaxLogEntries)
	}
	ref := args.Ref
	if ref == "" {
		ref = "HEAD"
	}
	gitArgs := []string{"log", "-n", strconv.Itoa(limit), "--format=%H%x1f%h%x1f%an%x1f%aI%x1f%s%x1e", ref, "--"}
	if args.Path != "" {
		clean, err := validatePathspec(args.Path, "path")
		if err != nil {
			return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "%v", err))
		}
		gitArgs = append(gitArgs, clean)
	}
	out, err := m.runLocal(ctx, &repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           gitArgs,
	})
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if err := m.checkExit(&out, "git log"); err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	commits := parseGitLogOutput(redactText(out.Stdout, m.vault))
	encoded, err := json.Marshal(logResult{
		Commits:   commits,
		Truncated: out.Truncated || out.StdoutTruncated,
	})
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("encode git_log result: %w", err)
	}
	tainted := m.workspaceTainted(ctx)
	return toolbroker.ToolResult{
		Class:            toolbroker.ResultOK,
		Output:           encoded,
		Untrusted:        tainted,
		WorkspaceTainted: tainted,
	}, nil
}

func (m *Module) handleBranch(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	var args branchArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	timeout := m.effectiveTimeout(time.Duration(m.cfg.Timeout), constraints)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}

	existsOut, err := m.runLocal(ctx, &repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"show-ref", "--verify", "--quiet", "refs/heads/" + args.Name},
	})
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if existsOut.TimedOut {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeGitTimedOut, "git show-ref timed out"))
	}

	var gitArgs []string
	switch args.Action {
	case "create":
		if existsOut.ExitCode == 0 {
			return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "branch %q already exists", args.Name))
		}
		gitArgs = []string{"checkout", "-b", args.Name}
		if args.FromRef != "" {
			gitArgs = append(gitArgs, args.FromRef)
		}
	case "checkout":
		if existsOut.ExitCode != 0 {
			return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "local branch %q does not exist", args.Name))
		}
		gitArgs = []string{"checkout", args.Name, "--"}
	default:
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "unsupported branch action %q", args.Action))
	}

	effectScope := m.taintTracker.BeginEffect(ctx, request.Tainted, request.TaintSource, request.SessionID)
	out, err := m.runLocal(ctx, &repo, &localRunRequest{
		Writable:       true,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           gitArgs,
	})
	outputTainted := m.taintTracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if err := m.checkExit(&out, "git checkout"); err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	headOID, err := m.readHeadOID(ctx, &repo, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	encoded, err := json.Marshal(branchResult{
		Action:  args.Action,
		Branch:  args.Name,
		HeadOID: headOID,
	})
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("encode git_branch result: %w", err)
	}
	return toolbroker.ToolResult{
		Class:            toolbroker.ResultOK,
		Output:           encoded,
		Untrusted:        outputTainted,
		WorkspaceTainted: outputTainted,
	}, nil
}

func (m *Module) previewCommit(ctx context.Context, request *toolbroker.ToolRequest) (toolbroker.Preview, error) {
	if request == nil {
		return toolbroker.Preview{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	var args commitArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.Preview{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	timeout := time.Duration(m.cfg.Timeout)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, timeout)
	if err != nil {
		return toolbroker.Preview{}, m.mapError(err)
	}
	preview, err := m.buildCommitPreview(ctx, &repo, &args, timeout)
	if err != nil {
		return toolbroker.Preview{}, m.mapError(err)
	}
	return preview, nil
}

func (m *Module) buildCommitPreview(ctx context.Context, repo *resolvedRepo, args *commitArgs, timeout time.Duration) (toolbroker.Preview, error) {
	headOID, err := m.readHeadOIDOptional(ctx, repo, timeout)
	if err != nil {
		return toolbroker.Preview{}, err
	}
	repoLabel := args.RepoPath
	if repoLabel == "" {
		repoLabel = "."
	}
	msgFirstLine, _, _ := strings.Cut(strings.TrimSpace(args.Message), "\n")
	lines := []string{
		"repo: " + repoLabel,
		"message: " + redactText(msgFirstLine, m.vault),
	}
	tainted := m.workspaceTainted(ctx)

	if len(args.Paths) > 0 {
		if err := verifyCommitPaths(repo, args.Paths); err != nil {
			return toolbroker.Preview{}, err
		}
		cleanPaths := make([]string, len(args.Paths))
		for i, p := range args.Paths {
			clean, err := validateCommitPathspec(p, "paths")
			if err != nil {
				return toolbroker.Preview{}, Errorf(ErrorCodeInvalidArgument, "%v", err)
			}
			cleanPaths[i] = clean
		}
		slices.Sort(cleanPaths)

		statusOut, err := m.runLocal(ctx, repo, &localRunRequest{
			Writable:       false,
			DisableHooks:   true,
			Timeout:        timeout,
			MaxOutputBytes: m.cfg.MaxOutputBytes,
			Args:           append([]string{"status", "--porcelain", "--"}, cleanPaths...),
		})
		if err != nil {
			return toolbroker.Preview{}, err
		}
		if err := m.checkExit(&statusOut, "git status"); err != nil {
			return toolbroker.Preview{}, err
		}
		if statusOut.Truncated || statusOut.StdoutTruncated {
			return toolbroker.Preview{}, Errorf(ErrorCodeGitFailed, "git status output truncated during commit preview")
		}

		diffStatArgs := []string{"diff", "--no-ext-diff", "--no-textconv", "--stat"}
		if headOID != "" {
			diffStatArgs = append(diffStatArgs, "HEAD")
		} else {
			diffStatArgs = append(diffStatArgs, "--cached")
		}
		diffStatArgs = append(diffStatArgs, "--")
		diffStatArgs = append(diffStatArgs, cleanPaths...)
		diffStatOut, err := m.runLocal(ctx, repo, &localRunRequest{
			Writable:       false,
			DisableHooks:   true,
			Timeout:        timeout,
			MaxOutputBytes: m.cfg.MaxOutputBytes,
			Args:           diffStatArgs,
		})
		if err != nil {
			return toolbroker.Preview{}, err
		}
		if err := m.checkExit(&diffStatOut, "git diff --stat"); err != nil {
			return toolbroker.Preview{}, err
		}
		if strings.TrimSpace(statusOut.Stdout) == "" && strings.TrimSpace(diffStatOut.Stdout) == "" {
			return toolbroker.Preview{Empty: true, WorkspaceTainted: tainted}, nil
		}

		digestParts := []string{"paths", repo.topLevel, headOID, args.Message, strings.TrimSpace(statusOut.Stdout)}
		for _, p := range cleanPaths {
			fileDigest, err := hashRepoPath(repo, p)
			if err != nil {
				return toolbroker.Preview{}, err
			}
			digestParts = append(digestParts, p+"="+fileDigest)
		}
		lines = appendPreviewLines(lines, redactText(statusOut.Stdout, m.vault))
		lines = appendPreviewLines(lines, redactText(diffStatOut.Stdout, m.vault))
		return toolbroker.Preview{
			Lines:            lines,
			Digest:           computeSHA256Hex(digestParts...),
			WorkspaceTainted: tainted,
		}, nil
	}

	nameStatusOut, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"diff", "--cached", "--no-ext-diff", "--no-textconv", "--name-status"},
	})
	if err != nil {
		return toolbroker.Preview{}, err
	}
	if err := m.checkExit(&nameStatusOut, "git diff --cached --name-status"); err != nil {
		return toolbroker.Preview{}, err
	}
	if nameStatusOut.Truncated || nameStatusOut.StdoutTruncated {
		return toolbroker.Preview{}, Errorf(ErrorCodeGitFailed, "staged file list truncated during commit preview")
	}
	if strings.TrimSpace(nameStatusOut.Stdout) == "" {
		return toolbroker.Preview{Empty: true, WorkspaceTainted: tainted}, nil
	}
	statOut, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"diff", "--cached", "--no-ext-diff", "--no-textconv", "--stat"},
	})
	if err != nil {
		return toolbroker.Preview{}, err
	}
	if err := m.checkExit(&statOut, "git diff --cached --stat"); err != nil {
		return toolbroker.Preview{}, err
	}
	rawOut, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"diff", "--cached", "--no-ext-diff", "--no-textconv", "--raw", "--no-abbrev"},
	})
	if err != nil {
		return toolbroker.Preview{}, err
	}
	if err := m.checkExit(&rawOut, "git diff --cached --raw"); err != nil {
		return toolbroker.Preview{}, err
	}
	if rawOut.Truncated || rawOut.StdoutTruncated {
		return toolbroker.Preview{}, Errorf(ErrorCodeGitFailed, "staged diff output truncated during commit preview")
	}
	lines = appendPreviewLines(lines, redactText(nameStatusOut.Stdout, m.vault))
	lines = appendPreviewLines(lines, redactText(statOut.Stdout, m.vault))
	return toolbroker.Preview{
		Lines:            lines,
		Digest:           computeSHA256Hex("staged_only", repo.topLevel, headOID, args.Message, strings.TrimSpace(rawOut.Stdout)),
		WorkspaceTainted: tainted,
	}, nil
}

func (m *Module) handleCommit(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	if strings.TrimSpace(request.PreviewDigest) == "" {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodePreviewDrift, "git_commit requires a preview digest"))
	}
	var args commitArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	timeout := m.effectiveTimeout(time.Duration(m.cfg.Timeout), constraints)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if len(args.Paths) > 0 {
		if err := verifyCommitPaths(&repo, args.Paths); err != nil {
			return toolbroker.ToolResult{}, m.mapError(err)
		}
	}
	current, err := m.buildCommitPreview(ctx, &repo, &args, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if current.Empty || current.Digest != request.PreviewDigest {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodePreviewDrift, "repository state changed since approval preview"))
	}

	var cleanPaths []string
	for _, p := range args.Paths {
		clean, err := validateCommitPathspec(p, "paths")
		if err != nil {
			return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "%v", err))
		}
		cleanPaths = append(cleanPaths, clean)
	}

	var extraConfig []string
	if m.cfg.AuthorName != "" {
		extraConfig = append(extraConfig, "-c", "user.name="+m.cfg.AuthorName)
	}
	if m.cfg.AuthorEmail != "" {
		extraConfig = append(extraConfig, "-c", "user.email="+m.cfg.AuthorEmail)
	}

	effectScope := m.taintTracker.BeginEffect(ctx, request.Tainted, request.TaintSource, request.SessionID)
	var commitOut runOutput
	var runErr error
	if len(cleanPaths) > 0 {
		addOut, addErr := m.runLocal(ctx, &repo, &localRunRequest{
			Writable:       true,
			DisableHooks:   true,
			Timeout:        timeout,
			MaxOutputBytes: m.cfg.MaxOutputBytes,
			Args:           append([]string{"add", "--"}, cleanPaths...),
		})
		if addErr != nil {
			runErr = addErr
		} else if err := m.checkExit(&addOut, "git add"); err != nil {
			runErr = err
		}
	}
	if runErr == nil {
		commitArgsList := []string{"commit", "-m", args.Message}
		if len(cleanPaths) > 0 {
			commitArgsList = append(commitArgsList, "--")
			commitArgsList = append(commitArgsList, cleanPaths...)
		}
		commitOut, runErr = m.runLocal(ctx, &repo, &localRunRequest{
			Writable:       true,
			DisableHooks:   false,
			Timeout:        timeout,
			MaxOutputBytes: m.cfg.MaxOutputBytes,
			ExtraConfig:    extraConfig,
			Args:           commitArgsList,
		})
		if runErr == nil {
			runErr = m.checkExit(&commitOut, "git commit")
		}
	}
	outputTainted := m.taintTracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
	if runErr != nil {
		return toolbroker.ToolResult{}, m.mapError(runErr)
	}

	headOID, err := m.readHeadOID(ctx, &repo, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	shortSHA := headOID
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	branchName, err := m.readCurrentBranch(ctx, &repo, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	filesChanged, err := m.readCommitFiles(ctx, &repo, timeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	summary := strings.TrimSpace(redactText(commitOut.Stdout, m.vault))
	if first, _, ok := strings.Cut(summary, "\n"); ok {
		summary = strings.TrimSpace(first)
	}
	encoded, err := json.Marshal(commitResult{
		CommitSHA:    headOID,
		ShortSHA:     shortSHA,
		Branch:       branchName,
		FilesChanged: filesChanged,
		Summary:      summary,
	})
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("encode git_commit result: %w", err)
	}
	return toolbroker.ToolResult{
		Class:            toolbroker.ResultOK,
		Output:           encoded,
		Untrusted:        outputTainted,
		WorkspaceTainted: outputTainted,
	}, nil
}

func (m *Module) previewPush(ctx context.Context, request *toolbroker.ToolRequest) (toolbroker.Preview, error) {
	if request == nil {
		return toolbroker.Preview{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	var args pushArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.Preview{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	timeout := time.Duration(m.cfg.Timeout)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, timeout)
	if err != nil {
		return toolbroker.Preview{}, m.mapError(err)
	}
	preview, _, _, err := m.buildPushPreview(ctx, &repo, &args, timeout)
	if err != nil {
		return toolbroker.Preview{}, m.mapError(err)
	}
	return preview, nil
}

func (m *Module) resolveSinglePushURL(ctx context.Context, repo *resolvedRepo, remote string, timeout time.Duration) (parsedRemoteURL, error) {
	rewriteOut, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"config", "--local", "--get-regexp", `^url\..*\.(insteadOf|pushInsteadOf)$`},
	})
	if err != nil {
		return parsedRemoteURL{}, err
	}
	if rewriteOut.TimedOut {
		return parsedRemoteURL{}, Errorf(ErrorCodeGitTimedOut, "git config inspection timed out")
	}
	if rewriteOut.ExitCode == 0 && strings.TrimSpace(rewriteOut.Stdout) != "" {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "repository url insteadOf/pushInsteadOf rewrites are not permitted")
	}

	scopedOut, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"config", "--local", "--get-regexp", `^(credential(\..+)?\.helper|http\..+\.(proxy|followredirects|sslverify))$`},
	})
	if err != nil {
		return parsedRemoteURL{}, err
	}
	if scopedOut.TimedOut {
		return parsedRemoteURL{}, Errorf(ErrorCodeGitTimedOut, "git config inspection timed out")
	}
	if scopedOut.ExitCode == 0 && strings.TrimSpace(scopedOut.Stdout) != "" {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "repository credential helper or URL-scoped HTTP overrides are not permitted")
	}

	for _, key := range []string{"remote." + remote + ".url", "remote." + remote + ".pushurl"} {
		allOut, err := m.runLocal(ctx, repo, &localRunRequest{
			Writable:       false,
			DisableHooks:   true,
			Timeout:        timeout,
			MaxOutputBytes: m.cfg.MaxOutputBytes,
			Args:           []string{"config", "--get-all", "--", key},
		})
		if err != nil {
			return parsedRemoteURL{}, err
		}
		if allOut.TimedOut {
			return parsedRemoteURL{}, Errorf(ErrorCodeGitTimedOut, "git config inspection timed out")
		}
		if allOut.ExitCode == 0 {
			if len(nonEmptyLines(allOut.Stdout)) > 1 {
				return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "multi-URL remotes are not permitted")
			}
		}
	}

	remoteOut, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"remote", "get-url", "--push", "--all", "--", remote},
	})
	if err != nil {
		return parsedRemoteURL{}, err
	}
	if err := m.checkExit(&remoteOut, "git remote get-url"); err != nil {
		return parsedRemoteURL{}, Errorf(ErrorCodeInvalidArgument, "remote %q is not configured", remote)
	}
	urls := nonEmptyLines(remoteOut.Stdout)
	if len(urls) != 1 {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote %q must resolve to exactly one push URL", remote)
	}
	return parseAndValidateRemoteURL(ctx, urls[0], m.resolver)
}

func (m *Module) buildPushPreview(ctx context.Context, repo *resolvedRepo, args *pushArgs, timeout time.Duration) (toolbroker.Preview, parsedRemoteURL, string, error) {
	parsedRemote, err := m.resolveSinglePushURL(ctx, repo, args.Remote, timeout)
	if err != nil {
		return toolbroker.Preview{}, parsedRemoteURL{}, "", err
	}

	branchOut, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"rev-parse", "--verify", "refs/heads/" + args.Branch},
	})
	if err != nil {
		return toolbroker.Preview{}, parsedRemoteURL{}, "", err
	}
	if err := m.checkExit(&branchOut, "git rev-parse branch"); err != nil {
		return toolbroker.Preview{}, parsedRemoteURL{}, "", Errorf(ErrorCodeInvalidArgument, "local branch %q does not exist", args.Branch)
	}
	branchOID := strings.TrimSpace(branchOut.Stdout)

	aheadLines, hasRemoteRef := m.readAheadSummary(ctx, repo, args.Remote, args.Branch, timeout)
	lines := []string{
		"remote: " + args.Remote,
		"remote_url: " + redactText(parsedRemote.RedactedURL, m.vault),
		"branch: " + args.Branch,
		"head_oid: " + branchOID,
	}
	if !hasRemoteRef {
		lines = append(lines, "ahead: unknown (no remote-tracking ref; unverified local branch)")
	} else {
		for _, item := range aheadLines {
			lines = append(lines, "commit: "+redactText(item, m.vault))
		}
	}
	digest := computeSHA256Hex("push", repo.topLevel, args.Remote, parsedRemote.RedactedURL, args.Branch, branchOID)
	return toolbroker.Preview{
		Lines:            lines,
		Digest:           digest,
		WorkspaceTainted: m.workspaceTainted(ctx),
	}, parsedRemote, branchOID, nil
}

func (m *Module) handlePush(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "request must not be nil"))
	}
	if strings.TrimSpace(request.PreviewDigest) == "" {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodePreviewDrift, "git_push requires a preview digest"))
	}
	var args pushArgs
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodeInvalidArgument, "decode arguments"))
	}
	inspectTimeout := m.effectiveTimeout(time.Duration(m.cfg.Timeout), constraints)
	repo, err := m.resolveRequestRepo(ctx, request, args.RepoPath, inspectTimeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	current, parsedRemote, branchOID, err := m.buildPushPreview(ctx, &repo, &args, inspectTimeout)
	if err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	if current.Digest != request.PreviewDigest {
		return toolbroker.ToolResult{}, m.mapError(Errorf(ErrorCodePreviewDrift, "remote or branch state changed since approval preview"))
	}

	pushTimeout := m.effectiveTimeout(time.Duration(m.cfg.PushTimeout), constraints)
	refspec := "refs/heads/" + args.Branch + ":refs/heads/" + args.Branch
	pushArgsList := []string{"push", "--no-recurse-submodules", "--no-signed", "--receive-pack=git-receive-pack"}
	if args.SetUpstream {
		pushArgsList = append(pushArgsList, "--set-upstream")
	}
	pushArgsList = append(pushArgsList, "--", args.Remote, refspec)

	if err := validateSSHIdentityFile(m.cfg.SSHIdentityFile); err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	effectScope := m.taintTracker.BeginEffect(ctx, request.Tainted, request.TaintSource, request.SessionID)
	out, runErr := m.runner.RunPush(ctx, &pushRunRequest{
		Workspace:       repo.canonicalWorkspace,
		Subdir:          repo.subdir,
		RepoDir:         repo.repoDir,
		Unconfined:      repo.unconfined,
		CeilingDir:      repo.ceilingDir,
		Timeout:         pushTimeout,
		MaxOutputBytes:  m.cfg.MaxOutputBytes,
		SSHIdentityFile: m.cfg.SSHIdentityFile,
		ExtraConfig:     []string{"-c", "remote." + args.Remote + ".proxy="},
		Args:            pushArgsList,
	})
	outputTainted := m.taintTracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
	if runErr != nil {
		return toolbroker.ToolResult{}, m.mapError(runErr)
	}
	if err := m.checkExit(&out, "git push"); err != nil {
		return toolbroker.ToolResult{}, m.mapError(err)
	}
	combined := strings.TrimSpace(strings.TrimSpace(out.Stdout) + "\n" + strings.TrimSpace(out.Stderr))
	redactedOutput := redactText(combined, m.vault)
	encoded, err := json.Marshal(pushResult{
		Remote:    args.Remote,
		RemoteURL: redactText(parsedRemote.RedactedURL, m.vault),
		Branch:    args.Branch,
		HeadOID:   branchOID,
		Output:    redactedOutput,
	})
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("encode git_push result: %w", err)
	}
	return toolbroker.ToolResult{
		Class:            toolbroker.ResultOK,
		Output:           encoded,
		Untrusted:        true,
		WorkspaceTainted: outputTainted,
	}, nil
}

func (m *Module) readHeadOID(ctx context.Context, repo *resolvedRepo, timeout time.Duration) (string, error) {
	out, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"rev-parse", "HEAD"},
	})
	if err != nil {
		return "", err
	}
	if err := m.checkExit(&out, "git rev-parse HEAD"); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Stdout), nil
}

func (m *Module) readHeadOIDOptional(ctx context.Context, repo *resolvedRepo, timeout time.Duration) (string, error) {
	out, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"rev-parse", "--verify", "HEAD"},
	})
	if err != nil {
		return "", err
	}
	if out.ExitCode != 0 {
		return "", nil
	}
	return strings.TrimSpace(out.Stdout), nil
}

func (m *Module) readCurrentBranch(ctx context.Context, repo *resolvedRepo, timeout time.Duration) (string, error) {
	out, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"symbolic-ref", "--short", "HEAD"},
	})
	if err != nil {
		return "", err
	}
	if out.ExitCode != 0 {
		return "HEAD", nil
	}
	return strings.TrimSpace(out.Stdout), nil
}

func (m *Module) readCommitFiles(ctx context.Context, repo *resolvedRepo, timeout time.Duration) ([]string, error) {
	out, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"show", "--no-ext-diff", "--no-textconv", "--pretty=format:", "--name-only", "HEAD"},
	})
	if err != nil {
		return nil, err
	}
	if err := m.checkExit(&out, "git show --name-only"); err != nil {
		return nil, err
	}
	files := []string{}
	for _, line := range strings.Split(out.Stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			files = append(files, trimmed)
		}
	}
	return files, nil
}

func (m *Module) readAheadSummary(ctx context.Context, repo *resolvedRepo, remote, branch string, timeout time.Duration) ([]string, bool) {
	remoteRef := "refs/remotes/" + remote + "/" + branch
	refCheck, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"show-ref", "--verify", "--quiet", remoteRef},
	})
	if err != nil || refCheck.ExitCode != 0 {
		return nil, false
	}
	rangeSpec := remoteRef + "..refs/heads/" + branch
	out, err := m.runLocal(ctx, repo, &localRunRequest{
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: m.cfg.MaxOutputBytes,
		Args:           []string{"log", "-n", strconv.Itoa(maxAheadPreviewItems), "--format=%h %s", rangeSpec},
	})
	if err != nil || out.ExitCode != 0 {
		return nil, false
	}
	return nonEmptyLines(out.Stdout), true
}

func (m *Module) checkExit(out *runOutput, op string) error {
	if out.TimedOut {
		return Errorf(ErrorCodeGitTimedOut, "%s timed out", op)
	}
	if out.ExitCode != 0 {
		detail := strings.TrimSpace(redactText(out.Stderr, m.vault))
		if detail == "" {
			detail = fmt.Sprintf("%s exited with status %d", op, out.ExitCode)
		}
		if len(detail) > 512 {
			detail = capStringBytes(detail, 512)
		}
		return Errorf(ErrorCodeGitFailed, "%s", detail)
	}
	return nil
}

func (m *Module) mapError(err error) error {
	if err == nil {
		return nil
	}
	var np *toolbroker.NotPerformedError
	if errors.As(err, &np) {
		return err
	}
	if sbCode, ok := fault.CodeOf[sandbox.ErrorCode](err); ok {
		msg := redactText(err.Error(), m.vault)
		switch sbCode {
		case sandbox.ErrorCodeSandboxUnavailable, sandbox.ErrorCodeSandboxInitFailed:
			return toolbroker.NotPerformed(string(sbCode), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "%s", msg))
		case sandbox.ErrorCodeSandboxPathDenied:
			return toolbroker.NotPerformed(string(sbCode), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", msg))
		case sandbox.ErrorCodeSandboxTimeout:
			return toolbroker.Errorf(toolbroker.ResultDeadlineExceeded, "%s", msg)
		default:
			return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", msg)
		}
	}
	var coded *fault.Error[ErrorCode]
	if !errors.As(err, &coded) || coded == nil {
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "git operation failed")
	}
	detail := redactText(coded.Detail, m.vault)
	if detail == "" {
		detail = string(coded.Code)
	}
	switch coded.Code {
	case ErrorCodeInvalidArgument, ErrorCodeRepoNotFound:
		return toolbroker.NotPerformed(string(coded.Code), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", detail))
	case ErrorCodeOutsideWorkspace, ErrorCodeEgressDenied, ErrorCodePreviewDrift:
		return toolbroker.NotPerformed(string(coded.Code), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", detail))
	case ErrorCodeCapabilityUnavailable:
		return toolbroker.NotPerformed(string(coded.Code), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "%s", detail))
	case ErrorCodeGitTimedOut:
		return toolbroker.Errorf(toolbroker.ResultDeadlineExceeded, "%s", detail)
	default:
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", detail)
	}
}

func hashRepoPath(repo *resolvedRepo, repoRelPath string) (string, error) {
	candidate := filepath.Join(repo.repoDir, filepath.FromSlash(repoRelPath))
	relFromWS, err := filepath.Rel(repo.canonicalWorkspace, candidate)
	if err != nil || relFromWS == ".." || strings.HasPrefix(relFromWS, ".."+string(filepath.Separator)) {
		return "", Errorf(ErrorCodeOutsideWorkspace, "path escapes workspace")
	}
	f, err := workspace.OpenRead(repo.canonicalWorkspace, filepath.ToSlash(relFromWS))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
			return "missing", nil
		}
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return "", Errorf(ErrorCodeOutsideWorkspace, "path escapes workspace")
		}
		if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
			return "", Errorf(ErrorCodeCapabilityUnavailable, "workspace access requires Linux")
		}
		return "", Errorf(ErrorCodeGitFailed, "commit path could not be read for preview digest")
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", Errorf(ErrorCodeGitFailed, "commit path could not be hashed for preview digest")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func appendPreviewLines(dst []string, text string) []string {
	for _, raw := range strings.Split(text, "\n") {
		if len(dst) >= maxPreviewLines {
			break
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed != "" {
			dst = append(dst, trimmed)
		}
	}
	return dst
}

func nonEmptyLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
