package lsptools

import (
	"context"

	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type Module struct {
	manager *Manager
	tools   toolbroker.ToolProvider
}

func New(ctx context.Context, opts *ManagerOptions) (*Module, error) {
	mgr, err := NewManager(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Module{
		manager: mgr,
		tools:   NewToolProvider(mgr),
	}, nil
}

func (m *Module) Manager() *Manager {
	if m == nil {
		return nil
	}
	return m.manager
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.tools == nil {
		return nil
	}
	return m.tools.Tools()
}

func (m *Module) Close() error {
	if m == nil || m.manager == nil {
		return nil
	}
	return m.manager.Close()
}
