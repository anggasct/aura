package app

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
)

func TestSecurityChatCommandsOwnerDirectOnly(t *testing.T) {
	t.Parallel()
	for _, channel := range []string{principal.ChannelTelegram, principal.ChannelDiscord} {
		owner := chatSender{channel: channel, class: principal.ClassOwner, direct: true}
		t.Run(channel+" owner direct slash commands", func(t *testing.T) {
			rig := newChatRigE2E(t)

			statusLines := rig.say(t, owner, "/security status")
			joined := strings.Join(statusLines, "\n")
			if !strings.Contains(joined, "approval_mode: auto_safe") || !strings.Contains(joined, "sandbox_mode: enforce") {
				t.Fatalf("initial /security status = %q", joined)
			}

			approvalLines := rig.say(t, owner, "/security approval bypass")
			joined = strings.Join(approvalLines, "\n")
			if !strings.Contains(joined, "approval_mode: bypass") || !strings.Contains(joined, "approval_source: override") {
				t.Fatalf("/security approval bypass = %q", joined)
			}

			sandboxLines := rig.say(t, owner, "/security sandbox none")
			joined = strings.Join(sandboxLines, "\n")
			if !strings.Contains(joined, "sandbox_mode: none") || !strings.Contains(joined, "sandbox_source: override") {
				t.Fatalf("/security sandbox none = %q", joined)
			}

			resetLines := rig.say(t, owner, "/security reset")
			joined = strings.Join(resetLines, "\n")
			if !strings.Contains(joined, "approval_mode: auto_safe") || !strings.Contains(joined, "sandbox_mode: enforce") || !strings.Contains(joined, "approval_source: config") {
				t.Fatalf("/security reset = %q", joined)
			}
		})

		t.Run(channel+" refuses group and non-owner", func(t *testing.T) {
			rig := newChatRigE2E(t)
			groupOwner := chatSender{channel: channel, class: principal.ClassOwner, direct: false}
			if got := strings.Join(rig.say(t, groupOwner, "/security approval bypass"), "\n"); strings.Contains(got, "approval_mode: bypass") {
				t.Fatalf("group owner /security succeeded: %q", got)
			}
			guest := chatSender{channel: channel, class: principal.ClassTrusted, direct: true}
			if got := strings.Join(rig.say(t, guest, "/security approval bypass"), "\n"); strings.Contains(got, "approval_mode: bypass") {
				t.Fatalf("guest /security succeeded: %q", got)
			}
		})
	}
}
