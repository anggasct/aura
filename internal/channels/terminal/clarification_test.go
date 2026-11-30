package terminal

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
)

func TestTerminalClarificationBridgeSingleMultiOtherAndCancel(t *testing.T) {
	t.Parallel()
	questions := []durable.ClarificationQuestion{
		{
			ID:     "q1",
			Prompt: "Which repo?",
			Options: []durable.ClarificationOption{
				{Label: "aura", Recommended: true},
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
				{Label: "bench"},
			},
		},
		{
			ID:     "q3",
			Prompt: "Any extra note?",
			Options: []durable.ClarificationOption{
				{Label: "none", Recommended: true},
				{Label: "detailed"},
			},
		},
	}

	t.Run("answers single, multi comma-separated, and other custom text", func(t *testing.T) {
		t.Parallel()
		bridge := NewClarificationBridge()
		lines := make(chan readLineResult, 4)
		lines <- readLineResult{line: "1"}
		lines <- readLineResult{line: "1, 3"}
		lines <- readLineResult{line: "o"}
		lines <- readLineResult{line: "keep diff small"}

		var out strings.Builder
		go func() {
			<-bridge.readyCh()
			ask := bridge.take()
			serveClarificationPrompt(t.Context(), ask, func(s string) { out.WriteString(s) }, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions, Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Status != durable.ClarificationStateAnswered || len(res.Answers) != 3 {
			t.Fatalf("res = %+v", res)
		}
		if !slices.Equal(res.Answers[0].Selected, []string{"aura"}) {
			t.Fatalf("q1 = %+v", res.Answers[0])
		}
		if !slices.Equal(res.Answers[1].Selected, []string{"tests", "bench"}) {
			t.Fatalf("q2 = %+v", res.Answers[1])
		}
		if res.Answers[2].OtherText != "keep diff small" {
			t.Fatalf("q3 = %+v", res.Answers[2])
		}
		if !strings.Contains(out.String(), "[Question 1/3]") || !strings.Contains(out.String(), "(Recommended)") {
			t.Fatalf("rendered output missing header/recommended:\n%s", out.String())
		}
	})

	t.Run("cancel resolves cancelled", func(t *testing.T) {
		t.Parallel()
		bridge := NewClarificationBridge()
		lines := make(chan readLineResult, 1)
		lines <- readLineResult{line: "c"}

		go func() {
			<-bridge.readyCh()
			ask := bridge.take()
			serveClarificationPrompt(t.Context(), ask, func(string) {}, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions[:1], Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Status != durable.ClarificationStateCancelled {
			t.Fatalf("status = %s, want cancelled", res.Status)
		}
	})
}
