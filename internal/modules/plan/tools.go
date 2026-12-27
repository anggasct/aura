package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	TodoUpdateToolName = "todo_update"
	PlanSubmitToolName = "plan_submit"
	PlanStepToolName   = "plan_step"
)

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{
		{
			Name:        TodoUpdateToolName,
			Version:     tools.Version,
			Description: "Create or update the current session's live todo checklist for multi-step tasks (3+ steps). Skip for trivial 1-2 step replies.",
			Schema:      []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/todo_update/v1","type":"object","properties":{"focus":{"type":"string","maxLength":160},"items":{"type":"array","maxItems":128,"items":{"type":"object","properties":{"id":{"type":"string","minLength":1,"maxLength":64},"title":{"type":"string","minLength":1,"maxLength":256},"status":{"type":"string","enum":["pending","in_progress","completed","failed","skipped"]}},"required":["title","status"],"additionalProperties":false}}},"required":["items"],"additionalProperties":false}`),
			Validator:   validateTodoUpdateArgs,
		},
		{
			Name:        PlanSubmitToolName,
			Version:     tools.Version,
			Description: "Submit or revise a bounded, ordered execution plan for owner approval before executing mutating steps. Decision rule: use plan_submit for multi-step work that can be finished now (including code, software, or project work even if it takes hours); never classify code or project work as a goal. Use reminder.add or cron.add for one-time or repeating timed items, and goals only when work must wait for an outside event.",
			Schema:      []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/plan_submit/v1","type":"object","properties":{"goal":{"type":"string","minLength":1,"maxLength":1024},"steps":{"type":"array","minItems":1,"maxItems":128,"items":{"type":"object","properties":{"id":{"type":"string","minLength":1,"maxLength":64},"title":{"type":"string","minLength":1,"maxLength":256},"tool":{"type":"string","maxLength":128},"risk":{"type":"string","enum":["read","change","destructive"]},"scope":{"type":"string","maxLength":256},"depends_on":{"type":"array","items":{"type":"string","minLength":1,"maxLength":64}}},"required":["id","title"],"additionalProperties":false}}},"required":["steps"],"additionalProperties":false}`),
			Validator:   validatePlanSubmitArgs,
		},
		{
			Name:        PlanStepToolName,
			Version:     tools.Version,
			Description: "Mark a step in the approved session plan as started, completed, or failed. Respects step dependencies and pauses on failure.",
			Schema:      []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/plan_step/v1","type":"object","properties":{"step_id":{"type":"string","minLength":1,"maxLength":64},"action":{"type":"string","enum":["start","complete","fail"]},"detail":{"type":"string","maxLength":512}},"required":["step_id","action"],"additionalProperties":false}`),
			Validator:   validatePlanStepArgs,
		},
	}
}

func ToolRules() []approval.Rule {
	defs := ToolDefinitions()
	rules := make([]approval.Rule, len(defs))
	for i := range defs {
		rules[i] = toolbroker.DefaultRule(&defs[i])
	}
	return rules
}

type toolProvider struct {
	service *Service
}

func NewToolProvider(svc *Service) toolbroker.ToolProvider {
	return &toolProvider{service: svc}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	defs := ToolDefinitions()
	regs := make([]toolbroker.ToolRegistration, 0, len(defs))
	for i := range defs {
		def := defs[i]
		var adapter toolbroker.Adapter
		switch def.Name {
		case TodoUpdateToolName:
			adapter = func(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return p.runTodoUpdate(ctx, req)
			}
		case PlanSubmitToolName:
			adapter = func(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return p.runPlanSubmit(ctx, req)
			}
		case PlanStepToolName:
			adapter = func(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return p.runPlanStep(ctx, req)
			}
		default:
			continue
		}
		regs = append(regs, toolbroker.ToolRegistration{
			Definition: def,
			Adapter:    adapter,
			Rule:       toolbroker.DefaultRule(&def),
		})
	}
	return regs
}

type todoUpdateArgs struct {
	Focus string     `json:"focus"`
	Items []TodoItem `json:"items"`
}

type planSubmitArgs struct {
	Goal  string `json:"goal"`
	Steps []Step `json:"steps"`
}

type planStepArgs struct {
	StepID string `json:"step_id"`
	Action string `json:"action"`
	Detail string `json:"detail"`
}

func (p *toolProvider) runTodoUpdate(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	if p == nil || p.service == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "plan service unavailable")
	}
	var args todoUpdateArgs
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid todo_update arguments")
	}
	st, err := p.service.UpdateTodos(ctx, req.SessionID, req.PrincipalID, args.Focus, args.Items)
	if err != nil {
		return toolbroker.ToolResult{}, mapToolError(err)
	}
	out, err := json.Marshal(map[string]any{
		"focus":    st.Focus,
		"items":    st.Todos,
		"rendered": RenderTodos(st.Todos, st.Focus),
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: out}, nil
}

func (p *toolProvider) runPlanSubmit(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	if p == nil || p.service == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "plan service unavailable")
	}
	var args planSubmitArgs
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid plan_submit arguments")
	}
	pl, err := p.service.Submit(ctx, req.SessionID, req.PrincipalID, args.Goal, args.Steps)
	if err != nil {
		return toolbroker.ToolResult{}, mapToolError(err)
	}
	out, err := json.Marshal(map[string]any{
		"plan":     pl,
		"rendered": RenderPlan(pl),
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: out}, nil
}

