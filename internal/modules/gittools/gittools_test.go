package gittools

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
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
		{name: "status accepts traversal repo_path syntax for runtime confinement check", tool: StatusToolName, args: `{"repo_path":"../outside"}`, ok: true},
		{name: "status accepts absolute repo_path syntax for runtime confinement check", tool: StatusToolName, args: `{"repo_path":"/etc"}`, ok: true},
		{name: "status rejects backslash repo_path", tool: StatusToolName, args: `{"repo_path":"a\\b"}`, ok: false},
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

func TestDefaultRunnerHardening(t *testing.T) {
	ws := t.TempDir()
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

func TestLocalGitApprovalScoper(t *testing.T) {
	t.Parallel()
	for _, toolName := range []string{BranchToolName, CommitToolName} {
		scope, err := localGitApprovalScoper(t.Context(), &toolbroker.ToolRequest{ToolName: toolName})
		if err != nil {
			t.Fatalf("scoper(%s): %v", toolName, err)
		}
		if !scope.AutoOnClean || scope.AutoOnTainted {
			t.Fatalf("scoper(%s) = %+v, want AutoOnClean=true AutoOnTainted=false", toolName, scope)
		}
	}
	pushScope, err := localGitApprovalScoper(t.Context(), &toolbroker.ToolRequest{ToolName: PushToolName})
	if err != nil {
		t.Fatalf("scoper(git_push): %v", err)
	}
	if pushScope.AutoOnClean || pushScope.AutoOnTainted {
		t.Fatalf("scoper(git_push) = %+v, want zero scope", pushScope)
	}
}
