package agent

import (
	"context"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

type AccessPolicy struct {
	registry            *Registry
	grants              principal.StandingGrantStore
	onStandingGrantUsed func(ctx context.Context)
	now                 func() time.Time
}

func NewAccessPolicy(registry *Registry, grants principal.StandingGrantStore, onStandingGrantUsed func(ctx context.Context)) *AccessPolicy {
	return &AccessPolicy{
		registry:            registry,
		grants:              grants,
		onStandingGrantUsed: onStandingGrantUsed,
		now:                 time.Now,
	}
}

func (p *AccessPolicy) WithClock(now func() time.Time) {
	if p != nil && now != nil {
		p.now = now
	}
}

func (p *AccessPolicy) ToolCeiling(agentID string, class principal.Class) ([]string, bool) {
	if p == nil || p.registry == nil {
		return nil, false
	}
	definition, ok := p.registry.Lookup(agentID)
	if !ok {
		return nil, false
	}
	ceiling, _ := definition.ToolCeiling(class)
	return ceiling, true
}

func (p *AccessPolicy) AllowsOwnerTool(agentID string, definition *tools.Definition) (allowed, known bool) {
	if p == nil || p.registry == nil || definition == nil {
		return false, false
	}
	persona, ok := p.registry.Lookup(agentID)
	if !ok {
		return false, false
	}
	if persona.AllowsTool(principal.ClassOwner, definition) {
		return true, true
	}
	if definition.Operation != "" && persona.EffectiveToolsPolicy() == ToolsPolicyListed && slices.Contains(persona.Tools, tools.OperationSearchToolName) {
		return true, true
	}
	return false, true
}

func (p *AccessPolicy) StandingGrant(ctx context.Context, principalID, agentID, toolName, server string) (bool, error) {
	if p == nil || p.registry == nil || p.grants == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "access policy requires a registry and standing grant store")
	}
	definition, ok := p.registry.Lookup(agentID)
	if !ok || !definition.AllowsPrincipalTool(toolName, server) {
		return false, nil
	}
	_, active, err := p.grants.Active(ctx, principalID, agentID, toolName, p.now().UTC())
	if err != nil {
		return false, err
	}
	if active && p.onStandingGrantUsed != nil {
		p.onStandingGrantUsed(ctx)
	}
	return active, nil
}
