package terminal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/durable"
)

type clarificationAsk struct {
	prompt  durable.ClarificationPrompt
	reply   chan durable.ClarificationResolution
	done    chan struct{}
	claimed bool
}

func (a *clarificationAsk) answer(res *durable.ClarificationResolution) {
	select {
	case a.reply <- *res:
	default:
	}
}

type ClarificationBridge struct {
	mu      sync.Mutex
	pending *clarificationAsk
	ready   chan struct{}
}

func NewClarificationBridge() *ClarificationBridge {
	return &ClarificationBridge{ready: make(chan struct{}, 1)}
}

func (b *ClarificationBridge) Ask(ctx context.Context, prompt durable.ClarificationPrompt) (durable.ClarificationResolution, error) {
	if ctx == nil {
		return durable.ClarificationResolution{}, fmt.Errorf("terminal: %w", errNilArgument("context"))
	}
	if len(prompt.Questions) == 0 {
		return durable.ClarificationResolution{}, errors.New("terminal: clarification prompt requires at least one question")
	}
	ask := &clarificationAsk{
		prompt: prompt,
		reply:  make(chan durable.ClarificationResolution, 1),
		done:   make(chan struct{}),
	}
	defer close(ask.done)
	b.mu.Lock()
	if b.pending != nil {
		b.mu.Unlock()
		return durable.ClarificationResolution{}, errors.New("terminal: another clarification is already pending")
	}
	b.pending = ask
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.pending == ask {
			b.pending = nil
		}
		b.mu.Unlock()
	}()
	select {
	case b.ready <- struct{}{}:
	default:
	}

	var timeoutCh <-chan time.Time
	if prompt.Timeout > 0 {
		timer := time.NewTimer(prompt.Timeout)
		defer timer.Stop()
		timeoutCh = timer.C
	}
	select {
	case res := <-ask.reply:
		return res, nil
	case <-timeoutCh:
		return durable.ClarificationResolution{
			Status:  durable.ClarificationStateExpired,
			Answers: []durable.ClarificationAnswer{},
		}, nil
	case <-ctx.Done():
		return durable.ClarificationResolution{
			Status:  durable.ClarificationStateCancelled,
			Answers: []durable.ClarificationAnswer{},
		}, ctx.Err()
	}
}

func (b *ClarificationBridge) readyCh() <-chan struct{} {
	return b.ready
}

func (b *ClarificationBridge) take() *clarificationAsk {
	b.mu.Lock()
	defer b.mu.Unlock()
	ask := b.pending
	if ask == nil || ask.claimed {
		return nil
	}
	ask.claimed = true
	return ask
}

func renderClarificationQuestion(q *durable.ClarificationQuestion, idx, total int) string {
	var b strings.Builder
	if total == 1 {
		b.WriteString("\n[Question]\n")
	} else {
		fmt.Fprintf(&b, "\n[Question %d/%d]\n", idx+1, total)
	}
	b.WriteString(sanitizeText(q.Prompt))
	b.WriteString("\n")
	for i, opt := range q.Options {
		fmt.Fprintf(&b, "  %d. %s", i+1, sanitizeText(opt.Label))
		if opt.Recommended {
			b.WriteString(" (Recommended)")
		}
		if opt.Description != "" {
			fmt.Fprintf(&b, " — %s", sanitizeText(opt.Description))
		}
		b.WriteString("\n")
	}
	b.WriteString("  O. Other (type custom answer)\n")
	b.WriteString("  C. Cancel\n")
	if q.MultiSelect {
		fmt.Fprintf(&b, "Select one or more (e.g. 1,3), O, or C: ")
	} else {
		fmt.Fprintf(&b, "Select (1-%d), O, or C: ", len(q.Options))
	}
	return b.String()
}

