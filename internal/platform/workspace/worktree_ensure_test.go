package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runGitForTest(t *testing.T, repo string, args ...string) {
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
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestEnsureWorktreeReuseAndMismatchAndDigestState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repoDir := initTestGitRepo(t)
	otherRepoDir := initTestGitRepo(t)
	wtBase := t.TempDir()

	info1, created1, err := EnsureWorktree(ctx, &CreateWorktreeOptions{
		RepoPath:        repoDir,
		WorktreeBaseDir: wtBase,
		ID:              "ch-replay-1",
	})
	if err != nil {
		t.Fatalf("EnsureWorktree first: %v", err)
	}
	if !created1 {
		t.Fatal("first EnsureWorktree must report created=true")
	}

	if err := os.WriteFile(filepath.Join(info1.Path, "wip.txt"), []byte("keep me\n"), 0o600); err != nil {
		t.Fatalf("write wip file: %v", err)
	}
	head1, dirty1, err := WorktreeDigestState(ctx, info1.RepoRoot, info1.Path, info1.Branch)
	if err != nil || head1 == "" || dirty1 == "" {
		t.Fatalf("WorktreeDigestState 1 = (%q, %q, %v)", head1, dirty1, err)
	}

	if err := os.WriteFile(filepath.Join(repoDir, "main_moved.txt"), []byte("moved\n"), 0o600); err != nil {
		t.Fatalf("write main_moved: %v", err)
	}
	runGitForTest(t, repoDir, "add", "main_moved.txt")
	runGitForTest(t, repoDir, "commit", "-m", "advance main HEAD")

	info2, created2, err := EnsureWorktree(ctx, &CreateWorktreeOptions{
		RepoPath:        repoDir,
		WorktreeBaseDir: wtBase,
		ID:              "ch-replay-1",
		BaseRef:         info1.BaseCommit,
	})
	if err != nil {
		t.Fatalf("EnsureWorktree replay: %v", err)
	}
	if created2 {
		t.Fatal("replay EnsureWorktree must report created=false")
	}
	if info2.Path != info1.Path || info2.Branch != info1.Branch || info2.BaseCommit != info1.BaseCommit {
		t.Fatalf("replay info = %+v, want %+v", info2, info1)
	}
	wipBytes, err := os.ReadFile(filepath.Join(info2.Path, "wip.txt"))
	if err != nil || string(wipBytes) != "keep me\n" {
		t.Fatalf("wip file lost after EnsureWorktree replay: %q (%v)", string(wipBytes), err)
	}

	if _, _, err := EnsureWorktree(ctx, &CreateWorktreeOptions{
		RepoPath:        otherRepoDir,
		WorktreeBaseDir: wtBase,
		ID:              "ch-replay-1",
	}); err == nil {
		t.Fatal("expected error when existing worktree belongs to a different repository")
	}

	if _, _, err := EnsureWorktree(ctx, &CreateWorktreeOptions{
		RepoPath:        repoDir,
		WorktreeBaseDir: wtBase,
		ID:              "ch-replay-1",
		BranchPrefix:    "aura/other/",
	}); err == nil {
		t.Fatal("expected error when existing worktree branch does not match")
	}

	if err := os.WriteFile(filepath.Join(info1.Path, "wip.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatalf("modify wip file: %v", err)
	}
	head2, dirty2, err := WorktreeDigestState(ctx, info1.RepoRoot, info1.Path, info1.Branch)
	if err != nil {
		t.Fatalf("WorktreeDigestState 2: %v", err)
	}
	if head2 != head1 || dirty2 == dirty1 {
		t.Fatalf("digest state after edit = (%q, %q), want same head and changed dirty digest", head2, dirty2)
	}
}
