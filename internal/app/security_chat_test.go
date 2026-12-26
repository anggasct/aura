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
			if !strings.Contains(joined, "approval_mode: auto_safe") || !strings.Contains(joined, "sandbox_mode: enforce") || !strings.Contains(joined, "Ask about risky things") {
				t.Fatalf("initial /security status = %q", joined)
			}

			bypassLines := rig.say(t, owner, "/security approval bypass")
			joined = strings.Join(bypassLines, "\n")
			if strings.Contains(joined, "approval_mode: bypass") || !strings.Contains(joined, "Aura app") {
				t.Fatalf("expected /security approval bypass to be refused on %s, got %q", channel, joined)
			}

			sandboxLines := rig.say(t, owner, "/security sandbox none")
			joined = strings.Join(sandboxLines, "\n")
			if strings.Contains(joined, "sandbox_mode: none") || !strings.Contains(joined, "Aura app") {
				t.Fatalf("expected /security sandbox none to be refused on %s, got %q", channel, joined)
			}

			tightenLines := rig.say(t, owner, "/security approval strict")
			joined = strings.Join(tightenLines, "\n")
			if !strings.Contains(joined, "approval_mode: strict") || !strings.Contains(joined, "Ask about everything") {
				t.Fatalf("/security approval strict = %q", joined)
			}

			resetLines := rig.say(t, owner, "/security reset")
			joined = strings.Join(resetLines, "\n")
			if strings.Contains(joined, "approval_mode: auto_safe") || !strings.Contains(joined, "Aura app") {
				t.Fatalf("expected loosening /security reset to be refused on %s, got %q", channel, joined)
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
