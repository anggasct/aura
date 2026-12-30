package staff

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	contextOrderStaff    = 460
	maxContextBlockBytes = 4096
	maxRosterNameRunes   = 40
	maxRosterTextRunes   = 200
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
	const rulesFooter = "Rules: delegate multi-step or research tasks non-blocking (background: true) via aura_staff_delegate; steer active delegations with aura_staff_message; synthesize in one voice with attribution and surface failures; answer clarifications via aura_staff_answer (or ask_question first if unsure).\n[/trusted_specialist_roster]"
	const mainFooter = "[/trusted_specialist_roster]"
	footer := rulesFooter
	if coordinatorID == "main" {
		footer = mainFooter
	}

	contentBudget := maxContextBlockBytes - len(header) - len(footer)
	lines := make([]string, len(specialists))
	total := 0
	for i := range specialists {
		lines[i] = formatSpecialistRosterLine(&specialists[i])
		total += len(lines[i])
	}
	included := len(lines)
	overflowLine := ""
	if total > contentBudget {
		included = 0
		used := len(formatRosterOverflowLine(len(lines)))
		for _, line := range lines {
			if used+len(line) > contentBudget {
				break
			}
			used += len(line)
			included++
		}
		overflowLine = formatRosterOverflowLine(len(lines) - included)
		p.logger.WarnContext(ctx, "staff specialist roster truncated",
			"component", "staff",
			"coordinator_id", coordinatorID,
			"total", len(specialists),
			"included", included,
			"omitted", len(lines)-included,
		)
	}
	return []turn.ContextBlock{{
		Order:   contextOrderStaff,
		Content: buildRosterBlock(header, lines[:included], overflowLine, footer),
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

func formatSpecialistRosterLine(sp *SpecialistInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- %s (%s)", sp.ID, rosterText(sp.Name, maxRosterNameRunes))
	if len(sp.RoutingTags) > 0 {
		fmt.Fprintf(&b, " tags=[%s]", strings.Join(sp.RoutingTags, ","))
	}
	if text := rosterText(cmp.Or(strings.TrimSpace(sp.UseWhen), sp.Description), maxRosterTextRunes); text != "" {
		fmt.Fprintf(&b, ": %s", text)
	}
	b.WriteByte('\n')
	return b.String()
}

// rosterText keeps owner-written text on its line and unable to open or close a
// context block.
func rosterText(text string, limit int) string {
	text = turn.NeutralizeUntrustedMarkers(truncateRunes(text, limit))
	return strings.NewReplacer("[", "(", "]", ")").Replace(text)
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
