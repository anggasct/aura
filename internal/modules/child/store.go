package child

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const selectChildRunColumns = `SELECT id, idempotency_key, parent_session_id, parent_turn_id, parent_invocation_id,
	child_session_id, durable_key, context_digest, grants_json, budget_json,
	state, deadline, created_at, updated_at,
	result_status, result_output, result_artifacts_json, tokens_used, cost_micros,
	completed_at, result_provenance,
	result_child_id, result_session_id, result_context_digest, result_durable_key,
	result_source_range, result_model, result_prompt_version, result_trust,
	background, suppress_completion_wakeup, agent_id, parent_origin, parent_reply_context_json,
	parent_wakeup_depth, parent_tainted, parent_taint_source, generation, task_summary, parent_agent_id,
	workspace_root, worktree_branch, worktree_repo, worktree_base_commit,
	error_code, error_message, failed_tool,
	harvest_state, harvest_strategy, harvest_commit, harvested_at,
	private, group_bound FROM child_run`

type Run struct {
	ID                       string
	IdempotencyKey           string
	ParentSessionID          string
	ParentTurnID             string
	ParentInvocation         string
	ChildSessionID           string
	DurableKey               string
	ContextDigest            string
	GrantsJSON               string
	BudgetJSON               string
	State                    string
	Deadline                 time.Time
	CreatedAt                time.Time
	UpdatedAt                time.Time
	ResultStatus             string
	ResultOutput             string
	ResultArtifactsJSON      string
	TokensUsed               int64
	CostMicros               int64
	CompletedAt              time.Time
	ResultProvenance         string
	ResultChildID            string
	ResultSessionID          string
	ResultContextDigest      string
	ResultDurableKey         string
	ResultSourceRange        string
	ResultModel              string
	ResultPromptVersion      string
	ResultTrust              string
	Background               bool
	SuppressCompletionWakeup bool
	AgentID                  string
	ParentOrigin             string
	ParentReplyContextJSON   string
	ParentWakeupDepth        int
	ParentTainted            bool
	ParentTaintSource        string
	Generation               int
	TaskSummary              string
	ParentAgentID            string
	WorkspaceRoot            string
	WorktreeBranch           string
	WorktreeRepo             string
	WorktreeBaseCommit       string
	ErrorCode                string
	ErrorMessage             string
	FailedTool               string
	HarvestState             string
	HarvestStrategy          string
	HarvestCommit            string
	HarvestedAt              string
	Private                  bool
	GroupBound               bool
}

type StoredResult struct {
	Status        string
	Output        string
	ArtifactsJSON string
	TokensUsed    int64
	CostMicros    int64
	CompletedAt   time.Time
	Provenance    string
	ChildID       string
	SessionID     string
	ContextDigest string
	DurableKey    string
	SourceRange   string
	Model         string
	PromptVersion string
	Trust         string
	ErrorCode     string
	ErrorMessage  string
	FailedTool    string
}

type Store interface {
	InsertRun(ctx context.Context, run *Run) error
	GetRun(ctx context.Context, id string) (Run, bool, error)
	GetRunByInvocation(ctx context.Context, parentInvocation, idempotencyKey string) (Run, bool, error)
	GetByChildSession(ctx context.Context, childSessionID string) (Run, bool, error)
	Depth(ctx context.Context, sessionID string) (int, error)
	SetState(ctx context.Context, id, state string, now time.Time) error
	SetResult(ctx context.Context, id string, result *StoredResult, now time.Time) error
	ActiveForParent(ctx context.Context, parentSessionID string) ([]Run, error)
	ActiveCountForParent(ctx context.Context, parentSessionID string) (int, error)
	ActiveCountGlobal(ctx context.Context) (int, error)
	List(ctx context.Context, state string, limit int) ([]Run, error)
}

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errNilArgument("db")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	return sqlite.RunInTx(ctx, s.db, fn)
}

