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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	rig := newRegistryRig(t, func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil })
	staged, err := rig.skillsEngine.StageDraft(t.Context(), "tainted-reaccept", "A skill accepted on a tainted turn.", rig.skillsRoot)
	if err != nil {
		t.Fatalf("StageDraft: %v", err)
	}
	acceptInput := marshalSampleInput(t, struct {
		ID     string   `json:"id"`
		Digest string   `json:"digest"`
		Grant  []string `json:"grant"`
	}{ID: staged.ID, Digest: staged.Digest, Grant: []string{"shell.execute"}})
	req := rig.request("aura_skills_accept", acceptInput)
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
	rec, err := store.Get(t.Context(), staged.ID)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	wantSource := "a web_fetch result from example.com"
	if rec.AcceptedTaintSource != wantSource {
		t.Fatalf("AcceptedTaintSource = %q, want %q", rec.AcceptedTaintSource, wantSource)
	}

	pin, err := rig.skillsEngine.Activate(t.Context(), "tainted-reaccept", "explicit test")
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

	preview, err := rig.Registry.Preview(t.Context(), "skills.accept", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			SessionID:   operationtest.SessionID,
			Direct:      true,
		},
		Input: acceptInput,
	})
	if err != nil {
		t.Fatalf("owner re-accept preview: %v", err)
	}
	if preview.Code == "" || !strings.Contains(strings.Join(preview.Lines, "\n"), wantSource) {
		t.Fatalf("re-accept preview = %+v, want confirmation code and previous taint source", preview)
	}
	reaccepted, err := rig.Registry.Invoke(t.Context(), "skills.accept", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			SessionID:   operationtest.SessionID,
			Direct:      true,
		},
		Input:          acceptInput,
		IdempotencyKey: "chat:reaccept-clear-taint",
		RequestDigest:  operation.Digest(acceptInput),
		PreviewDigest:  preview.Digest,
		Confirmation:   preview.Code,
	})
	if err != nil {
		t.Fatalf("owner re-accept invoke: %v", err)
	}
	if !strings.Contains(string(reaccepted.Data), `"accepted_taint_source":""`) {
		t.Fatalf("re-accept result = %s", reaccepted.Data)
	}
	after, err := store.Get(t.Context(), staged.ID)
	if err != nil {
		t.Fatalf("store.Get after re-accept: %v", err)
	}
	if after.AcceptedTaintSource != "" {
		t.Fatalf("AcceptedTaintSource after owner re-accept = %q, want empty", after.AcceptedTaintSource)
	}
	cleanBlocks, err := sessionCtx.TurnContext(t.Context(), &turn.TurnRequest{
		SessionID:      operationtest.SessionID,
		TurnID:         "turn-after-clear",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
	})
	if err != nil || len(cleanBlocks) != 1 || cleanBlocks[0].Taint != nil {
		t.Fatalf("TurnContext after owner re-accept = %+v, %v, want untainted block", cleanBlocks, err)
	}
}

