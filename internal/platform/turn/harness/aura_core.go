package harness

import (
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const auraStaffDelegateToolName = "aura_staff_delegate"

func auraCoreApplies(definition *auraagent.Definition, req *turn.TurnRequest) bool {
	if definition == nil || req == nil || req.WebOnly {
		return false
	}
	if strings.TrimSpace(definition.ID) != auraagent.DefaultID {
		return false
	}
	if definition.Audience != auraagent.AudienceOwner || req.PrincipalClass != principal.ClassOwner {
		return false
	}
	origin := req.Origin
	if origin == "" || origin == turn.OriginChild || origin == turn.OriginWorkflow || origin == turn.OriginProactive || origin == turn.OriginSelfImprove {
		return false
	}
	if origin == turn.OriginWebhook || origin.OnChannel(string(turn.OriginWebhook)) {
		return false
	}
	return true
}

func renderAuraCore(name string, includeCoordination bool) string {
	return auraagent.CoreRules(name, includeCoordination)
}
