package child

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	WorkspaceModeShared   = "shared"
	WorkspaceModeWorktree = "worktree"

	maxRepoPathRunes = 512
	maxBaseRefRunes  = 256
)

type UnconfinedFunc func(ctx context.Context, class principal.Class, origin turn.Origin) bool

type WorktreeRequest struct {
	WorkspaceMode string
	WorkspaceRoot string
	RepoPath      string
	BaseRef       string
	Unconfined    bool
}

type WorktreeManager struct {
	DefaultWorkspace string
	WorktreeBaseDir  string
	MinFreeBytes     int64
	FreeSpaceFn      func(dir string) (int64, error)
}

func ValidateWorkspaceModeArgs(mode, repoPath, baseRef string) error {
	trimmedMode := strings.TrimSpace(mode)
	switch trimmedMode {
	case WorkspaceModeShared:
		if strings.TrimSpace(baseRef) != "" {
			return Errorf(ErrorCodeChildInvalid, `argument "base_ref" cannot be used with workspace_mode="shared"`)
		}
		if len(repoPath) > maxRepoPathRunes || strings.ContainsRune(repoPath, 0) {
			return Errorf(ErrorCodeChildInvalid, "repo_path is invalid")
		}
		return nil
	case "", WorkspaceModeWorktree:
		if len(repoPath) > maxRepoPathRunes || strings.ContainsRune(repoPath, 0) {
			return Errorf(ErrorCodeChildInvalid, "repo_path is invalid")
		}
		if len(baseRef) > maxBaseRefRunes {
			return Errorf(ErrorCodeChildInvalid, "base_ref exceeds maximum length")
		}
		if err := workspace.ValidateWorktreeBaseRef(baseRef); err != nil {
			return Errorf(ErrorCodeChildInvalid, "%v", err)
		}
		return nil
	default:
		return Errorf(ErrorCodeChildInvalid, `workspace_mode must be "shared" or "worktree"`)
	}
}

func (m *WorktreeManager) Enabled() bool {
	return m != nil && filepath.IsAbs(strings.TrimSpace(m.WorktreeBaseDir))
}

func (m *WorktreeManager) ResolveRepoPath(rawRepoPath string, unconfined bool) (string, error) {
	if !m.Enabled() {
		return "", Errorf(ErrorCodeChildUnavailable, "worktree isolation is unavailable")
	}
	trimmed := strings.TrimSpace(rawRepoPath)
	defaultWS := strings.TrimSpace(m.DefaultWorkspace)
	if trimmed == "" {
		if defaultWS == "" || !filepath.IsAbs(defaultWS) {
			return "", Errorf(ErrorCodeChildInvalid, "repo_path is required when default workspace is not configured")
		}
		return filepath.Clean(defaultWS), nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", Errorf(ErrorCodeChildInvalid, "repo_path must not contain NUL bytes")
	}
	if unconfined {
		candidate := trimmed
		if !filepath.IsAbs(candidate) {
			if defaultWS == "" || !filepath.IsAbs(defaultWS) {
				return "", Errorf(ErrorCodeChildInvalid, "relative repo_path requires a configured workspace")
			}
			candidate = filepath.Join(defaultWS, filepath.FromSlash(candidate))
		}
		candidate = filepath.Clean(candidate)
		info, err := os.Stat(candidate)
		if err != nil || !info.IsDir() {
			return "", Errorf(ErrorCodeChildInvalid, "repo_path does not name an existing directory")
		}
		return candidate, nil
	}
	if defaultWS == "" || !filepath.IsAbs(defaultWS) {
		return "", Errorf(ErrorCodeChildUnavailable, "configured workspace root is unavailable")
	}
	canonicalWS, err := filepath.EvalSymlinks(defaultWS)
	if err != nil {
		return "", Errorf(ErrorCodeChildUnavailable, "configured workspace root could not be resolved")
	}
	var candidate string
	if trimmed == "." {
		candidate = canonicalWS
	} else {
		if err := workspace.ValidateRelative(trimmed); err != nil {
			return "", Errorf(ErrorCodeChildForbidden, "repo_path must stay within the workspace")
		}
		candidate = filepath.Join(canonicalWS, filepath.FromSlash(trimmed))
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", Errorf(ErrorCodeChildInvalid, "repo_path does not name an existing workspace directory")
	}
	rel, err := filepath.Rel(canonicalWS, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", Errorf(ErrorCodeChildForbidden, "repo_path escapes the workspace")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", Errorf(ErrorCodeChildInvalid, "repo_path does not name a directory")
	}
	return resolved, nil
}

