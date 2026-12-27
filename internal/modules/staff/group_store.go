package staff

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	GroupStateWorking     = "working"
	GroupStateChecking    = "checking"
	GroupStatePausedLimit = "paused_limit"
	GroupStateDone        = "done"
	GroupStatePartial     = "partial"
	GroupStateFailed      = "failed"
	GroupStateCancelled   = "cancelled"

	TaskStateWaiting   = "waiting"
	TaskStateStarting  = "starting"
	TaskStateRunning   = "running"
	TaskStatePaused    = "paused"
	TaskStateDone      = "done"
	TaskStateFailed    = "failed"
	TaskStateCancelled = "cancelled"
	TaskStateSkipped   = "skipped"

	CheckStateNone             = "none"
	CheckStateDue              = "due"
	CheckStateStarting         = "starting"
	CheckStateRunning          = "running"
	CheckStateApproved         = "approved"
	CheckStateChangesRequested = "changes_requested"
	CheckStateUnavailable      = "unavailable"
	CheckStateSkipped          = "skipped"

	ChildRoleWorker  = "worker"
	ChildRoleChecker = "checker"

	TaskAccessRead  = "read"
	TaskAccessWrite = "write"

	WorkspaceModeShared   = "shared"
	WorkspaceModeWorktree = "worktree"
	WorkspaceModeNone     = "none"

	GroupUsageKeyPrefix = "staff-group:"
)

func normalizeTaskAccess(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), TaskAccessWrite) {
		return TaskAccessWrite
	}
	return TaskAccessRead
}

func GroupUsageKey(groupID string) string {
	return GroupUsageKeyPrefix + strings.TrimSpace(groupID)
}

func IsSettledGroupState(state string) bool {
	switch state {
	case GroupStateDone, GroupStatePartial, GroupStateFailed, GroupStateCancelled:
		return true
	default:
		return false
	}
}

func IsReportableGroupState(state string) bool {
	switch state {
	case GroupStateDone, GroupStatePartial, GroupStateFailed:
		return true
	default:
		return false
	}
}

func IsSettledTaskState(state string) bool {
	switch state {
	case TaskStateDone, TaskStateFailed, TaskStateCancelled, TaskStateSkipped:
		return true
	default:
		return false
	}
}

type StoredTaskRequest struct {
	Prompt                string                `json:"prompt"`
	Access                string                `json:"access,omitempty"`
	DoneWhen              string                `json:"done_when,omitempty"`
	RequestedTools        []string              `json:"requested_tools,omitempty"`
	AllowedTools          []string              `json:"allowed_tools,omitempty"`
	ToolsResolved         bool                  `json:"tools_resolved,omitempty"`
	BudgetTokens          int64                 `json:"budget_tokens"`
	BudgetCost            int64                 `json:"budget_cost,omitempty"`
	BudgetTools           int                   `json:"budget_tools,omitempty"`
	TimeoutNanos          int64                 `json:"timeout_ns"`
	WorkspaceMode         string                `json:"workspace_mode,omitempty"`
	RepoPath              string                `json:"repo_path,omitempty"`
	BaseRef               string                `json:"base_ref,omitempty"`
	WorktreeRoot          string                `json:"worktree_root,omitempty"`
	ResolvedWorkDir       string                `json:"resolved_work_dir,omitempty"`
	ProjectID             string                `json:"project_id,omitempty"`
	FolderID              string                `json:"folder_id,omitempty"`
	HasPrivateContext     bool                  `json:"has_private_context,omitempty"`
	UncommittedLeftOut    bool                  `json:"uncommitted_left_out,omitempty"`
	SkippedLargeFiles     int                   `json:"skipped_large_files,omitempty"`
	SkippedSymlinks       int                   `json:"skipped_symlinks,omitempty"`
	PreTaskCheckpointID   string                `json:"pre_task_checkpoint_id,omitempty"`
	CopyUnavailableReason string                `json:"copy_unavailable_reason,omitempty"`
	FailureDetail         string                `json:"failure_detail,omitempty"`
	ExecutionTarget       *turn.ExecutionTarget `json:"execution_target,omitempty"`
	ToolRestriction       *turn.ToolRestriction `json:"tool_restriction,omitempty"`
	BudgetPool            string                `json:"budget_pool,omitempty"`
	BudgetScopeKey        string                `json:"budget_scope_key,omitempty"`
	OwnerID               string                `json:"owner_id"`
	PrincipalClass        principal.Class       `json:"principal_class"`
	TaskSummary           string                `json:"task_summary,omitempty"`
}

type GroupRecord struct {
	ID                     string
	SessionID              string
	ParentAgentID          string
	ParentOrigin           string
	ParentReplyContextJSON string
	IdempotencyKey         string
	RequestDigest          string
	Title                  string
	State                  string
	Round                  int
	RoundTurnID            string
	WakeupDepth            int
	Tainted                bool
	TaintSource            string
	MaxCostMicros          int64
	DeadlineAt             time.Time
	WaitingSince           time.Time
	PausedAt               time.Time
	CheckRequested         bool
	CheckState             string
	CheckClaimedAt         time.Time
	CheckCount             int
	CheckJSON              string
	CheckPrivate           bool
	WaiterID               string
	WaiterUntil            time.Time
	DeliveredTo            string
	WakeupAttempts         int
	WakeupClaimedAt        time.Time
	DeliveredRound         int
	CreatedAt              time.Time
	UpdatedAt              time.Time
	CompletedAt            time.Time
}

