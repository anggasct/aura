package approval

import (
	"strings"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
)

func TestRenderOutcomeLine_LocalizedAttributionPreservesOverrides(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 30, 0, 0, time.UTC)

	enDef := builtPersona(t, "en", "Aura", map[string]string{
		auraagent.MessageCardApproved: "Custom OK at {time}",
	})
	gotEN := RenderOutcomeLine(&OutcomeLineInput{
		Persona:             &enDef,
		Outcome:             CardOutcomeApproved,
		At:                  at,
		ResolvedSurface:     durable.ApprovalChannelApp,
		ResolvedDeviceLabel: "iPhone 16 Pro",
	})
	if gotEN != "Custom OK at 14:30 UTC · via App (iPhone 16 Pro)" {
		t.Fatalf("en outcome = %q", gotEN)
	}

	idDef := builtPersona(t, "id", "Aura", nil)
	gotID := RenderOutcomeLine(&OutcomeLineInput{
		Persona:         &idDef,
		Outcome:         CardOutcomeApproved,
		At:              at,
		ResolvedSurface: durable.ApprovalChannelDiscord,
	})
	if gotID != "✅ Diizinkan · 14:30 UTC · melalui Discord" {
		t.Fatalf("id outcome = %q", gotID)
	}

	gotExpired := RenderOutcomeLine(&OutcomeLineInput{
		Persona:             &enDef,
		Outcome:             CardOutcomeExpired,
		At:                  at,
		ResolvedSurface:     durable.ApprovalChannelApp,
		ResolvedDeviceLabel: "iPhone 16 Pro",
	})
	if strings.Contains(gotExpired, "via") {
		t.Fatalf("expired outcome should not include surface attribution: %q", gotExpired)
	}
}
