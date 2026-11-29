package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestTrustGrantCardsShowWhatTheyGrant(t *testing.T) {
	cases := []struct {
		opID   string
		tokens []string
	}{
		{
			opID:   "skills.accept",
			tokens: []string{"seeded-skill", "digest:", "grants: shell.execute", "requested capabilities:"},
		},
		{
			opID:   "plugin.approve",
			tokens: []string{"weather", "1.0.0", "network egress: api.weather.example", "secrets: API_KEY", "tools: weather.forecast"},
		},
		{
			opID:   "mcp.trust.approve",
			tokens: []string{"docs", "transport: streamable_http", "url: https://docs.example.test/mcp", "digest:"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.opID, func(t *testing.T) {
			rig := newRegistryRig(t, func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil })
			toolName := operation.ToolName(tc.opID)
			req := rig.request(toolName, rig.sampleInput(t, toolName))
			before := len(rig.Prompts())
			got := rig.Execute(t.Context(), req)
			if got.Class != toolbroker.ResultOK {
				t.Fatalf("%s = %+v, want ok", tc.opID, got)
			}
			prompts := rig.Prompts()[before:]
			if len(prompts) != 1 {
				t.Fatalf("%s prompts = %d, want 1", tc.opID, len(prompts))
			}
			for _, want := range tc.tokens {
				if !strings.Contains(prompts[0].Arguments, want) {
					t.Errorf("%s card missing %q:\n%s", tc.opID, want, prompts[0].Arguments)
				}
			}
		})
	}
}

func TestSkillsCreateChatPromptsForDescription(t *testing.T) {
	rig := newRegistryRig(t, func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil })
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	groups := operation.ChatGroups(operationCatalogs())
	binding := terminal.CommandBinding()
	addOperationGroups(&binding, groups)
	cmdRegistry, err := command.NewRegistry(append(command.Catalog(), groups...), binding)
	if err != nil {
		t.Fatalf("command.NewRegistry: %v", err)
	}
	dispatcher, err := command.NewDispatcher(cmdRegistry, &command.Ports{Sessions: parityPorts{}, Operations: chat}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	ownerDirect := &command.Caller{
		Channel:         command.ChannelTerminal,
		PrincipalID:     principal.OwnerID,
		Class:           principal.ClassOwner,
		ConversationKey: "conv-skills",
		SessionID:       operationtest.SessionID,
		AgentID:         operationtest.AgentID,
		Direct:          true,
	}

	legacyInv, ok := command.Parse("/skill-create notes Keep tidy notes.")
	if !ok {
		t.Fatal("Parse(/skill-create) = false")
	}
	if legacy := dispatcher.Execute(t.Context(), ownerDirect, &legacyInv); legacy.Code != command.ErrorCodeUnknown {
		t.Fatalf("/skill-create = %+v, want %s", legacy, command.ErrorCodeUnknown)
	}

	startInv, ok := command.Parse("/skills create --name chat-notes")
	if !ok {
		t.Fatal("Parse(/skills create) = false")
	}
	prompted := dispatcher.Execute(t.Context(), ownerDirect, &startInv)
	if prompted.Code != command.ErrorCodeOK || prompted.Pending == nil {
		t.Fatalf("/skills create --name chat-notes = %+v, want pending prompt", prompted)
	}
	if prompted.Pending.Name != "skills" || !slices.Equal(prompted.Pending.Args, []string{"create", "--name", "chat-notes", "--description"}) || !strings.Contains(strings.Join(prompted.Lines, "\n"), "describe the skill") {
		t.Fatalf("pending prompt = %+v, lines = %q", prompted.Pending, prompted.Lines)
	}

	answered := *prompted.Pending
	answered.Args = append(answered.Args, "Keep tidy notes from chat.")
	completed := dispatcher.Execute(t.Context(), ownerDirect, &answered)
	if completed.Code != command.ErrorCodeOK || completed.Pending != nil {
		t.Fatalf("answered Execute = %+v, want completed draft", completed)
	}
	joined := strings.Join(completed.Lines, "\n")
	if !strings.Contains(joined, "chat-notes") || !strings.Contains(joined, skills.StateQuarantined) {
		t.Fatalf("completed lines = %q", joined)
	}

	nonDirect := *ownerDirect
	nonDirect.Direct = false
	if refused := dispatcher.Execute(t.Context(), &nonDirect, &startInv); refused.Code != command.ErrorCodeScope {
		t.Errorf("non-direct /skills = %+v, want %s", refused, command.ErrorCodeScope)
	}
	trusted := *ownerDirect
	trusted.Class = principal.ClassTrusted
	if refused := dispatcher.Execute(t.Context(), &trusted, &startInv); refused.Code != command.ErrorCodeDenied {
		t.Errorf("trusted /skills = %+v, want %s", refused, command.ErrorCodeDenied)
	}
}

