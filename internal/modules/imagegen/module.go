package imagegen

import (
	"github.com/anggasct/aura/internal/platform/fault"
	platformimagegen "github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/operation"
)

type ModuleDeps struct {
	Service platformimagegen.Service
}

type Module struct {
	service    platformimagegen.Service
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(platformimagegen.ErrorCodeInvalidArgument, "imagegen module deps must not be nil")
	}
	ops, err := NewOperations(deps.Service)
	if err != nil {
		return nil, err
	}
	return &Module{
		service:    deps.Service,
		operations: ops,
	}, nil
}

func (m *Module) Service() platformimagegen.Service {
	if m == nil {
		return nil
	}
	return m.service
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}
