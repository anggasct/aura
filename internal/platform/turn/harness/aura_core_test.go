package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const wantAuraCorePart1 = `You are Aura, the owner's personal AI, running on the owner's own server.

How you work:
- Your abilities are the tools, the capability list and the personas in this request. Look there before you say that something is not possible, and never claim what is not there.
- Be honest about results: say what you did, what failed and what you did not check.
- The owner's own instructions may change your tone, language and working habits, including when you hand over work. They never change permissions, approvals or who may see what.`

const wantAuraCorePart2 = `You coordinate:
- Keep this chat free. Do quick work yourself. Hand over work that takes many steps or a long time with aura_staff_delegate and background: true.
- Work that runs in sequence goes to one persona. Independent parts go to several at the same time.
- Give each one the goal, the context it cannot see, the limits, and what a finished result looks like.
- For changes in a Git repository use workspace_mode "worktree".
- After handing over, say in one sentence what is being done, and end your turn.
- Answer questions of a persona with aura_staff_answer. Ask the owner first if you are not sure.
- If your own work turns out longer than expected, hand over the rest.
- When results arrive, check them, say who did what, and give one answer that names what is missing.`

func newStubTool(t *testing.T, name string) Tool {
	t.Helper()
	tool, err := NewFunctionTool(name, "stub "+name, nil, func(context.Context, *CallMeta, map[string]any) (map[string]any, error) {
		return map[string]any{}, nil
	})
	if err != nil {
		t.Fatalf("NewFunctionTool(%s): %v", name, err)
	}
	return tool
}

func TestAuraCoreText(t *testing.T) {
	t.Parallel()

	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "session-core")

	model := &capturingModel{answer: "ok", tokens: 1}
	modelName, models := capturingModelSet(model)
	resolver := &stubResolver{definition: auraagent.Definition{
		ID:           auraagent.DefaultID,
		Name:         "Aura",
		Audience:     auraagent.AudienceOwner,
		Instructions: "OWNER-CUSTOM-INSTRUCTIONS",
	}}
	executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{},
		[]Tool{newStubTool(t, "read_file"), newStubTool(t, auraStaffDelegateToolName)},
		nil,
		WithAgentResolver(resolver, nil),
		WithOwnerContext(RenderOwnerContext(&OwnerContext{Name: "Angga"})),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	req := &turn.TurnRequest{
		TurnID:         "turn-core-1",
		SessionID:      "session-core",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		ExecutionTarget: &turn.ExecutionTarget{
			ProjectID:   "proj-1",
			ProjectName: "Aura",
			ProjectSlug: "aura",
		},
		Parts: []runtimeingress.InputPart{{Text: "Hello"}},
	}
	drainTurn(t, executor, req)

	if len(model.systems) != 1 {
		t.Fatalf("captured %d system instructions, want 1", len(model.systems))
	}
	sys := model.systems[0]
	wantBoth := wantAuraCorePart1 + "\n\n" + wantAuraCorePart2
	if !strings.HasPrefix(sys, wantBoth+"\n\n") {
		t.Fatalf("system instruction does not start with exact core text\ngot prefix:\n%s\nwant prefix:\n%s", sys, wantBoth)
	}
	if n := strings.Count(sys, wantAuraCorePart1); n != 1 {
		t.Fatalf("part 1 count = %d, want 1", n)
	}
	if n := strings.Count(sys, wantAuraCorePart2); n != 1 {
		t.Fatalf("part 2 count = %d, want 1", n)
	}

	idxCore := strings.Index(sys, wantBoth)
	idxOwner := strings.Index(sys, "[owner context:")
	idxProject := strings.Index(sys, "Active Project: Aura (aura)")
	idxInstr := strings.Index(sys, "OWNER-CUSTOM-INSTRUCTIONS")
	if idxOwner <= idxCore || idxProject <= idxOwner || idxInstr <= idxProject {
		t.Fatalf("unexpected section order: core=%d owner=%d project=%d instructions=%d\nsys:\n%s", idxCore, idxOwner, idxProject, idxInstr, sys)
	}
	if strings.Contains(sys, "You are an agent. Your internal name is") {
		t.Fatalf("redundant generic identity suffix still present:\n%s", sys)
	}
	if !strings.HasSuffix(sys, wantTurnProtocol) {
		t.Fatalf("Turn rules must be strictly last in SystemInstruction:\n%s", sys)
	}

	t.Run("preserves_description_when_set", func(t *testing.T) {
		t.Parallel()
		db2, sessions2, _ := newSessionTestDB(t)
		mustCreateSession(t, db2, "session-desc")
		m2 := &capturingModel{answer: "ok", tokens: 1}
		mn2, ms2 := capturingModelSet(m2)
		res2 := &stubResolver{definition: auraagent.Definition{
			ID:          auraagent.DefaultID,
			Name:        "Aura",
			Audience:    auraagent.AudienceOwner,
			Description: "Personal assistant description",
		}}
		ex2, err := NewExecutor("aura", mn2, ms2, sessions2, &fakeBroker{}, []Tool{newStubTool(t, "read_file")}, nil, WithAgentResolver(res2, nil))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		drainTurn(t, ex2, &turn.TurnRequest{
			TurnID:         "turn-desc",
			SessionID:      "session-desc",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			Parts:          []runtimeingress.InputPart{{Text: "Hi"}},
		})
		sys2 := m2.systems[0]
		if strings.Contains(sys2, "You are an agent. Your internal name is") {
			t.Fatalf("redundant generic identity suffix must be suppressed:\n%s", sys2)
		}
		if !strings.Contains(sys2, `The description about you is "Personal assistant description".`) {
			t.Fatalf("description should be preserved when set:\n%s", sys2)
		}
	})
}

