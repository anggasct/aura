package staff

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	SnapshotSchemaVersion = 1

	fallbackTaskTimeout       = 30 * time.Minute
	fallbackMaxTaskTimeout    = 4 * time.Hour
	maxTaskRunes              = 16000
	maxTaskRunesWithAfter     = 9000
	maxGroupTitleRunes        = 120
	maxTaskTitleRunes         = 80
	maxTaskSummaryRunes       = 120
	maxListedDelegations      = 100
	waiterLeaseDuration       = 60 * time.Second
	waiterLeaseRenewInterval  = 20 * time.Second
	waiterPollInterval        = 50 * time.Millisecond
	minExtendAmountMicros     = 100_000
	maxExtendAmountMicros     = 100_000_000
	maxServiceIdempotencyKeys = 512
)

type DelegationTaskSpec struct {
	Title          string        `json:"title,omitempty"`
	AgentID        string        `json:"agent_id,omitempty"`
	RoutingTags    []string      `json:"routing_tags,omitempty"`
	Task           string        `json:"task"`
	Access         string        `json:"access,omitempty"`
	DoneWhen       string        `json:"done_when,omitempty"`
	After          []int         `json:"after,omitempty"`
	Tools          []string      `json:"tools,omitempty"`
	BudgetTokens   int64         `json:"budget_tokens,omitempty"`
	Timeout        time.Duration `json:"-"`
	TimeoutSeconds int           `json:"timeout_seconds,omitempty"`
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	WorkspaceMode  string        `json:"workspace_mode,omitempty"`
	RepoPath       string        `json:"repo_path,omitempty"`
	BaseRef        string        `json:"base_ref,omitempty"`
}

type DelegateRequest struct {
	IdempotencyKey     string
	PrincipalClass     principal.Class
	OwnerID            string
	IsAgent            bool
	CoordinatorAgentID string
	ParentSessionID    string
	ParentTurnID       string
	ParentInvocation   string
	ParentOrigin       turn.Origin
	ParentReplyCtx     json.RawMessage
	ParentWakeupDepth  int
	ParentTainted      bool
	ParentTaintSource  string
	HasPrivateContext  bool
	ParentDeadline     time.Time
	ParentBudgetTokens int64
	ParentBudgetCost   float64
	ParentBudgetTools  int
	ExecutionTarget    *turn.ExecutionTarget
	Title              string
	Check              bool
	Background         bool
	Timeout            time.Duration
	Tasks              []DelegationTaskSpec
}

type MessageRequest struct {
	IdempotencyKey       string
	PrincipalClass       principal.Class
	OwnerID              string
	IsAgent              bool
	CallerAgentID        string
	ParentSessionID      string
	ParentTurnID         string
	RequireParentSession bool
	ParentOrigin         turn.Origin
	ParentWakeupDepth    int
	ParentTainted        bool
	ParentTaintSource    string
	ParentDeadline       time.Time
	ChildID              string
	Message              string
	Interrupt            bool
	Background           bool
	AdditionalTokens     int64
	Timeout              time.Duration
}

type MessageResponse struct {
	GroupID        string `json:"group_id,omitempty"`
	Round          int    `json:"round,omitempty"`
	ChildID        string `json:"child_id"`
	ChildSessionID string `json:"child_session_id,omitempty"`
	Generation     int    `json:"generation"`
	State          string `json:"state"`
	DeliveredMode  string `json:"delivered_mode"`
	Status         string `json:"status,omitempty"`
	Output         string `json:"output,omitempty"`
	TokensUsed     int64  `json:"tokens_used,omitempty"`
	CostMicros     int64  `json:"cost_micros,omitempty"`
	TimedOut       bool   `json:"timed_out,omitempty"`
	Tainted        bool   `json:"tainted"`
	Guidance       string `json:"guidance,omitempty"`
}

type DelegationOutcome struct {
	Position              int      `json:"position,omitempty"`
	Title                 string   `json:"title,omitempty"`
	ChildID               string   `json:"child_id"`
	ChildSessionID        string   `json:"child_session_id,omitempty"`
	SpecialistID          string   `json:"specialist_id"`
	SpecialistName        string   `json:"specialist_name"`
	TaskSummary           string   `json:"task_summary"`
	Access                string   `json:"access,omitempty"`
	ToolCount             int      `json:"tool_count"`
	WorkspaceMode         string   `json:"workspace_mode,omitempty"`
	DoneWhen              string   `json:"done_when,omitempty"`
	UncommittedLeftOut    bool     `json:"uncommitted_left_out,omitempty"`
	SkippedLargeFiles     int      `json:"skipped_large_files,omitempty"`
	SkippedSymlinks       int      `json:"skipped_symlinks,omitempty"`
	LimitReached          string   `json:"limit_reached,omitempty"`
	CopyUnavailableReason string   `json:"copy_unavailable_reason,omitempty"`
	CheckpointID          string   `json:"checkpoint_id,omitempty"`
	State                 string   `json:"state"`
	Status                string   `json:"status,omitempty"`
	Output                string   `json:"output,omitempty"`
	Background            bool     `json:"background"`
	BudgetTokens          int64    `json:"budget_tokens,omitempty"`
	TokensUsed            int64    `json:"tokens_used"`
	CostMicros            int64    `json:"cost_micros"`
	Tainted               bool     `json:"tainted"`
	Private               bool     `json:"private,omitempty"`
	StaleInput            bool     `json:"stale_input,omitempty"`
	ErrorCode             string   `json:"error_code,omitempty"`
	ErrorMessage          string   `json:"error_message,omitempty"`
	FailedTool            string   `json:"failed_tool,omitempty"`
	WorkspaceRoot         string   `json:"workspace_root,omitempty"`
	WorktreeBranch        string   `json:"worktree_branch,omitempty"`
	ChangedFiles          []string `json:"changed_files,omitempty"`
	CommitsAhead          int      `json:"commits_ahead,omitempty"`
	Dirty                 bool     `json:"dirty,omitempty"`
	DiffStat              string   `json:"diff_stat,omitempty"`
}

type PendingClarificationView struct {
	TokenID        string `json:"token_id"`
	ChildID        string `json:"child_id"`
	SpecialistID   string `json:"specialist_id"`
	SpecialistName string `json:"specialist_name"`
	Question       string `json:"question"`
	ContextSummary string `json:"context_summary,omitempty"`
	OwnerOnly      bool   `json:"owner_only,omitempty"`
	ExpiresAt      string `json:"expires_at"`
}

type MissingDelegation struct {
	ChildID        string `json:"child_id"`
	SpecialistID   string `json:"specialist_id"`
	SpecialistName string `json:"specialist_name"`
	Reason         string `json:"reason"`
	Detail         string `json:"detail,omitempty"`
}

type AttributionEntry struct {
	ChildID        string `json:"child_id"`
	SpecialistID   string `json:"specialist_id"`
	SpecialistName string `json:"specialist_name"`
	State          string `json:"state"`
	TokensUsed     int64  `json:"tokens_used"`
	CostMicros     int64  `json:"cost_micros"`
}

type DelegateResponse struct {
	GroupID               string                     `json:"group_id"`
	Round                 int                        `json:"round,omitempty"`
	State                 string                     `json:"state,omitempty"`
	Delegations           []DelegationOutcome        `json:"delegations"`
	PendingClarifications []PendingClarificationView `json:"pending_clarifications"`
	AwaitingClarification bool                       `json:"awaiting_clarification"`
	CompletedCount        int                        `json:"completed_count"`
	FailedCount           int                        `json:"failed_count"`
	TimedOutCount         int                        `json:"timed_out_count"`
	Tainted               bool                       `json:"tainted"`
	Missing               []MissingDelegation        `json:"missing"`
	Attribution           []AttributionEntry         `json:"attribution"`
	Check                 *CheckVerdict              `json:"check,omitempty"`
	Guidance              string                     `json:"guidance"`
}

type ListFilter struct {
	ParentSessionID string
	State           string
	Limit           int
}

type GroupListItem struct {
	GroupID     string `json:"group_id"`
	Title       string `json:"title"`
	State       string `json:"state"`
	NeedsYou    bool   `json:"needs_you"`
	Done        int    `json:"done"`
	Total       int    `json:"total"`
	SpentMicros int64  `json:"spent_micros"`
	UpdatedAt   string `json:"updated_at"`
}

type GroupListResponse struct {
	SchemaVersion int             `json:"schema_version"`
	Rows          []GroupListItem `json:"rows"`
}

type ShowGroupRequest struct {
	GroupID         string
	ParentSessionID string
	CheckSession    bool
	IsOwnerSurface  bool
	CallerAgentID   string
}

type GroupTaskView struct {
	Position              int      `json:"position"`
	Title                 string   `json:"title"`
	AgentID               string   `json:"agent_id"`
	SpecialistName        string   `json:"specialist_name"`
	Access                string   `json:"access,omitempty"`
	ToolCount             int      `json:"tool_count"`
	WorkspaceMode         string   `json:"workspace_mode,omitempty"`
	DoneWhen              string   `json:"done_when,omitempty"`
	UncommittedLeftOut    bool     `json:"uncommitted_left_out,omitempty"`
	SkippedLargeFiles     int      `json:"skipped_large_files,omitempty"`
	SkippedSymlinks       int      `json:"skipped_symlinks,omitempty"`
	LimitReached          string   `json:"limit_reached,omitempty"`
	CopyUnavailableReason string   `json:"copy_unavailable_reason,omitempty"`
	CheckpointID          string   `json:"checkpoint_id,omitempty"`
	After                 []int    `json:"after"`
	State                 string   `json:"state"`
	Attempt               int      `json:"attempt"`
	ChildID               string   `json:"child_id,omitempty"`
	Private               bool     `json:"private"`
	StaleInput            bool     `json:"stale_input,omitempty"`
	Output                string   `json:"output,omitempty"`
	TokensUsed            int64    `json:"tokens_used"`
	CostMicros            int64    `json:"cost_micros"`
	ErrorCode             string   `json:"error_code,omitempty"`
	ErrorMessage          string   `json:"error_message,omitempty"`
	WorkspaceRoot         string   `json:"workspace_root,omitempty"`
	WorktreeBranch        string   `json:"worktree_branch,omitempty"`
	ChangedFiles          []string `json:"changed_files,omitempty"`
	CommitsAhead          int      `json:"commits_ahead,omitempty"`
	Dirty                 bool     `json:"dirty,omitempty"`
}

type GroupDetailView struct {
	GroupID       string          `json:"group_id"`
	SessionID     string          `json:"session_id"`
	Title         string          `json:"title"`
	State         string          `json:"state"`
	Queued        bool            `json:"queued"`
	NeedsYou      bool            `json:"needs_you"`
	Round         int             `json:"round"`
	MaxCostMicros int64           `json:"max_cost_micros"`
	SpentMicros   int64           `json:"spent_micros"`
	CheckState    string          `json:"check_state"`
	Check         *CheckVerdict   `json:"check,omitempty"`
	CheckNotice   string          `json:"check_notice,omitempty"`
	Tainted       bool            `json:"tainted"`
	DeadlineAt    string          `json:"deadline_at"`
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     string          `json:"updated_at"`
	CompletedAt   string          `json:"completed_at,omitempty"`
	Tasks         []GroupTaskView `json:"tasks"`
}

type StaffSnapshotItem struct {
	ChildID              string   `json:"child_id"`
	ChildSessionID       string   `json:"child_session_id,omitempty"`
	SpecialistID         string   `json:"specialist_id"`
	SpecialistName       string   `json:"specialist_name"`
	TaskSummary          string   `json:"task_summary"`
	State                string   `json:"state"`
	Background           bool     `json:"background"`
	BudgetTokens         int64    `json:"budget_tokens,omitempty"`
	TokensUsed           int64    `json:"tokens_used"`
	CostMicros           int64    `json:"cost_micros"`
	Tainted              bool     `json:"tainted"`
	PendingClarification string   `json:"pending_clarification"`
	ErrorCode            string   `json:"error_code,omitempty"`
	ErrorMessage         string   `json:"error_message,omitempty"`
	FailedTool           string   `json:"failed_tool,omitempty"`
	WorkspaceRoot        string   `json:"workspace_root,omitempty"`
	WorktreeBranch       string   `json:"worktree_branch,omitempty"`
	ChangedFiles         []string `json:"changed_files,omitempty"`
	CommitsAhead         int      `json:"commits_ahead,omitempty"`
	Dirty                bool     `json:"dirty,omitempty"`
	DiffStat             string   `json:"diff_stat,omitempty"`
}

type StaffSnapshot struct {
	SchemaVersion int                 `json:"schema_version"`
	Rows          []StaffSnapshotItem `json:"rows"`
}

type CancelRequest struct {
	ParentSessionID string
	ParentTurnID    string
	ChildID         string
	GroupID         string
	All             bool
	Everywhere      bool
}

type RetryRequest struct {
	IdempotencyKey    string
	GroupID           string
	ParentSessionID   string
	CheckSession      bool
	ParentTurnID      string
	IsAgent           bool
	ParentWakeupDepth int
	Positions         []int
}

type RetryResponse struct {
	GroupID   string `json:"group_id"`
	Round     int    `json:"round"`
	Positions []int  `json:"positions"`
}

type FinishRequest struct {
	GroupID         string
	ParentSessionID string
	CheckSession    bool
}

type FinishResponse struct {
	GroupID string `json:"group_id"`
	State   string `json:"state"`
}

type ExtendRequest struct {
	IdempotencyKey  string
	GroupID         string
	ParentSessionID string
	CheckSession    bool
	IsAgent         bool
	AmountMicros    int64
}

type ExtendResponse struct {
	GroupID       string `json:"group_id"`
	MaxCostMicros int64  `json:"max_cost_micros"`
}

type ServiceDeps struct {
	Config        *Config
	Catalog       SpecialistCatalog
	Backend       DelegationBackend
	Store         *SQLiteStore
	Bus           *ClarificationBus
	GroupBus      *GroupBus
	Dispatcher    *Dispatcher
	Privacy       PrivacyResolver
	UsageCaps     UsageGroupCapStore
	ToolInspector ToolActivityInspector
	Snapshotter   TaskSnapshotter
	Approvals     ApprovalInspector
	TaintReader   TaintReader
	Secrets       secret.Source
	Now           func() time.Time
}

