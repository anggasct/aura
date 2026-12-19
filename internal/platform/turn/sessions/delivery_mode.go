package runtimesessions

import (
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func normalizedAgentID(agentID string) string {
	trimmed := strings.TrimSpace(agentID)
	if trimmed == "" {
		return "main"
	}
	return trimmed
}

func samePersona(a, b *turn.PersonaFingerprint) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func sameToolRestriction(a, b *turn.ToolRestriction) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.DenyDestructive == b.DenyDestructive &&
		a.DenyTrustGrant == b.DenyTrustGrant &&
		slices.Equal(a.Allowed, b.Allowed) &&
		slices.Equal(a.AllowedRecipients, b.AllowedRecipients) &&
		slices.Equal(a.AllowedDomains, b.AllowedDomains)
}

func principalAuthorizedToControl(target, incoming *Descriptor) bool {
	if target == nil || incoming == nil {
		return false
	}
	if incoming.PrincipalID != "" && incoming.PrincipalID == target.PrincipalID {
		return true
	}
	return principal.Class(incoming.PrincipalClass) == principal.ClassOwner
}

func CanInterrupt(target, incoming *Descriptor) bool {
	if target == nil || incoming == nil {
		return false
	}
	if turn.IsReservedSessionID(incoming.SessionID) || turn.IsReservedSessionID(target.SessionID) {
		return false
	}
	if !turn.Origin(target.Origin).InteractiveSteerable() || !turn.Origin(incoming.Origin).InteractiveSteerable() {
		return false
	}
	return principalAuthorizedToControl(target, incoming)
}

func CanSteer(target, incoming *Descriptor) bool {
	if !CanInterrupt(target, incoming) {
		return false
	}
	if normalizedAgentID(target.AgentID) != normalizedAgentID(incoming.AgentID) {
		return false
	}
	if !samePersona(target.Persona, incoming.Persona) {
		return false
	}
	if incoming.Skill != nil {
		return false
	}
	if incoming.TierHint != "" && incoming.TierHint != runtimeingress.TierHintAuto {
		return false
	}
	if incoming.EffortHint != "" && incoming.EffortHint != runtimeingress.EffortAuto {
		return false
	}
	if incoming.WebOnly != target.WebOnly {
		return false
	}
	if !sameToolRestriction(target.ToolRestriction, incoming.ToolRestriction) {
		return false
	}
	return true
}

func (m *SteerMessage) ToSteerInput() turn.SteerInput {
	parts := make([]runtimeingress.InputPart, len(m.Descriptor.Parts))
	for i := range m.Descriptor.Parts {
		parts[i] = runtimeingress.InputPart{
			Text:   m.Descriptor.Parts[i].Text,
			Image:  append([]byte(nil), m.Descriptor.Parts[i].Image...),
			Audio:  append([]byte(nil), m.Descriptor.Parts[i].Audio...),
			Source: runtimeingress.PartSource(m.Descriptor.Parts[i].Source),
			Detail: m.Descriptor.Parts[i].Detail,
		}
	}
	var createdAt time.Time
	if m.CreatedAt != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, m.CreatedAt); err == nil {
			createdAt = parsed.UTC()
		}
	}
	return turn.SteerInput{
		SteerID:          m.SteerID,
		Sequence:         m.Sequence,
		PrincipalID:      m.Descriptor.PrincipalID,
		PrincipalClass:   principal.Class(m.Descriptor.PrincipalClass),
		Origin:           turn.Origin(m.Descriptor.Origin),
		Parts:            parts,
		InputTainted:     m.Descriptor.InputTainted,
		InputTaintSource: turn.TaintSource(m.Descriptor.InputTaintSource),
		CreatedAt:        createdAt,
	}
}
