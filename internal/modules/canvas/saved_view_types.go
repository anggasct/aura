package canvas

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	FrameTypeViewUpdated = "view.updated"
	FrameTypeViewDraft   = "view.draft"
)

type SavedViewState string

const (
	SavedViewStateActive       SavedViewState = "active"
	SavedViewStateUpdating     SavedViewState = "updating"
	SavedViewStatePausedBudget SavedViewState = "paused_budget"
	SavedViewStateNeedsCheck   SavedViewState = "needs_check"
	SavedViewStateError        SavedViewState = "error"
)

type SavedViewSourceKind string

const (
	ViewSourceKeep           SavedViewSourceKind = "keep"
	ViewSourceRenew          SavedViewSourceKind = "renew"
	ViewSourceChange         SavedViewSourceKind = "change"
	ViewSourceProposalAccept SavedViewSourceKind = "proposal_accept"
	ViewSourceRestore        SavedViewSourceKind = "restore"
	ViewSourceMigratedPin    SavedViewSourceKind = "migrated_pin"
)

const ViewRecipeSchemaV1 = "view_recipe.v1"

type ViewResourceScopes struct {
	ProjectID      string   `json:"project_id,omitempty"`
	WorkspacePaths []string `json:"workspace_paths,omitempty"`
	AppIDs         []string `json:"app_ids,omitempty"`
}

type ViewRecipe struct {
	Schema                    string             `json:"schema"`
	OriginRequest             string             `json:"origin_request"`
	PinnedTools               []string           `json:"pinned_tools,omitempty"`
	ResourceScopes            ViewResourceScopes `json:"resource_scopes,omitempty"`
	StructuralSkeletonVersion int                `json:"structural_skeleton_version"`
}

type ViewPendingProposal struct {
	Blueprint   json.RawMessage `json:"blueprint"`
	Skeleton    json.RawMessage `json:"skeleton"`
	DiffSummary string          `json:"diff_summary"`
	Summary     string          `json:"summary,omitempty"`
	ProposedAt  time.Time       `json:"proposed_at"`
	Tainted     bool            `json:"tainted,omitempty"`
	TaintSource string          `json:"taint_source,omitempty"`
	Instruction string          `json:"instruction,omitempty"`
}

type SavedViewSummary struct {
	ID                     string         `json:"id"`
	Title                  string         `json:"title"`
	Subtitle               string         `json:"subtitle,omitempty"`
	SchemaVersion          SchemaVersion  `json:"schema_version"`
	CurrentVersion         int64          `json:"current_version"`
	ProjectID              string         `json:"project_id,omitempty"`
	OriginSessionID        string         `json:"origin_session_id,omitempty"`
	SourceLabel            string         `json:"source_label,omitempty"`
	State                  SavedViewState `json:"state"`
	Tainted                bool           `json:"tainted,omitempty"`
	TaintSource            string         `json:"taint_source,omitempty"`
	HasPendingProposal     bool           `json:"has_pending_proposal,omitempty"`
	PendingProposalSummary string         `json:"pending_proposal_summary,omitempty"`
	MCPServer              string         `json:"mcp_server,omitempty"`
	MCPConsented           bool           `json:"mcp_consented,omitempty"`
	MaxMonthlyCostMicros   int64          `json:"max_monthly_cost_micros"`
	ConsecutiveFailures    int            `json:"consecutive_failures,omitempty"`
	LastErrorCode          string         `json:"last_error_code,omitempty"`
	LastErrorMessage       string         `json:"last_error_message,omitempty"`
	LastRefreshedAt        string         `json:"last_refreshed_at,omitempty"`
	CreatedAt              time.Time      `json:"created_at"`
	UpdatedAt              time.Time      `json:"updated_at"`
}

