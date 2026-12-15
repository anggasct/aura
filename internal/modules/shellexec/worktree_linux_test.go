//go:build linux

package shellexec

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestDelegatedWorktreeRoutesExecAndMountsCommonGitDir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	for _, args := range [][]string{{"init"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	for _, args := range [][]string{{"add", "a.txt"}, {"-c", "core.hooksPath=/dev/null", "commit", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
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
	wt, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        repo,
		WorktreeBaseDir: t.TempDir(),
		ID:              "exec-wt",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	var captured *sandbox.Spec
	adapter, err := NewAdapter(&Options{
		Workspace:      repo,
		Timeout:        5 * time.Second,
		MaxStdoutBytes: 4096,
		MaxStderrBytes: 4096,
		runner: func(_ context.Context, spec *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
			cp := *spec
			cp.ReadWritePaths = slices.Clone(spec.ReadWritePaths)
			captured = &cp
			return sandbox.Result{Stdout: "ok\n", ExitCode: 0}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	_, err = adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Delegation: &turn.DelegationContext{
			ChildID:         "exec-wt",
			ParentSessionID: "sess-1",
			ParentOrigin:    turn.OriginHTTP,
			WorkspaceRoot:   wt.Path,
			WorktreeBranch:  wt.Branch,
		},
		Arguments: json.RawMessage(`{"command":["git","status"]}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("adapter: %v", err)
	}
	if captured == nil {
		t.Fatal("sandbox runner was not invoked")
	}
	if captured.WorkingDir != wt.Path {
		t.Fatalf("WorkingDir = %q, want %q", captured.WorkingDir, wt.Path)
	}
	if !slices.Contains(captured.ReadWritePaths, wt.Path) {
		t.Fatalf("ReadWritePaths = %v, missing worktree %q", captured.ReadWritePaths, wt.Path)
	}
	if !slices.Contains(captured.ReadWritePaths, wt.CommonGitDir) {
		t.Fatalf("ReadWritePaths = %v, missing common git dir %q", captured.ReadWritePaths, wt.CommonGitDir)
	}
}
