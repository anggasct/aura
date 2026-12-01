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
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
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

type stubResolver struct {
	ips map[string][]net.IP
}

func (s stubResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	if addrs, ok := s.ips[host]; ok {
		return addrs, nil
	}
	return nil, errors.New("unknown host")
}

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
	truncated := false
	if req.MaxOutputBytes > 0 && int64(len(outStr)) > req.MaxOutputBytes {
		outStr, truncated = capStringBytes(outStr, req.MaxOutputBytes)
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

func TestConfigValidation(t *testing.T) {
	def := Default()
	if def.Enabled {
		t.Fatal("Default().Enabled = true, want false")
	}
	if !def.AllowPush {
		t.Fatal("Default().AllowPush = false, want true")
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v", err)
	}

	invalid := Default()
	invalid.Enabled = false
	invalid.Timeout = configkit.Duration(500 * time.Millisecond)
	invalid.PushTimeout = configkit.Duration(1 * time.Second)
	invalid.MaxDiffBytes = 100
	invalid.MaxDiffLines = 1
	invalid.MaxLogEntries = 0
	invalid.MaxOutputBytes = 100
	invalid.AuthorName = "bad\nname"
	invalid.AuthorEmail = strings.Repeat("a", 200)
	if err := invalid.Validate(); err == nil {
		t.Fatal("expected invalid config to fail validation even when disabled")
	}
}

func TestArgumentValidation(t *testing.T) {
	defs := map[string]tools.Definition{}
	for _, d := range ToolDefinitions() {
		defs[d.Name] = d
	}
	cases := []struct {
		name string
		tool string
		args string
		ok   bool
	}{
		{name: "status valid default", tool: StatusToolName, args: `{}`, ok: true},
		{name: "status rejects unknown arg", tool: StatusToolName, args: `{"extra":true}`, ok: false},
		{name: "status rejects leading dash repo_path", tool: StatusToolName, args: `{"repo_path":"--exec"}`, ok: false},
		{name: "status rejects traversal repo_path", tool: StatusToolName, args: `{"repo_path":"../outside"}`, ok: false},
		{name: "status rejects absolute repo_path", tool: StatusToolName, args: `{"repo_path":"/etc"}`, ok: false},
		{name: "status rejects NUL byte", tool: StatusToolName, args: "{\"repo_path\":\"a\\u0000b\"}", ok: false},

		{name: "diff valid staged", tool: DiffToolName, args: `{"staged":true,"paths":["README.md"]}`, ok: true},
		{name: "diff rejects staged with base_ref", tool: DiffToolName, args: `{"staged":true,"base_ref":"HEAD~1"}`, ok: false},
		{name: "diff rejects head_ref without base_ref", tool: DiffToolName, args: `{"head_ref":"HEAD"}`, ok: false},
		{name: "diff rejects leading dash base_ref", tool: DiffToolName, args: `{"base_ref":"--output=/tmp/x"}`, ok: false},
		{name: "diff rejects pathspec magic colon", tool: DiffToolName, args: `{"paths":[":(top)README.md"]}`, ok: false},
		{name: "diff rejects leading dash path", tool: DiffToolName, args: `{"paths":["-n"]}`, ok: false},

		{name: "log valid with ancestry", tool: LogToolName, args: `{"ref":"HEAD~1","limit":5,"path":"README.md"}`, ok: true},
		{name: "log rejects leading dash ref", tool: LogToolName, args: `{"ref":"--all"}`, ok: false},
		{name: "log rejects traversal path", tool: LogToolName, args: `{"path":"../secret"}`, ok: false},

		{name: "branch valid create", tool: BranchToolName, args: `{"action":"create","name":"feat/demo","from_ref":"HEAD"}`, ok: true},
		{name: "branch rejects delete action", tool: BranchToolName, args: `{"action":"delete","name":"main"}`, ok: false},
		{name: "branch rejects force flag name", tool: BranchToolName, args: `{"action":"create","name":"-D"}`, ok: false},
		{name: "branch rejects lock suffix", tool: BranchToolName, args: `{"action":"create","name":"feat.lock"}`, ok: false},
		{name: "branch rejects from_ref on checkout", tool: BranchToolName, args: `{"action":"checkout","name":"main","from_ref":"HEAD"}`, ok: false},

		{name: "commit valid paths", tool: CommitToolName, args: `{"message":"feat: add file","paths":["a.go"]}`, ok: true},
		{name: "commit valid staged_only", tool: CommitToolName, args: `{"message":"feat: staged","staged_only":true}`, ok: true},
		{name: "commit rejects neither paths nor staged_only", tool: CommitToolName, args: `{"message":"feat: empty"}`, ok: false},
		{name: "commit rejects both paths and staged_only", tool: CommitToolName, args: `{"message":"feat: both","paths":["a.go"],"staged_only":true}`, ok: false},
		{name: "commit rejects unknown no_verify flag", tool: CommitToolName, args: `{"message":"feat: x","staged_only":true,"no_verify":true}`, ok: false},
		{name: "commit rejects unknown amend flag", tool: CommitToolName, args: `{"message":"feat: x","staged_only":true,"amend":true}`, ok: false},
		{name: "commit rejects leading dash path", tool: CommitToolName, args: `{"message":"feat: x","paths":["--all"]}`, ok: false},
		{name: "commit rejects dot path", tool: CommitToolName, args: `{"message":"feat: x","paths":["."]}`, ok: false},
		{name: "commit rejects glob path", tool: CommitToolName, args: `{"message":"feat: x","paths":["*.go"]}`, ok: false},

		{name: "push valid", tool: PushToolName, args: `{"remote":"origin","branch":"feat/demo"}`, ok: true},
		{name: "push rejects force flag", tool: PushToolName, args: `{"remote":"origin","branch":"main","force":true}`, ok: false},
		{name: "push rejects plus refspec branch", tool: PushToolName, args: `{"remote":"origin","branch":"+main"}`, ok: false},
		{name: "push rejects colon refspec branch", tool: PushToolName, args: `{"remote":"origin","branch":"main:other"}`, ok: false},
		{name: "push rejects leading dash remote", tool: PushToolName, args: `{"remote":"--upload-pack=sh","branch":"main"}`, ok: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := defs[tc.tool]
			_, err := def.Validate(json.RawMessage(tc.args))
			if tc.ok && err != nil {
				t.Fatalf("Validate(%s) = %v, want nil", tc.args, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("Validate(%s) = nil, want error", tc.args)
			}
		})
	}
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

func TestGitPushEgress(t *testing.T) {
	resolver := stubResolver{
		ips: map[string][]net.IP{
			"github.com":       {net.ParseIP("140.82.121.4")},
			"internal.local":   {net.ParseIP("10.0.0.5")},
			"loopback.example": {net.ParseIP("127.0.0.1")},
			"linklocal.test":   {net.ParseIP("169.254.1.10")},
			"metadata.test":    {net.ParseIP("169.254.169.254")},
		},
	}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{name: "public https", raw: "https://github.com/org/repo.git", ok: true},
		{name: "public ipv6 https", raw: "https://[2606:2800:220:1:248:1893:25c8:1946]/org/repo.git", ok: true},
		{name: "public ssh url", raw: "ssh://git@github.com/org/repo.git", ok: true},
		{name: "public scp ssh", raw: "git@github.com:org/repo.git", ok: true},
		{name: "file scheme", raw: "file:///tmp/repo.git", ok: false},
		{name: "ext scheme", raw: "ext::sh -c id", ok: false},
		{name: "fd scheme", raw: "fd::3", ok: false},
		{name: "http scheme", raw: "http://github.com/org/repo.git", ok: false},
		{name: "local path", raw: "/tmp/bare.git", ok: false},
		{name: "loopback", raw: "https://loopback.example/org/repo.git", ok: false},
		{name: "rfc1918", raw: "https://internal.local/org/repo.git", ok: false},
		{name: "link local", raw: "https://linklocal.test/org/repo.git", ok: false},
		{name: "cloud metadata", raw: "https://metadata.test/org/repo.git", ok: false},
		{name: "ipv6 cloud metadata", raw: "https://[fd00:ec2::254]/org/repo.git", ok: false},
		{name: "https embedded password", raw: "https://user:secretpass@github.com/org/repo.git", ok: false},
		{name: "ssh embedded password", raw: "ssh://git:secretpass@github.com/org/repo.git", ok: false},
		{name: "ssh leading dash user", raw: "ssh://-oProxyCommand=id@github.com/org/repo.git", ok: false},
		{name: "scp leading dash host", raw: "git@-oProxyCommand=id:org/repo.git", ok: false},
		{name: "scp at in host", raw: "git@a@github.com:org/repo.git", ok: false},
		{name: "query string", raw: "https://github.com/org/repo.git?token=abc", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseAndValidateRemoteURL(t.Context(), tc.raw, resolver)
			if tc.ok && err != nil {
				t.Fatalf("parseAndValidateRemoteURL(%q) = %v, want nil", tc.raw, err)
			}
			if !tc.ok && !fault.HasCode(err, ErrorCodeEgressDenied) {
				t.Fatalf("parseAndValidateRemoteURL(%q) = %v, want %s", tc.raw, err, ErrorCodeEgressDenied)
			}
		})
	}
}