type GroupTaskRecord struct {
	GroupID         string
	Position        int
	Title           string
	AgentID         string
	Access          string
	DoneWhen        string
	WorkspaceMode   string
	ResolvedWorkDir string
	RequestJSON     string
	AfterJSON       string
	State           string
	Attempt         int
	ChildID         string
	ClaimedAt       time.Time
	PendingMessage  string
	Private         bool
	StaleInput      bool
	ErrorCode       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type ActiveWorkDir struct {
	GroupID         string
	Position        int
	ResolvedWorkDir string
}

func (t *GroupTaskRecord) AfterPositions() []int {
	if t == nil || strings.TrimSpace(t.AfterJSON) == "" {
		return nil
	}
	var out []int
	if err := json.Unmarshal([]byte(t.AfterJSON), &out); err != nil {
		return nil
	}
	return out
}

func (t *GroupTaskRecord) DecodeRequest() (StoredTaskRequest, error) {
	if t == nil || strings.TrimSpace(t.RequestJSON) == "" {
		return StoredTaskRequest{}, Errorf(ErrorCodeInvalidArgument, "task request is empty")
	}
	var req StoredTaskRequest
	if err := json.Unmarshal([]byte(t.RequestJSON), &req); err != nil {
		return StoredTaskRequest{}, Wrapf(ErrorCodeInvalidArgument, err, "decode task request")
	}
	return req, nil
}

type GroupChildRecord struct {
	ChildID     string
	GroupID     string
	Role        string
	Position    int
	HasPosition bool
	Attempt     int
	Round       int
	BaseCommit  string
	CheckDigest string
	CreatedAt   time.Time
}

type GroupBus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]func(groupID string)
}

func NewGroupBus() *GroupBus {
	return &GroupBus{subs: make(map[uint64]func(string))}
}

func (b *GroupBus) Subscribe(fn func(groupID string)) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	if b.subs == nil {
		b.subs = make(map[uint64]func(string))
	}
	b.subs[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

func (b *GroupBus) Notify(groupID string) {
	if b == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	b.mu.RLock()
	listeners := make([]func(string), 0, len(b.subs))
	for _, fn := range b.subs {
		listeners = append(listeners, fn)
	}
	b.mu.RUnlock()
	for _, fn := range listeners {
		fn(groupID)
	}
}

func mintGroupID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint staff group id: %w", err)
	}
	return "sg_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])), nil
}

func mintGroupChildID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint staff child id: %w", err)
	}
	return "ch_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])), nil
}

const selectGroupColumns = `SELECT id, session_id, parent_agent_id, parent_origin, parent_reply_context_json,
	idempotency_key, request_digest, title, state, round, round_turn_id, wakeup_depth,
	tainted, taint_source, max_cost_micros, deadline_at, waiting_since, paused_at,
	check_requested, check_state, check_claimed_at, check_count, check_json, check_private,
	waiter_id, waiter_until, delivered_to, wakeup_attempts, wakeup_claimed_at, delivered_round,
	created_at, updated_at, completed_at FROM staff_group`

const selectGroupTaskColumns = `SELECT group_id, position, title, agent_id, access, done_when, workspace_mode, resolved_work_dir,
	request_json, after_json, state, attempt, child_id, claimed_at, pending_message, private, stale_input, error_code,
	created_at, updated_at FROM staff_group_task`

const selectGroupChildColumns = `SELECT child_id, group_id, role, position, attempt, round,
	base_commit, check_digest, created_at FROM staff_group_child`

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return sqlite.FormatTime(t.UTC())
}

func parseOptionalTime(ns sql.NullString) (time.Time, error) {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return time.Time{}, nil
	}
	return sqlite.ParseTime(ns.String)
}

func scanGroup(scanner interface{ Scan(...any) error }) (GroupRecord, error) {
	var g GroupRecord
	var tainted, checkReq, checkPriv int
	var deadlineAt, createdAt, updatedAt string
	var waitingSince, pausedAt, checkClaimedAt, waiterUntil, wakeupClaimedAt, completedAt sql.NullString
	if err := scanner.Scan(
		&g.ID, &g.SessionID, &g.ParentAgentID, &g.ParentOrigin, &g.ParentReplyContextJSON,
		&g.IdempotencyKey, &g.RequestDigest, &g.Title, &g.State, &g.Round, &g.RoundTurnID, &g.WakeupDepth,
		&tainted, &g.TaintSource, &g.MaxCostMicros, &deadlineAt, &waitingSince, &pausedAt,
		&checkReq, &g.CheckState, &checkClaimedAt, &g.CheckCount, &g.CheckJSON, &checkPriv,
		&g.WaiterID, &waiterUntil, &g.DeliveredTo, &g.WakeupAttempts, &wakeupClaimedAt, &g.DeliveredRound,
		&createdAt, &updatedAt, &completedAt,
	); err != nil {
		return GroupRecord{}, err
	}
	g.Tainted = tainted != 0
	g.CheckRequested = checkReq != 0
	g.CheckPrivate = checkPriv != 0
	var err error
	if g.DeadlineAt, err = sqlite.ParseTime(deadlineAt); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group deadline_at: %w", err)
	}
	if g.CreatedAt, err = sqlite.ParseTime(createdAt); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group created_at: %w", err)
	}
	if g.UpdatedAt, err = sqlite.ParseTime(updatedAt); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group updated_at: %w", err)
	}
	if g.WaitingSince, err = parseOptionalTime(waitingSince); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group waiting_since: %w", err)
	}
	if g.PausedAt, err = parseOptionalTime(pausedAt); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group paused_at: %w", err)
	}
	if g.CheckClaimedAt, err = parseOptionalTime(checkClaimedAt); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group check_claimed_at: %w", err)
	}
	if g.WaiterUntil, err = parseOptionalTime(waiterUntil); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group waiter_until: %w", err)
	}
	if g.WakeupClaimedAt, err = parseOptionalTime(wakeupClaimedAt); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group wakeup_claimed_at: %w", err)
	}
	if g.CompletedAt, err = parseOptionalTime(completedAt); err != nil {
		return GroupRecord{}, fmt.Errorf("parse staff_group completed_at: %w", err)
	}
	return g, nil
}

