package codemode

import (
	"context"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

type Broker interface {
	Definition(name, version string) (tools.Definition, bool)
	Definitions() []tools.Definition
	Execute(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error)
}

type ToolResolver interface {
	AllowsTool(agentID string, class principal.Class, def *tools.Definition) bool
	AllowsReadOperation(agentID string, toolName string) bool
}

type PythonResolver interface {
	ResolvePython() (binary string, extraReadOnlyPaths []string, err error)
}

type Observer interface {
	RecordRun(outcome string, tainted bool, durationSec float64, calls int)
	RecordInnerCall(outcome string)
}

func isPhase1Eligible(def *tools.Definition) error {
	if def == nil {
		return Errorf(ErrorCodeToolNotFound, "tool definition not found")
	}
	if def.Name == ToolName {
		return Errorf(ErrorCodeRecursionDenied, "recursive code_mode_run calls are not permitted")
	}
	if def.Orchestration || def.Name == tools.OperationSearchToolName || def.Channel != "" {
		return Errorf(ErrorCodeToolNotAllowed, "tool is not permitted in code_mode_run")
	}
	if def.Effectful || def.StateChanging || def.RequiresApproval || def.NoStandingGrant || def.FreshApproval {
		return Errorf(ErrorCodeToolNotAllowed, "tool requires approval or mutates state and is not permitted in code_mode_run")
	}
	if def.Operation != "" && def.Risk != tools.RiskRead {
		return Errorf(ErrorCodeToolNotAllowed, "non-read operation tool is not permitted in code_mode_run")
	}
	return nil
}

func hasHostCapabilities(enabled, required []string) bool {
	for _, name := range required {
		if !slices.Contains(enabled, name) {
			return false
		}
	}
	return true
}

func checkInnerToolEligibility(def *tools.Definition, agentID string, class principal.Class, caps []string, resolver ToolResolver) error {
	if err := isPhase1Eligible(def); err != nil {
		return err
	}
	if !hasHostCapabilities(caps, def.RequiredCapabilities) {
		return Errorf(ErrorCodeToolNotAllowed, "tool host capability is unavailable")
	}
	if resolver == nil {
		return Errorf(ErrorCodeToolNotAllowed, "tool resolver is unavailable")
	}
	if def.Operation != "" {
		if !resolver.AllowsReadOperation(agentID, def.Name) {
			return Errorf(ErrorCodeToolNotAllowed, "operation tool is not allowed for this persona")
		}
		return nil
	}
	if !resolver.AllowsTool(agentID, class, def) {
		return Errorf(ErrorCodeToolNotAllowed, "tool is not allowed for this persona")
	}
	return nil
}

func eligibleTools(broker Broker, agentID string, class principal.Class, caps []string, resolver ToolResolver) []toolSummary {
	if broker == nil {
		return []toolSummary{}
	}
	defs := broker.Definitions()
	out := make([]toolSummary, 0, len(defs))
	for i := range defs {
		def := &defs[i]
		if checkInnerToolEligibility(def, agentID, class, caps, resolver) != nil {
			continue
		}
		out = append(out, toolSummary{
			Name:        def.Name,
			Description: def.Description,
			Schema:      def.Schema,
		})
	}
	slices.SortFunc(out, func(a, b toolSummary) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}
