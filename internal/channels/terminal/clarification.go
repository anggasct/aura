package terminal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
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

const maxTerminalStaffQuestions = 128

type StaffClarificationBridge struct {
	mu       sync.Mutex
	resolver kitclarify.OwnerQuestionResolver
	open     map[string]kitclarify.OwnerQuestionPrompt
	order    []string
	notify   chan kitclarify.OwnerQuestionPrompt
}

func NewStaffClarificationBridge(resolver kitclarify.OwnerQuestionResolver) *StaffClarificationBridge {
	return &StaffClarificationBridge{
		resolver: resolver,
		open:     make(map[string]kitclarify.OwnerQuestionPrompt),
		notify:   make(chan kitclarify.OwnerQuestionPrompt, 32),
	}
}

func (b *StaffClarificationBridge) BindResolver(resolver kitclarify.OwnerQuestionResolver) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.resolver = resolver
	b.mu.Unlock()
}

func (b *StaffClarificationBridge) Enqueue(prompt *kitclarify.OwnerQuestionPrompt) {
	if b == nil || prompt == nil || strings.TrimSpace(prompt.TokenID) == "" {
		return
	}
	cp := *prompt
	b.mu.Lock()
	if b.open == nil {
		b.open = make(map[string]kitclarify.OwnerQuestionPrompt)
	}
	_, exists := b.open[cp.TokenID]
	if !exists && len(b.open) >= maxTerminalStaffQuestions && len(b.order) > 0 {
		oldest := b.order[0]
		b.order = b.order[1:]
		delete(b.open, oldest)
	}
	b.open[cp.TokenID] = cp
	if !exists {
		b.order = append(b.order, cp.TokenID)
	}
	b.mu.Unlock()
	if !exists {
		select {
		case b.notify <- cp:
		default:
		}
	}
}

func (b *StaffClarificationBridge) Close(tokenID string) {
	if b == nil || strings.TrimSpace(tokenID) == "" {
		return
	}
	b.mu.Lock()
	delete(b.open, tokenID)
	b.order = slices.DeleteFunc(b.order, func(id string) bool { return id == tokenID })
	b.mu.Unlock()
}

func (b *StaffClarificationBridge) notifyCh() <-chan kitclarify.OwnerQuestionPrompt {
	if b == nil {
		return nil
	}
	return b.notify
}

func (b *StaffClarificationBridge) PendingForSession(sessionID string) []kitclarify.OwnerQuestionPrompt {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]kitclarify.OwnerQuestionPrompt, 0, len(b.order))
	for _, id := range b.order {
		p, ok := b.open[id]
		if !ok {
			continue
		}
		if sessionID == "" || p.ParentSessionID == "" || p.ParentSessionID == sessionID {
			out = append(out, p)
		}
	}
	return out
}

func (b *StaffClarificationBridge) Answer(ctx context.Context, tokenID, answer string) error {
	if b == nil {
		return errors.New("terminal: staff clarification resolver is unavailable")
	}
	b.mu.Lock()
	resolver := b.resolver
	b.mu.Unlock()
	if resolver == nil {
		return errors.New("terminal: staff clarification resolver is unavailable")
	}
	if err := resolver.AnswerOwnerQuestion(ctx, tokenID, answer, principal.OwnerID); err != nil {
		return err
	}
	b.Close(tokenID)
	return nil
}

func formatTerminalStaffPrompt(p *kitclarify.OwnerQuestionPrompt) string {
	if p == nil {
		return ""
	}
	persona := cmp.Or(strings.TrimSpace(p.PersonaName), "Worker")
	var b strings.Builder
	fmt.Fprintf(&b, "\n[%s] (%s)\n", sanitizeText(persona), sanitizeText(p.TokenID))
	b.WriteString(sanitizeText(strings.TrimSpace(p.Question)))
	b.WriteByte('\n')
	if ctxSummary := strings.TrimSpace(p.ContextSummary); ctxSummary != "" {
		fmt.Fprintf(&b, "Context: %s\n", sanitizeText(ctxSummary))
	}
	fmt.Fprintf(&b, "Answer with /staff answer %s <answer> (or type your answer directly when one question is open).\n", sanitizeText(p.TokenID))
	return b.String()
}
