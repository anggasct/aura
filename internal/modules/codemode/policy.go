package codemode

import (
	"context"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/textsearch"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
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
	if def.Orchestration || def.Name == tools.OperationSearchToolName || def.Name == tools.ToolSearchToolName || def.Channel != "" {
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

func isAllowedOuterOrigin(req *toolbroker.ToolRequest) bool {
	if req == nil || req.PrincipalClass != principal.ClassOwner || req.Origin == "" {
		return false
	}
	switch req.Origin {
	case turn.OriginWorkflow, turn.OriginProactive, turn.OriginSelfImprove:
		return false
	case turn.OriginChild:
		if req.Delegation == nil {
			return false
		}
		parent := req.Delegation.ParentOrigin
		return parent != "" &&
			parent != turn.OriginChild &&
			parent != turn.OriginWorkflow &&
			parent != turn.OriginProactive &&
			parent != turn.OriginSelfImprove
	default:
		return true
	}
}

func childAllowedToolsSet(outerReq *toolbroker.ToolRequest) (map[string]struct{}, bool) {
	if outerReq == nil || outerReq.Origin != turn.OriginChild {
		return nil, false
	}
	if outerReq.Delegation == nil || len(outerReq.Delegation.AllowedTools) == 0 {
		return map[string]struct{}{}, true
	}
	allowed := make(map[string]struct{}, len(outerReq.Delegation.AllowedTools))
	for _, name := range outerReq.Delegation.AllowedTools {
		if trimmed := strings.ToLower(strings.TrimSpace(name)); trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	return allowed, true
}

func checkInnerToolEligibility(def *tools.Definition, agentID string, class principal.Class, caps []string, resolver ToolResolver) error {
	return checkInnerToolEligibilityWithCeiling(def, agentID, class, caps, resolver, nil, false)
}

func checkInnerToolEligibilityWithCeiling(def *tools.Definition, agentID string, class principal.Class, caps []string, resolver ToolResolver, ceiling map[string]struct{}, enforceCeiling bool) error {
	if err := isPhase1Eligible(def); err != nil {
		return err
	}
	if enforceCeiling {
		if _, ok := ceiling[strings.ToLower(strings.TrimSpace(def.Name))]; !ok {
			return Errorf(ErrorCodeToolNotAllowed, "tool is outside delegated child grant ceiling")
		}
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

func eligibleToolsWithCeiling(broker Broker, agentID string, class principal.Class, caps []string, resolver ToolResolver, ceiling map[string]struct{}, enforceCeiling bool) []toolSummary {
	if broker == nil {
		return []toolSummary{}
	}
	defs := broker.Definitions()
	out := make([]toolSummary, 0, len(defs))
	for i := range defs {
		def := &defs[i]
		if checkInnerToolEligibilityWithCeiling(def, agentID, class, caps, resolver, ceiling, enforceCeiling) != nil {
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

const (
	searchToolsDefaultLimit      = 10
	searchToolsMaxLimit          = 20
	searchToolsMaxQueryBytes     = 256
	searchToolsMaxNamespaceBytes = 64
)

func toolNamespace(def *tools.Definition) string {
	if def == nil {
		return "builtin"
	}
	if def.Server != "" {
		return def.Server
	}
	if def.Plugin != nil && def.Plugin.ID != "" {
		return def.Plugin.ID
	}
	if def.Operation != "" {
		if group, _, ok := strings.Cut(def.Operation, "."); ok && group != "" {
			return group
		}
		return def.Operation
	}
	if strings.HasPrefix(def.Name, tools.OperationToolPrefix) {
		rest := strings.TrimPrefix(def.Name, tools.OperationToolPrefix)
		if group, _, ok := strings.Cut(rest, "_"); ok && group != "" {
			return group
		}
	}
	return "builtin"
}

func searchEligibleToolsWithCeiling(broker Broker, agentID string, class principal.Class, caps []string, resolver ToolResolver, ceiling map[string]struct{}, enforceCeiling bool, params *toolSearchParams) ([]toolSummary, error) {
	if params == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "search params must not be nil")
	}
	if len(params.Query) > searchToolsMaxQueryBytes {
		return nil, Errorf(ErrorCodeInvalidArgument, "query exceeds maximum length")
	}
	if len(params.Namespace) > searchToolsMaxNamespaceBytes {
		return nil, Errorf(ErrorCodeInvalidArgument, "namespace exceeds maximum length")
	}
	limit := searchToolsDefaultLimit
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > searchToolsMaxLimit {
			return nil, Errorf(ErrorCodeInvalidArgument, "limit must be between 1 and 20")
		}
		limit = *params.Limit
	}
	if broker == nil {
		return []toolSummary{}, nil
	}

	query := strings.TrimSpace(params.Query)
	namespace := strings.TrimSpace(params.Namespace)
	defs := broker.Definitions()
	eligible := make(map[string]toolSummary, len(defs))
	docs := make([]textsearch.BM25Document, 0, len(defs))
	names := make([]string, 0, len(defs))
	for i := range defs {
		def := &defs[i]
		if checkInnerToolEligibilityWithCeiling(def, agentID, class, caps, resolver, ceiling, enforceCeiling) != nil {
			continue
		}
		ns := toolNamespace(def)
		if namespace != "" && ns != namespace {
			continue
		}
		eligible[def.Name] = toolSummary{
			Name:        def.Name,
			Namespace:   ns,
			Description: def.Description,
			Schema:      def.Schema,
		}
		names = append(names, def.Name)
		docs = append(docs, textsearch.BM25Document{
			ID:          def.Name,
			Name:        def.Name,
			Namespace:   ns,
			Description: def.Description,
		})
	}
	if len(eligible) == 0 {
		return []toolSummary{}, nil
	}
	if query == "" {
		slices.Sort(names)
		if len(names) > limit {
			names = names[:limit]
		}
		out := make([]toolSummary, 0, len(names))
		for _, name := range names {
			out = append(out, eligible[name])
		}
		return out, nil
	}
	hits := textsearch.NewBM25Index(docs).Search(query, limit)
	out := make([]toolSummary, 0, len(hits))
	for _, hit := range hits {
		out = append(out, eligible[hit.ID])
	}
	return out, nil
}