func (m *WorktreeManager) Provision(ctx context.Context, childID string, req WorktreeRequest) (workspace.WorktreeInfo, error) {
	if err := ValidateWorkspaceModeArgs(req.WorkspaceMode, req.RepoPath, req.BaseRef); err != nil {
		return workspace.WorktreeInfo{}, err
	}
	if strings.TrimSpace(req.WorkspaceMode) != WorkspaceModeWorktree {
		return workspace.WorktreeInfo{}, nil
	}
	resolver := m
	if root := strings.TrimSpace(req.WorkspaceRoot); root != "" && filepath.IsAbs(root) {
		copied := *m
		copied.DefaultWorkspace = filepath.Clean(root)
		resolver = &copied
	}
	repoPath, err := resolver.ResolveRepoPath(req.RepoPath, req.Unconfined)
	if err != nil {
		return workspace.WorktreeInfo{}, err
	}
	confineRoot := ""
	if !req.Unconfined || strings.TrimSpace(req.WorkspaceRoot) != "" {
		confineRoot = resolver.DefaultWorkspace
	}
	info, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        repoPath,
		ConfineRoot:     confineRoot,
		WorktreeBaseDir: m.WorktreeBaseDir,
		ID:              childID,
		BaseRef:         req.BaseRef,
		MinFreeBytes:    m.MinFreeBytes,
		FreeSpaceFn:     m.FreeSpaceFn,
	})
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return workspace.WorktreeInfo{}, Wrapf(ErrorCodeChildForbidden, err, "%v", err)
		}
		return workspace.WorktreeInfo{}, Wrapf(ErrorCodeChildInvalid, err, "%v", err)
	}
	return info, nil
}

func (m *WorktreeManager) Ensure(ctx context.Context, childID string, req WorktreeRequest) (info workspace.WorktreeInfo, created bool, err error) {
	if err := ValidateWorkspaceModeArgs(req.WorkspaceMode, req.RepoPath, req.BaseRef); err != nil {
		return workspace.WorktreeInfo{}, false, err
	}
	if strings.TrimSpace(req.WorkspaceMode) != WorkspaceModeWorktree {
		return workspace.WorktreeInfo{}, false, nil
	}
	resolver := m
	if root := strings.TrimSpace(req.WorkspaceRoot); root != "" && filepath.IsAbs(root) {
		copied := *m
		copied.DefaultWorkspace = filepath.Clean(root)
		resolver = &copied
	}
	repoPath, err := resolver.ResolveRepoPath(req.RepoPath, req.Unconfined)
	if err != nil {
		return workspace.WorktreeInfo{}, false, err
	}
	confineRoot := ""
	if !req.Unconfined || strings.TrimSpace(req.WorkspaceRoot) != "" {
		confineRoot = resolver.DefaultWorkspace
	}
	info, created, err = workspace.EnsureWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        repoPath,
		ConfineRoot:     confineRoot,
		WorktreeBaseDir: m.WorktreeBaseDir,
		ID:              childID,
		BaseRef:         req.BaseRef,
		MinFreeBytes:    m.MinFreeBytes,
		FreeSpaceFn:     m.FreeSpaceFn,
	})
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return workspace.WorktreeInfo{}, false, Wrapf(ErrorCodeChildForbidden, err, "%v", err)
		}
		return workspace.WorktreeInfo{}, false, Wrapf(ErrorCodeChildInvalid, err, "%v", err)
	}
	return info, created, nil
}

func (m *WorktreeManager) Inspect(ctx context.Context, run *Run) *workspace.WorktreeSummary {
	if run == nil || strings.TrimSpace(run.WorkspaceRoot) == "" {
		return nil
	}
	summary, err := workspace.InspectWorktree(ctx, run.WorkspaceRoot, run.WorktreeBaseCommit)
	if err != nil {
		return &workspace.WorktreeSummary{
			Path:   run.WorkspaceRoot,
			Branch: run.WorktreeBranch,
		}
	}
	if summary.Branch == "" {
		summary.Branch = run.WorktreeBranch
	}
	return &summary
}

func (m *WorktreeManager) CleanupAfterCancel(ctx context.Context, run *Run) error {
	if run == nil || strings.TrimSpace(run.WorkspaceRoot) == "" || strings.TrimSpace(run.WorktreeRepo) == "" {
		return nil
	}
	deleteBranch := true
	if summary, err := workspace.InspectWorktree(ctx, run.WorkspaceRoot, run.WorktreeBaseCommit); err == nil && summary.CommitsAhead > 0 {
		deleteBranch = false
	}
	return workspace.RemoveWorktree(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, deleteBranch)
}

func (m *WorktreeManager) CleanupAfterFinish(ctx context.Context, run *Run) error {
	if run == nil || strings.TrimSpace(run.WorkspaceRoot) == "" || strings.TrimSpace(run.WorktreeRepo) == "" {
		return nil
	}
	if _, statErr := os.Stat(run.WorkspaceRoot); os.IsNotExist(statErr) {
		return nil
	}
	summary, err := workspace.InspectWorktree(ctx, run.WorkspaceRoot, run.WorktreeBaseCommit)
	if err != nil {
		return err
	}
	if summary.Dirty {
		return nil
	}
	deleteBranch := summary.CommitsAhead == 0
	return workspace.RemoveWorktree(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, deleteBranch)
}

func AllowWorktreeUnconfined(ctx context.Context, fn UnconfinedFunc, class principal.Class, origin turn.Origin) bool {
	if fn == nil || !security.OwnerEligible(class, origin) {
		return false
	}
	return fn(ctx, class, origin)
}
