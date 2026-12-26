package agent

import (
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
)

func TestToolsPolicyInFingerprintAndEvalDigest(t *testing.T) {
	t.Parallel()

	noneDef := Definition{ID: "helper", Instructions: "Be concise.", ToolsPolicy: ToolsPolicyNone}
	listedEmptyDef := Definition{ID: "helper", Instructions: "Be concise.", ToolsPolicy: ToolsPolicyListed}
	allDef := Definition{ID: "helper", Instructions: "Be concise.", ToolsPolicy: ToolsPolicyAll}
	listedReadDef := Definition{ID: "helper", Instructions: "Be concise.", ToolsPolicy: ToolsPolicyListed, Tools: []string{"read_file"}}

	fpSet := map[Fingerprint]bool{
		noneDef.Fingerprint():        true,
		listedEmptyDef.Fingerprint(): true,
		allDef.Fingerprint():         true,
		listedReadDef.Fingerprint():  true,
	}
	if len(fpSet) != 4 {
		t.Fatalf("expected 4 distinct fingerprints across none/empty-listed/all/listed-read, got %d", len(fpSet))
	}

	digestSet := map[string]bool{
		noneDef.EvalDigest():        true,
		listedEmptyDef.EvalDigest(): true,
		allDef.EvalDigest():         true,
		listedReadDef.EvalDigest():  true,
	}
	if len(digestSet) != 4 {
		t.Fatalf("expected 4 distinct eval digests across none/empty-listed/all/listed-read, got %d", len(digestSet))
	}

	inferredListed := Definition{ID: "helper", Instructions: "Be concise.", Tools: []string{"read_file"}}
	if inferredListed.Fingerprint() != listedReadDef.Fingerprint() || inferredListed.EvalDigest() != listedReadDef.EvalDigest() {
		t.Fatal("inferred listed policy should match explicit listed policy in Fingerprint and EvalDigest")
	}
}

