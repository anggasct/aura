package status

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

const (
	MarkerSkipped = "⊘"
	MarkerPending = "○"

	TelegramMaxChecklistRunes = 4096
	DiscordMaxChecklistRunes  = 2000
)

func RenderChecklist(update *runtimechannelhost.ChecklistUpdate, maxRunes int, vault *secret.Vault) string {
	if update == nil {
		return defaultWorkingText
	}
	var b strings.Builder
	title := strings.TrimSpace(update.Title)
	if title != "" {
		b.WriteString(title)
		if update.State != "" {
			b.WriteString(" [")
			b.WriteString(update.State)
			b.WriteString("]")
		}
		b.WriteByte('\n')
	}
	focus := strings.TrimSpace(update.Focus)
	if focus != "" {
		b.WriteString("Focus: ")
		b.WriteString(focus)
		b.WriteByte('\n')
	}
	for i := range update.Steps {
		step := &update.Steps[i]
		b.WriteString(checklistGlyph(step.Status))
		b.WriteByte(' ')
		b.WriteString(strings.TrimSpace(step.Title))
		if owner := strings.TrimSpace(step.OwnerWorker); owner != "" {
			b.WriteString(" [")
			b.WriteString(owner)
			b.WriteString("]")
		}
		b.WriteByte('\n')
	}
	meta := make([]string, 0, 2)
	if update.ActiveWorkers > 0 {
		meta = append(meta, fmt.Sprintf("Workers: %d active", update.ActiveWorkers))
	}
	if v := strings.ToUpper(strings.TrimSpace(update.Verification)); v != "" && v != "PENDING" {
		meta = append(meta, "Verification: "+v)
	}
	if len(meta) > 0 {
		b.WriteString(strings.Join(meta, " | "))
		b.WriteByte('\n')
	}
	if pending := strings.TrimSpace(update.PendingAction); pending != "" {
		b.WriteString("Pending: ")
		b.WriteString(pending)
		b.WriteByte('\n')
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		text = defaultWorkingText
	}
	text = secret.RedactSensitive(text, vault)
	if maxRunes > 0 && utf8.RuneCountInString(text) > maxRunes {
		runes := []rune(text)
		if maxRunes <= 3 {
			return string(runes[:maxRunes])
		}
		return string(runes[:maxRunes-3]) + "..."
	}
	return text
}

func checklistGlyph(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "in_progress":
		return MarkerRunning
	case "done":
		return MarkerDone
	case "failed":
		return MarkerFailed
	case "skipped":
		return MarkerSkipped
	default:
		return MarkerPending
	}
}
