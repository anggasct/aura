package coding

import (
	"context"
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const contextOrderCoding = 350

func (m *Module) Required(_ *turn.TurnRequest) bool {
	return false
}

func (m *Module) TurnContext(_ context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if m == nil || req == nil || !m.cfg.HasRepos() || m.personas == nil {
		return nil, nil
	}
	if req.PrincipalClass != principal.ClassOwner || req.AgentID == "" {
		return nil, nil
	}
	def, ok := m.personas.Lookup(req.AgentID)
	if !ok || def.Audience != auraagent.AudienceOwner || len(def.Repos) == 0 {
		return nil, nil
	}
	var b strings.Builder
	b.WriteString("Mapped read-only repositories available to this persona (address by alias only):")
	count := 0
	for _, alias := range def.Repos {
		repo, found := m.cfg.Repo(alias)
		if !found {
			continue
		}
		count++
		b.WriteString("\n- ")
		b.WriteString(repo.Alias)
		if repo.Description != "" {
			b.WriteString(": ")
			b.WriteString(repo.Description)
		}
	}
	if count == 0 {
		return nil, nil
	}
	return []turn.ContextBlock{{
		Order:     contextOrderCoding,
		Placement: turn.ContextPlacementEphemeral,
		Content:   b.String(),
	}}, nil
}
