package toolbroker

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type staticDelegationProvider struct {
	reg ToolRegistration
}

func (p staticDelegationProvider) Tools() []ToolRegistration {
	return []ToolRegistration{p.reg}
}

func TestOriginChildDisablesStandingGrantsAndScreensDelegationSecrets(t *testing.T) {
	t.Parallel()
	var captured *ApprovalPrompt
	def := tools.Definition{
		Name:             "write_note",
		Version:          tools.Version,
		Effectful:        false,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	broker, err := New(&Options{
		Secrets: []string{"super-secret-token-xyz"},
		ApprovalDecider: func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
			copied := *prompt
			captured = &copied
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("New broker: %v", err)
	}
	if err := broker.RegisterProvider(staticDelegationProvider{
		reg: ToolRegistration{
			Definition: def,
			Rule: approval.Rule{
				ToolName:         def.Name,
				ToolVersion:      def.Version,
				RequiresApproval: true,
				AllowedTrust:     []approval.TrustLabel{approval.TrustDerivedUntrusted},
				Constraints:      approval.Constraints{MaxOutputBytes: 4096, Timeout: time.Minute},
			},
			Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			},
		},
	}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	req := &ToolRequest{
		RequestID:      "req-child-1",
		TurnID:         "ch_1:g1",
		SessionID:      "child:ch_1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "finance",
		Origin:         turn.OriginChild,
		ToolName:       def.Name,
		ToolVersion:    def.Version,
		Arguments:      json.RawMessage(`{"text":"hello"}`),
		Trust:          approval.TrustDerivedUntrusted,
		Deadline:       time.Now().Add(time.Minute),
		Delegation: &turn.DelegationContext{
			ChildID:           "ch_1",
			ParentSessionID:   "sess-parent",
			ParentAgentID:     "main",
			SpecialistAgentID: "finance",
			SpecialistName:    "Finance",
			TaskSummary:       "Update ledger",
			ParentOrigin:      turn.OriginHTTP,
		},
	}
	if _, err := broker.Execute(t.Context(), req); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if captured == nil {
		t.Fatal("expected ApprovalDecider to receive prompt")
	}
	if captured.StandingGrantAllowed {
		t.Fatal("StandingGrantAllowed = true on OriginChild, want false")
	}
	if captured.Delegation == nil || captured.Delegation.SpecialistAgentID != "finance" || captured.Delegation.TaskSummary != "Update ledger" {
		t.Fatalf("captured Delegation = %+v, want finance / Update ledger", captured.Delegation)
	}

	secretPrompt := &ApprovalPrompt{
		ToolName:  def.Name,
		Arguments: `{"text":"safe"}`,
		Delegation: &turn.DelegationContext{
			SpecialistName: "Finance",
			TaskSummary:    "use super-secret-token-xyz now",
		},
	}
	if err := broker.screenApprovalText(def.Name, secretPrompt); !fault.HasCode(err, ResultPolicyDenied) {
		t.Fatalf("screenApprovalText(secret in delegation) = %v, want %q", err, ResultPolicyDenied)
	}
}

type multiDelegationProvider struct {
	regs []ToolRegistration
}

func (p multiDelegationProvider) Tools() []ToolRegistration { return p.regs }

func TestInteractiveOwnerChildAutoSafeScopeInheritance(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
	now := time.Now().UTC()
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        "child:ch_1",
		OwnerID:   principal.OwnerID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}

	mode := security.ApprovalModeAutoSafe
	var prompts int
	broker, err := New(&Options{
		Effects:           executor,
		ApprovalReachable: func(string) bool { return true },
		ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
			return mode
		},
		ApprovalDecider: func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
			prompts++
			if prompt.StandingGrantAllowed {
				t.Errorf("StandingGrantAllowed = true on OriginChild prompt for %s", prompt.ToolName)
			}
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("New broker: %v", err)
	}

	editDef := tools.Definition{
		Name:          "edit_file",
		Version:       tools.Version,
		Effectful:     true,
		StateChanging: true,
		Schema:        json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`),
		Validator:     func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	execDef := tools.Definition{
		Name:             "exec",
		Version:          tools.Version,
		Effectful:        true,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object","properties":{"cmd":{"type":"string"}},"required":["cmd"],"additionalProperties":false}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	okAdapter := func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
		return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}
	if err := broker.RegisterProvider(multiDelegationProvider{
		regs: []ToolRegistration{
			{
				Definition: editDef,
				Rule:       DefaultRule(&editDef),
				Adapter:    okAdapter,
			},
			{
				Definition: execDef,
				Rule:       DefaultRule(&execDef),
				Adapter:    okAdapter,
				ApprovalScoper: func(_ context.Context, req *ToolRequest) (ApprovalScope, error) {
					return ApprovalScope{AutoOnClean: true, GrantKey: "cmd:test", GrantLabel: "test"}, nil
				},
			},
		},
	}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	var seq uint64
	callTool := func(id, toolName string, args string, parentOrigin turn.Origin, tainted bool) {
		t.Helper()
		seq++
		_, err := broker.Execute(t.Context(), &ToolRequest{
			RequestID:      id,
			TurnID:         "turn-" + id,
			SessionID:      "child:ch_1",
			EventSequence:  seq,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "engineer",
			Origin:         turn.OriginChild,
			ToolName:       toolName,
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(args),
			Trust:          approval.TrustDerivedUntrusted,
			Tainted:        tainted,
			IdempotencyKey: "idem-" + id,
			Deadline:       time.Now().Add(time.Minute),
			Delegation: &turn.DelegationContext{
				ChildID:           "ch_1",
				ParentSessionID:   "sess-parent",
				SpecialistAgentID: "engineer",
				ParentOrigin:      parentOrigin,
			},
		})
		if err != nil {
			t.Fatalf("Execute(%s): %v", id, err)
		}
	}

	callTool("clean-edit", "edit_file", `{"path":"a.go"}`, turn.OriginTerminal, false)
	callTool("clean-exec", "exec", `{"cmd":"go test"}`, turn.Origin("discord:owner"), false)
	if prompts != 0 {
		t.Fatalf("prompts after clean interactive child edit+exec = %d, want 0", prompts)
	}

	callTool("tainted-edit", "edit_file", `{"path":"b.go"}`, turn.OriginTerminal, true)
	if prompts != 1 {
		t.Fatalf("prompts after tainted child edit = %d, want 1", prompts)
	}

	callTool("sched-edit", "edit_file", `{"path":"c.go"}`, turn.OriginSchedule, false)
	if prompts != 2 {
		t.Fatalf("prompts after schedule-parent child edit = %d, want 2", prompts)
	}

	mode = security.ApprovalModeStrict
	callTool("strict-edit", "edit_file", `{"path":"d.go"}`, turn.OriginTerminal, false)
	if prompts != 3 {
		t.Fatalf("prompts after strict-mode child edit = %d, want 3", prompts)
	}
}