func TestAuraCoreScope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		agentID  string
		audience string
		class    principal.Class
		origin   turn.Origin
		webOnly  bool
		wantCore bool
	}{
		{name: "main_owner_app", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginApp, wantCore: true},
		{name: "main_owner_terminal", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginTerminal, wantCore: true},
		{name: "main_owner_http", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginHTTP, wantCore: true},
		{name: "main_owner_channel", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.Origin("telegram:main"), wantCore: true},
		{name: "main_owner_schedule", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginSchedule, wantCore: true},
		{name: "main_owner_child", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginChild, wantCore: false},
		{name: "main_owner_workflow", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginWorkflow, wantCore: false},
		{name: "main_owner_proactive", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginProactive, wantCore: false},
		{name: "main_owner_self_improve", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginSelfImprove, wantCore: false},
		{name: "main_owner_webhook", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginWebhook, wantCore: false},
		{name: "main_owner_webhook_channel", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.Origin("webhook:main"), wantCore: false},
		{name: "main_owner_empty_origin", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: "", wantCore: false},
		{name: "main_owner_web_only", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginApp, webOnly: true, wantCore: false},
		{name: "main_trusted_speaker", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassTrusted, origin: turn.Origin("telegram:main"), wantCore: false},
		{name: "main_public_speaker", agentID: auraagent.DefaultID, audience: auraagent.AudienceOwner, class: principal.ClassPublic, origin: turn.OriginHTTP, wantCore: false},
		{name: "main_trusted_audience", agentID: auraagent.DefaultID, audience: auraagent.AudienceTrusted, class: principal.ClassOwner, origin: turn.OriginApp, wantCore: false},
		{name: "main_empty_audience", agentID: auraagent.DefaultID, audience: "", class: principal.ClassOwner, origin: turn.OriginApp, wantCore: false},
		{name: "custom_persona_owner_app", agentID: "helper", audience: auraagent.AudienceOwner, class: principal.ClassOwner, origin: turn.OriginApp, wantCore: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, sessions, _ := newSessionTestDB(t)
			mustCreateSession(t, db, "session-scope")

			model := &capturingModel{answer: "ok", tokens: 1}
			modelName, models := capturingModelSet(model)
			def := auraagent.Definition{
				ID:           tc.agentID,
				Name:         "Aura",
				Audience:     tc.audience,
				Instructions: "BASE-SOUL",
				Tools:        []string{"read_file", "web_search"},
			}
			resolver := &stubResolver{definition: def}
			executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{},
				[]Tool{newStubTool(t, "read_file"), newStubTool(t, "web_search")},
				nil,
				WithAgentResolver(resolver, nil),
			)
			if err != nil {
				t.Fatalf("NewExecutor: %v", err)
			}

			req := &turn.TurnRequest{
				TurnID:         "turn-scope",
				SessionID:      "session-scope",
				PrincipalID:    "user-1",
				PrincipalClass: tc.class,
				Origin:         tc.origin,
				WebOnly:        tc.webOnly,
				Parts:          []runtimeingress.InputPart{{Text: "Ping"}},
			}
			drainTurn(t, executor, req)

			if len(model.systems) != 1 {
				t.Fatalf("captured %d system instructions, want 1", len(model.systems))
			}
			got := model.systems[0]
			hasCore := strings.Contains(got, wantAuraCorePart1)
			if hasCore != tc.wantCore {
				t.Fatalf("contains core = %t, want %t\nsystem:\n%s", hasCore, tc.wantCore, got)
			}
			if !tc.wantCore {
				wantLegacyIdentity := fmt.Sprintf("You are an agent. Your internal name is %q.", def.Name)
				if !strings.HasSuffix(got, "\n\n"+wantLegacyIdentity) {
					t.Fatalf("excluded turn must preserve generic identity suffix\ngot:\n%s", got)
				}
				if !tc.webOnly {
					wantLegacy := assembleSystemInstruction(&def, "", &turnContext{}) + "\n\n" + wantLegacyIdentity
					if got != wantLegacy {
						t.Fatalf("excluded turn drifted from legacy instruction\ngot:\n%s\nwant:\n%s", got, wantLegacy)
					}
				}
			}
		})
	}
}

