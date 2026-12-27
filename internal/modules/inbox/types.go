package inbox

import "time"

const (
	KindPermission      = "permission"
	KindDevice          = "device"
	KindGuestPairing    = "guest_pairing"
	KindPurchase        = "purchase"
	KindQuestion        = "question"
	KindVisitor         = "visitor"
	KindTeamLimit       = "team_limit"
	KindWorkflow        = "workflow"
	KindGoal            = "goal"
	KindImprovement     = "improvement"
	KindUnsure          = "unsure"
	KindAutomation      = "automation"
	KindMeetingExpiring = "meeting_expiring"
	KindUpdate          = "update"

	UpdateKindBrief           = "brief"
	UpdateKindLongJob         = "long_job"
	UpdateKindChangesReady    = "changes_ready"
	UpdateKindFailedWork      = "failed_work"
	UpdateKindNotice          = "notice"
	UpdateKindFailedUpdate    = "failed_update"
	UpdateKindGoalDone        = "goal_done"
	UpdateKindGoalFailed      = "goal_failed"
	UpdateKindImprovementDone = "improvement_done"
	UpdateKindReminder        = "reminder"
	UpdateKindReminderMissed  = "reminder_missed"

	GroupWaits   = "waits"
	GroupDecide  = "decide"
	GroupProblem = "problem"
	GroupUpdate  = "update"

	ViewNeeds   = "needs"
	ViewDone    = "done"
	ViewUpdates = "updates"

	StatusOpen     = "open"
	StatusSeen     = "seen"
	StatusApproved = "approved"
	StatusDenied   = "denied"
	StatusExpired  = "expired"
	StatusAnswered = "answered"
	StatusReturned = "returned"
	StatusResolved = "resolved"
	StatusFailed   = "failed"

	DefaultPageLimit = 50
	MaxPageLimit     = 50
	DoneRetention    = 30 * 24 * time.Hour
	UnsureStuckAfter = 2 * time.Minute
)

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type QuestionStep struct {
	ID               string           `json:"id,omitempty"`
	Header           string           `json:"header,omitempty"`
	Prompt           string           `json:"prompt"`
	Options          []QuestionOption `json:"options,omitempty"`
	MultiSelect      bool             `json:"multi_select,omitempty"`
	AllowFreeText    bool             `json:"allow_free_text,omitempty"`
	RecommendedIndex *int             `json:"recommended_index,omitempty"`
}

type QuestionDetail struct {
	Kind           string         `json:"kind"`
	TokenID        string         `json:"token_id"`
	Prompt         string         `json:"prompt"`
	Questions      []QuestionStep `json:"questions,omitempty"`
	Role           string         `json:"role,omitempty"`
	DelegationID   string         `json:"delegation_id,omitempty"`
	GroupID        string         `json:"group_id,omitempty"`
	Answer         string         `json:"answer,omitempty"`
	TimedOut       bool           `json:"timed_out,omitempty"`
	DeliveryStatus string         `json:"delivery_status,omitempty"`
}

type VisitorDetail struct {
	SessionID      string `json:"session_id"`
	Channel        string `json:"channel,omitempty"`
	Account        string `json:"account,omitempty"`
	PrincipalID    string `json:"principal_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
	ReplyChannelID string `json:"reply_channel_id,omitempty"`
	ReplyThreadID  string `json:"reply_thread_id,omitempty"`
}

type TeamLimitDetail struct {
	GroupID      string  `json:"group_id"`
	Title        string  `json:"title,omitempty"`
	Goal         string  `json:"goal,omitempty"`
	SpentMicros  int64   `json:"spent_micros,omitempty"`
	BudgetMicros int64   `json:"budget_micros,omitempty"`
	Reason       string  `json:"reason,omitempty"`
	ExtendPrompt string  `json:"extend_prompt,omitempty"`
	SpentUSD     float64 `json:"spent_usd,omitempty"`
	CapUSD       float64 `json:"cap_usd,omitempty"`
}

type WorkflowDetail struct {
	ProposalID   string     `json:"proposal_id,omitempty"`
	RunID        string     `json:"run_id,omitempty"`
	StepID       string     `json:"step_id,omitempty"`
	DefinitionID string     `json:"definition_id,omitempty"`
	Version      int        `json:"version,omitempty"`
	Name         string     `json:"name,omitempty"`
	PlanText     string     `json:"plan_text,omitempty"`
	Goal         string     `json:"goal,omitempty"`
	Files        []string   `json:"files,omitempty"`
	Texts        []string   `json:"texts,omitempty"`
	CanRedo      bool       `json:"can_redo,omitempty"`
	Until        *time.Time `json:"until,omitempty"`
}

type GoalAboutDetail struct {
	Kind    string `json:"kind"`
	RunID   string `json:"run_id"`
	Title   string `json:"title,omitempty"`
	Outside bool   `json:"outside,omitempty"`
}

type GoalDetail struct {
	GoalID       string           `json:"goal_id"`
	PlanRevision int              `json:"plan_revision,omitempty"`
	PlanDigest   string           `json:"plan_digest,omitempty"`
	Status       string           `json:"status"`
	Summary      string           `json:"summary,omitempty"`
	PauseReason  string           `json:"pause_reason,omitempty"`
	BudgetMicros int64            `json:"budget_micros,omitempty"`
	QuestionID   string           `json:"question_id,omitempty"`
	QuestionText string           `json:"question_text,omitempty"`
	Options      []string         `json:"options,omitempty"`
	About        *GoalAboutDetail `json:"about,omitempty"`
}

type ImprovementDetail struct {
	ProposalID    string `json:"proposal_id"`
	Kind          string `json:"kind,omitempty"`
	Zone          string `json:"zone,omitempty"`
	TargetKey     string `json:"target_key,omitempty"`
	Rationale     string `json:"rationale,omitempty"`
	ApprovalToken string `json:"approval_token,omitempty"`
}

type PurchaseDetail struct {
	Merchant    string `json:"merchant,omitempty"`
	Amount      string `json:"amount,omitempty"`
	Currency    string `json:"currency,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Destination string `json:"destination,omitempty"`
}

