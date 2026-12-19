package constitution

import "context"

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

	TrustLevelL0 = "L0"
	TrustLevelL1 = "L1"
	TrustLevelL2 = "L2"

	HaltEventHalt   = "halt"
	HaltEventResume = "resume"

	DeadManStateIdle                 = "idle"
	DeadManStateChallengePending     = "challenge_pending"
	DeadManStateHaltedAwaitingQuorum = "halted_awaiting_quorum"
	DeadManStateActivated            = "activated"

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
	case ResourceKindMemoryDoc, ResourceKindGoal, ResourceKindKBCollection, ResourceKindArchiveStream:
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
	OwnerID            string
	PrincipalID        string
	OperationID        string
	OperationClass     string
	Risk               string
	Tainted            bool
	ReachesNetwork     bool
	ExternalSink       bool
	EstimatedSpendUSD  float64
	TargetDomain       string
	Recipient          string
	TargetCircle       string
	TargetResourceKind string
	TargetResourceID   string
}

type Verdict struct {
	Allowed               bool
	RequireFreshBiometric bool
	ReasonCode            string
	RuleID                string
}

type ConstitutionGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
	Evaluate(ctx context.Context, act ActionContext) (Verdict, error)
}

type SpendLimits struct {
	MaxTxUSD         float64 `json:"max_tx_usd,omitempty"`
	MaxDailySpendUSD float64 `json:"max_daily_spend_usd,omitempty"`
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
