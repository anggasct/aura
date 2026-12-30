package profile

import (
	"context"
	"slices"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func (m *Module) TurnContext(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if m == nil || m.service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile module is not initialized")
	}
	if req == nil || req.PrincipalClass != principal.ClassOwner || req.AgentID == auraagent.GeneralID {
		return nil, nil
	}
	var allowedAgents []string
	if m.scopes != nil {
		agents, ok := m.scopes.RecallScope(normalizeAgentID(req.AgentID))
		if !ok || len(agents) == 0 {
			return nil, nil
		}
		allowedAgents = agents
	}
	now := time.Now().UTC()
	part, err := m.service.Retrieve(ctx, &RetrieveQuery{
		OwnerID:       principal.OwnerID,
		AllowedAgents: allowedAgents,
		MaxFacts:      m.maxFacts,
		MaxTokens:     m.maxTokens,
		VerifiedOnly:  true,
		StatedKeys:    m.stated,
	}, now)
	if err != nil {
		return nil, err
	}
	var aboutBody string
	if m.store != nil {
		if about, found, aErr := m.store.GetOwnerAbout(ctx, principal.OwnerID); aErr == nil && found {
			trimmed := strings.TrimSpace(about.Body)
			if trimmed != "" && (m.service.scanner == nil || !m.service.scanner.Contains(trimmed)) {
				aboutBody = trimmed
			}
		}
	}
	block := strings.TrimSpace(part.Render())
	if aboutBody != "" {
		aboutSection := "[owner_about]\n" + aboutBody + "\n[/owner_about]"
		if block == "" {
			block = aboutSection
		} else {
			block = aboutSection + "\n\n" + block
		}
	}
	if block == "" {
		return nil, nil
	}
	var usedIDs []string
	if len(part.Facts) > 0 {
		usedIDs = make([]string, 0, len(part.Facts))
		for i := range part.Facts {
			usedIDs = append(usedIDs, part.Facts[i].ID)
		}
		if m.store != nil {
			_ = m.store.TouchFactsLastUsed(ctx, usedIDs, now)
		}
	}
	var used *turn.ContextUsed
	if len(usedIDs) > 0 {
		used = &turn.ContextUsed{ProfileFactIDs: usedIDs}
	}
	return []turn.ContextBlock{{
		Order:   turn.ContextOrderProfile,
		Content: block,
		Used:    used,
	}}, nil
}

func (*Module) Required(*turn.TurnRequest) bool {
	return false
}

func StatedOwnerKeys(owner *principal.Owner) []string {
	if owner == nil {
		return nil
	}
	var keys []string
	for key, value := range map[string]string{"name": owner.Name, "language": owner.Language, "timezone": owner.Timezone} {
		if strings.TrimSpace(value) != "" {
			keys = append(keys, key)
		}
	}
	for key, value := range owner.Preferences {
		if strings.TrimSpace(key) != "" && strings.TrimSpace(value) != "" {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}
