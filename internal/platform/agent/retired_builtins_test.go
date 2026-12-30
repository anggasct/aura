package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

// formerTeam configures the personas that used to ship, the way an owner's
// customised copy does: each becomes an own persona with the old tools and text.
func formerTeam() []Persona {
	return []Persona{
		{ID: "engineer", Name: "Engineer"},
		{ID: "reviewer", Name: "Reviewer"},
		{ID: "researcher", Name: "Researcher"},
	}
}

func buildTeam(t *testing.T, overrides ...Persona) *Registry {
	t.Helper()
	registry, err := Build(overrides, validTools, validToolCatalog, []string{"primary", "auxiliary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return registry
}

func ids(definitions []Definition) []string {
	out := make([]string, len(definitions))
	for i := range definitions {
		out[i] = definitions[i].ID
	}
	return out
}

func TestRetiredBuiltinsBecomeOwnPersonasOnlyWhenCustomised(t *testing.T) {
	t.Parallel()
	off := false
	registry := buildTeam(t,
		Persona{ID: "engineer", Enabled: &off, Tools: []string{}},
		Persona{ID: "reviewer", Instructions: "Read in Indonesian."},
	)
	if got := ids(registry.Definitions()); !slices.Equal(got, []string{DefaultID, GeneralID, "reviewer"}) {
		t.Fatalf("personas = %v, want main, general and the customised reviewer", got)
	}
	reviewer, _ := registry.Lookup("reviewer")
	if reviewer.IsBuiltin || reviewer.ShowInChat || !reviewer.Enabled || reviewer.Instructions != "Read in Indonesian." {
		t.Fatalf("adopted reviewer = %+v", reviewer)
	}
	if reviewer.EffectiveToolsPolicy() != ToolsPolicyListed || !slices.Equal(reviewer.Tools, []string{"read_file", "list_dir", "grep_search", "find_files"}) {
		t.Fatalf("adopted reviewer tools = %s %v, want the former listed tools", reviewer.EffectiveToolsPolicy(), reviewer.Tools)
	}
}

func TestRetiredDelegateBecomesGeneralAndAListNeverEmpties(t *testing.T) {
	t.Parallel()
	registry := buildTeam(t,
		Persona{ID: DefaultID, DelegatesTo: []string{"engineer", "researcher"}},
		Persona{ID: "writer", Description: "d", Instructions: "i"},
	)
	main, _ := registry.Lookup(DefaultID)
	if !slices.Equal(main.DelegatesTo, []string{GeneralID}) {
		t.Fatalf("delegates_to = %v, want [general]", main.DelegatesTo)
	}
	if got := ids(registry.SpecialistsFor(DefaultID)); !slices.Equal(got, []string{GeneralID}) {
		t.Fatalf("specialists = %v, want only General: a shortened list must not widen", got)
	}
}

func TestRetiredBindingIsSwitchedOffNotMoved(t *testing.T) {
	t.Parallel()
	registry := buildTeam(t)
	router, err := NewRouter(registry, []ChannelAccount{{Channel: BindingChannelDiscord, Name: "kuma", Field: "f", Persona: DefaultID}},
		[]Binding{{Channel: BindingChannelDiscord, Account: "kuma", ChannelID: "7", Persona: "engineer"}})
	if err != nil {
		t.Fatalf("a binding to a retired persona must not stop the start: %v", err)
	}
	match, ok := router.Resolve(&RouteScope{Channel: BindingChannelDiscord, Account: "kuma", ChannelID: "7"})
	if !ok || match.Persona != "engineer" || !router.SwitchedOff(match.Persona) {
		t.Fatalf("match = %+v, switched off = %v: the message must not reach Aura", match, router.SwitchedOff(match.Persona))
	}
	if _, found := router.Persona(match.Persona); found {
		t.Fatal("a retired persona is still served")
	}
}

func TestGeneralStaysAnOwnerOnlyWorker(t *testing.T) {
	t.Parallel()
	on := true
	for name, override := range map[string]Persona{
		"audience":     {ID: GeneralID, Audience: AudiencePublic},
		"show_in_chat": {ID: GeneralID, ShowInChat: &on},
		"memory_scope": {ID: GeneralID, MemoryScope: MemoryScopeShared},
		"delegates_to": {ID: GeneralID, DelegatesTo: []string{"*"}},
		"a2a":          {ID: GeneralID, A2A: &PersonaA2A{Expose: true}},
		"bot":          {ID: GeneralID, Pairing: true},
	} {
		_, err := Build([]Persona{override}, validTools, validToolCatalog, []string{"primary"}, "en")
		if !fault.HasCode(err, ErrorCodePersonaInvalid) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error = %v, want a %s refusal naming the field", name, err, ErrorCodePersonaInvalid)
		}
	}
	registry := buildTeam(t, Persona{ID: GeneralID, Instructions: "Answer in Indonesian."})
	general, _ := registry.Lookup(GeneralID)
	if general.BuiltInRules != GeneralRules || !strings.HasPrefix(general.Instructions, GeneralRules+"\n\n") || !strings.HasSuffix(general.Instructions, "Answer in Indonesian.") {
		t.Fatalf("instructions = %q, want the built-in rules first and unchanged", general.Instructions)
	}
	if general.ShowInChat || general.Audience != AudienceOwner || general.EffectiveToolsPolicy() != ToolsPolicyAll {
		t.Fatalf("general = %+v", general)
	}
	for _, binding := range [][]Binding{{{Channel: BindingChannelDiscord, Account: "kuma", Persona: GeneralID}}} {
		if _, err := NewRouter(registry, nil, binding); !fault.HasCode(err, ErrorCodeBindingInvalid) {
			t.Errorf("a binding to General = %v, want %s", err, ErrorCodeBindingInvalid)
		}
	}
}

func TestChoosingAWorker(t *testing.T) {
	t.Parallel()
	off := false
	writer := Persona{ID: "writer", Description: "d", Instructions: "i", RoutingTags: []string{RoutingTagDocumentRead}, UseWhen: "Use for texts in our company style"}
	broad := Persona{ID: "analyst", Description: "d", Instructions: "i", RoutingTags: []string{RoutingTagDocumentRead, RoutingTagWebSearch}}
	name := func(s string) *string { return &s }
	cases := []struct {
		label     string
		personas  []Persona
		tags      []string
		agent     *string
		want      string
		wantError ErrorCode
	}{
		{label: "nothing named", personas: []Persona{writer}, want: GeneralID},
		{label: "closest own persona by tags", personas: []Persona{writer, broad}, tags: []string{RoutingTagDocumentRead}, want: "writer"},
		{label: "tags nobody covers", personas: []Persona{writer}, tags: []string{RoutingTagShellExecute}, want: GeneralID},
		{label: "named persona", personas: []Persona{writer}, agent: name("writer"), want: "writer"},
		{label: "unknown name is never replaced", personas: []Persona{writer}, agent: name("ghost"), wantError: ErrorCodeNotFound},
		{label: "General off", personas: []Persona{{ID: GeneralID, Enabled: &off}}, wantError: ErrorCodeGeneralDisabled},
		{label: "General off and named", personas: []Persona{{ID: GeneralID, Enabled: &off}}, agent: name(GeneralID), wantError: ErrorCodeGeneralDisabled},
		{label: "General off, own persona named", personas: []Persona{{ID: GeneralID, Enabled: &off}, writer}, agent: name("writer"), want: "writer"},
		{label: "General off, own persona covers the tags", personas: []Persona{{ID: GeneralID, Enabled: &off}, writer}, tags: []string{RoutingTagDocumentRead}, want: "writer"},
	}
	for _, tc := range cases {
		got, err := buildTeam(t, tc.personas...).ResolveSpecialist(DefaultID, tc.tags, tc.agent)
		switch {
		case tc.wantError != "" && !fault.HasCode(err, tc.wantError):
			t.Errorf("%s: error = %v, want %s", tc.label, err, tc.wantError)
		case tc.wantError == "" && (err != nil || got.ID != tc.want):
			t.Errorf("%s: chose %q (%v), want %q", tc.label, got.ID, err, tc.want)
		}
	}
}