type SavedViewRecord struct {
	ID                     string
	OwnerID                string
	Title                  string
	Subtitle               string
	SchemaVersion          SchemaVersion
	CurrentVersion         int64
	ProjectID              string
	OriginSessionID        string
	SourceLabel            string
	State                  SavedViewState
	Tainted                bool
	TaintSource            string
	RecipeJSON             json.RawMessage
	PendingProposalJSON    json.RawMessage
	PendingProposalSummary string
	MCPServer              string
	ResourceURI            string
	MCPConsentedAt         string
	MCPLastSnapshotHTML    string
	UpdatingOccurrenceID   string
	MaxMonthlyCostMicros   int64
	ConsecutiveFailures    int
	LastErrorCode          string
	LastErrorMessage       string
	LastRefreshedAt        string
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

func (r *SavedViewRecord) Summary() SavedViewSummary {
	return SavedViewSummary{
		ID:                     r.ID,
		Title:                  r.Title,
		Subtitle:               r.Subtitle,
		SchemaVersion:          r.SchemaVersion,
		CurrentVersion:         r.CurrentVersion,
		ProjectID:              r.ProjectID,
		OriginSessionID:        r.OriginSessionID,
		SourceLabel:            r.SourceLabel,
		State:                  r.State,
		Tainted:                r.Tainted,
		TaintSource:            r.TaintSource,
		HasPendingProposal:     len(r.PendingProposalJSON) > 0,
		PendingProposalSummary: r.PendingProposalSummary,
		MCPServer:              r.MCPServer,
		MCPConsented:           r.MCPConsentedAt != "",
		MaxMonthlyCostMicros:   r.MaxMonthlyCostMicros,
		ConsecutiveFailures:    r.ConsecutiveFailures,
		LastErrorCode:          r.LastErrorCode,
		LastErrorMessage:       r.LastErrorMessage,
		LastRefreshedAt:        r.LastRefreshedAt,
		CreatedAt:              r.CreatedAt,
		UpdatedAt:              r.UpdatedAt,
	}
}

type SavedViewVersion struct {
	ID                     string              `json:"id"`
	ViewID                 string              `json:"view_id"`
	Version                int64               `json:"version"`
	Blueprint              json.RawMessage     `json:"blueprint,omitempty"`
	StructuralSkeletonJSON json.RawMessage     `json:"-"`
	Summary                string              `json:"summary"`
	SourceKind             SavedViewSourceKind `json:"source_kind"`
	Tainted                bool                `json:"tainted"`
	TaintSource            string              `json:"taint_source,omitempty"`
	CostMicros             int64               `json:"cost_micros"`
	CreatedAt              time.Time           `json:"created_at"`
}

type SavedViewVersionSummary struct {
	ID          string              `json:"id"`
	Version     int64               `json:"version"`
	Summary     string              `json:"summary"`
	SourceKind  SavedViewSourceKind `json:"source_kind"`
	Tainted     bool                `json:"tainted"`
	TaintSource string              `json:"taint_source,omitempty"`
	CostMicros  int64               `json:"cost_micros"`
	CreatedAt   time.Time           `json:"created_at"`
}

type SavedViewFormDraft struct {
	ViewID       string          `json:"view_id"`
	FormActionID string          `json:"form_action_id"`
	BaseVersion  int64           `json:"base_version"`
	Values       json.RawMessage `json:"values"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type ViewScheduleInfo struct {
	JobID                     string          `json:"job_id,omitempty"`
	Enabled                   bool            `json:"enabled"`
	State                     string          `json:"state,omitempty"`
	When                      json.RawMessage `json:"when,omitempty"`
	IntervalSeconds           int64           `json:"interval_seconds,omitempty"`
	MaxMonthlyCostMicros      int64           `json:"max_monthly_cost_micros"`
	MonthlySpentMicros        int64           `json:"monthly_spent_micros"`
	LastRunCostMicros         int64           `json:"last_run_cost_micros"`
	ProjectedMonthlyCostMicro int64           `json:"projected_monthly_cost_micros"`
}

type SavedViewDetail struct {
	View                SavedViewSummary     `json:"view"`
	Blueprint           json.RawMessage      `json:"blueprint,omitempty"`
	MCPApp              *MCPAppDescriptor    `json:"mcp_app,omitempty"`
	MCPLastSnapshotHTML string               `json:"mcp_last_snapshot_html,omitempty"`
	MCPAppDisconnected  bool                 `json:"mcp_app_disconnected,omitempty"`
	Drafts              []SavedViewFormDraft `json:"drafts"`
	Schedule            *ViewScheduleInfo    `json:"schedule,omitempty"`
	PendingProposal     *ViewPendingProposal `json:"pending_proposal,omitempty"`
}

type SavedViewListFilter struct {
	OwnerID   string
	ProjectID string
	Query     string
	Cursor    string
	Limit     int
}

type KeepSavedViewInput struct {
	OwnerID          string
	Title            string
	Subtitle         string
	PanelID          string
	SessionID        string
	MessagePartID    string
	Markdown         string
	Blueprint        json.RawMessage
	ProjectID        string
	SourceLabel      string
	OriginRequest    string
	PinnedTools      []string
	WorkspacePaths   []string
	AppIDs           []string
	Tainted          bool
	TaintSource      string
	Schedule         *ConfigureViewScheduleInput
	IdempotencyKey   string
	AutonomousKeep   bool
	AutomationKeepOK bool
}

type UpdateSavedViewInput struct {
	OwnerID              string
	ViewID               string
	Title                *string
	ProjectID            *string
	MaxMonthlyCostMicros *int64
}

type ConfigureViewScheduleInput struct {
	Enabled              bool            `json:"enabled"`
	When                 json.RawMessage `json:"when,omitempty"`
	MaxMonthlyCostMicros *int64          `json:"max_monthly_cost_micros,omitempty"`
	ConfirmHighCost      bool            `json:"confirm_high_cost,omitempty"`
}

type ConfigureViewScheduleResult struct {
	Schedule                   ViewScheduleInfo `json:"schedule"`
	ProjectedMonthlyCostMicros int64            `json:"projected_monthly_cost_micros"`
	LastRunCostMicros          int64            `json:"last_run_cost_micros"`
}

type DroppedDraftField struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type NewerVersionConflict struct {
	CurrentVersion   int64               `json:"current_version"`
	ReconciledValues map[string]any      `json:"reconciled_values"`
	DroppedFields    []DroppedDraftField `json:"dropped_fields"`
}

func (c *NewerVersionConflict) Error() string {
	return "saved view has a newer version"
}

type SubmitViewActionInput struct {
	Version        int64           `json:"version"`
	ActionID       string          `json:"action_id"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	BridgeNonce    string          `json:"bridge_nonce,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
}

type SubmitViewActionResult struct {
	SubmittedTurn bool             `json:"submitted_turn"`
	SessionID     string           `json:"session_id"`
	TurnID        string           `json:"turn_id"`
	Tainted       bool             `json:"tainted"`
	TaintSource   turn.TaintSource `json:"taint_source"`
}

type ChangeViewInput struct {
	Instruction string `json:"instruction"`
	SessionID   string `json:"session_id,omitempty"`
}

type ChangeViewResult struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
}

// RenewalSessionID names the chat of one renewal run; only a call from it may write the view.
func RenewalSessionID(viewID, occurrenceID string) string {
	return "cron:view:" + viewID + ":" + occurrenceID
}

type CommitRefreshInput struct {
	TurnID    string
	SessionID string
	OwnerID   string
	ViewID    string
	Blueprint json.RawMessage
	Summary   string
	Unchanged bool
	Tainted   bool
	TaintSrc  string
}

type CommitRefreshResult struct {
	ViewID             string         `json:"view_id"`
	Committed          bool           `json:"committed"`
	Unchanged          bool           `json:"unchanged"`
	CurrentVersion     int64          `json:"current_version"`
	HasPendingProposal bool           `json:"has_pending_proposal"`
	DiffSummary        string         `json:"diff_summary,omitempty"`
	State              SavedViewState `json:"state"`
}

type RenewViewResult struct {
	ViewID       string         `json:"view_id"`
	OccurrenceID string         `json:"occurrence_id"`
	State        SavedViewState `json:"state"`
}

type ViewSchedulePort interface {
	GetViewSchedule(ctx context.Context, viewID string) (*ViewScheduleInfo, error)
	UpsertViewSchedule(ctx context.Context, view *SavedViewRecord, whenJSON json.RawMessage) (*ViewScheduleInfo, error)
	PauseViewSchedule(ctx context.Context, viewID string) error
	DeleteViewScheduleTx(ctx context.Context, viewID string) error
	CountActiveSubdailyViews(ctx context.Context, excludeViewID string) (int, error)
	EstimateWhenInterval(whenJSON json.RawMessage) (time.Duration, error)
	ConfirmViewSchedule(ctx context.Context, viewID string) error
	ResumeViewSchedule(ctx context.Context, viewID string) error
}

type ViewRenewalTurnRequest struct {
	OwnerID        string
	ViewID         string
	OccurrenceID   string
	OriginRequest  string
	PinnedTools    []string
	ProjectID      string
	WorkspacePaths []string
	AppIDs         []string
	Tainted        bool
	TaintSource    string
	MaxCostMicros  int64
	Current        json.RawMessage
}

type ViewRenewalTurnResult struct {
	CostMicros    int64
	SafeErrorCode string
	ErrorMessage  string
	Succeeded     bool
}

type ViewRenewalExecutor interface {
	RunViewRenewalTurn(ctx context.Context, req *ViewRenewalTurnRequest) (ViewRenewalTurnResult, error)
}

type ViewNotifier interface {
	NotifyViewEvent(ctx context.Context, ownerID, viewID, kind, title, message string)
}

type ViewToolUseReader interface {
	ReadOnlyToolsUsed(ctx context.Context, sessionID string) ([]string, error)
}

type AppReadOnlyChecker interface {
	IsAppReadOnlyVerified(ctx context.Context, appID string, pinnedTools []string) (verified bool, appName string)
}

type OwnerMonthlyBudgetReader interface {
	OwnerMonthlyBudgetMicros(ctx context.Context) int64
}

type ViewSessionCreator interface {
	CreateSessionForProject(ctx context.Context, ownerID, projectID, agentID string) (string, error)
	SessionExists(ctx context.Context, ownerID, sessionID string) bool
	SessionTaint(ctx context.Context, ownerID, sessionID string) (source string, tainted bool, err error)
}