func scanGroupTask(scanner interface{ Scan(...any) error }) (GroupTaskRecord, error) {
	var t GroupTaskRecord
	var claimedAt sql.NullString
	var priv, stale int
	var createdAt, updatedAt string
	if err := scanner.Scan(
		&t.GroupID, &t.Position, &t.Title, &t.AgentID, &t.Access, &t.DoneWhen, &t.WorkspaceMode, &t.ResolvedWorkDir,
		&t.RequestJSON, &t.AfterJSON,
		&t.State, &t.Attempt, &t.ChildID, &claimedAt, &t.PendingMessage, &priv, &stale, &t.ErrorCode,
		&createdAt, &updatedAt,
	); err != nil {
		return GroupTaskRecord{}, err
	}
	t.Access = normalizeTaskAccess(t.Access)
	t.Private = priv != 0
	t.StaleInput = stale != 0
	var err error
	if t.ClaimedAt, err = parseOptionalTime(claimedAt); err != nil {
		return GroupTaskRecord{}, fmt.Errorf("parse staff_group_task claimed_at: %w", err)
	}
	if t.CreatedAt, err = sqlite.ParseTime(createdAt); err != nil {
		return GroupTaskRecord{}, fmt.Errorf("parse staff_group_task created_at: %w", err)
	}
	if t.UpdatedAt, err = sqlite.ParseTime(updatedAt); err != nil {
		return GroupTaskRecord{}, fmt.Errorf("parse staff_group_task updated_at: %w", err)
	}
	return t, nil
}

func scanGroupChild(scanner interface{ Scan(...any) error }) (GroupChildRecord, error) {
	var c GroupChildRecord
	var pos sql.NullInt64
	var createdAt string
	if err := scanner.Scan(
		&c.ChildID, &c.GroupID, &c.Role, &pos, &c.Attempt, &c.Round,
		&c.BaseCommit, &c.CheckDigest, &createdAt,
	); err != nil {
		return GroupChildRecord{}, err
	}
	if pos.Valid {
		c.HasPosition = true
		c.Position = int(pos.Int64)
	}
	var err error
	if c.CreatedAt, err = sqlite.ParseTime(createdAt); err != nil {
		return GroupChildRecord{}, fmt.Errorf("parse staff_group_child created_at: %w", err)
	}
	return c, nil
}

func (s *SQLiteStore) CreateGroup(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if group == nil {
		return errNilArgument("group")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO staff_group (
			id, session_id, parent_agent_id, parent_origin, parent_reply_context_json,
			idempotency_key, request_digest, title, state, round, round_turn_id, wakeup_depth,
			tainted, taint_source, max_cost_micros, deadline_at, waiting_since, paused_at,
			check_requested, check_state, check_claimed_at, check_count, check_json, check_private,
			waiter_id, waiter_until, delivered_to, wakeup_attempts, wakeup_claimed_at, delivered_round,
			created_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		group.ID, group.SessionID, group.ParentAgentID, group.ParentOrigin, group.ParentReplyContextJSON,
		group.IdempotencyKey, group.RequestDigest, group.Title, group.State, group.Round, group.RoundTurnID, group.WakeupDepth,
		boolToInt(group.Tainted), group.TaintSource, group.MaxCostMicros, sqlite.FormatTime(group.DeadlineAt.UTC()),
		nullableTime(group.WaitingSince), nullableTime(group.PausedAt),
		boolToInt(group.CheckRequested), group.CheckState, nullableTime(group.CheckClaimedAt), group.CheckCount, group.CheckJSON, boolToInt(group.CheckPrivate),
		group.WaiterID, nullableTime(group.WaiterUntil), group.DeliveredTo, group.WakeupAttempts, nullableTime(group.WakeupClaimedAt), group.DeliveredRound,
		sqlite.FormatTime(group.CreatedAt.UTC()), sqlite.FormatTime(group.UpdatedAt.UTC()), nullableTime(group.CompletedAt),
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return Errorf(ErrorCodeConflict, "staff group already exists for idempotency key")
		}
		return sqlite.Classify(fmt.Errorf("insert staff group: %w", err))
	}
	for i := range tasks {
		t := &tasks[i]
		afterJSON := strings.TrimSpace(t.AfterJSON)
		if afterJSON == "" {
			afterJSON = "[]"
		}
		access := normalizeTaskAccess(t.Access)
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO staff_group_task (
				group_id, position, title, agent_id, access, done_when, workspace_mode, resolved_work_dir,
				request_json, after_json,
				state, attempt, child_id, claimed_at, pending_message, private, stale_input, error_code,
				created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			group.ID, t.Position, t.Title, t.AgentID, access, t.DoneWhen, t.WorkspaceMode, t.ResolvedWorkDir,
			t.RequestJSON, afterJSON,
			t.State, max(t.Attempt, 1), t.ChildID, nullableTime(t.ClaimedAt), t.PendingMessage,
			boolToInt(t.Private), boolToInt(t.StaleInput), t.ErrorCode,
			sqlite.FormatTime(t.CreatedAt.UTC()), sqlite.FormatTime(t.UpdatedAt.UTC()),
		); err != nil {
			return sqlite.Classify(fmt.Errorf("insert staff group task: %w", err))
		}
	}
	return nil
}

