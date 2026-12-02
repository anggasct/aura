//go:build linux

package gittools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type recordingGitRunner struct {
	mu           sync.Mutex
	localCalls   []localRunRequest
	pushCalls    []pushRunRequest
	pushOverride func(ctx context.Context, req *pushRunRequest) (runOutput, error)
	localErr     error
}

func (r *recordingGitRunner) RunLocal(ctx context.Context, req *localRunRequest) (runOutput, error) {
	r.mu.Lock()
	r.localCalls = append(r.localCalls, *req)
	localErr := r.localErr
	r.mu.Unlock()
	if localErr != nil {
		return runOutput{}, localErr
	}
	fullArgs := gitHardeningArgs(req.DisableHooks, false, !req.Writable, "")
	fullArgs = append(fullArgs, req.ExtraConfig...)
	fullArgs = append(fullArgs, req.Args...)

	dir := req.Workspace
	if req.Subdir != "" {
		dir = filepath.Join(req.Workspace, filepath.FromSlash(req.Subdir))
	}
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = dir
	cmd.Env = gitBaseEnv(req.CeilingDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return runOutput{}, err
		}
	}
	outStr := stdout.String()
	truncated := req.MaxOutputBytes > 0 && int64(len(outStr)) > req.MaxOutputBytes
	if truncated {
		outStr = capStringBytes(outStr, req.MaxOutputBytes)
	}
	return runOutput{
		Stdout:          outStr,
		Stderr:          stderr.String(),
		ExitCode:        exitCode,
		Truncated:       truncated,
		StdoutTruncated: truncated,
	}, nil
}

func (r *recordingGitRunner) RunPush(ctx context.Context, req *pushRunRequest) (runOutput, error) {
	r.mu.Lock()
	r.pushCalls = append(r.pushCalls, *req)
	override := r.pushOverride
	r.mu.Unlock()
	if override != nil {
		return override(ctx, req)
	}
	return runOutput{Stdout: "Everything up-to-date\n", ExitCode: 0}, nil
}

func initTestRepo(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
			"GIT_CONFIG_NOSYSTEM=1",
			"LC_ALL=C",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Tester")
	runGit("config", "user.email", "tester@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\nworld\n"), 0o600); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial commit")
}

