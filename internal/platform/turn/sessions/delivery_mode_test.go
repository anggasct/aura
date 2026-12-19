package runtimesessions

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestCanSteerAndCanInterruptIsolationMatrix(t *testing.T) {
	t.Parallel()
	base := Descriptor{
		TurnID:         "turn-1",
		SessionID:      "main/discord:owner/dm:1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		Origin:         "discord:owner",
		AgentID:        "main",
	}

	t.Run("non-interactive origins never steer and are never steered or interrupted", func(t *testing.T) {
		t.Parallel()
		for _, nonInteractive := range []turn.Origin{
			turn.OriginSchedule,
			turn.OriginWebhook,
			turn.OriginHTTP,
			turn.OriginProactive,
			turn.OriginSelfImprove,
			turn.OriginWorkflow,
			turn.OriginChild,
			"email:inbox",
		} {
			in := base
			in.Origin = string(nonInteractive)
			if CanSteer(&base, &in) || CanInterrupt(&base, &in) {
				t.Fatalf("non-interactive incoming origin %q should not steer or interrupt", nonInteractive)
			}
			if CanSteer(&in, &base) || CanInterrupt(&in, &base) {
				t.Fatalf("non-interactive target origin %q should not be steered or interrupted", nonInteractive)
			}
		}
	})

	t.Run("persona, skill, tier, web_only, and tool_restriction mismatches fall back to queue on steer but allow interrupt", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			mutate func(*Descriptor)
		}{
			{name: "agent_id", mutate: func(d *Descriptor) { d.AgentID = "coder" }},
			{name: "persona", mutate: func(d *Descriptor) { d.Persona = &turn.PersonaFingerprint{AgentID: "coder", SoulSHA256: "abc"} }},
			{name: "skill", mutate: func(d *Descriptor) { d.Skill = &turn.SkillPin{SkillID: "debug", Digest: "sha256:1"} }},
			{name: "tier_hint", mutate: func(d *Descriptor) { d.TierHint = "pro" }},
			{name: "effort_hint", mutate: func(d *Descriptor) { d.EffortHint = "high" }},
			{name: "effort_hint_off", mutate: func(d *Descriptor) { d.EffortHint = "off" }},
			{name: "web_only", mutate: func(d *Descriptor) { d.WebOnly = true }},
			{name: "tool_restriction", mutate: func(d *Descriptor) { d.ToolRestriction = &turn.ToolRestriction{Allowed: []string{"read_file"}} }},
		}
		for _, tc := range cases {
			in := base
			tc.mutate(&in)
			if CanSteer(&base, &in) {
				t.Fatalf("CanSteer(%s mismatch) = true, want false", tc.name)
			}
			if !CanInterrupt(&base, &in) {
				t.Fatalf("CanInterrupt(%s mismatch) = false, want true", tc.name)
			}
		}
	})

	t.Run("non-owner cannot steer or interrupt another principal", func(t *testing.T) {
		t.Parallel()
		otherTrusted := base
		otherTrusted.PrincipalID = "trusted-2"
		otherTrusted.PrincipalClass = string(principal.ClassTrusted)
		otherPublic := base
		otherPublic.PrincipalID = "public-1"
		otherPublic.PrincipalClass = string(principal.ClassPublic)

		if CanSteer(&base, &otherTrusted) || CanInterrupt(&base, &otherTrusted) {
			t.Fatal("trusted principal must not steer or interrupt owner")
		}
		if CanSteer(&base, &otherPublic) || CanInterrupt(&base, &otherPublic) {
			t.Fatal("public principal must not steer or interrupt owner")
		}
		if !CanSteer(&otherTrusted, &base) || !CanInterrupt(&otherTrusted, &base) {
			t.Fatal("owner must be able to steer or interrupt trusted turn")
		}
	})
}
