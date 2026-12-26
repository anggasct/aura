package operation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func (r *Registry) buildTools() error {
	for _, id := range r.ids {
		found := r.entries[id]
		descriptor := found.descriptor
		if descriptor.ModuleTool != "" {
			r.byTool[descriptor.ModuleTool] = found
		}
		if !descriptor.GeneratesTool() {
			continue
		}
		definition, err := r.definition(descriptor)
		if err != nil {
			return err
		}
		registration := toolbroker.ToolRegistration{
			Definition: definition,
			Adapter:    r.adapter(found),
			Rule:       toolbroker.DefaultRule(&definition),
		}
		if descriptor.Preview {
			registration.Preview = r.previewer(found)
		}
		if found.binding.DynamicPolicy != nil {
			registration.DynamicPolicy = r.dynamicPolicy(found)
		}
		if definition.Effectful {
			registration.Recovery = r.recovery(found)
		}
		stored := definition
		found.definition = &stored
		r.byTool[definition.Name] = found
		r.registrations = append(r.registrations, registration)
	}
	return nil
}

func (r *Registry) definition(descriptor *Descriptor) (tools.Definition, error) {
	schema, err := descriptor.SchemaFor(SurfaceAgent)
	if err != nil {
		return tools.Definition{}, err
	}
	display := descriptor.Display
	if len(display) == 0 {
		for _, param := range descriptor.paramsOn(SurfaceAgent) {
			display = append(display, param.Name)
		}
	}
	description := descriptor.Summary
	if text := descriptor.DescriptionOn(SurfaceAgent); text != "" {
		description += "\n\n" + text
	}
	definition := tools.Definition{
		Name:                 ToolName(descriptor.ID),
		Version:              tools.Version,
		Schema:               schema,
		RequiredCapabilities: append([]string(nil), descriptor.RequiredCapabilities...),
		ExternalSink:         descriptor.Sink,
		ExternalDispatch:     descriptor.ExternalDispatch,
		DisableEffectRetry:   descriptor.ExternalDispatch || descriptor.Commit == CommitExternal,
		ReachesNetwork:       descriptor.ReachesNetwork,
		Risk:                 tools.Risk(descriptor.Risk),
		ActionCategory:       descriptor.ActionCategory,
		Operation:            descriptor.ID,
		FreshApproval:        descriptor.FreshApproval,
		ApprovalTTL:          descriptor.ApprovalTTL,
		PreviewUntilApply:    descriptor.Confirmation == ConfirmPreviewUntilApply,
		TaintedGrant:         tools.TaintedGrant(descriptor.TaintedGrant),
		OwnerNotice:          descriptor.OwnerNotice,
		UntrustedOutput:      descriptor.UntrustedOutput,
		OutputTaint:          descriptor.ResultTaint,
		Description:          description,
		Display:              append([]string(nil), display...),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return descriptor.Validate(SurfaceAgent, raw)
		},
	}
	if descriptor.ID == "kb.list" || descriptor.ID == "kb.show" {
		definition.ReadCache = &tools.ReadCachePolicy{Cacheable: true, Domain: "kb", DefaultTTL: 30 * time.Second}
	}
	if err := definition.ApplyOperationFlags(); err != nil {
		return tools.Definition{}, wrapError(ErrorCodeInvalid, descriptor.ID+": the tool definition is invalid", err)
	}
	if tools.IsChangingTool(&definition) {
		definition.SafetyGroup = tools.SafetyGroupFor(&definition)
	}
	return definition, nil
}

func agentCall(request *toolbroker.ToolRequest) *Call {
	taintSource := request.TaintSource
	if taintSource == "" && request.TaintMark.Source != "" {
		taintSource = request.TaintMark.Label()
	}
	var execTarget *turn.ExecutionTarget
	if request.ExecutionTarget != nil {
		execTarget = request.ExecutionTarget.Clone()
	} else if request.Delegation != nil && request.Delegation.ExecutionTarget != nil {
		execTarget = request.Delegation.ExecutionTarget.Clone()
	}
	return &Call{
		Caller: Caller{
			Surface:             SurfaceAgent,
			PrincipalID:         request.PrincipalID,
			Class:               classOf(request),
			SessionID:           request.SessionID,
			TurnID:              request.TurnID,
			AgentID:             request.AgentID,
			Origin:              string(request.Origin),
			Tainted:             request.Tainted,
			TaintSource:         taintSource,
			ContentTaintTracked: request.ContentTaintTracked,
			ReplyContext:        append(json.RawMessage(nil), request.ReplyContext...),
			WakeupDepth:         request.WakeupDepth,
			Deadline:            request.Deadline,
			BudgetMaxTokens:     request.TurnBudget.MaxTokens,
			BudgetMaxCost:       request.TurnBudget.MaxCost,
			BudgetMaxTools:      request.TurnBudget.MaxTools,
			ExecutionTarget:     execTarget,
		},
		Input:          request.Arguments,
		IdempotencyKey: request.IdempotencyKey,
		EffectIntentID: request.EffectIntentID,
		RequestDigest:  request.RequestDigest,
		PreviewDigest:  request.PreviewDigest,
	}
}