func isConstraintUnique(err error) bool {
	classified := sqlite.Classify(err)
	return fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullableText(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

func checkRun(run *Run) error {
	if run == nil {
		return errNilArgument("run")
	}
	if strings.TrimSpace(run.ID) == "" || strings.TrimSpace(run.IdempotencyKey) == "" {
		return Errorf(ErrorCodeInvalidArgument, "child run id and idempotency key must not be empty")
	}
	if strings.TrimSpace(run.ParentSessionID) == "" || strings.TrimSpace(run.ParentTurnID) == "" || strings.TrimSpace(run.ParentInvocation) == "" {
		return Errorf(ErrorCodeInvalidArgument, "child run lineage must not be empty")
	}
	if strings.TrimSpace(run.ChildSessionID) == "" || strings.TrimSpace(run.DurableKey) == "" {
		return Errorf(ErrorCodeInvalidArgument, "child session and durable key must not be empty")
	}
	if strings.TrimSpace(run.ContextDigest) == "" {
		return Errorf(ErrorCodeInvalidArgument, "child context digest must not be empty")
	}
	if !json.Valid([]byte(run.GrantsJSON)) || !json.Valid([]byte(run.BudgetJSON)) {
		return Errorf(ErrorCodeInvalidArgument, "child grants and budget must be valid JSON")
	}
	if !ValidState(run.State) {
		return Errorf(ErrorCodeInvalidArgument, "child run state is not valid")
	}
	if run.Deadline.IsZero() || run.CreatedAt.IsZero() || run.UpdatedAt.IsZero() {
		return Errorf(ErrorCodeInvalidArgument, "child run timestamps must not be zero")
	}
	if run.ParentWakeupDepth < 0 {
		return Errorf(ErrorCodeInvalidArgument, "parent wakeup depth must not be negative")
	}
	if run.Generation < 0 {
		return Errorf(ErrorCodeInvalidArgument, "child generation must not be negative")
	}
	if run.ParentReplyContextJSON != "" && !json.Valid([]byte(run.ParentReplyContextJSON)) {
		return Errorf(ErrorCodeInvalidArgument, "parent reply context must be valid JSON")
	}
	return nil
}

func (s *SQLiteStore) InsertRun(ctx context.Context, run *Run) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if err := checkRun(run); err != nil {
		return err
	}
	generation := run.Generation
	if generation == 0 {
		generation = 1
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO child_run (
			id, idempotency_key, parent_session_id, parent_turn_id, parent_invocation_id,
			child_session_id, durable_key, context_digest, grants_json, budget_json,
			state, deadline, created_at, updated_at,
			background, suppress_completion_wakeup, agent_id, parent_origin, parent_reply_context_json,
			parent_wakeup_depth, parent_tainted, parent_taint_source, generation, task_summary, parent_agent_id,
			workspace_root, worktree_branch, worktree_repo, worktree_base_commit, private, group_bound
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.IdempotencyKey, run.ParentSessionID, run.ParentTurnID, run.ParentInvocation,
		run.ChildSessionID, run.DurableKey, run.ContextDigest, run.GrantsJSON, run.BudgetJSON,
		run.State, sqlite.FormatTime(run.Deadline.UTC()), sqlite.FormatTime(run.CreatedAt.UTC()), sqlite.FormatTime(run.UpdatedAt.UTC()),
		boolToInt(run.Background), boolToInt(run.SuppressCompletionWakeup), run.AgentID, run.ParentOrigin, run.ParentReplyContextJSON,
		run.ParentWakeupDepth, boolToInt(run.ParentTainted), nullableText(run.ParentTaintSource), generation,
		run.TaskSummary, run.ParentAgentID,
		run.WorkspaceRoot, run.WorktreeBranch, run.WorktreeRepo, run.WorktreeBaseCommit, boolToInt(run.Private), boolToInt(run.GroupBound),
	)
	if err != nil {
		if isConstraintUnique(err) {
			return Errorf(ErrorCodeChildConflict, "child run already exists")
		}
		return sqlite.Classify(fmt.Errorf("insert child run: %w", err))
	}
	return nil
}

func scanRun(rows *sql.Rows) (Run, error) {
	var run Run
	var deadline, created, updated string
	var resultStatus, resultOutput, completedAt, resultProvenance sql.NullString
	var resultChildID, resultSessionID, resultContextDigest, resultDurableKey sql.NullString
	var resultSourceRange, resultModel, resultPromptVersion, resultTrust sql.NullString
	var background, suppressWakeup, parentTainted, privateFlag, groupBound int
	var parentTaintSource sql.NullString
	if err := rows.Scan(
		&run.ID, &run.IdempotencyKey, &run.ParentSessionID, &run.ParentTurnID, &run.ParentInvocation,
		&run.ChildSessionID, &run.DurableKey, &run.ContextDigest, &run.GrantsJSON, &run.BudgetJSON,
		&run.State, &deadline, &created, &updated,
		&resultStatus, &resultOutput, &run.ResultArtifactsJSON, &run.TokensUsed, &run.CostMicros,
		&completedAt, &resultProvenance,
		&resultChildID, &resultSessionID, &resultContextDigest, &resultDurableKey,
		&resultSourceRange, &resultModel, &resultPromptVersion, &resultTrust,
		&background, &suppressWakeup, &run.AgentID, &run.ParentOrigin, &run.ParentReplyContextJSON,
		&run.ParentWakeupDepth, &parentTainted, &parentTaintSource, &run.Generation,
		&run.TaskSummary, &run.ParentAgentID,
		&run.WorkspaceRoot, &run.WorktreeBranch, &run.WorktreeRepo, &run.WorktreeBaseCommit,
		&run.ErrorCode, &run.ErrorMessage, &run.FailedTool,
		&run.HarvestState, &run.HarvestStrategy, &run.HarvestCommit, &run.HarvestedAt,
		&privateFlag, &groupBound,
	); err != nil {
		return Run{}, sqlite.Classify(fmt.Errorf("scan child run: %w", err))
	}
	for target, raw := range map[*time.Time]string{&run.Deadline: deadline, &run.CreatedAt: created, &run.UpdatedAt: updated} {
		parsed, err := sqlite.ParseTime(raw)
		if err != nil {
			return Run{}, fmt.Errorf("parse child run timestamps: %w", err)
		}
		*target = parsed
	}
	run.Background = background != 0
	run.SuppressCompletionWakeup = suppressWakeup != 0
	run.ParentTainted = parentTainted != 0
	run.Private = privateFlag != 0
	run.GroupBound = groupBound != 0
	if parentTaintSource.Valid {
		run.ParentTaintSource = parentTaintSource.String
	}
	if resultStatus.Valid {
		run.ResultStatus = resultStatus.String
	}
	if resultOutput.Valid {
		run.ResultOutput = resultOutput.String
	}
	if completedAt.Valid && completedAt.String != "" {
		parsed, err := sqlite.ParseTime(completedAt.String)
		if err != nil {
			return Run{}, fmt.Errorf("parse child result timestamp: %w", err)
		}
		run.CompletedAt = parsed
	}
	if resultProvenance.Valid {
		run.ResultProvenance = resultProvenance.String
	}
	if resultChildID.Valid {
		run.ResultChildID = resultChildID.String
	}
	if resultSessionID.Valid {
		run.ResultSessionID = resultSessionID.String
	}
	if resultContextDigest.Valid {
		run.ResultContextDigest = resultContextDigest.String
	}
	if resultDurableKey.Valid {
		run.ResultDurableKey = resultDurableKey.String
	}
	if resultSourceRange.Valid {
		run.ResultSourceRange = resultSourceRange.String
	}
	if resultModel.Valid {
		run.ResultModel = resultModel.String
	}
	if resultPromptVersion.Valid {
		run.ResultPromptVersion = resultPromptVersion.String
	}
	if resultTrust.Valid {
		run.ResultTrust = resultTrust.String
	}
	if run.ResultArtifactsJSON == "" {
		run.ResultArtifactsJSON = "[]"
	}
	return run, nil
}

func (s *SQLiteStore) queryOneRun(ctx context.Context, op, query string, args ...any) (Run, bool, error) {
	if s == nil || s.db == nil {
		return Run{}, false, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return Run{}, false, sqlite.Classify(fmt.Errorf("%s: %w", op, err))
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Run{}, false, sqlite.Classify(fmt.Errorf("%s: %w", op, err))
		}
		return Run{}, false, nil
	}
	run, err := scanRun(rows)
	if err != nil {
		return Run{}, false, err
	}
	if err := rows.Err(); err != nil {
		return Run{}, false, sqlite.Classify(fmt.Errorf("%s: %w", op, err))
	}
	return run, true, nil
}

func (s *SQLiteStore) GetRun(ctx context.Context, id string) (Run, bool, error) {
	return s.queryOneRun(ctx, "get child run", selectChildRunColumns+` WHERE id = ?`, id)
}

func (s *SQLiteStore) GetRunByInvocation(ctx context.Context, parentInvocation, idempotencyKey string) (Run, bool, error) {
	return s.queryOneRun(ctx, "get child run by invocation", selectChildRunColumns+` WHERE parent_invocation_id = ? AND idempotency_key = ?`, parentInvocation, idempotencyKey)
}

func (s *SQLiteStore) GetByChildSession(ctx context.Context, childSessionID string) (Run, bool, error) {
	return s.queryOneRun(ctx, "get child run by session", selectChildRunColumns+` WHERE child_session_id = ? LIMIT 1`, childSessionID)
}

func (s *SQLiteStore) Depth(ctx context.Context, sessionID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	if strings.TrimSpace(sessionID) == "" {
		return 0, Errorf(ErrorCodeInvalidArgument, "child session must not be empty")
	}
	var one int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT 1 FROM child_run WHERE child_session_id = ? LIMIT 1`, sessionID,
	).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("query child depth: %w", err))
	}
	return 1, nil
}

func (s *SQLiteStore) ActiveCountForParent(ctx context.Context, parentSessionID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT COUNT(*) FROM child_run WHERE parent_session_id = ? AND state IN ('queued','running')`,
		parentSessionID,
	).Scan(&count)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("count active child runs for parent: %w", err))
	}
	return count, nil
}