type fixedActivationLog []turn.SkillActivation

func (l fixedActivationLog) Activations(_ context.Context, _ string, _ int) ([]turn.SkillActivation, error) {
	return l, nil
}

func TestSkillsAcceptedOnTaintedTurnPersistsTaintSource(t *testing.T) {
	rig := newRegistryRig(t, func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil })
	req := rig.request("aura_skills_accept", rig.sampleInput(t, "aura_skills_accept"))
	req.Tainted = true
	req.TrustGrantOrdinal = 1
	req.TaintMark = turn.TaintMark{Source: turn.TaintSourceToolResult, Detail: "web_fetch example.com"}
	req.TaintSource = req.TaintMark.Label()

	got := rig.Execute(t.Context(), req)
	if got.Class != toolbroker.ResultOK {
		t.Fatalf("tainted skills.accept = %+v, want ok", got)
	}

	store, err := skills.NewSQLiteStore(rig.DB)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	rec, err := store.Get(t.Context(), rig.skillID)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	wantSource := "a web_fetch result from example.com"
	if rec.AcceptedTaintSource != wantSource {
		t.Fatalf("AcceptedTaintSource = %q, want %q", rec.AcceptedTaintSource, wantSource)
	}

	pin, err := rig.skillsEngine.Activate(t.Context(), "seeded-skill", "explicit test")
	if err != nil {
		t.Fatalf("Activate: %v", err)
	}
	sessionCtx, err := skills.NewSessionContext(rig.skillsEngine, fixedActivationLog{{
		SkillID:       pin.SkillID,
		Digest:        pin.Digest,
		Body:          pin.Context.Text,
		InvocationID:  pin.InvocationID,
		PolicyVersion: pin.PolicyVersion,
		TurnID:        "turn-1",
	}}, 20000)
	if err != nil {
		t.Fatalf("NewSessionContext: %v", err)
	}
	blocks, err := sessionCtx.TurnContext(t.Context(), &turn.TurnRequest{
		SessionID:      operationtest.SessionID,
		TurnID:         "turn-next",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	foundTaint := false
	for _, block := range blocks {
		if block.Taint != nil && block.Taint.Source == turn.TaintSourceSkill && block.Taint.Detail == pin.SkillID {
			foundTaint = true
		}
	}
	if !foundTaint {
		t.Fatalf("TurnContext did not taint turn from tainted skill: %+v", blocks)
	}
}

func TestExtensionsParityAcrossSurfaces(t *testing.T) {
	rig := newRegistryRig(t, func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil })
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	cliCaller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
	}
	chatCaller := &command.Caller{
		Channel:     command.ChannelTerminal,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   operationtest.SessionID,
		AgentID:     operationtest.AgentID,
		Direct:      true,
	}
	for _, tc := range []struct {
		opID  string
		input string
	}{
		{opID: "skills.list", input: `{}`},
		{opID: "skills.doctor", input: `{}`},
		{opID: "plugin.list", input: `{}`},
		{opID: "plugin.review", input: `{"id":"weather"}`},
		{opID: "mcp.list", input: `{}`},
	} {
		t.Run(tc.opID, func(t *testing.T) {
			cliRes, err := rig.Registry.Invoke(t.Context(), tc.opID, &operation.Call{
				Caller: cliCaller,
				Input:  json.RawMessage(tc.input),
			})
			if err != nil {
				t.Fatalf("cli %s: %v", tc.opID, err)
			}
			agentRes := rig.Execute(t.Context(), rig.request(operation.ToolName(tc.opID), json.RawMessage(tc.input)))
			if agentRes.Class != toolbroker.ResultOK {
				t.Fatalf("agent %s = %+v", tc.opID, agentRes)
			}
			if string(cliRes.Data) != agentRes.Output {
				t.Errorf("%s cli != agent:\ncli:   %s\nagent: %s", tc.opID, cliRes.Data, agentRes.Output)
			}
			chatReply := chat.Run(t.Context(), &command.OperationRun{
				Caller: chatCaller,
				Plan:   &command.OperationPlan{Operation: tc.opID, Input: json.RawMessage(tc.input)},
			})
			if chatReply.Code != command.ErrorCodeOK || len(chatReply.Lines) == 0 {
				t.Errorf("chat %s = %+v", tc.opID, chatReply)
			}
		})
	}
}
