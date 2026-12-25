package staff

import (
	"strings"

	"github.com/anggasct/aura/internal/platform/privacy"
)

const PrivateResultNotice = "Result kept on this computer. The owner can read it in Team."

func CanExposePrivateContent(callerIsOwnerSurface, callerLocalOnly bool) bool {
	return callerIsOwnerSurface || callerLocalOnly
}

func isAgentLocalOnly(resolver PrivacyResolver, agentID string) bool {
	if resolver == nil {
		return false
	}
	return resolver.EffectiveMode(strings.TrimSpace(agentID)) == privacy.ModeLocalOnly
}

func FixedErrorSentence(errorCode string) string {
	switch strings.TrimSpace(errorCode) {
	case "budget_exceeded":
		return "The task ran out of its token or cost budget."
	case "group_budget_exceeded":
		return "The team job reached its spending limit."
	case "tool_budget_exceeded":
		return "The task reached its tool call limit."
	case "deadline_exceeded":
		return "The task ran out of time."
	case "provider_rate_limited":
		return "The model provider rate limited this task."
	case "provider_error":
		return "The model provider returned an error."
	case "model_unavailable":
		return "The configured model is unavailable."
	case "tool_denied":
		return "A tool call was denied by policy."
	case "approval_denied":
		return "A tool approval was denied."
	case "cancelled":
		return "The task was cancelled."
	case "interrupted":
		return "The task was interrupted."
	case "spawn_failed":
		return "The task could not be started."
	default:
		return "The task failed."
	}
}
