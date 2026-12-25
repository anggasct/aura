package discord

import (
	"strings"
	"testing"
	"unicode/utf8"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
)

func TestBuildToolCardHandlesLargeAndMediumAskCards(t *testing.T) {
	t.Parallel()

	adapter := &Adapter{
		cfg: &Config{MaxAttachmentBytes: 256 * 1024},
	}
	def := auraagent.Definition{ID: "aura", Name: "Aura"}
	digest := strings.Repeat("a", 64)

	t.Run("2500-char exec command with Ask", func(t *testing.T) {
		longCmd := "echo " + strings.Repeat("c", 2500)
		fullArgs := "command: " + longCmd
		prompt := &ApprovalPrompt{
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
		if utf8.RuneCountInString(built.content) > discordMessageLimit {
			t.Fatalf("content len = %d runes, want <= %d", utf8.RuneCountInString(built.content), discordMessageLimit)
		}
		if len(built.fileBody) == 0 || !strings.Contains(string(built.fileBody), longCmd) {
			t.Fatal("expected full arguments attachment to contain full command")
		}
	})

	t.Run("1800-rune ask detail fits cleanly", func(t *testing.T) {
		detail := strings.Repeat("d", 1800)
		prompt := &ApprovalPrompt{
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
		if utf8.RuneCountInString(built.content) > discordMessageLimit {
			t.Fatalf("content len = %d runes, want <= %d", utf8.RuneCountInString(built.content), discordMessageLimit)
		}
	})

	t.Run("1800-rune ask detail with long header promotes cleanly to attachment", func(t *testing.T) {
		detail := strings.Repeat("d", 1800)
		prompt := &ApprovalPrompt{
			ToolName:        "write_file",
			ToolVersion:     "v1",
			SessionID:       "sess-2b",
			PrincipalID:     "local-owner",
			Arguments:       `{"path":"note.md","content":"` + detail + `"}`,
			ArgumentsDigest: digest,
			Ask: &ask.Card{
				Title:  "Change note.md?",
				Detail: detail,
				Says:   strings.Repeat("s", 180),
				From:   "Requested by Helper",
			},
		}
		built, err := adapter.buildToolCard(prompt, &def, true, "")
		if err != nil {
			t.Fatalf("buildToolCard failed: %v", err)
		}
		if utf8.RuneCountInString(built.content) > discordMessageLimit {
			t.Fatalf("content len = %d runes, want <= %d", utf8.RuneCountInString(built.content), discordMessageLimit)
		}
		if len(built.fileBody) == 0 {
			t.Fatal("expected oversized non-FullViewRequired ask card to promote to attachment")
		}
	})

	t.Run("2000-rune detail plus 2000-rune more promotes cleanly", func(t *testing.T) {
		detail := strings.Repeat("x", 2000)
		more := "and 2 more settings: " + strings.Repeat("y", 1970)
		prompt := &ApprovalPrompt{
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
		if utf8.RuneCountInString(built.content) > discordMessageLimit {
			t.Fatalf("content len = %d runes, want <= %d", utf8.RuneCountInString(built.content), discordMessageLimit)
		}
		if !strings.Contains(built.content, "...[see full view]") {
			t.Errorf("expected truncation marker in content:\n%s", built.content)
		}
		if len(built.fileBody) == 0 {
			t.Fatal("expected full arguments attachment")
		}
	})
}
