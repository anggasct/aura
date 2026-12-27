package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	DefaultWorktreeBranchPrefix = "aura/wt/"
	maxDotGitFileBytes          = 4096
	maxWorktreeIDRunes          = 48
	maxWorktreeBaseRefLen       = 256
	defaultWorktreeTimeout      = 30 * time.Second
	defaultInspectTimeout       = 5 * time.Second
	maxInspectChangedFiles      = 64
	maxInspectDiffStatBytes     = 2048
	defaultWorktreeMinFreeBytes = 1 << 20
)

type CreateWorktreeOptions struct {
	RepoPath        string
	ConfineRoot     string
	WorktreeBaseDir string
	ID              string
	BranchPrefix    string
	BaseRef         string
	Timeout         time.Duration
	MinFreeBytes    int64
	FreeSpaceFn     func(dir string) (int64, error)
}

type GitRepoStatus struct {
	IsGitRepo   bool
	RepoRoot    string
	HasCommit   bool
	Uncommitted bool
}

func InspectGitRepo(ctx context.Context, dir string) GitRepoStatus {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return GitRepoStatus{}
	}
	topRaw, err := runGitHelper(ctx, trimmed, defaultInspectTimeout, "rev-parse", "--show-toplevel")
	if err != nil {
		return GitRepoStatus{}
	}
	repoRoot, evalErr := filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(topRaw)))
	if evalErr != nil {
		repoRoot = filepath.Clean(strings.TrimSpace(topRaw))
	}
	status := GitRepoStatus{
		IsGitRepo: true,
		RepoRoot:  repoRoot,
	}
	if _, headErr := runGitHelper(ctx, repoRoot, defaultInspectTimeout, "rev-parse", "--verify", "HEAD^{commit}"); headErr == nil {
		status.HasCommit = true
	}
	if porcelain, sErr := runGitHelper(ctx, repoRoot, defaultInspectTimeout, "status", "--porcelain=v1"); sErr == nil && strings.TrimSpace(porcelain) != "" {
		status.Uncommitted = true
	}
	return status
}

func existingAncestor(dir string) string {
	cur := filepath.Clean(strings.TrimSpace(dir))
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

func checkWorktreeDiskSpace(baseDir string, minFreeBytes int64, freeSpaceFn func(string) (int64, error)) error {
	minBytes := minFreeBytes
	if minBytes <= 0 {
		minBytes = defaultWorktreeMinFreeBytes
	}
	fn := freeSpaceFn
	if fn == nil {
		fn = freeDiskBytes
	}
	probeDir := existingAncestor(baseDir)
	free, err := fn(probeDir)
	if err != nil {
		if fault.HasCode(err, ErrorCodeUnsupported) {
			return nil
		}
		if isNoSpaceError(err) {
			return fault.Wrap(ErrorCodeWorktreeNoSpace, "insufficient disk space to create git worktree", err)
		}
		return nil
	}
	if free < minBytes {
		return fault.New(ErrorCodeWorktreeNoSpace, "insufficient disk space to create git worktree")
	}
	return nil
}

func isNoSpaceError(err error) bool {
	if err == nil {
		return false
	}
	if isNoSpaceSysError(err) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "no space left on device") || strings.Contains(lower, "enospc")
}

type WorktreeInfo struct {
	Path         string
	Branch       string
	RepoRoot     string
	CommonGitDir string
	BaseCommit   string
}

type WorktreeSummary struct {
	Path         string   `json:"worktree_path,omitempty"`
	Branch       string   `json:"worktree_branch,omitempty"`
	ChangedFiles []string `json:"changed_files,omitempty"`
	CommitsAhead int      `json:"commits_ahead,omitempty"`
	Dirty        bool     `json:"dirty,omitempty"`
	DiffStat     string   `json:"diff_stat,omitempty"`
}