func TestSecretRedaction(t *testing.T) {
	vault := secret.New()
	vault.Set("api_key", "super-secret-token-value")
	input := "fatal: unable to access https://alice@corp:p@ss123@github.com/org/repo.git and ssh://bob:pw@git.example.com/a and super-secret-token-value and ghp_123456789012345678901234567890123456"
	got := redactText(input, vault)
	for _, leaked := range []string{"alice@corp", "p@ss123", "bob:pw", "super-secret-token-value", "ghp_123456789012345678901234567890123456"} {
		if strings.Contains(got, leaked) {
			t.Errorf("redacted text still contains %q: %q", leaked, got)
		}
	}
	if !strings.Contains(got, "https://[REDACTED]@github.com/org/repo.git") {
		t.Errorf("expected redacted https URL in %q", got)
	}
	if !strings.Contains(got, "ssh://[REDACTED]@git.example.com/a") {
		t.Errorf("expected redacted ssh URL in %q", got)
	}
}

func TestDefaultRunnerHardeningAndPush(t *testing.T) {
	ws := t.TempDir()
	initTestRepo(t, ws)

	var capturedSpec *sandbox.Spec
	var capturedArgs []string
	runner := &defaultGitRunner{
		sandboxRun: func(_ context.Context, spec *sandbox.Spec, _ string, args ...string) (sandbox.Result, error) {
			specCopy := *spec
			capturedSpec = &specCopy
			capturedArgs = slices.Clone(args)
			return sandbox.Result{Stdout: "ok", ExitCode: 0}, nil
		},
	}
	_, err := runner.RunLocal(t.Context(), &localRunRequest{
		Workspace:    ws,
		Writable:     false,
		DisableHooks: true,
		CeilingDir:   filepath.Dir(ws),
		Timeout:      5 * time.Second,
		Args:         []string{"status"},
	})
	if err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	if capturedSpec.Profile != sandbox.ProfileReadOnly || len(capturedSpec.ReadWritePaths) != 0 {
		t.Errorf("read-only RunLocal spec = profile:%q rw:%v, want read_only + nil", capturedSpec.Profile, capturedSpec.ReadWritePaths)
	}
	for _, wantArg := range []string{"protocol.allow=never", "credential.helper=", "core.askPass=", "http.followRedirects=false", "core.hooksPath=/dev/null", "core.attributesFile=/dev/null"} {
		if !slices.Contains(capturedArgs, wantArg) {
			t.Errorf("RunLocal missing hardening arg %q in %v", wantArg, capturedArgs)
		}
	}
	for _, wantEnv := range []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1", "GIT_ASKPASS=", "SSH_ASKPASS="} {
		if !slices.Contains(capturedSpec.AllowEnv, wantEnv) {
			t.Errorf("RunLocal missing env %q in %v", wantEnv, capturedSpec.AllowEnv)
		}
	}

	realRunner := newDefaultGitRunner()
	pushOut, pushErr := realRunner.RunPush(t.Context(), &pushRunRequest{
		Workspace:      ws,
		RepoDir:        ws,
		CeilingDir:     filepath.Dir(ws),
		Timeout:        5 * time.Second,
		MaxOutputBytes: 4096,
		Args:           []string{"--version"},
	})
	if runtime.GOOS != "linux" {
		if !fault.HasCode(pushErr, ErrorCodeCapabilityUnavailable) {
			t.Fatalf("non-linux RunPush = %v, want %s", pushErr, ErrorCodeCapabilityUnavailable)
		}
		return
	}
	if pushErr != nil {
		t.Fatalf("real RunPush(--version): %v", pushErr)
	}
	if pushOut.ExitCode != 0 || !strings.Contains(pushOut.Stdout, "git version") {
		t.Errorf("unexpected real RunPush output: %+v", pushOut)
	}
}

