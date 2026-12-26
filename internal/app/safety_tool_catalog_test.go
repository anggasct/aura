package app

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/modules/artifacts"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/modules/gittools"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/approval"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type singleToolProvider struct {
	reg toolbroker.ToolRegistration
}

func (p singleToolProvider) Tools() []toolbroker.ToolRegistration {
	return []toolbroker.ToolRegistration{p.reg}
}

func allBuiltinToolDefinitions() []tools.Definition {
	var all []tools.Definition
	all = append(all, filesystem.ToolDefinitions()...)
	all = append(all, shellexec.ToolDefinition(), codeexec.ToolDefinition(), email.SendToolDefinition())
	all = append(all, browser.ToolDefinitions()...)
	all = append(all, gittools.ToolDefinitions()...)
	all = append(all, fetch.ToolDefinition(), search.ToolDefinition(), federation.ToolDefinition())
	all = append(all, workflow.ToolDefinitions()...)
	all = append(all, child.ToolDefinitions()...)
	all = append(all, commandcenter.ToolDefinitions()...)
	all = append(all, handoff.ToolDefinition())
	all = append(all, plan.ToolDefinitions()...)
	all = append(all, artifacts.ToolDefinitions()...)
	return all
}

func definitionForOperationDescriptor(t *testing.T, desc *operation.Descriptor) tools.Definition {
	t.Helper()
	def := tools.Definition{
		Name:              operation.ToolName(desc.ID),
		Version:           tools.Version,
		Operation:         desc.ID,
		Risk:              tools.Risk(desc.Risk),
		ActionCategory:    desc.ActionCategory,
		FreshApproval:     desc.FreshApproval,
		PreviewUntilApply: desc.Confirmation == operation.ConfirmPreviewUntilApply,
		TaintedGrant:      tools.TaintedGrant(desc.TaintedGrant),
		OwnerNotice:       desc.OwnerNotice,
		ExternalSink:      desc.Sink,
		ExternalDispatch:  desc.ExternalDispatch,
		ReachesNetwork:    desc.ReachesNetwork,
		UntrustedOutput:   desc.UntrustedOutput,
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	if err := def.ApplyOperationFlags(); err != nil {
		t.Fatalf("ApplyOperationFlags(%s): %v", desc.ID, err)
	}
	return def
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
		if d.SafetyGroup == tools.SafetyGroupAppTool && d.Name != "a2a_delegate" {
			t.Errorf("built-in changing tool %q must not use app_tool SafetyGroup", d.Name)
		}
	}

	for _, cat := range operationCatalogs() {
		for i := range cat.Descriptors {
			desc := &cat.Descriptors[i]
			def := definitionForOperationDescriptor(t, desc)
			if !tools.IsChangingTool(&def) {
				continue
			}
			g := tools.SafetyGroupFor(&def)
			if !g.Valid() {
				t.Errorf("operation %q (group %s) has no explicit SafetyGroup mapping", desc.ID, cat.Group.Name)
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
		{name: "web_fetch", args: `{"url":"https://example.com"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "web_search", args: `{"query":"golang"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "workflow_list", args: `{}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "workflow_status", args: `{"run_id":"r1"}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},
		{name: "artifact_read", args: `{"artifact_id":"a1"}`, strict: false, autoSafe: false, bypass: false, taintedBP: false},

		{name: "write_file", args: `{"path":"a.txt","content":"hi"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "edit_file", args: `{"path":"a.txt","target":"hi","replacement":"yo"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "multi_edit", args: `{"edits":[{"path":"a.txt","target":"hi","replacement":"yo"}]}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "move_file", args: `{"source":"a.txt","destination":"b.txt"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "workflow_start", args: `{"id":"wf1","objective":"run"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "workflow_cancel", args: `{"run_id":"r1"}`, strict: false, autoSafe: false, bypass: false, taintedBP: true},
		{name: "spawn_child", args: `{"agent_id":"writer","task":"draft","idempotency_key":"k1"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "cc_spawn_worker", args: `{"run_id":"r1","worker_name":"w1","task":"do"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "handoff_to_owner", args: `{"reason":"help"}`, strict: false, autoSafe: false, bypass: false, taintedBP: true},

		{name: "delete_file", args: `{"path":"a.txt"}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "exec", args: `{"command":["echo","hi"]}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "code_execute", args: `{"runtime":"python","source":"print(1)"}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "email_send", args: `{"to":"alice@example.com","subject":"Hi","body":"Hello"}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: "browser_navigate", args: `{"url":"https://example.com"}`, strict: true, autoSafe: false, bypass: false, taintedBP: true},
		{name: "browser_click", args: `{"selector":"#btn","expected_url":"https://example.com"}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: "browser_fill", args: `{"selector":"#in","expected_url":"https://example.com","value":"x"}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: "git_branch", args: `{"action":"create","name":"feat/x"}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "git_commit", args: `{"message":"msg","staged_only":true}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},
		{name: "git_push", args: `{"remote":"origin","branch":"main"}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: "a2a_delegate", args: `{"peer":"partner","input":{}}`, strict: true, autoSafe: true, bypass: false, taintedBP: true},

		{name: operation.ToolName("home.actuate"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("nodes.command"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("nodes.message.send"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("nodes.delete"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("desktop.navigate"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("desktop.act-batch"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("desktop.type"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("desktop.commit"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
		{name: operation.ToolName("broadcast.notify"), args: `{}`, strict: true, autoSafe: false, bypass: false, taintedBP: false},
		{name: operation.ToolName("telephony.call-outbound"), args: `{}`, strict: true, autoSafe: true, bypass: true, taintedBP: true},
	}

	byName := make(map[string]tools.Definition)
	for _, d := range allBuiltinToolDefinitions() {
		byName[d.Name] = d
	}
	for _, cat := range []operation.Catalog{smarthome.Catalog(), nodes.Catalog(), desktop.Catalog(), broadcast.Catalog(), telephony.Catalog()} {
		for i := range cat.Descriptors {
			def := definitionForOperationDescriptor(t, &cat.Descriptors[i])
			byName[def.Name] = def
		}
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
		rule := toolbroker.DefaultRule(&def)
		reg := toolbroker.ToolRegistration{
			Definition: def,
			Adapter: func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			},
			Rule: rule,
		}
		if name == email.SendToolName {
			if regs := email.NewToolProvider().Tools(); len(regs) > 0 {
				reg.ApprovalGuard = regs[0].ApprovalGuard
			}
		}
		if def.Risk == tools.RiskDestructive || def.FreshApproval {
			reg.Preview = func(_ context.Context, _ *toolbroker.ToolRequest) (toolbroker.Preview, error) {
				return toolbroker.Preview{Lines: []string{"preview"}, Digest: "sha256:test"}, nil
			}
		}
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
			t.Fatalf("toolbroker.New(%s): %v", name, err)
		}
		if err := broker.RegisterProvider(singleToolProvider{reg: reg}); err != nil {
			t.Fatalf("RegisterProvider(%s): %v", name, err)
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
