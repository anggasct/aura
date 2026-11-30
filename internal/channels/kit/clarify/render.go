package clarify

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/durable"
)

const (
	DoneButtonLabel       = "Done ✓"
	OtherButtonLabel      = "Other (type reply)"
	CancelButtonLabel     = "Cancel"
	MaxClosedSummaryRunes = 1900
)

type RenderedButton struct {
	Label        string
	CallbackData string
	Recommended  bool
	Selected     bool
}

type RenderedPrompt struct {
	Text             string
	OptionButtons    []RenderedButton
	ShowDone         bool
	DoneCallback     string
	OtherCallback    string
	CancelCallback   string
	AwaitingFreeText bool
}

type draftAnswer struct {
	Selected  []string `json:"selected,omitempty"`
	OtherText string   `json:"other_text,omitempty"`
}

func RenderPrompt(rec *durable.PendingClarification) (RenderedPrompt, error) {
	if rec == nil {
		return RenderedPrompt{}, errors.New("clarification record is required")
	}
	var questions []durable.ClarificationQuestion
	if err := json.Unmarshal([]byte(rec.QuestionsJSON), &questions); err != nil || len(questions) == 0 {
		return RenderedPrompt{}, errors.New("invalid clarification questions")
	}
	if rec.CurrentIndex < 0 || rec.CurrentIndex >= len(questions) {
		return RenderedPrompt{}, errors.New("clarification current_index out of range")
	}
	drafts := map[string]draftAnswer{}
	if rec.DraftAnswersJSON != "" && rec.DraftAnswersJSON != "{}" {
		_ = json.Unmarshal([]byte(rec.DraftAnswersJSON), &drafts)
	}

	q := questions[rec.CurrentIndex]
	selected := drafts[q.ID].Selected

	var b strings.Builder
	if len(questions) == 1 {
		b.WriteString("[Question]\n")
	} else {
		fmt.Fprintf(&b, "[Question %d/%d]\n", rec.CurrentIndex+1, len(questions))
	}
	b.WriteString(q.Prompt)

	hasDescriptions := false
	for _, opt := range q.Options {
		if opt.Description != "" {
			hasDescriptions = true
			break
		}
	}
	if hasDescriptions {
		b.WriteString("\n")
		for _, opt := range q.Options {
			if opt.Description != "" {
				fmt.Fprintf(&b, "\n• %s — %s", opt.Label, opt.Description)
			}
		}
	}
	if q.MultiSelect {
		b.WriteString("\n\nSelect one or more options, then tap Done.")
	}
	if rec.AwaitingFreeText {
		b.WriteString("\n\nReply with your custom answer in this chat, or tap Cancel.")
	}

	op := durable.ClarificationOpSelect
	if q.MultiSelect {
		op = durable.ClarificationOpToggle
	}
	buttons := make([]RenderedButton, 0, len(q.Options))
	for i, opt := range q.Options {
		cb, err := FormatCallback(rec.TokenID, op, rec.CurrentIndex, i)
		if err != nil {
			return RenderedPrompt{}, err
		}
		isSelected := slices.Contains(selected, opt.Label)
		label := formatOptionLabel(opt.Label, opt.Recommended, q.MultiSelect, isSelected)
		buttons = append(buttons, RenderedButton{
			Label:        label,
			CallbackData: cb,
			Recommended:  opt.Recommended,
			Selected:     isSelected,
		})
	}

	var doneCB string
	if q.MultiSelect {
		var err error
		doneCB, err = FormatCallback(rec.TokenID, durable.ClarificationOpDone, rec.CurrentIndex, 0)
		if err != nil {
			return RenderedPrompt{}, err
		}
	}
	otherCB, err := FormatCallback(rec.TokenID, durable.ClarificationOpOther, rec.CurrentIndex, 0)
	if err != nil {
		return RenderedPrompt{}, err
	}
	cancelCB, err := FormatCallback(rec.TokenID, durable.ClarificationOpCancel, 0, 0)
	if err != nil {
		return RenderedPrompt{}, err
	}

	return RenderedPrompt{
		Text:             b.String(),
		OptionButtons:    buttons,
		ShowDone:         q.MultiSelect,
		DoneCallback:     doneCB,
		OtherCallback:    otherCB,
		CancelCallback:   cancelCB,
		AwaitingFreeText: rec.AwaitingFreeText,
	}, nil
}

func RenderClosedSummary(rec *durable.PendingClarification) string {
	if rec == nil {
		return "[Question] Closed"
	}
	var b strings.Builder
	b.WriteString("[Question] ")
	switch rec.State {
	case durable.ClarificationStateAnswered:
		b.WriteString("Answered")
		if res, ok := durable.DecodeClarificationResolution([]byte(rec.ResolutionJSON)); ok && len(res.Answers) > 0 {
			for _, ans := range res.Answers {
				choice := strings.Join(ans.Selected, ", ")
				if ans.OtherText != "" {
					if choice != "" {
						choice += "; "
					}
					choice += ans.OtherText
				}
				fmt.Fprintf(&b, "\n• %s: %s", ans.Prompt, choice)
			}
		}
	case durable.ClarificationStateFreeText:
		b.WriteString("Answered via reply")
	case durable.ClarificationStateCancelled:
		b.WriteString("Cancelled")
	case durable.ClarificationStateExpired:
		b.WriteString("Expired")
	default:
		b.WriteString("Closed")
	}
	return truncateRunes(b.String(), MaxClosedSummaryRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	runes := []rune(s)
	return string(runes[:maxRunes-1]) + "…"
}

func formatOptionLabel(label string, recommended, multiSelect, selected bool) string {
	if multiSelect {
		prefix := "☐ "
		if selected {
			prefix = "☑ "
		}
		if recommended {
			return prefix + "⭐ " + label
		}
		return prefix + label
	}
	if recommended {
		return "⭐ " + label
	}
	return label
}
