//go:build linux

package gittools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func initTempGitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
}

func TestGitToolsUnconfinedOutsideWorkspaceOwnerOnly(t *testing.T) {
	ws := t.TempDir()
	outsideRepo := t.TempDir()
	initTempGitRepo(t, outsideRepo)

	cfg := Default()
	cfg.Enabled = true
	cfg.AuthorName = "Owner"
	cfg.AuthorEmail = "owner@example.com"
	mod, err := New(&Deps{
		Workspace: ws,
		Config:    cfg,
		Unconfined: func(context.Context, principal.Class, turn.Origin) bool {
			return true
		},
	})
	if err != nil {
		t.Fatalf("gittools.New: %v", err)
	}

	statusArgsJSON, err := json.Marshal(map[string]any{"repo_path": outsideRepo})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	statusRes, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      statusArgsJSON,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleStatus(unconfined owner): %v", err)
	}
	var st statusResult
	if err := json.Unmarshal(statusRes.Output, &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.Branch != "main" {
		t.Fatalf("branch = %q, want main", st.Branch)
	}

	if err := os.WriteFile(filepath.Join(outsideRepo, "file.txt"), []byte("content\n"), 0o600); err != nil {
		t.Fatalf("write file.txt: %v", err)
	}
	commitArgsJSON, err := json.Marshal(map[string]any{
		"repo_path": outsideRepo,
		"message":   "add file outside workspace",
		"paths":     []string{"file.txt"},
	})
	if err != nil {
		t.Fatalf("marshal commit args: %v", err)
	}
	commitReq := &toolbroker.ToolRequest{
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      commitArgsJSON,
	}
	preview, err := mod.previewCommit(t.Context(), commitReq)
	if err != nil {
		t.Fatalf("previewCommit(unconfined): %v", err)
	}
	if preview.Empty || preview.Digest == "" {
		t.Fatalf("preview = %+v, want non-empty with digest", preview)
	}
	commitReq.PreviewDigest = preview.Digest
	commitRes, err := mod.handleCommit(t.Context(), commitReq, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleCommit(unconfined): %v", err)
	}
	var cr commitResult
	if err := json.Unmarshal(commitRes.Output, &cr); err != nil {
		t.Fatalf("unmarshal commit: %v", err)
	}
	if cr.CommitSHA == "" || cr.Branch != "main" {
		t.Fatalf("commitResult = %+v", cr)
	}

	for _, tc := range []struct {
		name   string
		class  principal.Class
		origin turn.Origin
	}{
		{"trusted principal", principal.ClassTrusted, turn.OriginTerminal},
		{"owner webhook", principal.ClassOwner, turn.OriginWebhook},
	} {
		t.Run("confined for "+tc.name, func(t *testing.T) {
			if _, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
				PrincipalClass: tc.class,
				Origin:         tc.origin,
				Arguments:      statusArgsJSON,
			}, approval.Constraints{}); err == nil {
				t.Fatalf("expected outside repo to fail for %s", tc.name)
			}
		})
	}

	confinedMod, err := New(&Deps{
		Workspace: ws,
		Config:    cfg,
	})
	if err != nil {
		t.Fatalf("gittools.New(confined): %v", err)
	}
	for _, badRepo := range []string{outsideRepo, "../outside", "/etc"} {
		badArgs, err := json.Marshal(map[string]any{"repo_path": badRepo})
		if err != nil {
			t.Fatalf("marshal %q: %v", badRepo, err)
		}
		if _, err := confinedMod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Arguments:      badArgs,
		}, approval.Constraints{}); err == nil {
			t.Fatalf("expected confined mode to reject repo_path %q", badRepo)
		}
	}
}
