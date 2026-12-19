package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	HarvestStrategyFF         = "ff"
	HarvestStrategySquash     = "squash"
	HarvestStrategyMerge      = "merge"
	HarvestStrategyCherryPick = "cherry-pick"

	DefaultDiffMaxBytes = 32768
	MinDiffMaxBytes     = 1024
	MaxDiffMaxBytes     = 65536
)

type DiffOptions struct {
	StatOnly bool
	MaxBytes int
}

type WorktreeDiff struct {
	Branch       string   `json:"branch"`
	BaseCommit   string   `json:"base_commit"`
	CommitsAhead int      `json:"commits_ahead"`
	Dirty        bool     `json:"dirty"`
	ChangedFiles []string `json:"changed_files"`
	DiffStat     string   `json:"diff_stat"`
	Patch        string   `json:"patch"`
	Truncated    bool     `json:"truncated"`
}

type HarvestWorktreeOptions struct {
	RepoRoot        string
	WorktreePath    string
	BranchName      string
	BaseCommit      string
	Strategy        string
	CommitMessage   string
	AllowDirtyChild bool
	Timeout         time.Duration
}

type HarvestResult struct {
	CommitOID     string   `json:"commit_oid"`
	Strategy      string   `json:"strategy"`
	CommitsMerged int      `json:"commits_merged"`
	ChangedFiles  []string `json:"changed_files"`
}

type HarvestConflictError struct {
	ConflictedFiles []string
	Cause           error
}

func (e *HarvestConflictError) Error() string {
	if len(e.ConflictedFiles) == 0 {
		return "workspace harvest conflicted and was rolled back"
	}
	return fmt.Sprintf("workspace harvest conflicted on %d file(s) and was rolled back", len(e.ConflictedFiles))
}

func (e *HarvestConflictError) Unwrap() error {
	return fault.Wrap(ErrorCodeHarvestConflict, e.Error(), e.Cause)
}

func ValidateHarvestBranch(branchName string) error {
	trimmed := strings.TrimSpace(branchName)
	if trimmed == "" || !strings.HasPrefix(trimmed, DefaultWorktreeBranchPrefix) {
		return fault.New(ErrorCodeInvalidArgument, "worktree branch must carry prefix "+DefaultWorktreeBranchPrefix)
	}
	if err := ValidateWorktreeBaseRef(trimmed); err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "invalid worktree branch name", err)
	}
	return nil
}

