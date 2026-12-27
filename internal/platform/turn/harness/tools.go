package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type BuiltinToolDefinition struct {
	Name                 string
	Version              string
	Channel              string
	Server               string
	Plugin               string
	Description          string
	Schema               json.RawMessage
	RequiredCapabilities []string
	OptIn                bool
	OwnerOptIn           bool
	Orchestration        bool
	Operation            string
	Risk                 auratools.Risk
	Effectful            bool
	RequiresApproval     bool
	ExternalSink         bool
	HasSinkRelief        bool
	StateChanging        bool
	OutputCanTaint       bool
	LinkArgument         string
	QueryArgument        string
	QueryMaxBytes        int
	Deferred             bool
	SearchTags           []string
}

type BuiltinToolRequest struct {
	RequestID         string
	TurnID            string
	SessionID         string
	PrincipalID       string
	PrincipalClass    principal.Class
	AgentID           string
	BotVersionID      string
	ToolName          string
	ToolVersion       string
	Arguments         json.RawMessage
	Capabilities      []string
	Trust             string
	Deadline          time.Time
	IdempotencyKey    string
	EventInvocation   string
	EventBranch       string
	EventAuthor       string
	Knowledge         []string
	Tainted           bool
	TaintSource       string
	TaintMark         turn.TaintMark
	LinkProvenance    auratools.LinkProvenance
	ResultBatch       *auratools.ResultBatch
	FetchCount        int
	QueryCount        int
	TrustGrantOrdinal int
	SessionRecord     json.RawMessage
	Unattended        bool
	WebOnlyRelief     bool
	Origin            turn.Origin
	ReplyContext      json.RawMessage
	WakeupDepth       int
	TurnBudget        turn.Budget
	Delegation        *turn.DelegationContext
	ExecutionTarget   *turn.ExecutionTarget

	ContentTaintTracked bool
	VisionSupported     bool
	ForceApprovalReason string
	PreCallText         string
	ReadModeExfilGuard  bool
}

type BuiltinToolResult struct {
	Output           json.RawMessage
	ImageRefs        []json.RawMessage
	Untrusted        bool
	WorkspaceTainted bool
	SourceURL        string
}

type BuiltinToolExecutor interface {
	Definitions() []BuiltinToolDefinition
	Execute(context.Context, *BuiltinToolRequest) (BuiltinToolResult, error)
}

type turnIDContextKey struct{}

func withTurnID(ctx context.Context, turnID string) context.Context {
	return context.WithValue(ctx, turnIDContextKey{}, turnID)
}

func turnIDFromContext(ctx context.Context) string {
	turnID, _ := ctx.Value(turnIDContextKey{}).(string)
	return turnID
}

type turnAccessContextKey struct{}

type turnAccess struct {
	principalID          string
	class                principal.Class
	agentID              string
	botVersionID         string
	knowledge            []string
	origin               turn.Origin
	replyContext         json.RawMessage
	wakeupDepth          int
	unattended           bool
	webOnlyRelief        bool
	contentTaintTracked  bool
	visionSupported      bool
	budgetPool           string
	budgetScopeKey       string
	budgetScopeCapMicros int64
	turnBudget           turn.Budget
	delegation           *turn.DelegationContext
	executionTarget      *turn.ExecutionTarget
	restriction          *turn.ToolRestriction
}

func (x *Executor) withTurnAccess(ctx context.Context, req *turn.TurnRequest, agentID string) context.Context {
	knowledge := slices.Clone(req.Knowledge)
	if req.WebOnly {
		knowledge = nil
	}
	execTarget := req.ExecutionTarget.Clone()
	if execTarget == nil && req.Delegation != nil && req.Delegation.ExecutionTarget != nil {
		execTarget = req.Delegation.ExecutionTarget.Clone()
	}
	access := turnAccess{
		principalID:          req.PrincipalID,
		class:                req.PrincipalClass,
		agentID:              agentID,
		botVersionID:         req.BotVersionID,
		knowledge:            knowledge,
		origin:               req.Origin,
		replyContext:         slices.Clone(req.ReplyContext),
		wakeupDepth:          req.WakeupDepth,
		unattended:           x.turnKind(req.Origin) == operation.TurnUnattended,
		webOnlyRelief:        req.WebOnly && req.JobTaint == "",
		contentTaintTracked:  true,
		budgetPool:           req.BudgetPool,
		budgetScopeKey:       req.BudgetScopeKey,
		budgetScopeCapMicros: req.BudgetScopeCapMicros,
		turnBudget:           req.Budget,
		delegation:           req.Delegation.Clone(),
		executionTarget:      execTarget,
		restriction:          req.ToolRestriction,
	}
	return context.WithValue(ctx, turnAccessContextKey{}, access)
}

func turnAccessFromContext(ctx context.Context) turnAccess {
	access, _ := ctx.Value(turnAccessContextKey{}).(turnAccess)
	return access
}

func withTurnVisionSupported(ctx context.Context, supported bool) context.Context {
	access := turnAccessFromContext(ctx)
	access.visionSupported = supported
	return context.WithValue(ctx, turnAccessContextKey{}, access)
}

func withTurnRestriction(ctx context.Context, restriction *turn.ToolRestriction) context.Context {
	access := turnAccessFromContext(ctx)
	access.restriction = restriction
	return context.WithValue(ctx, turnAccessContextKey{}, access)
}

func buildBuiltinTools(definitions []BuiltinToolDefinition) ([]Tool, error) {
	if len(definitions) == 0 {
		return nil, invalidArgument("builtin tool definitions must not be empty")
	}
	tools := make([]Tool, 0, len(definitions))
	seen := make(map[string]struct{}, len(definitions))
	for i := range definitions {
		definition := &definitions[i]
		if definition.Name == "" || definition.Version == "" {
			return nil, invalidArgument("builtin tool name and version must not be empty")
		}
		if _, ok := seen[definition.Name]; ok {
			return nil, invalidArgument(fmt.Sprintf("duplicate builtin tool %q", definition.Name))
		}
		seen[definition.Name] = struct{}{}
		var schema jsonschema.Schema
		if err := json.Unmarshal(definition.Schema, &schema); err != nil {
			return nil, fmt.Errorf("decode schema for builtin tool %q: %w", definition.Name, err)
		}
		name := definition.Name
		builtin, err := NewFunctionTool(
			name,
			definition.Description,
			&schema,
			func(context.Context, *CallMeta, map[string]any) (map[string]any, error) {
				return nil, errors.New("builtin tool invocation must pass through the broker")
			},
		)
		if err != nil {
			return nil, fmt.Errorf("build builtin tool %q: %w", name, err)
		}
		builtin.deferred = definition.Deferred
		tools = append(tools, builtin)
	}
	return tools, nil
}

func cloneBuiltinDefinitions(definitions []BuiltinToolDefinition) []BuiltinToolDefinition {
	cloned := make([]BuiltinToolDefinition, len(definitions))
	for i := range definitions {
		cloned[i] = definitions[i]
		cloned[i].Schema = slices.Clone(definitions[i].Schema)
		cloned[i].RequiredCapabilities = slices.Clone(definitions[i].RequiredCapabilities)
		cloned[i].SearchTags = slices.Clone(definitions[i].SearchTags)
	}
	return cloned
}
