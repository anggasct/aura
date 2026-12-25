package approval

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
)

func TestRenderCardUsesAskTitleDetailSaysAndEvery(t *testing.T) {
	t.Parallel()

	rendered := RenderCard(&Prompt{
		ToolName:    "exec",
		ToolVersion: "v1",
		SessionID:   "sess-1",
		PrincipalID: "discord:42",
		Arguments:   `{"command":"ls"}`,
		Ask: &ask.Card{
			Title:  "Run a command on home-server?",
			Detail: "command: ls\ncwd: /srv\nfolder: main\nnode: home-server\nnetwork: off",
			More:   "and 1 more setting: shell=sh",
			Says:   "Checking files before deploy.",
			Every:  "Let discord:42 use exec with helper without asking for 7 days",
		},
	}, CardOptions{ShowStanding: true})

	for _, want := range []string{
		"Run a command on home-server?",
		"Aura says: 'Checking files before deploy.'",
		"Let discord:42 use exec with helper without asking for 7 days",
		"command: ls",
		"and 1 more setting: shell=sh",
	} {
		if !strings.Contains(rendered.Text, want) {
			t.Errorf("rendered card missing %q:\n%s", want, rendered.Text)
		}
	}

	tainted := RenderCard(&Prompt{
		ToolName:    "exec",
		ToolVersion: "v1",
		SessionID:   "sess-2",
		PrincipalID: principal.OwnerID,
		Arguments:   `{"command":"ls"}`,
		Ask: &ask.Card{
			Title:   "Run a command on this computer?",
			Detail:  "command: ls",
			Says:    "Injected text must never show.",
			Outside: true,
		},
	}, CardOptions{})
	if strings.Contains(tainted.Text, "Aura says:") || strings.Contains(tainted.Text, "Injected text") {
		t.Errorf("tainted card leaked Says:\n%s", tainted.Text)
	}

	noStanding := RenderCard(&Prompt{
		ToolName:    "exec",
		ToolVersion: "v1",
		SessionID:   "sess-3",
		PrincipalID: principal.OwnerID,
		Arguments:   `{"command":"ls"}`,
		Ask: &ask.Card{
			Title:  "Run a command on this computer?",
			Detail: "command: ls",
			Every:  "Let discord:42 use exec with helper without asking for 7 days",
		},
	}, CardOptions{ShowStanding: false})
	if strings.Contains(noStanding.Text, "without asking") {
		t.Errorf("card without ShowStanding leaked Every:\n%s", noStanding.Text)
	}
}