func DiffWorktree(ctx context.Context, repoRoot, worktreePath, branchName, baseCommit string, opts DiffOptions) (WorktreeDiff, error) {
	if ctx == nil {
		return WorktreeDiff{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	canonicalRepo, err := canonicalWorkspaceDir(repoRoot)
	if err != nil {
		return WorktreeDiff{}, err
	}
	if err := ValidateHarvestBranch(branchName); err != nil {
		return WorktreeDiff{}, err
	}
	trimmedBranch := strings.TrimSpace(branchName)
	trimmedBase := strings.TrimSpace(baseCommit)
	if trimmedBase == "" {
		return WorktreeDiff{}, fault.New(ErrorCodeInvalidArgument, "base_commit is required")
	}
	if err := ValidateWorktreeBaseRef(trimmedBase); err != nil {
		return WorktreeDiff{}, fault.Wrap(ErrorCodeInvalidArgument, "invalid base_commit", err)
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultDiffMaxBytes
	}
	if maxBytes > MaxDiffMaxBytes {
		maxBytes = MaxDiffMaxBytes
	}

	out := WorktreeDiff{
		Branch:       trimmedBranch,
		BaseCommit:   trimmedBase,
		ChangedFiles: []string{},
	}
	seen := make(map[string]struct{})
	addFile := func(name string) {
		clean := strings.TrimSpace(name)
		if clean == "" {
			return
		}
		if _, ok := seen[clean]; ok {
			return
		}
		if len(out.ChangedFiles) >= maxInspectChangedFiles {
			return
		}
		seen[clean] = struct{}{}
		out.ChangedFiles = append(out.ChangedFiles, clean)
	}

	if countRaw, countErr := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "rev-list", "--count", trimmedBase+".."+trimmedBranch); countErr == nil {
		if n, convErr := strconv.Atoi(strings.TrimSpace(countRaw)); convErr == nil && n > 0 {
			out.CommitsAhead = n
		}
	}

	var statParts []string
	var patchBuilder strings.Builder
	if out.CommitsAhead > 0 {
		if filesRaw, fErr := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "diff", "--name-only", trimmedBase+".."+trimmedBranch); fErr == nil {
			for _, line := range strings.Split(filesRaw, "\n") {
				addFile(line)
			}
		}
		if statRaw, sErr := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "diff", "--stat", trimmedBase+".."+trimmedBranch); sErr == nil {
			if trimmed := strings.TrimSpace(statRaw); trimmed != "" {
				statParts = append(statParts, trimmed)
			}
		}
		if !opts.StatOnly {
			if patchRaw, pErr := runGitHelper(ctx, canonicalRepo, defaultWorktreeTimeout, "diff", trimmedBase+".."+trimmedBranch); pErr == nil && patchRaw != "" {
				patchBuilder.WriteString(patchRaw)
			}
		}
	}

	trimmedWT := strings.TrimSpace(worktreePath)
	if trimmedWT != "" && filepath.IsAbs(trimmedWT) {
		if info, statErr := os.Stat(trimmedWT); statErr == nil && info.IsDir() {
			if statusRaw, stErr := runGitHelper(ctx, trimmedWT, defaultInspectTimeout, "status", "--porcelain=v1"); stErr == nil {
				for _, line := range strings.Split(statusRaw, "\n") {
					if len(line) < 4 {
						continue
					}
					out.Dirty = true
					addFile(line[3:])
				}
			}
			if out.Dirty {
				if dirtyStat, dsErr := runGitHelper(ctx, trimmedWT, defaultInspectTimeout, "diff", "--stat", "HEAD"); dsErr == nil {
					if trimmed := strings.TrimSpace(dirtyStat); trimmed != "" {
						statParts = append(statParts, trimmed)
					}
				}
				if !opts.StatOnly {
					if dirtyPatch, dpErr := runGitHelper(ctx, trimmedWT, defaultWorktreeTimeout, "diff", "HEAD"); dpErr == nil && dirtyPatch != "" {
						if patchBuilder.Len() > 0 && !strings.HasSuffix(patchBuilder.String(), "\n") {
							patchBuilder.WriteByte('\n')
						}
						patchBuilder.WriteString(dirtyPatch)
					}
				}
			}
		}
	}

	out.DiffStat = truncateUTF8(strings.Join(statParts, "\n"), maxInspectDiffStatBytes)
	if !opts.StatOnly {
		fullPatch := patchBuilder.String()
		if len(fullPatch) > maxBytes {
			out.Patch = truncateUTF8(fullPatch, maxBytes)
			out.Truncated = true
		} else {
			out.Patch = fullPatch
		}
	}
	return out, nil
}

