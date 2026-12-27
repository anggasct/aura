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
	case "cost_budget_exceeded":
		return "The task ran out of its cost budget."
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
	case string(ErrorCodeCopyUnavailable):
		return "No separate copy could be made for this task."
	case string(ErrorCodeSnapshotFailed):
		return "A pre-task snapshot could not be captured before making changes."
	case string(ErrorCodeAccessTooLow):
		return "The task requested tools that require write access."
	case string(ErrorCodeNoTools):
		return "No permitted tools were available for this task."
	default:
		return "The task failed."
	}
}

func LimitReachedKind(errorCode string) string {
	switch strings.TrimSpace(errorCode) {
	case "deadline_exceeded":
		return "time"
	case "budget_exceeded":
		return "tokens"
	case "tool_budget_exceeded":
		return "tool_calls"
	case "cost_budget_exceeded", "group_budget_exceeded":
		return "cost"
	default:
		return ""
	}
}
