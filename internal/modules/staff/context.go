package staff

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	contextOrderStaff    = 460
	maxContextBlockBytes = 1200
)

type rosterFormatTier int

const (
	rosterTierFull rosterFormatTier = iota
	rosterTierShortDesc
	rosterTierTagsOnly
	rosterTierMinimal
)

type ContextProvider struct {
	cfg     *Config
	catalog SpecialistCatalog
	logger  *slog.Logger
}

func NewContextProvider(cfg *Config, catalog SpecialistCatalog, logger *slog.Logger) *ContextProvider {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &ContextProvider{
		cfg:     cfg,
		catalog: catalog,
		logger:  logger,
	}
}

func (p *ContextProvider) TurnContext(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if p == nil {
		return nil, Errorf(ErrorCodeUnavailable, "staff context provider is unavailable")
	}
	if p.cfg == nil || !p.cfg.Enabled || !p.cfg.IncludeRosterInContext || p.catalog == nil {
		return nil, nil
	}
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return nil, nil
	}
	if req.Origin == turn.OriginChild || req.Origin == turn.OriginWorkflow || req.Origin == turn.OriginProactive || req.Origin == turn.OriginSelfImprove {
		return nil, nil
	}
	if req.ToolRestriction != nil && len(req.ToolRestriction.Allowed) == 0 {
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

	const header = "[trusted_specialist_roster]\nAvailable personas you can delegate to via aura_staff_delegate:\n"
	const rulesFooter = "Rules: delegate multi-step or research tasks non-blocking (background: true) via aura_staff_delegate (use workspace_mode=\"worktree\" for isolated code edits); steer active delegations with aura_staff_message; synthesize in one voice with attribution and surface failures; answer clarifications via aura_staff_answer (or ask_question first if unsure).\n[/trusted_specialist_roster]"
	const mainFooter = "[/trusted_specialist_roster]"
	footer := rulesFooter
	if coordinatorID == "main" {
		footer = mainFooter
	}

	contentBudget := maxContextBlockBytes - len(header) - len(footer)
	if contentBudget <= 0 {
		return nil, nil
	}

	tiers := [...]rosterFormatTier{
		rosterTierFull,
		rosterTierShortDesc,
		rosterTierTagsOnly,
		rosterTierMinimal,
	}
	var minimalLines []string
	for _, tier := range tiers {
		lines := make([]string, len(specialists))
		total := 0
		for i := range specialists {
			line := formatSpecialistRosterLine(&specialists[i], tier)
			lines[i] = line
			total += len(line)
		}
		if total <= contentBudget {
			return []turn.ContextBlock{{
				Order:   contextOrderStaff,
				Content: buildRosterBlock(header, lines, "", footer),
			}}, nil
		}
		if tier == rosterTierMinimal {
			minimalLines = lines
		}
	}

	included := 0
	used := 0
	for i, line := range minimalLines {
		remaining := len(minimalLines) - (i + 1)
		overflowBytes := 0
		if remaining > 0 {
			overflowBytes = len(formatRosterOverflowLine(remaining))
		}
		if used+len(line)+overflowBytes > contentBudget {
			break
		}
		used += len(line)
		included++
	}
	if included == 0 {
		return nil, nil
	}
	omitted := len(minimalLines) - included
	overflowLine := ""
	if omitted > 0 {
		overflowLine = formatRosterOverflowLine(omitted)
		p.logger.WarnContext(ctx, "staff specialist roster truncated",
			"component", "staff",
			"coordinator_id", coordinatorID,
			"total", len(specialists),
			"included", included,
			"omitted", omitted,
		)
	}
	return []turn.ContextBlock{{
		Order:   contextOrderStaff,
		Content: buildRosterBlock(header, minimalLines[:included], overflowLine, footer),
	}}, nil
}

func (*ContextProvider) Required(*turn.TurnRequest) bool {
	return false
}

func buildRosterBlock(header string, lines []string, overflowLine, footer string) string {
	var b strings.Builder
	b.WriteString(header)
	for _, line := range lines {
		b.WriteString(line)
	}
	if overflowLine != "" {
		b.WriteString(overflowLine)
	}
	b.WriteString(footer)
	return b.String()
}

func formatRosterOverflowLine(omitted int) string {
	return fmt.Sprintf("+%d more, see aura_staff_specialists\n", omitted)
}

func formatSpecialistRosterLine(sp *SpecialistInfo, tier rosterFormatTier) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- %s (%s)", sp.ID, truncateRunes(sp.Name, 40))
	if tier <= rosterTierTagsOnly && len(sp.RoutingTags) > 0 {
		fmt.Fprintf(&b, " tags=[%s]", strings.Join(sp.RoutingTags, ","))
	}
	if tier == rosterTierFull && sp.MemoryScope != "" {
		fmt.Fprintf(&b, " memory=%s", sp.MemoryScope)
	}
	if tier <= rosterTierShortDesc {
		if desc := strings.TrimSpace(sp.Description); desc != "" {
			limit := 80
			if tier == rosterTierShortDesc {
				limit = 32
			}
			fmt.Fprintf(&b, ": %s", truncateRunes(desc, limit))
		}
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