func HarvestWorktree(ctx context.Context, opts *HarvestWorktreeOptions) (HarvestResult, error) {
	if ctx == nil {
		return HarvestResult{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if opts == nil {
		return HarvestResult{}, fault.New(ErrorCodeInvalidArgument, "harvest options must not be nil")
	}
	canonicalRepo, err := canonicalWorkspaceDir(opts.RepoRoot)
	if err != nil {
		return HarvestResult{}, err
	}
	if err := ValidateHarvestBranch(opts.BranchName); err != nil {
		return HarvestResult{}, err
	}
	branchName := strings.TrimSpace(opts.BranchName)
	baseCommit := strings.TrimSpace(opts.BaseCommit)
	if baseCommit == "" {
		return HarvestResult{}, fault.New(ErrorCodeInvalidArgument, "base_commit is required")
	}
	if err := ValidateWorktreeBaseRef(baseCommit); err != nil {
		return HarvestResult{}, fault.Wrap(ErrorCodeInvalidArgument, "invalid base_commit", err)
	}
	strategy := strings.TrimSpace(opts.Strategy)
	if strategy == "" {
		strategy = HarvestStrategySquash
	}
	switch strategy {
	case HarvestStrategyFF, HarvestStrategySquash, HarvestStrategyMerge, HarvestStrategyCherryPick:
	default:
		return HarvestResult{}, fault.New(ErrorCodeInvalidArgument, "unsupported harvest strategy")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultWorktreeTimeout
	}

	unlock := acquirePathLock(canonicalRepo)
	defer unlock()

	statusRaw, err := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "status", "--porcelain=v1")
	if err != nil {
		return HarvestResult{}, fault.Wrap(ErrorCodeHarvestFailed, "check target repo status", err)
	}
	if strings.TrimSpace(statusRaw) != "" {
		return HarvestResult{}, fault.New(ErrorCodeTargetRepoDirty, "target repository has uncommitted changes")
	}

	trimmedWT := strings.TrimSpace(opts.WorktreePath)
	if !opts.AllowDirtyChild && trimmedWT != "" && filepath.IsAbs(trimmedWT) {
		if info, statErr := os.Stat(trimmedWT); statErr == nil && info.IsDir() {
			wtStatus, wtErr := runGitHelper(ctx, trimmedWT, defaultInspectTimeout, "status", "--porcelain=v1")
			if wtErr != nil {
				return HarvestResult{}, fault.Wrap(ErrorCodeHarvestFailed, "check child worktree status", wtErr)
			}
			if strings.TrimSpace(wtStatus) != "" {
				return HarvestResult{}, fault.New(ErrorCodeChildWorktreeDirty, "child worktree has uncommitted changes")
			}
		}
	}

	preHeadRaw, err := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return HarvestResult{}, fault.Wrap(ErrorCodeHarvestFailed, "resolve target repo HEAD", err)
	}
	preHead := strings.TrimSpace(preHeadRaw)

	commitsMerged := 0
	if countRaw, cErr := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "rev-list", "--count", baseCommit+".."+branchName); cErr == nil {
		if n, convErr := strconv.Atoi(strings.TrimSpace(countRaw)); convErr == nil && n > 0 {
			commitsMerged = n
		}
	}
	if commitsMerged == 0 {
		return HarvestResult{}, fault.New(ErrorCodeInvalidArgument, "worktree branch has no commits ahead of base")
	}

	changedFiles := make([]string, 0)
	if filesRaw, fErr := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "diff", "--name-only", baseCommit+".."+branchName); fErr == nil {
		for _, line := range strings.Split(filesRaw, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				changedFiles = append(changedFiles, trimmed)
			}
		}
	}

	commitMsg := strings.TrimSpace(opts.CommitMessage)
	if commitMsg == "" {
		commitMsg = "harvest: integrate " + branchName
	}
	authorArgs := resolveGitAuthorArgs(ctx, canonicalRepo)

	var execErr error
	switch strategy {
	case HarvestStrategyFF:
		_, execErr = runGitHelper(ctx, canonicalRepo, timeout, "merge", "--ff-only", branchName)
	case HarvestStrategySquash:
		squashArgs := make([]string, 0, len(authorArgs)+3)
		squashArgs = append(squashArgs, authorArgs...)
		squashArgs = append(squashArgs, "merge", "--squash", branchName)
		_, execErr = runGitHelper(ctx, canonicalRepo, timeout, squashArgs...)
		if execErr == nil {
			commitArgs := make([]string, 0, len(authorArgs)+4)
			commitArgs = append(commitArgs, authorArgs...)
			commitArgs = append(commitArgs, "commit", "-m", commitMsg)
			_, execErr = runGitHelper(ctx, canonicalRepo, timeout, commitArgs...)
		}
	case HarvestStrategyMerge:
		mergeArgs := make([]string, 0, len(authorArgs)+5)
		mergeArgs = append(mergeArgs, authorArgs...)
		mergeArgs = append(mergeArgs, "merge", "--no-ff", "-m", commitMsg, branchName)
		_, execErr = runGitHelper(ctx, canonicalRepo, timeout, mergeArgs...)
	case HarvestStrategyCherryPick:
		cpArgs := make([]string, 0, len(authorArgs)+3)
		cpArgs = append(cpArgs, authorArgs...)
		cpArgs = append(cpArgs, "cherry-pick", baseCommit+".."+branchName)
		_, execErr = runGitHelper(ctx, canonicalRepo, timeout, cpArgs...)
	}

	if execErr != nil {
		conflicted := collectConflictedFiles(ctx, canonicalRepo)
		if rbErr := rollbackHarvest(ctx, canonicalRepo, strategy, preHead); rbErr != nil {
			return HarvestResult{}, fault.Wrap(ErrorCodeHarvestFailed, "worktree harvest rollback verification failed", rbErr)
		}
		if len(conflicted) > 0 {
			return HarvestResult{}, &HarvestConflictError{
				ConflictedFiles: conflicted,
				Cause:           execErr,
			}
		}
		return HarvestResult{}, fault.Wrap(ErrorCodeHarvestFailed, "worktree harvest failed and was rolled back", execErr)
	}

	newHeadRaw, err := runGitHelper(ctx, canonicalRepo, defaultInspectTimeout, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return HarvestResult{}, fault.Wrap(ErrorCodeHarvestFailed, "resolve post-harvest HEAD", err)
	}
	return HarvestResult{
		CommitOID:     strings.TrimSpace(newHeadRaw),
		Strategy:      strategy,
		CommitsMerged: commitsMerged,
		ChangedFiles:  changedFiles,
	}, nil
}

