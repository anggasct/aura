package artifacts

import (
	"context"

	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type Deps struct {
	Artifacts storage.ArtifactStore
	Access    SessionAccess
	Observe   func(ctx context.Context, toolName, outcome string)
}

type Module struct {
	artifacts storage.ArtifactStore
	access    SessionAccess
	observe   func(ctx context.Context, toolName, outcome string)
}

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, invalidArgument("artifacts deps must not be nil")
	}
	if deps.Artifacts == nil {
		return nil, invalidArgument("artifact store must not be nil")
	}
	if deps.Access == nil {
		return nil, invalidArgument("session access must not be nil")
	}
	return &Module{
		artifacts: deps.Artifacts,
		access:    deps.Access,
		observe:   deps.Observe,
	}, nil
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil {
		return nil
	}
	return newToolRegistrations(m)
}

func (m *Module) recordOutcome(ctx context.Context, toolName, outcome string) {
	if m != nil && m.observe != nil {
		m.observe(ctx, toolName, outcome)
	}
}