func (s *SQLiteStore) ActiveCountGlobal(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT COUNT(*) FROM child_run WHERE state IN ('queued','running')`,
	).Scan(&count)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("count global active child runs: %w", err))
	}
	return count, nil
}

func (s *SQLiteStore) SetState(ctx context.Context, id, state string, now time.Time) error {
	return s.setState(ctx, id, 0, state, now)
}

func (s *SQLiteStore) SetStateForGeneration(ctx context.Context, id string, generation int, state string, now time.Time) error {
	if generation < 1 {
		return Errorf(ErrorCodeInvalidArgument, "child generation must be positive")
	}
	return s.setState(ctx, id, generation, state, now)
}

func (s *SQLiteStore) setState(ctx context.Context, id string, generation int, state string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if !ValidState(state) {
		return Errorf(ErrorCodeInvalidArgument, "child run state is not valid")
	}
	conn := sqlite.Conn(ctx, s.db)
	clearResult := state == StatusFailed || state == StatusCancelled || state == StatusDeadline || state == StatusInterrupted
	nowFormatted := sqlite.FormatTime(now.UTC())
	var query string
	var args []any
	if clearResult {
		var completedRaw any
		if state == StatusFailed {
			completedRaw = nowFormatted
		}
		defaultCode := classifyErrorCode(state, nil)
		defaultMsg := humanFailureCause(defaultCode)
		query = `UPDATE child_run SET state = ?, result_status = NULL, result_output = NULL,
			result_artifacts_json = '[]',
			completed_at = ?,
			result_provenance = NULL, result_child_id = NULL, result_session_id = NULL,
			result_context_digest = NULL, result_durable_key = NULL, result_source_range = NULL,
			result_model = NULL, result_prompt_version = NULL, result_trust = NULL,
			error_code = CASE WHEN error_code = '' THEN ? ELSE error_code END,
			error_message = CASE WHEN error_message = '' THEN ? ELSE error_message END,
			updated_at = ?
		 WHERE id = ? AND state NOT IN (?, ?, ?, ?, ?)`
		args = []any{
			state, completedRaw, defaultCode, defaultMsg, nowFormatted, id,
			StatusSucceeded, StatusFailed, StatusCancelled, StatusDeadline, StatusInterrupted,
		}
	} else {
		query = `UPDATE child_run SET state = ?, updated_at = ?
		 WHERE id = ? AND state NOT IN (?, ?, ?, ?, ?)`
		args = []any{
			state, nowFormatted, id,
			StatusSucceeded, StatusFailed, StatusCancelled, StatusDeadline, StatusInterrupted,
		}
	}
	if generation > 0 {
		query += ` AND generation = ?`
		args = append(args, generation)
	}
	result, err := conn.ExecContext(ctx, query, args...)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("set child run state: %w", err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return sqlite.Classify(fmt.Errorf("set child run state: %w", err))
	}
	if affected > 0 {
		return nil
	}
	var current string
	err = conn.QueryRowContext(ctx, `SELECT state FROM child_run WHERE id = ?`, id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return Errorf(ErrorCodeChildNotFound, "child run is not found")
	}
	if err != nil {
		return sqlite.Classify(fmt.Errorf("read child run state: %w", err))
	}
	return nil
}

func checkRunBudget(budgetJSON string, currentTokens, currentCost, deltaTokens, deltaCost int64) (totalTokens, totalCost int64, err error) {
	if deltaTokens < 0 || deltaCost < 0 {
		return 0, 0, Errorf(ErrorCodeInvalidArgument, "child result usage must not be negative")
	}
	var budget Budget
	if strings.TrimSpace(budgetJSON) != "" {
		if err := json.Unmarshal([]byte(budgetJSON), &budget); err != nil {
			return 0, 0, Errorf(ErrorCodeChildInvalid, "child budget JSON is invalid")
		}
		if budget.MaxTokens < 0 || budget.MaxCost < 0 || budget.MaxTools < 0 {
			return 0, 0, Errorf(ErrorCodeChildInvalid, "child budget must not be negative")
		}
	}
	totalTokens, okT := addChecked(currentTokens, deltaTokens)
	totalCost, okC := addChecked(currentCost, deltaCost)
	if !okT || !okC {
		return 0, 0, Errorf(ErrorCodeBudgetExceeded, "child budget is exceeded")
	}
	if budget.MaxTokens > 0 && totalTokens > budget.MaxTokens {
		return totalTokens, totalCost, Errorf(ErrorCodeBudgetExceeded, "child budget is exceeded")
	}
	if budget.MaxCost > 0 && totalCost > budget.MaxCost {
		return totalTokens, totalCost, Errorf(ErrorCodeBudgetExceeded, "child cost budget is exceeded")
	}
	return totalTokens, totalCost, nil
}

func validateStoredResult(result *StoredResult, now time.Time) (artifactsJSON string, completedRaw, provenanceRaw any, err error) {
	if result == nil {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result must not be nil")
	}
	if strings.TrimSpace(result.Status) == "" {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result status must not be empty")
	}
	if result.TokensUsed < 0 || result.CostMicros < 0 {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result usage must not be negative")
	}
	if len(result.Output) > 8192 {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result output exceeds the bound")
	}
	artifactsJSON = result.ArtifactsJSON
	if strings.TrimSpace(artifactsJSON) == "" {
		artifactsJSON = "[]"
	}
	if !json.Valid([]byte(artifactsJSON)) {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result artifacts must be valid JSON")
	}
	var artifacts []string
	if err := json.Unmarshal([]byte(artifactsJSON), &artifacts); err != nil {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result artifacts must decode")
	}
	if len(artifacts) > 32 {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result artifacts exceed the bound")
	}
	completedAt := result.CompletedAt
	if completedAt.IsZero() {
		completedAt = now.UTC()
	}
	if !completedAt.IsZero() {
		completedRaw = sqlite.FormatTime(completedAt.UTC())
	}
	if strings.TrimSpace(result.Provenance) != "" {
		provenanceRaw = result.Provenance
	}
	if strings.TrimSpace(result.Trust) != "" {
		switch result.Trust {
		case "derived_untrusted", "untrusted_external":
		default:
			return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result trust must be untrusted")
		}
	}
	if len(result.Model) > 128 || len(result.PromptVersion) > 64 || len(result.SourceRange) > 512 {
		return "", nil, nil, Errorf(ErrorCodeInvalidArgument, "child result identity fields exceed the bound")
	}
	return artifactsJSON, completedRaw, provenanceRaw, nil
}

func (s *SQLiteStore) settleNonSuccess(ctx context.Context, id string, generation int, state string, currentTokens, currentCost, deltaTokens, deltaCost int64, partialOutput, errorCode, errorMessage, failedTool string, now time.Time) error {
	totalTokens, okT := addChecked(currentTokens, deltaTokens)
	if !okT {
		totalTokens = math.MaxInt64
	}
	totalCost, okC := addChecked(currentCost, deltaCost)
	if !okC {
		totalCost = math.MaxInt64
	}
	nowFormatted := sqlite.FormatTime(now.UTC())
	var completedRaw any
	if state == StatusFailed {
		completedRaw = nowFormatted
	}
	var outputRaw any
	if isLimitFailure(state, errorCode) {
		if trimmedOut := truncateUTF8Bytes(strings.TrimSpace(partialOutput), 8192); trimmedOut != "" {
			outputRaw = trimmedOut
		}
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE child_run SET state = ?, result_status = NULL, result_output = ?,
			result_artifacts_json = '[]',
			tokens_used = ?, cost_micros = ?, completed_at = ?,
			result_provenance = NULL, result_child_id = NULL, result_session_id = NULL,
			result_context_digest = NULL, result_durable_key = NULL, result_source_range = NULL,
			result_model = NULL, result_prompt_version = NULL, result_trust = NULL,
			error_code = ?, error_message = ?, failed_tool = ?, updated_at = ?
		 WHERE id = ? AND generation = ? AND state NOT IN (?, ?, ?, ?, ?)`,
		state, outputRaw, totalTokens, totalCost, completedRaw,
		truncateUTF8Bytes(strings.TrimSpace(errorCode), maxErrorCodeBytes),
		truncateUTF8Bytes(strings.TrimSpace(errorMessage), maxErrorMessageBytes),
		truncateUTF8Bytes(strings.TrimSpace(failedTool), maxFailedToolBytes),
		nowFormatted,
		id, generation,
		StatusSucceeded, StatusFailed, StatusCancelled, StatusDeadline, StatusInterrupted,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("settle child run: %w", err))
	}
	return nil
}