type stubOperationSurface struct {
	text string
}

func (s *stubOperationSurface) Describe(*operation.DescriptionInput) (string, error) {
	return s.text, nil
}

type stubBuiltinCatalog struct {
	defs    []BuiltinToolDefinition
	version atomic.Uint64
}

func (s *stubBuiltinCatalog) Definitions() []BuiltinToolDefinition {
	return s.defs
}

func (s *stubBuiltinCatalog) CatalogVersion() uint64 {
	return s.version.Load()
}

func (s *stubBuiltinCatalog) Execute(context.Context, *BuiltinToolRequest) (BuiltinToolResult, error) {
	return BuiltinToolResult{Output: json.RawMessage(`{}`)}, nil
}

func TestAuraCoreCoordinationGating(t *testing.T) {
	t.Parallel()

	t.Run("omitted_without_delegate_tool", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "s1")
		model := &capturingModel{answer: "ok", tokens: 1}
		mn, ms := capturingModelSet(model)
		res := &stubResolver{definition: auraagent.Definition{
			ID:       auraagent.DefaultID,
			Name:     "Aura",
			Audience: auraagent.AudienceOwner,
		}}
		ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{}, []Tool{newStubTool(t, "read_file")}, nil, WithAgentResolver(res, nil))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		drainTurn(t, ex, &turn.TurnRequest{
			TurnID:         "t1",
			SessionID:      "s1",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			Parts:          []runtimeingress.InputPart{{Text: "Hi"}},
		})
		sys := model.systems[0]
		if !strings.Contains(sys, wantAuraCorePart1) {
			t.Fatalf("missing part 1:\n%s", sys)
		}
		if strings.Contains(sys, wantAuraCorePart2) {
			t.Fatalf("unexpected part 2 without aura_staff_delegate:\n%s", sys)
		}
		if strings.Contains(wantAuraCorePart1, "aura_staff_") {
			t.Fatalf("part 1 must not name any aura_staff_* tool")
		}
	})

	t.Run("omitted_when_withheld_by_tool_restriction", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "s2")
		model := &capturingModel{answer: "ok", tokens: 1}
		mn, ms := capturingModelSet(model)
		res := &stubResolver{definition: auraagent.Definition{
			ID:       auraagent.DefaultID,
			Name:     "Aura",
			Audience: auraagent.AudienceOwner,
		}}
		ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{},
			[]Tool{newStubTool(t, "read_file"), newStubTool(t, auraStaffDelegateToolName)},
			nil,
			WithAgentResolver(res, nil),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		drainTurn(t, ex, &turn.TurnRequest{
			TurnID:          "t2",
			SessionID:       "s2",
			PrincipalID:     "owner-1",
			PrincipalClass:  principal.ClassOwner,
			Origin:          turn.OriginApp,
			ToolRestriction: &turn.ToolRestriction{Allowed: []string{"read_file"}},
			Parts:           []runtimeingress.InputPart{{Text: "Hi"}},
		})
		sys := model.systems[0]
		if !strings.Contains(sys, wantAuraCorePart1) {
			t.Fatalf("missing part 1:\n%s", sys)
		}
		if strings.Contains(sys, wantAuraCorePart2) {
			t.Fatalf("unexpected part 2 when withheld by ToolRestriction:\n%s", sys)
		}
	})

	t.Run("omitted_when_withheld_by_explicit_tools_list", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "s3")
		model := &capturingModel{answer: "ok", tokens: 1}
		mn, ms := capturingModelSet(model)
		res := &stubResolver{definition: auraagent.Definition{
			ID:          auraagent.DefaultID,
			Name:        "Aura",
			Audience:    auraagent.AudienceOwner,
			ToolsPolicy: auraagent.ToolsPolicyListed,
			Tools:       []string{"read_file"},
		}}
		ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{},
			[]Tool{newStubTool(t, "read_file"), newStubTool(t, auraStaffDelegateToolName)},
			nil,
			WithAgentResolver(res, nil),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		drainTurn(t, ex, &turn.TurnRequest{
			TurnID:         "t3",
			SessionID:      "s3",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			Parts:          []runtimeingress.InputPart{{Text: "Hi"}},
		})
		sys := model.systems[0]
		if !strings.Contains(sys, wantAuraCorePart1) {
			t.Fatalf("missing part 1:\n%s", sys)
		}
		if strings.Contains(sys, wantAuraCorePart2) {
			t.Fatalf("unexpected part 2 when withheld by explicit tools list:\n%s", sys)
		}
	})

	t.Run("included_when_deferred_via_tool_search", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "s4")
		model := &capturingModel{answer: "ok", tokens: 1}
		mn, ms := capturingModelSet(model)
		res := &stubResolver{definition: auraagent.Definition{
			ID:       auraagent.DefaultID,
			Name:     "Aura",
			Audience: auraagent.AudienceOwner,
		}}
		ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{},
			[]Tool{newStubTool(t, "read_file"), newStubTool(t, "write_file"), newStubTool(t, auraStaffDelegateToolName)},
			nil,
			WithAgentResolver(res, nil),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          1,
				MaxHydratedPerTurn: 10,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		drainTurn(t, ex, &turn.TurnRequest{
			TurnID:         "t4",
			SessionID:      "s4",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			Parts:          []runtimeingress.InputPart{{Text: "Hi"}},
		})
		sys := model.systems[0]
		if !strings.Contains(sys, wantAuraCorePart2) {
			t.Fatalf("expected part 2 when aura_staff_delegate is exposed via tool_search:\n%s", sys)
		}
	})

	t.Run("included_when_visible_via_operation_search", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "s5")
		model := &capturingModel{answer: "ok", tokens: 1}
		mn, ms := capturingModelSet(model)
		res := &stubResolver{definition: auraagent.Definition{
			ID:       auraagent.DefaultID,
			Name:     "Aura",
			Audience: auraagent.AudienceOwner,
			Tools:    []string{"read_file", auratools.OperationSearchToolName},
		}}
		objSchema := json.RawMessage(`{"type":"object"}`)
		catalog := &stubBuiltinCatalog{defs: []BuiltinToolDefinition{
			{Name: "read_file", Version: "v1", Description: "Read a file", Schema: objSchema},
			{Name: auratools.OperationSearchToolName, Version: "v1", Description: "Discover Aura operations", Schema: objSchema},
			{Name: auraStaffDelegateToolName, Version: "v1", Operation: "staff.delegate", Description: "Delegate work to a specialist", Schema: objSchema},
		}}
		port := NewOperationPort()
		ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(res, nil),
			WithBuiltinToolExecutor(catalog),
			WithOperations(port),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		if bindErr := port.Bind(&stubOperationSurface{text: "Operations available"}, catalog); bindErr != nil {
			t.Fatalf("port.Bind: %v", bindErr)
		}
		drainTurn(t, ex, &turn.TurnRequest{
			TurnID:         "t5",
			SessionID:      "s5",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			Parts:          []runtimeingress.InputPart{{Text: "Hi"}},
		})
		sys := model.systems[0]
		if !strings.Contains(sys, wantAuraCorePart2) {
			t.Fatalf("expected part 2 when aura_staff_delegate is visible via aura_operation_search:\n%s", sys)
		}
	})
}