type Service struct {
	cfg           *Config
	catalog       SpecialistCatalog
	backend       DelegationBackend
	store         *SQLiteStore
	bus           *ClarificationBus
	groupBus      *GroupBus
	dispatcher    *Dispatcher
	privacy       PrivacyResolver
	usageCaps     UsageGroupCapStore
	toolInspector ToolActivityInspector
	snapshotter   TaskSnapshotter
	approvals     ApprovalInspector
	taintReader   TaintReader
	secrets       secret.Source
	now           func() time.Time

	extendMu      sync.Mutex
	idemMu        sync.Mutex
	extendResults map[string]ExtendResponse
	retryResults  map[string]RetryResponse
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.Catalog == nil {
		return nil, errNilArgument("catalog")
	}
	if deps.Backend == nil {
		return nil, errNilArgument("backend")
	}
	if deps.Store == nil {
		return nil, errNilArgument("store")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	bus := deps.Bus
	if bus == nil {
		bus = NewClarificationBus()
	}
	groupBus := deps.GroupBus
	if groupBus == nil {
		groupBus = NewGroupBus()
	}
	dispatcher := deps.Dispatcher
	if dispatcher == nil {
		var err error
		dispatcher, err = NewDispatcher(&DispatcherDeps{
			Config:        cfg,
			Store:         deps.Store,
			Catalog:       deps.Catalog,
			Backend:       deps.Backend,
			Privacy:       deps.Privacy,
			UsageCaps:     deps.UsageCaps,
			ToolInspector: deps.ToolInspector,
			Snapshotter:   deps.Snapshotter,
			Approvals:     deps.Approvals,
			Secrets:       deps.Secrets,
			GroupBus:      groupBus,
			ClarBus:       bus,
			Now:           now,
		})
		if err != nil {
			return nil, err
		}
	}
	return &Service{
		cfg:           cfg,
		catalog:       deps.Catalog,
		backend:       deps.Backend,
		store:         deps.Store,
		bus:           bus,
		groupBus:      groupBus,
		dispatcher:    dispatcher,
		privacy:       deps.Privacy,
		usageCaps:     deps.UsageCaps,
		toolInspector: deps.ToolInspector,
		snapshotter:   deps.Snapshotter,
		approvals:     deps.Approvals,
		taintReader:   deps.TaintReader,
		secrets:       deps.Secrets,
		now:           now,
		extendResults: make(map[string]ExtendResponse),
		retryResults:  make(map[string]RetryResponse),
	}, nil
}

func (s *Service) Dispatcher() *Dispatcher {
	if s == nil {
		return nil
	}
	return s.dispatcher
}

func (s *Service) ListSpecialists(coordinatorID string) []SpecialistInfo {
	if s == nil || s.catalog == nil {
		return nil
	}
	id := strings.TrimSpace(coordinatorID)
	if id == "" {
		id = "main"
	}
	return s.catalog.SpecialistsFor(id)
}

type resolvedTaskPlan struct {
	position           int
	title              string
	spec               SpecialistInfo
	task               string
	summary            string
	access             string
	doneWhen           string
	after              []int
	resolvedTools      []string
	budgetTokens       int64
	budgetCost         int64
	budgetTools        int
	timeout            time.Duration
	explicitTimeout    bool
	workspaceMode      string
	worktreeRoot       string
	repoPath           string
	baseRef            string
	resolvedWorkDir    string
	projectID          string
	folderID           string
	uncommittedLeftOut bool
	private            bool
	hasPrivateContext  bool
}

func (s *Service) timeoutLimits() (defaultTimeout, maxTimeout time.Duration) {
	defaultTimeout = fallbackTaskTimeout
	maxTimeout = fallbackMaxTaskTimeout
	if s != nil && s.backend != nil {
		if ta, ok := s.backend.(TimeoutAwareBackend); ok {
			d, m := ta.TimeoutLimits()
			if d > 0 {
				defaultTimeout = d
			}
			if m > 0 {
				maxTimeout = m
			}
		}
	}
	if maxTimeout < defaultTimeout {
		maxTimeout = defaultTimeout
	}
	return defaultTimeout, maxTimeout
}

func (s *Service) defaultToolCalls() int {
	if s != nil && s.cfg != nil && s.cfg.DefaultToolCalls > 0 {
		return s.cfg.DefaultToolCalls
	}
	return defaultStaffToolCalls
}

func (s *Service) isActingTool(name string) bool {
	if s == nil || s.toolInspector == nil {
		return true
	}
	return s.toolInspector.IsActingTool(name)
}

func (s *Service) deriveGroupDuration(plans []resolvedTaskPlan) time.Duration {
	defaultTimeout, maxTimeout := s.timeoutLimits()
	configured := time.Duration(s.cfg.GroupMaxDuration)
	if configured <= 0 {
		configured = defaultGroupMaxDuration
	}
	dist := make([]time.Duration, len(plans))
	var compute func(idx int) time.Duration
	compute = func(idx int) time.Duration {
		if dist[idx] > 0 {
			return dist[idx]
		}
		var maxDep time.Duration
		for _, dep := range plans[idx].after {
			if dep >= 1 && dep <= len(plans) {
				if d := compute(dep - 1); d > maxDep {
					maxDep = d
				}
			}
		}
		step := plans[idx].timeout
		if configured < defaultTimeout && !plans[idx].explicitTimeout && step > configured {
			step = configured
		}
		dist[idx] = maxDep + step
		return dist[idx]
	}
	var criticalPath time.Duration
	for i := range plans {
		if d := compute(i); d > criticalPath {
			criticalPath = d
		}
	}
	dur := max(configured, criticalPath)
	if maxTimeout > 0 && dur > maxTimeout {
		dur = maxTimeout
	}
	return dur
}

func (s *Service) deriveGroupDurationForTasks(tasks []GroupTaskRecord) time.Duration {
	defaultTimeout, maxTimeout := s.timeoutLimits()
	configured := time.Duration(s.cfg.GroupMaxDuration)
	if configured <= 0 {
		configured = defaultGroupMaxDuration
	}
	byPos := make(map[int]*GroupTaskRecord, len(tasks))
	for i := range tasks {
		byPos[tasks[i].Position] = &tasks[i]
	}
	dist := make(map[int]time.Duration, len(tasks))
	visiting := make(map[int]bool, len(tasks))
	var compute func(pos int) time.Duration
	compute = func(pos int) time.Duration {
		if d, ok := dist[pos]; ok {
			return d
		}
		if visiting[pos] {
			return 0
		}
		t := byPos[pos]
		if t == nil {
			return 0
		}
		visiting[pos] = true
		var maxDep time.Duration
		for _, dep := range t.AfterPositions() {
			if d := compute(dep); d > maxDep {
				maxDep = d
			}
		}
		delete(visiting, pos)
		step := defaultTimeout
		explicit := false
		if decoded, err := t.DecodeRequest(); err == nil && decoded.TimeoutNanos > 0 {
			step = time.Duration(decoded.TimeoutNanos)
			explicit = step != defaultTimeout
		}
		if configured < defaultTimeout && !explicit && step > configured {
			step = configured
		}
		dist[pos] = maxDep + step
		return dist[pos]
	}
	var criticalPath time.Duration
	for i := range tasks {
		if d := compute(tasks[i].Position); d > criticalPath {
			criticalPath = d
		}
	}
	dur := max(configured, criticalPath)
	if maxTimeout > 0 && dur > maxTimeout {
		dur = maxTimeout
	}
	return dur
}

func (s *Service) Delegate(ctx context.Context, req *DelegateRequest) (DelegateResponse, error) {
	if s == nil || s.catalog == nil || s.backend == nil || s.store == nil {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeUnavailable, "staff service is unavailable"))
	}
	if req == nil {
		return DelegateResponse{}, markPreFlight(errNilArgument("request"))
	}
	if req.PrincipalClass != principal.ClassOwner {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "only owner principals may delegate to specialists"))
	}
	if req.ParentOrigin == turn.OriginChild || req.ParentOrigin == turn.OriginWorkflow {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "nested delegation from %s origin is not permitted", req.ParentOrigin))
	}
	isAgent := req.IsAgent || (req.ParentWakeupDepth > 0 && req.ParentTurnID != "")
	if req.ParentWakeupDepth >= maxStaffWakeupDepth {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "delegation wakeup depth limit (%d) reached", maxStaffWakeupDepth))
	}
	if len(req.Tasks) == 0 {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "at least one delegation task is required"))
	}
	if len(req.Tasks) > s.cfg.MaxFanOut {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeFanOutExceeded, "requested %d parallel tasks exceeds max_fan_out (%d)", len(req.Tasks), s.cfg.MaxFanOut))
	}
	coordinatorID := strings.TrimSpace(req.CoordinatorAgentID)
	if coordinatorID == "" {
		coordinatorID = "main"
	}
	now := s.now().UTC()
	var remainingDeadline time.Duration
	if !req.Background && !req.ParentDeadline.IsZero() {
		remainingDeadline = req.ParentDeadline.UTC().Sub(now)
		if remainingDeadline <= 0 {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeBudgetExceeded, "parent turn deadline already expired"))
		}
	}

	var screen secret.Screen
	if s.secrets != nil {
		snap, err := s.secrets.Snapshot(ctx)
		if err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, err, "secret screening failed closed"))
		}
		screen = snap
	}

	groupTitle := strings.TrimSpace(req.Title)
	if groupTitle != "" {
		if utf8.RuneCountInString(groupTitle) > maxGroupTitleRunes {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "title must be between 1 and %d runes", maxGroupTitleRunes))
		}
		if _, matched := secret.MatchSensitive(groupTitle, screen); matched {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "title contains sensitive secret material and was blocked"))
		}
	}

	taskCount := int64(len(req.Tasks))
	var perTaskTokenCap int64
	if !req.Background && req.ParentBudgetTokens > 0 {
		perTaskTokenCap = req.ParentBudgetTokens / taskCount
		if perTaskTokenCap < 1 {
			perTaskTokenCap = 1
		}
	}
	var perTaskCostMicros int64
	if !req.Background && req.ParentBudgetCost > 0 {
		totalMicros := int64(req.ParentBudgetCost * 1_000_000)
		perTaskCostMicros = totalMicros / taskCount
		if perTaskCostMicros < 1 {
			perTaskCostMicros = 1
		}
	}
	var perTaskToolsCap int
	if !req.Background && req.ParentBudgetTools > 0 {
		perTaskToolsCap = req.ParentBudgetTools / len(req.Tasks)
		if perTaskToolsCap < 1 {
			perTaskToolsCap = 1
		}
	}

	var toolRestriction *turn.ToolRestriction
	if r := turn.ToolRestrictionFrom(ctx); r != nil {
		toolRestriction = &turn.ToolRestriction{
			Allowed:           slices.Clone(r.Allowed),
			AllowedRecipients: slices.Clone(r.AllowedRecipients),
			AllowedDomains:    slices.Clone(r.AllowedDomains),
			DenyDestructive:   r.DenyDestructive,
			DenyTrustGrant:    r.DenyTrustGrant,
		}
	}
	var restrictionSet map[string]struct{}
	if toolRestriction != nil && len(toolRestriction.Allowed) > 0 {
		restrictionSet = make(map[string]struct{}, len(toolRestriction.Allowed))
		for _, name := range toolRestriction.Allowed {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				restrictionSet[trimmed] = struct{}{}
			}
		}
	}

	parentSessionPrivateReads := false
	if s.toolInspector != nil && strings.TrimSpace(req.ParentSessionID) != "" {
		if calls, cErr := s.toolInspector.ListChildToolCalls(ctx, req.ParentSessionID); cErr == nil {
			for _, call := range calls {
				if tools.IsLocalOrPrivateReadTool(call.Name) {
					parentSessionPrivateReads = true
					break
				}
			}
		}
	}

	defaultTimeout, maxTimeout := s.timeoutLimits()
	defaultToolCalls := s.defaultToolCalls()

	plans := make([]resolvedTaskPlan, len(req.Tasks))
	for i := range req.Tasks {
		t := &req.Tasks[i]
		pos := i + 1
		taskText := strings.TrimSpace(t.Task)
		maxLen := maxTaskRunes
		if len(t.After) > 0 {
			maxLen = maxTaskRunesWithAfter
		}
		if taskText == "" || utf8.RuneCountInString(taskText) > maxLen {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d must be between 1 and %d runes", pos, maxLen))
		}
		if _, matched := secret.MatchSensitive(taskText, screen); matched {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "task %d contains sensitive secret material and was blocked", pos))
		}
		taskTitle := strings.TrimSpace(t.Title)
		if taskTitle != "" {
			if utf8.RuneCountInString(taskTitle) > maxTaskTitleRunes {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d title must be between 1 and %d runes", pos, maxTaskTitleRunes))
			}
			if _, matched := secret.MatchSensitive(taskTitle, screen); matched {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "task %d title contains sensitive secret material and was blocked", pos))
			}
		} else {
			taskTitle = truncateRunesCount(summarizeDelegationTask(taskText, screen), maxTaskTitleRunes)
			if taskTitle == "" {
				taskTitle = fmt.Sprintf("Task %d", pos)
			}
		}

		rawAccess := strings.TrimSpace(t.Access)
		var access string
		switch rawAccess {
		case "", TaskAccessRead:
			access = TaskAccessRead
		case TaskAccessWrite:
			access = TaskAccessWrite
		default:
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d access must be read or write", pos))
		}

		doneWhen := strings.TrimSpace(t.DoneWhen)
		if t.DoneWhen != "" && doneWhen == "" {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d done_when must be between 1 and %d runes", pos, maxDoneWhenRunes))
		}
		if doneWhen != "" {
			if utf8.RuneCountInString(doneWhen) > maxDoneWhenRunes {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d done_when must be between 1 and %d runes", pos, maxDoneWhenRunes))
			}
			if _, matched := secret.MatchSensitive(doneWhen, screen); matched {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "task %d done_when contains sensitive secret material and was blocked", pos))
			}
		}

		after := slices.Clone(t.After)
		slices.Sort(after)
		after = slices.Compact(after)
		for _, dep := range after {
			if dep < 1 || dep > len(req.Tasks) || dep == pos {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeTaskCycle, "task %d has invalid dependency position %d", pos, dep))
			}
		}

		var preferID *string
		if id := strings.TrimSpace(t.AgentID); id != "" {
			preferID = &id
		}
		spec, err := s.catalog.ResolveSpecialist(coordinatorID, t.RoutingTags, preferID)
		if fault.HasCode(err, ErrorCodeGeneralDisabled) {
			return DelegateResponse{}, markPreFlight(err)
		}
		if err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodeSpecialistDenied, err, "task %d specialist resolution failed", pos))
		}
		rawAllowedTools, allowed := s.catalog.EffectiveDelegatedTools(coordinatorID, spec.ID)
		if !allowed {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeSpecialistDenied, "coordinator %q is not permitted to delegate to specialist %q", coordinatorID, spec.ID))
		}
		allowedTools := make([]string, 0, len(rawAllowedTools))
		allowedSet := make(map[string]struct{}, len(rawAllowedTools))
		for _, rawName := range rawAllowedTools {
			name := strings.TrimSpace(rawName)
			if name == "" || tools.IsForbiddenChildCapability(name) {
				continue
			}
			if restrictionSet != nil {
				if _, ok := restrictionSet[name]; !ok {
					continue
				}
			}
			if _, dup := allowedSet[name]; dup {
				continue
			}
			allowedSet[name] = struct{}{}
			allowedTools = append(allowedTools, name)
		}

		var candidateTools []string
		if len(t.Tools) > 0 {
			candidateTools = make([]string, 0, len(t.Tools))
			for _, rawTool := range t.Tools {
				name := strings.TrimSpace(rawTool)
				if name == "" {
					continue
				}
				if tools.IsForbiddenChildCapability(name) {
					return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "tool %q is forbidden for delegated workers", name))
				}
				if access == TaskAccessRead && s.isActingTool(name) {
					return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeAccessTooLow, "tool %q requires access=write", name))
				}
				if _, ok := allowedSet[name]; !ok {
					return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "tool %q is not permitted for specialist %q", name, spec.ID))
				}
				if !slices.Contains(candidateTools, name) {
					candidateTools = append(candidateTools, name)
				}
			}
		} else {
			candidateTools = allowedTools
		}
		resolvedTools := make([]string, 0, len(candidateTools))
		for _, name := range candidateTools {
			if access == TaskAccessRead && s.isActingTool(name) {
				continue
			}
			resolvedTools = append(resolvedTools, name)
		}
		slices.Sort(resolvedTools)
		resolvedTools = slices.Compact(resolvedTools)
		if len(resolvedTools) == 0 {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeNoTools, "task %d has no permitted tools for access=%s", pos, access))
		}

		if t.BudgetTokens < 0 {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d budget_tokens must be >= 0", pos))
		}
		budgetTokens := s.resolveTaskBudgetTokens(t.BudgetTokens, spec.DefaultBudgetTokens, perTaskTokenCap)
		budgetTools := defaultToolCalls
		if perTaskToolsCap > 0 && perTaskToolsCap < budgetTools {
			budgetTools = perTaskToolsCap
		}
		explicitTimeout := false
		timeout := t.Timeout
		if timeout > 0 {
			explicitTimeout = true
		} else if t.TimeoutSeconds > 0 {
			timeout = time.Duration(t.TimeoutSeconds) * time.Second
			explicitTimeout = true
		}
		if timeout <= 0 && req.Timeout > 0 {
			timeout = req.Timeout
			explicitTimeout = true
		}
		if timeout <= 0 {
			timeout = defaultTimeout
		}
		if maxTimeout > 0 && timeout > maxTimeout {
			timeout = maxTimeout
		}
		if !req.Background && remainingDeadline > 0 && timeout > remainingDeadline {
			timeout = remainingDeadline
		}

		workspaceMode := strings.TrimSpace(t.WorkspaceMode)
		repoPath := strings.TrimSpace(t.RepoPath)
		baseRef := strings.TrimSpace(t.BaseRef)
		if workspaceMode != "" && workspaceMode != WorkspaceModeShared && workspaceMode != WorkspaceModeWorktree {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d workspace_mode must be shared or worktree", pos))
		}
		if workspaceMode == WorkspaceModeShared && baseRef != "" {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d base_ref cannot be used with workspace_mode=shared", pos))
		}
		if len(repoPath) > maxRepoPathBytes || strings.ContainsRune(repoPath, 0) {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d repo_path is invalid", pos))
		}
		if len(baseRef) > maxBaseRefBytes {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d base_ref exceeds %d bytes", pos, maxBaseRefBytes))
		}
		if err := workspace.ValidateWorktreeBaseRef(baseRef); err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodeInvalidArgument, err, "task %d invalid base_ref", pos))
		}

		var resolvedWorkDir, worktreeRoot, projectID, folderID string
		var uncommittedLeftOut bool
		if req.ExecutionTarget != nil && req.ExecutionTarget.HasFolders() && !req.ExecutionTarget.IsNode() {
			folder, _, fErr := toolbroker.ResolveStationFolder(&toolbroker.ToolRequest{ExecutionTarget: req.ExecutionTarget}, "", repoPath)
			if fErr != nil {
				return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, fErr, "task %d %s", pos, fErr.Error()))
			}
			var targetDir string
			switch {
			case repoPath == "":
				targetDir = folder.RootPath
			case filepath.IsAbs(repoPath):
				if _, relErr := toolbroker.RelativePathInFolder(folder.RootPath, repoPath); relErr != nil {
					return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, relErr, "task %d %s", pos, relErr.Error()))
				}
				targetDir = filepath.Clean(repoPath)
			default:
				if relErr := workspace.ValidateRelative(repoPath); relErr != nil {
					return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, relErr, "task %d repo_path must stay inside the attached project folder", pos))
				}
				targetDir = filepath.Join(folder.RootPath, filepath.FromSlash(repoPath))
			}
			canonRoot, rootErr := workspace.CanonicalizePath(folder.RootPath)
			if rootErr != nil {
				return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, rootErr, "task %d project folder could not be resolved", pos))
			}
			canonTarget, targetErr := workspace.CanonicalizePath(targetDir)
			if targetErr != nil {
				return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, targetErr, "task %d target work folder could not be resolved", pos))
			}
			if !workspace.IsPathWithin(canonRoot, canonTarget) {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "task %d repo_path escapes the attached project folder", pos))
			}
			projectID = req.ExecutionTarget.ProjectID
			folderID = folder.ID
			worktreeRoot = canonRoot
			if access == TaskAccessWrite {
				if folder.ReadOnly {
					return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "task %d cannot write to read-only project folder", pos))
				}
				gitStatus := workspace.InspectGitRepo(ctx, canonTarget)
				gitInFolder := gitStatus.IsGitRepo && workspace.IsPathWithin(canonRoot, gitStatus.RepoRoot)
				switch workspaceMode {
				case WorkspaceModeWorktree:
					if gitStatus.IsGitRepo && !gitInFolder {
						return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "task %d git repository root escapes the attached project folder", pos))
					}
					if gitInFolder {
						uncommittedLeftOut = gitStatus.Uncommitted
					}
				case "":
					if gitInFolder {
						workspaceMode = WorkspaceModeWorktree
						uncommittedLeftOut = gitStatus.Uncommitted
					} else {
						workspaceMode = WorkspaceModeShared
						resolvedWorkDir = canonTarget
					}
				case WorkspaceModeShared:
					resolvedWorkDir = canonTarget
				}
			} else if workspaceMode == "" {
				workspaceMode = WorkspaceModeShared
			}
		} else if repoPath != "" && workspaceMode != WorkspaceModeWorktree {
			_, _, fErr := toolbroker.ResolveStationFolder(&toolbroker.ToolRequest{ExecutionTarget: req.ExecutionTarget}, "", repoPath)
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, fErr, "task %d %s", pos, fErr.Error()))
		}

		isPrivate := isAgentLocalOnly(s.privacy, spec.ID)
		hasPrivateCtx := req.HasPrivateContext || isPrivate || parentSessionPrivateReads

		plans[i] = resolvedTaskPlan{
			position:           pos,
			title:              taskTitle,
			spec:               spec,
			task:               taskText,
			summary:            summarizeDelegationTask(taskText, screen),
			access:             access,
			doneWhen:           doneWhen,
			after:              after,
			resolvedTools:      resolvedTools,
			budgetTokens:       budgetTokens,
			budgetCost:         perTaskCostMicros,
			budgetTools:        budgetTools,
			timeout:            timeout,
			explicitTimeout:    explicitTimeout,
			workspaceMode:      workspaceMode,
			worktreeRoot:       worktreeRoot,
			repoPath:           repoPath,
			baseRef:            baseRef,
			resolvedWorkDir:    resolvedWorkDir,
			projectID:          projectID,
			folderID:           folderID,
			uncommittedLeftOut: uncommittedLeftOut,
			private:            isPrivate,
			hasPrivateContext:  hasPrivateCtx,
		}
	}

	if err := validateTaskDAG(plans); err != nil {
		return DelegateResponse{}, markPreFlight(err)
	}
	for i := range plans {
		for _, depPos := range plans[i].after {
			if plans[depPos-1].private && !plans[i].private {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePrivateDependency, "task %d depends on local-only task %d but is not local-only", plans[i].position, depPos))
			}
			if plans[depPos-1].hasPrivateContext {
				plans[i].hasPrivateContext = true
			}
		}
	}

	if groupTitle == "" {
		groupTitle = plans[0].title
	}

	parentTainted := req.ParentTainted
	parentTaintSource := strings.TrimSpace(req.ParentTaintSource)
	if !parentTainted && s.taintReader != nil && strings.TrimSpace(req.ParentSessionID) != "" {
		mark, ok, err := s.taintReader.SessionTaint(ctx, req.ParentSessionID, "", req.OwnerID)
		if err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodeUnavailable, err, "check parent session taint"))
		}
		if ok {
			parentTainted = true
			parentTaintSource = string(mark.Source)
		}
	}

	var budgetPool, budgetScopeKey string
	if attr, ok := aurausage.AttributionFromContext(ctx); ok {
		budgetPool = attr.BudgetPool
		budgetScopeKey = attr.ScopeKey
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		var err error
		idemKey, err = mintGroupID()
		if err != nil {
			return DelegateResponse{}, err
		}
	}
	requestDigest := computeDelegateDigest(groupTitle, req.Check, plans)
	replyCtxJSON := strings.TrimSpace(string(req.ParentReplyCtx))
	maxCost := s.cfg.GroupMaxCostMicros
	if maxCost <= 0 {
		maxCost = defaultGroupMaxCostMicros
	}
	maxDur := s.deriveGroupDuration(plans)
	wakeupDepth := 0
	if isAgent {
		wakeupDepth = req.ParentWakeupDepth
	}

	var group GroupRecord
	var tasks []GroupTaskRecord
	var alreadyDeliveredToWaiter bool
	if err := s.store.RunInTx(ctx, func(txCtx context.Context) error {
		existing, found, gErr := s.store.GetGroupByIdempotencyKey(txCtx, req.ParentSessionID, idemKey)
		if gErr != nil {
			return gErr
		}
		if found {
			if existing.RequestDigest != requestDigest {
				return Errorf(ErrorCodeConflict, "staff.delegate idempotency key conflicts with existing group")
			}
			group = existing
			var tErr error
			tasks, tErr = s.store.ListGroupTasks(txCtx, existing.ID)
			if tErr != nil {
				return tErr
			}
			if !req.Background && existing.DeliveredTo == idemKey && existing.DeliveredRound == existing.Round {
				alreadyDeliveredToWaiter = true
			}
			return nil
		}
		groupID, idErr := mintGroupID()
		if idErr != nil {
			return idErr
		}
		waiterID := ""
		var waiterUntil time.Time
		if !req.Background {
			waiterID = idemKey
			waiterUntil = now.Add(waiterLeaseDuration)
		}
		group = GroupRecord{
			ID:                     groupID,
			SessionID:              req.ParentSessionID,
			ParentAgentID:          coordinatorID,
			ParentOrigin:           string(req.ParentOrigin),
			ParentReplyContextJSON: replyCtxJSON,
			IdempotencyKey:         idemKey,
			RequestDigest:          requestDigest,
			Title:                  groupTitle,
			State:                  GroupStateWorking,
			Round:                  1,
			RoundTurnID:            strings.TrimSpace(req.ParentTurnID),
			WakeupDepth:            wakeupDepth,
			Tainted:                parentTainted,
			TaintSource:            parentTaintSource,
			MaxCostMicros:          maxCost,
			DeadlineAt:             now.Add(maxDur),
			CheckRequested:         req.Check,
			CheckState:             CheckStateNone,
			WaiterID:               waiterID,
			WaiterUntil:            waiterUntil,
			CreatedAt:              now,
			UpdatedAt:              now,
		}
		tasks = make([]GroupTaskRecord, len(plans))
		for i := range plans {
			p := &plans[i]
			storedReq := StoredTaskRequest{
				Prompt:             p.task,
				Access:             p.access,
				DoneWhen:           p.doneWhen,
				RequestedTools:     slices.Clone(p.resolvedTools),
				AllowedTools:       slices.Clone(p.resolvedTools),
				ToolsResolved:      true,
				BudgetTokens:       p.budgetTokens,
				BudgetCost:         p.budgetCost,
				BudgetTools:        p.budgetTools,
				TimeoutNanos:       int64(p.timeout),
				WorkspaceMode:      p.workspaceMode,
				WorktreeRoot:       p.worktreeRoot,
				RepoPath:           p.repoPath,
				BaseRef:            p.baseRef,
				ResolvedWorkDir:    p.resolvedWorkDir,
				ProjectID:          p.projectID,
				FolderID:           p.folderID,
				HasPrivateContext:  p.hasPrivateContext,
				UncommittedLeftOut: p.uncommittedLeftOut,
				ExecutionTarget:    req.ExecutionTarget.Clone(),
				ToolRestriction:    toolRestriction,
				BudgetPool:         budgetPool,
				BudgetScopeKey:     budgetScopeKey,
				OwnerID:            cmp.Or(strings.TrimSpace(req.OwnerID), principal.OwnerID),
				PrincipalClass:     req.PrincipalClass,
				TaskSummary:        p.summary,
			}
			reqBytes, mErr := json.Marshal(storedReq)
			if mErr != nil {
				return mErr
			}
			afterBytes, aErr := json.Marshal(p.after)
			if aErr != nil {
				return aErr
			}
			if string(afterBytes) == "null" {
				afterBytes = []byte("[]")
			}
			tasks[i] = GroupTaskRecord{
				GroupID:         groupID,
				Position:        p.position,
				Title:           p.title,
				AgentID:         p.spec.ID,
				Access:          p.access,
				DoneWhen:        p.doneWhen,
				WorkspaceMode:   p.workspaceMode,
				ResolvedWorkDir: p.resolvedWorkDir,
				RequestJSON:     string(reqBytes),
				AfterJSON:       string(afterBytes),
				State:           TaskStateWaiting,
				Attempt:         1,
				Private:         p.private,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
		}
		if err := s.store.CreateGroup(txCtx, &group, tasks); err != nil {
			return err
		}
		if s.usageCaps != nil {
			if err := s.usageCaps.SetGroupCap(txCtx, GroupUsageKey(groupID), maxCost); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return DelegateResponse{}, err
	}

	allowPrivate := CanExposePrivateContent(!isAgent, isAgentLocalOnly(s.privacy, coordinatorID))
	if alreadyDeliveredToWaiter {
		return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, ""), nil
	}

	if s.dispatcher != nil {
		_ = s.dispatcher.DispatchOnce(ctx)
		s.dispatcher.Nudge()
	}

	freshGroup, found, gErr := s.store.GetGroup(ctx, group.ID)
	if gErr == nil && found {
		group = freshGroup
	}
	freshTasks, tErr := s.store.ListGroupTasks(ctx, group.ID)
	if tErr == nil {
		tasks = freshTasks
	}

	if req.Background {
		return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, ""), nil
	}

	var waitMaxTimeout time.Duration
	for i := range plans {
		if plans[i].timeout > waitMaxTimeout {
			waitMaxTimeout = plans[i].timeout
		}
	}
	if waitMaxTimeout <= 0 {
		waitMaxTimeout, _ = s.timeoutLimits()
	}
	waitDeadline := s.now().UTC().Add(waitMaxTimeout)
	if !req.ParentDeadline.IsZero() && req.ParentDeadline.UTC().Before(waitDeadline) {
		waitDeadline = req.ParentDeadline.UTC()
	}

	return s.waitForGroupRound(ctx, group.ID, group.Round, idemKey, allowPrivate, waitDeadline)
}