type SettleOutcome struct {
	NextStart      *StartPayload
	OutboxEnqueued bool
}

type ChildMessage struct {
	ID                string
	ChildID           string
	IdempotencyKey    string
	RequestDigest     string
	TargetGeneration  int
	Body              string
	Interrupt         bool
	ParentTainted     bool
	ParentTaintSource string
	State             string
	CreatedAt         time.Time
	DeliveredAt       time.Time
}

func (s *SQLiteStore) Settle(ctx context.Context, id string, generation int, state string, result *StoredResult, now time.Time) error {
	_, err := s.SettleWithOutcome(ctx, id, generation, state, result, false, now)
	return err
}

func (s *SQLiteStore) SettleWithOutcome(ctx context.Context, id string, generation int, state string, result *StoredResult, tainted bool, now time.Time) (SettleOutcome, error) {
	if s == nil || s.db == nil {
		return SettleOutcome{}, errNilArgument("db")
	}
	if !ValidState(state) {
		return SettleOutcome{}, Errorf(ErrorCodeInvalidArgument, "child run state is not valid")
	}
	if generation < 1 {
		return SettleOutcome{}, Errorf(ErrorCodeInvalidArgument, "child generation must be positive")
	}
	var artifactsJSON string
	var completedRaw, provenanceRaw any
	if result != nil && state == StatusSucceeded {
		var err error
		artifactsJSON, completedRaw, provenanceRaw, err = validateStoredResult(result, now)
		if err != nil {
			return SettleOutcome{}, err
		}
	} else if result != nil && (result.TokensUsed < 0 || result.CostMicros < 0) {
		return SettleOutcome{}, Errorf(ErrorCodeInvalidArgument, "child result usage must not be negative")
	}
	var budgetErr error
	var outcome SettleOutcome
	txErr := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		current, found, err := s.GetRun(txCtx, id)
		if err != nil {
			return err
		}
		if !found {
			return Errorf(ErrorCodeChildNotFound, "child run is not found")
		}
		currentGen := current.Generation
		if currentGen == 0 {
			currentGen = 1
		}
		if currentGen != generation {
			return nil
		}
		if isTerminalState(current.State) {
			return nil
		}
		conn := sqlite.Conn(txCtx, s.db)
		finalState := state
		var finalErrorCode, finalErrorMessage, finalFailedTool string
		if result == nil || state != StatusSucceeded {
			var deltaTokens, deltaCost int64
			var partialOutput string
			if result != nil {
				deltaTokens = result.TokensUsed
				deltaCost = result.CostMicros
				partialOutput = result.Output
				finalErrorCode = result.ErrorCode
				finalErrorMessage = result.ErrorMessage
				finalFailedTool = result.FailedTool
			}
			if err := s.settleNonSuccess(txCtx, id, generation, state, current.TokensUsed, current.CostMicros, deltaTokens, deltaCost, partialOutput, finalErrorCode, finalErrorMessage, finalFailedTool, now); err != nil {
				return err
			}
		} else {
			totalTokens, totalCost, bErr := checkRunBudget(current.BudgetJSON, current.TokensUsed, current.CostMicros, result.TokensUsed, result.CostMicros)
			if bErr != nil {
				if fault.HasCode(bErr, ErrorCodeBudgetExceeded) {
					budgetErr = bErr
					finalState = StatusFailed
					finalErrorCode = FailureCodeBudgetExceeded
					if strings.Contains(strings.ToLower(bErr.Error()), "cost budget") {
						finalErrorCode = FailureCodeCostBudgetExceeded
					}
					finalErrorMessage = humanFailureCause(finalErrorCode)
					if err := s.settleNonSuccess(txCtx, id, generation, StatusFailed, current.TokensUsed, current.CostMicros, result.TokensUsed, result.CostMicros, result.Output, finalErrorCode, finalErrorMessage, "", now); err != nil {
						return err
					}
				} else {
					return bErr
				}
			} else {
				_, err = conn.ExecContext(txCtx,
					`UPDATE child_run SET state = ?, result_status = ?, result_output = ?, result_artifacts_json = ?,
						tokens_used = ?, cost_micros = ?, completed_at = ?, result_provenance = ?,
						result_child_id = ?, result_session_id = ?, result_context_digest = ?, result_durable_key = ?,
						result_source_range = ?, result_model = ?, result_prompt_version = ?, result_trust = ?,
						error_code = '', error_message = '', failed_tool = '',
						updated_at = ?
						WHERE id = ? AND generation = ? AND state NOT IN (?, ?, ?, ?, ?)`,
					state, result.Status, result.Output, artifactsJSON,
					totalTokens, totalCost, completedRaw, provenanceRaw,
					nullableText(result.ChildID), nullableText(result.SessionID), nullableText(result.ContextDigest), nullableText(result.DurableKey),
					nullableText(result.SourceRange), nullableText(result.Model), nullableText(result.PromptVersion), nullableText(result.Trust),
					sqlite.FormatTime(now.UTC()), id, generation,
					StatusSucceeded, StatusFailed, StatusCancelled, StatusDeadline, StatusInterrupted,
				)
				if err != nil {
					return sqlite.Classify(fmt.Errorf("settle child run: %w", err))
				}
			}
		}

		if finalState != StatusCancelled {
			nextStart, hasNext, err := s.handoffQueuedMessagesTx(txCtx, &current, generation, now)
			if err != nil {
				return err
			}
			if hasNext {
				outcome.NextStart = &nextStart
				return nil
			}
		}

		if current.Background && !current.SuppressCompletionWakeup {
			summary := finalState
			if finalState == StatusSucceeded && result != nil && strings.TrimSpace(result.Output) != "" {
				summary = truncateRunes(result.Output, 4096)
			} else if finalState != StatusSucceeded {
				summary = FormatFailureOutboxSummary(finalState, finalErrorCode, finalErrorMessage, finalFailedTool)
			}
			outboxTainted := 0
			if current.ParentTainted || tainted {
				outboxTainted = 1
			}
			parentAgentID := current.AgentID
			var sessAgent sql.NullString
			if qErr := conn.QueryRowContext(txCtx, `SELECT agent_id FROM session WHERE id = ?`, current.ParentSessionID).Scan(&sessAgent); qErr == nil && strings.TrimSpace(sessAgent.String) != "" {
				parentAgentID = strings.TrimSpace(sessAgent.String)
			}
			nowFormatted := sqlite.FormatTime(now.UTC())
			res, err := conn.ExecContext(txCtx,
				`INSERT INTO child_completion_outbox (
					child_id, generation, parent_session_id, parent_agent_id,
					parent_origin, parent_reply_context_json, parent_wakeup_depth,
					child_state, tainted, summary, attempts, created_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)
				ON CONFLICT(child_id, generation) DO NOTHING`,
				current.ID, generation, current.ParentSessionID, parentAgentID,
				current.ParentOrigin, current.ParentReplyContextJSON, current.ParentWakeupDepth,
				finalState, outboxTainted, summary, nowFormatted,
			)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("enqueue child completion outbox: %w", err))
			}
			if affected, _ := res.RowsAffected(); affected > 0 {
				outcome.OutboxEnqueued = true
			}
		}
		return nil
	})
	if txErr != nil {
		return SettleOutcome{}, txErr
	}
	return outcome, budgetErr
}