func (p *toolProvider) runPlanStep(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	if p == nil || p.service == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "plan service unavailable")
	}
	var args planStepArgs
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid plan_step arguments")
	}
	pl, err := p.service.AdvanceStep(ctx, req.SessionID, req.PrincipalID, args.StepID, args.Action, args.Detail)
	if err != nil {
		return toolbroker.ToolResult{}, mapToolError(err)
	}
	out, err := json.Marshal(map[string]any{
		"plan":     pl,
		"rendered": RenderPlan(pl),
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: out}, nil
}

func mapToolError(err error) error {
	switch {
	case fault.HasCode(err, ErrorCodeInvalidArgument), fault.HasCode(err, ErrorCodePlanTooLarge):
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", err.Error())
	case fault.HasCode(err, ErrorCodeApprovalRequired), fault.HasCode(err, ErrorCodePolicyDenied), fault.HasCode(err, ErrorCodePlanStepBlocked), fault.HasCode(err, ErrorCodePlanInvalidState):
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", err.Error())
	case fault.HasCode(err, ErrorCodeCapabilityUnavailable):
		return toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "%s", err.Error())
	default:
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", err.Error())
	}
}

func validateTodoUpdateArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "focus", "items"); err != nil {
		return nil, err
	}
	if rawFocus, ok := value["focus"]; ok {
		if _, ok := rawFocus.(string); !ok {
			return nil, errors.New(`argument "focus" must be a string`)
		}
	}
	rawItems, ok := value["items"]
	if !ok {
		return nil, errors.New(`argument "items" is required`)
	}
	arr, ok := rawItems.([]any)
	if !ok {
		return nil, errors.New(`argument "items" must be an array`)
	}
	if len(arr) > MaxMaxSteps {
		return nil, fmt.Errorf(`argument "items" must have at most %d entries`, MaxMaxSteps)
	}
	for i, elem := range arr {
		obj, ok := elem.(map[string]any)
		if !ok {
			return nil, fmt.Errorf(`items[%d] must be an object`, i)
		}
		if err := tools.RejectUnknown(obj, "id", "title", "status"); err != nil {
			return nil, err
		}
		if err := tools.ValidateString(obj, "title"); err != nil {
			return nil, err
		}
		if err := tools.ValidateString(obj, "status"); err != nil {
			return nil, err
		}
		st, _ := obj["status"].(string)
		if !validStepState(StepState(st)) {
			return nil, fmt.Errorf(`items[%d].status %q is invalid`, i, st)
		}
		if rawID, hasID := obj["id"]; hasID {
			s, ok := rawID.(string)
			if !ok || s == "" {
				return nil, fmt.Errorf(`items[%d].id must be a non-empty string`, i)
			}
		}
	}
	return json.Marshal(value)
}

func validatePlanSubmitArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "goal", "steps"); err != nil {
		return nil, err
	}
	if rawGoal, ok := value["goal"]; ok {
		s, ok := rawGoal.(string)
		if !ok || s == "" {
			return nil, errors.New(`argument "goal" must be a non-empty string`)
		}
	}
	rawSteps, ok := value["steps"]
	if !ok {
		return nil, errors.New(`argument "steps" is required`)
	}
	arr, ok := rawSteps.([]any)
	if !ok || len(arr) == 0 {
		return nil, errors.New(`argument "steps" must be a non-empty array`)
	}
	if len(arr) > MaxMaxSteps {
		return nil, fmt.Errorf(`argument "steps" must have at most %d entries`, MaxMaxSteps)
	}
	for i, elem := range arr {
		obj, ok := elem.(map[string]any)
		if !ok {
			return nil, fmt.Errorf(`steps[%d] must be an object`, i)
		}
		if err := tools.RejectUnknown(obj, "id", "title", "tool", "risk", "scope", "depends_on"); err != nil {
			return nil, err
		}
		if err := tools.ValidateString(obj, "id"); err != nil {
			return nil, err
		}
		if err := tools.ValidateString(obj, "title"); err != nil {
			return nil, err
		}
		if rawTool, hasTool := obj["tool"]; hasTool {
			if _, ok := rawTool.(string); !ok {
				return nil, fmt.Errorf(`steps[%d].tool must be a string`, i)
			}
		}
		if rawScope, hasScope := obj["scope"]; hasScope {
			if _, ok := rawScope.(string); !ok {
				return nil, fmt.Errorf(`steps[%d].scope must be a string`, i)
			}
		}
		if rawRisk, hasRisk := obj["risk"]; hasRisk {
			s, ok := rawRisk.(string)
			if !ok || !validRiskClass(RiskClass(s)) || s == "" {
				return nil, fmt.Errorf(`steps[%d].risk %q is invalid`, i, s)
			}
		}
		if rawDeps, hasDeps := obj["depends_on"]; hasDeps {
			deps, ok := rawDeps.([]any)
			if !ok {
				return nil, fmt.Errorf(`steps[%d].depends_on must be an array`, i)
			}
			for j, dep := range deps {
				s, ok := dep.(string)
				if !ok || s == "" {
					return nil, fmt.Errorf(`steps[%d].depends_on[%d] must be a non-empty string`, i, j)
				}
			}
		}
	}
	return json.Marshal(value)
}

func validatePlanStepArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "step_id", "action", "detail"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "step_id"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "action"); err != nil {
		return nil, err
	}
	action, _ := value["action"].(string)
	switch action {
	case "start", "complete", "fail":
	default:
		return nil, errors.New(`argument "action" must be start, complete, or fail`)
	}
	if rawDetail, ok := value["detail"]; ok {
		if _, ok := rawDetail.(string); !ok {
			return nil, errors.New(`argument "detail" must be a string`)
		}
	}
	return json.Marshal(value)
}
