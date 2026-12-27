package harness

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type brokerCatalogCache struct {
	version     uint64
	definitions []BuiltinToolDefinition
	byName      map[string]BuiltinToolDefinition
}

type BrokerExecutor struct {
	broker  *toolbroker.Broker
	host    []string
	cache   atomic.Pointer[brokerCatalogCache]
	cacheMu sync.Mutex
}

var (
	_ BuiltinToolExecutor = (*BrokerExecutor)(nil)
	_ turn.ToolBroker     = (*BrokerExecutor)(nil)
)

func NewBrokerExecutor(broker *toolbroker.Broker, hostCapabilities []string) (*BrokerExecutor, error) {
	if broker == nil {
		return nil, invalidArgument("tool broker must not be nil")
	}
	return &BrokerExecutor{broker: broker, host: slices.Clone(hostCapabilities)}, nil
}

func (e *BrokerExecutor) Broker() *toolbroker.Broker {
	if e == nil {
		return nil
	}
	return e.broker
}

func (e *BrokerExecutor) CatalogVersion() uint64 {
	if e == nil || e.broker == nil {
		return 0
	}
	return e.broker.CatalogVersion()
}

func (e *BrokerExecutor) ReliefLimits() (toolbroker.WebOnlyLimits, toolbroker.TaintedLimits) {
	if e == nil || e.broker == nil {
		return toolbroker.WebOnlyLimits{}, toolbroker.TaintedLimits{}
	}
	return e.broker.ReliefLimits()
}

func (e *BrokerExecutor) Definition(name string) (BuiltinToolDefinition, bool) {
	if e == nil || e.broker == nil || name == "" {
		return BuiltinToolDefinition{}, false
	}
	version := e.broker.CatalogVersion()
	if snap := e.cache.Load(); snap != nil && snap.version == version {
		def, ok := snap.byName[name]
		return def, ok
	}
	snap := e.refreshCatalogSnapshot()
	def, ok := snap.byName[name]
	return def, ok
}

func (e *BrokerExecutor) Definitions() []BuiltinToolDefinition {
	if e == nil || e.broker == nil {
		return nil
	}
	return cloneBuiltinDefinitions(e.refreshCatalogSnapshot().definitions)
}

func (e *BrokerExecutor) refreshCatalogSnapshot() *brokerCatalogCache {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	version := e.broker.CatalogVersion()
	definitions := e.broker.Definitions()
	result := make([]BuiltinToolDefinition, 0, len(definitions))
	byName := make(map[string]BuiltinToolDefinition, len(definitions))
	for i := range definitions {
		definition := &definitions[i]
		if !e.offers(definition) {
			continue
		}
		description := cmp.Or(definition.Description, "Aura built-in "+definition.Name+" tool")
		plugin := ""
		if definition.Server != "" {
			description = "Tool " + definition.Name + " provided by the external server " + definition.Server
		}
		if definition.Plugin != nil {
			plugin = definition.Plugin.ID
			description = definition.Plugin.Description
		}
		var linkArg, queryArg string
		var queryMaxBytes int
		if definition.SinkRelief != nil {
			switch definition.SinkRelief.Kind {
			case auratools.SinkReliefLinkProvenance:
				linkArg = definition.SinkRelief.Argument
			case auratools.SinkReliefBoundedQuery:
				queryArg = definition.SinkRelief.Argument
				queryMaxBytes = definition.SinkRelief.MaxBytes
			}
		}
		built := BuiltinToolDefinition{
			Name:                 definition.Name,
			Version:              definition.Version,
			Channel:              definition.Channel,
			Server:               definition.Server,
			Plugin:               plugin,
			Description:          description,
			Schema:               definition.Schema,
			RequiredCapabilities: definition.RequiredCapabilities,
			OptIn:                definition.OptIn,
			OwnerOptIn:           definition.OwnerOptIn,
			Orchestration:        definition.Orchestration,
			Operation:            definition.Operation,
			Risk:                 definition.Risk,
			Effectful:            definition.Effectful,
			RequiresApproval:     definition.RequiresApproval,
			ExternalSink:         definition.IsExternalSink(),
			HasSinkRelief:        definition.SinkRelief != nil,
			StateChanging:        definition.StateChanging || definition.Effectful || definition.Risk == auratools.RiskChange || definition.Risk == auratools.RiskDestructive,
			OutputCanTaint:       definition.ResultMayTaint(),
			LinkArgument:         linkArg,
			QueryArgument:        queryArg,
			QueryMaxBytes:        queryMaxBytes,
		}
		result = append(result, built)
		byName[built.Name] = built
	}
	snap := &brokerCatalogCache{
		version:     version,
		definitions: result,
		byName:      byName,
	}
	e.cache.Store(snap)
	return snap
}

