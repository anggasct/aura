package access

import (
	"context"
	"errors"
	"strings"

	"github.com/anggasct/aura/internal/channels/kit/status"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	DeniedReasonAudience    = "audience"
	DeniedReasonEvalMissing = "persona_eval_missing"
)

const (
	PairingOutcomeIssued  = principal.PairingOutcomeIssued
	PairingOutcomePending = principal.PairingOutcomePending
	PairingOutcomeLocked  = principal.PairingOutcomeLocked
)

type PairingResult = principal.PairingResult

type PairingService interface {
	Granted(ctx context.Context, principalID, account string) (bool, error)
	Request(ctx context.Context, principalID, account string) (PairingResult, error)
}

const (
	BudgetRefusalRateLimited = usage.BudgetRefusalRateLimited
	BudgetRefusalExhausted   = usage.BudgetRefusalExhausted
)

type BudgetGate interface {
	Admit(ctx context.Context, principalID string, class principal.Class) (string, error)
}

var ErrForgetRunsStopping = errors.New("the principal's workflow runs are being stopped")

type PrincipalEraser interface {
	Forget(ctx context.Context, principalID string) error
}

type EvalGate interface {
	Evaluated(ctx context.Context, persona string) (bool, error)
}

const (
	HandoffStateNone    = "none"
	HandoffStateOpen    = "open"
	HandoffStateExpired = "expired"
)

type HandoffGate interface {
	Check(ctx context.Context, sessionID string) (string, error)
}

var ErrNoHandoffTarget = errors.New("channel: session has no known requester on this account")

type HandoffTarget struct {
	Channel   string
	Account   string
	ChannelID string
	ThreadID  string
}

const (
	DropAuthorBot          = "author_bot"
	DropEmptyContent       = "empty_content"
	DropAuthorNotAllowed   = "author_not_allowed"
	DropPairing            = "pairing"
	DropNotMentioned       = "not_mentioned"
	DropPersonaUnrouted    = "persona_unrouted"
	DropAudience           = "audience"
	DropPersonaEvalMissing = "persona_eval_missing"
	DropRateLimited        = "rate_limited"
	DropBudgetExhausted    = "budget_exhausted"
	DropBudgetCheckFailed  = "budget_check_failed"
)

func BudgetDropReason(refusal string) string {
	if refusal == BudgetRefusalRateLimited {
		return DropRateLimited
	}
	return DropBudgetExhausted
}

const handoffReasonRunes = 1500

func HandoffOwnerNotice(personaLabel, sessionID, principalID, reason string) string {
	return strings.Join([]string{
		"handoff requested",
		"persona: " + personaLabel,
		"session: " + sessionID,
		"principal: " + principalID,
		"reason: " + status.TruncateRunes(strings.TrimSpace(reason), handoffReasonRunes),
		"reply: aura handoff reply " + sessionID + " <text>",
		"release: aura handoff release " + sessionID,
	}, "\n")
}
