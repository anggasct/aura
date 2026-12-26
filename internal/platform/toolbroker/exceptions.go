package toolbroker

import (
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/tools"
)

type ExceptionEffect string

const (
	ExceptionEffectNone      ExceptionEffect = ""
	ExceptionEffectAlwaysAsk ExceptionEffect = "always_ask"
	ExceptionEffectNever     ExceptionEffect = "never"
)

type ExceptionDecision struct {
	Effect ExceptionEffect
	Group  tools.SafetyGroup
	AppID  string
}

type ExceptionEvaluator interface {
	EvaluateException(ctx context.Context, ownerID string, group tools.SafetyGroup, appID string) (ExceptionDecision, error)
}

func exceptionAppID(def *tools.Definition) string {
	if def == nil {
		return ""
	}
	if def.Plugin != nil && strings.TrimSpace(def.Plugin.ID) != "" {
		return strings.TrimSpace(def.Plugin.ID)
	}
	if strings.TrimSpace(def.Server) != "" {
		return strings.TrimSpace(def.Server)
	}
	return ""
}

func isPersonaLifecycleMutation(operationID string) bool {
	switch strings.TrimSpace(operationID) {
	case "personas.keep", "personas.disable", "personas.remove":
		return true
	default:
		return false
	}
}

func isSafetySettingsMutation(operationID string) bool {
	op := strings.TrimSpace(operationID)
	return strings.HasPrefix(op, "security.") || strings.HasPrefix(op, "safety.")
}
