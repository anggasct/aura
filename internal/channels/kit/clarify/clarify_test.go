package clarify_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/platform/durable"
)

const sampleToken = "abcdefghijklmnopqrstuvwxyz"

func TestCallbackFormatParseAndIsolation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		op   string
		q    int
		opt  int
		want string
	}{
		{durable.ClarificationOpSelect, 0, 1, "aq:" + sampleToken + ":o0.1"},
		{durable.ClarificationOpToggle, 3, 4, "aq:" + sampleToken + ":t3.4"},
		{durable.ClarificationOpDone, 2, 0, "aq:" + sampleToken + ":d2"},
		{durable.ClarificationOpOther, 1, 0, "aq:" + sampleToken + ":f1"},
		{durable.ClarificationOpCancel, 0, 0, "aq:" + sampleToken + ":x"},
	}
	for _, tc := range cases {
		got, err := kitclarify.FormatCallback(sampleToken, tc.op, tc.q, tc.opt)
		if err != nil {
			t.Fatalf("FormatCallback(%s): %v", tc.op, err)
		}
		if got != tc.want {
			t.Fatalf("FormatCallback(%s) = %q, want %q", tc.op, got, tc.want)
		}
		if len(got) > kitclarify.MaxCallbackBytes {
			t.Fatalf("callback %q len = %d > %d", got, len(got), kitclarify.MaxCallbackBytes)
		}
		parsed, ok := kitclarify.ParseCallback(got)
		if !ok {
			t.Fatalf("ParseCallback(%q) = false, want true", got)
		}
		if parsed.TokenID != sampleToken || parsed.Op != tc.op || parsed.QuestionIndex != tc.q || parsed.OptionIndex != tc.opt {
			t.Fatalf("ParseCallback(%q) = %+v", got, parsed)
		}
	}

	rejected := []string{
		"",
		"ad:" + sampleToken + ":a",
		"aura:approve:tok:sig",
		"aq:short:x",
		"aq:" + sampleToken + ":o4.0",
		"aq:" + sampleToken + ":o0.5",
		"aq:" + sampleToken + ":o+0.0",
		"aq:" + sampleToken + ":d00",
		"aq:" + sampleToken + ":z",
	}
	for _, raw := range rejected {
		if _, ok := kitclarify.ParseCallback(raw); ok {
			t.Fatalf("ParseCallback(%q) = true, want false", raw)
		}
	}
}

func TestRenderPromptAndClosedSummary(t *testing.T) {
	t.Parallel()
	qs, err := json.Marshal([]durable.ClarificationQuestion{
		{
			ID:     "q1",
			Prompt: "Which repo?",
			Options: []durable.ClarificationOption{
				{Label: "aura", Description: "Main Go repo", Recommended: true},
				{Label: "vault"},
			},
		},
		{
			ID:          "q2",
			Prompt:      "Which checks?",
			MultiSelect: true,
			Options: []durable.ClarificationOption{
				{Label: "tests", Recommended: true},
				{Label: "lint"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	rec := &durable.PendingClarification{
		TokenID:          sampleToken,
		QuestionsJSON:    string(qs),
		DraftAnswersJSON: `{"q2":{"selected":["tests"]}}`,
		CurrentIndex:     1,
		AwaitingFreeText: true,
		State:            durable.ClarificationStatePending,
	}
	rendered, err := kitclarify.RenderPrompt(rec)
	if err != nil {
		t.Fatalf("RenderPrompt: %v", err)
	}
	if !strings.Contains(rendered.Text, "[Question 2/2]") || !strings.Contains(rendered.Text, "Reply with your custom answer") {
		t.Fatalf("unexpected text:\n%s", rendered.Text)
	}
	if !rendered.ShowDone || len(rendered.OptionButtons) != 2 {
		t.Fatalf("unexpected buttons: %+v", rendered)
	}
	if !strings.HasPrefix(rendered.OptionButtons[0].Label, "☑ ⭐ ") || !strings.HasPrefix(rendered.OptionButtons[1].Label, "☐ ") {
		t.Fatalf("unexpected labels: %+v", rendered.OptionButtons)
	}

	resRaw, _ := (&durable.ClarificationResolution{
		Status:  durable.ClarificationStateAnswered,
		Answers: []durable.ClarificationAnswer{{ID: "q1", Prompt: "Which repo?", Selected: []string{"aura"}}},
	}).Encode()
	rec.State = durable.ClarificationStateAnswered
	rec.ResolutionJSON = string(resRaw)
	summary := kitclarify.RenderClosedSummary(rec)
	if !strings.Contains(summary, "[Question] Answered") || !strings.Contains(summary, "aura") {
		t.Fatalf("unexpected closed summary:\n%s", summary)
	}

	longText := strings.Repeat("é", 2000)
	longRes, err := (&durable.ClarificationResolution{
		Status: durable.ClarificationStateAnswered,
		Answers: []durable.ClarificationAnswer{
			{ID: "q1", Prompt: "Q1", OtherText: longText},
			{ID: "q2", Prompt: "Q2", OtherText: longText},
			{ID: "q3", Prompt: "Q3", OtherText: longText},
			{ID: "q4", Prompt: "Q4", OtherText: longText},
		},
	}).Encode()
	if err != nil {
		t.Fatalf("encode long resolution: %v", err)
	}
	rec.ResolutionJSON = string(longRes)
	capped := kitclarify.RenderClosedSummary(rec)
	if got := utf8.RuneCountInString(capped); got > kitclarify.MaxClosedSummaryRunes {
		t.Fatalf("capped summary runes = %d, want <= %d", got, kitclarify.MaxClosedSummaryRunes)
	}
	if !strings.HasSuffix(capped, "…") {
		t.Fatalf("capped summary missing ellipsis suffix")
	}
}
