package proactive

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	SourceApprovals = "approvals"
	SourceWorkflows = "workflows"
	SourceSchedule  = "schedule"
	SourceEmail     = "email"
	SourceWeb       = "web"
	SourceMCP       = "mcp"
	SourceGoals     = "goals"
	SourcePersonal  = "personal"
	SourceNodes     = "nodes"
	SourceSmartHome = "smart_home"
	SourcePurchases = "purchases"
	SourceAny       = "any"

	TriggerDeliveryNotify  = "notify"
	TriggerDeliveryHandoff = "handoff"

	PriorityInfo    = "info"
	PriorityWarning = "warning"
	PriorityUrgent  = "urgent"

	TriggerKindConditional = "conditional"
	TriggerKindOneOff      = "one_off"
	TriggerKindRecurring   = "recurring"

	TriggerStateActive  = "active"
	TriggerStatePaused  = "paused"
	TriggerStateFired   = "fired"
	TriggerStateExpired = "expired"
	TriggerStateDeleted = "deleted"

	FindingStatusReported   = "reported"
	FindingStatusSuppressed = "suppressed"
	FindingStatusResolved   = "resolved"

	MatchTypeFingerprint = "fingerprint"
	MatchTypeContains    = "contains"
	MatchTypeExact       = "exact"

	CheckKindPeriodic     = "periodic"
	CheckKindMorningBrief = "morning_brief"
	CheckKindEveningBrief = "evening_brief"
	CheckKindTriggerEval  = "trigger_eval"
	CheckKindManual       = "manual"

	OutcomeSilent       = "silent"
	OutcomeNotified     = "notified"
	OutcomeBudgetPaused = "budget_paused"
	OutcomeFailed       = "failed"
)

type Observation struct {
	Source     string         `json:"source"`
	ExternalID string         `json:"external_id"`
	Category   string         `json:"category"`
	StateKey   string         `json:"state_key,omitempty"`
	Priority   string         `json:"priority"`
	Title      string         `json:"title"`
	Summary    string         `json:"summary"`
	Attributes map[string]any `json:"attributes,omitempty"`
	OccurredAt time.Time      `json:"occurred_at"`
	Untrusted  bool           `json:"untrusted"`
}

type Source interface {
	Name() string
	Observe(ctx context.Context, since time.Time) ([]Observation, error)
}

type NotifyRequest struct {
	IdempotencyKey   string
	Priority         string
	DestinationAlias string
	Title            string
	Body             string
	Tainted          bool
}

type Notifier interface {
	Notify(ctx context.Context, req *NotifyRequest) (string, error)
}

type OwnerDestination interface {
	DefaultDestination(ctx context.Context) (string, error)
}

type BudgetLedger interface {
	PoolStatus(ctx context.Context, pool string) (*usage.Status, error)
	SetPoolCap(ctx context.Context, pool string, dailyMicros, monthlyMicros int64) error
}

type JudgmentRequest struct {
	Kind           string
	Prompt         string
	Data           string
	BudgetScopeKey string
}

type JudgmentRunner interface {
	RunReadOnly(ctx context.Context, req *JudgmentRequest) (string, error)
}

type WebWatcher interface {
	FetchText(ctx context.Context, rawURL string) (string, error)
}

type MCPWatcher interface {
	ReadTool(ctx context.Context, server, tool string, args map[string]any) (string, error)
}

type UrgentRule struct {
	Source   string `json:"source,omitempty"`
	Category string `json:"category,omitempty"`
	Contains string `json:"contains"`
}

