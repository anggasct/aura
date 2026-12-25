package staff

import (
	"bytes"
	"log/slog"
	"strconv"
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
			Name:        "Domain Research Specialist " + strings.ToUpper(id),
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
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	prov := NewContextProvider(cfg, cat, logger)
	if prov.Required(&turn.TurnRequest{}) {
		t.Fatal("staff context provider must not be required")
	}

	req := &turn.TurnRequest{
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		AgentID:        "main",
	}
	blocks, err := prov.TurnContext(t.Context(), req)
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
	included := 0
	for _, sp := range many {
		if strings.Contains(blocks[0].Content, "- "+sp.ID+" (") {
			included++
		}
	}
	omitted := len(many) - included
	if omitted <= 0 {
		t.Fatalf("expected 20 long-named specialists to truncate within %d bytes, included=%d", maxContextBlockBytes, included)
	}
	wantOverflow := "+" + strconv.Itoa(omitted) + " more, see aura_staff_specialists"
	if !strings.Contains(blocks[0].Content, wantOverflow) {
		t.Fatalf("expected overflow hint %q in roster:\n%s", wantOverflow, blocks[0].Content)
	}
	if !strings.Contains(logBuf.String(), "staff specialist roster truncated") || !strings.Contains(logBuf.String(), "omitted="+strconv.Itoa(omitted)) {
		t.Fatalf("expected truncation warning log with omitted=%d, got: %s", omitted, logBuf.String())
	}
	blocksAgain, err := prov.TurnContext(t.Context(), req)
	if err != nil || len(blocksAgain) != 1 || blocksAgain[0].Content != blocks[0].Content {
		t.Fatalf("expected deterministic roster output across repeated calls")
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
	out, err := NewContextProvider(disabledCfg, cat, slog.New(slog.DiscardHandler)).TurnContext(t.Context(), req)
	if err != nil || len(out) != 0 {
		t.Fatalf("expected nil blocks when IncludeRosterInContext=false, got (%+v, %v)", out, err)
	}
}

func TestContextProviderEightSpecialistsIncludesAllIDs(t *testing.T) {
	t.Parallel()

	cfg := Default()
	cfg.Enabled = true
	cfg.IncludeRosterInContext = true

	eight := []SpecialistInfo{
		{ID: "cook", Name: "Cook", Description: "Plans weekly meals, recipes, grocery lists, and kitchen prep steps fast.", RoutingTags: []string{"food", "recipes"}, MemoryScope: "persona"},
		{ID: "engineer", Name: "Engineer", Description: "Builds, refactors, debugs, and tests code changes across repositories.", RoutingTags: []string{"code", "debug"}, MemoryScope: "persona"},
		{ID: "finance", Name: "Finance", Description: "Tracks budgets, recurring bills, tax checklists, and spending summaries.", RoutingTags: []string{"money", "budget"}, MemoryScope: "persona"},
		{ID: "researcher", Name: "Researcher", Description: "Gathers evidence, compares sources, and synthesizes structured findings.", RoutingTags: []string{"research", "web"}, MemoryScope: "persona"},
		{ID: "reviewer", Name: "Reviewer", Description: "Audits diffs, security boundaries, edge cases, and test completeness.", RoutingTags: []string{"review", "audit"}, MemoryScope: "persona"},
		{ID: "travel", Name: "Travel", Description: "Researches flights, hotels, itineraries, visas, and local transport tips.", RoutingTags: []string{"travel", "trips"}, MemoryScope: "persona"},
		{ID: "tutor", Name: "Tutor", Description: "Explains concepts step by step with exercises and clear feedback loops.", RoutingTags: []string{"learn", "study"}, MemoryScope: "persona"},
		{ID: "writer", Name: "Writer", Description: "Drafts, edits, and polishes clear articles, memos, and user messages.", RoutingTags: []string{"writing", "docs"}, MemoryScope: "persona"},
	}
	byID := make(map[string]SpecialistInfo, len(eight))
	for _, sp := range eight {
		byID[sp.ID] = sp
	}
	cat := &stubCatalog{
		specialists: map[string][]SpecialistInfo{"main": eight},
		byID:        byID,
	}
	var logBuf bytes.Buffer
	prov := NewContextProvider(cfg, cat, slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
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
	if len(blocks[0].Content) > maxContextBlockBytes {
		t.Fatalf("block length = %d exceeds %d", len(blocks[0].Content), maxContextBlockBytes)
	}
	for _, sp := range eight {
		wantPrefix := "- " + sp.ID + " (" + sp.Name + ")"
		if !strings.Contains(blocks[0].Content, wantPrefix) {
			t.Fatalf("missing specialist %q in roster:\n%s", wantPrefix, blocks[0].Content)
		}
	}
	if strings.Contains(blocks[0].Content, "more, see aura_staff_specialists") {
		t.Fatalf("did not expect overflow notice for 8 specialists:\n%s", blocks[0].Content)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("did not expect warning log when all 8 specialists fit, got: %s", logBuf.String())
	}
}
