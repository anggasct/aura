package terminal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	kitapproval "github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/approval"
	toolask "github.com/anggasct/aura/internal/platform/toolbroker/ask"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type ApprovalCard struct {
	ToolName         string
	ToolVersion      string
	SessionID        string
	TurnID           string
	PrincipalID      string
	Arguments        string
	ArgumentsDigest  string
	PreviewDigest    string
	FullArguments    string
	FullViewRequired bool
	Network          bool
	Timeout          time.Duration
	MaxOutputBytes   int64
	PolicyVersion    string
	ReasonCode       string
	TaintSource      string
	ExpiresAt        time.Time
	ScopedGrantKey   string
	ScopedGrantLabel string
	Delegation       *turn.DelegationContext
	Ask              *toolask.Card
	recordAlways     func(context.Context) error
}

type approvalDecision struct {
	accepted bool
	always   bool
	recorded bool
}

type approvalAsk struct {
	card    *ApprovalCard
	reply   chan approvalDecision
	claimed bool
}

func (a *approvalAsk) answer(decision approvalDecision) {
	select {
	case a.reply <- decision:
	default:
	}
}

type ApprovalBridge struct {
	mu      sync.Mutex
	pending *approvalAsk
	ready   chan struct{}
}

func NewApprovalBridge() *ApprovalBridge {
	return &ApprovalBridge{ready: make(chan struct{}, 1)}
}

func (b *ApprovalBridge) Decide(ctx context.Context, card *ApprovalCard) (bool, error) {
	accepted, _, _, err := b.decide(ctx, card)
	return accepted, err
}

func (b *ApprovalBridge) DecideWithScope(ctx context.Context, card *ApprovalCard) (accepted, always bool, err error) {
	accepted, always, _, err = b.decide(ctx, card)
	return accepted, always, err
}

func (b *ApprovalBridge) decide(ctx context.Context, card *ApprovalCard) (accepted, always, recorded bool, err error) {
	if ctx == nil {
		return false, false, false, fmt.Errorf("terminal: %w", errNilArgument("context"))
	}
	if card == nil {
		return false, false, false, fmt.Errorf("terminal: %w", errNilArgument("card"))
	}
	if card.FullViewRequired {
		if card.FullArguments == "" || len(card.FullArguments) > tools.ApprovalFullViewLimit || !kitapproval.IsValidDigest(card.ArgumentsDigest) || (card.PreviewDigest != "" && !kitapproval.IsValidDigest(card.PreviewDigest)) {
			return false, false, false, errors.New("terminal: full-arguments approval card is incomplete or invalid")
		}
	}
	ask := &approvalAsk{card: card, reply: make(chan approvalDecision, 1)}
	b.mu.Lock()
	if b.pending != nil {
		b.mu.Unlock()
		return false, false, false, errors.New("terminal: another approval is already pending")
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
	select {
	case decision := <-ask.reply:
		return decision.accepted, decision.always, decision.recorded, nil
	case <-ctx.Done():
		return false, false, false, ctx.Err()
	}
}

func (b *ApprovalBridge) readyCh() <-chan struct{} {
	return b.ready
}

func (b *ApprovalBridge) take() *approvalAsk {
	b.mu.Lock()
	defer b.mu.Unlock()
	ask := b.pending
	if ask == nil || ask.claimed {
		return nil
	}
	ask.claimed = true
	return ask
}

func cardOffersAlways(card *ApprovalCard) bool {
	if card == nil || card.ScopedGrantKey == "" || card.ScopedGrantLabel == "" {
		return false
	}
	return kitapproval.OffersScopedReason(card.ReasonCode)
}

func approvalAccepted(line string) bool {
	accepted, _ := approvalChoice(line, false)
	return accepted
}

func approvalChoice(line string, allowAlways bool) (accepted, always bool) {
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, false
	case "a", "always":
		if allowAlways {
			return true, true
		}
	}
	return false, false
}