func TestEffectiveToolsPolicyAndAllowsTool(t *testing.T) {
	t.Parallel()

	plainRead := auratools.Definition{Name: "read_file", Version: auratools.Version}
	plainExec := auratools.Definition{Name: "exec", Version: auratools.Version, Effectful: true}
	optInTool := auratools.Definition{Name: "email_send", Version: auratools.Version, OptIn: true}
	mcpTool := auratools.Definition{Name: "mcp_docs_search", Version: auratools.Version, Server: "docs"}
	pluginTool := auratools.Definition{Name: "plugin_ext_run", Version: auratools.Version, Plugin: &auratools.PluginRef{ID: "ext"}}
	kbTool := auratools.Definition{Name: auratools.KBSearchToolName, Version: auratools.Version}
	opSearch := auratools.Definition{Name: auratools.OperationSearchToolName, Version: auratools.Version, OptIn: true, OwnerOptIn: true}
	opTool := auratools.Definition{Name: "aura_cron_list", Version: auratools.Version, Operation: "cron.list", OptIn: true, OwnerOptIn: true}

	t.Run("none policy denies every tool even if Tools slice is populated", func(t *testing.T) {
		t.Parallel()
		def := Definition{ID: "helper", ToolsPolicy: ToolsPolicyNone, Tools: []string{"exec", "read_file", "mcp_docs"}}
		if got := def.EffectiveToolsPolicy(); got != ToolsPolicyNone {
			t.Fatalf("EffectiveToolsPolicy = %q, want %q", got, ToolsPolicyNone)
		}
		if def.OffersPlainTool(principal.ClassOwner, "read_file") || def.OffersPlainTool(principal.ClassOwner, "exec") {
			t.Fatal("none policy offered a plain tool")
		}
		if def.AllowsTool(principal.ClassOwner, &plainRead) || def.AllowsTool(principal.ClassOwner, &plainExec) || def.AllowsTool(principal.ClassOwner, &mcpTool) {
			t.Fatal("none policy allowed a tool")
		}
		if allowed, ok := def.ListedTools(principal.ClassOwner); ok || len(allowed) != 0 {
			t.Fatalf("ListedTools = (%v, %t), want (nil, false)", allowed, ok)
		}
	})

	t.Run("empty listed policy denies every tool", func(t *testing.T) {
		t.Parallel()
		def := Definition{ID: "helper", ToolsPolicy: ToolsPolicyListed}
		if got := def.EffectiveToolsPolicy(); got != ToolsPolicyListed {
			t.Fatalf("EffectiveToolsPolicy = %q, want %q", got, ToolsPolicyListed)
		}
		if def.OffersPlainTool(principal.ClassOwner, "read_file") || def.AllowsTool(principal.ClassOwner, &plainRead) {
			t.Fatal("empty listed policy allowed read_file")
		}
		if allowed, ok := def.ListedTools(principal.ClassOwner); ok || len(allowed) != 0 {
			t.Fatalf("ListedTools = (%v, %t), want (nil, false)", allowed, ok)
		}
	})

	t.Run("all policy allows plain tools only", func(t *testing.T) {
		t.Parallel()
		def := Definition{ID: "helper", ToolsPolicy: ToolsPolicyAll}
		if !def.AllowsTool(principal.ClassOwner, &plainRead) || !def.AllowsTool(principal.ClassOwner, &plainExec) {
			t.Fatal("all policy should allow plain tools")
		}
		if def.AllowsTool(principal.ClassOwner, &optInTool) || def.AllowsTool(principal.ClassOwner, &mcpTool) || def.AllowsTool(principal.ClassOwner, &pluginTool) || def.AllowsTool(principal.ClassOwner, &kbTool) {
			t.Fatal("all policy must not allow opt-in, mcp, plugin, or unlisted knowledge tools")
		}
	})

	t.Run("access policy AllowsOwnerTool enforces tools_policy and operation search", func(t *testing.T) {
		t.Parallel()
		overrides := []Persona{
			{ID: "silent", Description: "d", Instructions: "i", ToolsPolicy: ToolsPolicyNone},
			{ID: "empty_listed", Description: "d", Instructions: "i", ToolsPolicy: ToolsPolicyListed, Tools: []string{}},
			{ID: "ops_user", Description: "d", Instructions: "i", ToolsPolicy: ToolsPolicyListed, Tools: []string{"read_file", auratools.OperationSearchToolName}},
			{ID: "plain_all", Description: "d", Instructions: "i", ToolsPolicy: ToolsPolicyAll},
		}
		known := append(slices.Clone(validTools), "aura_cron_list")
		catalog := append(slices.Clone(validToolCatalog), opTool)
		reg, err := Build(overrides, known, catalog, nil, "en")
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		access := NewAccessPolicy(reg, nil, nil)

		if allowed, knownPersona := access.AllowsOwnerTool("silent", &plainRead); !knownPersona || allowed {
			t.Fatalf("silent AllowsOwnerTool(read_file) = (%t, %t), want (false, true)", allowed, knownPersona)
		}
		if allowed, knownPersona := access.AllowsOwnerTool("empty_listed", &plainRead); !knownPersona || allowed {
			t.Fatalf("empty_listed AllowsOwnerTool(read_file) = (%t, %t), want (false, true)", allowed, knownPersona)
		}
		if allowed, knownPersona := access.AllowsOwnerTool("ops_user", &opSearch); !knownPersona || !allowed {
			t.Fatalf("ops_user AllowsOwnerTool(opSearch) = (%t, %t), want (true, true)", allowed, knownPersona)
		}
		if allowed, knownPersona := access.AllowsOwnerTool("ops_user", &opTool); !knownPersona || !allowed {
			t.Fatalf("ops_user AllowsOwnerTool(aura_cron_list) = (%t, %t), want (true, true)", allowed, knownPersona)
		}
		if allowed, knownPersona := access.AllowsOwnerTool("ops_user", &plainExec); !knownPersona || allowed {
			t.Fatalf("ops_user AllowsOwnerTool(exec) = (%t, %t), want (false, true)", allowed, knownPersona)
		}
		if allowed, knownPersona := access.AllowsOwnerTool("plain_all", &opTool); !knownPersona || allowed {
			t.Fatalf("plain_all AllowsOwnerTool(aura_cron_list) = (%t, %t), want (false, true)", allowed, knownPersona)
		}
		if allowed, knownPersona := access.AllowsOwnerTool("unknown_id", &plainRead); knownPersona || allowed {
			t.Fatalf("unknown_id AllowsOwnerTool(read_file) = (%t, %t), want (false, false)", allowed, knownPersona)
		}
	})
}

func TestBuildValidatesToolsPolicyAndCeilings(t *testing.T) {
	t.Parallel()

	t.Run("rejects invalid tools_policy", func(t *testing.T) {
		t.Parallel()
		_, err := Build([]Persona{{ID: "helper", Description: "d", Instructions: "i", ToolsPolicy: "everything"}}, validTools, validToolCatalog, nil, "en")
		if err == nil {
			t.Fatal("expected error for invalid tools_policy")
		}
	})

	t.Run("rejects none with non-empty tools", func(t *testing.T) {
		t.Parallel()
		_, err := Build([]Persona{{ID: "helper", Description: "d", Instructions: "i", ToolsPolicy: ToolsPolicyNone, Tools: []string{"read_file"}}}, validTools, validToolCatalog, nil, "en")
		if err == nil {
			t.Fatal("expected error for tools_policy=none with explicit tools")
		}
	})

	t.Run("rejects principal_tools when tools_policy is none or empty listed", func(t *testing.T) {
		t.Parallel()
		for _, policy := range []string{ToolsPolicyNone, ToolsPolicyListed} {
			_, err := Build([]Persona{{
				ID:             "helper",
				Description:    "d",
				Instructions:   "i",
				Audience:       AudienceTrusted,
				ToolsPolicy:    policy,
				PrincipalTools: []string{"read_file"},
			}}, validTools, validToolCatalog, nil, "en")
			if err == nil {
				t.Fatalf("policy %q allowed principal_tools without tools", policy)
			}
		}
	})
}