func ResolveWorktreeCommonGitDir(worktreeDir string) (string, bool) {
	trimmed := strings.TrimSpace(worktreeDir)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return "", false
	}
	cleanDir := filepath.Clean(trimmed)
	dotGitPath := filepath.Join(cleanDir, ".git")
	info, err := os.Lstat(dotGitPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxDotGitFileBytes {
		return "", false
	}
	dirRoot, err := os.OpenRoot(cleanDir)
	if err != nil {
		return "", false
	}
	raw, err := dirRoot.ReadFile(".git")
	_ = dirRoot.Close()
	if err != nil || len(raw) > maxDotGitFileBytes {
		return "", false
	}
	line := strings.TrimSpace(string(raw))
	const prefix = "gitdir:"
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}
	gitDirRaw := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if gitDirRaw == "" || strings.ContainsRune(gitDirRaw, 0) {
		return "", false
	}
	if !filepath.IsAbs(gitDirRaw) {
		gitDirRaw = filepath.Join(cleanDir, gitDirRaw)
	}
	gitDir, err := filepath.EvalSymlinks(filepath.Clean(gitDirRaw))
	if err != nil {
		return "", false
	}
	gitRoot, err := os.OpenRoot(gitDir)
	if err != nil {
		return "", false
	}
	commonInfo, err := gitRoot.Lstat("commondir")
	if err != nil || !commonInfo.Mode().IsRegular() || commonInfo.Size() <= 0 || commonInfo.Size() > maxDotGitFileBytes {
		_ = gitRoot.Close()
		return "", false
	}
	commonRaw, err := gitRoot.ReadFile("commondir")
	_ = gitRoot.Close()
	if err != nil || len(commonRaw) > maxDotGitFileBytes {
		return "", false
	}
	commonRel := strings.TrimSpace(string(commonRaw))
	if commonRel == "" || strings.ContainsRune(commonRel, 0) {
		return "", false
	}
	commonCandidate := commonRel
	if !filepath.IsAbs(commonCandidate) {
		commonCandidate = filepath.Join(gitDir, commonRel)
	}
	commonDir, err := filepath.EvalSymlinks(filepath.Clean(commonCandidate))
	if err != nil {
		return "", false
	}
	commonRoot, err := os.OpenRoot(commonDir)
	if err != nil {
		return "", false
	}
	_ = commonRoot.Close()
	rel, err := filepath.Rel(commonDir, gitDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return commonDir, true
}

func ValidateWorktreeBaseRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > maxWorktreeBaseRefLen {
		return errors.New("workspace: base_ref exceeds maximum length")
	}
	if strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, ".") || strings.HasSuffix(trimmed, ".lock") {
		return errors.New("workspace: base_ref has invalid git ref syntax")
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f {
			return errors.New("workspace: base_ref contains control or whitespace characters")
		}
		switch r {
		case '~', '^', ':', '?', '*', '[', '\\':
			return errors.New("workspace: base_ref contains disallowed characters")
		}
	}
	if strings.Contains(trimmed, "..") || strings.Contains(trimmed, "@{") || strings.Contains(trimmed, "//") {
		return errors.New("workspace: base_ref contains disallowed sequence")
	}
	return nil
}