func (s *Service) waitForGroupRound(ctx context.Context, groupID string, round int, waiterID string, allowPrivate bool, waitDeadline time.Time) (DelegateResponse, error) {
	notify := make(chan struct{}, 1)
	signalNotify := func() {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
	unsubGroup := s.groupBus.Subscribe(func(id string) {
		if id == groupID {
			signalNotify()
		}
	})
	defer unsubGroup()
	unsubSettle := s.backend.SubscribeSettlement(func(string) {
		signalNotify()
	})
	defer unsubSettle()
	unsubClar := s.bus.Subscribe(func(string) {
		signalNotify()
	})
	defer unsubClar()

	now := s.now().UTC()
	waitDur := waitDeadline.Sub(now)
	if waitDur < 0 {
		waitDur = 0
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	poll := time.NewTicker(waiterPollInterval)
	defer poll.Stop()
	renew := time.NewTicker(waiterLeaseRenewInterval)
	defer renew.Stop()

	for {
		if s.dispatcher != nil {
			_ = s.dispatcher.DispatchOnce(ctx)
		}
		group, found, err := s.store.GetGroup(ctx, groupID)
		if err != nil {
			return DelegateResponse{}, err
		}
		if !found {
			return DelegateResponse{}, Errorf(ErrorCodeGroupNotFound, "group %q not found", groupID)
		}
		tasks, err := s.store.ListGroupTasks(ctx, groupID)
		if err != nil {
			return DelegateResponse{}, err
		}

		childIDs := collectTaskChildIDs(tasks)
		if len(childIDs) > 0 {
			pendingClars, cErr := s.store.ListPendingByChildIDs(ctx, childIDs)
			if cErr == nil && len(pendingClars) > 0 {
				_ = s.store.ClearWaiterLease(ctx, groupID, waiterID, s.now().UTC())
				for i := range pendingClars {
					if !pendingClars[i].OwnerOnly {
						_ = s.store.MarkWakeupDeliveredIfPending(ctx, pendingClars[i].TokenID, s.now().UTC())
					}
				}
				return s.buildGroupDelegateResponse(ctx, &group, tasks, pendingClars, allowPrivate, false, "A task paused to ask a question. The group continues in the background."), nil
			}
			if s.approvals != nil {
				if hasApproval, aErr := s.approvals.HasPendingApprovalForChildren(ctx, childIDs); aErr == nil && hasApproval {
					_ = s.store.ClearWaiterLease(ctx, groupID, waiterID, s.now().UTC())
					return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, "A task is waiting for owner approval. The group continues in the background."), nil
				}
			}
		}

		if group.State == GroupStatePausedLimit {
			_ = s.store.ClearWaiterLease(ctx, groupID, waiterID, s.now().UTC())
			return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, "The group paused at its spending limit. The owner can extend it or finish with completed parts."), nil
		}

		if group.Round != round || IsSettledGroupState(group.State) {
			if group.DeliveredTo == waiterID && group.DeliveredRound == round {
				return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, ""), nil
			}
			if group.State == GroupStateCancelled {
				return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, "The group was cancelled."), nil
			}
			taken, takeErr := s.store.TakeWaiterReport(ctx, groupID, round, waiterID, s.now().UTC())
			if takeErr != nil {
				return DelegateResponse{}, takeErr
			}
			if taken {
				return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, ""), nil
			}
			return DelegateResponse{
				GroupID:               group.ID,
				Round:                 group.Round,
				State:                 group.State,
				Delegations:           []DelegationOutcome{},
				PendingClarifications: []PendingClarificationView{},
				Missing:               []MissingDelegation{},
				Attribution:           []AttributionEntry{},
				Guidance:              "reported separately",
			}, nil
		}

		select {
		case <-notify:
		case <-poll.C:
		case <-renew.C:
			leaseNow := s.now().UTC()
			_, _ = s.store.SetWaiterLease(ctx, groupID, round, waiterID, leaseNow.Add(waiterLeaseDuration), leaseNow)
		case <-timer.C:
			_ = s.store.ClearWaiterLease(context.WithoutCancel(ctx), groupID, waiterID, s.now().UTC())
			if s.dispatcher != nil {
				s.dispatcher.Nudge()
			}
			return s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, true, "Wait timed out; the group continues in the background and will report when finished."), nil
		case <-ctx.Done():
			_ = s.store.ClearWaiterLease(context.WithoutCancel(ctx), groupID, waiterID, s.now().UTC())
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				if s.dispatcher != nil {
					s.dispatcher.Nudge()
				}
				return s.buildGroupDelegateResponse(context.WithoutCancel(ctx), &group, tasks, nil, allowPrivate, true, "Wait timed out; the group continues in the background and will report when finished."), nil
			}
			return DelegateResponse{}, ctx.Err()
		}
	}
}

