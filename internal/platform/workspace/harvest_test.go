package workspace_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func setupHarvestRepo(t *testing.T) (repoDir, wtBase string) {
	t.Helper()
	repoDir = t.TempDir()
	wtBase = t.TempDir()
	runGitCmd(t, repoDir, "init", "-b", "main")
	writeTestFile(t, filepath.Join(repoDir, "README.md"), "base\n")
	runGitCmd(t, repoDir, "add", ".")
	runGitCmd(t, repoDir, "commit", "-m", "initial")
	return repoDir, wtBase
}

func TestDiffWorktreeCommittedDirtyAndTruncation(t *testing.T) {
	t.Parallel()
	repoDir, wtBase := setupHarvestRepo(t)
	wt, err := workspace.CreateWorktree(t.Context(), &workspace.CreateWorktreeOptions{
		RepoPath:        repoDir,
		WorktreeBaseDir: wtBase,
		ID:              "child-diff",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	writeTestFile(t, filepath.Join(wt.Path, "feature.txt"), strings.Repeat("hello world\n", 150))
	runGitCmd(t, wt.Path, "add", "feature.txt")
	runGitCmd(t, wt.Path, "commit", "-m", "add feature")
	writeTestFile(t, filepath.Join(wt.Path, "README.md"), "dirty edit\n")

	diff, err := workspace.DiffWorktree(t.Context(), wt.RepoRoot, wt.Path, wt.Branch, wt.BaseCommit, workspace.DiffOptions{
		MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("DiffWorktree: %v", err)
	}
	if diff.CommitsAhead != 1 {
		t.Fatalf("commits_ahead = %d, want 1", diff.CommitsAhead)
	}
	if !diff.Dirty {
		t.Fatalf("dirty = false, want true")
	}
	if !slices.Contains(diff.ChangedFiles, "feature.txt") || !slices.Contains(diff.ChangedFiles, "README.md") {
		t.Fatalf("changed_files = %v, want feature.txt and README.md", diff.ChangedFiles)
	}
	if !diff.Truncated || len(diff.Patch) > 1024 {
		t.Fatalf("expected truncated patch <= 1024 bytes, got truncated=%v len=%d", diff.Truncated, len(diff.Patch))
	}

	if _, err := workspace.DiffWorktree(t.Context(), wt.RepoRoot, wt.Path, "main", wt.BaseCommit, workspace.DiffOptions{}); !fault.HasCode(err, workspace.ErrorCodeInvalidArgument) {
		t.Fatalf("non-aura/wt/ branch err = %v, want invalid_argument", err)
	}
}

func TestHarvestWorktreeStrategies(t *testing.T) {
	t.Parallel()
	strategies := []string{
		workspace.HarvestStrategyFF,
		workspace.HarvestStrategySquash,
		workspace.HarvestStrategyMerge,
		workspace.HarvestStrategyCherryPick,
	}
	for _, strategy := range strategies {
		t.Run(strategy, func(t *testing.T) {
			t.Parallel()
			repoDir, wtBase := setupHarvestRepo(t)
			wt, err := workspace.CreateWorktree(t.Context(), &workspace.CreateWorktreeOptions{
				RepoPath:        repoDir,
				WorktreeBaseDir: wtBase,
				ID:              "child-" + strategy,
			})
			if err != nil {
				t.Fatalf("CreateWorktree: %v", err)
			}
			writeTestFile(t, filepath.Join(wt.Path, "one.txt"), "one\n")
			runGitCmd(t, wt.Path, "add", "one.txt")
			runGitCmd(t, wt.Path, "commit", "-m", "commit 1")
			writeTestFile(t, filepath.Join(wt.Path, "two.txt"), "two\n")
			runGitCmd(t, wt.Path, "add", "two.txt")
			runGitCmd(t, wt.Path, "commit", "-m", "commit 2")

			res, err := workspace.HarvestWorktree(t.Context(), &workspace.HarvestWorktreeOptions{
				RepoRoot:      wt.RepoRoot,
				WorktreePath:  wt.Path,
				BranchName:    wt.Branch,
				BaseCommit:    wt.BaseCommit,
				Strategy:      strategy,
				CommitMessage: "harvest " + strategy,
			})
			if err != nil {
				t.Fatalf("HarvestWorktree(%s): %v", strategy, err)
			}
			if len(res.CommitOID) != 40 {
				t.Fatalf("commit_oid = %q, want 40-char hash", res.CommitOID)
			}
			if res.CommitsMerged != 2 {
				t.Fatalf("commits_merged = %d, want 2", res.CommitsMerged)
			}
			if status := runGitCmd(t, repoDir, "status", "--porcelain=v1"); status != "" {
				t.Fatalf("repo dirty after harvest: %q", status)
			}
		})
	}
}

func TestHarvestWorktreeDirtyGuardsAndConflictRollback(t *testing.T) {
	t.Parallel()

	t.Run("dirty target repo rejected", func(t *testing.T) {
		t.Parallel()
		repoDir, wtBase := setupHarvestRepo(t)
		wt, err := workspace.CreateWorktree(t.Context(), &workspace.CreateWorktreeOptions{
			RepoPath:        repoDir,
			WorktreeBaseDir: wtBase,
			ID:              "child-dirty-target",
		})
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		writeTestFile(t, filepath.Join(wt.Path, "f.txt"), "child\n")
		runGitCmd(t, wt.Path, "add", "f.txt")
		runGitCmd(t, wt.Path, "commit", "-m", "child commit")

		writeTestFile(t, filepath.Join(repoDir, "README.md"), "uncommitted owner edit\n")
		_, err = workspace.HarvestWorktree(t.Context(), &workspace.HarvestWorktreeOptions{
			RepoRoot:     wt.RepoRoot,
			WorktreePath: wt.Path,
			BranchName:   wt.Branch,
			BaseCommit:   wt.BaseCommit,
			Strategy:     workspace.HarvestStrategySquash,
		})
		if !fault.HasCode(err, workspace.ErrorCodeTargetRepoDirty) {
			t.Fatalf("dirty target err = %v, want workspace_target_repo_dirty", err)
		}
	})

	t.Run("dirty child worktree rejected", func(t *testing.T) {
		t.Parallel()
		repoDir, wtBase := setupHarvestRepo(t)
		wt, err := workspace.CreateWorktree(t.Context(), &workspace.CreateWorktreeOptions{
			RepoPath:        repoDir,
			WorktreeBaseDir: wtBase,
			ID:              "child-dirty-wt",
		})
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		writeTestFile(t, filepath.Join(wt.Path, "f.txt"), "child\n")
		runGitCmd(t, wt.Path, "add", "f.txt")
		runGitCmd(t, wt.Path, "commit", "-m", "child commit")
		writeTestFile(t, filepath.Join(wt.Path, "uncommitted.txt"), "wip\n")

		_, err = workspace.HarvestWorktree(t.Context(), &workspace.HarvestWorktreeOptions{
			RepoRoot:     wt.RepoRoot,
			WorktreePath: wt.Path,
			BranchName:   wt.Branch,
			BaseCommit:   wt.BaseCommit,
			Strategy:     workspace.HarvestStrategySquash,
		})
		if !fault.HasCode(err, workspace.ErrorCodeChildWorktreeDirty) {
			t.Fatalf("dirty child err = %v, want workspace_child_worktree_dirty", err)
		}
	})

	for _, strategy := range []string{
		workspace.HarvestStrategyMerge,
		workspace.HarvestStrategySquash,
		workspace.HarvestStrategyCherryPick,
	} {
		t.Run("conflict rolls back cleanly for "+strategy, func(t *testing.T) {
			t.Parallel()
			repoDir, wtBase := setupHarvestRepo(t)
			wt, err := workspace.CreateWorktree(t.Context(), &workspace.CreateWorktreeOptions{
				RepoPath:        repoDir,
				WorktreeBaseDir: wtBase,
				ID:              "child-conflict-" + strategy,
			})
			if err != nil {
				t.Fatalf("CreateWorktree: %v", err)
			}
			writeTestFile(t, filepath.Join(wt.Path, "README.md"), "child change\n")
			runGitCmd(t, wt.Path, "add", "README.md")
			runGitCmd(t, wt.Path, "commit", "-m", "child conflict commit")

			writeTestFile(t, filepath.Join(repoDir, "README.md"), "main conflicting change\n")
			runGitCmd(t, repoDir, "add", "README.md")
			runGitCmd(t, repoDir, "commit", "-m", "main conflict commit")
			preHead := runGitCmd(t, repoDir, "rev-parse", "HEAD")

			_, err = workspace.HarvestWorktree(t.Context(), &workspace.HarvestWorktreeOptions{
				RepoRoot:     wt.RepoRoot,
				WorktreePath: wt.Path,
				BranchName:   wt.Branch,
				BaseCommit:   wt.BaseCommit,
				Strategy:     strategy,
			})
			if !fault.HasCode(err, workspace.ErrorCodeHarvestConflict) {
				t.Fatalf("conflict(%s) err = %v, want workspace_harvest_conflict", strategy, err)
			}
			var conflictErr *workspace.HarvestConflictError
			if !errors.As(err, &conflictErr) || !slices.Contains(conflictErr.ConflictedFiles, "README.md") {
				t.Fatalf("expected HarvestConflictError containing README.md for %s, got %v", strategy, err)
			}
			postHead := runGitCmd(t, repoDir, "rev-parse", "HEAD")
			if postHead != preHead {
				t.Fatalf("HEAD after %s conflict rollback = %q, want %q", strategy, postHead, preHead)
			}
			if status := runGitCmd(t, repoDir, "status", "--porcelain=v1"); status != "" {
				t.Fatalf("working tree not clean after %s conflict rollback: %q", strategy, status)
			}
		})
	}
}