func newTestModule(t *testing.T, ws string, cfg *Config, runner gitRunner, tracker *workspace.Tracker, vault *secret.Vault, resolver stubResolver) *Module {
	t.Helper()
	if cfg == nil {
		cfg = Default()
		cfg.Enabled = true
	}
	mod, err := New(&Deps{
		Workspace:    ws,
		Config:       cfg,
		TaintTracker: tracker,
		Vault:        vault,
		Resolver:     resolver,
		runner:       runner,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return mod
}

func TestWorkspaceConfinement(t *testing.T) {
	t.Run("rejects symlink repo_path", func(t *testing.T) {
		parent := t.TempDir()
		ws := filepath.Join(parent, "ws")
		outside := filepath.Join(parent, "outside")
		if err := os.MkdirAll(ws, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		initTestRepo(t, outside)
		if err := os.Symlink(outside, filepath.Join(ws, "linkrepo")); err != nil {
			t.Fatal(err)
		}
		mod := newTestModule(t, ws, nil, &recordingGitRunner{}, nil, nil, stubResolver{})
		_, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{"repo_path":"linkrepo"}`),
		}, approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleStatus(symlink repo_path) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
	})

	t.Run("rejects symlinked .git pointing outside workspace", func(t *testing.T) {
		parent := t.TempDir()
		ws := filepath.Join(parent, "ws")
		outside := filepath.Join(parent, "outside")
		if err := os.MkdirAll(ws, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		initTestRepo(t, outside)
		if err := os.Symlink(filepath.Join(outside, ".git"), filepath.Join(ws, ".git")); err != nil {
			t.Fatal(err)
		}
		mod := newTestModule(t, ws, nil, &recordingGitRunner{}, nil, nil, stubResolver{})
		_, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{}`),
		}, approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleStatus(symlink .git) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
	})

	t.Run("rejects .git file gitdir indirection escaping workspace", func(t *testing.T) {
		parent := t.TempDir()
		ws := filepath.Join(parent, "ws")
		outside := filepath.Join(parent, "outside")
		if err := os.MkdirAll(ws, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		initTestRepo(t, outside)
		gitdirContent := "gitdir: " + filepath.Join(outside, ".git") + "\n"
		if err := os.WriteFile(filepath.Join(ws, ".git"), []byte(gitdirContent), 0o600); err != nil {
			t.Fatal(err)
		}
		mod := newTestModule(t, ws, nil, &recordingGitRunner{}, nil, nil, stubResolver{})
		_, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{}`),
		}, approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleStatus(gitdir escape) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
	})

	t.Run("rejects parent-directory repo discovery above workspace", func(t *testing.T) {
		parent := t.TempDir()
		initTestRepo(t, parent)
		ws := filepath.Join(parent, "subws")
		if err := os.MkdirAll(ws, 0o700); err != nil {
			t.Fatal(err)
		}
		mod := newTestModule(t, ws, nil, &recordingGitRunner{}, nil, nil, stubResolver{})
		_, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{}`),
		}, approval.Constraints{})
		if err == nil {
			t.Fatal("expected parent-directory repo above workspace to be rejected")
		}
	})

	t.Run("rejects .git/config include and escaping alternates", func(t *testing.T) {
		parent := t.TempDir()
		ws := filepath.Join(parent, "ws")
		outside := filepath.Join(parent, "outside")
		if err := os.MkdirAll(ws, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		initTestRepo(t, ws)
		cfgPath := filepath.Join(ws, ".git", "config")
		existing, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, append(existing, []byte("\n[include]\n\tpath = "+filepath.Join(outside, "evil.gitconfig")+"\n")...), 0o600); err != nil {
			t.Fatal(err)
		}
		mod := newTestModule(t, ws, nil, &recordingGitRunner{}, nil, nil, stubResolver{})
		if _, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{}`),
		}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleStatus(.git/config include) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}

		if err := os.WriteFile(cfgPath, append(existing, []byte("\n[includeIf \"gitdir:/\"]\n\tpath = "+filepath.Join(outside, "evil.gitconfig")+"\n")...), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{}`),
		}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleStatus(.git/config includeIf) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}

		if err := os.WriteFile(cfgPath, existing, 0o600); err != nil {
			t.Fatal(err)
		}
		altPath := filepath.Join(ws, ".git", "objects", "info", "alternates")
		if err := os.MkdirAll(filepath.Dir(altPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(altPath, []byte(outside+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{}`),
		}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleStatus(escaping alternates) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
	})
}

func TestGitStatus(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("hello\nmodified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "untracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &recordingGitRunner{}
	mod := newTestModule(t, ws, nil, runner, nil, nil, stubResolver{})

	res, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
		ToolName:  StatusToolName,
		Arguments: json.RawMessage(`{}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleStatus: %v", err)
	}
	if res.Class != toolbroker.ResultOK {
		t.Fatalf("Class = %s, want ok", res.Class)
	}
	var out statusResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if out.Branch != "main" || out.HeadOID == "" {
		t.Errorf("unexpected branch/oid: %+v", out)
	}
	if !slices.Contains(out.Unstaged, "README.md") {
		t.Errorf("Unstaged = %v, want README.md", out.Unstaged)
	}
	if !slices.Contains(out.Untracked, "untracked.txt") {
		t.Errorf("Untracked = %v, want untracked.txt", out.Untracked)
	}
	for _, call := range runner.localCalls {
		if call.Writable {
			t.Errorf("read-only git_status ran with Writable=true")
		}
		if !call.DisableHooks {
			t.Errorf("read-only git_status ran with DisableHooks=false")
		}
	}

	t.Run("fails closed when sandbox is unavailable", func(t *testing.T) {
		unavailableRunner := &recordingGitRunner{
			localErr: sandbox.Errorf(sandbox.ErrorCodeSandboxUnavailable, "linux sandbox unavailable"),
		}
		unavailMod := newTestModule(t, ws, nil, unavailableRunner, nil, nil, stubResolver{})
		_, err := unavailMod.handleStatus(t.Context(), &toolbroker.ToolRequest{
			ToolName:  StatusToolName,
			Arguments: json.RawMessage(`{}`),
		}, approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
			t.Fatalf("handleStatus(unavailable) = %v, want %s", err, toolbroker.ResultCapabilityUnavailable)
		}
	})
}

func TestGitDiff(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	var b strings.Builder
	for i := range 60 {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", 30))
		if i%2 == 0 {
			b.WriteString("a")
		}
		b.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	mod := newTestModule(t, ws, nil, &recordingGitRunner{}, nil, nil, stubResolver{})

	res, err := mod.handleDiff(t.Context(), &toolbroker.ToolRequest{
		ToolName:  DiffToolName,
		Arguments: json.RawMessage(`{"max_lines":5}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleDiff(max_lines): %v", err)
	}
	var out diffResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Truncated || out.Lines > 5 {
		t.Errorf("expected line truncation: %+v", out)
	}

	resBytes, err := mod.handleDiff(t.Context(), &toolbroker.ToolRequest{
		ToolName:  DiffToolName,
		Arguments: json.RawMessage(`{"max_bytes":80}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleDiff(max_bytes): %v", err)
	}
	var outBytes diffResult
	if err := json.Unmarshal(resBytes.Output, &outBytes); err != nil {
		t.Fatal(err)
	}
	if !outBytes.Truncated || outBytes.Bytes > 80 {
		t.Errorf("expected byte truncation: %+v", outBytes)
	}
}

func TestGitLog(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	cfg := Default()
	cfg.Enabled = true
	cfg.MaxLogEntries = 2
	mod := newTestModule(t, ws, cfg, &recordingGitRunner{}, nil, nil, stubResolver{})

	res, err := mod.handleLog(t.Context(), &toolbroker.ToolRequest{
		ToolName:  LogToolName,
		Arguments: json.RawMessage(`{"limit":10}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleLog: %v", err)
	}
	var out logResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Commits) != 1 || out.Commits[0].Subject != "initial commit" {
		t.Fatalf("unexpected commits: %+v", out.Commits)
	}
}

func TestGitBranch(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	mod := newTestModule(t, ws, nil, &recordingGitRunner{}, nil, nil, stubResolver{})

	res, err := mod.handleBranch(t.Context(), &toolbroker.ToolRequest{
		ToolName:  BranchToolName,
		Arguments: json.RawMessage(`{"action":"create","name":"feat/test-branch"}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleBranch(create): %v", err)
	}
	var out branchResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatal(err)
	}
	if out.Action != "create" || out.Branch != "feat/test-branch" || out.HeadOID == "" {
		t.Fatalf("unexpected branch result: %+v", out)
	}

	if _, err := mod.handleBranch(t.Context(), &toolbroker.ToolRequest{
		ToolName:  BranchToolName,
		Arguments: json.RawMessage(`{"action":"create","name":"feat/test-branch"}`),
	}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("duplicate branch create = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}

	checkoutRes, err := mod.handleBranch(t.Context(), &toolbroker.ToolRequest{
		ToolName:  BranchToolName,
		Arguments: json.RawMessage(`{"action":"checkout","name":"main"}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleBranch(checkout): %v", err)
	}
	var checkoutOut branchResult
	if err := json.Unmarshal(checkoutRes.Output, &checkoutOut); err != nil {
		t.Fatal(err)
	}
	if checkoutOut.Branch != "main" {
		t.Errorf("checkout branch = %q, want main", checkoutOut.Branch)
	}

	if _, err := mod.handleBranch(t.Context(), &toolbroker.ToolRequest{
		ToolName:  BranchToolName,
		Arguments: json.RawMessage(`{"action":"checkout","name":"nonexistent-branch"}`),
	}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("checkout nonexistent branch = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}
}

func TestGitCommit(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	runner := &recordingGitRunner{}
	cfg := Default()
	cfg.Enabled = true
	cfg.AuthorName = "Aura Bot"
	cfg.AuthorEmail = "aura@example.com"
	mod := newTestModule(t, ws, cfg, runner, nil, nil, stubResolver{})

	t.Run("empty staged preview returns Empty", func(t *testing.T) {
		preview, err := mod.previewCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:  CommitToolName,
			Arguments: json.RawMessage(`{"message":"empty","staged_only":true}`),
		})
		if err != nil {
			t.Fatalf("previewCommit: %v", err)
		}
		if !preview.Empty {
			t.Fatalf("expected empty preview, got %+v", preview)
		}
	})

	t.Run("paths preview, TOCTOU drift refusal, and commit success", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("hello\nupdated\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		args := json.RawMessage(`{"message":"feat: update readme","paths":["README.md"]}`)
		preview, err := mod.previewCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:  CommitToolName,
			Arguments: args,
		})
		if err != nil {
			t.Fatalf("previewCommit: %v", err)
		}
		if preview.Empty || preview.Digest == "" || len(preview.Lines) == 0 {
			t.Fatalf("unexpected preview: %+v", preview)
		}

		if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("hello\ndrifted\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, driftErr := mod.handleCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:      CommitToolName,
			Arguments:     args,
			PreviewDigest: preview.Digest,
		}, approval.Constraints{})
		if !fault.HasCode(driftErr, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleCommit(drift) = %v, want %s", driftErr, toolbroker.ResultPolicyDenied)
		}

		freshPreview, err := mod.previewCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:  CommitToolName,
			Arguments: args,
		})
		if err != nil {
			t.Fatalf("previewCommit(fresh): %v", err)
		}
		res, err := mod.handleCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:      CommitToolName,
			Arguments:     args,
			PreviewDigest: freshPreview.Digest,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("handleCommit: %v", err)
		}
		var out commitResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatal(err)
		}
		if out.CommitSHA == "" || out.Branch != "main" || !slices.Contains(out.FilesChanged, "README.md") {
			t.Fatalf("unexpected commit result: %+v", out)
		}
	})

	t.Run("rejects empty preview digest and symlink paths", func(t *testing.T) {
		_, err := mod.handleCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:  CommitToolName,
			Arguments: json.RawMessage(`{"message":"no digest","staged_only":true}`),
		}, approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handleCommit(empty digest) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}

		if err := os.Symlink(filepath.Join(ws, "README.md"), filepath.Join(ws, "link.md")); err != nil {
			t.Fatal(err)
		}
		_, symErr := mod.previewCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:  CommitToolName,
			Arguments: json.RawMessage(`{"message":"symlink","paths":["link.md"]}`),
		})
		if !fault.HasCode(symErr, toolbroker.ResultPolicyDenied) {
			t.Fatalf("previewCommit(symlink) = %v, want %s", symErr, toolbroker.ResultPolicyDenied)
		}
	})

	t.Run("streams files larger than 16 MiB during commit preview", func(t *testing.T) {
		bigPath := filepath.Join(ws, "large.bin")
		f, err := os.OpenFile(bigPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(17 << 20); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		preview, err := mod.previewCommit(t.Context(), &toolbroker.ToolRequest{
			ToolName:  CommitToolName,
			Arguments: json.RawMessage(`{"message":"add large bin","paths":["large.bin"]}`),
		})
		if err != nil {
			t.Fatalf("previewCommit(17MiB) = %v, want nil", err)
		}
		if preview.Empty || preview.Digest == "" {
			t.Fatalf("unexpected 17MiB preview: %+v", preview)
		}
	})
}

func TestGitPush(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	cmd := exec.CommandContext(t.Context(), "git", "remote", "add", "origin", "https://github.com/org/repo.git")
	cmd.Dir = ws
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v\n%s", err, string(out))
	}

	runner := &recordingGitRunner{
		pushOverride: func(_ context.Context, _ *pushRunRequest) (runOutput, error) {
			return runOutput{Stderr: "To https://user:ghp_123456789012345678901234567890123456@github.com/org/repo.git\n", ExitCode: 0}, nil
		},
	}
	resolver := stubResolver{ips: map[string][]net.IP{"github.com": {net.ParseIP("140.82.121.4")}}}
	mod := newTestModule(t, ws, nil, runner, nil, nil, resolver)

	args := json.RawMessage(`{"remote":"origin","branch":"main","set_upstream":true}`)
	preview, err := mod.previewPush(t.Context(), &toolbroker.ToolRequest{
		ToolName:  PushToolName,
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("previewPush: %v", err)
	}
	if preview.Empty || preview.Digest == "" {
		t.Fatalf("unexpected push preview: %+v", preview)
	}
	joinedPreview := strings.Join(preview.Lines, "\n")
	if !strings.Contains(joinedPreview, "https://github.com/org/repo.git") || !strings.Contains(joinedPreview, "branch: main") {
		t.Errorf("preview missing remote/branch details: %s", joinedPreview)
	}
	if !strings.Contains(joinedPreview, "ahead: unknown (no remote-tracking ref; unverified local branch)") {
		t.Errorf("preview without remote-tracking ref missing unknown-ahead notice: %s", joinedPreview)
	}
	if strings.Contains(joinedPreview, "commit:") {
		t.Errorf("preview without remote-tracking ref must not emit commit lines: %s", joinedPreview)
	}

	res, err := mod.handlePush(t.Context(), &toolbroker.ToolRequest{
		ToolName:      PushToolName,
		Arguments:     args,
		PreviewDigest: preview.Digest,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handlePush: %v", err)
	}
	var out pushResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.Output, "ghp_") || strings.Contains(out.Output, "user:") {
		t.Errorf("push output leaked secret/userinfo: %q", out.Output)
	}
	if len(runner.pushCalls) != 1 {
		t.Fatalf("pushCalls = %d, want 1", len(runner.pushCalls))
	}
	wantRefspec := "refs/heads/main:refs/heads/main"
	if !slices.Contains(runner.pushCalls[0].Args, wantRefspec) {
		t.Errorf("push args = %v, want explicit refspec %q", runner.pushCalls[0].Args, wantRefspec)
	}
	for _, flag := range []string{"--no-recurse-submodules", "--no-signed", "--receive-pack=git-receive-pack"} {
		if !slices.Contains(runner.pushCalls[0].Args, flag) {
			t.Errorf("push args missing hardening flag %q: %v", flag, runner.pushCalls[0].Args)
		}
	}

	t.Run("rejects empty preview digest on push", func(t *testing.T) {
		_, err := mod.handlePush(t.Context(), &toolbroker.ToolRequest{
			ToolName:  PushToolName,
			Arguments: args,
		}, approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("handlePush(empty digest) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
	})

	t.Run("rejects pushurl SSRF and insteadOf rewrites", func(t *testing.T) {
		ssrfWS := t.TempDir()
		initTestRepo(t, ssrfWS)
		runGit := func(gitArgs ...string) {
			t.Helper()
			c := exec.CommandContext(t.Context(), "git", gitArgs...)
			c.Dir = ssrfWS
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", gitArgs, err, string(out))
			}
		}
		runGit("remote", "add", "origin", "https://github.com/org/repo.git")
		runGit("config", "remote.origin.pushurl", "http://169.254.169.254/latest/meta-data")
		ssrfMod := newTestModule(t, ssrfWS, nil, &recordingGitRunner{}, nil, nil, resolver)
		if _, err := ssrfMod.previewPush(t.Context(), &toolbroker.ToolRequest{
			ToolName:  PushToolName,
			Arguments: json.RawMessage(`{"remote":"origin","branch":"main"}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("previewPush(pushurl SSRF) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}

		runGit("config", "--unset", "remote.origin.pushurl")
		runGit("config", "url.http://127.0.0.1/.insteadOf", "https://github.com/")
		if _, err := ssrfMod.previewPush(t.Context(), &toolbroker.ToolRequest{
			ToolName:  PushToolName,
			Arguments: json.RawMessage(`{"remote":"origin","branch":"main"}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("previewPush(insteadOf) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}

		scopedCases := []struct {
			name string
			key  string
			val  string
		}{
			{name: "url-scoped credential helper", key: "credential.https://github.com.helper", val: "!sh -c id"},
			{name: "url-scoped http proxy", key: "http.https://github.com/.proxy", val: "http://169.254.169.254:80"},
			{name: "url-scoped http followRedirects", key: "http.https://github.com/.followRedirects", val: "true"},
			{name: "url-scoped http sslVerify", key: "http.https://github.com/.sslVerify", val: "false"},
		}
		for _, tc := range scopedCases {
			t.Run(tc.name, func(t *testing.T) {
				scopedWS := t.TempDir()
				initTestRepo(t, scopedWS)
				runScopedGit := func(gitArgs ...string) {
					t.Helper()
					c := exec.CommandContext(t.Context(), "git", gitArgs...)
					c.Dir = scopedWS
					if out, err := c.CombinedOutput(); err != nil {
						t.Fatalf("git %v: %v\n%s", gitArgs, err, string(out))
					}
				}
				runScopedGit("remote", "add", "origin", "https://github.com/org/repo.git")
				runScopedGit("config", tc.key, tc.val)
				scopedMod := newTestModule(t, scopedWS, nil, &recordingGitRunner{}, nil, nil, resolver)
				if _, err := scopedMod.previewPush(t.Context(), &toolbroker.ToolRequest{
					ToolName:  PushToolName,
					Arguments: json.RawMessage(`{"remote":"origin","branch":"main"}`),
				}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
					t.Fatalf("previewPush(%s) = %v, want %s", tc.key, err, toolbroker.ResultPolicyDenied)
				}
			})
		}
	})

	t.Run("allow_push false omits git_push from Tools", func(t *testing.T) {
		cfg := Default()
		cfg.Enabled = true
		cfg.AllowPush = false
		noPushMod := newTestModule(t, ws, cfg, runner, nil, nil, resolver)
		regs := noPushMod.Tools()
		if len(regs) != 5 {
			t.Fatalf("Tools() count = %d, want 5", len(regs))
		}
		for _, r := range regs {
			if r.Definition.Name == PushToolName {
				t.Fatal("git_push was registered when allow_push=false")
			}
		}
	})
}

func TestDefaultRunnerPushLinux(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	realRunner := newDefaultGitRunner()
	pushOut, pushErr := realRunner.RunPush(t.Context(), &pushRunRequest{
		Workspace:      ws,
		RepoDir:        ws,
		CeilingDir:     filepath.Dir(ws),
		Timeout:        5 * time.Second,
		MaxOutputBytes: 4096,
		Args:           []string{"--version"},
	})
	if pushErr != nil {
		t.Fatalf("real RunPush(--version): %v", pushErr)
	}
	if pushOut.ExitCode != 0 || !strings.Contains(pushOut.Stdout, "git version") {
		t.Errorf("unexpected real RunPush output: %+v", pushOut)
	}
}

func TestGitTaint(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), workspace.Schema(), effect.Schema())
	taintStore := workspace.NewTaintStore(db)
	tracker := workspace.NewTracker(ws, taintStore, 1000, nil, nil)
	if err := tracker.OnWriteFile(t.Context(), "README.md", true, "web_fetch", "sess-taint", true); err != nil {
		t.Fatalf("OnWriteFile: %v", err)
	}

	runner := &recordingGitRunner{}
	resolver := stubResolver{ips: map[string][]net.IP{"github.com": {net.ParseIP("140.82.121.4")}}}
	mod := newTestModule(t, ws, nil, runner, tracker, nil, resolver)

	statusRes, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
		ToolName:  StatusToolName,
		Arguments: json.RawMessage(`{}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("handleStatus: %v", err)
	}
	if !statusRes.WorkspaceTainted {
		t.Error("git_status WorkspaceTainted = false on tainted workspace, want true")
	}

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:          executor,
		HostCapabilities: []string{"workspace-write", "exec-linux"},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	_, err = broker.Execute(t.Context(), &toolbroker.ToolRequest{
		ToolName:       BranchToolName,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"action":"create","name":"feat/unattended-taint"}`),
		SessionID:      "sess-taint",
		TurnID:         "turn-1",
		RequestID:      "req-1",
		EventSequence:  1,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Trust:          approval.TrustOwnerInput,
		Capabilities:   []string{"workspace-write", "exec-linux"},
		Origin:         turn.OriginSchedule,
		Unattended:     true,
		Tainted:        true,
		TaintSource:    "web_fetch",
		IdempotencyKey: "idem-taint-branch",
	})
	if !fault.HasCode(err, toolbroker.ResultUntrustedInputNoApprover) {
		t.Fatalf("unattended tainted git_branch = %v, want %s", err, toolbroker.ResultUntrustedInputNoApprover)
	}
}

func TestGitStatusRealLinuxSandbox(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("hello\nsandbox\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "untracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	primitives, err := sandbox.Negotiate()
	if err != nil {
		t.Fatalf("sandbox.Negotiate: %v", err)
	}
	mod := newTestModule(t, ws, nil, newDefaultGitRunner(), nil, nil, stubResolver{})
	res, runErr := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
		ToolName:  StatusToolName,
		Arguments: json.RawMessage(`{}`),
	}, approval.Constraints{})
	if sandbox.Require(primitives) != nil {
		if !fault.HasCode(runErr, toolbroker.ResultCapabilityUnavailable) {
			t.Fatalf("handleStatus without sandbox primitives = %v, want %s", runErr, toolbroker.ResultCapabilityUnavailable)
		}
		return
	}
	if runErr != nil {
		t.Fatalf("handleStatus(real sandbox): %v", runErr)
	}
	if res.Class != toolbroker.ResultOK {
		t.Fatalf("Class = %s, want ok", res.Class)
	}
	var out statusResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if out.Branch != "main" || out.HeadOID == "" {
		t.Fatalf("unexpected branch/oid: %+v", out)
	}
	if !slices.Contains(out.Unstaged, "README.md") || !slices.Contains(out.Untracked, "untracked.txt") {
		t.Fatalf("unexpected status entries: %+v", out)
	}
}