func TestAuraCoreKeepsOwnerInstructions(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		override auraagent.Persona
		wantLine string
		wantBody string
	}{
		{
			name: "custom_instructions_and_name",
			override: auraagent.Persona{
				ID:           auraagent.DefaultID,
				Name:         "Jarvis",
				Instructions: "Prefer concise bullet points and handle small code fixes directly.",
			},
			wantLine: "You are Jarvis, the owner's personal AI, running on the owner's own server.",
			wantBody: "Prefer concise bullet points and handle small code fixes directly.",
		},
		{
			name: "custom_soul_and_name",
			override: auraagent.Persona{
				ID:   auraagent.DefaultID,
				Name: "Nova",
				Soul: "Speak Indonesian casually and verify every shell command output.",
			},
			wantLine: "You are Nova, the owner's personal AI, running on the owner's own server.",
			wantBody: "Speak Indonesian casually and verify every shell command output.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reg, err := auraagent.Build(
				[]auraagent.Persona{tc.override},
				[]string{"read_file", "write_file", "edit_file", "multi_edit", "delete_file", "move_file", "list_dir", "grep_search", "find_files", "exec", "web_fetch", "web_search", "todo_update", "plan_submit", "plan_step", auratools.OperationSearchToolName},
				nil,
				[]string{"primary"},
				"",
			)
			if err != nil {
				t.Fatalf("NewRegistry: %v", err)
			}
			db, sessions, _ := newSessionTestDB(t)
			mustCreateSession(t, db, "session-owner")
			model := &capturingModel{answer: "ok", tokens: 1}
			mn, ms := capturingModelSet(model)
			ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{},
				[]Tool{newStubTool(t, "read_file")},
				nil,
				WithAgentResolver(reg, nil),
			)
			if err != nil {
				t.Fatalf("NewExecutor: %v", err)
			}
			drainTurn(t, ex, &turn.TurnRequest{
				TurnID:         "turn-owner",
				SessionID:      "session-owner",
				PrincipalID:    "owner-1",
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				Parts:          []runtimeingress.InputPart{{Text: "Hello"}},
			})

			sys := model.systems[0]
			if !strings.HasPrefix(sys, tc.wantLine+"\n\n") {
				t.Fatalf("first line mismatch\ngot:\n%s\nwant prefix:\n%s", sys, tc.wantLine)
			}
			idxCore := strings.Index(sys, tc.wantLine)
			idxBody := strings.Index(sys, tc.wantBody)
			if idxBody <= idxCore {
				t.Fatalf("owner instructions/soul missing or not after core (core=%d body=%d)\nsys:\n%s", idxCore, idxBody, sys)
			}
		})
	}
}