func (s *SQLiteStore) GetGroup(ctx context.Context, groupID string) (GroupRecord, bool, error) {
	if s == nil || s.db == nil {
		return GroupRecord{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, selectGroupColumns+` WHERE id = ?`, strings.TrimSpace(groupID))
	g, err := scanGroup(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return GroupRecord{}, false, nil
		}
		return GroupRecord{}, false, sqlite.Classify(fmt.Errorf("get staff group: %w", err))
	}
	return g, true, nil
}

func (s *SQLiteStore) GetGroupByIdempotencyKey(ctx context.Context, sessionID, idempotencyKey string) (GroupRecord, bool, error) {
	if s == nil || s.db == nil {
		return GroupRecord{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		selectGroupColumns+` WHERE session_id = ? AND idempotency_key = ?`,
		strings.TrimSpace(sessionID), strings.TrimSpace(idempotencyKey),
	)
	g, err := scanGroup(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return GroupRecord{}, false, nil
		}
		return GroupRecord{}, false, sqlite.Classify(fmt.Errorf("get staff group by idempotency key: %w", err))
	}
	return g, true, nil
}

func (s *SQLiteStore) ListGroups(ctx context.Context, sessionID, state string, limit int) ([]GroupRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 {
		limit = maxListedDelegations
	}
	query := selectGroupColumns + ` WHERE 1 = 1`
	var args []any
	if trimmed := strings.TrimSpace(sessionID); trimmed != "" {
		query += ` AND session_id = ?`
		args = append(args, trimmed)
	}
	if trimmed := strings.TrimSpace(state); trimmed != "" {
		query += ` AND state = ?`
		args = append(args, trimmed)
	}
	query += ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list staff groups: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GroupRecord
	for rows.Next() {
		g, scanErr := scanGroup(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff group: %w", scanErr))
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate staff groups: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListOpenGroups(ctx context.Context, limit int) ([]GroupRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 {
		limit = 256
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectGroupColumns+` WHERE state IN ('working','checking','paused_limit') ORDER BY created_at ASC, id ASC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list open staff groups: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GroupRecord
	for rows.Next() {
		g, scanErr := scanGroup(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan open staff group: %w", scanErr))
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate open staff groups: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListPausedLimitGroups(ctx context.Context) ([]GroupRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectGroupColumns+` WHERE state = 'paused_limit' ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list paused_limit staff groups: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GroupRecord
	for rows.Next() {
		g, scanErr := scanGroup(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan paused_limit staff group: %w", scanErr))
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate paused_limit staff groups: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListGroupsByTurn(ctx context.Context, sessionID, turnID string) ([]GroupRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectGroupColumns+` WHERE session_id = ? AND round_turn_id = ? AND state IN ('working','checking','paused_limit') ORDER BY created_at ASC`,
		strings.TrimSpace(sessionID), strings.TrimSpace(turnID),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list staff groups by turn: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GroupRecord
	for rows.Next() {
		g, scanErr := scanGroup(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff group by turn: %w", scanErr))
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate staff groups by turn: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListGroupTasks(ctx context.Context, groupID string) ([]GroupTaskRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectGroupTaskColumns+` WHERE group_id = ? ORDER BY position ASC`,
		strings.TrimSpace(groupID),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list staff group tasks: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GroupTaskRecord
	for rows.Next() {
		t, scanErr := scanGroupTask(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff group task: %w", scanErr))
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate staff group tasks: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) GetGroupChild(ctx context.Context, childID string) (GroupChildRecord, bool, error) {
	if s == nil || s.db == nil {
		return GroupChildRecord{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		selectGroupChildColumns+` WHERE child_id = ?`,
		strings.TrimSpace(childID),
	)
	c, err := scanGroupChild(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return GroupChildRecord{}, false, nil
		}
		return GroupChildRecord{}, false, sqlite.Classify(fmt.Errorf("get staff group child: %w", err))
	}
	return c, true, nil
}

func (s *SQLiteStore) ListGroupChildren(ctx context.Context, groupID string) ([]GroupChildRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectGroupChildColumns+` WHERE group_id = ? ORDER BY created_at ASC, child_id ASC`,
		strings.TrimSpace(groupID),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list staff group children: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GroupChildRecord
	for rows.Next() {
		c, scanErr := scanGroupChild(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff group child: %w", scanErr))
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate staff group children: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) InsertGroupChild(ctx context.Context, rec *GroupChildRecord) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if rec == nil {
		return errNilArgument("child")
	}
	var pos any
	if rec.HasPosition {
		pos = rec.Position
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO staff_group_child (child_id, group_id, role, position, attempt, round, base_commit, check_digest, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ChildID, rec.GroupID, rec.Role, pos, max(rec.Attempt, 1), max(rec.Round, 1),
		rec.BaseCommit, rec.CheckDigest, sqlite.FormatTime(rec.CreatedAt.UTC()),
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return Errorf(ErrorCodeConflict, "group child already exists")
		}
		return sqlite.Classify(fmt.Errorf("insert staff group child: %w", err))
	}
	return nil
}

func (s *SQLiteStore) SaveChildBaseCommit(ctx context.Context, childID, baseCommit string) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_child SET base_commit = ? WHERE child_id = ? AND base_commit = ''`,
		strings.TrimSpace(baseCommit), strings.TrimSpace(childID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("save staff group child base_commit: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpdateChildCheckDigest(ctx context.Context, childID, digest string) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_child SET check_digest = ? WHERE child_id = ?`,
		strings.TrimSpace(digest), strings.TrimSpace(childID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update staff group child check_digest: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ClearGroupCheckDigests(ctx context.Context, groupID string) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_child SET check_digest = '' WHERE group_id = ?`,
		strings.TrimSpace(groupID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("clear staff group check digests: %w", err))
	}
	return nil
}

func (s *SQLiteStore) CountStartingSlots(ctx context.Context, sessionID string) (sessionStarting, globalStarting int, err error) {
	if s == nil || s.db == nil {
		return 0, 0, errNilArgument("db")
	}
	conn := sqlite.Conn(ctx, s.db)
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM staff_group_task t
		JOIN staff_group g ON g.id = t.group_id
		WHERE t.state = 'starting' AND g.session_id = ?`, strings.TrimSpace(sessionID)).Scan(&sessionStarting); err != nil {
		return 0, 0, sqlite.Classify(fmt.Errorf("count session starting tasks: %w", err))
	}
	var sessionCheckStarting int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM staff_group WHERE check_state = 'starting' AND session_id = ?`, strings.TrimSpace(sessionID)).Scan(&sessionCheckStarting); err != nil {
		return 0, 0, sqlite.Classify(fmt.Errorf("count session starting checks: %w", err))
	}
	sessionStarting += sessionCheckStarting

	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM staff_group_task WHERE state = 'starting'`).Scan(&globalStarting); err != nil {
		return 0, 0, sqlite.Classify(fmt.Errorf("count global starting tasks: %w", err))
	}
	var globalCheckStarting int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM staff_group WHERE check_state = 'starting'`).Scan(&globalCheckStarting); err != nil {
		return 0, 0, sqlite.Classify(fmt.Errorf("count global starting checks: %w", err))
	}
	globalStarting += globalCheckStarting
	return sessionStarting, globalStarting, nil
}

func (s *SQLiteStore) ListActiveWorkDirs(ctx context.Context) ([]ActiveWorkDir, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT group_id, position, resolved_work_dir
		FROM staff_group_task
		WHERE resolved_work_dir <> '' AND state IN ('starting','running','paused')`)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list active staff work dirs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []ActiveWorkDir
	for rows.Next() {
		var item ActiveWorkDir
		if scanErr := rows.Scan(&item.GroupID, &item.Position, &item.ResolvedWorkDir); scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan active staff work dir: %w", scanErr))
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate active staff work dirs: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) UpdateTaskRequestJSON(ctx context.Context, groupID string, position int, requestJSON string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task SET request_json = ?, updated_at = ? WHERE group_id = ? AND position = ?`,
		requestJSON, sqlite.FormatTime(now.UTC()), groupID, position,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update staff group task request_json: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpdateTaskResolvedWorkDir(ctx context.Context, groupID string, position int, resolvedWorkDir string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task SET resolved_work_dir = ?, updated_at = ? WHERE group_id = ? AND position = ?`,
		resolvedWorkDir, sqlite.FormatTime(now.UTC()), groupID, position,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update staff group task resolved_work_dir: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ClaimTaskStart(ctx context.Context, groupID string, position int, expectedState, expectedChildID, nextChildID string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task
		SET state = 'starting', child_id = ?, claimed_at = ?, updated_at = ?
		WHERE group_id = ? AND position = ? AND state = ? AND child_id = ?`,
		nextChildID, nowText, nowText, groupID, position, expectedState, expectedChildID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("claim staff group task start: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("claim staff group task start rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ReclaimStaleTask(ctx context.Context, groupID string, position int, childID string, staleBefore, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task
		SET claimed_at = ?, updated_at = ?
		WHERE group_id = ? AND position = ? AND state = 'starting' AND child_id = ?
		  AND (claimed_at IS NULL OR claimed_at <= ?)`,
		nowText, nowText, groupID, position, childID, sqlite.FormatTime(staleBefore.UTC()),
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("reclaim stale staff group task: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("reclaim stale staff group task rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) TransitionTask(ctx context.Context, groupID string, position int, fromState, childID, toState, errorCode string, clearClaim, clearPending bool, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	claimedExpr := "claimed_at"
	if clearClaim {
		claimedExpr = "NULL"
	}
	pendingExpr := "pending_message"
	if clearPending {
		pendingExpr = "''"
	}
	query := fmt.Sprintf(`
		UPDATE staff_group_task
		SET state = ?, error_code = ?, claimed_at = %s, pending_message = %s, updated_at = ?
		WHERE group_id = ? AND position = ? AND state = ? AND child_id = ?`, claimedExpr, pendingExpr)
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, query,
		toState, errorCode, nowText, groupID, position, fromState, childID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("transition staff group task: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("transition staff group task rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ScheduleAutoRetryTask(ctx context.Context, groupID string, position int, fromState, oldChildID string, nextAttempt int, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task
		SET state = 'waiting', attempt = ?, child_id = '', claimed_at = NULL, error_code = '', updated_at = ?
		WHERE group_id = ? AND position = ? AND state = ? AND child_id = ?`,
		nextAttempt, nowText, groupID, position, fromState, oldChildID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("schedule auto retry task: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("schedule auto retry task rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) StorePendingMessage(ctx context.Context, groupID string, position int, expectedState, expectedChildID, pendingMessage string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task
		SET pending_message = ?, updated_at = ?
		WHERE group_id = ? AND position = ? AND state = ? AND child_id = ?`,
		pendingMessage, nowText, groupID, position, expectedState, expectedChildID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("store task pending message: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("store task pending message rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) SetTaskPendingMessage(ctx context.Context, groupID string, position int, expectedState, expectedChildID, nextState, pendingMessage, errorCode string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task
		SET state = ?, pending_message = ?, error_code = ?, claimed_at = NULL, updated_at = ?
		WHERE group_id = ? AND position = ? AND state = ? AND child_id = ?`,
		nextState, pendingMessage, errorCode, nowText, groupID, position, expectedState, expectedChildID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("set task pending message: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("set task pending message rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) MarkTaskStaleInput(ctx context.Context, groupID string, position int, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task SET stale_input = 1, updated_at = ? WHERE group_id = ? AND position = ?`,
		sqlite.FormatTime(now.UTC()), groupID, position,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark task stale_input: %w", err))
	}
	return nil
}

func (s *SQLiteStore) MarkGroupTainted(ctx context.Context, groupID, taintSource string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if strings.TrimSpace(taintSource) == "" {
		taintSource = string(turn.TaintSourceStaffGroup)
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET tainted = 1,
		    taint_source = CASE WHEN taint_source = '' THEN ? ELSE taint_source END,
		    updated_at = ?
		WHERE id = ?`,
		taintSource, sqlite.FormatTime(now.UTC()), groupID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark staff group tainted: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpdateGroupTiming(ctx context.Context, groupID string, round int, deadlineAt, waitingSince, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET deadline_at = ?, waiting_since = ?, updated_at = ?
		WHERE id = ? AND round = ?`,
		sqlite.FormatTime(deadlineAt.UTC()), nullableTime(waitingSince), sqlite.FormatTime(now.UTC()), groupID, round,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update staff group timing: %w", err))
	}
	return nil
}

func (s *SQLiteStore) PauseGroupAtLimit(ctx context.Context, groupID, fromState string, round int, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET state = 'paused_limit', paused_at = ?, waiting_since = COALESCE(waiting_since, ?), updated_at = ?
		WHERE id = ? AND state = ? AND round = ?`,
		nowText, nowText, nowText, groupID, fromState, round,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("pause staff group at limit: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("pause staff group at limit rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) SettleGroup(ctx context.Context, groupID, fromState string, round int, targetState string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET state = ?, waiting_since = NULL, paused_at = NULL, completed_at = ?, updated_at = ?
		WHERE id = ? AND state = ? AND round = ?
		  AND NOT EXISTS (
		      SELECT 1 FROM staff_group_task
		      WHERE group_id = ? AND state IN ('waiting','starting','running','paused')
		  )
		  AND check_state NOT IN ('due','starting','running')`,
		targetState, nowText, nowText, groupID, fromState, round, groupID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("settle staff group: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("settle staff group rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) SetWaiterLease(ctx context.Context, groupID string, round int, waiterID string, waiterUntil, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET waiter_id = ?, waiter_until = ?, updated_at = ?
		WHERE id = ? AND round = ? AND delivered_round < round AND wakeup_claimed_at IS NULL
		  AND (waiter_id = '' OR waiter_id = ? OR waiter_until IS NULL OR waiter_until <= ?)`,
		waiterID, sqlite.FormatTime(waiterUntil.UTC()), sqlite.FormatTime(now.UTC()),
		groupID, round, waiterID, sqlite.FormatTime(now.UTC()),
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("set staff group waiter lease: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("set staff group waiter lease rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ClearWaiterLease(ctx context.Context, groupID, waiterID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET waiter_id = '', waiter_until = NULL, updated_at = ?
		WHERE id = ? AND waiter_id = ?`,
		sqlite.FormatTime(now.UTC()), groupID, waiterID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("clear staff group waiter lease: %w", err))
	}
	return nil
}

func (s *SQLiteStore) TakeWaiterReport(ctx context.Context, groupID string, round int, waiterID string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET delivered_round = round, delivered_to = ?, waiter_id = '', waiter_until = NULL, updated_at = ?
		WHERE id = ? AND round = ?
		  AND state IN ('done','partial','failed')
		  AND delivered_round < round
		  AND waiter_id = ?
		  AND wakeup_claimed_at IS NULL`,
		waiterID, sqlite.FormatTime(now.UTC()), groupID, round, waiterID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("take staff group waiter report: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("take staff group waiter report rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ClaimDueGroupReports(ctx context.Context, now time.Time, lease time.Duration, maxAttempts, limit int) ([]GroupRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 || maxAttempts <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit and maxAttempts must be positive")
	}
	nowUTC := now.UTC()
	nowText := sqlite.FormatTime(nowUTC)
	leaseCutoff := sqlite.FormatTime(nowUTC.Add(-lease))
	var claimed []GroupRecord
	err := s.RunInTx(ctx, func(txCtx context.Context) error {
		rows, qErr := sqlite.Conn(txCtx, s.db).QueryContext(txCtx,
			selectGroupColumns+`
			WHERE state IN ('done','partial','failed')
			  AND delivered_round < round
			  AND wakeup_attempts < ?
			  AND (waiter_until IS NULL OR waiter_until <= ?)
			  AND (wakeup_claimed_at IS NULL OR wakeup_claimed_at <= ?)
			ORDER BY updated_at ASC, id ASC
			LIMIT ?`,
			maxAttempts, nowText, leaseCutoff, limit,
		)
		if qErr != nil {
			return sqlite.Classify(fmt.Errorf("select due staff group reports: %w", qErr))
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			g, scanErr := scanGroup(rows)
			if scanErr != nil {
				return sqlite.Classify(fmt.Errorf("scan due staff group report: %w", scanErr))
			}
			claimed = append(claimed, g)
		}
		if err := rows.Err(); err != nil {
			return sqlite.Classify(fmt.Errorf("iterate due staff group reports: %w", err))
		}
		kept := claimed[:0]
		for i := range claimed {
			g := &claimed[i]
			res, execErr := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE staff_group
				SET wakeup_attempts = wakeup_attempts + 1,
				    wakeup_claimed_at = ?,
				    waiter_id = '',
				    waiter_until = NULL,
				    updated_at = ?
				WHERE id = ? AND round = ?
				  AND state IN ('done','partial','failed')
				  AND delivered_round < round
				  AND (waiter_until IS NULL OR waiter_until <= ?)
				  AND (wakeup_claimed_at IS NULL OR wakeup_claimed_at <= ?)`,
				nowText, nowText, g.ID, g.Round, nowText, leaseCutoff,
			)
			if execErr != nil {
				return sqlite.Classify(fmt.Errorf("claim staff group report: %w", execErr))
			}
			n, _ := res.RowsAffected()
			if n > 0 {
				g.WakeupAttempts++
				g.WakeupClaimedAt = nowUTC
				g.WaiterID = ""
				g.WaiterUntil = time.Time{}
				kept = append(kept, *g)
			}
		}
		claimed = kept
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *SQLiteStore) ReleaseGroupReportClaim(ctx context.Context, groupID string, round int, refundAttempt bool, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	attemptExpr := "wakeup_attempts"
	if refundAttempt {
		attemptExpr = "MAX(wakeup_attempts - 1, 0)"
	}
	query := fmt.Sprintf(`
		UPDATE staff_group
		SET wakeup_attempts = %s, wakeup_claimed_at = NULL, updated_at = ?
		WHERE id = ? AND round = ? AND delivered_round < round`, attemptExpr)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, query, sqlite.FormatTime(now.UTC()), groupID, round)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("release staff group report claim: %w", err))
	}
	return nil
}

func (s *SQLiteStore) MarkGroupReportDelivered(ctx context.Context, groupID string, round int, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET delivered_round = round, delivered_to = '', wakeup_claimed_at = NULL, updated_at = ?
		WHERE id = ? AND round = ? AND delivered_round < round`,
		sqlite.FormatTime(now.UTC()), groupID, round,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark staff group report delivered: %w", err))
	}
	return nil
}

func (s *SQLiteStore) PruneGroups(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	if limit <= 0 {
		return 0, Errorf(ErrorCodeInvalidArgument, "limit must be positive")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM staff_group
		WHERE id IN (
			SELECT id FROM staff_group
			WHERE state IN ('done','partial','failed','cancelled')
			  AND COALESCE(completed_at, updated_at) <= ?
			ORDER BY COALESCE(completed_at, updated_at) ASC, id ASC
			LIMIT ?
		)`,
		sqlite.FormatTime(cutoff.UTC()), limit,
	)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("prune staff groups: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("prune staff groups rows: %w", err))
	}
	return n, nil
}

func (s *SQLiteStore) ExistingGroupIDs(ctx context.Context) (map[string]struct{}, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT id FROM staff_group`)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list staff group ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	ids := make(map[string]struct{})
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff group id: %w", scanErr))
		}
		ids[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate staff group ids: %w", err))
	}
	return ids, nil
}

func (s *SQLiteStore) LatestCheckerChild(ctx context.Context, groupID string, round int) (GroupChildRecord, bool, error) {
	if s == nil || s.db == nil {
		return GroupChildRecord{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		selectGroupChildColumns+` WHERE group_id = ? AND role = 'checker' AND round = ? ORDER BY attempt DESC, created_at DESC LIMIT 1`,
		strings.TrimSpace(groupID), round,
	)
	rec, err := scanGroupChild(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return GroupChildRecord{}, false, nil
		}
		return GroupChildRecord{}, false, sqlite.Classify(fmt.Errorf("get latest checker child: %w", err))
	}
	return rec, true, nil
}

func (s *SQLiteStore) NextCheckerAttempt(ctx context.Context, groupID string, round int) (int, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	var next int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COALESCE(MAX(attempt), 0) + 1
		FROM staff_group_child
		WHERE group_id = ? AND role = 'checker' AND round = ?`,
		strings.TrimSpace(groupID), round,
	).Scan(&next)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("next checker attempt: %w", err))
	}
	return max(next, 1), nil
}

func (s *SQLiteStore) MarkCheckDue(ctx context.Context, groupID string, round int, checkPrivate bool, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET state = 'checking', check_state = 'due', check_private = ?, updated_at = ?
		WHERE id = ? AND state = 'working' AND round = ? AND check_state IN ('none','due')`,
		boolToInt(checkPrivate), nowText, groupID, round,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("mark staff group check due: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("mark staff group check due rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ClaimCheckStart(ctx context.Context, groupID string, round int, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET check_state = 'starting', check_claimed_at = ?, check_count = check_count + 1, updated_at = ?
		WHERE id = ? AND state = 'checking' AND round = ? AND check_state = 'due'`,
		nowText, nowText, groupID, round,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("claim staff group check start: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("claim staff group check start rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ReclaimStaleCheck(ctx context.Context, groupID string, round int, staleBefore, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET check_claimed_at = ?, updated_at = ?
		WHERE id = ? AND state = 'checking' AND round = ? AND check_state = 'starting'
		  AND (check_claimed_at IS NULL OR check_claimed_at <= ?)`,
		nowText, nowText, groupID, round, sqlite.FormatTime(staleBefore.UTC()),
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("reclaim stale staff group check: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("reclaim stale staff group check rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) MarkCheckRunning(ctx context.Context, groupID string, round int, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET check_state = 'running', check_claimed_at = NULL, updated_at = ?
		WHERE id = ? AND state = 'checking' AND round = ? AND check_state = 'starting'`,
		nowText, groupID, round,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("mark staff group check running: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("mark staff group check running rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) RequeueCheckDue(ctx context.Context, groupID string, round int, decrementCount bool, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	countExpr := "check_count"
	if decrementCount {
		countExpr = "MAX(check_count - 1, 0)"
	}
	query := fmt.Sprintf(`
		UPDATE staff_group
		SET check_state = 'due', check_claimed_at = NULL, check_count = %s, updated_at = ?
		WHERE id = ? AND state IN ('checking','paused_limit') AND round = ? AND check_state IN ('starting','running')`, countExpr)
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, query, sqlite.FormatTime(now.UTC()), groupID, round)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("requeue staff group check due: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("requeue staff group check due rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) CompleteCheck(ctx context.Context, groupID string, round int, checkState, checkJSON string, checkPrivate bool, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET check_state = ?, check_json = ?, check_private = ?, check_claimed_at = NULL, updated_at = ?
		WHERE id = ? AND round = ? AND state IN ('working','checking','paused_limit')`,
		checkState, checkJSON, boolToInt(checkPrivate), nowText, groupID, round,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("complete staff group check: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("complete staff group check rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ResetGroupCheck(ctx context.Context, groupID string, round int, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET state = CASE WHEN state = 'checking' THEN 'working' ELSE state END,
		    check_state = 'none', check_claimed_at = NULL, check_json = '', check_private = 0, updated_at = ?
		WHERE id = ? AND round = ?`,
		nowText, groupID, round,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("reset staff group check: %w", err))
	}
	return s.ClearGroupCheckDigests(ctx, groupID)
}

func (s *SQLiteStore) ReopenGroupNewRound(ctx context.Context, groupID, fromState string, expectedRound int, roundTurnID string, wakeupDepth int, deadlineAt, now time.Time) (nextRound int, reopened bool, err error) {
	if s == nil || s.db == nil {
		return 0, false, errNilArgument("db")
	}
	nextRound = expectedRound + 1
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET state = 'working',
		    round = ?,
		    round_turn_id = ?,
		    wakeup_depth = ?,
		    deadline_at = ?,
		    waiting_since = NULL,
		    paused_at = NULL,
		    check_state = 'none',
		    check_claimed_at = NULL,
		    check_count = 0,
		    check_json = '',
		    check_private = 0,
		    waiter_id = '',
		    waiter_until = NULL,
		    delivered_to = '',
		    wakeup_attempts = 0,
		    wakeup_claimed_at = NULL,
		    completed_at = NULL,
		    updated_at = ?
		WHERE id = ? AND state = ? AND round = ?`,
		nextRound, roundTurnID, wakeupDepth, sqlite.FormatTime(deadlineAt.UTC()), nowText,
		groupID, fromState, expectedRound,
	)
	if err != nil {
		return 0, false, sqlite.Classify(fmt.Errorf("reopen staff group new round: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, false, sqlite.Classify(fmt.Errorf("reopen staff group new round rows: %w", err))
	}
	if n == 0 {
		return 0, false, nil
	}
	if err := s.ClearGroupCheckDigests(ctx, groupID); err != nil {
		return 0, false, err
	}
	return nextRound, true, nil
}

func (s *SQLiteStore) ExtendGroupLimit(ctx context.Context, groupID, fromState string, expectedRound int, newMaxCostMicros int64, resumeCheck bool, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	nextState := fromState
	if fromState == GroupStatePausedLimit {
		if resumeCheck {
			nextState = GroupStateChecking
		} else {
			nextState = GroupStateWorking
		}
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET max_cost_micros = ?, state = ?, paused_at = NULL, updated_at = ?
		WHERE id = ? AND state = ? AND round = ?`,
		newMaxCostMicros, nextState, nowText, groupID, fromState, expectedRound,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("extend staff group limit: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("extend staff group limit rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) ResetTaskForRetry(ctx context.Context, groupID string, position int, expectedState string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group_task
		SET state = 'waiting', attempt = attempt + 1, child_id = '', claimed_at = NULL,
		    pending_message = '', stale_input = 0, error_code = '', updated_at = ?
		WHERE group_id = ? AND position = ? AND state = ?`,
		nowText, groupID, position, expectedState,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("reset task for retry: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("reset task for retry rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) CancelGroupState(ctx context.Context, groupID, fromState string, round int, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET state = 'cancelled',
		    waiting_since = NULL,
		    paused_at = NULL,
		    check_state = CASE WHEN check_state IN ('due','starting','running') THEN 'skipped' ELSE check_state END,
		    check_claimed_at = NULL,
		    waiter_id = '',
		    waiter_until = NULL,
		    delivered_round = round,
		    completed_at = ?,
		    updated_at = ?
		WHERE id = ? AND state = ? AND round = ?`,
		nowText, nowText, groupID, fromState, round,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("cancel staff group state: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("cancel staff group state rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) FinishGroupState(ctx context.Context, groupID, fromState string, round int, finalState string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE staff_group
		SET state = ?,
		    waiting_since = NULL,
		    paused_at = NULL,
		    check_state = CASE WHEN check_state IN ('due','starting','running') THEN 'skipped' ELSE check_state END,
		    check_claimed_at = NULL,
		    completed_at = ?,
		    updated_at = ?
		WHERE id = ? AND state = ? AND round = ?`,
		finalState, nowText, nowText, groupID, fromState, round,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("finish staff group state: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("finish staff group state rows: %w", err))
	}
	return n > 0, nil
}