func (s *Service) buildGroupDelegateResponse(
	ctx context.Context,
	group *GroupRecord,
	tasks []GroupTaskRecord,
	pendingClarifications []ClarificationRecord,
	allowPrivate bool,
	waitTimedOut bool,
	overrideGuidance string,
) DelegateResponse {
	resp := DelegateResponse{
		GroupID:               group.ID,
		Round:                 group.Round,
		State:                 group.State,
		Delegations:           make([]DelegationOutcome, 0, len(tasks)),
		PendingClarifications: make([]PendingClarificationView, 0, len(pendingClarifications)),
		AwaitingClarification: len(pendingClarifications) > 0,
		Tainted:               group.Tainted || len(pendingClarifications) > 0,
		Missing:               []MissingDelegation{},
		Attribution:           make([]AttributionEntry, 0, len(tasks)),
	}
	for i := range tasks {
		t := &tasks[i]
		name := t.AgentID
		if s.catalog != nil {
			if info, ok := s.catalog.Lookup(t.AgentID); ok && strings.TrimSpace(info.Name) != "" {
				name = info.Name
			}
		}
		var rec DelegationRecord
		var hasRec bool
		if strings.TrimSpace(t.ChildID) != "" {
			rec, hasRec, _ = s.backend.Get(ctx, t.ChildID)
		}
		if hasRec && rec.Tainted {
			resp.Tainted = true
		}
		decodedReq, decodeErr := t.DecodeRequest()
		access := normalizeTaskAccess(cmpOr(t.Access, decodedReq.Access))
		toolCount := len(decodedReq.RequestedTools)
		if toolCount == 0 {
			toolCount = len(decodedReq.AllowedTools)
		}
		wsMode := cmpOr(t.WorkspaceMode, decodedReq.WorkspaceMode)
		if wsMode == "" && strings.TrimSpace(rec.WorktreeBranch) != "" {
			wsMode = WorkspaceModeWorktree
		}
		if wsMode == "" {
			wsMode = WorkspaceModeNone
		}
		doneWhen := cmpOr(t.DoneWhen, decodedReq.DoneWhen)
		isPrivate := t.Private || (hasRec && rec.Private)
		outText := rec.Output
		errCode := publicTaskErrorCode(t.State, t.ErrorCode, rec.ErrorCode)
		errMsg := cmpOr(rec.ErrorMessage, decodedReq.FailureDetail)
		failedTool := rec.FailedTool
		wsRoot := rec.WorkspaceRoot
		wtBranch := rec.WorktreeBranch
		changedFiles := slices.Clone(rec.ChangedFiles)
		commitsAhead := rec.CommitsAhead
		dirty := rec.Dirty
		diffStat := rec.DiffStat
		uncommittedLeftOut := decodedReq.UncommittedLeftOut
		skippedLargeFiles := decodedReq.SkippedLargeFiles
		skippedSymlinks := decodedReq.SkippedSymlinks
		copyUnavailableReason := decodedReq.CopyUnavailableReason
		checkpointID := decodedReq.PreTaskCheckpointID
		if isPrivate && !allowPrivate {
			if t.State == TaskStateDone || strings.TrimSpace(outText) != "" {
				outText = PrivateResultNotice
			}
			if errCode != "" {
				errMsg = FixedErrorSentence(errCode)
			} else {
				errMsg = ""
			}
			failedTool = ""
			wsRoot = ""
			wtBranch = ""
			changedFiles = nil
			commitsAhead = 0
			dirty = false
			diffStat = ""
			uncommittedLeftOut = false
			skippedLargeFiles = 0
			skippedSymlinks = 0
			copyUnavailableReason = ""
			checkpointID = ""
		}
		budgetTokens := rec.BudgetTokens
		if budgetTokens == 0 && decodeErr == nil {
			budgetTokens = decodedReq.BudgetTokens
		}
		outcome := DelegationOutcome{
			Position:              t.Position,
			Title:                 t.Title,
			ChildID:               t.ChildID,
			ChildSessionID:        rec.ChildSessionID,
			SpecialistID:          t.AgentID,
			SpecialistName:        name,
			TaskSummary:           t.Title,
			Access:                access,
			ToolCount:             toolCount,
			WorkspaceMode:         wsMode,
			DoneWhen:              doneWhen,
			UncommittedLeftOut:    uncommittedLeftOut,
			SkippedLargeFiles:     skippedLargeFiles,
			SkippedSymlinks:       skippedSymlinks,
			LimitReached:          LimitReachedKind(errCode),
			CopyUnavailableReason: copyUnavailableReason,
			CheckpointID:          checkpointID,
			State:                 t.State,
			Status:                rec.Status,
			Output:                outText,
			Background:            true,
			BudgetTokens:          budgetTokens,
			TokensUsed:            rec.TokensUsed,
			CostMicros:            rec.CostMicros,
			Tainted:               rec.Tainted,
			Private:               isPrivate,
			StaleInput:            t.StaleInput,
			ErrorCode:             errCode,
			ErrorMessage:          errMsg,
			FailedTool:            failedTool,
			WorkspaceRoot:         wsRoot,
			WorktreeBranch:        wtBranch,
			ChangedFiles:          changedFiles,
			CommitsAhead:          commitsAhead,
			Dirty:                 dirty,
			DiffStat:              diffStat,
		}
		resp.Delegations = append(resp.Delegations, outcome)
		resp.Attribution = append(resp.Attribution, AttributionEntry{
			ChildID:        t.ChildID,
			SpecialistID:   t.AgentID,
			SpecialistName: name,
			State:          t.State,
			TokensUsed:     rec.TokensUsed,
			CostMicros:     rec.CostMicros,
		})
		switch t.State {
		case TaskStateDone:
			resp.CompletedCount++
		case TaskStateFailed, TaskStateCancelled, TaskStateSkipped:
			if outcome.ErrorCode == "deadline_exceeded" {
				resp.TimedOutCount++
			} else {
				resp.FailedCount++
			}
			resp.Missing = append(resp.Missing, MissingDelegation{
				ChildID:        t.ChildID,
				SpecialistID:   t.AgentID,
				SpecialistName: name,
				Reason:         cmpOr(outcome.ErrorCode, t.State),
				Detail:         errMsg,
			})
		default:
			if waitTimedOut {
				resp.TimedOutCount++
			}
		}
	}
	if strings.TrimSpace(group.CheckJSON) != "" {
		var verdict CheckVerdict
		if json.Unmarshal([]byte(group.CheckJSON), &verdict) == nil {
			if group.CheckPrivate && !allowPrivate {
				verdict.Summary = PrivateResultNotice
				verdict.Findings = nil
			}
			resp.Check = &verdict
		}
	}
	for i := range pendingClarifications {
		c := &pendingClarifications[i]
		name := c.SpecialistAgentID
		if info, ok := s.catalog.Lookup(c.SpecialistAgentID); ok && strings.TrimSpace(info.Name) != "" {
			name = info.Name
		}
		question := turn.NeutralizeUntrustedMarkers(c.Question)
		contextSummary := turn.NeutralizeUntrustedMarkers(c.ContextSummary)
		if c.OwnerOnly && !allowPrivate {
			question = PrivateResultNotice
			contextSummary = ""
		}
		resp.PendingClarifications = append(resp.PendingClarifications, PendingClarificationView{
			TokenID:        c.TokenID,
			ChildID:        c.ChildID,
			SpecialistID:   c.SpecialistAgentID,
			SpecialistName: name,
			Question:       question,
			ContextSummary: contextSummary,
			OwnerOnly:      c.OwnerOnly,
			ExpiresAt:      c.ExpiresAt.UTC().Format(time.RFC3339Nano),
		})
	}
	if overrideGuidance != "" {
		resp.Guidance = overrideGuidance
	} else {
		resp.Guidance = buildSynthesisGuidance(&resp)
	}
	return resp
}