func renderApprovalCard(card *ApprovalCard, width int) string {
	rawArgs := card.Arguments
	if card.FullViewRequired {
		rawArgs = card.FullArguments
	}
	arguments := sanitizeText(rawArgs)
	if arguments == "" {
		arguments = "{}"
	}
	var b strings.Builder
	if card.Ask != nil && strings.TrimSpace(card.Ask.Title) != "" {
		fmt.Fprintf(&b, "%s\n", sanitizeText(card.Ask.Title))
		if !card.Ask.Outside && strings.TrimSpace(card.Ask.Says) != "" {
			fmt.Fprintf(&b, "  Aura says: '%s'\n", sanitizeText(card.Ask.Says))
		}
		if strings.TrimSpace(card.Ask.From) != "" {
			fmt.Fprintf(&b, "  from: %s\n", sanitizeText(card.Ask.From))
		}
		if detail := sanitizeText(strings.TrimSpace(card.Ask.Detail)); detail != "" {
			if strings.Contains(detail, "\n") {
				fmt.Fprintf(&b, "  details:\n%s\n", indentLines(detail, "    "))
			} else {
				fmt.Fprintf(&b, "  details: %s\n", detail)
			}
		}
		if more := sanitizeText(strings.TrimSpace(card.Ask.More)); more != "" {
			fmt.Fprintf(&b, "  %s\n", more)
		}
		if every := sanitizeText(strings.TrimSpace(card.Ask.Every)); every != "" {
			fmt.Fprintf(&b, "  standing grant: %s\n", every)
		}
	}
	fmt.Fprintf(&b, "approval required: %s@%s\n", sanitizeText(card.ToolName), sanitizeText(card.ToolVersion))
	if card.Delegation != nil {
		specName := cmp.Or(strings.TrimSpace(card.Delegation.SpecialistName), strings.TrimSpace(card.Delegation.SpecialistAgentID))
		specID := strings.TrimSpace(card.Delegation.SpecialistAgentID)
		if specName != "" {
			if specID != "" && specID != specName {
				fmt.Fprintf(&b, "  specialist: %s (%s)\n", sanitizeText(specName), sanitizeText(specID))
			} else {
				fmt.Fprintf(&b, "  specialist: %s\n", sanitizeText(specName))
			}
		}
		if summary := strings.TrimSpace(card.Delegation.TaskSummary); summary != "" {
			if childID := strings.TrimSpace(card.Delegation.ChildID); childID != "" {
				fmt.Fprintf(&b, "  delegated task (%s): %s\n", sanitizeText(childID), sanitizeText(summary))
			} else {
				fmt.Fprintf(&b, "  delegated task: %s\n", sanitizeText(summary))
			}
		}
	}
	switch card.ReasonCode {
	case approval.ReasonUntrustedTrustGrant:
		b.WriteString(approval.UntrustedTrustGrantNotice + "\n")
	case approval.ReasonUntrustedInput:
		b.WriteString(approval.UntrustedInputNotice + "\n")
	case approval.ReasonContentUnverified:
		b.WriteString(approval.ContentUnverifiedNotice + "\n")
	}
	if card.TaintSource != "" {
		fmt.Fprintf(&b, "came in through: %s\n", sanitizeText(card.TaintSource))
	}
	fmt.Fprintf(&b, "  session: %s\n", sanitizeText(card.SessionID))
	fmt.Fprintf(&b, "  principal: %s\n", sanitizeText(card.PrincipalID))
	if strings.Contains(arguments, "\n") {
		fmt.Fprintf(&b, "  arguments:\n%s\n", indentLines(arguments, "    "))
	} else {
		fmt.Fprintf(&b, "  arguments: %s\n", arguments)
	}
	if card.FullViewRequired {
		fmt.Fprintf(&b, "  arguments_sha256: %s\n", sanitizeText(card.ArgumentsDigest))
		if card.PreviewDigest != "" {
			fmt.Fprintf(&b, "  preview_sha256: %s\n", sanitizeText(card.PreviewDigest))
		}
	}
	fmt.Fprintf(&b, "  effect: network=%t timeout=%s max_output_bytes=%d\n", card.Network, card.Timeout, card.MaxOutputBytes)
	fmt.Fprintf(&b, "  policy: %s (%s)\n", sanitizeText(card.PolicyVersion), sanitizeText(card.ReasonCode))
	if !card.ExpiresAt.IsZero() {
		fmt.Fprintf(&b, "  expires: %s\n", card.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if cardOffersAlways(card) {
		fmt.Fprintf(&b, "approve? [y] once / [a] always allow %q / [N] deny: ", sanitizeText(card.ScopedGrantLabel))
	} else {
		b.WriteString("approve exactly this request? [y/N] ")
	}
	cardText := b.String()
	if width < 1 {
		return cardText
	}
	physical := wrapText(cardText, width)
	lines := make([]string, len(physical))
	for i, line := range physical {
		lines[i] = line.text
	}
	return strings.Join(lines, "\n")
}

func indentLines(text, prefix string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}