func (s *SQLiteStore) handoffQueuedMessagesTx(txCtx context.Context, current *Run, generation int, now time.Time) (StartPayload, bool, error) {
	conn := sqlite.Conn(txCtx, s.db)
	var msgID, body, taintSource string
	var pt int
	err := conn.QueryRowContext(txCtx,
		`SELECT id, body, parent_tainted, COALESCE(parent_taint_source, '')
		 FROM child_message
		 WHERE child_id = ? AND state = 'queued'
		 ORDER BY created_at ASC, id ASC
		 LIMIT 1`,
		current.ID,
	).Scan(&msgID, &body, &pt, &taintSource)
	if errors.Is(err, sql.ErrNoRows) {
		return StartPayload{}, false, nil
	}
	if err != nil {
		return StartPayload{}, false, sqlite.Classify(fmt.Errorf("query queued child message: %w", err))
	}
	nextGen := generation + 1
	nextKey := DurableChildGenKey(current.ID, nextGen)
	nowFormatted := sqlite.FormatTime(now.UTC())
	nextDeadline := now.UTC().Add(timeoutFromBudgetJSON(current.BudgetJSON))
	if _, err := conn.ExecContext(txCtx,
		`UPDATE child_message SET state = 'delivered', target_generation = ?, delivered_at = ? WHERE id = ?`,
		nextGen, nowFormatted, msgID,
	); err != nil {
		return StartPayload{}, false, sqlite.Classify(fmt.Errorf("deliver queued child message: %w", err))
	}
	if pt != 0 {
		if _, err := conn.ExecContext(txCtx,
			`UPDATE child_run
			 SET state = ?, generation = ?, durable_key = ?, deadline = ?,
			     parent_tainted = 1, parent_taint_source = COALESCE(NULLIF(parent_taint_source, ''), ?),
			     error_code = '', error_message = '', failed_tool = '',
			     updated_at = ?
			 WHERE id = ? AND generation = ?`,
			StatusQueued, nextGen, nextKey, sqlite.FormatTime(nextDeadline),
			nullableText(strings.TrimSpace(taintSource)), nowFormatted, current.ID, generation,
		); err != nil {
			return StartPayload{}, false, sqlite.Classify(fmt.Errorf("advance child generation: %w", err))
		}
	} else {
		if _, err := conn.ExecContext(txCtx,
			`UPDATE child_run
			 SET state = ?, generation = ?, durable_key = ?, deadline = ?,
			     error_code = '', error_message = '', failed_tool = '', updated_at = ?
			 WHERE id = ? AND generation = ?`,
			StatusQueued, nextGen, nextKey, sqlite.FormatTime(nextDeadline),
			nowFormatted, current.ID, generation,
		); err != nil {
			return StartPayload{}, false, sqlite.Classify(fmt.Errorf("advance child generation: %w", err))
		}
	}
	return StartPayload{
		ChildID:    current.ID,
		SessionID:  current.ChildSessionID,
		Generation: nextGen,
		Task:       body,
	}, true, nil
}

