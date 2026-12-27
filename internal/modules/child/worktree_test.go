package child

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func initChildTestGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	if err := os.WriteFile(filepath.Join(repo, "readme.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write readme.txt: %v", err)
	}
	run("add", "readme.txt")
	run("commit", "-m", "initial")
	return repo
}

func TestWorktreeManagerProvisionInspectAndSafeCleanup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initChildTestGitRepo(t)
	mgr := &WorktreeManager{
		DefaultWorkspace: repo,
		WorktreeBaseDir:  t.TempDir(),
	}

	if _, err := mgr.ResolveRepoPath("../outside", false); err == nil {
		t.Fatal("expected confined parent traversal repo_path to fail")
	}
	if err := ValidateWorkspaceModeArgs("shared", "sub", ""); err != nil {
		t.Fatalf("expected repo_path with workspace_mode=shared to succeed: %v", err)
	}
	if err := ValidateWorkspaceModeArgs("shared", "", "main"); err == nil {
		t.Fatal("expected base_ref with workspace_mode=shared to fail")
	}
	if err := ValidateWorkspaceModeArgs("worktree", "", "--exec=sh"); err == nil {
		t.Fatal("expected invalid base_ref to fail")
	}

	wtEmpty, err := mgr.Provision(ctx, "ch_empty", WorktreeRequest{WorkspaceMode: WorkspaceModeWorktree})
	if err != nil {
		t.Fatalf("Provision empty: %v", err)
	}
	emptyRun := &Run{
		WorkspaceRoot:      wtEmpty.Path,
		WorktreeBranch:     wtEmpty.Branch,
		WorktreeRepo:       wtEmpty.RepoRoot,
		WorktreeBaseCommit: wtEmpty.BaseCommit,
	}
	if err := mgr.CleanupAfterFinish(ctx, emptyRun); err != nil {
		t.Fatalf("CleanupAfterFinish empty: %v", err)
	}
	if _, err := os.Stat(wtEmpty.Path); !os.IsNotExist(err) {
		t.Fatalf("expected empty worktree dir %q to be removed", wtEmpty.Path)
	}
	if err := exec.CommandContext(t.Context(), "git", "-C", repo, "rev-parse", "--verify", "refs/heads/"+wtEmpty.Branch).Run(); err == nil {
		t.Fatalf("expected empty branch %q to be deleted", wtEmpty.Branch)
	}

	wtCommitted, err := mgr.Provision(ctx, "ch_commit", WorktreeRequest{WorkspaceMode: WorkspaceModeWorktree})
	if err != nil {
		t.Fatalf("Provision committed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtCommitted.Path, "out.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatalf("write out.txt: %v", err)
	}
	for _, args := range [][]string{{"add", "out.txt"}, {"-c", "core.hooksPath=/dev/null", "commit", "-m", "work"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", wtCommitted.Path}, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	committedRun := &Run{
		WorkspaceRoot:      wtCommitted.Path,
		WorktreeBranch:     wtCommitted.Branch,
		WorktreeRepo:       wtCommitted.RepoRoot,
		WorktreeBaseCommit: wtCommitted.BaseCommit,
	}
	summary := mgr.Inspect(ctx, committedRun)
	if summary == nil || summary.CommitsAhead != 1 || summary.Dirty {
		t.Fatalf("Inspect committed = %+v, want CommitsAhead=1 Dirty=false", summary)
	}
	if err := mgr.CleanupAfterFinish(ctx, committedRun); err != nil {
		t.Fatalf("CleanupAfterFinish committed: %v", err)
	}
	if err := exec.CommandContext(t.Context(), "git", "-C", repo, "rev-parse", "--verify", "refs/heads/"+wtCommitted.Branch).Run(); err != nil {
		t.Fatalf("expected committed branch %q to be preserved: %v", wtCommitted.Branch, err)
	}

	wtDirty, err := mgr.Provision(ctx, "ch_dirty", WorktreeRequest{WorkspaceMode: WorkspaceModeWorktree})
	if err != nil {
		t.Fatalf("Provision dirty: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDirty.Path, "wip.txt"), []byte("wip\n"), 0o600); err != nil {
		t.Fatalf("write wip.txt: %v", err)
	}
	dirtyRun := &Run{
		WorkspaceRoot:      wtDirty.Path,
		WorktreeBranch:     wtDirty.Branch,
		WorktreeRepo:       wtDirty.RepoRoot,
		WorktreeBaseCommit: wtDirty.BaseCommit,
	}
	if err := mgr.CleanupAfterFinish(ctx, dirtyRun); err != nil {
		t.Fatalf("CleanupAfterFinish dirty: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wtDirty.Path, "wip.txt")); err != nil {
		t.Fatalf("expected dirty worktree file to be preserved on finish: %v", err)
	}
	if err := mgr.CleanupAfterCancel(ctx, dirtyRun); err != nil {
		t.Fatalf("CleanupAfterCancel dirty: %v", err)
	}
	if _, err := os.Stat(wtDirty.Path); !os.IsNotExist(err) {
		t.Fatalf("expected dirty worktree to be removed on explicit cancel")
	}
}
