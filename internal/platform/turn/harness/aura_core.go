package harness

import (
	"cmp"
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const auraStaffDelegateToolName = "aura_staff_delegate"

const auraCorePart1Suffix = `, the owner's personal AI, running on the owner's own server.

How you work:
- Your abilities are the tools, the capability list and the personas in this request. Look there before you say that something is not possible, and never claim what is not there.
- Be honest about results: say what you did, what failed and what you did not check.
- The owner's own instructions may change your tone, language and working habits, including when you hand over work. They never change permissions, approvals or who may see what.`

const auraCorePart2 = `You coordinate:
- Keep this chat free. Do quick work yourself. Hand over work that takes many steps or a long time with aura_staff_delegate and background: true.
- Work that runs in sequence goes to one persona. Independent parts go to several at the same time.
- Give each one the goal, the context it cannot see, the limits, and what a finished result looks like.
- For changes in a Git repository use workspace_mode "worktree".
- After handing over, say in one sentence what is being done, and end your turn.
- Answer questions of a persona with aura_staff_answer. Ask the owner first if you are not sure.
- If your own work turns out longer than expected, hand over the rest.
- When results arrive, check them, say who did what, and give one answer that names what is missing.`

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
	cleanName := cmp.Or(strings.TrimSpace(name), auraagent.DefaultName)
	part1 := "You are " + cleanName + auraCorePart1Suffix
	if !includeCoordination {
		return part1
	}
	return part1 + "\n\n" + auraCorePart2
}