func classOf(request *toolbroker.ToolRequest) principal.Class {
	if request.PrincipalClass == "" {
		return principal.ClassOwner
	}
	return principal.ParseClass(string(request.PrincipalClass))
}

func (r *Registry) adapter(found *entry) toolbroker.Adapter {
	return func(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		if request == nil {
			return toolbroker.ToolResult{}, nilArgument("tool request")
		}
		result, info, err := r.run(ctx, found, agentCall(request))
		if err != nil {
			return toolbroker.ToolResult{}, brokerError(err, info)
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: result.Data}, nil
	}
}

func (r *Registry) previewer(found *entry) toolbroker.Previewer {
	return func(ctx context.Context, request *toolbroker.ToolRequest) (toolbroker.Preview, error) {
		if request == nil {
			return toolbroker.Preview{}, nilArgument("tool request")
		}
		preview, err := r.preview(ctx, found, agentCall(request))
		if err != nil {
			return toolbroker.Preview{}, brokerError(err, runInfo{})
		}
		return toolbroker.Preview{Lines: preview.Lines, Digest: preview.Digest, Empty: preview.Empty}, nil
	}
}

func (r *Registry) dynamicPolicy(found *entry) toolbroker.DynamicPolicy {
	return func(ctx context.Context, request *toolbroker.ToolRequest) (toolbroker.DynamicPolicyDecision, error) {
		if request == nil {
			return toolbroker.DynamicPolicyDecision{}, nilArgument("tool request")
		}
		decision, err := found.binding.DynamicPolicy(ctx, agentCall(request))
		if err != nil {
			info := runInfo{}
			if code, ok := definitiveRefusal(err); ok {
				info.notPerformed = true
				info.code = code
			}
			return toolbroker.DynamicPolicyDecision{}, brokerError(err, info)
		}
		out := toolbroker.DynamicPolicyDecision{
			Outcome:             toolbroker.DynamicPolicyOutcome(decision.Outcome),
			ReasonCode:          decision.ReasonCode,
			NoStandingGrant:     decision.NoStandingGrant,
			FreshApproval:       decision.FreshApproval,
			ApprovalTTL:         decision.ApprovalTTL,
			PreviewLines:        append([]string(nil), decision.PreviewLines...),
			PurchasePayloadJSON: decision.PurchasePayloadJSON,
		}
		if decision.DenyErr != nil {
			info := runInfo{}
			if code, ok := definitiveRefusal(decision.DenyErr); ok {
				info.notPerformed = true
				info.code = code
			}
			out.DenyErr = brokerError(decision.DenyErr, info)
		}
		return out, nil
	}
}

func deniedAtTier(code ErrorCode) bool {
	return code == ErrorCodeNotExposed || code == ErrorCodeDenied || code == ErrorCodeUnknown
}

func brokerError(err error, info runInfo) error {
	mapped := mapToBroker(err)
	if !info.notPerformed || interrupted(err) {
		return mapped
	}
	code := info.code
	if code == "" {
		own, _ := fault.CodeOf[ErrorCode](err)
		code = string(own)
	}
	return toolbroker.NotPerformed(code, mapped)
}

type brokerCodedError struct {
	base error
	code string
}

func (e *brokerCodedError) Error() string      { return e.base.Error() }
func (e *brokerCodedError) Unwrap() error      { return e.base }
func (e *brokerCodedError) CodeString() string { return e.code }

func withInnerCode(base, raw error) error {
	code, ok := fault.InnerCodeString(raw, string(ErrorCodeFailed))
	if !ok || code == "" {
		code, _ = fault.CodeString(raw)
	}
	if code == "" {
		return base
	}
	return &brokerCodedError{base: base, code: code}
}

func mapToBroker(err error) error {
	if interrupted(err) {
		return err
	}
	var failure *fault.Error[ErrorCode]
	if !errors.As(err, &failure) {
		return withInnerCode(toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", string(ErrorCodeFailed)), err)
	}
	detail := safeText(err)
	switch {
	case failure.Code == ErrorCodeInputInvalid:
		return withInnerCode(toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", detail), err)
	case failure.Code == ErrorCodePolicyDenied:
		return withInnerCode(toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", detail), err)
	case deniedAtTier(failure.Code):
		return withInnerCode(toolbroker.Errorf(toolbroker.ResultToolTierDenied, "%s", detail), err)
	}
	return withInnerCode(toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", detail), err)
}
