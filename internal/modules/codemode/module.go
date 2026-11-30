package codemode

import (
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type Deps = RunnerDeps

type Module struct {
	cfg     *Config
	runner  *Runner
	adapter *Adapter
}

var _ toolbroker.ToolProvider = (*Module)(nil)

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "code mode deps must not be nil")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	runner, err := NewRunner(deps)
	if err != nil {
		return nil, err
	}
	return &Module{
		cfg:     cfg,
		runner:  runner,
		adapter: NewAdapter(cfg, runner),
	}, nil
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil {
		return nil
	}
	return []toolbroker.ToolRegistration{{
		Definition: ToolDefinition(),
		Rule:       ToolRule(m.cfg),
		Adapter:    m.adapter.Execute,
	}}
}
