package telegram

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
)

func TestBuildToolCardHandlesLargeAndMediumAskCards(t *testing.T) {
	t.Parallel()

	adapter := &Adapter{
		cfg: &Config{MaxAttachmentBytes: 256 * 1024},
	}
	def := auraagent.Definition{ID: "aura", Name: "Aura"}
	digest := strings.Repeat("b", 64)

	t.Run("2500-char exec command with Ask", func(t *testing.T) {
		longCmd := "echo " + strings.Repeat("c", 2500)
		fullArgs := "command: " + longCmd
		prompt := &approval.Prompt{
			ToolName:         "exec",
			ToolVersion:      "v1",
			SessionID:        "sess-1",
			PrincipalID:      "local-owner",
			Arguments:        fullArgs[:1000],
			ArgumentsDigest:  digest,
			FullArguments:    fullArgs,
			FullViewRequired: true,
			Ask: &ask.Card{
				Title:           "Run a command on this computer?",
				Detail:          "node: this computer\nfolder: default workspace\ncwd: (default)\nnetwork: off\ncommand: " + strings.Repeat("c", 1900) + "…",
				Says:            "Running the build script now.",
				DetailTruncated: true,
			},
		}
		built, err := adapter.buildToolCard(prompt, &def, false, "")
		if err != nil {
			t.Fatalf("buildToolCard failed: %v", err)
		}
		if utf16Len(built.text) > captionLimit {
			t.Fatalf("caption utf16 len = %d, want <= %d", utf16Len(built.text), captionLimit)
		}
		if len(built.fileBody) == 0 || !strings.Contains(string(built.fileBody), longCmd) {
			t.Fatal("expected full arguments attachment to contain full command")
		}
	})

	t.Run("1800-rune ask detail fits cleanly", func(t *testing.T) {
		detail := strings.Repeat("d", 1800)
		prompt := &approval.Prompt{
			ToolName:        "write_file",
			ToolVersion:     "v1",
			SessionID:       "sess-2",
			PrincipalID:     "local-owner",
			Arguments:       `{"path":"note.md","content":"` + detail + `"}`,
			ArgumentsDigest: digest,
			Ask: &ask.Card{
				Title:  "Change note.md?",
				Detail: detail,
				Says:   "Saving the drafted note.",
			},
		}
		built, err := adapter.buildToolCard(prompt, &def, false, "")
		if err != nil {
			t.Fatalf("buildToolCard failed: %v", err)
		}
		if utf16Len(built.text) > messageLimit {
			t.Fatalf("text utf16 len = %d, want <= %d", utf16Len(built.text), messageLimit)
		}
	})

	t.Run("2000-rune detail plus 2000-rune more promotes cleanly to document", func(t *testing.T) {
		detail := strings.Repeat("x", 2000)
		more := "and 2 more settings: " + strings.Repeat("y", 1970)
		prompt := &approval.Prompt{
			ToolName:        "write_file",
			ToolVersion:     "v1",
			SessionID:       "sess-3",
			PrincipalID:     "local-owner",
			Arguments:       `{"path":"doc.md","content":"` + detail + `"}`,
			ArgumentsDigest: digest,
			Ask: &ask.Card{
				Title:  "Change doc.md?",
				Detail: detail,
				More:   more,
			},
		}
		built, err := adapter.buildToolCard(prompt, &def, false, "")
		if err != nil {
			t.Fatalf("buildToolCard failed: %v", err)
		}
		if utf16Len(built.text) > captionLimit {
			t.Fatalf("caption utf16 len = %d, want <= %d", utf16Len(built.text), captionLimit)
		}
		if len(built.fileBody) == 0 {
			t.Fatal("expected oversized non-FullViewRequired ask card to promote to document attachment")
		}
	})
}
