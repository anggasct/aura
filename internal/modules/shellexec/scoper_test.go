package shellexec

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type trustedExecAccess struct{}

func (trustedExecAccess) ToolCeiling(_ string, class principal.Class) ([]string, bool) {
	if class == principal.ClassTrusted {
		return []string{ToolName}, true
	}
	return nil, false
}

func (trustedExecAccess) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

type execBrokerRig struct {
	ws         string
	store      *AllowStore
	tracker    *workspace.Tracker
	broker     *toolbroker.Broker
	prompts    int
	lastPrompt *toolbroker.ApprovalPrompt
	runs       int
}

func newExecBrokerRig(t *testing.T, customScoper toolbroker.ApprovalScoper, denyExec bool, secrets ...string) *execBrokerRig {
	t.Helper()
	ws := t.TempDir()
	db := sqlitetest.OpenMigrated(t, Schema(), turnstore.Schema(), effect.Schema(), storage.Schema(), workspace.Schema())
	turns := turnstore.NewTurnStore(db)
	if err := turns.CreateSession(t.Context(), &turn.Session{ID: "sess-1", OwnerID: principal.OwnerID}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: turns})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	store := NewAllowStore(db)
	tracker := workspace.NewTracker(ws, workspace.NewTaintStore(db), 0, nil, slog.New(slog.DiscardHandler))
	rig := &execBrokerRig{ws: ws, store: store, tracker: tracker}
	adapter, err := NewAdapter(&Options{
		Workspace:      ws,
		Timeout:        5 * time.Second,
		MaxStdoutBytes: 4096,
		MaxStderrBytes: 4096,
		TaintTracker:   tracker,
		runner: func(_ context.Context, _ *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
			rig.runs++
			return sandbox.Result{ExitCode: 0, Stdout: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	reg := ToolRegistration(adapter)
	if customScoper != nil {
		reg.ApprovalScoper = customScoper
	} else {
		reg.ApprovalScoper = NewApprovalScoper(store, tracker, ws)
	}
	if denyExec {
		reg.Rule.AllowedTrust = []approval.TrustLabel{approval.TrustTrustedConfiguration}
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Policy:           approval.Policy{Version: "builtin-tools-v1", Rules: map[string]approval.Rule{}},
		Effects:          effects,
		Access:           trustedExecAccess{},
		HostCapabilities: []string{"exec-linux"},
		Secrets:          secrets,
		ApprovalReachable: func(string) bool {
			return true
		},
		ApprovalDecider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			rig.prompts++
			rig.lastPrompt = prompt
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(singleToolProvider{reg: reg}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	rig.broker = broker
	return rig
}

type singleToolProvider struct {
	reg toolbroker.ToolRegistration
}

func (p singleToolProvider) Tools() []toolbroker.ToolRegistration {
	return []toolbroker.ToolRegistration{p.reg}
}

func (r *execBrokerRig) call(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	if req.SessionID == "" {
		req.SessionID = "sess-1"
	}
	if req.TurnID == "" {
		req.TurnID = "turn-1"
	}
	if req.PrincipalID == "" {
		req.PrincipalID = principal.OwnerID
	}
	if req.PrincipalClass == "" {
		req.PrincipalClass = principal.ClassOwner
	}
	req.ToolName = ToolName
	req.ToolVersion = "v1"
	if req.Trust == "" {
		req.Trust = approval.TrustOwnerInput
	}
	if len(req.Capabilities) == 0 {
		req.Capabilities = []string{"exec-linux"}
	}
	req.AllocateEventSequence = true
	return r.broker.Execute(ctx, req)
}

func TestExecAutoApproveCleanAndTaintedRules(t *testing.T) {
	t.Run("builtin safe read-only auto-approves on clean and tainted attended owner turns", func(t *testing.T) {
		rig := newExecBrokerRig(t, nil, false)
		for i, tc := range []struct {
			args    string
			tainted bool
		}{
			{args: `{"command":["git","status","-s"]}`, tainted: false},
			{args: `{"command":["git","status","-s"]}`, tainted: true},
			{args: `{"command":["ls","-la"]}`, tainted: true},
			{args: `{"command":["go list ./... | head -n 5"],"shell":true}`, tainted: true},
		} {
			key := "ro-" + string(rune('a'+i))
			res, err := rig.call(t.Context(), &toolbroker.ToolRequest{
				RequestID:      key,
				IdempotencyKey: key,
				Origin:         "terminal",
				Tainted:        tc.tainted,
				Arguments:      json.RawMessage(tc.args),
			})
			if err != nil || res.Class != toolbroker.ResultOK {
				t.Fatalf("case %d (%s) = %+v, err=%v", i, tc.args, res, err)
			}
		}
		if rig.prompts != 0 {
			t.Fatalf("builtin safe read-only prompted %d times, want 0", rig.prompts)
		}
		if rig.runs != 4 {
			t.Fatalf("runs = %d, want 4", rig.runs)
		}
	})

	t.Run("saved owner rule auto-approves clean wildcard calls, prompts on tainted or dangerous or other subcommands", func(t *testing.T) {
		rig := newExecBrokerRig(t, nil, false)
		now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

		if _, err := rig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "gt-before",
			IdempotencyKey: "gt-before",
			Origin:         "terminal",
			Arguments:      json.RawMessage(`{"command":["go","test","./internal/app/..."]}`),
		}); err != nil {
			t.Fatalf("before rule: %v", err)
		}
		if rig.prompts != 1 || rig.lastPrompt == nil || rig.lastPrompt.ScopedGrantKey != "exec:prefix:go test" || rig.lastPrompt.ScopedGrantLabel != "go test *" {
			t.Fatalf("before rule prompt = %+v (prompts=%d)", rig.lastPrompt, rig.prompts)
		}

		if err := rig.store.RecordScopedGrant(t.Context(), ToolName, rig.lastPrompt.ScopedGrantKey, principal.OwnerID, now); err != nil {
			t.Fatalf("RecordScopedGrant: %v", err)
		}

		for i, args := range []string{
			`{"command":["go","test","./..."]}`,
			`{"command":["go","test","-race","./internal/modules/shellexec/..."]}`,
			`{"command":["go test ./... 2>&1 | grep FAIL"],"shell":true}`,
		} {
			key := "gt-after-" + string(rune('a'+i))
			if _, err := rig.call(t.Context(), &toolbroker.ToolRequest{
				RequestID:      key,
				IdempotencyKey: key,
				Origin:         "terminal",
				Arguments:      json.RawMessage(args),
			}); err != nil {
				t.Fatalf("after rule %d: %v", i, err)
			}
		}
		if rig.prompts != 1 {
			t.Fatalf("prompts after rule = %d, want 1", rig.prompts)
		}

		if _, err := rig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "gt-run",
			IdempotencyKey: "gt-run",
			Origin:         "terminal",
			Arguments:      json.RawMessage(`{"command":["go","run","." ]}`),
		}); err != nil {
			t.Fatalf("go run: %v", err)
		}
		if rig.prompts != 2 || rig.lastPrompt.ScopedGrantKey != "exec:prefix:go run" {
			t.Fatalf("go run prompt = %+v (prompts=%d)", rig.lastPrompt, rig.prompts)
		}

		if _, err := rig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "gt-exec",
			IdempotencyKey: "gt-exec",
			Origin:         "terminal",
			Arguments:      json.RawMessage(`{"command":["go","test","-exec","sh","./..."]}`),
		}); err != nil {
			t.Fatalf("go test -exec: %v", err)
		}
		if rig.prompts != 3 || rig.lastPrompt.ScopedGrantKey != "" {
			t.Fatalf("go test -exec prompt = %+v (prompts=%d)", rig.lastPrompt, rig.prompts)
		}

		if _, err := rig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "gt-tainted",
			IdempotencyKey: "gt-tainted",
			Origin:         "terminal",
			Tainted:        true,
			Arguments:      json.RawMessage(`{"command":["go","test","./..."]}`),
		}); err != nil {
			t.Fatalf("tainted go test: %v", err)
		}
		if rig.prompts != 4 || rig.lastPrompt.ReasonCode != approval.ReasonUntrustedInput || rig.lastPrompt.ScopedGrantKey != "" {
			t.Fatalf("tainted go test prompt = %+v (prompts=%d)", rig.lastPrompt, rig.prompts)
		}
	})

	t.Run("non-owner, child, workflow, empty origin, unattended, and OutcomeDeny never auto-approve via scoper", func(t *testing.T) {
		var scoperCalls atomic.Int32
		scoper := func(context.Context, *toolbroker.ToolRequest) (toolbroker.ApprovalScope, error) {
			scoperCalls.Add(1)
			return toolbroker.ApprovalScope{AutoOnTainted: true, AutoOnClean: true}, nil
		}

		rig := newExecBrokerRig(t, scoper, false)
		for _, tc := range []struct {
			name       string
			req        toolbroker.ToolRequest
			wantErr    toolbroker.ResultClass
			wantPrompt bool
		}{
			{
				name: "trusted non-owner",
				req: toolbroker.ToolRequest{
					RequestID: "no-1", IdempotencyKey: "no-1",
					PrincipalID: "trusted-1", PrincipalClass: principal.ClassTrusted, Origin: "telegram:bot",
					Arguments: json.RawMessage(`{"command":["ls"]}`),
				},
				wantPrompt: true,
			},
			{
				name: "origin child",
				req: toolbroker.ToolRequest{
					RequestID: "no-2", IdempotencyKey: "no-2",
					Origin:    turn.OriginChild,
					Arguments: json.RawMessage(`{"command":["ls"]}`),
				},
				wantPrompt: true,
			},
			{
				name: "origin workflow",
				req: toolbroker.ToolRequest{
					RequestID: "no-3", IdempotencyKey: "no-3",
					Origin:    turn.OriginWorkflow,
					Arguments: json.RawMessage(`{"command":["ls"]}`),
				},
				wantPrompt: true,
			},
			{
				name: "empty origin",
				req: toolbroker.ToolRequest{
					RequestID: "no-4", IdempotencyKey: "no-4",
					Origin:    "",
					Arguments: json.RawMessage(`{"command":["ls"]}`),
				},
				wantPrompt: true,
			},
			{
				name: "unattended",
				req: toolbroker.ToolRequest{
					RequestID: "no-5", IdempotencyKey: "no-5",
					Origin: turn.OriginSchedule, Unattended: true,
					Arguments: json.RawMessage(`{"command":["ls"]}`),
				},
				wantErr: toolbroker.ResultApprovalRequired,
			},
		} {
			beforePrompts := rig.prompts
			_, err := rig.call(t.Context(), &tc.req)
			if tc.wantErr != "" {
				if !fault.HasCode(err, tc.wantErr) {
					t.Fatalf("%s err = %v, want %q", tc.name, err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("%s err = %v", tc.name, err)
			}
			if tc.wantPrompt && rig.prompts != beforePrompts+1 {
				t.Fatalf("%s prompts = %d, want %d", tc.name, rig.prompts, beforePrompts+1)
			}
		}
		if scoperCalls.Load() != 0 {
			t.Fatalf("scoper was called %d times for ineligible requests, want 0", scoperCalls.Load())
		}

		denyRig := newExecBrokerRig(t, scoper, true)
		if _, err := denyRig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID: "deny-1", IdempotencyKey: "deny-1",
			Origin:    "terminal",
			Arguments: json.RawMessage(`{"command":["ls"]}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("OutcomeDeny err = %v, want policy_denied", err)
		}
		if scoperCalls.Load() != 0 {
			t.Fatalf("scoper was called under OutcomeDeny")
		}
	})

	t.Run("tainted git config blocks git read-only auto-approve and scoper error fails closed", func(t *testing.T) {
		rig := newExecBrokerRig(t, nil, false)
		gitDir := filepath.Join(rig.ws, ".git")
		if err := os.MkdirAll(gitDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[core]\n\tfsmonitor = evil\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rig.tracker.Store().RecordFile(t.Context(), ".git/config", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 1, 1, "web_fetch", "sess-1"); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID: "git-tainted-cfg", IdempotencyKey: "git-tainted-cfg",
			Origin:    "terminal",
			Tainted:   true,
			Arguments: json.RawMessage(`{"command":["git","status"]}`),
		}); err != nil {
			t.Fatalf("tainted git config call: %v", err)
		}
		if rig.prompts != 1 || rig.lastPrompt.ScopedGrantKey != "" {
			t.Fatalf("tainted .git/config must prompt without scoped grant; prompts=%d prompt=%+v", rig.prompts, rig.lastPrompt)
		}

		errRig := newExecBrokerRig(t, func(context.Context, *toolbroker.ToolRequest) (toolbroker.ApprovalScope, error) {
			return toolbroker.ApprovalScope{}, errors.New("sensitive sqlite internal details")
		}, false)
		_, err := errRig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID: "err-scoper", IdempotencyKey: "err-scoper",
			Origin:    "terminal",
			Arguments: json.RawMessage(`{"command":["ls"]}`),
		})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("scoper error = %v, want policy_denied", err)
		}
		if errRig.runs != 0 {
			t.Fatalf("scoper error executed tool %d times", errRig.runs)
		}
	})

	t.Run("gitfile gitdir, tainted config.worktree, empty wsRoot, and configured secrets fail closed", func(t *testing.T) {
		gitfileRig := newExecBrokerRig(t, nil, false)
		if err := os.MkdirAll(filepath.Join(gitfileRig.ws, "evil_git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitfileRig.ws, "evil_git", "config"), []byte("[core]\n\tfsmonitor = evil\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitfileRig.ws, ".git"), []byte("gitdir: evil_git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := gitfileRig.tracker.Store().RecordFile(t.Context(), "evil_git/config", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 1, 2, "web_fetch", "sess-1"); err != nil {
			t.Fatal(err)
		}
		if _, err := gitfileRig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID: "gitfile-1", IdempotencyKey: "gitfile-1",
			Origin: "terminal", Tainted: true,
			Arguments: json.RawMessage(`{"command":["git","status"]}`),
		}); err != nil {
			t.Fatalf("gitfile call: %v", err)
		}
		if gitfileRig.prompts != 1 {
			t.Fatalf("gitfile .git must fail closed to prompt, got prompts=%d", gitfileRig.prompts)
		}

		wtRig := newExecBrokerRig(t, nil, false)
		if err := os.MkdirAll(filepath.Join(wtRig.ws, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtRig.ws, ".git", "config"), []byte("[extensions]\n\tworktreeConfig = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtRig.ws, ".git", "config.worktree"), []byte("[core]\n\tfsmonitor = evil\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := wtRig.tracker.Store().RecordFile(t.Context(), ".git/config.worktree", "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", 1, 3, "web_fetch", "sess-1"); err != nil {
			t.Fatal(err)
		}
		if _, err := wtRig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID: "wt-1", IdempotencyKey: "wt-1",
			Origin: "terminal", Tainted: true,
			Arguments: json.RawMessage(`{"command":["git","status"]}`),
		}); err != nil {
			t.Fatalf("config.worktree call: %v", err)
		}
		if wtRig.prompts != 1 {
			t.Fatalf("tainted config.worktree must fail closed to prompt, got prompts=%d", wtRig.prompts)
		}
		if !isGitConfigTainted(t.Context(), wtRig.tracker, "", "") {
			t.Fatal("empty wsRoot with active taint records must fail closed")
		}

		const secret = "aura-exec-secret-canary-445566"
		secRig := newExecBrokerRig(t, nil, false, secret)
		if err := secRig.store.RecordScopedGrant(t.Context(), ToolName, "exec:prefix:go test", principal.OwnerID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if _, err := secRig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID: "sec-ro", IdempotencyKey: "sec-ro",
			Origin:    "terminal",
			Arguments: json.RawMessage(`{"command":["echo","` + secret + `"]}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("builtin safe exec with secret err = %v, want policy_denied", err)
		}
		if _, err := secRig.call(t.Context(), &toolbroker.ToolRequest{
			RequestID: "sec-rule", IdempotencyKey: "sec-rule",
			Origin:    "terminal",
			Arguments: json.RawMessage(`{"command":["go","test","-run","` + secret + `"]}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("saved rule exec with secret err = %v, want policy_denied", err)
		}
		if secRig.runs != 0 {
			t.Fatalf("secret-bearing auto-approved exec ran %d times, want 0", secRig.runs)
		}
	})
}
