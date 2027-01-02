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
	directory           *ServingDirectory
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

func NewVersionedAccessPolicy(directory *ServingDirectory, grants principal.StandingGrantStore, onStandingGrantUsed func(ctx context.Context)) *AccessPolicy {
	var reg *Registry
	if directory != nil {
		reg = directory.Registry()
	}
	return &AccessPolicy{
		registry:            reg,
		directory:           directory,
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

func (p *AccessPolicy) lookupForClass(ctx context.Context, agentID, botVersionID string, class principal.Class) (Definition, bool) {
	if p == nil {
		return Definition{}, false
	}
	if p.directory != nil && class != "" && class != principal.ClassOwner {
		def, _, ok, err := p.directory.LookupServing(ctx, agentID, class, botVersionID)
		if err != nil || !ok {
			return Definition{}, false
		}
		return def, true
	}
	if p.registry == nil {
		return Definition{}, false
	}
	return p.registry.Lookup(agentID)
}

func (p *AccessPolicy) ToolCeiling(agentID string, class principal.Class) ([]string, bool) {
	return p.ToolCeilingForVersion(context.Background(), agentID, "", class)
}

func (p *AccessPolicy) ToolCeilingForVersion(ctx context.Context, agentID, botVersionID string, class principal.Class) ([]string, bool) {
	definition, ok := p.lookupForClass(ctx, agentID, botVersionID, class)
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

// AcceptsGrantedTool reports whether a worker with this persona can take an opt-in
// tool that its task was given. A persona without tools takes none, and the tools
// of a coordinator are never handed down.
func (p *AccessPolicy) AcceptsGrantedTool(agentID string, definition *tools.Definition) bool {
	if p == nil || p.registry == nil || definition == nil {
		return false
	}
	persona, ok := p.registry.Lookup(agentID)
	if !ok || persona.Audience != AudienceOwner || persona.EffectiveToolsPolicy() == ToolsPolicyNone {
		return false
	}
	return definition.OptIn && !definition.Orchestration && definition.Channel == "" && definition.Operation == "" && definition.Server == "" && definition.Plugin == nil
}

func (p *AccessPolicy) StandingGrant(ctx context.Context, principalID, agentID, toolName, server string) (bool, error) {
	return p.StandingGrantForVersion(ctx, principalID, agentID, "", toolName, server)
}

func (p *AccessPolicy) StandingGrantForVersion(ctx context.Context, principalID, agentID, botVersionID, toolName, server string) (bool, error) {
	if p == nil || (p.registry == nil && p.directory == nil) || p.grants == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "access policy requires a registry and standing grant store")
	}
	definition, ok := p.lookupForClass(ctx, agentID, botVersionID, principal.ClassTrusted)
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
