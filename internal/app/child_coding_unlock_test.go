package app

import (
	"context"
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/modules/codemode"
	"github.com/anggasct/aura/internal/modules/filesystem"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

type staticToolCatalogProvider struct {
	defs []tools.Definition
}

func (p staticToolCatalogProvider) Tools() []toolbroker.ToolRegistration {
	regs := make([]toolbroker.ToolRegistration, 0, len(p.defs))
	for i := range p.defs {
		d := p.defs[i]
		regs = append(regs, toolbroker.ToolRegistration{
			Definition: d,
			Rule:       toolbroker.DefaultRule(&d),
			Adapter: func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
				return toolbroker.ToolResult{Class: toolbroker.ResultOK}, nil
			},
		})
	}
	return regs
}

func TestChildAgentToolResolverAllowsExplicitCodeModeOnly(t *testing.T) {
	t.Parallel()
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	defs := []tools.Definition{
		{Name: filesystem.ReadFileToolName, Version: tools.Version},
		codemode.ToolDefinition(),
		{Name: "spawn_child", Version: tools.Version, OptIn: true, OwnerOptIn: true, Orchestration: true},
	}
	if err := broker.RegisterProvider(staticToolCatalogProvider{defs: defs}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	knownTools := []string{filesystem.ReadFileToolName, codemode.ToolName, "spawn_child"}
	reg, err := auraagent.Build([]auraagent.Persona{
		{
			ID:       "engineer",
			Audience: auraagent.AudienceOwner,
			Tools:    []string{filesystem.ReadFileToolName, codemode.ToolName, "spawn_child"},
		},
		{
			ID:       "reviewer",
			Audience: auraagent.AudienceOwner,
			Tools:    []string{filesystem.ReadFileToolName},
		},
	}, knownTools, defs, nil, "")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	resolver := childAgentToolResolver{registry: reg, broker: broker}

	engTools, ok := resolver.EffectiveOwnerTools("engineer")
	if !ok {
		t.Fatal("EffectiveOwnerTools(engineer) ok = false")
	}
	if !slices.Contains(engTools, codemode.ToolName) {
		t.Fatalf("engineer tools = %v, want %s included", engTools, codemode.ToolName)
	}
	if slices.Contains(engTools, "spawn_child") {
		t.Fatalf("engineer tools = %v, must exclude spawn_child", engTools)
	}

	revTools, ok := resolver.EffectiveOwnerTools("reviewer")
	if !ok {
		t.Fatal("EffectiveOwnerTools(reviewer) ok = false")
	}
	if slices.Contains(revTools, codemode.ToolName) {
		t.Fatalf("reviewer tools = %v, must exclude %s when not explicitly listed", revTools, codemode.ToolName)
	}
}