func SanitizeWorktreeID(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), maxWorktreeIDRunes))
	for _, r := range trimmed {
		if b.Len() >= maxWorktreeIDRunes {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	cleaned := strings.Trim(b.String(), ".-")
	cleaned = strings.ReplaceAll(cleaned, "..", "-")
	return cleaned
}

func CreateWorktree(ctx context.Context, opts *CreateWorktreeOptions) (WorktreeInfo, error) {
	if ctx == nil {
		return WorktreeInfo{}, errors.New("workspace: context must not be nil")
	}
	if opts == nil {
		return WorktreeInfo{}, errors.New("workspace: options must not be nil")
	}
	repoPath := strings.TrimSpace(opts.RepoPath)
	if repoPath == "" || !filepath.IsAbs(repoPath) {
		return WorktreeInfo{}, errors.New("workspace: repo_path must be an absolute path")
	}
	baseDir := strings.TrimSpace(opts.WorktreeBaseDir)
	if baseDir == "" || !filepath.IsAbs(baseDir) {
		return WorktreeInfo{}, errors.New("workspace: worktree base directory must be an absolute path")
	}
	safeID := SanitizeWorktreeID(opts.ID)
	if safeID == "" {
		return WorktreeInfo{}, errors.New("workspace: worktree id must not be empty")
	}
	if err := ValidateWorktreeBaseRef(opts.BaseRef); err != nil {
		return WorktreeInfo{}, err
	}
	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	}
	prefix := strings.TrimSpace(opts.BranchPrefix)
	if prefix == "" {
		prefix = DefaultWorktreeBranchPrefix
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultWorktreeTimeout
	}

	topRaw, err := runGitHelper(ctx, repoPath, timeout, "rev-parse", "--show-toplevel")
	if err != nil {
		return WorktreeInfo{}, fault.Wrap(ErrorCodeWorktreeFailed, "workspace: repo_path is not a git repository", err)
	}
	repoRoot, err := filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(topRaw)))
	if err != nil {
		repoRoot = filepath.Clean(strings.TrimSpace(topRaw))
	}
	if confine := strings.TrimSpace(opts.ConfineRoot); confine != "" {
		canonConfine, cErr := CanonicalizePath(confine)
		if cErr != nil || !IsPathWithin(canonConfine, repoRoot) {
			return WorktreeInfo{}, fault.New(ErrorCodeOutside, "workspace: git repository root escapes the confined workspace")
		}
	}

	baseCommitRaw, err := runGitHelper(ctx, repoRoot, timeout, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		if _, headErr := runGitHelper(ctx, repoRoot, timeout, "rev-parse", "--verify", "HEAD^{commit}"); headErr != nil {
			return WorktreeInfo{}, fault.Wrap(ErrorCodeWorktreeNoCommit, "workspace: repository has no commits yet", err)
		}
		return WorktreeInfo{}, fault.Wrap(ErrorCodeWorktreeFailed, fmt.Sprintf("workspace: base_ref %q could not be resolved", baseRef), err)
	}
	baseCommit := strings.TrimSpace(baseCommitRaw)

	if err := checkWorktreeDiskSpace(baseDir, opts.MinFreeBytes, opts.FreeSpaceFn); err != nil {
		return WorktreeInfo{}, err
	}
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		if isNoSpaceError(err) {
			return WorktreeInfo{}, fault.Wrap(ErrorCodeWorktreeNoSpace, "workspace: insufficient disk space for worktree directory", err)
		}
		return WorktreeInfo{}, fault.Wrap(ErrorCodeWorktreeFailed, "workspace: create worktree base directory", err)
	}
	canonicalBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		canonicalBase = filepath.Clean(baseDir)
	}
	wtPath := filepath.Join(canonicalBase, safeID)
	branch := prefix + safeID

	if _, err := runGitHelper(ctx, repoRoot, timeout, "worktree", "add", "-b", branch, wtPath, baseCommit); err != nil {
		if isNoSpaceError(err) {
			return WorktreeInfo{}, fault.Wrap(ErrorCodeWorktreeNoSpace, "workspace: insufficient disk space to create git worktree", err)
		}
		return WorktreeInfo{}, fault.Wrap(ErrorCodeWorktreeFailed, "workspace: create git worktree", err)
	}
	canonicalWT, err := filepath.EvalSymlinks(wtPath)
	if err != nil {
		canonicalWT = wtPath
	}
	commonGitDir, ok := ResolveWorktreeCommonGitDir(canonicalWT)
	if !ok {
		_ = RemoveWorktree(context.WithoutCancel(ctx), repoRoot, canonicalWT, branch, true)
		return WorktreeInfo{}, errors.New("workspace: created worktree lacks valid common git directory")
	}
	return WorktreeInfo{
		Path:         canonicalWT,
		Branch:       branch,
		RepoRoot:     repoRoot,
		CommonGitDir: commonGitDir,
		BaseCommit:   baseCommit,
	}, nil
}

