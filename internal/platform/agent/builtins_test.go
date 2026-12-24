package agent

import (
	"slices"
	"testing"

	auratools "github.com/anggasct/aura/internal/platform/tools"
)

func TestDefaultMainInheritsAllEligibleCatalogBuiltins(t *testing.T) {
	t.Parallel()
	catalog := append(slices.Clone(validToolCatalog),
		auratools.Definition{Name: "git_status", Version: auratools.Version},
		auratools.Definition{Name: "code_execute", Version: auratools.Version, Effectful: true},
		auratools.Definition{Name: "ask_question", Version: auratools.Version},
		auratools.Definition{Name: "lsp_definition", Version: auratools.Version},
		auratools.Definition{Name: "browser_open", Version: auratools.Version},
		auratools.Definition{Name: "workflow_list", Version: auratools.Version, OptIn: true, OwnerOptIn: true},
		auratools.Definition{Name: "code_mode_run", Version: auratools.Version, OptIn: true, OwnerOptIn: true},
		auratools.Definition{Name: "handoff_to_owner", Version: auratools.Version, OptIn: true},
		auratools.Definition{Name: "staff_ask_owner", Version: auratools.Version, OptIn: true},
		auratools.Definition{Name: "email_send", Version: auratools.Version, Channel: "email", OptIn: true},
	)
	known := make([]string, 0, len(catalog))
	for i := range catalog {
		known = append(known, catalog[i].Name)
	}

	reg, err := Build(nil, known, catalog, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	main, ok := reg.Lookup(DefaultID)
	if !ok {
		t.Fatal("default main persona missing")
	}
	if !main.ToolsInherited {
		t.Fatal("main.ToolsInherited = false, want true")
	}
	for _, want := range []string{"read_file", "git_status", "code_execute", "ask_question", "lsp_definition", "browser_open", "workflow_list", "code_mode_run", auratools.OperationSearchToolName} {
		if !slices.Contains(main.Tools, want) {
			t.Errorf("main.Tools missing %q: %v", want, main.Tools)
		}
	}
	for _, forbidden := range []string{"handoff_to_owner", "staff_ask_owner", "email_send", auratools.KBSearchToolName, auratools.KBReadToolName} {
		if slices.Contains(main.Tools, forbidden) {
			t.Errorf("main.Tools must exclude %q: %v", forbidden, main.Tools)
		}
	}

	t.Run("non-owner override of main strips owner-only and operation tools", func(t *testing.T) {
		trustedReg, err := Build([]Persona{{ID: DefaultID, Audience: AudienceTrusted}}, known, catalog, []string{"primary"}, "en")
		if err != nil {
			t.Fatalf("Build trusted main: %v", err)
		}
		trustedMain, _ := trustedReg.Lookup(DefaultID)
		if !trustedMain.ToolsInherited {
			t.Fatal("trustedMain.ToolsInherited = false, want true")
		}
		if !slices.Contains(trustedMain.Tools, "git_status") {
			t.Errorf("trustedMain.Tools missing git_status: %v", trustedMain.Tools)
		}
		for _, forbidden := range []string{"workflow_list", "code_mode_run", auratools.OperationSearchToolName} {
			if slices.Contains(trustedMain.Tools, forbidden) {
				t.Errorf("trustedMain.Tools must exclude %q: %v", forbidden, trustedMain.Tools)
			}
		}
	})

	t.Run("explicit tool list on main overrides inherited set", func(t *testing.T) {
		explicitReg, err := Build([]Persona{{ID: DefaultID, Tools: []string{"read_file", "web_search"}}}, known, catalog, []string{"primary"}, "en")
		if err != nil {
			t.Fatalf("Build explicit main: %v", err)
		}
		explicitMain, _ := explicitReg.Lookup(DefaultID)
		if explicitMain.ToolsInherited {
			t.Fatal("explicitMain.ToolsInherited = true, want false")
		}
		if !slices.Equal(explicitMain.Tools, []string{"read_file", "web_search"}) {
			t.Errorf("explicitMain.Tools = %v, want [read_file web_search]", explicitMain.Tools)
		}
	})
}
