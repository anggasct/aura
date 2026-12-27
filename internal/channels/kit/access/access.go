package access

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/status"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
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

type PairingRequestInput = principal.PairingRequestInput

type PairingService interface {
	Granted(ctx context.Context, principalID, account string) (bool, error)
	Request(ctx context.Context, principalID, account string) (PairingResult, error)
}

type DetailedPairingService interface {
	PairingService
	RequestWithDetails(ctx context.Context, in *PairingRequestInput) (PairingResult, error)
}

type BotAdmitOutcome string

const (
	BotOutcomeAllowed     BotAdmitOutcome = "allowed"
	BotOutcomeBlocked     BotAdmitOutcome = "blocked"
	BotOutcomeSilent      BotAdmitOutcome = "silent"
	BotOutcomeRateLimited BotAdmitOutcome = "rate_limited"
	BotOutcomeDailyLimit  BotAdmitOutcome = "daily_limit"
)

type BotAdmitRequest struct {
	BotID             string
	PrincipalID       string
	Account           string
	DisplayName       string
	Username          string
	MessagesPerPerson int
	SpendPerDayMicros int64
	MaxPerMinute      int
	FirstMessage      string
	SkipDailyCount    bool
}

type BotAdmitResult struct {
	Outcome              BotAdmitOutcome
	ReplyText            string
	DisclosureText       string
	BudgetScopeKey       string
	BudgetScopeCapMicros int64
	RetryAfter           time.Duration
}

type BotGate interface {
	IsBlocked(ctx context.Context, botID, principalID string) (bool, error)
	AdmitMessage(ctx context.Context, req *BotAdmitRequest) (BotAdmitResult, error)
	CheckPaceOnly(ctx context.Context, botID, principalID string, maxPerMin int) (BotAdmitResult, error)
	EffectiveSpendCap(ctx context.Context, botID string, baseSpendMicros int64) (scopeKey string, capMicros int64, err error)
	HandleAwayNotice(ctx context.Context, botID, principalID, awayText string) (string, error)
}

type HandoffVisitorMessage struct {
	SessionID      string
	PrincipalID    string
	AgentID        string
	Account        string
	Channel        string
	DisplayName    string
	Text           string
	IdempotencyKey string
	ReceivedAt     time.Time
}

type HandoffMessageStore interface {
	RecordVisitorMessage(ctx context.Context, msg *HandoffVisitorMessage) (recorded, hasApp bool, err error)
}

func VisitorPreviewClass(definition *auraagent.Definition) principal.Class {
	if definition != nil && definition.Audience == auraagent.AudienceTrusted {
		return principal.ClassTrusted
	}
	return principal.ClassPublic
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
	DropAuthorBot            = "author_bot"
	DropEmptyContent         = "empty_content"
	DropAuthorNotAllowed     = "author_not_allowed"
	DropPairing              = "pairing"
	DropNotMentioned         = "not_mentioned"
	DropPersonaUnrouted      = "persona_unrouted"
	DropAudience             = "audience"
	DropPersonaEvalMissing   = "persona_eval_missing"
	DropRateLimited          = "rate_limited"
	DropBudgetExhausted      = "budget_exhausted"
	DropBudgetCheckFailed    = "budget_check_failed"
	DropBlocked              = "blocked"
	DropSilent               = "silent"
	DropBotDisabled          = "bot_disabled"
	DropHandoffPersistFailed = "handoff_persist_failed"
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
