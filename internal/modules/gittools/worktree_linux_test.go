//go:build linux

package gittools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func initWorktreeTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		full := append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null"}, args...)
		cmd := exec.CommandContext(t.Context(), "git", full...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("config", "user.name", "Tester")
	run("config", "user.email", "tester@example.com")
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatalf("write base.txt: %v", err)
	}
	run("add", "base.txt")
	run("commit", "-m", "initial")
	return repo
}

func TestDelegatedWorktreeConfinedGitOperations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	baseWS := initWorktreeTestRepo(t)
	wtBase := t.TempDir()

	wt, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        baseWS,
		WorktreeBaseDir: wtBase,
		ID:              "wt-git-test",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	runner := &recordingGitRunner{}
	mod, err := New(&Deps{Workspace: baseWS, runner: runner})
	if err != nil {
		t.Fatalf("gittools.New: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wt.Path, "worker.txt"), []byte("from worker\n"), 0o600); err != nil {
		t.Fatalf("write worker.txt: %v", err)
	}

	delegation := &turn.DelegationContext{
		ChildID:         "wt-git-test",
		ParentSessionID: "sess-parent",
		ParentOrigin:    turn.OriginHTTP,
		WorkspaceRoot:   wt.Path,
		WorktreeBranch:  wt.Branch,
	}

	statusRes, err := mod.handleStatus(ctx, &toolbroker.ToolRequest{
		ToolName:       StatusToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Delegation:     delegation,
		Arguments:      json.RawMessage(`{}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleStatus in delegated worktree: %v", err)
	}
	if !strings.Contains(string(statusRes.Output), "worker.txt") {
		t.Fatalf("status output = %s, want worker.txt", string(statusRes.Output))
	}

	commitReq := &toolbroker.ToolRequest{
		ToolName:       CommitToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Delegation:     delegation,
		Arguments:      json.RawMessage(`{"message":"worker commit","paths":["worker.txt"]}`),
	}
	preview, err := mod.previewCommit(ctx, commitReq)
	if err != nil {
		t.Fatalf("previewCommit in delegated worktree: %v", err)
	}
	commitReq.PreviewDigest = preview.Digest
	commitRes, err := mod.handleCommit(ctx, commitReq, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleCommit in delegated worktree: %v", err)
	}
	if commitRes.Class != toolbroker.ResultOK {
		t.Fatalf("commit class = %v, want OK", commitRes.Class)
	}
	if _, err := os.Stat(filepath.Join(baseWS, "worker.txt")); !os.IsNotExist(err) {
		t.Fatalf("worker file leaked into base checkout")
	}
	foundExtraGitDir := false
	for i := range runner.localCalls {
		if runner.localCalls[i].ExtraGitDir == wt.CommonGitDir {
			foundExtraGitDir = true
			break
		}
	}
	if !foundExtraGitDir {
		t.Fatalf("expected delegated worktree git calls to pass ExtraGitDir=%q", wt.CommonGitDir)
	}
}

func TestForgedDotGitFileInSharedWorkspaceRejected(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	outsideRepo := initWorktreeTestRepo(t)
	wtBase := t.TempDir()
	wt, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        outsideRepo,
		WorktreeBaseDir: wtBase,
		ID:              "forged-src",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	mod, err := New(&Deps{Workspace: wt.Path, runner: &recordingGitRunner{}})
	if err != nil {
		t.Fatalf("gittools.New: %v", err)
	}
	_, err = mod.handleStatus(ctx, &toolbroker.ToolRequest{
		ToolName:       StatusToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginHTTP,
		Arguments:      json.RawMessage(`{}`),
	}, approval.Constraints{})
	if err == nil {
		t.Fatal("expected non-delegated workspace with external .git pointer to be rejected")
	}
}