type State struct {
	Enabled             bool         `json:"enabled"`
	IntervalSeconds     int64        `json:"interval_seconds"`
	Timezone            string       `json:"timezone"`
	TimezoneInherited   bool         `json:"-"`
	DestinationAlias    string       `json:"destination_alias"`
	MorningBriefTime    string       `json:"morning_brief_time"`
	EveningBriefTime    string       `json:"evening_brief_time"`
	BriefTopics         []string     `json:"brief_topics"`
	EnabledSources      []string     `json:"enabled_sources"`
	UrgentRules         []UrgentRule `json:"urgent_rules"`
	LastCheckAt         time.Time    `json:"last_check_at"`
	LastMorningBriefDay string       `json:"last_morning_brief_day"`
	LastEveningBriefDay string       `json:"last_evening_brief_day"`
	BudgetPausedWindow  string       `json:"budget_paused_window"`
	UpdatedAt           time.Time    `json:"updated_at"`
}

type Predicate struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

type Condition struct {
	Match       string         `json:"match,omitempty"`
	Predicates  []Predicate    `json:"predicates,omitempty"`
	URL         string         `json:"url,omitempty"`
	MCPServer   string         `json:"mcp_server,omitempty"`
	MCPTool     string         `json:"mcp_tool,omitempty"`
	MCPArgs     map[string]any `json:"mcp_args,omitempty"`
	JudgePrompt string         `json:"judge_prompt,omitempty"`
	Message     string         `json:"message,omitempty"`
}

type Trigger struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Kind            string    `json:"kind"`
	State           string    `json:"state"`
	Source          string    `json:"source"`
	Condition       Condition `json:"condition"`
	Priority        string    `json:"priority"`
	ScheduleExpr    string    `json:"schedule_expr,omitempty"`
	WhenJSON        string    `json:"when_json,omitempty"`
	FireAt          time.Time `json:"fire_at,omitempty"`
	ExpiresAt       time.Time `json:"expires_at,omitempty"`
	CooldownSeconds int64     `json:"cooldown_seconds"`
	LastEvaluatedAt time.Time `json:"last_evaluated_at,omitempty"`
	LastFiredAt     time.Time `json:"last_fired_at,omitempty"`
	FireCount       int64     `json:"fire_count"`
	ConsumerRef     string    `json:"consumer_ref,omitempty"`
	DeliveryMode    string    `json:"delivery_mode,omitempty"`
	LastStateKey    string    `json:"last_state_key,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type TriggerHandoff struct {
	ID          string          `json:"id"`
	TriggerID   string          `json:"trigger_id"`
	ConsumerRef string          `json:"consumer_ref"`
	FireCount   int64           `json:"fire_count"`
	FiredAt     time.Time       `json:"fired_at"`
	Untrusted   bool            `json:"untrusted"`
	Payload     json.RawMessage `json:"payload"`
	AckedAt     time.Time       `json:"acked_at,omitempty"`
}

type Finding struct {
	Fingerprint string    `json:"fingerprint"`
	Source      string    `json:"source"`
	ExternalID  string    `json:"external_id"`
	Category    string    `json:"category"`
	Priority    string    `json:"priority"`
	Title       string    `json:"title"`
	Summary     string    `json:"summary"`
	Status      string    `json:"status"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
	ReportedAt  time.Time `json:"reported_at,omitempty"`
	Untrusted   bool      `json:"untrusted"`
}

type Suppression struct {
	ID        string    `json:"id"`
	Source    string    `json:"source,omitempty"`
	Category  string    `json:"category,omitempty"`
	Pattern   string    `json:"pattern"`
	MatchType string    `json:"match_type"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type SourceHealth struct {
	Source              string    `json:"source"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	LastErrorCode       string    `json:"last_error_code,omitempty"`
	LastSuccessAt       time.Time `json:"last_success_at,omitempty"`
	LastFailureAt       time.Time `json:"last_failure_at,omitempty"`
	AlertedAt           time.Time `json:"alerted_at,omitempty"`
}

type CheckLog struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	StartedAt     time.Time `json:"started_at"`
	FinishedAt    time.Time `json:"finished_at"`
	Outcome       string    `json:"outcome"`
	Sources       []string  `json:"sources"`
	FindingsCount int       `json:"findings_count"`
	NotifiedCount int       `json:"notified_count"`
	Reason        string    `json:"reason"`
	BroadcastID   string    `json:"broadcast_id,omitempty"`
}
