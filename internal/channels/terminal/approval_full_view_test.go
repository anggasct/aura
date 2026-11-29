package terminal

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestRenderApprovalCardFullViewDoesNotTruncateAt64Lines(t *testing.T) {
	digest := strings.Repeat("a", 64)
	previewDigest := strings.Repeat("b", 64)
	body := strings.Repeat("line-of-text ", 400)
	fullArgs := "path: notes.txt\ncontent: " + body
	card := &ApprovalCard{
		ToolName:         "write_file",
		ToolVersion:      tools.Version,
		SessionID:        "sess-1",
		PrincipalID:      "owner",
		Arguments:        "path: notes.txt\ncontent: line-of-text ...[see full view]",
		ArgumentsDigest:  digest,
		PreviewDigest:    previewDigest,
		FullArguments:    fullArgs,
		FullViewRequired: true,
		ReasonCode:       approval.ReasonUntrustedInput,
		TaintSource:      "web_fetch",
	}

	for _, width := range []int{0, 80} {
		rendered := renderApprovalCard(card, width)
		flat := rendered
		if width > 0 {
			flat = strings.ReplaceAll(rendered, "\n", "")
		}
		for _, want := range []string{
			"approval required: write_file@v1",
			approval.UntrustedInputNotice,
			"came in through: web_fetch",
			"path: notes.txt",
			"arguments_sha256: " + digest,
			"preview_sha256: " + previewDigest,
			"approve exactly this request? [y/N]",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("width=%d missing %q", width, want)
			}
		}
		if strings.Contains(rendered, "...[see full view]") {
			t.Errorf("width=%d showed truncated summary instead of FullArguments", width)
		}
		if width == 80 {
			lineCount := strings.Count(rendered, "\n") + 1
			if lineCount <= 64 {
				t.Errorf("width=80 lineCount = %d, want > 64 (proving no 64-line clipping)", lineCount)
			}
			if strings.HasPrefix(rendered, "…") {
				t.Error("width=80 dropped the top of the card")
			}
		}
	}
}

func TestApprovalBridgeDecideRejectsMalformedFullViewCard(t *testing.T) {
	bridge := NewApprovalBridge()
	validDigest := strings.Repeat("a", 64)
	cases := []struct {
		name string
		card *ApprovalCard
	}{
		{name: "missing full arguments", card: &ApprovalCard{ToolName: "write_file", FullViewRequired: true, ArgumentsDigest: validDigest}},
		{name: "invalid arguments digest", card: &ApprovalCard{ToolName: "write_file", FullViewRequired: true, FullArguments: "path: a", ArgumentsDigest: "bad"}},
		{name: "invalid preview digest", card: &ApprovalCard{ToolName: "write_file", FullViewRequired: true, FullArguments: "path: a", ArgumentsDigest: validDigest, PreviewDigest: "bad"}},
		{name: "full arguments over limit", card: &ApprovalCard{ToolName: "write_file", FullViewRequired: true, FullArguments: strings.Repeat("a", tools.ApprovalFullViewLimit+1), ArgumentsDigest: validDigest}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			accepted, err := bridge.Decide(t.Context(), tc.card)
			if err == nil || accepted {
				t.Fatalf("Decide = (%v, %v), want error without prompting", accepted, err)
			}
		})
	}
	if limit := ApprovalFullViewLimit(bridge); limit == nil || limit("any") != tools.ApprovalFullViewLimit {
		t.Fatalf("ApprovalFullViewLimit(bridge) != %d", tools.ApprovalFullViewLimit)
	}
	if ApprovalFullViewLimit(nil) != nil {
		t.Fatal("ApprovalFullViewLimit(nil) != nil")
	}
}