func parseClarificationLine(line string, q *durable.ClarificationQuestion) (selected []string, otherText string, wantOther, cancelled, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil, "", false, false, false
	}
	lower := strings.ToLower(trimmed)
	if lower == "c" || lower == "cancel" {
		return nil, "", false, true, true
	}
	if lower == "o" || lower == "other" {
		return nil, "", true, false, true
	}
	parts := strings.Split(trimmed, ",")
	nums := make([]int, 0, len(parts))
	allNonEmptyNumeric := true
	hasEmptySegment := false
	for _, p := range parts {
		seg := strings.TrimSpace(p)
		if seg == "" {
			hasEmptySegment = true
			continue
		}
		n, err := strconv.Atoi(seg)
		if err != nil {
			allNonEmptyNumeric = false
			break
		}
		nums = append(nums, n)
	}
	if allNonEmptyNumeric && len(nums) > 0 {
		if hasEmptySegment {
			return nil, "", false, false, false
		}
		if len(nums) > 1 && !q.MultiSelect {
			return nil, "", false, false, false
		}
		chosen := make([]string, 0, len(nums))
		for _, n := range nums {
			if n < 1 || n > len(q.Options) {
				return nil, "", false, false, false
			}
			label := q.Options[n-1].Label
			if !slices.Contains(chosen, label) {
				chosen = append(chosen, label)
			}
		}
		return chosen, "", false, false, true
	}
	return nil, clampFreeText(trimmed), false, false, true
}

func clampFreeText(s string) string {
	if utf8.RuneCountInString(s) <= durable.MaxClarificationFreeTextRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:durable.MaxClarificationFreeTextRunes])
}

func serveClarificationPrompt(
	ctx context.Context,
	ask *clarificationAsk,
	write func(string) error,
	lines <-chan readLineResult,
) error {
	cancelAsk := func() {
		ask.answer(&durable.ClarificationResolution{
			Status:  durable.ClarificationStateCancelled,
			Answers: []durable.ClarificationAnswer{},
		})
	}
	questions := ask.prompt.Questions
	answers := make([]durable.ClarificationAnswer, 0, len(questions))
	for i := range questions {
		q := &questions[i]
		if err := write(renderClarificationQuestion(q, i, len(questions))); err != nil {
			cancelAsk()
			return err
		}
		awaitingOther := false
		for {
			select {
			case <-ask.done:
				return nil
			case <-ctx.Done():
				cancelAsk()
				return nil
			case res, open := <-lines:
				if !open {
					cancelAsk()
					return nil
				}
				if res.ack != nil {
					close(res.ack)
				}
				if res.eof {
					cancelAsk()
					return nil
				}
				if res.err != nil {
					cancelAsk()
					return res.err
				}
				if awaitingOther {
					txt := clampFreeText(strings.TrimSpace(res.line))
					if txt == "" {
						if err := write("Enter custom answer (or C to cancel): "); err != nil {
							cancelAsk()
							return err
						}
						continue
					}
					if strings.EqualFold(txt, "c") || strings.EqualFold(txt, "cancel") {
						cancelAsk()
						return nil
					}
					answers = append(answers, durable.ClarificationAnswer{
						ID:        q.ID,
						Prompt:    q.Prompt,
						Selected:  []string{},
						OtherText: txt,
					})
					goto nextQuestion
				}
				sel, other, wantOther, cancelled, ok := parseClarificationLine(res.line, q)
				if !ok {
					if err := write("Invalid selection. Try again: "); err != nil {
						cancelAsk()
						return err
					}
					continue
				}
				if cancelled {
					cancelAsk()
					return nil
				}
				if wantOther {
					awaitingOther = true
					if err := write("Enter custom answer: "); err != nil {
						cancelAsk()
						return err
					}
					continue
				}
				if sel == nil {
					sel = []string{}
				}
				answers = append(answers, durable.ClarificationAnswer{
					ID:        q.ID,
					Prompt:    q.Prompt,
					Selected:  sel,
					OtherText: other,
				})
				goto nextQuestion
			}
		}
	nextQuestion:
	}
	ask.answer(&durable.ClarificationResolution{
		Status:  durable.ClarificationStateAnswered,
		Answers: answers,
	})
	return nil
}