func (e *BrokerExecutor) offers(definition *auratools.Definition) bool {
	for _, required := range definition.RequiredCapabilities {
		if !slices.Contains(e.host, required) {
			return false
		}
	}
	return true
}

func (e *BrokerExecutor) Evaluate(ctx context.Context, request *approval.ToolRequest) (approval.PolicyDecision, error) {
	if e == nil || e.broker == nil {
		return approval.PolicyDecision{}, approval.Errorf(approval.ErrorCodeInvalidArgument, "tool broker must not be nil")
	}
	if request == nil {
		return approval.PolicyDecision{}, approval.Errorf(approval.ErrorCodeInvalidArgument, "tool request must not be nil")
	}
	return e.broker.Evaluate(ctx, &toolbroker.ToolRequest{
		RequestID: request.RequestID, TurnID: request.TurnID, SessionID: request.SessionID,
		PrincipalID: request.PrincipalID, ToolName: request.ToolName, ToolVersion: request.ToolVersion,
		Arguments: request.Arguments, RequestDigest: request.RequestDigest, Capabilities: request.Capabilities,
		Trust: request.Trust, Deadline: request.Deadline, IdempotencyKey: request.IdempotencyKey,
	})
}

func (e *BrokerExecutor) Execute(ctx context.Context, request *BuiltinToolRequest) (BuiltinToolResult, error) {
	if e == nil || e.broker == nil {
		return BuiltinToolResult{}, invalidArgument("tool broker must not be nil")
	}
	if request == nil {
		return BuiltinToolResult{}, fault.New(turn.ErrorCodeInvalidArgument, "builtin tool request must not be nil")
	}
	result, err := e.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID: request.RequestID, TurnID: request.TurnID, SessionID: request.SessionID,
		PrincipalID: request.PrincipalID, PrincipalClass: request.PrincipalClass, AgentID: request.AgentID,
		BotVersionID: request.BotVersionID,
		ToolName:     request.ToolName, ToolVersion: request.ToolVersion,
		Arguments: request.Arguments, Capabilities: request.Capabilities, Trust: approval.TrustLabel(request.Trust),
		Deadline: request.Deadline, IdempotencyKey: request.IdempotencyKey,
		AllocateEventSequence: true, EventInvocation: request.EventInvocation,
		EventBranch: request.EventBranch, EventAuthor: request.EventAuthor,
		Knowledge: slices.Clone(request.Knowledge), Tainted: request.Tainted, TaintSource: request.TaintSource,
		TaintMark: request.TaintMark, LinkProvenance: request.LinkProvenance, ResultBatch: request.ResultBatch,
		FetchCount: request.FetchCount, QueryCount: request.QueryCount, TrustGrantOrdinal: request.TrustGrantOrdinal,
		SessionRecord: slices.Clone(request.SessionRecord), Unattended: request.Unattended, WebOnlyRelief: request.WebOnlyRelief,
		Origin: request.Origin, ReplyContext: slices.Clone(request.ReplyContext), WakeupDepth: request.WakeupDepth,
		TurnBudget:          request.TurnBudget,
		Delegation:          request.Delegation.Clone(),
		ExecutionTarget:     request.ExecutionTarget.Clone(),
		ContentTaintTracked: request.ContentTaintTracked,
		VisionSupported:     request.VisionSupported,
		ForceApprovalReason: request.ForceApprovalReason,
		PreCallText:         request.PreCallText,
		ReadModeExfilGuard:  request.ReadModeExfilGuard,
	})
	if err != nil {
		return BuiltinToolResult{}, err
	}
	return BuiltinToolResult{
		Output:           result.Output,
		ImageRefs:        result.ImageRefs,
		Untrusted:        result.Untrusted,
		WorkspaceTainted: result.WorkspaceTainted,
		SourceURL:        result.SourceURL,
	}, nil
}