func TestExtensionsParityAcrossSurfaces(t *testing.T) {
	t.Parallel()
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

func TestExtensionsChatCommandsRequireDirectOwnerChat(t *testing.T) {
	t.Parallel()
	for _, channel := range []string{principal.ChannelTelegram, principal.ChannelDiscord} {
		t.Run(channel+" refuses non-direct channels", func(t *testing.T) {
			rig := newChatRigE2E(t)
			commands := []string{
				"/skills list",
				"/skills accept " + rig.skillID + " --digest " + rig.skillDigest,
				"/plugin list",
				"/plugin approve weather --digest " + rig.pluginDigest,
				"/mcp list",
				"/mcp trust approve docs",
			}
			for _, text := range commands {
				got := rig.say(t, chatSender{channel: channel, class: principal.ClassOwner}, text)
				if !slices.Equal(got, []string{command.ReplyDirectOnly}) {
					t.Errorf("%q outside direct chat replied %q, want %q", text, got, command.ReplyDirectOnly)
				}
			}
		})
		t.Run(channel+" refuses non-owner principals in direct chat", func(t *testing.T) {
			rig := newChatRigE2E(t)
			for _, class := range []principal.Class{principal.ClassTrusted, principal.ClassPublic} {
				for _, text := range []string{"/skills list", "/plugin list", "/mcp list"} {
					got := rig.say(t, chatSender{channel: channel, class: class, direct: true}, text)
					if !slices.Equal(got, []string{command.ReplyDenied}) {
						t.Errorf("%q from %s replied %q, want %q", text, class, got, command.ReplyDenied)
					}
				}
			}
		})
	}
}

func TestExtensionsChatTrustGrantsRequireConfirmationCode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		command func(rig *chatRigE2E) string
		want    string
	}{
		{
			name: "skills.accept",
			command: func(rig *chatRigE2E) string {
				return "/skills accept " + rig.skillID + " --digest " + rig.skillDigest + " --grant shell.execute"
			},
			want: "state: active",
		},
		{
			name: "plugin.approve",
			command: func(rig *chatRigE2E) string {
				return "/plugin approve weather --digest " + rig.pluginDigest
			},
			want: "state: active",
		},
		{
			name: "mcp.trust.approve",
			command: func(_ *chatRigE2E) string {
				return "/mcp trust approve docs"
			},
			want: "change: approved",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newChatRigE2E(t)
			owner := chatSender{channel: principal.ChannelTelegram, class: principal.ClassOwner, direct: true}
			cmd := tc.command(rig)

			preview := rig.say(t, owner, cmd)
			code := extractConfirmCodeFromLine(t, strings.Join(preview, "\n"))

			for _, bad := range []struct {
				label string
				text  string
				want  operation.ErrorCode
			}{
				{label: "missing code", text: cmd + " --apply", want: operation.ErrorCodeInputInvalid},
				{label: "wrong code", text: cmd + " --apply AAAA-BBBB", want: operation.ErrorCodeConfirmation},
			} {
				got := strings.Join(rig.say(t, owner, bad.text), "\n")
				if !strings.Contains(got, string(bad.want)) {
					t.Errorf("%s (%s) = %q, want %s", tc.name, bad.label, got, bad.want)
				}
			}

			applied := strings.Join(rig.say(t, owner, cmd+" --apply "+code), "\n")
			if !strings.Contains(applied, tc.want) {
				t.Fatalf("%s apply = %q, want %q", tc.name, applied, tc.want)
			}
		})
	}
}

func TestExtensionsChatCommandsAreAnsweredOnceWhenAMessageIsRedelivered(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		setup   func(t *testing.T, rig *chatRigE2E)
		command func(rig *chatRigE2E) string
		handler string
		want    string
	}{
		{
			name: "skills.reject",
			command: func(rig *chatRigE2E) string {
				return "/skills reject " + rig.skillID + " --reason unused"
			},
			handler: "skills.reject",
			want:    "state: rejected",
		},
		{
			name: "plugin.disable",
			setup: func(t *testing.T, rig *chatRigE2E) {
				t.Helper()
				if _, err := rig.pluginService.Approve(t.Context(), "weather", rig.pluginDigest); err != nil {
					t.Fatalf("Approve: %v", err)
				}
			},
			command: func(_ *chatRigE2E) string {
				return "/plugin disable weather"
			},
			handler: "plugin.disable",
			want:    "state: disabled",
		},
		{
			name: "mcp.trust.revoke",
			setup: func(t *testing.T, rig *chatRigE2E) {
				t.Helper()
				if _, err := rig.mcpRegistry.Revoke(t.Context(), "docs"); err != nil {
					t.Fatalf("Revoke seed: %v", err)
				}
			},
			command: func(_ *chatRigE2E) string {
				return "/mcp trust revoke docs"
			},
			handler: "mcp.trust.revoke",
			want:    "server: docs",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newChatRigE2E(t)
			if tc.setup != nil {
				tc.setup(t, rig)
			}
			owner := chatSender{channel: principal.ChannelTelegram, class: principal.ClassOwner, direct: true}
			cmd := tc.command(rig)
			rig.messages = 40

			first := rig.say(t, owner, cmd)
			rig.messages = 40
			second := rig.say(t, owner, cmd)

			if !slices.Equal(first, second) || !strings.Contains(strings.Join(first, "\n"), tc.want) {
				t.Fatalf("first %q second %q, want same reply containing %q", first, second, tc.want)
			}
			if runs := rig.handlers.handled(tc.handler); runs != 1 {
				t.Errorf("%s handler ran %d times for one message, want once", tc.handler, runs)
			}
		})
	}
}