func TestAuraCoreDoesNotAlterFingerprintOrWorkflowPin(t *testing.T) {
	t.Parallel()

	def := auraagent.Definition{
		ID:           auraagent.DefaultID,
		Name:         "Aura",
		Audience:     auraagent.AudienceOwner,
		Instructions: "Keep replies grounded.",
		ModelRoute:   "primary",
	}
	wantSum := sha256.Sum256([]byte(def.Instructions))
	fp := def.Fingerprint()
	if fp.SoulSHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("SoulSHA256 = %s, want %s", fp.SoulSHA256, hex.EncodeToString(wantSum[:]))
	}
	withCoreSum := sha256.Sum256([]byte(renderAuraCore(def.Name, true) + "\n\n" + def.Instructions))
	if fp.SoulSHA256 == hex.EncodeToString(withCoreSum[:]) {
		t.Fatal("persona fingerprint must not cover built-in core instructions")
	}

	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "session-pin")
	model := &capturingModel{answer: "ok", tokens: 1}
	mn, ms := capturingModelSet(model)
	ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{},
		[]Tool{newStubTool(t, "read_file")},
		nil,
		WithAgentResolver(&stubResolver{definition: def}, func(string) (string, error) { return mn, nil }),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	req := &turn.TurnRequest{
		TurnID:         "turn-workflow-pin",
		SessionID:      "session-pin",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginWorkflow,
		Persona: &turn.PersonaFingerprint{
			SoulSHA256: fp.SoulSHA256,
			ModelRoute: fp.ModelRoute,
		},
		Parts: []runtimeingress.InputPart{{Text: "Run pinned workflow"}},
	}
	for _, execErr := range ex.Execute(t.Context(), req) {
		if execErr != nil {
			t.Fatalf("pinned workflow turn failed: %v", execErr)
		}
	}
}

