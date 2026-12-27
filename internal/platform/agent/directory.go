package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type BotVersionResolver interface {
	ServingDefinition(ctx context.Context, botID, pinnedVersionID string, liveCurrent *Definition) (Definition, string, bool, error)
}

type PersonaDirectory interface {
	Lookup(id string) (Definition, bool)
	LookupServing(ctx context.Context, id string, class principal.Class, pinnedVersionID string) (Definition, string, bool, error)
}

type ServingDirectory struct {
	registry *Registry
	resolver BotVersionResolver
}

func NewServingDirectory(registry *Registry, resolver BotVersionResolver) *ServingDirectory {
	return &ServingDirectory{
		registry: registry,
		resolver: resolver,
	}
}

func (d *ServingDirectory) Registry() *Registry {
	if d == nil {
		return nil
	}
	return d.registry
}

func (d *ServingDirectory) Lookup(id string) (Definition, bool) {
	if d == nil || d.registry == nil {
		return Definition{}, false
	}
	return d.registry.Lookup(id)
}

func (d *ServingDirectory) ExposedA2APersonas() []Definition {
	if d == nil || d.registry == nil {
		return nil
	}
	return d.registry.ExposedA2APersonas()
}

func (d *ServingDirectory) LookupServing(ctx context.Context, id string, class principal.Class, pinnedVersionID string) (def Definition, versionID string, ok bool, err error) {
	if d == nil || d.registry == nil {
		return Definition{}, "", false, fault.New(ErrorCodeNotFound, "serving directory is unavailable")
	}
	liveDef, ok := d.registry.Lookup(id)
	if !ok {
		return Definition{}, "", false, nil
	}
	if !liveDef.IsBot() || class == "" || class == principal.ClassOwner {
		return liveDef, "", true, nil
	}
	if d.resolver == nil {
		return liveDef, "", true, nil
	}
	serving, versionID, found, err := d.resolver.ServingDefinition(ctx, id, strings.TrimSpace(pinnedVersionID), &liveDef)
	if err != nil {
		return Definition{}, "", false, err
	}
	if !found {
		return liveDef, "", true, nil
	}
	if serving.bundle == nil {
		serving.bundle = liveDef.bundle
	}
	serving.DelegatesTo = nil
	return serving, versionID, true, nil
}

func (d *ServingDirectory) Resolve(required []string, preferID *string) (Definition, error) {
	if d == nil || d.registry == nil {
		return Definition{}, codedError(ErrorCodeResolutionFailed, "agent registry is nil")
	}
	return d.registry.Resolve(required, preferID)
}

func (d *ServingDirectory) ResolveForTurn(ctx context.Context, req *turn.TurnRequest) (Definition, string, error) {
	if d == nil || d.registry == nil {
		return Definition{}, "", codedError(ErrorCodeResolutionFailed, "agent registry is nil")
	}
	if req == nil {
		def, err := d.registry.Resolve(nil, nil)
		return def, "", err
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		def, err := d.registry.Resolve(nil, nil)
		return def, "", err
	}
	if req.PrincipalClass != "" && req.PrincipalClass != principal.ClassOwner {
		def, versionID, ok, err := d.LookupServing(ctx, agentID, req.PrincipalClass, req.BotVersionID)
		if err != nil {
			return Definition{}, "", err
		}
		if !ok {
			return Definition{}, "", codedError(ErrorCodeNotFound, fmt.Sprintf("agent %q is not registered", agentID))
		}
		if !def.Enabled {
			return Definition{}, "", codedError(ErrorCodePersonaInvalid, fmt.Sprintf("agent %q is disabled", agentID))
		}
		return def, versionID, nil
	}
	prefer := agentID
	def, err := d.registry.Resolve(nil, &prefer)
	return def, "", err
}

func ApplySafetyTightening(frozen, liveCurrent *Definition) Definition {
	if frozen == nil {
		if liveCurrent == nil {
			return Definition{}
		}
		return liveCurrent.clone()
	}
	out := frozen.clone()
	out.DelegatesTo = nil
	if liveCurrent == nil {
		return out
	}
	if out.bundle == nil {
		out.bundle = liveCurrent.bundle
	}
	if !liveCurrent.Enabled {
		out.Enabled = false
	}
	if !liveCurrent.ExposesA2A() && out.A2A != nil {
		a2aCfg := clonePersonaA2A(out.A2A)
		a2aCfg.Expose = false
		out.A2A = a2aCfg
	}
	if audienceRank(liveCurrent.Audience) < audienceRank(out.Audience) {
		out.Audience = liveCurrent.Audience
		if out.Audience == AudienceOwner {
			out.Pairing = false
		} else if liveCurrent.Pairing {
			out.Pairing = true
		}
	} else if out.Audience == AudienceTrusted && liveCurrent.Audience == AudienceTrusted && liveCurrent.Pairing {
		out.Pairing = true
	}
	switch {
	case liveCurrent.EffectiveToolsPolicy() == ToolsPolicyNone:
		out.ToolsPolicy = ToolsPolicyNone
		out.Tools = nil
		out.PrincipalTools = nil
		out.PublicTools = nil
	case out.EffectiveToolsPolicy() == ToolsPolicyNone:
		out.Tools = nil
		out.PrincipalTools = nil
		out.PublicTools = nil
	default:
		if liveCurrent.EffectiveToolsPolicy() == ToolsPolicyListed {
			if out.EffectiveToolsPolicy() == ToolsPolicyListed {
				out.Tools = intersectStrings(out.Tools, liveCurrent.Tools)
			} else if out.EffectiveToolsPolicy() == ToolsPolicyAll {
				out.ToolsPolicy = ToolsPolicyListed
				out.Tools = slices.Clone(liveCurrent.Tools)
			}
		}
		out.PrincipalTools = intersectStrings(out.PrincipalTools, liveCurrent.PrincipalTools)
		out.PublicTools = intersectStrings(out.PublicTools, liveCurrent.PublicTools)
	}
	out.Plugins = intersectStrings(out.Plugins, liveCurrent.Plugins)
	out.Workflows = intersectStrings(out.Workflows, liveCurrent.Workflows)

	frozenMsgs := out.BotMessagesPerPerson()
	liveMsgs := liveCurrent.BotMessagesPerPerson()
	frozenSpend := out.BotSpendPerDayMicros()
	liveSpend := liveCurrent.BotSpendPerDayMicros()
	if liveMsgs < frozenMsgs || liveSpend < frozenSpend {
		botCfg := clonePersonaBot(out.Bot)
		if botCfg == nil {
			botCfg = &PersonaBot{}
		}
		botCfg.MessagesPerPerson = min(frozenMsgs, liveMsgs)
		botCfg.SpendPerDayMicros = min(frozenSpend, liveSpend)
		out.Bot = botCfg
	}
	return out
}

func intersectStrings(base, allowed []string) []string {
	if len(base) == 0 || len(allowed) == 0 {
		return nil
	}
	out := make([]string, 0, len(base))
	for _, entry := range base {
		if slices.Contains(allowed, entry) {
			out = append(out, entry)
		}
	}
	return out
}