func EnsureWorktree(ctx context.Context, opts *CreateWorktreeOptions) (info WorktreeInfo, created bool, err error) {
	if ctx == nil {
		return WorktreeInfo{}, false, errors.New("workspace: context must not be nil")
	}
	if opts == nil {
		return WorktreeInfo{}, false, errors.New("workspace: options must not be nil")
	}
	repoPath := strings.TrimSpace(opts.RepoPath)
	if repoPath == "" || !filepath.IsAbs(repoPath) {
		return WorktreeInfo{}, false, errors.New("workspace: repo_path must be an absolute path")
	}
	baseDir := strings.TrimSpace(opts.WorktreeBaseDir)
	if baseDir == "" || !filepath.IsAbs(baseDir) {
		return WorktreeInfo{}, false, errors.New("workspace: worktree base directory must be an absolute path")
	}
	safeID := SanitizeWorktreeID(opts.ID)
	if safeID == "" {
		return WorktreeInfo{}, false, errors.New("workspace: worktree id must not be empty")
	}
	if err := ValidateWorktreeBaseRef(opts.BaseRef); err != nil {
		return WorktreeInfo{}, false, err
	}
	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	}
	prefix := strings.TrimSpace(opts.BranchPrefix)
	if prefix == "" {
		prefix = DefaultWorktreeBranchPrefix
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultWorktreeTimeout
	}

	topRaw, err := runGitHelper(ctx, repoPath, timeout, "rev-parse", "--show-toplevel")
	if err != nil {
		return WorktreeInfo{}, false, fault.Wrap(ErrorCodeWorktreeFailed, "workspace: repo_path is not a git repository", err)
	}
	repoRoot, err := filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(topRaw)))
	if err != nil {
		repoRoot = filepath.Clean(strings.TrimSpace(topRaw))
	}
	if confine := strings.TrimSpace(opts.ConfineRoot); confine != "" {
		canonConfine, cErr := CanonicalizePath(confine)
		if cErr != nil || !IsPathWithin(canonConfine, repoRoot) {
			return WorktreeInfo{}, false, fault.New(ErrorCodeOutside, "workspace: git repository root escapes the confined workspace")
		}
	}
	baseCommitRaw, err := runGitHelper(ctx, repoRoot, timeout, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		if _, headErr := runGitHelper(ctx, repoRoot, timeout, "rev-parse", "--verify", "HEAD^{commit}"); headErr != nil {
			return WorktreeInfo{}, false, fault.Wrap(ErrorCodeWorktreeNoCommit, "workspace: repository has no commits yet", err)
		}
		return WorktreeInfo{}, false, fault.Wrap(ErrorCodeWorktreeFailed, fmt.Sprintf("workspace: base_ref %q could not be resolved", baseRef), err)
	}
	baseCommit := strings.TrimSpace(baseCommitRaw)

	if err := checkWorktreeDiskSpace(baseDir, opts.MinFreeBytes, opts.FreeSpaceFn); err != nil {
		return WorktreeInfo{}, false, err
	}
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		if isNoSpaceError(err) {
			return WorktreeInfo{}, false, fault.Wrap(ErrorCodeWorktreeNoSpace, "workspace: insufficient disk space for worktree directory", err)
		}
		return WorktreeInfo{}, false, fault.Wrap(ErrorCodeWorktreeFailed, "workspace: create worktree base directory", err)
	}
	canonicalBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		canonicalBase = filepath.Clean(baseDir)
	}
	wtPath := filepath.Join(canonicalBase, safeID)
	branch := prefix + safeID

	if statInfo, statErr := os.Lstat(wtPath); statErr == nil {
		if !statInfo.IsDir() {
			return WorktreeInfo{}, false, errors.New("workspace: existing worktree path is not a directory")
		}
		canonicalWT, evalErr := filepath.EvalSymlinks(wtPath)
		if evalErr != nil {
			return WorktreeInfo{}, false, fmt.Errorf("workspace: resolve existing worktree path: %w", evalErr)
		}
		commonGitDir, ok := ResolveWorktreeCommonGitDir(canonicalWT)
		if !ok {
			return WorktreeInfo{}, false, errors.New("workspace: existing path is not a valid git worktree")
		}
		repoCommonRaw, commonErr := runGitHelper(ctx, repoRoot, timeout, "rev-parse", "--git-common-dir")
		if commonErr != nil {
			return WorktreeInfo{}, false, fmt.Errorf("workspace: resolve repo common git dir: %w", commonErr)
		}
		repoCommonCandidate := strings.TrimSpace(repoCommonRaw)
		if !filepath.IsAbs(repoCommonCandidate) {
			repoCommonCandidate = filepath.Join(repoRoot, repoCommonCandidate)
		}
		repoCommonDir, evalRepoErr := filepath.EvalSymlinks(filepath.Clean(repoCommonCandidate))
		if evalRepoErr != nil {
			repoCommonDir = filepath.Clean(repoCommonCandidate)
		}
		if commonGitDir != repoCommonDir {
			return WorktreeInfo{}, false, errors.New("workspace: existing worktree belongs to a different repository")
		}
		headBranchRaw, brErr := runGitHelper(ctx, canonicalWT, timeout, "rev-parse", "--abbrev-ref", "HEAD")
		if brErr != nil {
			return WorktreeInfo{}, false, fmt.Errorf("workspace: inspect existing worktree branch: %w", brErr)
		}
		if strings.TrimSpace(headBranchRaw) != branch {
			return WorktreeInfo{}, false, errors.New("workspace: existing worktree branch does not match")
		}
		return WorktreeInfo{
			Path:         canonicalWT,
			Branch:       branch,
			RepoRoot:     repoRoot,
			CommonGitDir: commonGitDir,
			BaseCommit:   baseCommit,
		}, false, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return WorktreeInfo{}, false, fmt.Errorf("workspace: stat worktree path: %w", statErr)
	}

	createdInfo, err := CreateWorktree(ctx, opts)
	if err != nil {
		return WorktreeInfo{}, false, err
	}
	return createdInfo, true, nil
}

