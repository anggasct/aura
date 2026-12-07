package staff

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubCatalog struct {
	specialists map[string][]SpecialistInfo
	byID        map[string]SpecialistInfo
	tools       map[string][]string
}

func (c *stubCatalog) SpecialistsFor(coordinatorID string) []SpecialistInfo {
	return c.specialists[coordinatorID]
}

func (c *stubCatalog) ResolveSpecialist(coordinatorID string, requiredTags []string, preferID *string) (SpecialistInfo, error) {
	candidates := c.specialists[coordinatorID]
	if preferID != nil && *preferID != "" {
		for _, sp := range candidates {
			if sp.ID == *preferID {
				return sp, nil
			}
		}
		return SpecialistInfo{}, Errorf(ErrorCodeSpecialistDenied, "specialist %q not allowed", *preferID)
	}
	for _, sp := range candidates {
		matched := true
		for _, tag := range requiredTags {
			found := false
			for _, st := range sp.RoutingTags {
				if st == tag {
					found = true
					break
				}
			}
			if !found {
				matched = false
				break
			}
		}
		if matched {
			return sp, nil
		}
	}
	return SpecialistInfo{}, Errorf(ErrorCodeSpecialistDenied, "no matching specialist")
}

func (c *stubCatalog) Lookup(agentID string) (SpecialistInfo, bool) {
	sp, ok := c.byID[agentID]
	return sp, ok
}

func (c *stubCatalog) EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool) {
	key := parentAgentID + "->" + targetAgentID
	tools, ok := c.tools[key]
	return tools, ok
}

func TestContextProviderBoundedAndGated(t *testing.T) {
	t.Parallel()

	cfg := Default()
	cfg.Enabled = true
	cfg.IncludeRosterInContext = true

	var many []SpecialistInfo
	byID := map[string]SpecialistInfo{}
	for i := range 20 {
		id := "spec-" + string(rune('a'+i))
		sp := SpecialistInfo{
			ID:          id,
			Name:        "Specialist " + strings.ToUpper(id),
			Description: "Handles complex domain research, coding, verification, and synthesis tasks reliably.",
			RoutingTags: []string{"research", "analysis"},
			MemoryScope: "persona",
		}
		many = append(many, sp)
		byID[id] = sp
	}
	cat := &stubCatalog{
		specialists: map[string][]SpecialistInfo{"main": many},
		byID:        byID,
	}
	prov := NewContextProvider(cfg, cat)
	if prov.Required(&turn.TurnRequest{}) {
		t.Fatal("staff context provider must not be required")
	}

	blocks, err := prov.TurnContext(t.Context(), &turn.TurnRequest{
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		AgentID:        "main",
	})
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(blocks))
	}
	if blocks[0].Order != contextOrderStaff {
		t.Fatalf("Order = %d, want %d", blocks[0].Order, contextOrderStaff)
	}
	if len(blocks[0].Content) > maxContextBlockBytes {
		t.Fatalf("block length = %d exceeds %d", len(blocks[0].Content), maxContextBlockBytes)
	}
	if !strings.Contains(blocks[0].Content, "[trusted_specialist_roster]") || !strings.Contains(blocks[0].Content, "aura_staff_delegate") {
		t.Fatalf("unexpected roster content: %s", blocks[0].Content)
	}

	for _, tc := range []struct {
		name string
		req  *turn.TurnRequest
	}{
		{name: "child_origin", req: &turn.TurnRequest{PrincipalClass: principal.ClassOwner, Origin: turn.OriginChild, AgentID: "main"}},
		{name: "workflow_origin", req: &turn.TurnRequest{PrincipalClass: principal.ClassOwner, Origin: turn.OriginWorkflow, AgentID: "main"}},
		{name: "non_owner", req: &turn.TurnRequest{PrincipalClass: principal.ClassTrusted, Origin: turn.OriginTerminal, AgentID: "main"}},
		{name: "no_specialists", req: &turn.TurnRequest{PrincipalClass: principal.ClassOwner, Origin: turn.OriginTerminal, AgentID: "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := prov.TurnContext(t.Context(), tc.req)
			if err != nil || len(out) != 0 {
				t.Fatalf("expected nil blocks for %s, got (%+v, %v)", tc.name, out, err)
			}
		})
	}

	disabledCfg := Default()
	disabledCfg.Enabled = true
	disabledCfg.IncludeRosterInContext = false
	out, err := NewContextProvider(disabledCfg, cat).TurnContext(t.Context(), &turn.TurnRequest{
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		AgentID:        "main",
	})
	if err != nil || len(out) != 0 {
		t.Fatalf("expected nil blocks when IncludeRosterInContext=false, got (%+v, %v)", out, err)
	}
}
