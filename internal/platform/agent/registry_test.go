package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

var validTools = []string{"read_file", "write_file", "edit_file", "multi_edit", "delete_file", "move_file", "list_dir", "grep_search", "find_files", "exec", "web_fetch", "web_search", "todo_update", "plan_submit", "plan_step", auratools.OperationSearchToolName}

var validToolCatalog = []auratools.Definition{
	{Name: auratools.OperationSearchToolName, Version: auratools.Version},
	{Name: "read_file", Version: auratools.Version},
	{Name: "write_file", Version: auratools.Version, Effectful: true, StateChanging: true},
	{Name: "edit_file", Version: auratools.Version, Effectful: true, StateChanging: true},
	{Name: "multi_edit", Version: auratools.Version, Effectful: true, StateChanging: true},
	{Name: "delete_file", Version: auratools.Version, RequiresApproval: true, Effectful: true, StateChanging: true},
	{Name: "move_file", Version: auratools.Version, Effectful: true, StateChanging: true},
	{Name: "list_dir", Version: auratools.Version},
	{Name: "grep_search", Version: auratools.Version},
	{Name: "find_files", Version: auratools.Version},
	{Name: "exec", Version: auratools.Version, RequiresApproval: true, Effectful: true},
	{Name: "web_fetch", Version: auratools.Version, ExternalSink: true},
	{Name: "web_search", Version: auratools.Version, ExternalSink: true},
	{Name: "todo_update", Version: auratools.Version},
	{Name: "plan_submit", Version: auratools.Version},
	{Name: "plan_step", Version: auratools.Version},
	{Name: auratools.KBSearchToolName, Version: auratools.Version},
	{Name: auratools.KBReadToolName, Version: auratools.Version},
}