func (s *Service) Message(ctx context.Context, req *MessageRequest) (MessageResponse, error) {
	if s == nil || s.backend == nil || s.store == nil {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeUnavailable, "staff service is unavailable"))
	}
	if req == nil {
		return MessageResponse{}, markPreFlight(errNilArgument("request"))
	}
	if req.PrincipalClass != principal.ClassOwner {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "only owner principals may steer delegations"))
	}
	if req.ParentOrigin == turn.OriginChild || req.ParentOrigin == turn.OriginWorkflow {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "nested delegation steering from %s origin is not permitted", req.ParentOrigin))
	}
	childID := strings.TrimSpace(req.ChildID)
	if childID == "" || len(childID) > maxChildIDBytes {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "child_id is required"))
	}
	msgText := strings.TrimSpace(req.Message)
	if msgText == "" || utf8.RuneCountInString(msgText) > maxTaskRunes {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "message must be between 1 and %d runes", maxTaskRunes))
	}
	if req.AdditionalTokens < 0 || req.AdditionalTokens > maxAdditionalTokens {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "additional_tokens must be between 0 and %d", maxAdditionalTokens))
	}
	var snap secret.Screen
	if s.secrets != nil {
		var err error
		snap, err = s.secrets.Snapshot(ctx)
		if err != nil {
			return MessageResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, err, "secret screening failed closed"))
		}
	}
	if _, matched := secret.MatchSensitive(msgText, snap); matched {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "message contains sensitive secret material and was blocked"))
	}

	if gc, inGroup, gcErr := s.store.GetGroupChild(ctx, childID); gcErr != nil {
		return MessageResponse{}, markPreFlight(gcErr)
	} else if inGroup {
		return s.messageGroupChild(ctx, req, &gc, msgText)
	}

	return s.messageUngroupedChild(ctx, req, childID, msgText)
}

func (s *Service) messageGroupChild(ctx context.Context, req *MessageRequest, gc *GroupChildRecord, msgText string) (MessageResponse, error) {
	if gc.Role != ChildRoleWorker || !gc.HasPosition {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeTaskNotMessageable, "checker child cannot receive follow-up messages"))
	}
	group, found, err := s.store.GetGroup(ctx, gc.GroupID)
	if err != nil {
		return MessageResponse{}, markPreFlight(err)
	}
	if !found {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeGroupNotFound, "group %q not found", gc.GroupID))
	}
	parentSessionID := strings.TrimSpace(req.ParentSessionID)
	if req.RequireParentSession && parentSessionID == "" {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "session is required"))
	}
	if parentSessionID != "" && group.SessionID != parentSessionID {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "delegation %q does not belong to the active session", gc.ChildID))
	}
	tasks, err := s.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return MessageResponse{}, markPreFlight(err)
	}
	var task *GroupTaskRecord
	for i := range tasks {
		if tasks[i].Position == gc.Position {
			task = &tasks[i]
			break
		}
	}
	if task == nil || task.ChildID != gc.ChildID || task.State == TaskStateSkipped {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeTaskNotMessageable, "task cannot receive follow-up messages"))
	}
	if group.State == GroupStatePausedLimit {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeGroupPaused, "group %q is paused at its spending limit", group.ID))
	}

	now := s.now().UTC()
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("staff-msg:%s:%d", gc.ChildID, now.UnixNano())
	}
	allowPrivate := CanExposePrivateContent(!req.IsAgent, isAgentLocalOnly(s.privacy, cmpOr(req.CallerAgentID, group.ParentAgentID)))
	if !req.Background && group.DeliveredTo == idemKey && group.DeliveredRound == group.Round {
		stored := s.buildGroupDelegateResponse(ctx, &group, tasks, nil, allowPrivate, false, "")
		return messageResponseFromGroupWait(&stored, gc.ChildID, "delivered"), nil
	}
	isSettled := IsSettledGroupState(group.State)
	if isSettled && req.IsAgent && req.ParentWakeupDepth >= maxStaffWakeupDepth {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "wakeup depth limit (%d) reached for follow-up round", maxStaffWakeupDepth))
	}

	pendingPayload := encodePendingFollowUp(msgText, req.AdditionalTokens, req.Interrupt)

	if !isSettled && task.State == TaskStateRunning {
		if !req.Background {
			_, _ = s.store.SetWaiterLease(ctx, group.ID, group.Round, idemKey, now.Add(waiterLeaseDuration), now)
		}
		outcome, msgErr := s.backend.Message(ctx, &MessageDelegationRequest{
			ChildID:           gc.ChildID,
			ParentSessionID:   group.SessionID,
			IdempotencyKey:    idemKey,
			Message:           msgText,
			Interrupt:         req.Interrupt,
			Background:        true,
			Timeout:           req.Timeout,
			AdditionalTokens:  req.AdditionalTokens,
			ParentTainted:     req.ParentTainted || group.Tainted,
			ParentTaintSource: cmpOr(req.ParentTaintSource, group.TaintSource),
		})
		if msgErr != nil {
			if !req.Background {
				_ = s.store.ClearWaiterLease(context.WithoutCancel(ctx), group.ID, idemKey, s.now().UTC())
			}
			if fault.HasCode(msgErr, ErrorCodeRuntimeOverloaded) {
				_, _ = s.store.SetTaskPendingMessage(ctx, group.ID, task.Position, task.State, task.ChildID, TaskStateWaiting, pendingPayload, "", now)
				if s.dispatcher != nil {
					s.dispatcher.Nudge()
				}
				return MessageResponse{
					GroupID:       group.ID,
					Round:         group.Round,
					ChildID:       gc.ChildID,
					State:         TaskStateWaiting,
					DeliveredMode: "queued_for_slot",
					Tainted:       group.Tainted || req.ParentTainted,
				}, nil
			}
			return MessageResponse{}, msgErr
		}
		if req.Background {
			return MessageResponse{
				GroupID:        group.ID,
				Round:          group.Round,
				ChildID:        outcome.ChildID,
				ChildSessionID: outcome.SessionID,
				Generation:     outcome.Generation,
				State:          outcome.State,
				DeliveredMode:  outcome.DeliveredMode,
				Tainted:        group.Tainted || req.ParentTainted,
			}, nil
		}
		waitDeadline := s.resolveWaitDeadline(req.Timeout, req.ParentDeadline)
		renewCtx, cancelRenew := context.WithCancel(ctx)
		renewDone := make(chan struct{})
		go func() {
			defer close(renewDone)
			t := time.NewTicker(waiterLeaseRenewInterval)
			defer t.Stop()
			for {
				select {
				case <-renewCtx.Done():
					return
				case <-t.C:
					leaseNow := s.now().UTC()
					_, _ = s.store.SetWaiterLease(renewCtx, group.ID, group.Round, idemKey, leaseNow.Add(waiterLeaseDuration), leaseNow)
				}
			}
		}()
		resp, wErr := s.waitForMessageSettlement(ctx, &outcome, req.ParentTainted || group.Tainted, waitDeadline)
		cancelRenew()
		<-renewDone
		if wErr != nil {
			_ = s.store.ClearWaiterLease(context.WithoutCancel(ctx), group.ID, idemKey, s.now().UTC())
			return MessageResponse{}, wErr
		}
		if s.dispatcher != nil {
			_ = s.dispatcher.DispatchOnce(ctx)
		}
		if latest, found, gErr := s.store.GetGroup(ctx, group.ID); gErr == nil && found && IsSettledGroupState(latest.State) && latest.Round == group.Round {
			taken, takeErr := s.store.TakeWaiterReport(ctx, group.ID, group.Round, idemKey, s.now().UTC())
			if takeErr == nil && !taken && latest.DeliveredTo != idemKey {
				resp.Guidance = "reported separately"
			}
		} else {
			_ = s.store.ClearWaiterLease(context.WithoutCancel(ctx), group.ID, idemKey, s.now().UTC())
		}
		resp.GroupID = group.ID
		resp.Round = group.Round
		if task.Private && !allowPrivate && strings.TrimSpace(resp.Output) != "" {
			resp.Output = PrivateResultNotice
		}
		return resp, nil
	}

	if !isSettled && (task.State == TaskStateWaiting || task.State == TaskStateStarting || task.State == TaskStatePaused) {
		if _, err := s.store.StorePendingMessage(ctx, group.ID, task.Position, task.State, task.ChildID, pendingPayload, now); err != nil {
			return MessageResponse{}, err
		}
		if s.dispatcher != nil {
			s.dispatcher.Nudge()
		}
		return MessageResponse{
			GroupID:       group.ID,
			Round:         group.Round,
			ChildID:       gc.ChildID,
			State:         task.State,
			DeliveredMode: "stored_pending",
			Tainted:       group.Tainted || req.ParentTainted,
		}, nil
	}

	targetRound := group.Round
	lostRace := false
	var cancelTargets []CancelTarget
	maxDur := s.deriveGroupDurationForTasks(tasks)
	if err := s.store.RunInTx(ctx, func(txCtx context.Context) error {
		if isSettled {
			nextDepth := 0
			if req.IsAgent {
				nextDepth = req.ParentWakeupDepth
			}
			newRound, reopened, rErr := s.store.ReopenGroupNewRound(txCtx, group.ID, group.State, group.Round, strings.TrimSpace(req.ParentTurnID), nextDepth, now.Add(maxDur), now)
			if rErr != nil {
				return rErr
			}
			if !reopened {
				lostRace = true
				return nil
			}
			targetRound = newRound
		} else {
			if target, hasTarget := s.prepareCancelActiveChecker(txCtx, &group, now); hasTarget {
				cancelTargets = append(cancelTargets, target)
			}
			if err := s.store.ResetGroupCheck(txCtx, group.ID, group.Round, now); err != nil {
				return err
			}
		}
		for i := range tasks {
			other := &tasks[i]
			if other.Position == task.Position {
				continue
			}
			if slices.Contains(other.AfterPositions(), task.Position) && other.State != TaskStateWaiting && other.State != TaskStateSkipped {
				if err := s.store.MarkTaskStaleInput(txCtx, group.ID, other.Position, now); err != nil {
					return err
				}
			}
		}
		_, err := s.store.SetTaskPendingMessage(txCtx, group.ID, task.Position, task.State, task.ChildID, TaskStateWaiting, pendingPayload, "", now)
		if err != nil {
			return err
		}
		if !req.Background {
			_, _ = s.store.SetWaiterLease(txCtx, group.ID, targetRound, idemKey, now.Add(waiterLeaseDuration), now)
		}
		return nil
	}); err != nil {
		return MessageResponse{}, err
	}

	if len(cancelTargets) > 0 {
		_ = s.FinalizeCancel(ctx, cancelTargets)
	}

	if lostRace {
		latestGroup, _, _ := s.store.GetGroup(ctx, group.ID)
		latestTasks, _ := s.store.ListGroupTasks(ctx, group.ID)
		curTaskState := task.State
		for i := range latestTasks {
			if latestTasks[i].Position == task.Position {
				curTaskState = latestTasks[i].State
				break
			}
		}
		return MessageResponse{
			GroupID:       latestGroup.ID,
			Round:         latestGroup.Round,
			ChildID:       gc.ChildID,
			State:         curTaskState,
			DeliveredMode: "state_changed",
			Tainted:       latestGroup.Tainted || req.ParentTainted,
		}, nil
	}

	if s.dispatcher != nil {
		_ = s.dispatcher.DispatchOnce(ctx)
		s.dispatcher.Nudge()
	}

	if req.Background {
		return MessageResponse{
			GroupID:       group.ID,
			Round:         targetRound,
			ChildID:       gc.ChildID,
			State:         TaskStateWaiting,
			DeliveredMode: "queued_followup",
			Tainted:       group.Tainted || req.ParentTainted,
		}, nil
	}
	waitDeadline := s.resolveWaitDeadline(req.Timeout, req.ParentDeadline)
	waitResp, wErr := s.waitForGroupRound(ctx, group.ID, targetRound, idemKey, allowPrivate, waitDeadline)
	if wErr != nil {
		return MessageResponse{}, wErr
	}
	return messageResponseFromGroupWait(&waitResp, gc.ChildID, "queued_followup"), nil
}

func (s *Service) prepareCancelActiveChecker(ctx context.Context, group *GroupRecord, now time.Time) (CancelTarget, bool) {
	if group == nil || (group.CheckState != CheckStateStarting && group.CheckState != CheckStateRunning) {
		return CancelTarget{}, false
	}
	checker, hasChecker, err := s.store.LatestCheckerChild(ctx, group.ID, group.Round)
	if err != nil || !hasChecker || strings.TrimSpace(checker.ChildID) == "" {
		return CancelTarget{}, false
	}
	target, cErr := s.backend.PrepareCancelOne(ctx, group.SessionID, checker.ChildID, now)
	if cErr != nil {
		return CancelTarget{}, false
	}
	return target, true
}

func messageResponseFromGroupWait(waitResp *DelegateResponse, childID, deliveredMode string) MessageResponse {
	res := MessageResponse{
		GroupID:       waitResp.GroupID,
		Round:         waitResp.Round,
		ChildID:       childID,
		State:         waitResp.State,
		DeliveredMode: deliveredMode,
		Tainted:       waitResp.Tainted,
		TimedOut:      waitResp.TimedOutCount > 0,
		Guidance:      waitResp.Guidance,
	}
	for i := range waitResp.Delegations {
		d := &waitResp.Delegations[i]
		if d.ChildID == childID {
			res.ChildSessionID = d.ChildSessionID
			res.State = d.State
			res.Status = d.Status
			res.Output = d.Output
			res.TokensUsed = d.TokensUsed
			res.CostMicros = d.CostMicros
			break
		}
	}
	return res
}

func (s *Service) messageUngroupedChild(ctx context.Context, req *MessageRequest, childID, msgText string) (MessageResponse, error) {
	target, found, err := s.backend.Get(ctx, childID)
	if err != nil {
		return MessageResponse{}, markPreFlight(err)
	}
	if !found {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeNotFound, "delegation %q was not found", childID))
	}
	parentSessionID := strings.TrimSpace(req.ParentSessionID)
	if req.RequireParentSession && parentSessionID == "" {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "session is required"))
	}
	if parentSessionID != "" && target.ParentSessionID != parentSessionID {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "delegation %q does not belong to the active session", childID))
	}
	effectiveParentSession := cmpOr(parentSessionID, target.ParentSessionID)
	parentTainted := req.ParentTainted
	parentTaintSource := strings.TrimSpace(req.ParentTaintSource)
	if !parentTainted && s.taintReader != nil && effectiveParentSession != "" {
		mark, ok, tErr := s.taintReader.SessionTaint(ctx, effectiveParentSession, "", req.OwnerID)
		if tErr != nil {
			return MessageResponse{}, markPreFlight(Wrapf(ErrorCodeUnavailable, tErr, "check parent session taint"))
		}
		if ok {
			parentTainted = true
			parentTaintSource = string(mark.Source)
		}
	}
	reqTimeout := req.Timeout
	now := s.now().UTC()
	if !req.Background && !req.ParentDeadline.IsZero() {
		remaining := req.ParentDeadline.UTC().Sub(now)
		if remaining <= 0 {
			return MessageResponse{}, markPreFlight(Errorf(ErrorCodeBudgetExceeded, "parent turn deadline already expired"))
		}
		if reqTimeout > 0 && reqTimeout > remaining {
			reqTimeout = remaining
		}
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("staff-msg:%s:%d", childID, now.UnixNano())
	}
	outcome, err := s.backend.Message(ctx, &MessageDelegationRequest{
		ChildID:           childID,
		ParentSessionID:   effectiveParentSession,
		IdempotencyKey:    idemKey,
		Message:           msgText,
		Interrupt:         req.Interrupt,
		Background:        req.Background,
		Timeout:           reqTimeout,
		AdditionalTokens:  req.AdditionalTokens,
		ParentTainted:     parentTainted,
		ParentTaintSource: parentTaintSource,
	})
	if err != nil {
		return MessageResponse{}, err
	}
	if req.Background {
		return MessageResponse{
			ChildID:        outcome.ChildID,
			ChildSessionID: outcome.SessionID,
			Generation:     outcome.Generation,
			State:          outcome.State,
			DeliveredMode:  outcome.DeliveredMode,
			Tainted:        parentTainted || target.Tainted,
		}, nil
	}
	allowPrivate := CanExposePrivateContent(!req.IsAgent, isAgentLocalOnly(s.privacy, req.CallerAgentID))
	waitDeadline := s.resolveWaitDeadline(reqTimeout, req.ParentDeadline)
	resp, err := s.waitForMessageSettlement(ctx, &outcome, parentTainted, waitDeadline)
	if err != nil {
		return MessageResponse{}, err
	}
	if target.Private && !allowPrivate {
		resp.Output = PrivateResultNotice
	}
	return resp, nil
}