func WorktreeDigestState(ctx context.Context, repoRoot, worktreePath, branchName string) (headCommit, uncommittedDigest string, err error) {
	if ctx == nil {
		return "", "", errors.New("workspace: context must not be nil")
	}
	trimmedRepo := strings.TrimSpace(repoRoot)
	trimmedWT := strings.TrimSpace(worktreePath)
	trimmedBranch := strings.TrimSpace(branchName)
	if trimmedBranch == "" {
		return "", "", errors.New("workspace: branch name is required")
	}
	if trimmedWT != "" && filepath.IsAbs(trimmedWT) {
		if info, statErr := os.Stat(trimmedWT); statErr == nil && info.IsDir() {
			headRaw, headErr := runGitHelper(ctx, trimmedWT, defaultInspectTimeout, "rev-parse", "--verify", "HEAD")
			if headErr != nil {
				return "", "", fmt.Errorf("workspace: resolve worktree head commit: %w", headErr)
			}
			headCommit = strings.TrimSpace(headRaw)
			statusRaw, statusErr := runGitHelper(ctx, trimmedWT, defaultInspectTimeout, "status", "--porcelain=v1")
			if statusErr != nil {
				return "", "", fmt.Errorf("workspace: read worktree status: %w", statusErr)
			}
			diffRaw, diffErr := runGitHelper(ctx, trimmedWT, defaultWorktreeTimeout, "diff", "HEAD")
			if diffErr != nil {
				return "", "", fmt.Errorf("workspace: read worktree uncommitted diff: %w", diffErr)
			}
			h := sha256.New()
			_, _ = h.Write([]byte(statusRaw))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(diffRaw))
			for _, line := range strings.Split(statusRaw, "\n") {
				if !strings.HasPrefix(line, "?? ") || len(line) <= 3 {
					continue
				}
				rel := strings.TrimSpace(line[3:])
				if rel == "" {
					continue
				}
				root, openErr := os.OpenRoot(trimmedWT)
				if openErr != nil {
					continue
				}
				raw, readErr := root.ReadFile(rel)
				_ = root.Close()
				_, _ = h.Write([]byte{0})
				_, _ = h.Write([]byte(rel))
				_, _ = h.Write([]byte{0})
				if readErr == nil {
					_, _ = h.Write(raw)
				}
			}
			return headCommit, hex.EncodeToString(h.Sum(nil)), nil
		}
	}
	if trimmedRepo == "" || !filepath.IsAbs(trimmedRepo) {
		return "", "", errors.New("workspace: repo root is required when worktree directory is absent")
	}
	headRaw, headErr := runGitHelper(ctx, trimmedRepo, defaultInspectTimeout, "rev-parse", "--verify", "refs/heads/"+trimmedBranch)
	if headErr != nil {
		return "", "", fmt.Errorf("workspace: resolve branch head commit: %w", headErr)
	}
	emptyHash := sha256.Sum256(nil)
	return strings.TrimSpace(headRaw), hex.EncodeToString(emptyHash[:]), nil
}