func resolveGitAuthorArgs(ctx context.Context, repoRoot string) []string {
	var args []string
	if name, err := runGitHelper(ctx, repoRoot, defaultInspectTimeout, "config", "--get", "user.name"); err != nil || strings.TrimSpace(name) == "" {
		args = append(args, "-c", "user.name=Aura")
	}
	if email, err := runGitHelper(ctx, repoRoot, defaultInspectTimeout, "config", "--get", "user.email"); err != nil || strings.TrimSpace(email) == "" {
		args = append(args, "-c", "user.email=aura@local")
	}
	return args
}

func collectConflictedFiles(ctx context.Context, repoRoot string) []string {
	raw, err := runGitHelper(context.WithoutCancel(ctx), repoRoot, defaultInspectTimeout, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func rollbackHarvest(ctx context.Context, repoRoot, strategy, preHead string) error {
	cleanCtx := context.WithoutCancel(ctx)
	if strategy == HarvestStrategyCherryPick {
		_, _ = runGitHelper(cleanCtx, repoRoot, defaultInspectTimeout, "cherry-pick", "--abort")
	} else {
		_, _ = runGitHelper(cleanCtx, repoRoot, defaultInspectTimeout, "merge", "--abort")
	}
	if gitDirRaw, err := runGitHelper(cleanCtx, repoRoot, defaultInspectTimeout, "rev-parse", "--git-dir"); err == nil {
		gitDir := strings.TrimSpace(gitDirRaw)
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(repoRoot, gitDir)
		}
		if root, rootErr := os.OpenRoot(filepath.Clean(gitDir)); rootErr == nil {
			_ = root.Remove("SQUASH_MSG")
			_ = root.Close()
		}
	}
	if _, err := runGitHelper(cleanCtx, repoRoot, defaultWorktreeTimeout, "reset", "--hard", preHead); err != nil {
		return fmt.Errorf("reset to pre-harvest HEAD: %w", err)
	}
	if _, err := runGitHelper(cleanCtx, repoRoot, defaultWorktreeTimeout, "clean", "-fd"); err != nil {
		return fmt.Errorf("clean untracked merge artifacts: %w", err)
	}
	postHead, err := runGitHelper(cleanCtx, repoRoot, defaultInspectTimeout, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fmt.Errorf("verify post-rollback HEAD: %w", err)
	}
	if strings.TrimSpace(postHead) != preHead {
		return fmt.Errorf("post-rollback HEAD mismatch: got %s want %s", strings.TrimSpace(postHead), preHead)
	}
	statusRaw, err := runGitHelper(cleanCtx, repoRoot, defaultInspectTimeout, "status", "--porcelain=v1")
	if err != nil {
		return fmt.Errorf("verify post-rollback status: %w", err)
	}
	if strings.TrimSpace(statusRaw) != "" {
		return errors.New("working tree remained dirty after rollback")
	}
	return nil
}
