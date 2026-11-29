package terminal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	kitapproval "github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/tools"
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
}

type approvalAsk struct {
	card    *ApprovalCard
	reply   chan bool
	claimed bool
}

func (a *approvalAsk) answer(accepted bool) {
	select {
	case a.reply <- accepted:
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
	if ctx == nil {
		return false, fmt.Errorf("terminal: %w", errNilArgument("context"))
	}
	if card == nil {
		return false, fmt.Errorf("terminal: %w", errNilArgument("card"))
	}
	if card.FullViewRequired {
		if card.FullArguments == "" || len(card.FullArguments) > tools.ApprovalFullViewLimit || !kitapproval.IsValidDigest(card.ArgumentsDigest) || (card.PreviewDigest != "" && !kitapproval.IsValidDigest(card.PreviewDigest)) {
			return false, errors.New("terminal: full-arguments approval card is incomplete or invalid")
		}
	}
	ask := &approvalAsk{card: card, reply: make(chan bool, 1)}
	b.mu.Lock()
	if b.pending != nil {
		b.mu.Unlock()
		return false, errors.New("terminal: another approval is already pending")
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
	case accepted := <-ask.reply:
		return accepted, nil
	case <-ctx.Done():
		return false, ctx.Err()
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

func approvalAccepted(line string) bool {
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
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
	fmt.Fprintf(&b, "approval required: %s@%s\n", sanitizeText(card.ToolName), sanitizeText(card.ToolVersion))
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
	b.WriteString("approve exactly this request? [y/N] ")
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
