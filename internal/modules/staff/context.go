package staff

import (
	"context"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	contextOrderStaff    = 460
	maxContextBlockBytes = 1200
)

type ContextProvider struct {
	cfg     *Config
	catalog SpecialistCatalog
}

func NewContextProvider(cfg *Config, catalog SpecialistCatalog) *ContextProvider {
	return &ContextProvider{
		cfg:     cfg,
		catalog: catalog,
	}
}

func (p *ContextProvider) TurnContext(_ context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if p == nil {
		return nil, Errorf(ErrorCodeUnavailable, "staff context provider is unavailable")
	}
	if p.cfg == nil || !p.cfg.Enabled || !p.cfg.IncludeRosterInContext || p.catalog == nil {
		return nil, nil
	}
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return nil, nil
	}
	if req.Origin == turn.OriginChild || req.Origin == turn.OriginWorkflow {
		return nil, nil
	}
	coordinatorID := strings.TrimSpace(req.AgentID)
	if coordinatorID == "" {
		coordinatorID = "main"
	}
	specialists := p.catalog.SpecialistsFor(coordinatorID)
	if len(specialists) == 0 {
		return nil, nil
	}

	const header = "[trusted_specialist_roster]\nAvailable specialists you can delegate to via aura_staff_delegate:\n"
	const footer = "Rules: keep multi-step and research delegations non-blocking (background: true, default) with aura_staff_delegate, tell the owner briefly what was dispatched, and synthesize cleanly when the completion wakeup arrives; synthesize in one voice with attribution; surface specialist disagreements and failed/timed-out pieces explicitly; answer clarifications with aura_staff_answer (or ask_question first if unsure).\n[/trusted_specialist_roster]"

	var body strings.Builder
	body.WriteString(header)
	budget := maxContextBlockBytes - len(footer)
	added := 0
	for i := range specialists {
		sp := &specialists[i]
		line := formatSpecialistRosterLine(sp)
		if body.Len()+len(line) > budget {
			break
		}
		body.WriteString(line)
		added++
	}
	if added == 0 {
		return nil, nil
	}
	body.WriteString(footer)
	return []turn.ContextBlock{{
		Order:   contextOrderStaff,
		Content: body.String(),
	}}, nil
}

func (*ContextProvider) Required(*turn.TurnRequest) bool {
	return false
}

func formatSpecialistRosterLine(sp *SpecialistInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- %s (%s)", sp.ID, truncateRunes(sp.Name, 40))
	if len(sp.RoutingTags) > 0 {
		fmt.Fprintf(&b, " tags=[%s]", strings.Join(sp.RoutingTags, ","))
	}
	if sp.MemoryScope != "" {
		fmt.Fprintf(&b, " memory=%s", sp.MemoryScope)
	}
	if desc := strings.TrimSpace(sp.Description); desc != "" {
		fmt.Fprintf(&b, ": %s", truncateRunes(desc, 80))
	}
	b.WriteByte('\n')
	return b.String()
}

func truncateRunes(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	if limit <= 3 {
		return string(runes[:limit])
	}
	return string(runes[:limit-3]) + "..."
}