func (s *Service) resolveWaitDeadline(reqTimeout time.Duration, parentDeadline time.Time) time.Time {
	waitTimeout := reqTimeout
	if waitTimeout <= 0 {
		waitTimeout, _ = s.timeoutLimits()
	}
	waitDeadline := s.now().UTC().Add(waitTimeout)
	if !parentDeadline.IsZero() && parentDeadline.UTC().Before(waitDeadline) {
		waitDeadline = parentDeadline.UTC()
	}
	return waitDeadline
}

func (s *Service) waitForMessageSettlement(
	ctx context.Context,
	outcome *MessageDelegationOutcome,
	parentTainted bool,
	waitDeadline time.Time,
) (MessageResponse, error) {
	if outcome == nil {
		return MessageResponse{}, errNilArgument("outcome")
	}
	if waiter, ok := s.backend.(MessageWaiter); ok {
		rec, timedOut, err := waiter.WaitMessage(ctx, outcome, waitDeadline)
		if err != nil {
			return MessageResponse{}, err
		}
		gen := max(rec.Generation, max(outcome.Generation, 1))
		return MessageResponse{
			ChildID:        rec.ChildID,
			ChildSessionID: rec.ChildSessionID,
			Generation:     gen,
			State:          rec.State,
			DeliveredMode:  outcome.DeliveredMode,
			Status:         rec.Status,
			Output:         rec.Output,
			TokensUsed:     rec.TokensUsed,
			CostMicros:     rec.CostMicros,
			TimedOut:       timedOut,
			Tainted:        parentTainted || rec.Tainted,
		}, nil
	}

	notify := make(chan struct{}, 1)
	unsub := s.backend.SubscribeSettlement(func(id string) {
		if id != outcome.ChildID {
			return
		}
		select {
		case notify <- struct{}{}:
		default:
		}
	})
	defer unsub()

	waitDur := waitDeadline.Sub(s.now().UTC())
	if waitDur < 0 {
		waitDur = 0
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	minGen := max(outcome.Generation, 1)
	for {
		rec, found, err := s.backend.Get(ctx, outcome.ChildID)
		if err != nil {
			return MessageResponse{}, err
		}
		if !found {
			return MessageResponse{}, Errorf(ErrorCodeNotFound, "delegation %q was not found", outcome.ChildID)
		}
		gen := max(rec.Generation, 1)
		if gen >= minGen && isTerminalChildState(rec.State) {
			return MessageResponse{
				ChildID:        rec.ChildID,
				ChildSessionID: rec.ChildSessionID,
				Generation:     gen,
				State:          rec.State,
				DeliveredMode:  outcome.DeliveredMode,
				Status:         rec.Status,
				Output:         rec.Output,
				TokensUsed:     rec.TokensUsed,
				CostMicros:     rec.CostMicros,
				Tainted:        parentTainted || rec.Tainted,
			}, nil
		}
		select {
		case <-notify:
		case <-ticker.C:
		case <-timer.C:
			return MessageResponse{
				ChildID:        outcome.ChildID,
				ChildSessionID: outcome.SessionID,
				Generation:     max(rec.Generation, minGen),
				State:          rec.State,
				DeliveredMode:  outcome.DeliveredMode,
				TokensUsed:     rec.TokensUsed,
				CostMicros:     rec.CostMicros,
				TimedOut:       true,
				Tainted:        parentTainted || rec.Tainted,
			}, nil
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				finalRec, _, _ := s.backend.Get(context.WithoutCancel(ctx), outcome.ChildID)
				return MessageResponse{
					ChildID:        outcome.ChildID,
					ChildSessionID: outcome.SessionID,
					Generation:     max(finalRec.Generation, minGen),
					State:          finalRec.State,
					DeliveredMode:  outcome.DeliveredMode,
					TokensUsed:     finalRec.TokensUsed,
					CostMicros:     finalRec.CostMicros,
					TimedOut:       true,
					Tainted:        parentTainted || finalRec.Tainted,
				}, nil
			}
			return MessageResponse{}, ctx.Err()
		}
	}
}

