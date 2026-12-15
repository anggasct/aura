package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T) string {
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
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatalf("write hello.txt: %v", err)
	}
	run("add", "hello.txt")
	run("commit", "-m", "initial commit")
	return repo
}

func TestWorktreeCreateInspectAndRemove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGitRepo(t)
	baseDir := t.TempDir()

	info, err := CreateWorktree(ctx, &CreateWorktreeOptions{
		RepoPath:        repo,
		WorktreeBaseDir: baseDir,
		ID:              "ch_worker1",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if info.Branch != "aura/wt/ch_worker1" {
		t.Fatalf("Branch = %q, want aura/wt/ch_worker1", info.Branch)
	}
	if info.BaseCommit == "" {
		t.Fatal("BaseCommit must not be empty")
	}
	commonDir, ok := ResolveWorktreeCommonGitDir(info.Path)
	if !ok {
		t.Fatal("ResolveWorktreeCommonGitDir returned false")
	}
	if commonDir != info.CommonGitDir {
		t.Fatalf("commonDir = %q, want %q", commonDir, info.CommonGitDir)
	}
	if _, ok := ResolveWorktreeCommonGitDir(repo); ok {
		t.Fatal("main repo checkout with .git directory must not be treated as a worktree")
	}

	if err := os.WriteFile(filepath.Join(info.Path, "feature.txt"), []byte("hello worktree\n"), 0o600); err != nil {
		t.Fatalf("write feature.txt: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", info.Path, "add", "feature.txt")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, string(out))
	}
	cmd = exec.CommandContext(t.Context(), "git", "-C", info.Path, "-c", "core.hooksPath=/dev/null", "commit", "-m", "add feature")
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
		t.Fatalf("git commit: %v\n%s", err, string(out))
	}

	summary, err := InspectWorktree(ctx, info.Path, info.BaseCommit)
	if err != nil {
		t.Fatalf("InspectWorktree: %v", err)
	}
	if summary.CommitsAhead != 1 {
		t.Fatalf("CommitsAhead = %d, want 1", summary.CommitsAhead)
	}
	if summary.Dirty {
		t.Fatal("Dirty = true, want false after clean commit")
	}
	if !slices.Contains(summary.ChangedFiles, "feature.txt") {
		t.Fatalf("ChangedFiles = %v, want feature.txt", summary.ChangedFiles)
	}
	if !strings.Contains(summary.DiffStat, "feature.txt") {
		t.Fatalf("DiffStat = %q, want feature.txt", summary.DiffStat)
	}

	if err := RemoveWorktree(ctx, info.RepoRoot, info.Path, info.Branch, false); err != nil {
		t.Fatalf("RemoveWorktree(keep branch): %v", err)
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree path %q still exists", info.Path)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", repo, "rev-parse", "--verify", "refs/heads/"+info.Branch).CombinedOutput()
	if err != nil {
		t.Fatalf("branch should be preserved when deleteBranch=false: %v\n%s", err, string(out))
	}
}

func TestResolveWorktreeCommonGitDirRejectsForgedDotGit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+outside+"\n"), 0o600); err != nil {
		t.Fatalf("write forged .git: %v", err)
	}
	if _, ok := ResolveWorktreeCommonGitDir(dir); ok {
		t.Fatal("expected forged .git without valid commondir containment to be rejected")
	}
}

func TestValidateWorktreeBaseRef(t *testing.T) {
	t.Parallel()
	valid := []string{"", "HEAD", "main", "feature/my-branch", "v1.2.3"}
	for _, ref := range valid {
		if err := ValidateWorktreeBaseRef(ref); err != nil {
			t.Fatalf("ValidateWorktreeBaseRef(%q) = %v, want nil", ref, err)
		}
	}
	invalid := []string{"--exec=sh", "main..other", "HEAD@{1}", "bad ref", "a~1", "a^1", "bad.lock", "bad/"}
	for _, ref := range invalid {
		if err := ValidateWorktreeBaseRef(ref); err == nil {
			t.Fatalf("ValidateWorktreeBaseRef(%q) = nil, want error", ref)
		}
	}
}
