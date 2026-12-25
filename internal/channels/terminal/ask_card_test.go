package terminal

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
)

func TestRenderApprovalCardDisplaysAskSummaryAndPreservesExactArguments(t *testing.T) {
	t.Parallel()

	rendered := renderApprovalCard(&ApprovalCard{
		ToolName:        "exec",
		ToolVersion:     "v1",
		SessionID:       "sess-1",
		PrincipalID:     "local-owner",
		Arguments:       `{"command":"echo hi"}`,
		ArgumentsDigest: strings.Repeat("a", 64),
		Ask: &ask.Card{
			Title:  "Run a command on this computer?",
			Detail: "command: echo hi\ncwd: (default)\nfolder: default workspace\nnode: this computer\nnetwork: off",
			Says:   "Running a quick echo check.",
			From:   "chat sess-1",
		},
	}, 0)

	for _, want := range []string{
		"Run a command on this computer?",
		"Aura says: 'Running a quick echo check.'",
		"from: chat sess-1",
		"command: echo hi",
		`{"command":"echo hi"}`,
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("terminal approval card missing %q:\n%s", want, rendered)
		}
	}

	tainted := renderApprovalCard(&ApprovalCard{
		ToolName:    "exec",
		ToolVersion: "v1",
		SessionID:   "sess-1",
		PrincipalID: "local-owner",
		Arguments:   `{"command":"echo hi"}`,
		Ask: &ask.Card{
			Title:   "Run a command on this computer?",
			Detail:  "command: echo hi",
			Says:    "Should stay hidden.",
			Outside: true,
		},
	}, 0)
	if strings.Contains(tainted, "Aura says:") || strings.Contains(tainted, "Should stay hidden") {
		t.Errorf("terminal tainted card leaked Says:\n%s", tainted)
	}
}
