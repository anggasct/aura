package hooksops

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/hooks"
	"github.com/anggasct/aura/internal/platform/operation"
)

type Operations struct {
	engine *hooks.Engine
}

func NewOperations(engine *hooks.Engine) *Operations {
	return &Operations{engine: engine}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{
			ID:     operationHooksList,
			Handle: o.list,
		},
		{
			ID:     operationHooksTest,
			Handle: o.testRule,
		},
	}
}

func (o *Operations) list(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	var rules []hooks.RuleSummary
	if o != nil && o.engine != nil {
		rules = o.engine.ListRules()
	}
	if rules == nil {
		rules = []hooks.RuleSummary{}
	}
	return operation.JSONResult(map[string]any{"items": rules})
}

func (o *Operations) testRule(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	if call == nil {
		return operation.Result{}, notPerformed(fault.New(hooks.ErrorCodeInvalidArgument, "operation call must not be nil"))
	}
	if o == nil || o.engine == nil {
		return operation.Result{}, notPerformed(fault.New(hooks.ErrorCodeNotFound, "hooks engine is unavailable"))
	}
	var in struct {
		ID            string `json:"id"`
		ToolName      string `json:"tool_name"`
		ArgumentsJSON string `json:"arguments_json"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var rawArgs json.RawMessage
	if trimmed := strings.TrimSpace(in.ArgumentsJSON); trimmed != "" {
		if !json.Valid([]byte(trimmed)) {
			return operation.Result{}, notPerformed(fault.New(hooks.ErrorCodeInvalidArgument, "arguments_json must be valid JSON"))
		}
		rawArgs = json.RawMessage(trimmed)
	}
	res, err := o.engine.DryRunRule(ctx, strings.TrimSpace(in.ID), strings.TrimSpace(in.ToolName), rawArgs)
	if err != nil {
		if fault.HasCode(err, hooks.ErrorCodeNotFound) || fault.HasCode(err, hooks.ErrorCodeInvalidArgument) {
			return operation.Result{}, notPerformed(err)
		}
		return operation.Result{}, operation.ModuleFailure[hooks.ErrorCode](err)
	}
	return operation.JSONResult(map[string]any{
		"id":          res.ID,
		"matched":     res.Matched,
		"decision":    res.Decision,
		"status":      res.Status,
		"duration_ms": res.DurationMS,
		"error_code":  res.ErrorCode,
		"diagnostics": res.Diagnostics,
	})
}

func notPerformed(err error) error {
	if code, ok := fault.CodeOf[hooks.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[hooks.ErrorCode](err))
	}
	return operation.NotPerformed(hooks.ErrorCodeInvalidArgument, operation.RenderedOnce[hooks.ErrorCode](err))
}
