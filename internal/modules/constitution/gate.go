package constitution

import (
	"context"
	"math"
	"strings"
)

const (
	DocumentFormatVersion = "constitution.v1"

	CirclePrivateSelf  = "private_self"
	CircleSpouseFamily = "spouse_family"
	CircleTeamBusiness = "team_business"
	CirclePublicLegacy = "public_legacy"

	ResourceKindMemoryDoc     = "memory_doc"
	ResourceKindGoal          = "goal"
	ResourceKindKBCollection  = "kb_collection"
	ResourceKindArchiveStream = "archive_stream"
	ResourceKindProject       = "project"
	ResourceKindSession       = "session"
	ResourceKindMediaAlbum    = "media_album"

	TrustLevelL0 = "L0"
	TrustLevelL1 = "L1"
	TrustLevelL2 = "L2"

	HaltEventHalt   = "halt"
	HaltEventResume = "resume"

	DeadManStateIdle                 = "idle"
	DeadManStateChallengePending     = "challenge_pending"
	DeadManStateHaltedAwaitingQuorum = "halted_awaiting_quorum"
	DeadManStateOpenPendingShred     = "open_pending_shred"
	// DeadManStateErasing is the claim that data is being destroyed. Aura
	// cannot be started again while it holds, so the two never overlap.
	DeadManStateErasing   = "erasing"
	DeadManStateActivated = "activated"

	PostMortemForbid      = "forbid"
	PostMortemArchiveOnly = "archive_only"
)

func ValidCircle(c string) bool {
	switch c {
	case CirclePrivateSelf, CircleSpouseFamily, CircleTeamBusiness, CirclePublicLegacy:
		return true
	default:
		return false
	}
}

func ValidResourceKind(k string) bool {
	switch k {
	case ResourceKindProject, ResourceKindSession, ResourceKindKBCollection, ResourceKindMemoryDoc,
		ResourceKindMediaAlbum, ResourceKindGoal, ResourceKindArchiveStream:
		return true
	default:
		return false
	}
}

func ValidTrustLevel(l string) bool {
	switch l {
	case TrustLevelL0, TrustLevelL1, TrustLevelL2:
		return true
	default:
		return false
	}
}

type ActionContext struct {
	OwnerID                string
	PrincipalID            string
	OperationID            string
	OperationClass         string
	Risk                   string
	Tainted                bool
	ReachesNetwork         bool
	ExternalSink           bool
	EstimatedSpendUSD      float64
	IsPurchaseAction       bool
	PurchaseOrderID        string
	PurchaseAmountMinor    int64
	PurchaseCurrency       string
	TargetDomain           string
	Recipient              string
	Recipients             []string
	IsOutboundComm         bool
	RecipientUnverifiable  bool
	GroupMembershipUnknown bool
	TargetCircle           string
	TargetResourceKind     string
	TargetResourceID       string
}

type Verdict struct {
	Allowed               bool
	RequireFreshBiometric bool
	ReasonCode            string
	RuleID                string
}

type ConstitutionGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
	Evaluate(ctx context.Context, act *ActionContext) (Verdict, error)
}

type SpendLimits struct {
	Currency         string  `json:"currency,omitempty"`
	MaxTxMinor       int64   `json:"max_tx_minor,omitempty"`
	MaxDailyMinor    int64   `json:"max_daily_minor,omitempty"`
	MaxMonthlyMinor  int64   `json:"max_monthly_minor,omitempty"`
	MaxTxUSD         float64 `json:"max_tx_usd,omitempty"`
	MaxDailySpendUSD float64 `json:"max_daily_spend_usd,omitempty"`
}

func (l SpendLimits) EffectiveCurrency() string {
	cur := strings.ToUpper(strings.TrimSpace(l.Currency))
	if cur != "" {
		return cur
	}
	if l.HasAnyLimit() {
		return "USD"
	}
	return ""
}

func (l SpendLimits) EffectiveMaxTxMinor() int64 {
	if l.MaxTxMinor > 0 {
		return l.MaxTxMinor
	}
	if l.MaxTxUSD > 0 {
		return int64(math.Round(l.MaxTxUSD * 100))
	}
	return 0
}

func (l SpendLimits) EffectiveMaxDailyMinor() int64 {
	if l.MaxDailyMinor > 0 {
		return l.MaxDailyMinor
	}
	if l.MaxDailySpendUSD > 0 {
		return int64(math.Round(l.MaxDailySpendUSD * 100))
	}
	return 0
}

func (l SpendLimits) EffectiveMaxMonthlyMinor() int64 {
	if l.MaxMonthlyMinor > 0 {
		return l.MaxMonthlyMinor
	}
	return 0
}

func (l SpendLimits) HasAnyLimit() bool {
	return l.EffectiveMaxTxMinor() > 0 || l.EffectiveMaxDailyMinor() > 0 || l.EffectiveMaxMonthlyMinor() > 0
}

type QuietWindow struct {
	StartHHMM string `json:"start_hhmm"`
	EndHHMM   string `json:"end_hhmm"`
	Timezone  string `json:"timezone,omitempty"`
}

type TrustThresholds struct {
	L1MinCleanRuns int `json:"l1_min_clean_runs,omitempty"`
	L2MinCleanRuns int `json:"l2_min_clean_runs,omitempty"`
}

type CircleRule struct {
	Circle  string   `json:"circle"`
	Members []string `json:"members,omitempty"`
}

type OwnerConstitution struct {
	FormatVersion       string          `json:"format_version"`
	SpendLimits         SpendLimits     `json:"spend_limits,omitempty"`
	ForbiddenDomains    []string        `json:"forbidden_domains,omitempty"`
	ForbiddenRecipients []string        `json:"forbidden_recipients,omitempty"`
	NeverCrossCircle    bool            `json:"never_cross_circle,omitempty"`
	QuietWindows        []QuietWindow   `json:"quiet_windows,omitempty"`
	TrustThresholds     TrustThresholds `json:"trust_thresholds,omitempty"`
	Circles             []CircleRule    `json:"circles,omitempty"`
	Notes               string          `json:"notes,omitempty"`
}
