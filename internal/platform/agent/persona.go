package agent

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type SessionAgentGetter interface {
	GetSessionAgent(ctx context.Context, sessionID string) (agentID string, found bool, err error)
}

type RegistryPersonas struct {
	Registry                    *Registry
	Directory                   *ServingDirectory
	DefaultKnowledgeContextMode string
	DefaultOwnerCollection      string
}

func (p RegistryPersonas) ResolveBotTurn(ctx context.Context, agentID string, class principal.Class, pinnedVersionID string) (res turn.BotTurnResolution, ok bool, err error) {
	if p.Directory == nil || class == "" || class == principal.ClassOwner {
		return turn.BotTurnResolution{}, false, nil
	}
	definition, resolvedVersionID, found, lErr := p.Directory.LookupServing(ctx, agentID, class, pinnedVersionID)
	if lErr != nil || !found {
		return turn.BotTurnResolution{}, false, lErr
	}
	fingerprint := definition.Fingerprint()
	mode := definition.KnowledgeContextMode
	if mode == "" {
		mode = p.DefaultKnowledgeContextMode
	}
	if mode == "" {
		mode = turn.KnowledgeContextModeAuto
	}
	return turn.BotTurnResolution{
		VersionID: resolvedVersionID,
		Fingerprint: turn.PersonaFingerprint{
			AgentID:     fingerprint.AgentID,
			SoulSHA256:  fingerprint.SoulSHA256,
			ToolsSHA256: fingerprint.ToolsSHA256,
			ModelRoute:  fingerprint.ModelRoute,
		},
		Knowledge:   definition.KnowledgeFor(class),
		ContextMode: mode,
	}, true, nil
}

func (p RegistryPersonas) Fingerprint(agentID string) (turn.PersonaFingerprint, bool) {
	if p.Registry == nil {
		return turn.PersonaFingerprint{}, false
	}
	definition, ok := p.Registry.Lookup(agentID)
	if !ok {
		return turn.PersonaFingerprint{}, false
	}
	fingerprint := definition.Fingerprint()
	return turn.PersonaFingerprint{
		AgentID:     fingerprint.AgentID,
		SoulSHA256:  fingerprint.SoulSHA256,
		ToolsSHA256: fingerprint.ToolsSHA256,
		ModelRoute:  fingerprint.ModelRoute,
	}, true
}

func (p RegistryPersonas) Knowledge(agentID string, class principal.Class) []string {
	if p.Registry == nil {
		return nil
	}
	definition, ok := p.Registry.Lookup(agentID)
	if !ok {
		return nil
	}
	cols := definition.KnowledgeFor(class)
	if class == principal.ClassOwner && definition.Audience == AudienceOwner && p.DefaultOwnerCollection != "" {
		found := false
		for _, c := range cols {
			if c == p.DefaultOwnerCollection {
				found = true
				break
			}
		}
		if !found {
			cols = append(append([]string(nil), cols...), p.DefaultOwnerCollection)
		}
	}
	return cols
}

func (p RegistryPersonas) Name(agentID string) string {
	if p.Registry == nil {
		return agentID
	}
	definition, ok := p.Registry.Lookup(agentID)
	if !ok {
		return agentID
	}
	if definition.Name != "" {
		return definition.Name
	}
	return definition.ID
}

func (p RegistryPersonas) ExplicitlyDelegatesTo(parentAgentID, targetAgentID string) bool {
	if p.Registry == nil {
		return false
	}
	parent, ok := p.Registry.Lookup(parentAgentID)
	if !ok || parent.Audience != AudienceOwner || !parent.HasExplicitDelegation() {
		return false
	}
	target, ok := p.Registry.Lookup(targetAgentID)
	if !ok || target.Audience != AudienceOwner {
		return false
	}
	return parent.MayDelegateTo(target.ID)
}

func (p RegistryPersonas) KnowledgeContextMode(agentID string) string {
	if p.Registry != nil {
		if definition, ok := p.Registry.Lookup(agentID); ok && definition.KnowledgeContextMode != "" {
			return definition.KnowledgeContextMode
		}
	}
	if p.DefaultKnowledgeContextMode != "" {
		return p.DefaultKnowledgeContextMode
	}
	return turn.KnowledgeContextModeAuto
}

func (p RegistryPersonas) Message(agentID, key string) string {
	if p.Registry != nil {
		if definition, ok := p.Registry.Lookup(agentID); ok {
			return definition.Message(key)
		}
		if text, ok := p.Registry.bundle[key]; ok {
			return text
		}
	}
	return PersonaMessageDefaults()[key]
}

func RouteLabel(route string) string {
	if route == "" {
		return "runtime default"
	}
	return route
}

func SoulSource(definition *Definition) string {
	if definition == nil {
		return "(none)"
	}
	switch {
	case definition.SoulFile != "":
		return definition.SoulFile
	case definition.Instructions != "":
		return "inline"
	default:
		return "(none)"
	}
}

func LogPersonas(ctx context.Context, logger *slog.Logger, registry *Registry) {
	if logger == nil || registry == nil {
		return
	}
	if registry.fallbackLanguage != "" {
		logger.InfoContext(ctx, "persona messages use en", "component", "persona", "language", registry.fallbackLanguage)
	}
	definitions := registry.Definitions()
	for i := range definitions {
		definition := &definitions[i]
		fingerprint := definition.Fingerprint()
		logger.InfoContext(ctx, "persona registered", "component", "persona", "agent_id", definition.ID, "name", definition.Name,
			"soul_sha256", fingerprint.SoulSHA256, "tools_sha256", fingerprint.ToolsSHA256, "model_route", RouteLabel(definition.ModelRoute))
	}
}

func errWorkerChat() error {
	return fault.New(ErrorCodeInvalidArgument, "General is the built-in worker and cannot be chatted with")
}

func ResolveChatPersona(ctx context.Context, registry *Registry, sessions SessionAgentGetter, sessionID, requested string) (string, error) {
	if registry == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "agent registry must not be nil")
	}
	if requested == GeneralID {
		return "", errWorkerChat()
	}
	if requested != "" {
		if _, ok := registry.Lookup(requested); !ok {
			return "", fault.New(turn.ErrorCodePersonaNotFound, fmt.Sprintf("persona %q is not registered", requested))
		}
	}
	if sessionID != "" && sessions != nil {
		agentID, found, err := sessions.GetSessionAgent(ctx, sessionID)
		switch {
		case err != nil:
			return "", err
		case found && requested != "" && requested != agentID:
			return "", fault.New(turn.ErrorCodePersonaMismatch, fmt.Sprintf("session %s belongs to persona %q, not %q", sessionID, agentID, requested))
		case found && agentID == GeneralID:
			return "", errWorkerChat()
		case found:
			return agentID, nil
		}
	}
	if requested != "" {
		return requested, nil
	}
	return DefaultID, nil
}