func timeoutFromBudgetJSON(raw string) time.Duration {
	var budget Budget
	if err := json.Unmarshal([]byte(raw), &budget); err == nil && budget.Timeout > 0 {
		return budget.Timeout
	}
	return time.Duration(Default().DefaultTimeout)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx]
		}
		count++
	}
	return s
}

func (s *SQLiteStore) GetChildMessageByID(ctx context.Context, id string) (ChildMessage, bool, error) {
	if s == nil || s.db == nil {
		return ChildMessage{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT id, child_id, idempotency_key, request_digest, target_generation, body, interrupt,
		        parent_tainted, COALESCE(parent_taint_source, ''), state, created_at, COALESCE(delivered_at, '')
		 FROM child_message WHERE id = ?`,
		id,
	)
	return scanChildMessage(row)
}

func (s *SQLiteStore) GetChildMessageByIdempotencyKey(ctx context.Context, childID, idempotencyKey string) (ChildMessage, bool, error) {
	if s == nil || s.db == nil {
		return ChildMessage{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT id, child_id, idempotency_key, request_digest, target_generation, body, interrupt,
		        parent_tainted, COALESCE(parent_taint_source, ''), state, created_at, COALESCE(delivered_at, '')
		 FROM child_message WHERE child_id = ? AND idempotency_key = ?`,
		childID, idempotencyKey,
	)
	return scanChildMessage(row)
}

func scanChildMessage(row *sql.Row) (ChildMessage, bool, error) {
	var msg ChildMessage
	var interrupt, parentTainted int
	var createdRaw, deliveredRaw string
	err := row.Scan(
		&msg.ID, &msg.ChildID, &msg.IdempotencyKey, &msg.RequestDigest,
		&msg.TargetGeneration, &msg.Body, &interrupt, &parentTainted,
		&msg.ParentTaintSource, &msg.State, &createdRaw, &deliveredRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ChildMessage{}, false, nil
	}
	if err != nil {
		return ChildMessage{}, false, sqlite.Classify(fmt.Errorf("scan child message: %w", err))
	}
	msg.Interrupt = interrupt != 0
	msg.ParentTainted = parentTainted != 0
	if createdRaw != "" {
		if parsed, parseErr := sqlite.ParseTime(createdRaw); parseErr == nil {
			msg.CreatedAt = parsed
		}
	}
	if deliveredRaw != "" {
		if parsed, parseErr := sqlite.ParseTime(deliveredRaw); parseErr == nil {
			msg.DeliveredAt = parsed
		}
	}
	return msg, true, nil
}

func (s *SQLiteStore) SetResult(ctx context.Context, id string, result *StoredResult, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	artifactsJSON, completedRaw, provenanceRaw, err := validateStoredResult(result, now)
	if err != nil {
		return err
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx,
		`UPDATE child_run SET result_status = ?, result_output = ?, result_artifacts_json = ?,
			tokens_used = ?, cost_micros = ?, completed_at = ?, result_provenance = ?,
			result_child_id = ?, result_session_id = ?, result_context_digest = ?, result_durable_key = ?,
			result_source_range = ?, result_model = ?, result_prompt_version = ?, result_trust = ?,
			updated_at = ?
			WHERE id = ? AND state NOT IN (?, ?, ?, ?, ?)`,
		result.Status, result.Output, artifactsJSON,
		result.TokensUsed, result.CostMicros, completedRaw, provenanceRaw,
		nullableText(result.ChildID), nullableText(result.SessionID), nullableText(result.ContextDigest), nullableText(result.DurableKey),
		nullableText(result.SourceRange), nullableText(result.Model), nullableText(result.PromptVersion), nullableText(result.Trust),
		sqlite.FormatTime(now.UTC()), id,
		StatusSucceeded, StatusFailed, StatusCancelled, StatusDeadline, StatusInterrupted,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("set child result: %w", err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return sqlite.Classify(fmt.Errorf("set child result: %w", err))
	}
	if affected > 0 {
		return nil
	}
	var current string
	err = conn.QueryRowContext(ctx, `SELECT state FROM child_run WHERE id = ?`, id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return Errorf(ErrorCodeChildNotFound, "child run is not found")
	}
	if err != nil {
		return sqlite.Classify(fmt.Errorf("read child run state: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ActiveAll(ctx context.Context) ([]Run, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectChildRunColumns+` WHERE state IN ('queued','running') ORDER BY created_at, id`,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list all active child runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list all active child runs: %w", err))
	}
	return runs, nil
}

func (s *SQLiteStore) ActiveForParent(ctx context.Context, parentSessionID string) ([]Run, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectChildRunColumns+` WHERE parent_session_id = ? AND state IN ('queued','running') ORDER BY created_at, id`,
		parentSessionID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list active child runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list active child runs: %w", err))
	}
	return runs, nil
}

type CancelTarget struct {
	ChildID    string
	DurableKey string
	State      string
}

func (s *SQLiteStore) ActiveForParentTurn(ctx context.Context, parentSessionID, parentTurnID string) ([]Run, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectChildRunColumns+` WHERE parent_session_id = ? AND parent_turn_id = ? AND state IN ('queued','running') ORDER BY created_at, id`,
		parentSessionID, parentTurnID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list active child runs for turn: %w", err))
	}
	defer func() { _ = rows.Close() }()
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list active child runs for turn: %w", err))
	}
	return runs, nil
}