func InspectWorktree(ctx context.Context, worktreePath, baseRef string) (WorktreeSummary, error) {
	trimmed := strings.TrimSpace(worktreePath)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return WorktreeSummary{}, errors.New("workspace: worktree path must be absolute")
	}
	summary := WorktreeSummary{Path: filepath.Clean(trimmed)}
	branchRaw, err := runGitHelper(ctx, trimmed, defaultInspectTimeout, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return WorktreeSummary{}, err
	}
	summary.Branch = strings.TrimSpace(branchRaw)

	seen := make(map[string]struct{})
	addFile := func(name string) {
		clean := strings.TrimSpace(name)
		if clean == "" {
			return
		}
		if _, exists := seen[clean]; exists {
			return
		}
		if len(summary.ChangedFiles) >= maxInspectChangedFiles {
			return
		}
		seen[clean] = struct{}{}
		summary.ChangedFiles = append(summary.ChangedFiles, clean)
	}

	statusRaw, err := runGitHelper(ctx, trimmed, defaultInspectTimeout, "status", "--porcelain=v1")
	if err == nil {
		for _, line := range strings.Split(statusRaw, "\n") {
			if len(line) < 4 {
				continue
			}
			summary.Dirty = true
			addFile(line[3:])
		}
	}

	diffStat := ""
	if base := strings.TrimSpace(baseRef); base != "" && ValidateWorktreeBaseRef(base) == nil {
		if countRaw, countErr := runGitHelper(ctx, trimmed, defaultInspectTimeout, "rev-list", "--count", base+"..HEAD"); countErr == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(countRaw)); convErr == nil && n > 0 {
				summary.CommitsAhead = n
			}
		}
		if summary.CommitsAhead > 0 {
			if filesRaw, filesErr := runGitHelper(ctx, trimmed, defaultInspectTimeout, "diff", "--name-only", base+"..HEAD"); filesErr == nil {
				for _, line := range strings.Split(filesRaw, "\n") {
					addFile(line)
				}
			}
			if statRaw, statErr := runGitHelper(ctx, trimmed, defaultInspectTimeout, "diff", "--stat", base+"..HEAD"); statErr == nil {
				diffStat = strings.TrimSpace(statRaw)
			}
		}
	}
	if summary.Dirty {
		if dirtyStat, statErr := runGitHelper(ctx, trimmed, defaultInspectTimeout, "diff", "--stat", "HEAD"); statErr == nil {
			trimmedDirty := strings.TrimSpace(dirtyStat)
			if trimmedDirty != "" {
				if diffStat != "" {
					diffStat += "\n" + trimmedDirty
				} else {
					diffStat = trimmedDirty
				}
			}
		}
	}
	summary.DiffStat = truncateUTF8(diffStat, maxInspectDiffStatBytes)
	return summary, nil
}