type DeviceDetail struct {
	DeviceID     string   `json:"device_id,omitempty"`
	DeviceName   string   `json:"device_name,omitempty"`
	DeviceClass  string   `json:"device_class,omitempty"`
	Channel      string   `json:"channel,omitempty"`
	PrincipalID  string   `json:"principal_id,omitempty"`
	MatchNumber  string   `json:"match_number,omitempty"`
	Abilities    []string `json:"abilities,omitempty"`
	CodeRequired bool     `json:"code_required,omitempty"`
}

type UnsureDetail struct {
	IntentID   string     `json:"intent_id"`
	ToolName   string     `json:"tool_name"`
	Target     string     `json:"target,omitempty"`
	State      string     `json:"state"`
	Resolution string     `json:"resolution,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	StuckSince *time.Time `json:"stuck_since,omitempty"`
}

type AutomationDetail struct {
	JobID               string     `json:"job_id"`
	Name                string     `json:"name"`
	Prompt              string     `json:"prompt,omitempty"`
	WorkflowID          string     `json:"workflow_id,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	LastError           string     `json:"last_error,omitempty"`
	LastRunAt           *time.Time `json:"last_run_at,omitempty"`
}

type MeetingExpiringDetail struct {
	MeetingID    string    `json:"meeting_id"`
	Title        string    `json:"title"`
	ExpiresAt    time.Time `json:"expires_at"`
	Confidential bool      `json:"confidential"`
}

type UpdateDetail struct {
	Kind    string     `json:"kind"`
	Ref     string     `json:"ref,omitempty"`
	Text    string     `json:"text,omitempty"`
	Private bool       `json:"private,omitempty"`
	SeenAt  *time.Time `json:"seen_at,omitempty"`
	Unseen  bool       `json:"unseen"`
}