func (s *SQLiteStore) ListByParentSession(ctx context.Context, parentSessionID, state string, limit int) ([]Run, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "child list limit must be positive")
	}
	query := selectChildRunColumns + ` WHERE 1 = 1`
	args := []any{}
	if strings.TrimSpace(parentSessionID) != "" {
		query += ` AND parent_session_id = ?`
		args = append(args, strings.TrimSpace(parentSessionID))
	}
	if state != "" {
		if !ValidState(state) {
			return nil, Errorf(ErrorCodeInvalidArgument, "child run state is not valid")
		}
		query += ` AND state = ?`
		args = append(args, state)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list child runs by parent: %w", err))
	}
	defer func() { _ = rows.Close() }()
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list child runs by parent: %w", err))
	}
	return runs, nil
}

func (s *SQLiteStore) PrepareCancelOne(ctx context.Context, parentSessionID, childID string, now time.Time) (CancelTarget, error) {
	if s == nil || s.db == nil {
		return CancelTarget{}, errNilArgument("db")
	}
	run, found, err := s.GetRun(ctx, strings.TrimSpace(childID))
	if err != nil {
		return CancelTarget{}, err
	}
	if !found {
		return CancelTarget{}, Errorf(ErrorCodeChildNotFound, "child is not found")
	}
	if strings.TrimSpace(parentSessionID) != "" && run.ParentSessionID != strings.TrimSpace(parentSessionID) {
		return CancelTarget{}, Errorf(ErrorCodeChildForbidden, "child does not belong to this session")
	}
	if isTerminalState(run.State) {
		return CancelTarget{ChildID: run.ID, DurableKey: run.DurableKey, State: run.State}, nil
	}
	targetState := StatusCancelled
	if !run.Deadline.IsZero() && !now.UTC().Before(run.Deadline.UTC()) {
		targetState = StatusDeadline
	}
	if err := s.SetState(ctx, run.ID, targetState, now); err != nil {
		return CancelTarget{}, err
	}
	return CancelTarget{ChildID: run.ID, DurableKey: run.DurableKey, State: targetState}, nil
}

