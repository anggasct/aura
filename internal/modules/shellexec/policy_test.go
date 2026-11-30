package shellexec

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestExecPolicyASTAndDangerousFlags(t *testing.T) {
	ownerRules := []AllowRule{
		{ID: "ear_1", Pattern: "go test", Label: "go test *"},
		{ID: "ear_2", Pattern: "pytest", Label: "pytest *"},
		{ID: "ear_3", Pattern: "git commit", Label: "git commit *"},
		{ID: "ear_4", Pattern: "find", Label: "find *"},
	}

	cases := []struct {
		name             string
		command          []string
		shell            bool
		gitConfigTainted bool
		wantTaintedAuto  bool
		wantCleanAuto    bool
		wantGrantKey     string
	}{
		{name: "builtin git status", command: []string{"git", "status", "-s"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "builtin git diff", command: []string{"git", "diff", "HEAD~1"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "builtin git branch read-only", command: []string{"git", "branch", "-a"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "builtin git branch show-current", command: []string{"git", "branch", "--show-current"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "builtin git branch list pattern", command: []string{"git", "branch", "--list", "feat/*"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "git branch list followed by no-list blocked", command: []string{"git", "branch", "--list", "evil-branch", "--no-list"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git branch list followed by create-reflog blocked", command: []string{"git", "branch", "-l", "foo", "--create-reflog"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git branch create positional never auto or suggested", command: []string{"git", "branch", "evil-ref"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git branch delete blocked from auto and suggestion", command: []string{"git", "branch", "-D", "feat"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git -c blocked from auto", command: []string{"git", "-c", "core.pager=sh", "status"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git -C blocked from auto", command: []string{"git", "-C/tmp", "status"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git attached -o blocked", command: []string{"git", "diff", "-oout.txt"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git attached -x blocked", command: []string{"git", "rebase", "-xsh"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git diff --ext-diff blocked", command: []string{"git", "diff", "--ext-diff"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git status blocked when git config tainted", command: []string{"git", "status"}, gitConfigTainted: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git owner rule blocked when git config tainted", command: []string{"git", "commit", "-m", "hi"}, gitConfigTainted: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "lexical path traversal command blocked", command: []string{"/tmp/../usr/bin/git", "status"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "builtin ls", command: []string{"ls", "-la"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "excluded sort not builtin safe", command: []string{"sort", "-o", "out.txt", "in.txt"}, wantTaintedAuto: false, wantCleanAuto: false, wantGrantKey: "exec:prefix:sort"},
		{name: "excluded uniq not builtin safe", command: []string{"uniq", "a.txt", "b.txt"}, wantTaintedAuto: false, wantCleanAuto: false, wantGrantKey: "exec:prefix:uniq"},
		{name: "excluded tree not builtin safe", command: []string{"tree", "-o", "out.txt"}, wantTaintedAuto: false, wantCleanAuto: false, wantGrantKey: "exec:prefix:tree"},
		{name: "excluded file not builtin safe", command: []string{"file", "-C"}, wantTaintedAuto: false, wantCleanAuto: false, wantGrantKey: "exec:prefix:file"},
		{name: "builtin go version", command: []string{"go", "version"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "builtin go env read-only", command: []string{"go", "env", "GOPATH"}, wantTaintedAuto: true, wantCleanAuto: true},
		{name: "go env -w blocked from auto and suggestion", command: []string{"go", "env", "-w", "GOPROXY=evil"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "go env --w=true blocked", command: []string{"go", "env", "--w=true", "GOPROXY=evil"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "go env --u=true blocked", command: []string{"go", "env", "--u=true", "GOPROXY"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "go list -mod=mod blocked", command: []string{"go", "list", "-mod=mod", "./..."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "go list -mod mod space-separated blocked", command: []string{"go", "list", "-mod", "mod", "./..."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "go list -compiled blocked", command: []string{"go", "list", "-compiled", "./..."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "go test -gccgoflags blocked", command: []string{"go", "test", "-gccgoflags=-v", "./..."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "find -exec blocked", command: []string{"find", ".", "-exec", "rm", "{}", ";"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "find -delete blocked", command: []string{"find", ".", "-delete"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "find -L blocked", command: []string{"find", "-L", "."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "rg --pre blocked", command: []string{"rg", "--pre=sh", "foo"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "rg -z blocked", command: []string{"rg", "-z", "foo"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "rg bundled -iz blocked", command: []string{"rg", "-iz", "foo"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "rg bundled -iL blocked", command: []string{"rg", "-iL", "foo"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "grep -R blocked", command: []string{"grep", "-R", "foo", "."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "grep bundled -iR blocked", command: []string{"grep", "-iR", "foo", "."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "grep GNU prefix --deref blocked", command: []string{"grep", "--deref", "foo", "."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "owner rule go test wildcard", command: []string{"go", "test", "-race", "./internal/app/..."}, wantTaintedAuto: false, wantCleanAuto: true},
		{name: "owner rule go test -exec blocked", command: []string{"go", "test", "-exec", "sh", "./..."}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "owner rule pytest wildcard", command: []string{"pytest", "-q", "tests/test_a.py"}, wantTaintedAuto: false, wantCleanAuto: true},
		{name: "shell pipeline go test | grep auto-approves on clean", command: []string{"go test ./... | grep FAIL"}, shell: true, wantTaintedAuto: false, wantCleanAuto: true},
		{name: "shell pipeline with 2>&1 and head auto-approves", command: []string{"go test ./... 2>&1 | head -n 20"}, shell: true, wantTaintedAuto: false, wantCleanAuto: true},
		{name: "shell safe path-prefixed glob on go test allowed", command: []string{"go test ./pkg/*.go"}, shell: true, wantTaintedAuto: false, wantCleanAuto: true},
		{name: "shell bare glob on go list blocked", command: []string{"go list *"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell bare glob on go test blocked even with owner rule", command: []string{"go test *"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell bare glob on find blocked even with owner rule", command: []string{"find . *"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell CR rejected", command: []string{"ls\rpwd"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell redirect > blocked", command: []string{"go test ./... > out.txt"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell command subst blocked", command: []string{"echo $(whoami)"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell var expansion blocked", command: []string{"echo $HOME"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell env assignment blocked", command: []string{"PATH=/tmp ls"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell multi-statement semicolon blocked", command: []string{"ls; pwd"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell quoted dangerous flag blocked", command: []string{"find . '-exec' sh ';'"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell split quoted dangerous flag blocked", command: []string{"git diff --ext'-diff'"}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "shell backslash escape blocked", command: []string{`find . \-exec sh`}, shell: true, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "bare shell sh never auto or suggested", command: []string{"sh", "-c", "ls"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "script interpreter python3 never suggested", command: []string{"python3", "-c", "print(1)"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "versioned interpreter python3.12 never suggested", command: []string{"python3.12", "-c", "print(1)"}, wantTaintedAuto: false, wantCleanAuto: false},
		{name: "git push never suggested", command: []string{"git", "push", "origin", "main"}, wantTaintedAuto: false, wantCleanAuto: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateInvocation(tc.command, tc.shell, ownerRules, tc.gitConfigTainted)
			if got.AutoOnTainted != tc.wantTaintedAuto || got.AutoOnClean != tc.wantCleanAuto || got.GrantKey != tc.wantGrantKey {
				t.Fatalf("EvaluateInvocation(%v, shell=%t) = %+v, want tainted=%t clean=%t grant=%q",
					tc.command, tc.shell, got, tc.wantTaintedAuto, tc.wantCleanAuto, tc.wantGrantKey)
			}
		})
	}
}

func TestExecSmartPrefixDerivation(t *testing.T) {
	cases := []struct {
		name      string
		command   []string
		shell     bool
		wantKey   string
		wantLabel string
	}{
		{name: "subcommand CLI go vet", command: []string{"go", "vet", "./..."}, wantKey: "exec:prefix:go vet", wantLabel: "go vet *"},
		{name: "subcommand CLI npm test", command: []string{"npm", "test"}, wantKey: "exec:prefix:npm test", wantLabel: "npm test *"},
		{name: "subcommand CLI make verify", command: []string{"make", "verify"}, wantKey: "exec:prefix:make verify", wantLabel: "make verify *"},
		{name: "single verb golangci-lint", command: []string{"golangci-lint", "run", "./..."}, wantKey: "exec:prefix:golangci-lint", wantLabel: "golangci-lint *"},
		{name: "mixed pipeline single uncovered", command: []string{"npm test | grep PASS"}, shell: true, wantKey: "exec:prefix:npm test", wantLabel: "npm test *"},
		{name: "mixed pipeline two distinct uncovered", command: []string{"npm test && cargo test"}, shell: true, wantKey: "", wantLabel: ""},
		{name: "subcommand CLI with flag instead of subcommand", command: []string{"go", "-h"}, wantKey: "", wantLabel: ""},
		{name: "workspace relative script refused", command: []string{"./scripts/run.sh"}, wantKey: "", wantLabel: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateInvocation(tc.command, tc.shell, nil, false)
			if got.GrantKey != tc.wantKey || got.GrantLabel != tc.wantLabel {
				t.Fatalf("got (%q, %q), want (%q, %q)", got.GrantKey, got.GrantLabel, tc.wantKey, tc.wantLabel)
			}
			if got.GrantLabel != "" && len("Always allow "+got.GrantLabel) > 80 {
				t.Fatalf("button label exceeds Discord 80-char limit: %q", "Always allow "+got.GrantLabel)
			}
		})
	}
}

func TestExecAllowStoreAndOperations(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store := NewAllowStore(db)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	t.Run("validate pattern rejects forbidden and 1-token subcommand CLIs", func(t *testing.T) {
		for _, bad := range []string{
			"", "git", "go", "sh", "bash", "python3", "python3.12", "perl5", "ruby3.3", "php8.3", "lua5.4",
			"node", "nodejs", "npx", "command", "source", "busybox", "stdbuf", "awk", "sed", "sudo",
			"git branch", "git push", "git reset", "git clean", "a b c", strings.Repeat("a", 61),
		} {
			if _, _, err := ValidatePattern(bad); !fault.HasCode(err, ErrorCodeAllowInvalidPattern) {
				t.Errorf("ValidatePattern(%q) err = %v, want %q", bad, err, ErrorCodeAllowInvalidPattern)
			}
		}
	})

	t.Run("store add idempotent, soft-revoke and re-add", func(t *testing.T) {
		r1, created, err := store.Add(t.Context(), "go test *", principal.OwnerID, now)
		if err != nil || !created || r1.Pattern != "go test" || r1.Label != "go test *" {
			t.Fatalf("Add 1 = %+v, created=%t, err=%v", r1, created, err)
		}
		r2, created2, err := store.Add(t.Context(), "go test", principal.OwnerID, now.Add(time.Minute))
		if err != nil || created2 || r2.ID != r1.ID {
			t.Fatalf("Add 2 = %+v, created=%t, err=%v", r2, created2, err)
		}
		revoked, ok, err := store.Revoke(t.Context(), r1.ID, now.Add(2*time.Minute))
		if err != nil || !ok || revoked.ID != r1.ID {
			t.Fatalf("Revoke = %+v, ok=%t, err=%v", revoked, ok, err)
		}
		r3, created3, err := store.Add(t.Context(), "go test", principal.OwnerID, now.Add(3*time.Minute))
		if err != nil || !created3 || r3.ID == r1.ID {
			t.Fatalf("re-Add = %+v, created=%t, err=%v", r3, created3, err)
		}
	})

	t.Run("store enforces 256 active rule cap", func(t *testing.T) {
		capDB := sqlitetest.OpenMigrated(t, Schema())
		capStore := NewAllowStore(capDB)
		for i := range maxActiveAllowRules {
			if _, _, err := capStore.Add(t.Context(), fmt.Sprintf("tool%d", i), principal.OwnerID, now); err != nil {
				t.Fatalf("Add %d: %v", i, err)
			}
		}
		if _, _, err := capStore.Add(t.Context(), "tooloverflow", principal.OwnerID, now); !fault.HasCode(err, ErrorCodeAllowLimitExceeded) {
			t.Fatalf("overflow Add err = %v, want %q", err, ErrorCodeAllowLimitExceeded)
		}
	})

	t.Run("operations allow-add, allow-list, and allow-revoke work end to end", func(t *testing.T) {
		opDB := sqlitetest.OpenMigrated(t, Schema(), operation.Schema())
		rig := operationtest.NewRig(t, &operationtest.Options{
			DB:       opDB,
			Catalogs: []operation.Catalog{Catalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding {
				return NewOperations(opDB, func() time.Time { return now }).Bindings()
			},
		})
		for _, desc := range Catalog().Descriptors {
			if strings.HasPrefix(desc.ID, "exec.allow-") && desc.GeneratesTool() {
				t.Fatalf("exec allow operation %q must be owner-only and generate no agent tool", desc.ID)
			}
			if strings.HasPrefix(desc.ID, "exec.jobs-") && !desc.GeneratesTool() {
				t.Fatalf("exec jobs operation %q must generate an agent tool", desc.ID)
			}
		}

		caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Direct: true}
		prev, err := rig.Registry.Preview(t.Context(), operationExecAllowAdd, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"pattern":"go test"}`),
		})
		if err != nil || prev.Empty || prev.Code == "" {
			t.Fatalf("Preview = %+v, err=%v", prev, err)
		}
		addRes, err := rig.Registry.Invoke(t.Context(), operationExecAllowAdd, &operation.Call{
			Caller:         caller,
			Input:          json.RawMessage(`{"pattern":"go test"}`),
			IdempotencyKey: "exec-add-1",
			PreviewDigest:  prev.Digest,
			Confirmation:   prev.Code,
		})
		if err != nil {
			t.Fatalf("Invoke allow-add: %v", err)
		}
		var added struct {
			ID      string `json:"id"`
			Pattern string `json:"pattern"`
			Created bool   `json:"created"`
		}
		if err := json.Unmarshal(addRes.Data, &added); err != nil || !added.Created || added.Pattern != "go test" {
			t.Fatalf("added = %+v, err=%v", added, err)
		}

		dupPrev, err := rig.Registry.Preview(t.Context(), operationExecAllowAdd, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"pattern":"go test"}`),
		})
		if err != nil || !dupPrev.Empty {
			t.Fatalf("duplicate Preview = %+v, err=%v, want Empty=true", dupPrev, err)
		}

		listRes, err := rig.Registry.Invoke(t.Context(), operationExecAllowList, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if err != nil || !strings.Contains(string(listRes.Data), `"go test *"`) || !strings.Contains(string(listRes.Data), `"builtin_readonly"`) {
			t.Fatalf("allow-list = %s, err=%v", string(listRes.Data), err)
		}

		if _, err := rig.Registry.Invoke(t.Context(), operationExecAllowRevoke, &operation.Call{
			Caller:         caller,
			Input:          json.RawMessage(`{"target":"go test"}`),
			IdempotencyKey: "exec-rev-1",
		}); err != nil {
			t.Fatalf("allow-revoke: %v", err)
		}

		if _, err := rig.Registry.Preview(t.Context(), operationExecAllowAdd, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"pattern":"sh"}`),
		}); !fault.HasCode(err, ErrorCodeAllowInvalidPattern) {
			t.Fatalf("invalid pattern Preview err = %v, want %q", err, ErrorCodeAllowInvalidPattern)
		}

		if _, err := rig.Registry.Invoke(t.Context(), operationExecAllowRevoke, &operation.Call{
			Caller:         caller,
			Input:          json.RawMessage(`{"target":"go test"}`),
			IdempotencyKey: "exec-rev-2",
		}); !fault.HasCode(err, ErrorCodeAllowNotFound) {
			t.Fatalf("revoking absent rule err = %v, want %q", err, ErrorCodeAllowNotFound)
		}
	})
}

func TestExecWorkspaceCwdConfinement(t *testing.T) {
	ws := t.TempDir()
	sub := filepath.Join(ws, "sub", "pkg")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "regular.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	var gotSpec sandbox.Spec
	adapter, err := NewAdapter(&Options{
		Workspace:      ws,
		Timeout:        5 * time.Second,
		MaxStdoutBytes: 4096,
		MaxStderrBytes: 4096,
		runner: func(_ context.Context, spec *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
			gotSpec = *spec
			return sandbox.Result{ExitCode: 0, Stdout: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}

	if runtime.GOOS == "linux" {
		res, err := adapter(t.Context(), &toolbroker.ToolRequest{
			ToolName:    "exec",
			ToolVersion: "v1",
			Arguments:   json.RawMessage(`{"command":["pwd"],"cwd":"sub/pkg"}`),
		}, approval.Constraints{})
		if err != nil || res.Class != toolbroker.ResultOK {
			t.Fatalf("cwd exec = %+v, err=%v", res, err)
		}
		if gotSpec.WorkingDir != ws || gotSpec.Subdir != "sub/pkg" {
			t.Fatalf("spec = (WorkingDir=%q, Subdir=%q), want (%q, %q)", gotSpec.WorkingDir, gotSpec.Subdir, ws, "sub/pkg")
		}
		if !hasEnvironmentKey(gotSpec.AllowEnv, "GIT_OPTIONAL_LOCKS") {
			t.Fatalf("expected GIT_OPTIONAL_LOCKS=0 in AllowEnv: %v", gotSpec.AllowEnv)
		}
		resDot, err := adapter(t.Context(), &toolbroker.ToolRequest{
			ToolName:    "exec",
			ToolVersion: "v1",
			Arguments:   json.RawMessage(`{"command":["pwd"],"cwd":"."}`),
		}, approval.Constraints{})
		if err != nil || resDot.Class != toolbroker.ResultOK || gotSpec.Subdir != "" {
			t.Fatalf("cwd dot = %+v, subdir=%q, err=%v", resDot, gotSpec.Subdir, err)
		}
	}

	for _, tc := range []struct {
		name     string
		cwd      string
		wantCode toolbroker.ResultClass
	}{
		{name: "traversal", cwd: "../outside", wantCode: toolbroker.ResultPolicyDenied},
		{name: "absolute", cwd: outside, wantCode: toolbroker.ResultPolicyDenied},
		{name: "symlink", cwd: "link", wantCode: toolbroker.ResultPolicyDenied},
		{name: "missing", cwd: "does-not-exist", wantCode: toolbroker.ResultInvalidArgument},
		{name: "regular_file", cwd: "regular.txt", wantCode: toolbroker.ResultInvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS != "linux" && (tc.name == "symlink" || tc.name == "missing" || tc.name == "regular_file") {
				_, err := adapter(t.Context(), &toolbroker.ToolRequest{
					ToolName:    "exec",
					ToolVersion: "v1",
					Arguments:   json.RawMessage(`{"command":["pwd"],"cwd":"` + tc.cwd + `"}`),
				}, approval.Constraints{})
				if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
					t.Fatalf("non-linux cwd err = %v, want capability_unavailable", err)
				}
				return
			}
			_, err := adapter(t.Context(), &toolbroker.ToolRequest{
				ToolName:    "exec",
				ToolVersion: "v1",
				Arguments:   json.RawMessage(`{"command":["pwd"],"cwd":"` + tc.cwd + `"}`),
			}, approval.Constraints{})
			if !fault.HasCode(err, tc.wantCode) {
				t.Fatalf("cwd %q err = %v, want %q", tc.cwd, err, tc.wantCode)
			}
		})
	}
}