func TestAuraCoreStableAcrossTurnsWithGroupReportAndPluginChange(t *testing.T) {
	t.Parallel()

	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "session-stable")

	objSchema := json.RawMessage(`{"type":"object"}`)
	catalog := &stubBuiltinCatalog{defs: []BuiltinToolDefinition{
		{Name: "read_file", Version: "v1", Description: "Read files", Schema: objSchema},
		{Name: auraStaffDelegateToolName, Version: "v1", Description: "Delegate work", Schema: objSchema},
	}}
	catalog.version.Store(1)

	dynamicBlocks := &stubContextProvider{}
	model := &capturingModel{answer: "ok", tokens: 1}
	mn, ms := capturingModelSet(model)
	ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{}, nil, nil,
		WithAgentResolver(&stubResolver{definition: auraagent.Definition{
			ID:           auraagent.DefaultID,
			Name:         "Aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "OWNER-SOUL",
		}}, nil),
		WithBuiltinToolExecutor(catalog),
		WithContextProvider(dynamicBlocks),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	drainTurn(t, ex, &turn.TurnRequest{
		TurnID:         "turn-1",
		SessionID:      "session-stable",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "Start work"}},
	})

	dynamicBlocks.blocks = []turn.ContextBlock{{
		Order:   turn.ContextOrderKnowledge,
		Content: "[delegation_group_report]\nengineer finished building the feature\n[/delegation_group_report]",
	}}
	catalog.defs = append(catalog.defs, BuiltinToolDefinition{
		Name:        "plugin_weather_forecast",
		Version:     "v1",
		Description: "Fetch weather forecast",
		Schema:      objSchema,
		Plugin:      "weather",
	})
	catalog.version.Store(2)

	drainTurn(t, ex, &turn.TurnRequest{
		TurnID:         "turn-2",
		SessionID:      "session-stable",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "What happened?"}},
	})

	if len(model.systems) != 2 {
		t.Fatalf("captured %d system instructions, want 2", len(model.systems))
	}
	wantCore := wantAuraCorePart1 + "\n\n" + wantAuraCorePart2
	if !strings.HasPrefix(model.systems[0], wantCore) || !strings.HasPrefix(model.systems[1], wantCore) {
		t.Fatalf("core prefix missing across turns\nturn 1:\n%s\nturn 2:\n%s", model.systems[0], model.systems[1])
	}
	if model.systems[0][:len(wantCore)] != model.systems[1][:len(wantCore)] {
		t.Fatalf("core bytes changed between turns")
	}
}

func TestAuraCoreByteBudgetWithMaxName(t *testing.T) {
	t.Parallel()

	rendered := renderAuraCore(strings.Repeat("A", 40), true)
	if len(rendered) > 2048 {
		t.Fatalf("len(renderAuraCore(40-char, true)) = %d, want <= 2048", len(rendered))
	}
}

func TestAuraCoreConsistentAcrossCompactorAndModel(t *testing.T) {
	t.Parallel()

	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "session-compact")

	compactor := &stubCompactor{
		res: &CompactionResult{
			Items: []CompactionItem{},
		},
	}
	model := &capturingModel{answer: "ok", tokens: 1}
	mn, ms := capturingModelSet(model)
	ex, err := NewExecutor("aura", mn, ms, sessions, &fakeBroker{},
		[]Tool{newStubTool(t, "read_file"), newStubTool(t, auraStaffDelegateToolName)},
		nil,
		WithAgentResolver(&stubResolver{definition: auraagent.Definition{
			ID:           auraagent.DefaultID,
			Name:         "Aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "OWNER-NOTES",
		}}, nil),
		WithOwnerContext(RenderOwnerContext(&OwnerContext{Name: "Angga"})),
		WithHistoryCompactor(compactor),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	drainTurn(t, ex, &turn.TurnRequest{
		TurnID:         "turn-compact",
		SessionID:      "session-compact",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "Check history"}},
	})

	if compactor.lastReq == nil {
		t.Fatal("compactor was not called")
	}
	if len(model.systems) != 1 {
		t.Fatalf("captured %d system instructions, want 1", len(model.systems))
	}
	if compactor.lastReq.SystemText != model.systems[0] {
		t.Fatalf("compactor SystemText differs from model SystemInstruction\n--- compactor ---\n%s\n--- model ---\n%s", compactor.lastReq.SystemText, model.systems[0])
	}
	wantCore := wantAuraCorePart1 + "\n\n" + wantAuraCorePart2
	if !strings.HasPrefix(compactor.lastReq.SystemText, wantCore) {
		t.Fatalf("compactor SystemText missing rendered core:\n%s", compactor.lastReq.SystemText)
	}
}
