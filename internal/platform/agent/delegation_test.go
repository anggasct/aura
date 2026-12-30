package agent

import (
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestBuildDelegatesToValidation(t *testing.T) {
	t.Parallel()
	known := append(slices.Clone(builtins[0].Tools), "read_file", "write_file", "web_search")
	routes := []string{"primary"}

	tests := []struct {
		name      string
		overrides []Persona
		wantCode  ErrorCode
	}{
		{
			name: "valid explicit specialist list",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"engineer", "researcher"}},
			},
		},
		{
			name: "valid wildcard",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"*"}},
			},
		},
		{
			name: "valid custom specialist",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"finance"}},
				{ID: "finance", Name: "Finance", Description: "Finance specialist.", Instructions: "Handle finance.", Tools: []string{"read_file"}},
			},
		},
		{
			name: "rejects unknown specialist",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"nonexistent"}},
			},
			wantCode: ErrorCodeDefinitionInvalid,
		},
		{
			name: "rejects self delegation",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"main"}},
			},
			wantCode: ErrorCodeDefinitionInvalid,
		},
		{
			name: "rejects duplicate specialist",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"engineer", "engineer"}},
			},
			wantCode: ErrorCodeDefinitionInvalid,
		},
		{
			name: "rejects wildcard mixed with explicit id",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"*", "engineer"}},
			},
			wantCode: ErrorCodeDefinitionInvalid,
		},
		{
			name: "rejects whitespace or empty entry",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{" engineer"}},
			},
			wantCode: ErrorCodeDefinitionInvalid,
		},
		{
			name: "rejects non-owner target persona",
			overrides: []Persona{
				{ID: "main", DelegatesTo: []string{"helper"}},
				{ID: "helper", Description: "Public helper.", Instructions: "Help guests.", Audience: AudiencePublic, Tools: []string{"read_file"}},
			},
			wantCode: ErrorCodePersonaInvalid,
		},
		{
			name: "rejects non-owner persona declaring delegates_to",
			overrides: []Persona{
				{ID: "team", Description: "Team persona.", Instructions: "Serve team.", Audience: AudienceTrusted, Tools: []string{"read_file"}, DelegatesTo: []string{"researcher"}},
			},
			wantCode: ErrorCodePersonaInvalid,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg, err := Build(tc.overrides, known, nil, routes, "en")
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("Build() unexpected error = %v", err)
				}
				if reg == nil {
					t.Fatalf("Build() returned nil registry")
				}
				return
			}
			if !fault.HasCode(err, tc.wantCode) {
				t.Fatalf("Build() error = %v, want code %q", err, tc.wantCode)
			}
		})
	}
}

func TestRegistrySpecialistsForAndResolveSpecialist(t *testing.T) {
	t.Parallel()
	known := append(slices.Clone(builtins[0].Tools), "read_file", "write_file", "web_search")
	routes := []string{"primary"}

	reg, err := Build([]Persona{
		{ID: "main", DelegatesTo: []string{"researcher", "finance"}},
		{ID: "finance", Name: "Finance", Description: "Finance specialist.", Instructions: "Handle finance.", Tools: []string{"read_file"}, RoutingTags: []string{RoutingTagDocumentRead}},
		{ID: "public-bot", Description: "Public bot.", Instructions: "Public.", Audience: AudiencePublic, Tools: []string{"read_file"}},
	}, known, nil, routes, "en")
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}

	specialists := reg.SpecialistsFor("main")
	gotIDs := make([]string, len(specialists))
	for i := range specialists {
		gotIDs[i] = specialists[i].ID
	}
	// researcher no longer ships, so its place in the list goes to General.
	wantIDs := []string{GeneralID, "finance"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("SpecialistsFor(main) = %v, want %v", gotIDs, wantIDs)
	}

	resolved, err := reg.ResolveSpecialist("main", []string{RoutingTagDocumentRead}, nil)
	if err != nil {
		t.Fatalf("ResolveSpecialist(document.read) error = %v", err)
	}
	if resolved.ID != "finance" {
		t.Fatalf("ResolveSpecialist(document.read) = %q, want finance (fewer unused tags)", resolved.ID)
	}

	preferBot := "public-bot"
	if _, err := reg.ResolveSpecialist("main", nil, &preferBot); !fault.HasCode(err, ErrorCodePersonaInvalid) {
		t.Fatalf("ResolveSpecialist(unlisted bot) = %v, want %q", err, ErrorCodePersonaInvalid)
	}

	preferMissing := "ghost"
	if _, err := reg.ResolveSpecialist("main", nil, &preferMissing); !fault.HasCode(err, ErrorCodeNotFound) {
		t.Fatalf("ResolveSpecialist(ghost) = %v, want %q", err, ErrorCodeNotFound)
	}

	if got, err := reg.ResolveSpecialist("main", []string{RoutingTagShellExecute}, nil); err != nil || got.ID != GeneralID {
		t.Fatalf("ResolveSpecialist(shell.execute) = %q, %v, want General", got.ID, err)
	}

	personas := RegistryPersonas{Registry: reg}
	if !personas.ExplicitlyDelegatesTo("main", "finance") {
		t.Fatalf("ExplicitlyDelegatesTo(main, finance) = false, want true")
	}
	if personas.ExplicitlyDelegatesTo("main", "engineer") {
		t.Fatalf("ExplicitlyDelegatesTo(main, engineer) = true, want false")
	}
	if got := personas.Name("finance"); got != "Finance" {
		t.Fatalf("Name(finance) = %q, want Finance", got)
	}
}