func (s *Service) ListGroups(ctx context.Context, filter *ListFilter) (GroupListResponse, error) {
	if s == nil || s.store == nil {
		return GroupListResponse{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	var f ListFilter
	if filter != nil {
		f = *filter
	}
	if f.Limit <= 0 || f.Limit > maxListedDelegations {
		f.Limit = maxListedDelegations
	}
	groups, err := s.store.ListGroups(ctx, f.ParentSessionID, f.State, f.Limit)
	if err != nil {
		return GroupListResponse{}, err
	}
	rows := make([]GroupListItem, 0, len(groups))
	for i := range groups {
		g := &groups[i]
		tasks, tErr := s.store.ListGroupTasks(ctx, g.ID)
		if tErr != nil {
			return GroupListResponse{}, tErr
		}
		doneCount := 0
		for j := range tasks {
			if tasks[j].State == TaskStateDone {
				doneCount++
			}
		}
		needsYou := s.groupNeedsYou(ctx, g, tasks)
		var spent int64
		if s.usageCaps != nil {
			if used, uErr := s.usageCaps.GroupUsedMicros(ctx, GroupUsageKey(g.ID)); uErr == nil {
				spent = used
			}
		}
		rows = append(rows, GroupListItem{
			GroupID:     g.ID,
			Title:       g.Title,
			State:       g.State,
			NeedsYou:    needsYou,
			Done:        doneCount,
			Total:       len(tasks),
			SpentMicros: spent,
			UpdatedAt:   g.UpdatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return GroupListResponse{
		SchemaVersion: SnapshotSchemaVersion,
		Rows:          rows,
	}, nil
}

func (s *Service) ShowGroup(ctx context.Context, req *ShowGroupRequest) (GroupDetailView, error) {
	if s == nil || s.store == nil || s.backend == nil {
		return GroupDetailView{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if req == nil || strings.TrimSpace(req.GroupID) == "" {
		return GroupDetailView{}, Errorf(ErrorCodeInvalidArgument, "group_id is required")
	}
	group, found, err := s.store.GetGroup(ctx, req.GroupID)
	if err != nil {
		return GroupDetailView{}, err
	}
	if !found {
		return GroupDetailView{}, Errorf(ErrorCodeGroupNotFound, "group %q not found", req.GroupID)
	}
	if req.CheckSession && strings.TrimSpace(req.ParentSessionID) != group.SessionID {
		return GroupDetailView{}, Errorf(ErrorCodePermissionDenied, "session does not own group %q", req.GroupID)
	}
	tasks, err := s.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return GroupDetailView{}, err
	}
	allowPrivate := CanExposePrivateContent(req.IsOwnerSurface, isAgentLocalOnly(s.privacy, req.CallerAgentID))

	queued := (group.State == GroupStateWorking || group.State == GroupStateChecking)
	taskViews := make([]GroupTaskView, 0, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		if t.State == TaskStateStarting || t.State == TaskStateRunning {
			queued = false
		}
		name := t.AgentID
		if s.catalog != nil {
			if info, ok := s.catalog.Lookup(t.AgentID); ok && strings.TrimSpace(info.Name) != "" {
				name = info.Name
			}
		}
		var rec DelegationRecord
		var hasRec bool
		if strings.TrimSpace(t.ChildID) != "" {
			rec, hasRec, _ = s.backend.Get(ctx, t.ChildID)
		}
		decodedReq, _ := t.DecodeRequest()
		access := normalizeTaskAccess(cmpOr(t.Access, decodedReq.Access))
		toolCount := len(decodedReq.RequestedTools)
		if toolCount == 0 {
			toolCount = len(decodedReq.AllowedTools)
		}
		wsMode := cmpOr(t.WorkspaceMode, decodedReq.WorkspaceMode)
		if wsMode == "" && strings.TrimSpace(rec.WorktreeBranch) != "" {
			wsMode = WorkspaceModeWorktree
		}
		if wsMode == "" {
			wsMode = WorkspaceModeNone
		}
		doneWhen := cmpOr(t.DoneWhen, decodedReq.DoneWhen)
		isPrivate := t.Private || (hasRec && rec.Private)
		outText := rec.Output
		errCode := publicTaskErrorCode(t.State, t.ErrorCode, rec.ErrorCode)
		errMsg := cmpOr(rec.ErrorMessage, decodedReq.FailureDetail)
		wsRoot := rec.WorkspaceRoot
		wtBranch := rec.WorktreeBranch
		changedFiles := slices.Clone(rec.ChangedFiles)
		commitsAhead := rec.CommitsAhead
		dirty := rec.Dirty
		uncommittedLeftOut := decodedReq.UncommittedLeftOut
		skippedLargeFiles := decodedReq.SkippedLargeFiles
		skippedSymlinks := decodedReq.SkippedSymlinks
		copyUnavailableReason := decodedReq.CopyUnavailableReason
		checkpointID := decodedReq.PreTaskCheckpointID
		if isPrivate && !allowPrivate {
			if t.State == TaskStateDone || strings.TrimSpace(outText) != "" {
				outText = PrivateResultNotice
			}
			if errCode != "" {
				errMsg = FixedErrorSentence(errCode)
			} else {
				errMsg = ""
			}
			wsRoot = ""
			wtBranch = ""
			changedFiles = nil
			commitsAhead = 0
			dirty = false
			uncommittedLeftOut = false
			skippedLargeFiles = 0
			skippedSymlinks = 0
			copyUnavailableReason = ""
			checkpointID = ""
		}
		after := t.AfterPositions()
		if after == nil {
			after = []int{}
		}
		taskViews = append(taskViews, GroupTaskView{
			Position:              t.Position,
			Title:                 t.Title,
			AgentID:               t.AgentID,
			SpecialistName:        name,
			Access:                access,
			ToolCount:             toolCount,
			WorkspaceMode:         wsMode,
			DoneWhen:              doneWhen,
			UncommittedLeftOut:    uncommittedLeftOut,
			SkippedLargeFiles:     skippedLargeFiles,
			SkippedSymlinks:       skippedSymlinks,
			LimitReached:          LimitReachedKind(errCode),
			CopyUnavailableReason: copyUnavailableReason,
			CheckpointID:          checkpointID,
			After:                 after,
			State:                 t.State,
			Attempt:               t.Attempt,
			ChildID:               t.ChildID,
			Private:               isPrivate,
			StaleInput:            t.StaleInput,
			Output:                outText,
			TokensUsed:            rec.TokensUsed,
			CostMicros:            rec.CostMicros,
			ErrorCode:             errCode,
			ErrorMessage:          errMsg,
			WorkspaceRoot:         wsRoot,
			WorktreeBranch:        wtBranch,
			ChangedFiles:          changedFiles,
			CommitsAhead:          commitsAhead,
			Dirty:                 dirty,
		})
	}
	if group.CheckState == CheckStateStarting || group.CheckState == CheckStateRunning {
		queued = false
	}
	var spent int64
	if s.usageCaps != nil {
		if used, uErr := s.usageCaps.GroupUsedMicros(ctx, GroupUsageKey(group.ID)); uErr == nil {
			spent = used
		}
	}
	var checkView *CheckVerdict
	checkNotice := ""
	if strings.TrimSpace(group.CheckJSON) != "" {
		var verdict CheckVerdict
		if json.Unmarshal([]byte(group.CheckJSON), &verdict) == nil {
			if group.CheckPrivate && !allowPrivate {
				verdict.Summary = PrivateResultNotice
				verdict.Findings = nil
				checkNotice = PrivateResultNotice
			}
			checkView = &verdict
		}
	}
	completedAt := ""
	if !group.CompletedAt.IsZero() {
		completedAt = group.CompletedAt.UTC().Format(time.RFC3339Nano)
	}
	return GroupDetailView{
		GroupID:       group.ID,
		SessionID:     group.SessionID,
		Title:         group.Title,
		State:         group.State,
		Queued:        queued,
		NeedsYou:      s.groupNeedsYou(ctx, &group, tasks),
		Round:         group.Round,
		MaxCostMicros: group.MaxCostMicros,
		SpentMicros:   spent,
		CheckState:    group.CheckState,
		Check:         checkView,
		CheckNotice:   checkNotice,
		Tainted:       group.Tainted,
		DeadlineAt:    group.DeadlineAt.UTC().Format(time.RFC3339Nano),
		CreatedAt:     group.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:     group.UpdatedAt.UTC().Format(time.RFC3339Nano),
		CompletedAt:   completedAt,
		Tasks:         taskViews,
	}, nil
}

func (s *Service) groupNeedsYou(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) bool {
	if group.State == GroupStatePausedLimit {
		return true
	}
	childIDs := collectTaskChildIDs(tasks)
	if len(childIDs) == 0 {
		return false
	}
	if pending, err := s.store.ListPendingByChildIDs(ctx, childIDs); err == nil && len(pending) > 0 {
		return true
	}
	if s.approvals != nil {
		if has, err := s.approvals.HasPendingApprovalForChildren(ctx, childIDs); err == nil && has {
			return true
		}
	}
	return false
}

func (s *Service) Retry(ctx context.Context, req *RetryRequest) (RetryResponse, error) {
	if s == nil || s.store == nil {
		return RetryResponse{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	var resp RetryResponse
	var cancelTargets []CancelTarget
	if err := s.store.RunInTx(ctx, func(txCtx context.Context) error {
		var txErr error
		resp, cancelTargets, txErr = s.PrepareRetry(txCtx, req)
		return txErr
	}); err != nil {
		return RetryResponse{}, err
	}
	s.FinalizeRetry(ctx, cancelTargets)
	return resp, nil
}

func (s *Service) PrepareRetry(ctx context.Context, req *RetryRequest) (RetryResponse, []CancelTarget, error) {
	if s == nil || s.store == nil {
		return RetryResponse{}, nil, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if req == nil || strings.TrimSpace(req.GroupID) == "" {
		return RetryResponse{}, nil, Errorf(ErrorCodeInvalidArgument, "group_id is required")
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey != "" {
		cacheKey := req.GroupID + ":" + idemKey
		s.idemMu.Lock()
		prev, ok := s.retryResults[cacheKey]
		s.idemMu.Unlock()
		if ok {
			return prev, nil, nil
		}
	}
	group, found, err := s.store.GetGroup(ctx, req.GroupID)
	if err != nil {
		return RetryResponse{}, nil, err
	}
	if !found {
		return RetryResponse{}, nil, Errorf(ErrorCodeGroupNotFound, "group %q not found", req.GroupID)
	}
	if req.CheckSession && strings.TrimSpace(req.ParentSessionID) != group.SessionID {
		return RetryResponse{}, nil, Errorf(ErrorCodePermissionDenied, "session does not own group %q", req.GroupID)
	}
	if group.State == GroupStatePausedLimit {
		return RetryResponse{}, nil, Errorf(ErrorCodeGroupPaused, "group %q is paused at its spending limit", group.ID)
	}
	if IsSettledGroupState(group.State) && req.IsAgent && req.ParentWakeupDepth >= maxStaffWakeupDepth {
		return RetryResponse{}, nil, Errorf(ErrorCodePermissionDenied, "wakeup depth limit (%d) reached for retry", maxStaffWakeupDepth)
	}
	tasks, err := s.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return RetryResponse{}, nil, err
	}
	taskByPos := make(map[int]*GroupTaskRecord, len(tasks))
	for i := range tasks {
		taskByPos[tasks[i].Position] = &tasks[i]
	}
	selected := make(map[int]bool)
	if len(req.Positions) == 0 {
		for i := range tasks {
			st := tasks[i].State
			if st == TaskStateFailed || st == TaskStateCancelled || st == TaskStateSkipped {
				selected[tasks[i].Position] = true
			}
		}
	} else {
		for _, pos := range req.Positions {
			t, ok := taskByPos[pos]
			if !ok {
				return RetryResponse{}, nil, Errorf(ErrorCodeInvalidArgument, "position %d does not exist in group %q", pos, group.ID)
			}
			if t.State == TaskStateFailed || t.State == TaskStateCancelled || t.State == TaskStateSkipped {
				selected[pos] = true
			}
		}
		changed := true
		for changed {
			changed = false
			for pos := range selected {
				t := taskByPos[pos]
				for _, dep := range t.AfterPositions() {
					depTask := taskByPos[dep]
					if depTask != nil && (depTask.State == TaskStateFailed || depTask.State == TaskStateCancelled || depTask.State == TaskStateSkipped) && !selected[dep] {
						selected[dep] = true
						changed = true
					}
				}
			}
			for i := range tasks {
				t := &tasks[i]
				if t.State != TaskStateSkipped || selected[t.Position] {
					continue
				}
				for _, dep := range t.AfterPositions() {
					if selected[dep] {
						selected[t.Position] = true
						changed = true
						break
					}
				}
			}
		}
	}
	positions := make([]int, 0, len(selected))
	for pos := range selected {
		positions = append(positions, pos)
	}
	slices.Sort(positions)
	if len(positions) == 0 {
		return RetryResponse{GroupID: group.ID, Round: group.Round, Positions: []int{}}, nil, nil
	}
	now := s.now().UTC()
	maxDur := s.deriveGroupDurationForTasks(tasks)
	targetRound := group.Round
	var cancelTargets []CancelTarget
	if IsSettledGroupState(group.State) {
		nextDepth := 0
		if req.IsAgent {
			nextDepth = req.ParentWakeupDepth
		}
		newRound, reopened, rErr := s.store.ReopenGroupNewRound(ctx, group.ID, group.State, group.Round, strings.TrimSpace(req.ParentTurnID), nextDepth, now.Add(maxDur), now)
		if rErr != nil {
			return RetryResponse{}, nil, rErr
		}
		if !reopened {
			return RetryResponse{GroupID: group.ID, Round: group.Round, Positions: positions}, nil, nil
		}
		targetRound = newRound
	} else {
		if target, hasTarget := s.prepareCancelActiveChecker(ctx, &group, now); hasTarget {
			cancelTargets = append(cancelTargets, target)
		}
		if err := s.store.ResetGroupCheck(ctx, group.ID, group.Round, now); err != nil {
			return RetryResponse{}, nil, err
		}
	}
	for _, pos := range positions {
		t := taskByPos[pos]
		if _, err := s.store.ResetTaskForRetry(ctx, group.ID, pos, t.State, now); err != nil {
			return RetryResponse{}, nil, err
		}
	}
	res := RetryResponse{GroupID: group.ID, Round: targetRound, Positions: positions}
	if idemKey != "" {
		s.recordRetryResult(group.ID+":"+idemKey, res)
	}
	return res, cancelTargets, nil
}

func (s *Service) FinalizeRetry(ctx context.Context, cancelTargets []CancelTarget) {
	if s == nil {
		return
	}
	if len(cancelTargets) > 0 {
		_ = s.FinalizeCancel(ctx, cancelTargets)
	}
	if s.dispatcher != nil {
		_ = s.dispatcher.DispatchOnce(ctx)
		s.dispatcher.Nudge()
	}
}

type FinishSideEffects struct {
	GroupID       string
	ChildIDs      []string
	CancelTargets []CancelTarget
}

func (s *Service) PrepareFinish(ctx context.Context, req *FinishRequest) (FinishResponse, FinishSideEffects, error) {
	if s == nil || s.store == nil || s.backend == nil {
		return FinishResponse{}, FinishSideEffects{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if req == nil || strings.TrimSpace(req.GroupID) == "" {
		return FinishResponse{}, FinishSideEffects{}, Errorf(ErrorCodeInvalidArgument, "group_id is required")
	}
	group, found, err := s.store.GetGroup(ctx, req.GroupID)
	if err != nil {
		return FinishResponse{}, FinishSideEffects{}, err
	}
	if !found {
		return FinishResponse{}, FinishSideEffects{}, Errorf(ErrorCodeGroupNotFound, "group %q not found", req.GroupID)
	}
	if req.CheckSession && strings.TrimSpace(req.ParentSessionID) != group.SessionID {
		return FinishResponse{}, FinishSideEffects{}, Errorf(ErrorCodePermissionDenied, "session does not own group %q", req.GroupID)
	}
	if IsSettledGroupState(group.State) {
		return FinishResponse{GroupID: group.ID, State: group.State}, FinishSideEffects{}, nil
	}

	now := s.now().UTC()
	var effects FinishSideEffects
	effects.GroupID = group.ID
	tasks, tErr := s.store.ListGroupTasks(ctx, group.ID)
	if tErr != nil {
		return FinishResponse{}, FinishSideEffects{}, tErr
	}
	for i := range tasks {
		t := &tasks[i]
		if IsSettledTaskState(t.State) {
			continue
		}
		if strings.TrimSpace(t.ChildID) != "" {
			effects.ChildIDs = append(effects.ChildIDs, t.ChildID)
			if target, cErr := s.backend.PrepareCancelOne(ctx, group.SessionID, t.ChildID, now); cErr == nil {
				effects.CancelTargets = append(effects.CancelTargets, target)
			}
			_ = s.store.CancelByChild(ctx, t.ChildID, now)
		}
		_, _ = s.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateCancelled, "cancelled", true, true, now)
		t.State = TaskStateCancelled
	}
	if checker, hasChecker, _ := s.store.LatestCheckerChild(ctx, group.ID, group.Round); hasChecker {
		if target, cErr := s.backend.PrepareCancelOne(ctx, group.SessionID, checker.ChildID, now); cErr == nil {
			effects.CancelTargets = append(effects.CancelTargets, target)
		}
	}
	finalState := deriveSettledGroupState(tasks)
	if _, err := s.store.FinishGroupState(ctx, group.ID, group.State, group.Round, finalState, now); err != nil {
		return FinishResponse{}, FinishSideEffects{}, err
	}
	return FinishResponse{GroupID: group.ID, State: finalState}, effects, nil
}

func (s *Service) FinalizeFinish(ctx context.Context, effects *FinishSideEffects) {
	if s == nil || effects == nil || effects.GroupID == "" {
		return
	}
	if s.approvals != nil && len(effects.ChildIDs) > 0 {
		_ = s.approvals.CancelApprovalsForChildren(ctx, effects.ChildIDs)
	}
	_ = s.FinalizeCancel(ctx, effects.CancelTargets)
	s.groupBus.Notify(effects.GroupID)
	if s.dispatcher != nil {
		s.dispatcher.Nudge()
	}
}

func (s *Service) Finish(ctx context.Context, req *FinishRequest) (FinishResponse, error) {
	if s == nil || s.store == nil || s.backend == nil {
		return FinishResponse{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	var resp FinishResponse
	var effects FinishSideEffects
	if err := s.store.RunInTx(ctx, func(txCtx context.Context) error {
		var txErr error
		resp, effects, txErr = s.PrepareFinish(txCtx, req)
		return txErr
	}); err != nil {
		return FinishResponse{}, err
	}
	s.FinalizeFinish(ctx, &effects)
	return resp, nil
}

func (s *Service) PrepareExtend(ctx context.Context, req *ExtendRequest) (ExtendResponse, error) {
	if s == nil || s.store == nil {
		return ExtendResponse{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if req == nil || strings.TrimSpace(req.GroupID) == "" {
		return ExtendResponse{}, Errorf(ErrorCodeInvalidArgument, "group_id is required")
	}
	if req.IsAgent {
		return ExtendResponse{}, Errorf(ErrorCodePermissionDenied, "only the owner may extend a group spending limit")
	}
	if req.AmountMicros < minExtendAmountMicros || req.AmountMicros > maxExtendAmountMicros {
		return ExtendResponse{}, Errorf(ErrorCodeInvalidArgument, "amount_micros must be between %d and %d", minExtendAmountMicros, maxExtendAmountMicros)
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey != "" {
		cacheKey := req.GroupID + ":" + idemKey
		s.idemMu.Lock()
		prev, ok := s.extendResults[cacheKey]
		s.idemMu.Unlock()
		if ok {
			return prev, nil
		}
	}

	now := s.now().UTC()
	group, found, gErr := s.store.GetGroup(ctx, req.GroupID)
	if gErr != nil {
		return ExtendResponse{}, gErr
	}
	if !found {
		return ExtendResponse{}, Errorf(ErrorCodeGroupNotFound, "group %q not found", req.GroupID)
	}
	if req.CheckSession && strings.TrimSpace(req.ParentSessionID) != group.SessionID {
		return ExtendResponse{}, Errorf(ErrorCodePermissionDenied, "session does not own group %q", req.GroupID)
	}
	if IsSettledGroupState(group.State) {
		return ExtendResponse{}, Errorf(ErrorCodeGroupClosed, "group %q is already settled (%s)", group.ID, group.State)
	}
	tasks, tErr := s.store.ListGroupTasks(ctx, group.ID)
	if tErr != nil {
		return ExtendResponse{}, tErr
	}
	allTasksSettled := true
	for i := range tasks {
		if !IsSettledTaskState(tasks[i].State) {
			allTasksSettled = false
			break
		}
	}
	resumeCheck := group.State == GroupStatePausedLimit && allTasksSettled && group.CheckState == CheckStateDue
	updatedMax := group.MaxCostMicros + req.AmountMicros
	ok, eErr := s.store.ExtendGroupLimit(ctx, group.ID, group.State, group.Round, updatedMax, resumeCheck, now)
	if eErr != nil {
		return ExtendResponse{}, eErr
	}
	if !ok {
		latest, _, _ := s.store.GetGroup(ctx, group.ID)
		return ExtendResponse{GroupID: req.GroupID, MaxCostMicros: latest.MaxCostMicros}, nil
	}
	if !group.WaitingSince.IsZero() {
		pausedDur := now.Sub(group.WaitingSince)
		if pausedDur < 0 {
			pausedDur = 0
		}
		_ = s.store.UpdateGroupTiming(ctx, group.ID, group.Round, group.DeadlineAt.Add(pausedDur), time.Time{}, now)
	}
	if s.usageCaps != nil {
		if err := s.usageCaps.SetGroupCap(ctx, GroupUsageKey(group.ID), updatedMax); err != nil {
			return ExtendResponse{}, err
		}
	}
	for i := range tasks {
		t := &tasks[i]
		if t.State == TaskStatePaused {
			_, _ = s.store.SetTaskPendingMessage(ctx, group.ID, t.Position, TaskStatePaused, t.ChildID, TaskStateWaiting, pausedContinueMessage, "", now)
		}
	}
	res := ExtendResponse{GroupID: req.GroupID, MaxCostMicros: updatedMax}
	if idemKey != "" {
		s.recordExtendResult(req.GroupID+":"+idemKey, res)
	}
	return res, nil
}

func (s *Service) FinalizeExtend(ctx context.Context, groupID string) {
	if s == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	s.groupBus.Notify(groupID)
	if s.dispatcher != nil {
		_ = s.dispatcher.DispatchOnce(ctx)
		s.dispatcher.Nudge()
	}
}

func (s *Service) Extend(ctx context.Context, req *ExtendRequest) (ExtendResponse, error) {
	if s == nil || s.store == nil {
		return ExtendResponse{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	s.extendMu.Lock()
	var resp ExtendResponse
	err := s.store.RunInTx(ctx, func(txCtx context.Context) error {
		var txErr error
		resp, txErr = s.PrepareExtend(txCtx, req)
		return txErr
	})
	s.extendMu.Unlock()
	if err != nil {
		return ExtendResponse{}, err
	}
	s.FinalizeExtend(ctx, resp.GroupID)
	return resp, nil
}

func (s *Service) CancelGroupsByTurn(ctx context.Context, sessionID, turnID string) error {
	if s == nil || s.store == nil || s.backend == nil {
		return Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(turnID) == "" {
		return nil
	}
	groups, err := s.store.ListGroupsByTurn(ctx, sessionID, turnID)
	if err != nil {
		return err
	}
	var allTargets []CancelTarget
	for i := range groups {
		targets, cErr := s.PrepareCancel(ctx, &CancelRequest{
			ParentSessionID: sessionID,
			GroupID:         groups[i].ID,
		})
		if cErr != nil {
			continue
		}
		allTargets = append(allTargets, targets...)
	}
	return s.FinalizeCancel(ctx, allTargets)
}

func (s *Service) Snapshot(ctx context.Context, filter *ListFilter) (StaffSnapshot, error) {
	if s == nil || s.backend == nil || s.store == nil {
		return StaffSnapshot{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	var f ListFilter
	if filter != nil {
		f = *filter
	}
	if f.Limit <= 0 || f.Limit > maxListedDelegations {
		f.Limit = maxListedDelegations
	}
	records, err := s.backend.List(ctx, &DelegationFilter{
		ParentSessionID: strings.TrimSpace(f.ParentSessionID),
		State:           strings.TrimSpace(f.State),
		Limit:           f.Limit,
	})
	if err != nil {
		return StaffSnapshot{}, err
	}
	pending, err := s.store.ListPendingByParent(ctx, strings.TrimSpace(f.ParentSessionID), f.Limit)
	if err != nil {
		return StaffSnapshot{}, err
	}
	pendingByChild := make(map[string]string, len(pending))
	for i := range pending {
		pendingByChild[pending[i].ChildID] = pending[i].TokenID
	}
	rows := make([]StaffSnapshotItem, 0, len(records))
	for i := range records {
		rec := &records[i]
		name := rec.AgentID
		if s.catalog != nil {
			if info, ok := s.catalog.Lookup(rec.AgentID); ok && strings.TrimSpace(info.Name) != "" {
				name = info.Name
			}
		}
		rows = append(rows, StaffSnapshotItem{
			ChildID:              rec.ChildID,
			ChildSessionID:       rec.ChildSessionID,
			SpecialistID:         rec.AgentID,
			SpecialistName:       name,
			TaskSummary:          rec.TaskSummary,
			State:                rec.State,
			Background:           rec.Background,
			BudgetTokens:         rec.BudgetTokens,
			TokensUsed:           rec.TokensUsed,
			CostMicros:           rec.CostMicros,
			Tainted:              rec.Tainted,
			PendingClarification: pendingByChild[rec.ChildID],
			ErrorCode:            rec.ErrorCode,
			ErrorMessage:         rec.ErrorMessage,
			FailedTool:           rec.FailedTool,
			WorkspaceRoot:        rec.WorkspaceRoot,
			WorktreeBranch:       rec.WorktreeBranch,
			ChangedFiles:         slices.Clone(rec.ChangedFiles),
			CommitsAhead:         rec.CommitsAhead,
			Dirty:                rec.Dirty,
			DiffStat:             rec.DiffStat,
		})
	}
	return StaffSnapshot{
		SchemaVersion: SnapshotSchemaVersion,
		Rows:          rows,
	}, nil
}

func (s *Service) PrepareCancel(ctx context.Context, req *CancelRequest) ([]CancelTarget, error) {
	if s == nil || s.backend == nil || s.store == nil {
		return nil, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if req == nil {
		return nil, errNilArgument("request")
	}
	now := s.now().UTC()
	if groupID := strings.TrimSpace(req.GroupID); groupID != "" {
		return s.prepareCancelGroup(ctx, strings.TrimSpace(req.ParentSessionID), groupID, now)
	}
	if req.All {
		var targets []CancelTarget
		var openGroups []GroupRecord
		var err error
		if req.Everywhere {
			openGroups, err = s.store.ListOpenGroups(ctx, 256)
		} else {
			openGroups, err = s.store.ListGroups(ctx, strings.TrimSpace(req.ParentSessionID), "", 256)
		}
		if err != nil {
			return nil, err
		}
		for i := range openGroups {
			if IsSettledGroupState(openGroups[i].State) {
				continue
			}
			gTargets, gErr := s.prepareCancelGroup(ctx, openGroups[i].SessionID, openGroups[i].ID, now)
			if gErr != nil {
				return nil, gErr
			}
			targets = append(targets, gTargets...)
		}
		if req.Everywhere {
			childTargets, cErr := s.backend.PrepareCancelAll(ctx, "", "", now)
			if cErr != nil {
				return nil, cErr
			}
			for i := range childTargets {
				_ = s.store.CancelByChild(ctx, childTargets[i].ChildID, now)
			}
			targets = append(targets, childTargets...)
		} else if strings.TrimSpace(req.ParentSessionID) != "" {
			childTargets, cErr := s.backend.PrepareCancelAll(ctx, strings.TrimSpace(req.ParentSessionID), strings.TrimSpace(req.ParentTurnID), now)
			if cErr != nil {
				return nil, cErr
			}
			for i := range childTargets {
				_ = s.store.CancelByChild(ctx, childTargets[i].ChildID, now)
			}
			targets = append(targets, childTargets...)
		}
		return targets, nil
	}
	childID := strings.TrimSpace(req.ChildID)
	if childID == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "child_id, group_id, or all is required")
	}
	if gc, inGroup, err := s.store.GetGroupChild(ctx, childID); err == nil && inGroup && gc.Role == ChildRoleWorker && gc.HasPosition {
		return s.prepareCancelTask(ctx, strings.TrimSpace(req.ParentSessionID), &gc, now)
	}
	target, err := s.backend.PrepareCancelOne(ctx, strings.TrimSpace(req.ParentSessionID), childID, now)
	if err != nil {
		return nil, err
	}
	if err := s.store.CancelByChild(ctx, target.ChildID, now); err != nil {
		return nil, err
	}
	return []CancelTarget{target}, nil
}

func (s *Service) prepareCancelGroup(ctx context.Context, parentSessionID, groupID string, now time.Time) ([]CancelTarget, error) {
	group, found, err := s.store.GetGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, Errorf(ErrorCodeGroupNotFound, "group %q not found", groupID)
	}
	if parentSessionID != "" && group.SessionID != parentSessionID {
		return nil, Errorf(ErrorCodePermissionDenied, "session does not own group %q", groupID)
	}
	if IsSettledGroupState(group.State) {
		return nil, nil
	}
	tasks, err := s.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	var targets []CancelTarget
	var childIDs []string
	_, err = s.store.CancelGroupState(ctx, group.ID, group.State, group.Round, now)
	if err != nil {
		return nil, err
	}
	for i := range tasks {
		t := &tasks[i]
		if IsSettledTaskState(t.State) {
			continue
		}
		if strings.TrimSpace(t.ChildID) != "" {
			childIDs = append(childIDs, t.ChildID)
			if target, cErr := s.backend.PrepareCancelOne(ctx, group.SessionID, t.ChildID, now); cErr == nil {
				targets = append(targets, target)
			}
			_ = s.store.CancelByChild(ctx, t.ChildID, now)
		}
		_, _ = s.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateCancelled, "cancelled", true, true, now)
	}
	if checker, hasChecker, _ := s.store.LatestCheckerChild(ctx, group.ID, group.Round); hasChecker {
		if target, cErr := s.backend.PrepareCancelOne(ctx, group.SessionID, checker.ChildID, now); cErr == nil {
			targets = append(targets, target)
		}
	}
	if s.approvals != nil && len(childIDs) > 0 {
		_ = s.approvals.CancelApprovalsForChildren(ctx, childIDs)
	}
	s.groupBus.Notify(group.ID)
	return targets, nil
}

func (s *Service) prepareCancelTask(ctx context.Context, parentSessionID string, gc *GroupChildRecord, now time.Time) ([]CancelTarget, error) {
	group, found, err := s.store.GetGroup(ctx, gc.GroupID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, Errorf(ErrorCodeGroupNotFound, "group %q not found", gc.GroupID)
	}
	if parentSessionID != "" && group.SessionID != parentSessionID {
		return nil, Errorf(ErrorCodePermissionDenied, "session does not own group %q", gc.GroupID)
	}
	if IsSettledGroupState(group.State) {
		return nil, nil
	}
	tasks, err := s.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	var targetTask *GroupTaskRecord
	for i := range tasks {
		if tasks[i].Position == gc.Position {
			targetTask = &tasks[i]
			break
		}
	}
	if targetTask == nil || IsSettledTaskState(targetTask.State) {
		return nil, nil
	}
	var targets []CancelTarget
	if strings.TrimSpace(targetTask.ChildID) != "" {
		if t, cErr := s.backend.PrepareCancelOne(ctx, group.SessionID, targetTask.ChildID, now); cErr == nil {
			targets = append(targets, t)
		}
		_ = s.store.CancelByChild(ctx, targetTask.ChildID, now)
		if s.approvals != nil {
			_ = s.approvals.CancelApprovalsForChildren(ctx, []string{targetTask.ChildID})
		}
	}
	_, _ = s.store.TransitionTask(ctx, group.ID, targetTask.Position, targetTask.State, targetTask.ChildID, TaskStateCancelled, "cancelled", true, true, now)
	if s.dispatcher != nil {
		_ = s.dispatcher.cascadeSkippedDependents(ctx, group.ID, now)
		s.dispatcher.Nudge()
	}
	s.groupBus.Notify(group.ID)
	return targets, nil
}

func (s *Service) FinalizeCancel(ctx context.Context, targets []CancelTarget) error {
	if s == nil || s.backend == nil {
		return Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	var firstErr error
	for i := range targets {
		if strings.TrimSpace(targets[i].DurableKey) == "" {
			continue
		}
		if err := s.backend.CancelDurable(ctx, targets[i].DurableKey); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) PruneGroups(ctx context.Context, limit int) (int64, error) {
	if s == nil || s.store == nil {
		return 0, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if limit <= 0 {
		limit = defaultPruneBatchSize
	}
	cutoff := s.now().UTC().Add(-time.Duration(s.cfg.RetentionTTL))
	deleted, err := s.store.PruneGroups(ctx, cutoff, limit)
	if err != nil {
		return 0, err
	}
	if s.usageCaps != nil {
		if capKeys, kErr := s.usageCaps.ListGroupCapKeys(ctx, GroupUsageKeyPrefix); kErr == nil && len(capKeys) > 0 {
			if existing, eErr := s.store.ExistingGroupIDs(ctx); eErr == nil {
				var orphanKeys []string
				for _, key := range capKeys {
					id := strings.TrimPrefix(key, GroupUsageKeyPrefix)
					if _, ok := existing[id]; !ok {
						orphanKeys = append(orphanKeys, key)
					}
				}
				if len(orphanKeys) > 0 {
					_, _ = s.usageCaps.DeleteGroupCaps(ctx, orphanKeys)
				}
			}
		}
	}
	return deleted, nil
}

func (s *Service) recordExtendResult(key string, res ExtendResponse) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if len(s.extendResults) >= maxServiceIdempotencyKeys {
		clear(s.extendResults)
	}
	s.extendResults[key] = res
}

func (s *Service) recordRetryResult(key string, res RetryResponse) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if len(s.retryResults) >= maxServiceIdempotencyKeys {
		clear(s.retryResults)
	}
	s.retryResults[key] = res
}

func (s *Service) resolveTaskBudgetTokens(explicit, personaDefault, perTaskTokenCap int64) int64 {
	budget := explicit
	if budget <= 0 {
		switch {
		case personaDefault > 0:
			budget = personaDefault
		case s.cfg != nil && s.cfg.DefaultBudgetTokens > 0:
			budget = s.cfg.DefaultBudgetTokens
		default:
			budget = defaultStaffBudgetTokens
		}
	}
	floor := int64(defaultMinBudgetTokensFloor)
	if s.cfg != nil && s.cfg.MinBudgetTokensFloor > 0 {
		floor = s.cfg.MinBudgetTokensFloor
	}
	if budget < floor {
		budget = floor
	}
	if perTaskTokenCap > 0 && budget > perTaskTokenCap {
		budget = perTaskTokenCap
	}
	return budget
}

func validateTaskDAG(plans []resolvedTaskPlan) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make([]int, len(plans))
	var visit func(idx int) error
	visit = func(idx int) error {
		if state[idx] == visiting {
			return Errorf(ErrorCodeTaskCycle, "dependency cycle detected involving task %d", idx+1)
		}
		if state[idx] == visited {
			return nil
		}
		state[idx] = visiting
		for _, dep := range plans[idx].after {
			if err := visit(dep - 1); err != nil {
				return err
			}
		}
		state[idx] = visited
		return nil
	}
	for i := range plans {
		if state[i] == unvisited {
			if err := visit(i); err != nil {
				return err
			}
		}
	}
	return nil
}

func computeDelegateDigest(title string, check bool, plans []resolvedTaskPlan) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%t\x00%d", title, check, len(plans))
	for i := range plans {
		p := &plans[i]
		_, _ = fmt.Fprintf(h, "\x00%d:%s:%s:%s:%s:%s:%s:%s:%s:%v:%v", p.position, p.title, p.spec.ID, p.access, p.doneWhen, p.workspaceMode, p.repoPath, p.baseRef, p.task, p.after, p.resolvedTools)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func collectTaskChildIDs(tasks []GroupTaskRecord) []string {
	ids := make([]string, 0, len(tasks))
	for i := range tasks {
		if trimmed := strings.TrimSpace(tasks[i].ChildID); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	return ids
}

func buildSynthesisGuidance(resp *DelegateResponse) string {
	if resp.AwaitingClarification {
		return "One or more tasks paused with a question. Answer directly with aura_staff_answer(token_id, answer) if you know the answer, or wait for the owner to respond."
	}
	var parts []string
	parts = append(parts, "Give the owner one coherent answer covering the finished work.")
	if resp.CompletedCount >= 2 {
		parts = append(parts, "If tasks disagree or present conflicting conclusions, surface each position explicitly.")
	}
	if len(resp.Missing) > 0 {
		parts = append(parts, "Clearly name any missing or failed tasks listed in missing[].")
	}
	return strings.Join(parts, " ")
}

func isTerminalChildState(state string) bool {
	switch state {
	case "succeeded", "failed", "cancelled", "deadline_exceeded", "interrupted":
		return true
	default:
		return false
	}
}

func summarizeDelegationTask(task string, screen secret.Screen) string {
	collapsed := strings.Join(strings.Fields(strings.TrimSpace(task)), " ")
	if collapsed == "" {
		return ""
	}
	if _, matched := secret.MatchSensitive(collapsed, screen); matched {
		return "[redacted task summary]"
	}
	runes := []rune(collapsed)
	if len(runes) > maxTaskSummaryRunes {
		return string(runes[:maxTaskSummaryRunes-3]) + "..."
	}
	return collapsed
}