type ReviewerSummary struct {
	Signal         string   `json:"signal,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	MatchedRuleIDs []string `json:"matched_rule_ids,omitempty"`
	Flagged        bool     `json:"flagged,omitempty"`
}

type RewindInfo struct {
	SessionID     string    `json:"session_id"`
	TurnID        string    `json:"turn_id"`
	CheckpointID  string    `json:"checkpoint_id"`
	EventSequence uint64    `json:"event_sequence"`
	WorkspaceRoot string    `json:"workspace_root"`
	Label         string    `json:"label,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type TechnicalDetails struct {
	TokenID       string `json:"token_id,omitempty"`
	ToolName      string `json:"tool_name,omitempty"`
	EffectID      string `json:"effect_id,omitempty"`
	Digest        string `json:"digest,omitempty"`
	PreviewDigest string `json:"preview_digest,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	TurnID        string `json:"turn_id,omitempty"`
	CheckpointID  string `json:"checkpoint_id,omitempty"`
	Producer      string `json:"producer,omitempty"`
	Extra         string `json:"extra,omitempty"`
}

type Item struct {
	ID               string                 `json:"id"`
	Kind             string                 `json:"kind"`
	Group            string                 `json:"group"`
	Status           string                 `json:"status"`
	Title            string                 `json:"title"`
	Subtitle         string                 `json:"subtitle,omitempty"`
	Summary          string                 `json:"summary,omitempty"`
	Why              string                 `json:"why,omitempty"`
	Risk             string                 `json:"risk,omitempty"`
	Impact           string                 `json:"impact,omitempty"`
	Note             string                 `json:"note,omitempty"`
	PreviewLines     []string               `json:"preview_lines,omitempty"`
	OutsideContent   bool                   `json:"outside_content,omitempty"`
	OutsideLabel     string                 `json:"outside_label,omitempty"`
	FullViewRequired bool                   `json:"full_view_required,omitempty"`
	UnlockRequired   bool                   `json:"unlock_required,omitempty"`
	CanAllowStanding bool                   `json:"can_allow_standing,omitempty"`
	RuleLabel        string                 `json:"rule_label,omitempty"`
	StandingRuleKind string                 `json:"standing_rule_kind,omitempty"`
	ActorName        string                 `json:"actor_name,omitempty"`
	ProjectID        string                 `json:"project_id,omitempty"`
	ProjectName      string                 `json:"project_name,omitempty"`
	SessionID        string                 `json:"session_id,omitempty"`
	SessionTitle     string                 `json:"session_title,omitempty"`
	SessionMissing   bool                   `json:"session_missing,omitempty"`
	TurnID           string                 `json:"turn_id,omitempty"`
	CreatedAt        time.Time              `json:"created_at"`
	ExpiresAt        *time.Time             `json:"expires_at,omitempty"`
	DecidedAt        *time.Time             `json:"decided_at,omitempty"`
	DecidedByDevice  string                 `json:"decided_by_device,omitempty"`
	TokenID          string                 `json:"token_id,omitempty"`
	PreviewDigest    string                 `json:"preview_digest,omitempty"`
	RequestDigest    string                 `json:"request_digest,omitempty"`
	Question         *QuestionDetail        `json:"question,omitempty"`
	Visitor          *VisitorDetail         `json:"visitor,omitempty"`
	TeamLimit        *TeamLimitDetail       `json:"team_limit,omitempty"`
	Workflow         *WorkflowDetail        `json:"workflow,omitempty"`
	Goal             *GoalDetail            `json:"goal,omitempty"`
	Improvement      *ImprovementDetail     `json:"improvement,omitempty"`
	Purchase         *PurchaseDetail        `json:"purchase,omitempty"`
	Device           *DeviceDetail          `json:"device,omitempty"`
	Unsure           *UnsureDetail          `json:"unsure,omitempty"`
	Automation       *AutomationDetail      `json:"automation,omitempty"`
	MeetingExpiring  *MeetingExpiringDetail `json:"meeting_expiring,omitempty"`
	Update           *UpdateDetail          `json:"update,omitempty"`
	Reviewer         *ReviewerSummary       `json:"reviewer,omitempty"`
	Rewind           *RewindInfo            `json:"rewind,omitempty"`
	Technical        *TechnicalDetails      `json:"technical,omitempty"`
}

type StandingRule struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Rule       string     `json:"rule"`
	Scope      string     `json:"scope,omitempty"`
	Label      string     `json:"label"`
	ProjectID  string     `json:"project_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Revocable  bool       `json:"revocable"`
	ToolName   string     `json:"tool_name,omitempty"`
	Pattern    string     `json:"pattern,omitempty"`
	GrantKeyID string     `json:"grant_key_id,omitempty"`
}

type DoneSummary struct {
	StandingRules        []StandingRule `json:"standing_rules"`
	ReviewerDecisions30d int            `json:"reviewer_decisions_30d"`
}

type ListRequest struct {
	OwnerID   string
	View      string
	SessionID string
	Cursor    string
	Limit     int
	Now       time.Time
}

type ListResult struct {
	View          string       `json:"view"`
	Needs         int          `json:"needs"`
	UpdatesUnseen int          `json:"updates_unseen"`
	Items         []Item       `json:"items"`
	NextCursor    string       `json:"next_cursor,omitempty"`
	Unavailable   []string     `json:"unavailable,omitempty"`
	DoneSummary   *DoneSummary `json:"done_summary,omitempty"`
}

type GetResult struct {
	Item    *Item `json:"item"`
	Settled bool  `json:"settled"`
}

type Counts struct {
	Needs         int      `json:"needs"`
	UpdatesUnseen int      `json:"updates_unseen"`
	Unavailable   []string `json:"unavailable,omitempty"`
}

type SeenRequest struct {
	IDs       []string
	AllBefore *time.Time
}

type AboutContext struct {
	Text        string
	Detail      string
	Tainted     bool
	TaintSource string
}