func TestSSHIdentityFileValidationAndPushWiring(t *testing.T) {
	dir := t.TempDir()
	goodKey := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(goodKey, []byte("dummy-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	badPermKey := filepath.Join(dir, "id_bad_perm")
	if err := os.WriteFile(badPermKey, []byte("dummy-key"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkKey := filepath.Join(dir, "id_link")
	if err := os.Symlink(goodKey, symlinkKey); err != nil {
		t.Fatal(err)
	}

	cfg := Default()
	cfg.Enabled = true
	cfg.SSHIdentityFile = goodKey
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate(0600 key) = %v, want nil", err)
	}

	pushArgs := gitHardeningArgs(true, true, false, goodKey)
	wantSSH := "core.sshCommand=/usr/bin/ssh -F /dev/null -o BatchMode=yes -o ProxyCommand=none -o StrictHostKeyChecking=yes -i " + goodKey + " -o IdentitiesOnly=yes"
	if !slices.Contains(pushArgs, wantSSH) {
		t.Errorf("push args missing identity sshCommand %q in %v", wantSSH, pushArgs)
	}
	localArgs := gitHardeningArgs(true, false, true, goodKey)
	if slices.Contains(localArgs, wantSSH) {
		t.Errorf("local args must never attach ssh_identity_file: %v", localArgs)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "0644 permissions", path: badPermKey},
		{name: "symlink", path: symlinkKey},
		{name: "missing file", path: filepath.Join(dir, "does-not-exist")},
		{name: "relative path", path: "relative/id_ed25519"},
		{name: "unsafe shell chars", path: "/tmp/id;rm -rf /"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badCfg := Default()
			badCfg.Enabled = true
			badCfg.SSHIdentityFile = tc.path
			if err := badCfg.Validate(); err == nil {
				t.Fatalf("Validate(%s) = nil, want error", tc.name)
			}
			if err := validateSSHIdentityFile(tc.path); !fault.HasCode(err, ErrorCodeInvalidArgument) {
				t.Fatalf("validateSSHIdentityFile(%s) = %v, want %s", tc.name, err, ErrorCodeInvalidArgument)
			}
		})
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