func TestBuildRegistersBuiltins(t *testing.T) {
	registry, err := Build(nil, validTools, validToolCatalog, []string{"primary", "auxiliary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	definitions := registry.Definitions()
	wantIDs := []string{DefaultID, GeneralID}
	if len(definitions) != len(wantIDs) {
		t.Fatalf("registered definitions = %d, want %d", len(definitions), len(wantIDs))
	}
	for i, definition := range definitions {
		if definition.ID != wantIDs[i] {
			t.Errorf("definitions[%d] = %q, want %q", i, definition.ID, wantIDs[i])
		}
	}
	main, ok := registry.Lookup(DefaultID)
	if !ok {
		t.Fatal("default agent is not registered")
	}
	if len(main.RoutingTags) != 0 {
		t.Errorf("main declares routing tags %v, want none", main.RoutingTags)
	}
	if len(main.Tools) != len(validTools) {
		t.Errorf("main declares %d tools, want the full builtin set", len(main.Tools))
	}
}

func TestBuildRejectsInvalidOverrides(t *testing.T) {
	cases := []struct {
		name      string
		overrides []Persona
		wantCode  ErrorCode
		wantField string
		routes    []string
	}{
		{
			name:      "empty id",
			overrides: []Persona{{Instructions: "x", Description: "d"}},
			wantCode:  ErrorCodeDefinitionInvalid,
			wantField: ".id",
		},
		{
			name:      "id that would split a session key",
			overrides: []Persona{{ID: "kuma/discord:home", Instructions: "x", Description: "d"}},
			wantCode:  ErrorCodeDefinitionInvalid,
			wantField: ".id",
		},
		{
			name:      "uppercase id",
			overrides: []Persona{{ID: "Kuma", Instructions: "x", Description: "d"}},
			wantCode:  ErrorCodeDefinitionInvalid,
			wantField: ".id",
		},
		{
			name:      "unknown tool",
			overrides: []Persona{{ID: "ops", Description: "d", Instructions: "x", Tools: []string{"git_push"}}},
			wantCode:  ErrorCodeUnknownTool,
			wantField: ".tools",
		},
		{
			name:      "unknown routing tag",
			overrides: []Persona{{ID: "ops", Description: "d", Instructions: "x", RoutingTags: []string{"kernel.write"}}},
			wantCode:  ErrorCodeUnknownRoutingTag,
			wantField: ".routing_tags",
		},
		{
			name:      "duplicate routing tag",
			overrides: []Persona{{ID: "ops", Description: "d", Instructions: "x", RoutingTags: []string{RoutingTagWebSearch, RoutingTagWebSearch}}},
			wantCode:  ErrorCodeDefinitionInvalid,
			wantField: ".routing_tags",
		},
		{
			name:      "unknown model route",
			overrides: []Persona{{ID: "ops", Description: "d", Instructions: "x", ModelRoute: "tertiary"}},
			wantCode:  ErrorCodeUnknownModelRoute,
			wantField: ".model_route",
		},
		{
			name:      "unknown judge route",
			overrides: []Persona{{ID: "ops", Description: "d", Instructions: "x", Evals: PersonaEvals{Behavior: &PersonaEvalBehavior{JudgeRoute: "tertiary"}}}},
			wantCode:  ErrorCodeUnknownModelRoute,
			wantField: ".evals.behavior.judge_route",
		},
		{
			name:      "default judge route not configured",
			overrides: []Persona{{ID: "ops", Description: "d", Instructions: "x", Evals: PersonaEvals{Behavior: &PersonaEvalBehavior{}}}},
			wantCode:  ErrorCodeUnknownModelRoute,
			wantField: `"auxiliary"`,
			routes:    []string{"primary"},
		},
		{
			name:      "empty instructions on a new definition",
			overrides: []Persona{{ID: "ops", Description: "d"}},
			wantCode:  ErrorCodeDefinitionInvalid,
			wantField: ".instructions",
		},
		{
			name:      "negative turn timeout",
			overrides: []Persona{{ID: "ops", Description: "d", Instructions: "x", Limits: PersonaLimits{TurnTimeout: -1}}},
			wantCode:  ErrorCodeDefinitionInvalid,
			wantField: ".limits.turn_timeout",
		},
		{
			name: "duplicate id",
			overrides: []Persona{
				{ID: "ops", Description: "first", Instructions: "a"},
				{ID: "ops", Description: "second", Instructions: "b"},
			},
			wantCode:  ErrorCodeDuplicateID,
			wantField: ".id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			routes := tc.routes
			if routes == nil {
				routes = []string{"primary", "auxiliary"}
			}
			registry, err := Build(tc.overrides, validTools, validToolCatalog, routes, "en")
			if err == nil {
				t.Fatal("Build accepted an invalid definition")
			}
			code, ok := fault.CodeOf[ErrorCode](err)
			if !ok || code != tc.wantCode {
				t.Fatalf("code = %s (%v), want %s", code, err, tc.wantCode)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Errorf("error %v does not name the offending field %q", err, tc.wantField)
			}
			if registry != nil {
				t.Error("Build returned a registry alongside an error")
			}
		})
	}
}

func TestResolveExplicitID(t *testing.T) {
	registry, err := Build(formerTeam(), validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	prefer := "reviewer"
	definition, err := registry.Resolve(nil, &prefer)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if definition.ID != "reviewer" {
		t.Fatalf("resolved %q, want reviewer", definition.ID)
	}
	missing := "nonexistent"
	code, ok := fault.CodeOf[ErrorCode](registry.mustResolveErr(t, &missing))
	if !ok || code != ErrorCodeNotFound {
		t.Fatalf("code = %s, want agent_not_found", code)
	}
}

func (r *Registry) mustResolveErr(t *testing.T, prefer *string) error {
	t.Helper()
	_, err := r.Resolve(nil, prefer)
	if err == nil {
		t.Fatal("Resolve unexpectedly succeeded")
	}
	return err
}

func TestResolveMostSpecificMatchWins(t *testing.T) {
	registry, err := Build(formerTeam(), validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	cases := []struct {
		name     string
		required []string
		wantID   string
	}{
		{
			name:     "no requirements select the default agent",
			required: nil,
			wantID:   DefaultID,
		},
		{
			name:     "repository work selects the engineer",
			required: []string{RoutingTagRepositoryWrite},
			wantID:   "engineer",
		},
		{
			name:     "review work selects the reviewer",
			required: []string{RoutingTagCodeReview},
			wantID:   "reviewer",
		},
		{
			name:     "web work selects the researcher",
			required: []string{RoutingTagWebSearch, RoutingTagWebRead},
			wantID:   "researcher",
		},
		{
			name:     "engineer covers repository read and shell",
			required: []string{RoutingTagRepositoryRead, RoutingTagShellExecute},
			wantID:   "engineer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			definition, err := registry.Resolve(tc.required, nil)
			if err != nil {
				t.Fatalf("Resolve(%v): %v", tc.required, err)
			}
			if definition.ID != tc.wantID {
				t.Fatalf("resolved %q, want %q", definition.ID, tc.wantID)
			}
		})
	}
}

func TestResolveFailsClosedWithoutEligibleDefinition(t *testing.T) {
	registry, err := Build(formerTeam(), validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	definition, err := registry.Resolve([]string{RoutingTagObservabilityRead}, nil)
	if err == nil {
		t.Fatal("Resolve unexpectedly succeeded without an eligible definition")
	}
	if definition.ID != "" {
		t.Fatalf("returned a partial definition %q on failure", definition.ID)
	}
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok || code != ErrorCodeResolutionFailed {
		t.Fatalf("code = %s, want agent_resolution_failed", code)
	}
}

func TestOverrideReplacesBuiltinWithoutDuplicates(t *testing.T) {
	override := Persona{
		ID:           "engineer",
		Description:  "Custom engineer",
		Instructions: "Custom instructions",
		RoutingTags:  []string{RoutingTagRepositoryRead},
		ModelRoute:   "auxiliary",
	}
	registry, err := Build([]Persona{override}, validTools, validToolCatalog, []string{"primary", "auxiliary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	definitions := registry.Definitions()
	if len(definitions) != 3 {
		t.Fatalf("registered definitions = %d, want main, general and the adopted engineer", len(definitions))
	}
	engineer, ok := registry.Lookup("engineer")
	if !ok {
		t.Fatal("engineer is not registered after override")
	}
	if engineer.Instructions != "Custom instructions" {
		t.Errorf("instructions = %q, want the override value", engineer.Instructions)
	}
	if engineer.ModelRoute != "auxiliary" {
		t.Errorf("model route = %q, want auxiliary", engineer.ModelRoute)
	}
	if !slices.Equal(engineer.Tools, []string{"read_file", "write_file", "edit_file", "multi_edit", "delete_file", "move_file", "list_dir", "grep_search", "find_files", "exec", "todo_update", "plan_submit", "plan_step"}) {
		t.Errorf("tools = %v, want the retained builtin defaults on omitted field", engineer.Tools)
	}
	ids := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		ids = append(ids, definition.ID)
	}
	if slices.Contains(ids, "") {
		t.Error("registry contains an empty id")
	}
}

func TestBuiltinOverrideKeepsDefaultInstructionsWhenOmitted(t *testing.T) {
	engineerDefault, ok := retiredByID("engineer")
	if !ok || engineerDefault.Instructions == "" {
		t.Fatal("the former engineer lacks default instructions")
	}
	override := Persona{ID: "engineer", Description: "Engineer override", RoutingTags: []string{RoutingTagRepositoryRead}}
	registry, err := Build([]Persona{override}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	engineer, ok := registry.Lookup("engineer")
	if !ok {
		t.Fatal("engineer is not registered")
	}
	if engineer.Instructions != engineerDefault.Instructions {
		t.Errorf("engineer override instructions = %q, want the builtin default", engineer.Instructions)
	}
}

func TestDefaultMainKeepsPriorPromptSurface(t *testing.T) {
	registry, err := Build(nil, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	main, ok := registry.Lookup(DefaultID)
	if !ok {
		t.Fatal("main is not registered")
	}
	if main.Instructions != "" {
		t.Errorf("main instructions = %q, want none so default turns keep the prior system prompt", main.Instructions)
	}
	if main.Description != "" {
		t.Errorf("main description = %q, want none so default turns keep the prior prompt surface", main.Description)
	}
}

func TestMainOverrideWithoutInstructionsStaysUnset(t *testing.T) {
	override := Persona{ID: DefaultID, Description: "Main override"}
	registry, err := Build([]Persona{override}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	main, ok := registry.Lookup(DefaultID)
	if !ok {
		t.Fatal("main is not registered")
	}
	if main.Instructions != "" {
		t.Errorf("main override instructions = %q, want the empty builtin default", main.Instructions)
	}
}

func TestResolveTiesBreakByRegistryOrder(t *testing.T) {
	overrideA := Persona{ID: "a-first", Description: "d", Instructions: "x", RoutingTags: []string{RoutingTagRepositoryRead}}
	overrideB := Persona{ID: "b-second", Description: "d", Instructions: "x", RoutingTags: []string{RoutingTagRepositoryRead}}
	registry, err := Build([]Persona{overrideA, overrideB}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	definition, err := registry.Resolve([]string{RoutingTagRepositoryRead}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if definition.ID != "a-first" {
		t.Fatalf("resolved %q, want the earlier-registered equal-specificity definition", definition.ID)
	}
}

func TestSoulBecomesPersonaInstructions(t *testing.T) {
	registry, err := Build([]Persona{
		{ID: "kuma", Description: "Casual assistant", SoulFile: "personas/kuma.md", Soul: "You are Kuma."},
		{ID: DefaultID, SoulFile: "personas/main.md", Soul: "You are the owner's main bot."},
	}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for id, want := range map[string]string{"kuma": "You are Kuma.", DefaultID: "You are the owner's main bot."} {
		definition, ok := registry.Lookup(id)
		if !ok {
			t.Fatalf("%s not registered", id)
		}
		if definition.Instructions != want || definition.SoulFile == "" {
			t.Errorf("%s instructions = %q from %q, want the soul", id, definition.Instructions, definition.SoulFile)
		}
	}
}

func TestFingerprintTracksSoulToolsAndRoute(t *testing.T) {
	base := Definition{ID: "kuma", Instructions: "You are Kuma.", Tools: []string{"web_search", "read_file"}, ModelRoute: "primary"}
	reordered := base
	reordered.Tools = []string{"read_file", "web_search"}
	if base.Fingerprint() != reordered.Fingerprint() {
		t.Fatal("tool order changed the fingerprint")
	}
	got := base.Fingerprint()
	if got.AgentID != "kuma" || got.ModelRoute != "primary" || len(got.SoulSHA256) != 64 || len(got.ToolsSHA256) != 64 {
		t.Fatalf("fingerprint = %+v", got)
	}
	newSoul := base
	newSoul.Instructions = "You are Kuma, now formal."
	if newSoul.Fingerprint().SoulSHA256 == got.SoulSHA256 {
		t.Fatal("soul change kept the soul digest")
	}
	newTools := base
	newTools.Tools = []string{"read_file"}
	if newTools.Fingerprint().ToolsSHA256 == got.ToolsSHA256 {
		t.Fatal("tool change kept the tools digest")
	}
}

func TestRecallScopeFollowsMemoryScope(t *testing.T) {
	registry, err := Build([]Persona{
		{ID: "kuma", Description: "Casual", Instructions: "Be casual.", MemoryScope: MemoryScopeShared},
		{ID: "nara", Description: "Formal", Instructions: "Be formal.", MemoryScope: MemoryScopeShared},
		{ID: "solo", Description: "Private", Instructions: "Keep to yourself."},
	}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	cases := map[string][]string{
		"kuma":    {"kuma", "nara"},
		"nara":    {"kuma", "nara"},
		"solo":    {"solo"},
		DefaultID: {DefaultID},
	}
	for id, want := range cases {
		t.Run(id, func(t *testing.T) {
			got, ok := registry.RecallScope(id)
			if !ok || !slices.Equal(got, want) {
				t.Fatalf("RecallScope(%q) = %v, %v; want %v", id, got, ok, want)
			}
		})
	}
	if _, ok := registry.RecallScope("ghost"); ok {
		t.Fatal("unregistered persona has a recall scope")
	}
	solo, _ := registry.Lookup("solo")
	if solo.MemoryScope != MemoryScopePersona {
		t.Fatalf("default memory scope = %q, want %q", solo.MemoryScope, MemoryScopePersona)
	}
}

func TestBuildRejectsUnknownMemoryScope(t *testing.T) {
	_, err := Build([]Persona{
		{ID: "kuma", Description: "Casual", Instructions: "Be casual.", MemoryScope: "global"},
	}, validTools, validToolCatalog, []string{"primary"}, "en")
	if !fault.HasCode(err, ErrorCodeDefinitionInvalid) {
		t.Fatalf("Build error = %v, want %s", err, ErrorCodeDefinitionInvalid)
	}
}

func TestBuildAndRegistryPersonasKnowledgeContextMode(t *testing.T) {
	_, err := Build([]Persona{
		{ID: "kuma", Description: "Casual", Instructions: "Be casual.", KnowledgeContextMode: "lazy"},
	}, validTools, validToolCatalog, []string{"primary"}, "en")
	if !fault.HasCode(err, ErrorCodeDefinitionInvalid) {
		t.Fatalf("Build(invalid knowledge_context_mode) = %v, want %s", err, ErrorCodeDefinitionInvalid)
	}

	registry, err := Build([]Persona{
		{ID: "inherit", Description: "d", Instructions: "i"},
		{ID: "forced_auto", Description: "d", Instructions: "i", KnowledgeContextMode: turn.KnowledgeContextModeAuto},
		{ID: "forced_on_demand", Description: "d", Instructions: "i", KnowledgeContextMode: turn.KnowledgeContextModeOnDemand},
	}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	globalAuto := RegistryPersonas{Registry: registry, DefaultKnowledgeContextMode: turn.KnowledgeContextModeAuto}
	if got := globalAuto.KnowledgeContextMode("inherit"); got != turn.KnowledgeContextModeAuto {
		t.Errorf("globalAuto.KnowledgeContextMode(inherit) = %q, want auto", got)
	}
	if got := globalAuto.KnowledgeContextMode("forced_on_demand"); got != turn.KnowledgeContextModeOnDemand {
		t.Errorf("globalAuto.KnowledgeContextMode(forced_on_demand) = %q, want on_demand", got)
	}

	globalOnDemand := RegistryPersonas{Registry: registry, DefaultKnowledgeContextMode: turn.KnowledgeContextModeOnDemand}
	if got := globalOnDemand.KnowledgeContextMode("inherit"); got != turn.KnowledgeContextModeOnDemand {
		t.Errorf("globalOnDemand.KnowledgeContextMode(inherit) = %q, want on_demand", got)
	}
	if got := globalOnDemand.KnowledgeContextMode("forced_auto"); got != turn.KnowledgeContextModeAuto {
		t.Errorf("globalOnDemand.KnowledgeContextMode(forced_auto) = %q, want auto", got)
	}
	if got := (RegistryPersonas{}).KnowledgeContextMode("missing"); got != turn.KnowledgeContextModeAuto {
		t.Errorf("empty RegistryPersonas.KnowledgeContextMode(missing) = %q, want auto", got)
	}

	base := Definition{ID: "kuma", Instructions: "i"}
	withMode := base
	withMode.KnowledgeContextMode = turn.KnowledgeContextModeOnDemand
	if base.EvalDigest() == withMode.EvalDigest() {
		t.Fatal("setting KnowledgeContextMode kept EvalDigest unchanged")
	}
}

func TestBuildResolvesPersonaNames(t *testing.T) {
	registry, err := Build([]Persona{
		{ID: "kuma", Description: "d", Instructions: "i"},
		{ID: "engineer", Name: "Eng"},
		{ID: "reviewer", Name: "Reviewer"},
		{ID: "researcher", Instructions: "Gather sources."},
	}, validTools, validToolCatalog, []string{"primary", "auxiliary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for id, want := range map[string]string{DefaultID: DefaultName, "kuma": "kuma", "engineer": "Eng", "reviewer": "Reviewer", "researcher": "Researcher"} {
		definition, ok := registry.Lookup(id)
		if !ok || definition.Name != want {
			t.Errorf("%s name = %q (registered %v), want %q", id, definition.Name, ok, want)
		}
	}
	if def, _ := registry.Lookup("engineer"); def.IsBuiltin || def.IsCustomized || !def.Enabled || def.ShowInChat {
		t.Fatalf("adopted engineer flags = %+v", def)
	}
	if def, _ := registry.Lookup(GeneralID); !def.IsBuiltin || def.IsCustomized || !def.Enabled || def.ShowInChat {
		t.Fatalf("built-in General flags = %+v", def)
	}
	if def, _ := registry.Lookup("kuma"); def.IsBuiltin || def.IsCustomized || !def.Enabled || !def.ShowInChat {
		t.Fatalf("custom persona kuma flags = %+v", def)
	}
	renamed, err := Build([]Persona{{ID: DefaultID, Name: "Mira"}}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build renamed main: %v", err)
	}
	if main, _ := renamed.Lookup(DefaultID); main.Name != "Mira" {
		t.Fatalf("renamed main = %q, want Mira", main.Name)
	}
	unnamed, err := Build([]Persona{{ID: DefaultID, SoulFile: "soul.md", Soul: "You are Aura."}}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build main override: %v", err)
	}
	if main, _ := unnamed.Lookup(DefaultID); main.Name != DefaultName {
		t.Fatalf("main override without a name = %q, want %q", main.Name, DefaultName)
	}
}

func TestPersonaVisibilityEnablementAndMainGuard(t *testing.T) {
	t.Parallel()
	falseVal := false
	trueVal := true

	if _, err := Build([]Persona{{ID: DefaultID, Enabled: &falseVal}}, validTools, validToolCatalog, []string{"primary"}, "en"); !fault.HasCode(err, ErrorCodeDefinitionInvalid) {
		t.Fatalf("disabling main error = %v, want %s", err, ErrorCodeDefinitionInvalid)
	}
	if _, err := Build([]Persona{{ID: DefaultID, ShowInChat: &falseVal}}, validTools, validToolCatalog, []string{"primary"}, "en"); !fault.HasCode(err, ErrorCodeDefinitionInvalid) {
		t.Fatalf("hiding main error = %v, want %s", err, ErrorCodeDefinitionInvalid)
	}
	if err := (Config{Definitions: []Persona{{ID: DefaultID, Enabled: &falseVal}}}).Validate(); !fault.HasCode(err, ErrorCodeDefinitionInvalid) {
		t.Fatalf("Config.Validate disabling main = %v, want %s", err, ErrorCodeDefinitionInvalid)
	}
	if err := (Config{Definitions: []Persona{{ID: DefaultID, ShowInChat: &falseVal}}}).Validate(); !fault.HasCode(err, ErrorCodeDefinitionInvalid) {
		t.Fatalf("Config.Validate hiding main = %v, want %s", err, ErrorCodeDefinitionInvalid)
	}

	reg, err := Build([]Persona{
		{ID: "engineer", Name: "Engineer", Enabled: &falseVal},
		{ID: "researcher", ShowInChat: &trueVal},
		{ID: "writer", Description: "Drafts clear prose", Instructions: "Write clearly."},
	}, validTools, validToolCatalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if eng, ok := reg.Lookup("engineer"); !ok || eng.Enabled {
		t.Fatalf("engineer lookup = (%+v, %v), want an own persona that is off", eng, ok)
	}
	if res, ok := reg.Lookup("researcher"); !ok || !res.Enabled || !res.ShowInChat || res.IsBuiltin {
		t.Fatalf("researcher lookup = (%+v, %v), want an own persona shown in chat", res, ok)
	}
	if wr, ok := reg.Lookup("writer"); !ok || !wr.Enabled || !wr.ShowInChat || wr.IsBuiltin {
		t.Fatalf("writer lookup = (%+v, %v), want custom enabled+showInChat", wr, ok)
	}

	specialists := reg.SpecialistsFor(DefaultID)
	for _, sp := range specialists {
		if sp.ID == "engineer" {
			t.Fatal("disabled persona engineer must not appear in SpecialistsFor")
		}
	}
	engID := "engineer"
	if _, err := reg.ResolveSpecialist(DefaultID, nil, &engID); !fault.HasCode(err, ErrorCodePersonaInvalid) {
		t.Fatalf("ResolveSpecialist disabled engineer = %v, want %s", err, ErrorCodePersonaInvalid)
	}
}

func TestEvalBehaviorDefaults(t *testing.T) {
	registry, err := Build([]Persona{
		{ID: "lobby", Description: "d", Instructions: "x", Evals: PersonaEvals{Behavior: &PersonaEvalBehavior{Required: true}}},
		{ID: "desk", Description: "d", Instructions: "x", Evals: PersonaEvals{Behavior: &PersonaEvalBehavior{MinScore: 0.6, JudgeRoute: "primary", Schedule: "0 3 * * 1", EnforceOnRegression: true}}},
		{ID: "plain", Description: "d", Instructions: "x"},
	}, validTools, validToolCatalog, []string{"primary", "auxiliary"}, "en")
	if err != nil {
		t.Fatal(err)
	}
	lobby, _ := registry.Lookup("lobby")
	if lobby.EvalBehavior == nil || !lobby.EvalBehavior.Required || lobby.EvalBehavior.MinScore != DefaultEvalMinScore || lobby.EvalBehavior.JudgeRoute != DefaultEvalJudgeRoute {
		t.Fatalf("lobby behavior = %+v", lobby.EvalBehavior)
	}
	desk, _ := registry.Lookup("desk")
	if want := (EvalBehavior{MinScore: 0.6, JudgeRoute: "primary", Schedule: "0 3 * * 1", EnforceOnRegression: true}); desk.EvalBehavior == nil || *desk.EvalBehavior != want {
		t.Fatalf("desk behavior = %+v", desk.EvalBehavior)
	}
	if plain, _ := registry.Lookup("plain"); plain.EvalBehavior != nil {
		t.Fatalf("plain behavior = %+v", plain.EvalBehavior)
	}
}

func TestEvalDigestCoversTheWorkflowAllowlist(t *testing.T) {
	base := Definition{ID: "lobby", Instructions: "You help visitors.", Audience: AudiencePublic, Tools: []string{"workflow_start"}}
	empty := base
	empty.Workflows = []string{}
	if base.EvalDigest() != empty.EvalDigest() {
		t.Fatal("an empty allowlist changed the digest of a persona without workflows")
	}
	allowed := base
	allowed.Workflows = []string{"refund", "book_visit"}
	reordered := base
	reordered.Workflows = []string{"book_visit", "refund"}
	if allowed.EvalDigest() == base.EvalDigest() || allowed.EvalDigest() != reordered.EvalDigest() {
		t.Fatal("the allowlist must re-gate the persona and its order must not")
	}
	registry, err := Build([]Persona{{ID: "lobby", Description: "d", Instructions: "x", Workflows: []string{"book_visit"}}}, validTools, validToolCatalog, nil, "en")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := registry.Lookup("lobby")
	first.Workflows[0] = "mutated"
	if second, _ := registry.Lookup("lobby"); len(second.Workflows) != 1 || second.Workflows[0] != "book_visit" {
		t.Fatalf("lookup shares the allowlist: %v", second.Workflows)
	}
}

func TestKnowledgeForFollowsTheClassAndFailsClosed(t *testing.T) {
	definition := Definition{
		ID: "lobby", Knowledge: []string{"support", "hr-docs"}, PrincipalKnowledge: []string{"support"}, PublicKnowledge: []string{"faq"},
	}
	tests := map[string]struct {
		class principal.Class
		want  []string
	}{
		"owner":   {class: principal.ClassOwner, want: []string{"support", "hr-docs"}},
		"trusted": {class: principal.ClassTrusted, want: []string{"support"}},
		"public":  {class: principal.ClassPublic, want: []string{"faq"}},
		"empty":   {class: "", want: nil},
		"unknown": {class: "admin", want: nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got := definition.KnowledgeFor(test.class)
			if !slices.Equal(got, test.want) {
				t.Errorf("KnowledgeFor(%q) = %v, want %v", test.class, got, test.want)
			}
			if len(got) > 0 {
				got[0] = "mutated"
				if again := definition.KnowledgeFor(test.class); again[0] == "mutated" {
					t.Error("KnowledgeFor shares its backing array")
				}
			}
		})
	}
}

func TestKnowledgeListsReachTheRegistryCopyAndTheEvalDigestButNotTheFingerprint(t *testing.T) {
	registry, err := Build([]Persona{{
		ID: "lobby", Description: "d", Instructions: "x",
		Knowledge: []string{"support", "faq"}, PrincipalKnowledge: []string{"faq"}, PublicKnowledge: []string{"faq"},
	}}, validTools, validToolCatalog, nil, "en")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := registry.Lookup("lobby")
	if !slices.Equal(first.Knowledge, []string{"support", "faq"}) || !slices.Equal(first.PrincipalKnowledge, []string{"faq"}) || !slices.Equal(first.PublicKnowledge, []string{"faq"}) {
		t.Fatalf("definition lists = %v %v %v", first.Knowledge, first.PrincipalKnowledge, first.PublicKnowledge)
	}
	first.Knowledge[0], first.PrincipalKnowledge[0], first.PublicKnowledge[0] = "x", "x", "x"
	second, _ := registry.Lookup("lobby")
	if second.Knowledge[0] != "support" || second.PrincipalKnowledge[0] != "faq" || second.PublicKnowledge[0] != "faq" {
		t.Fatalf("lookup shares the lists: %v %v %v", second.Knowledge, second.PrincipalKnowledge, second.PublicKnowledge)
	}

	base := Definition{ID: "lobby", Instructions: "You help visitors.", Tools: []string{"read_file"}}
	withEmpty := base
	withEmpty.Knowledge = []string{}
	if base.EvalDigest() != withEmpty.EvalDigest() {
		t.Fatal("an empty list changed the digest of a persona without knowledge")
	}
	owner, trusted, public := base, base, base
	owner.Knowledge = []string{"faq", "support"}
	trusted.PrincipalKnowledge = []string{"faq", "support"}
	public.PublicKnowledge = []string{"faq", "support"}
	reordered := base
	reordered.Knowledge = []string{"support", "faq"}
	digests := map[string]bool{base.EvalDigest(): true, owner.EvalDigest(): true, trusted.EvalDigest(): true, public.EvalDigest(): true}
	if len(digests) != 4 {
		t.Fatal("each list must re-gate the persona separately")
	}
	if owner.EvalDigest() != reordered.EvalDigest() {
		t.Fatal("list order changed the digest")
	}
	if base.Fingerprint() != owner.Fingerprint() || base.Fingerprint() != public.Fingerprint() {
		t.Fatal("knowledge lists changed the persona fingerprint")
	}
}

func TestToolCeilingsTreatKBSearchAsAvailableWhenThePersonaHasKnowledge(t *testing.T) {
	tools := append(slices.Clone(validTools), auratools.KBSearchToolName, auratools.KBReadToolName)
	base := Persona{
		ID: "lobby", Description: "d", Instructions: "x", Audience: AudiencePublic,
		Tools: []string{"read_file"}, PrincipalTools: []string{"kb_search", "kb_read"}, PublicTools: []string{"kb_search", "kb_read"},
	}
	withKnowledge := base
	withKnowledge.Knowledge, withKnowledge.PrincipalKnowledge, withKnowledge.PublicKnowledge = []string{"faq"}, []string{"faq"}, []string{"faq"}
	if _, err := Build([]Persona{withKnowledge}, tools, validToolCatalog, nil, "en"); err != nil {
		t.Fatalf("persona with knowledge: %v", err)
	}
	if _, err := Build([]Persona{base}, tools, validToolCatalog, nil, "en"); err == nil {
		t.Fatal("knowledge tools outside the tools list of a persona without knowledge accepted")
	}
	readOnlyWithoutKnowledge := Persona{
		ID: "lobby", Description: "d", Instructions: "x", Audience: AudiencePublic,
		Tools: []string{"read_file"}, PrincipalTools: []string{"kb_read"}, PublicTools: []string{"kb_read"},
	}
	if _, err := Build([]Persona{readOnlyWithoutKnowledge}, tools, validToolCatalog, nil, "en"); err == nil {
		t.Fatal("kb_read outside the tools list of a persona without knowledge accepted")
	}
	implicit := base
	implicit.Tools = nil
	if _, err := Build([]Persona{implicit}, tools, validToolCatalog, nil, "en"); err != nil {
		t.Fatalf("implicit tool list: %v", err)
	}
}

func TestBuildTreatsToolsAbsentFromCatalogAsEffectfulForPublicPrincipals(t *testing.T) {
	persona := Persona{
		ID:           "lobby",
		Description:  "front desk",
		Instructions: "Help visitors.",
		Audience:     AudiencePublic,
		Tools:        []string{"custom_tool"},
		PublicTools:  []string{"custom_tool"},
	}
	if _, err := Build([]Persona{persona}, []string{"custom_tool"}, nil, nil, "en"); !fault.HasCode(err, ErrorCodePersonaInvalid) {
		t.Fatalf("Build with absent catalog tool = %v, want %s", err, ErrorCodePersonaInvalid)
	}
}

func TestDisabledPersonaBlockedFromResolveCoordinatorAndA2A(t *testing.T) {
	disabled := false
	registry, err := Build([]Persona{
		{
			ID:      "engineer",
			Enabled: &disabled,
			A2A:     &PersonaA2A{Expose: true, Skills: []string{"code"}},
		},
	}, validTools, validToolCatalog, nil, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	engID := "engineer"
	if _, err := registry.Resolve(nil, &engID); !fault.HasCode(err, ErrorCodePersonaInvalid) {
		t.Fatalf("Resolve(preferID=disabled) = %v, want %s", err, ErrorCodePersonaInvalid)
	}
	if specs := registry.SpecialistsFor("engineer"); len(specs) != 0 {
		t.Fatalf("SpecialistsFor(disabled coordinator) = %+v, want empty", specs)
	}
	if exposed := registry.ExposedA2APersonas(); len(exposed) != 0 {
		t.Fatalf("ExposedA2APersonas() = %+v, want empty for disabled persona", exposed)
	}
}