func (s *SQLiteStore) PrepareCancelByParent(ctx context.Context, parentSessionID, parentTurnID string, now time.Time) ([]CancelTarget, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	var runs []Run
	var err error
	trimmedParent := strings.TrimSpace(parentSessionID)
	trimmedTurn := strings.TrimSpace(parentTurnID)
	switch {
	case trimmedParent == "":
		runs, err = s.ActiveAll(ctx)
	case trimmedTurn != "":
		runs, err = s.ActiveForParentTurn(ctx, trimmedParent, trimmedTurn)
	default:
		runs, err = s.ActiveForParent(ctx, trimmedParent)
	}
	if err != nil {
		return nil, err
	}
	targets := make([]CancelTarget, 0, len(runs))
	for i := range runs {
		run := &runs[i]
		targetState := StatusCancelled
		if !run.Deadline.IsZero() && !now.UTC().Before(run.Deadline.UTC()) {
			targetState = StatusDeadline
		}
		if err := s.SetState(ctx, run.ID, targetState, now); err != nil {
			return nil, err
		}
		targets = append(targets, CancelTarget{ChildID: run.ID, DurableKey: run.DurableKey, State: targetState})
	}
	return targets, nil
}

func (s *SQLiteStore) List(ctx context.Context, state string, limit int) ([]Run, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "child list limit must be positive")
	}
	query := selectChildRunColumns
	args := []any{}
	if state != "" {
		if !ValidState(state) {
			return nil, Errorf(ErrorCodeInvalidArgument, "child run state is not valid")
		}
		query += ` WHERE state = ?`
		args = append(args, state)
	}
	query += ` ORDER BY created_at, id LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list child runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	runs := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list child runs: %w", err))
	}
	return runs, nil
}

func (s *SQLiteStore) MarkOutboxDelivered(ctx context.Context, childID string, generation int, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if strings.TrimSpace(childID) == "" || generation < 1 {
		return Errorf(ErrorCodeInvalidArgument, "child id and positive generation are required")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE child_completion_outbox SET delivered_at = COALESCE(delivered_at, ?) WHERE child_id = ? AND generation = ?`,
		sqlite.FormatTime(now.UTC()), childID, generation,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark child outbox delivered: %w", err))
	}
	return nil
}

const (
	HarvestStateMerged    = "merged"
	HarvestStateDiscarded = "discarded"
)

type HarvestRecorder interface {
	SetHarvestState(ctx context.Context, id, state, strategy, commitOID string, now time.Time) error
}

func (s *SQLiteStore) SetHarvestState(ctx context.Context, id, state, strategy, commitOID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return Errorf(ErrorCodeInvalidArgument, "child id must not be empty")
	}
	switch state {
	case HarvestStateMerged, HarvestStateDiscarded:
	default:
		return Errorf(ErrorCodeInvalidArgument, "invalid harvest state")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowFormatted := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE child_run
		SET harvest_state = ?, harvest_strategy = ?, harvest_commit = ?, harvested_at = ?, updated_at = ?
		WHERE id = ? AND harvest_state = ''`,
		state, strategy, commitOID, nowFormatted, nowFormatted, trimmedID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("set child harvest state: %w", err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return sqlite.Classify(fmt.Errorf("check child harvest rows: %w", err))
	}
	if affected == 0 {
		run, found, getErr := s.GetRun(ctx, trimmedID)
		if getErr != nil {
			return getErr
		}
		if !found {
			return Errorf(ErrorCodeChildNotFound, "child is not found")
		}
		if run.HarvestState != "" {
			return Errorf(ErrorCodeHarvestAlreadyDone, "child worktree has already been harvested")
		}
		return Errorf(ErrorCodeChildConflict, "child harvest state could not be updated")
	}
	return nil
}
