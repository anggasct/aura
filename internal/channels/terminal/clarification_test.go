package terminal

import (
	"errors"
	"io"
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
			_ = serveClarificationPrompt(t.Context(), ask, func(s string) error { out.WriteString(s); return nil }, lines)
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
			_ = serveClarificationPrompt(t.Context(), ask, func(string) error { return nil }, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions[:1], Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Status != durable.ClarificationStateCancelled {
			t.Fatalf("status = %s, want cancelled", res.Status)
		}
	})

	t.Run("real readLines with ack handles multi-question and subsequent turn without deadlock", func(t *testing.T) {
		t.Parallel()
		bridge := NewClarificationBridge()
		lines, _, _, stop := readLines(t.Context(), strings.NewReader("1\n1,2\no\ncustom note\nnext-turn-line\n"), 4096, nil)
		defer stop()

		served := make(chan struct{})
		go func() {
			defer close(served)
			<-bridge.readyCh()
			ask := bridge.take()
			_ = serveClarificationPrompt(t.Context(), ask, func(string) error { return nil }, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions, Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		<-served
		if res.Status != durable.ClarificationStateAnswered || len(res.Answers) != 3 {
			t.Fatalf("res = %+v", res)
		}
		select {
		case next := <-lines:
			if next.ack != nil {
				close(next.ack)
			}
			if next.line != "next-turn-line" {
				t.Fatalf("next line = %q, want %q", next.line, "next-turn-line")
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out reading subsequent line after clarification")
		}
	})

	t.Run("real readLines EOF cancels cleanly", func(t *testing.T) {
		t.Parallel()
		bridge := NewClarificationBridge()
		lines, _, _, stop := readLines(t.Context(), strings.NewReader(""), 4096, nil)
		defer stop()

		go func() {
			<-bridge.readyCh()
			ask := bridge.take()
			_ = serveClarificationPrompt(t.Context(), ask, func(string) error { return nil }, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions[:1], Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Status != durable.ClarificationStateCancelled {
			t.Fatalf("status on EOF = %s, want cancelled", res.Status)
		}
	})

	t.Run("timeout exits serveClarificationPrompt immediately without stealing future input", func(t *testing.T) {
		t.Parallel()
		bridge := NewClarificationBridge()
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		lines, _, _, stop := readLines(t.Context(), pr, 4096, func() { _ = pr.Close() })
		defer stop()

		served := make(chan struct{})
		go func() {
			defer close(served)
			<-bridge.readyCh()
			ask := bridge.take()
			_ = serveClarificationPrompt(t.Context(), ask, func(string) error { return nil }, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions[:1], Timeout: 25 * time.Millisecond})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Status != durable.ClarificationStateExpired {
			t.Fatalf("status on timeout = %s, want expired", res.Status)
		}
		select {
		case <-served:
		case <-time.After(2 * time.Second):
			t.Fatalf("serveClarificationPrompt did not exit on Ask timeout")
		}
		_, _ = io.WriteString(pw, "after-timeout\n")
		select {
		case next := <-lines:
			if next.ack != nil {
				close(next.ack)
			}
			if next.line != "after-timeout" {
				t.Fatalf("line after timeout = %q, want %q", next.line, "after-timeout")
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out reading line after timeout")
		}
	})

	t.Run("write error propagates and cancels ask cleanly", func(t *testing.T) {
		t.Parallel()
		bridge := NewClarificationBridge()
		lines := make(chan readLineResult)
		writeBoom := errors.New("tty broken pipe")
		errCh := make(chan error, 1)

		go func() {
			<-bridge.readyCh()
			ask := bridge.take()
			errCh <- serveClarificationPrompt(t.Context(), ask, func(string) error { return writeBoom }, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions[:1], Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Status != durable.ClarificationStateCancelled {
			t.Fatalf("status on write error = %s, want cancelled", res.Status)
		}
		if gotErr := <-errCh; !errors.Is(gotErr, writeBoom) {
			t.Fatalf("serveClarificationPrompt err = %v, want %v", gotErr, writeBoom)
		}
	})

	t.Run("other prompt reprompts on empty whitespace then accepts text", func(t *testing.T) {
		t.Parallel()
		bridge := NewClarificationBridge()
		lines := make(chan readLineResult, 3)
		lines <- readLineResult{line: "o"}
		lines <- readLineResult{line: "   "}
		lines <- readLineResult{line: "custom reply"}

		go func() {
			<-bridge.readyCh()
			ask := bridge.take()
			_ = serveClarificationPrompt(t.Context(), ask, func(string) error { return nil }, lines)
		}()

		res, err := bridge.Ask(t.Context(), durable.ClarificationPrompt{Questions: questions[:1], Timeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Status != durable.ClarificationStateAnswered || len(res.Answers) != 1 || res.Answers[0].OtherText != "custom reply" {
			t.Fatalf("res = %+v", res)
		}
	})
}

func TestParseClarificationLineAndRenderSanitization(t *testing.T) {
	t.Parallel()
	single := durable.ClarificationQuestion{
		ID:     "q1",
		Prompt: "Which\x1b[31m repo?",
		Options: []durable.ClarificationOption{
			{Label: "aura\x1b[0m", Description: "main\x07 repo", Recommended: true},
			{Label: "vault"},
		},
	}
	multi := durable.ClarificationQuestion{
		ID:          "q2",
		Prompt:      "Which checks?",
		MultiSelect: true,
		Options: []durable.ClarificationOption{
			{Label: "tests"},
			{Label: "lint"},
		},
	}

	rendered := renderClarificationQuestion(&single, 0, 1)
	if strings.Contains(rendered, "\x1b") || strings.Contains(rendered, "\x07") {
		t.Fatalf("rendered question contains unsanitized control sequences: %q", rendered)
	}

	cases := []struct {
		name      string
		q         *durable.ClarificationQuestion
		line      string
		wantSel   []string
		wantOther string
		wantWantO bool
		wantCanc  bool
		wantOK    bool
	}{
		{name: "single free text with comma", q: &single, line: "Use aura, not vault", wantOther: "Use aura, not vault", wantOK: true},
		{name: "single rejects multi numeric", q: &single, line: "1,2", wantOK: false},
		{name: "multi dedupes duplicate indices", q: &multi, line: "1, 1, 2", wantSel: []string{"tests", "lint"}, wantOK: true},
		{name: "rejects zero index", q: &single, line: "0", wantOK: false},
		{name: "rejects out of range index", q: &single, line: "9", wantOK: false},
		{name: "rejects trailing comma numeric", q: &multi, line: "1,", wantOK: false},
		{name: "rejects empty middle comma numeric", q: &multi, line: "1, , 2", wantOK: false},
		{name: "empty whitespace rejected", q: &single, line: "   ", wantOK: false},
		{name: "other trigger", q: &single, line: "O", wantWantO: true, wantOK: true},
		{name: "cancel trigger", q: &single, line: "c", wantCanc: true, wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sel, other, wantO, canc, ok := parseClarificationLine(tc.line, tc.q)
			if ok != tc.wantOK || canc != tc.wantCanc || wantO != tc.wantWantO || other != tc.wantOther || !slices.Equal(sel, tc.wantSel) {
				t.Fatalf("parseClarificationLine(%q) = (%v, %q, wantO=%v, canc=%v, ok=%v), want (%v, %q, wantO=%v, canc=%v, ok=%v)",
					tc.line, sel, other, wantO, canc, ok, tc.wantSel, tc.wantOther, tc.wantWantO, tc.wantCanc, tc.wantOK)
			}
		})
	}
}
