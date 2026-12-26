package app

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/modules/artifacts"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/modules/gittools"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/approval"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func allBuiltinToolDefinitions() []tools.Definition {
	var all []tools.Definition
	all = append(all, filesystem.ToolDefinitions()...)
	all = append(all, shellexec.ToolDefinition())
	all = append(all, codeexec.ToolDefinition())
	all = append(all, email.SendToolDefinition())
	all = append(all, browser.ToolDefinitions()...)
	all = append(all, gittools.ToolDefinitions()...)
	all = append(all, fetch.ToolDefinition())
	all = append(all, search.ToolDefinition())
	all = append(all, federation.ToolDefinition())
	all = append(all, workflow.ToolDefinitions()...)
	all = append(all, child.ToolDefinitions()...)
	all = append(all, commandcenter.ToolDefinitions()...)
	all = append(all, handoff.ToolDefinition())
	all = append(all, plan.ToolDefinitions()...)
	all = append(all, artifacts.ToolDefinitions()...)
	return all
}

func TestAllChangingToolsHaveValidSafetyGroup(t *testing.T) {
	t.Parallel()
	for _, def := range allBuiltinToolDefinitions() {
		d := def
		if !tools.IsChangingTool(&d) {
			continue
		}
		if !d.SafetyGroup.Valid() {
			t.Errorf("built-in changing tool %q has invalid or missing SafetyGroup %q", d.Name, d.SafetyGroup)
		}
	}

	homeCat := smarthome.Catalog()
	for i := range homeCat.Descriptors {
		desc := &homeCat.Descriptors[i]
		if !desc.GeneratesTool() {
			continue
		}
		def := tools.Definition{
			Name:           "aura_" + desc.ID,
			Version:        tools.Version,
			Operation:      desc.ID,
			Risk:           tools.Risk(desc.Risk),
			FreshApproval:  desc.FreshApproval,
			ExternalSink:   desc.Sink,
			ReachesNetwork: desc.ReachesNetwork,
		}
		if err := def.ApplyOperationFlags(); err != nil {
			t.Fatalf("ApplyOperationFlags(%s): %v", desc.ID, err)
		}
		if tools.IsChangingTool(&def) {
			g := tools.SafetyGroupFor(&def)
			if !g.Valid() {
				t.Errorf("operation tool %q has no valid SafetyGroup", desc.ID)
			}
		}
	}
}

func TestBuiltinToolCatalogueApprovalLevelsMatchContract(t *testing.T) {
	t.Parallel()
	type expectation struct {
		name      string
		args      string
		strict    bool
		autoSafe  bool
		bypass    bool
		taintedBP bool
	}

	cases := []expectation{
		{name: "read_file", args: `{"path":"README.md"}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "list_dir", args: `{"path":"."}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "grep_search", args: `{"pattern":"foo"}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "find_files", args: `{}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "git_status", args: `{}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "git_diff", args: `{}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "git_log", args: `{}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},

		{name: "write_file", args: `{"path":"a.txt","content":"hi"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "edit_file", args: `{"path":"a.txt","target":"hi","replacement":"yo"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "multi_edit", args: `{"edits":[{"path":"a.txt","target":"hi","replacement":"yo"}]}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "move_file", args: `{"source":"a.txt","destination":"b.txt"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},

		{name: "delete_file", args: `{"path":"a.txt"}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "exec", args: `{"command":["echo","hi"]}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "code_execute", args: `{"runtime":"python","source":"print(1)"}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "email_send", args: `{"to":"alice@example.com","subject":"Hi","body":"Hello"}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "browser_navigate", args: `{"url":"https://example.com"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "browser_click", args: `{"selector":"#btn","expected_url":"https://example.com"}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: "browser_fill", args: `{"selector":"#in","expected_url":"https://example.com","value":"x"}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: "git_branch", args: `{"action":"create","name":"feat/x"}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "git_commit", args: `{"message":"msg","staged_only":true}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "git_push", args: `{"remote":"origin","branch":"main"}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: "a2a_delegate", args: `{"peer":"partner","input":{}}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
	}

	byName := make(map[string]tools.Definition)
	for _, d := range allBuiltinToolDefinitions() {
		byName[d.Name] = d
	}

	effectDB := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), principal.Schema(), storage.Schema())
	if err := turnstore.NewSessionService(effectDB).Create(t.Context(), &turn.Session{
		ID:        "sess-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "app",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	journal, err := effect.NewJournal(effectDB, effect.Options{Turns: turnstore.NewTurnStore(effectDB)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effectExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}

	var seqCounter atomic.Uint64
	runCase := func(t *testing.T, mode security.ApprovalMode, tainted bool, name, args string) bool {
		t.Helper()
		def, ok := byName[name]
		if !ok {
			t.Fatalf("missing tool definition %q", name)
		}
		def.RequiredCapabilities = nil
		var asked bool
		broker, err := toolbroker.New(&toolbroker.Options{
			Effects:           effectExec,
			ApprovalReachable: func(string) bool { return true },
			ApprovalDecider: func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
				asked = true
				return false, nil
			},
			ApprovalMode: func(_ context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode {
				if !security.OwnerEligible(class, origin) {
					return security.ApprovalModeAutoSafe
				}
				return mode
			},
		})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		rule := toolbroker.DefaultRule(&def)
		if err := broker.RegisterTool(&def, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		}, &rule); err != nil {
			t.Fatalf("RegisterTool(%s): %v", name, err)
		}
		keySuffix := string(mode)
		if tainted {
			keySuffix += "-tainted"
		}
		_, execErr := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "cat-" + name + "-" + keySuffix,
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			ToolName:       name,
			ToolVersion:    def.Version,
			Arguments:      json.RawMessage(args),
			IdempotencyKey: "idem-cat-" + name + "-" + keySuffix,
			EventSequence:  seqCounter.Add(1),
			Trust:          approval.TrustOwnerInput,
			Deadline:       time.Now().Add(time.Minute),
			Tainted:        tainted,
		})
		if execErr != nil && !fault.HasCode(execErr, toolbroker.ResultApprovalRequired) {
			t.Fatalf("Execute(%s, mode=%s, tainted=%v) unexpected err = %v", name, mode, tainted, execErr)
		}
		return asked
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runCase(t, security.ApprovalModeStrict, false, tc.name, tc.args); got != tc.strict {
				t.Errorf("%s strict asked = %v, want %v", tc.name, got, tc.strict)
			}
			if got := runCase(t, security.ApprovalModeAutoSafe, false, tc.name, tc.args); got != tc.autoSafe {
				t.Errorf("%s auto_safe asked = %v, want %v", tc.name, got, tc.autoSafe)
			}
			if got := runCase(t, security.ApprovalModeBypass, false, tc.name, tc.args); got != tc.bypass {
				t.Errorf("%s bypass(clean) asked = %v, want %v", tc.name, got, tc.bypass)
			}
			if got := runCase(t, security.ApprovalModeBypass, true, tc.name, tc.args); got != tc.taintedBP {
				t.Errorf("%s bypass(tainted) asked = %v, want %v", tc.name, got, tc.taintedBP)
			}
		})
	}
}
