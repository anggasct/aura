package harness

import (
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/llm"
)

type CallMeta struct {
	SessionID      string
	UserID         string
	InvocationID   string
	AgentName      string
	Branch         string
	FunctionCallID string
	PreCallText    string
}

type Tool interface {
	Name() string
	Description() string
}

type RunnableTool interface {
	Tool
	Run(ctx context.Context, meta *CallMeta, args map[string]any) (map[string]any, error)
}

type Toolset interface {
	Name() string
	Tools(ctx context.Context, sessionID string) ([]Tool, error)
}

type deferredTool interface {
	IsDeferred() bool
}

type FunctionTool struct {
	decl     *llm.FunctionDeclaration
	run      func(context.Context, *CallMeta, map[string]any) (map[string]any, error)
	deferred bool
}

func NewFunctionTool(name, description string, inputSchema any, fn func(context.Context, *CallMeta, map[string]any) (map[string]any, error)) (*FunctionTool, error) {
	if strings.TrimSpace(name) == "" {
		return nil, invalidArgument("tool name must not be empty")
	}
	if fn == nil {
		return nil, invalidArgument("tool handler must not be nil")
	}
	return &FunctionTool{
		decl: &llm.FunctionDeclaration{
			Name:                 name,
			Description:          description,
			ParametersJsonSchema: inputSchema,
		},
		run: fn,
	}, nil
}

func (f *FunctionTool) Name() string {
	if f == nil || f.decl == nil {
		return ""
	}
	return f.decl.Name
}

func (f *FunctionTool) Description() string {
	if f == nil || f.decl == nil {
		return ""
	}
	return f.decl.Description
}

func (f *FunctionTool) IsDeferred() bool {
	return f != nil && f.deferred
}

func (f *FunctionTool) Declaration() *llm.FunctionDeclaration {
	if f == nil {
		return nil
	}
	return f.decl
}

func (f *FunctionTool) Run(ctx context.Context, meta *CallMeta, args map[string]any) (map[string]any, error) {
	if f == nil || f.run == nil {
		return nil, invalidArgument("tool handler must not be nil")
	}
	if meta == nil {
		meta = &CallMeta{}
	}
	return f.run(ctx, meta, args)
}