func RemoveWorktree(ctx context.Context, repoRoot, worktreePath, branchName string, deleteBranch bool) error {
	_, _, err := RemoveWorktreeDetailed(ctx, repoRoot, worktreePath, branchName, deleteBranch)
	return err
}

func RemoveWorktreeDetailed(ctx context.Context, repoRoot, worktreePath, branchName string, deleteBranch bool) (removedWorktree, deletedBranch bool, err error) {
	if ctx == nil {
		return false, false, errors.New("workspace: context must not be nil")
	}
	trimmedRepo := strings.TrimSpace(repoRoot)
	trimmedWT := strings.TrimSpace(worktreePath)
	if trimmedRepo == "" || trimmedWT == "" {
		return false, false, nil
	}
	wtExisted := false
	if _, statErr := os.Stat(trimmedWT); statErr == nil {
		wtExisted = true
	}
	var firstErr error
	if _, rmErr := runGitHelper(ctx, trimmedRepo, defaultWorktreeTimeout, "worktree", "remove", "--force", trimmedWT); rmErr != nil {
		firstErr = rmErr
		if removeErr := os.RemoveAll(trimmedWT); removeErr == nil {
			_, _ = runGitHelper(ctx, trimmedRepo, defaultWorktreeTimeout, "worktree", "prune")
			firstErr = nil
			removedWorktree = wtExisted
		}
	} else {
		removedWorktree = wtExisted
	}
	trimmedBranch := strings.TrimSpace(branchName)
	if deleteBranch && strings.HasPrefix(trimmedBranch, DefaultWorktreeBranchPrefix) {
		if _, brErr := runGitHelper(ctx, trimmedRepo, defaultWorktreeTimeout, "branch", "-D", trimmedBranch); brErr == nil {
			deletedBranch = true
		} else if firstErr == nil {
			if _, verifyErr := runGitHelper(ctx, trimmedRepo, defaultInspectTimeout, "rev-parse", "--verify", "refs/heads/"+trimmedBranch); verifyErr == nil {
				firstErr = brErr
			}
		}
	}
	return removedWorktree, deletedBranch, firstErr
}

func hardenedGitEnv() []string {
	pathEnv := os.Getenv("PATH")
	if strings.TrimSpace(pathEnv) == "" {
		pathEnv = "/usr/bin:/bin"
	}
	return []string{
		"PATH=" + pathEnv,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"LC_ALL=C",
	}
}

func runGitHelper(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullArgs := make([]string, 0, len(args)+10)
	fullArgs = append(fullArgs,
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "core.quotePath=false",
	)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(runCtx, "git", fullArgs...)
	cmd.Env = hardenedGitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, truncateUTF8(msg, 256))
	}
	return stdout.String(), nil
}

func runGitDirHelper(ctx context.Context, gitDir string, timeout time.Duration, args ...string) (string, error) {
	out, err := runGitDirBytes(ctx, gitDir, timeout, args...)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func runGitDirBytes(ctx context.Context, gitDir string, timeout time.Duration, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullArgs := make([]string, 0, len(args)+10)
	fullArgs = append(fullArgs,
		"--git-dir="+gitDir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "core.quotePath=false",
	)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(runCtx, "git", fullArgs...)
	cmd.Env = hardenedGitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, truncateUTF8(msg, 256))
	}
	return stdout.Bytes(), nil
}

func newGitFastImportCmd(ctx context.Context, shadowRepo string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git",
		"--git-dir="+shadowRepo,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "core.quotePath=false",
		"fast-import", "--quiet",
	)
	cmd.Env = hardenedGitEnv()
	return cmd
}

func truncateUTF8(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	end := limit
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
}
