package commandcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type RunRecord struct {
	ID                     string
	SessionID              string
	ParentTurnID           string
	ParentAgentID          string
	ParentOrigin           string
	ParentReplyContextJSON string
	ParentWakeupDepth      int
	Title                  string
	Focus                  string
	State                  cc.RunState
	Tainted                bool
	TaintSource            string
	VerificationState      cc.VerdictStatus
	VerificationRound      int
	VerificationJSON       string
	PendingActionJSON      string
	MaxWorkers             int
	MaxMessages            int
	MaxTokens              int64
	MaxCostMicros          int64
	TokensUsed             int64
	CostMicros             int64
	DeadlineAt             time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time
	CompletedAt            time.Time
}

type WorkerRecord struct {
	RunID          string
	WorkerName     string
	Role           cc.WorkerRole
	ChildID        string
	ChildSessionID string
	AgentID        string
	State          string
	Tainted        bool
	TokensUsed     int64
	CostMicros     int64
	VerdictJSON    string
	WorkspaceRoot  string
	WorktreeBranch string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	CompletedAt    time.Time
}

type OutboxTarget struct {
	Kind string
	Name string
}

type OutboxRow struct {
	RunID                  string
	Seq                    int64
	TargetKind             string
	TargetName             string
	Attempts               int
	Body                   string
	SenderRole             string
	SenderName             string
	MessageTainted         bool
	MessageTaintSource     string
	RunTainted             bool
	RunState               cc.RunState
	SessionID              string
	ParentAgentID          string
	ParentOrigin           string
	ParentReplyContextJSON string
	ParentWakeupDepth      int
}

type AppendMessageParams struct {
	RunID       string
	MaxMessages int
	SenderRole  string
	SenderName  string
	Mentions    []string
	Body        string
	Tainted     bool
	TaintSource string
	Targets     []OutboxTarget
	Now         time.Time
}

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "db must not be nil")
	}
	return &SQLiteStore{db: db}, nil
}

const selectRunColumns = `SELECT id, session_id, parent_turn_id, parent_agent_id,
	parent_origin, parent_reply_context_json, parent_wakeup_depth,
	title, focus, state, tainted, taint_source,
	verification_state, verification_round, verification_json, pending_action_json,
	max_workers, max_messages, max_tokens, max_cost_micros,
	tokens_used, cost_micros, deadline_at, created_at, updated_at, completed_at
	FROM command_run`

func (s *SQLiteStore) CreateRun(ctx context.Context, run *RunRecord, steps []cc.RunStep) error {
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx,
		`INSERT INTO command_run (
			id, session_id, parent_turn_id, parent_agent_id,
			parent_origin, parent_reply_context_json, parent_wakeup_depth,
			title, focus, state, tainted, taint_source,
			verification_state, verification_round, verification_json, pending_action_json,
			max_workers, max_messages, max_tokens, max_cost_micros,
			tokens_used, cost_micros, deadline_at, created_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.SessionID, run.ParentTurnID, run.ParentAgentID,
		run.ParentOrigin, run.ParentReplyContextJSON, run.ParentWakeupDepth,
		run.Title, run.Focus, string(run.State), boolToInt(run.Tainted), run.TaintSource,
		string(run.VerificationState), run.VerificationRound, run.VerificationJSON, run.PendingActionJSON,
		run.MaxWorkers, run.MaxMessages, run.MaxTokens, run.MaxCostMicros,
		run.TokensUsed, run.CostMicros,
		sqlite.FormatTime(run.DeadlineAt.UTC()), sqlite.FormatTime(run.CreatedAt.UTC()), sqlite.FormatTime(run.UpdatedAt.UTC()),
		nullableTime(run.CompletedAt),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("insert command run: %w", err))
	}
	if len(steps) > 0 {
		if err := s.replaceStepsTx(ctx, run.ID, steps, run.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) GetRun(ctx context.Context, runID string) (RunRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, selectRunColumns+` WHERE id = ?`, runID)
	run, err := scanRunRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return RunRecord{}, false, nil
	}
	if err != nil {
		return RunRecord{}, false, sqlite.Classify(fmt.Errorf("get command run: %w", err))
	}
	return run, true, nil
}

func (s *SQLiteStore) GetActiveRunForSession(ctx context.Context, sessionID string) (RunRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		selectRunColumns+` WHERE session_id = ? AND state IN ('running','awaiting_clarification','awaiting_approval','verifying') ORDER BY created_at DESC, id DESC LIMIT 1`,
		sessionID,
	)
	run, err := scanRunRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return RunRecord{}, false, nil
	}
	if err != nil {
		return RunRecord{}, false, sqlite.Classify(fmt.Errorf("get active run for session: %w", err))
	}
	return run, true, nil
}

func (s *SQLiteStore) CountActiveRuns(ctx context.Context, sessionID string) (sessionCount, globalCount int, err error) {
	conn := sqlite.Conn(ctx, s.db)
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM command_run WHERE session_id = ? AND state IN ('running','awaiting_clarification','awaiting_approval','verifying')`,
		sessionID,
	).Scan(&sessionCount); err != nil {
		return 0, 0, sqlite.Classify(fmt.Errorf("count session active runs: %w", err))
	}
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM command_run WHERE state IN ('running','awaiting_clarification','awaiting_approval','verifying')`,
	).Scan(&globalCount); err != nil {
		return 0, 0, sqlite.Classify(fmt.Errorf("count global active runs: %w", err))
	}
	return sessionCount, globalCount, nil
}

func (s *SQLiteStore) ListRuns(ctx context.Context, stateFilter cc.RunState, limit int) ([]RunRecord, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	conn := sqlite.Conn(ctx, s.db)
	if stateFilter != "" {
		rows, err = conn.QueryContext(ctx, selectRunColumns+` WHERE state = ? ORDER BY updated_at DESC, id DESC LIMIT ?`, string(stateFilter), limit)
	} else {
		rows, err = conn.QueryContext(ctx, selectRunColumns+` ORDER BY updated_at DESC, id DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list command runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []RunRecord
	for rows.Next() {
		r, err := scanRunRow(rows)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan command run: %w", err))
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListRunsBySession(ctx context.Context, sessionID string, stateFilter cc.RunState, limit int) ([]RunRecord, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	conn := sqlite.Conn(ctx, s.db)
	if stateFilter != "" {
		rows, err = conn.QueryContext(ctx, selectRunColumns+` WHERE session_id = ? AND state = ? ORDER BY updated_at DESC, id DESC LIMIT ?`, sessionID, string(stateFilter), limit)
	} else {
		rows, err = conn.QueryContext(ctx, selectRunColumns+` WHERE session_id = ? ORDER BY updated_at DESC, id DESC LIMIT ?`, sessionID, limit)
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list command runs by session: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []RunRecord
	for rows.Next() {
		r, err := scanRunRow(rows)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan command run: %w", err))
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListNonTerminalRuns(ctx context.Context) ([]RunRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectRunColumns+` WHERE state IN ('running','awaiting_clarification','awaiting_approval','verifying') ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list non-terminal command runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []RunRecord
	for rows.Next() {
		r, err := scanRunRow(rows)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan non-terminal command run: %w", err))
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateRunState(ctx context.Context, runID string, state cc.RunState, pendingActionJSON string, deadlineAt, now time.Time) error {
	var completedAt any
	if state.IsTerminal() {
		completedAt = sqlite.FormatTime(now.UTC())
	}
	if deadlineAt.IsZero() {
		_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE command_run SET state = ?, pending_action_json = ?, updated_at = ?, completed_at = COALESCE(?, completed_at) WHERE id = ?`,
			string(state), pendingActionJSON, sqlite.FormatTime(now.UTC()), completedAt, runID,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("update command run state: %w", err))
		}
		return nil
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run SET state = ?, pending_action_json = ?, deadline_at = ?, updated_at = ?, completed_at = COALESCE(?, completed_at) WHERE id = ?`,
		string(state), pendingActionJSON, sqlite.FormatTime(deadlineAt.UTC()), sqlite.FormatTime(now.UTC()), completedAt, runID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update command run state and deadline: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpdateWakeupDepthTx(ctx context.Context, runID string, depth int, now time.Time) error {
	if depth < 0 {
		depth = 0
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run SET parent_wakeup_depth = ?, updated_at = ? WHERE id = ?`,
		depth, sqlite.FormatTime(now.UTC()), runID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update command run wakeup depth: %w", err))
	}
	return nil
}

func (s *SQLiteStore) BeginVerificationTx(ctx context.Context, runID string, now time.Time) (bool, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run
		 SET state = ?, updated_at = ?
		 WHERE id = ? AND state IN (?, ?)`,
		string(cc.RunStateVerifying), sqlite.FormatTime(now.UTC()), runID,
		string(cc.RunStateRunning), string(cc.RunStateAwaitingClarification),
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("begin command run verification: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("begin command run verification rows: %w", err))
	}
	return n > 0, nil
}

func (s *SQLiteStore) AbortVerificationTx(ctx context.Context, runID string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run
		 SET state = ?, updated_at = ?
		 WHERE id = ? AND state = ?`,
		string(cc.RunStateRunning), sqlite.FormatTime(now.UTC()), runID, string(cc.RunStateVerifying),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("abort command run verification: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpdateVerificationTx(ctx context.Context, runID string, state cc.VerdictStatus, round int, verdictJSON string, runState cc.RunState, tainted bool, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run
		 SET verification_state = ?, verification_round = ?, verification_json = ?,
		     state = CASE WHEN state = ? THEN ? ELSE state END,
		     tainted = CASE WHEN ? = 1 THEN 1 ELSE tainted END,
		     taint_source = CASE WHEN ? = 1 AND taint_source = '' THEN 'command_center' ELSE taint_source END,
		     updated_at = ?
		 WHERE id = ? AND state NOT IN (?, ?, ?, ?)`,
		string(state), round, verdictJSON,
		string(cc.RunStateVerifying), string(runState),
		boolToInt(tainted), boolToInt(tainted),
		sqlite.FormatTime(now.UTC()), runID,
		string(cc.RunStateSucceeded), string(cc.RunStateFailed), string(cc.RunStateCancelled), string(cc.RunStateInterrupted),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update command run verification: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpdateWorkerVerdictTx(ctx context.Context, childID, verdictJSON, state string, tainted bool, tokens, cost int64, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run_worker
		 SET verdict_json = ?, state = ?, tainted = CASE WHEN ? = 1 THEN 1 ELSE tainted END,
		     tokens_used = ?, cost_micros = ?, updated_at = ?, completed_at = COALESCE(completed_at, ?)
		 WHERE child_id = ?`,
		verdictJSON, state, boolToInt(tainted), tokens, cost, sqlite.FormatTime(now.UTC()), sqlite.FormatTime(now.UTC()), childID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update worker verdict: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpdateStepsTx(ctx context.Context, runID, focus string, steps []cc.RunStep, now time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	if focus != "" {
		if _, err := conn.ExecContext(ctx,
			`UPDATE command_run SET focus = ?, updated_at = ? WHERE id = ?`,
			focus, sqlite.FormatTime(now.UTC()), runID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("update command run focus: %w", err))
		}
	} else {
		if _, err := conn.ExecContext(ctx,
			`UPDATE command_run SET updated_at = ? WHERE id = ?`,
			sqlite.FormatTime(now.UTC()), runID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("touch command run: %w", err))
		}
	}
	return s.replaceStepsTx(ctx, runID, steps, now)
}

func (s *SQLiteStore) replaceStepsTx(ctx context.Context, runID string, steps []cc.RunStep, now time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx, `DELETE FROM command_run_step WHERE run_id = ?`, runID); err != nil {
		return sqlite.Classify(fmt.Errorf("delete command run steps: %w", err))
	}
	formattedNow := sqlite.FormatTime(now.UTC())
	for i := range steps {
		step := &steps[i]
		pos := step.Position
		if pos <= 0 {
			pos = i + 1
		}
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO command_run_step (run_id, position, title, status, owner_worker, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			runID, pos, step.Title, string(step.Status), step.OwnerWorker, formattedNow,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("insert command run step: %w", err))
		}
	}
	return nil
}

func (s *SQLiteStore) ListSteps(ctx context.Context, runID string) ([]cc.RunStep, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT position, title, status, owner_worker, updated_at FROM command_run_step WHERE run_id = ? ORDER BY position ASC`,
		runID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list command run steps: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []cc.RunStep
	for rows.Next() {
		var step cc.RunStep
		var status, updatedRaw string
		if err := rows.Scan(&step.Position, &step.Title, &status, &step.OwnerWorker, &updatedRaw); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan command run step: %w", err))
		}
		step.Status = cc.StepStatus(status)
		if ts, err := sqlite.ParseTime(updatedRaw); err == nil {
			step.UpdatedAt = ts
		}
		out = append(out, step)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) InsertWorker(ctx context.Context, w *WorkerRecord) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO command_run_worker (
			run_id, worker_name, role, child_id, child_session_id, agent_id,
			state, tainted, tokens_used, cost_micros, verdict_json, workspace_root, worktree_branch, created_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.RunID, w.WorkerName, string(w.Role), w.ChildID, w.ChildSessionID, w.AgentID,
		w.State, boolToInt(w.Tainted), w.TokensUsed, w.CostMicros, w.VerdictJSON,
		w.WorkspaceRoot, w.WorktreeBranch,
		sqlite.FormatTime(w.CreatedAt.UTC()), sqlite.FormatTime(w.UpdatedAt.UTC()), nullableTime(w.CompletedAt),
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "primary key") {
			return Errorf(ErrorCodeWorkerConflict, "worker %q already exists in run %q", w.WorkerName, w.RunID)
		}
		return sqlite.Classify(fmt.Errorf("insert command run worker: %w", err))
	}
	return nil
}

const selectWorkerColumns = `SELECT run_id, worker_name, role, child_id, child_session_id, agent_id,
	state, tainted, tokens_used, cost_micros, verdict_json, workspace_root, worktree_branch, created_at, updated_at, completed_at
	FROM command_run_worker`

func (s *SQLiteStore) GetWorkerByChildID(ctx context.Context, childID string) (WorkerRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, selectWorkerColumns+` WHERE child_id = ?`, childID)
	w, err := scanWorkerRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkerRecord{}, false, nil
	}
	if err != nil {
		return WorkerRecord{}, false, sqlite.Classify(fmt.Errorf("get worker by child id: %w", err))
	}
	return w, true, nil
}

func (s *SQLiteStore) GetWorkerBySessionID(ctx context.Context, sessionID string) (WorkerRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, selectWorkerColumns+` WHERE child_session_id = ?`, sessionID)
	w, err := scanWorkerRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkerRecord{}, false, nil
	}
	if err != nil {
		return WorkerRecord{}, false, sqlite.Classify(fmt.Errorf("get worker by session id: %w", err))
	}
	return w, true, nil
}

func (s *SQLiteStore) GetWorkerByName(ctx context.Context, runID, workerName string) (WorkerRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, selectWorkerColumns+` WHERE run_id = ? AND worker_name = ?`, runID, workerName)
	w, err := scanWorkerRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkerRecord{}, false, nil
	}
	if err != nil {
		return WorkerRecord{}, false, sqlite.Classify(fmt.Errorf("get worker by name: %w", err))
	}
	return w, true, nil
}

func (s *SQLiteStore) ListWorkers(ctx context.Context, runID string) ([]WorkerRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, selectWorkerColumns+` WHERE run_id = ? ORDER BY created_at ASC, worker_name ASC`, runID)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list command run workers: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []WorkerRecord
	for rows.Next() {
		w, err := scanWorkerRow(rows)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan command run worker: %w", err))
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListActiveRunsByParentTurn(ctx context.Context, sessionID, turnID string) ([]RunRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectRunColumns+` WHERE session_id = ? AND parent_turn_id = ? AND state IN ('running','awaiting_clarification','awaiting_approval','verifying') ORDER BY created_at ASC, id ASC`,
		sessionID, turnID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list active command runs for turn: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []RunRecord
	for rows.Next() {
		r, err := scanRunRow(rows)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan command run: %w", err))
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) MarkWorkerCancelledTx(ctx context.Context, runID, childID string, now time.Time) error {
	nowText := sqlite.FormatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx,
		`UPDATE command_run_worker SET state = 'cancelled', updated_at = ?, completed_at = COALESCE(completed_at, ?) WHERE run_id = ? AND child_id = ? AND state IN ('queued','running')`,
		nowText, nowText, runID, childID,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("cancel command run worker: %w", err))
	}
	if _, err := conn.ExecContext(ctx,
		`UPDATE command_run SET updated_at = ? WHERE id = ?`,
		nowText, runID,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("touch command run on worker cancel: %w", err))
	}
	return nil
}

func (s *SQLiteStore) SyncWorkerSettlementTx(ctx context.Context, childID string, view *WorkerStateView, now time.Time) (WorkerRecord, bool, error) {
	w, found, err := s.GetWorkerByChildID(ctx, childID)
	if err != nil || !found {
		return WorkerRecord{}, found, err
	}
	conn := sqlite.Conn(ctx, s.db)
	tainted := w.Tainted || view.Tainted
	completedAt := view.CompletedAt
	if completedAt.IsZero() && isTerminalWorkerState(view.State) {
		completedAt = now
	}
	if _, err := conn.ExecContext(ctx,
		`UPDATE command_run_worker SET state = ?, tainted = ?, tokens_used = ?, cost_micros = ?, updated_at = ?, completed_at = COALESCE(?, completed_at) WHERE child_id = ?`,
		view.State, boolToInt(tainted), view.TokensUsed, view.CostMicros, sqlite.FormatTime(now.UTC()), nullableTime(completedAt), childID,
	); err != nil {
		return WorkerRecord{}, true, sqlite.Classify(fmt.Errorf("update command run worker settlement: %w", err))
	}
	var sumTokens, sumCost int64
	var anyTainted int
	if err := conn.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(tokens_used), 0), COALESCE(SUM(cost_micros), 0), COALESCE(MAX(tainted), 0) FROM command_run_worker WHERE run_id = ?`,
		w.RunID,
	).Scan(&sumTokens, &sumCost, &anyTainted); err != nil {
		return WorkerRecord{}, true, sqlite.Classify(fmt.Errorf("aggregate command run usage: %w", err))
	}
	if _, err := conn.ExecContext(ctx,
		`UPDATE command_run
		 SET tokens_used = ?, cost_micros = ?,
		     tainted = CASE WHEN ? = 1 THEN 1 ELSE tainted END,
		     taint_source = CASE WHEN ? = 1 AND taint_source = '' THEN 'command_center' ELSE taint_source END,
		     updated_at = ?
		 WHERE id = ?`,
		sumTokens, sumCost, anyTainted, anyTainted, sqlite.FormatTime(now.UTC()), w.RunID,
	); err != nil {
		return WorkerRecord{}, true, sqlite.Classify(fmt.Errorf("update command run aggregate usage: %w", err))
	}
	w.State = view.State
	w.Tainted = tainted
	w.TokensUsed = view.TokensUsed
	w.CostMicros = view.CostMicros
	w.UpdatedAt = now.UTC()
	w.CompletedAt = completedAt
	return w, true, nil
}

func (s *SQLiteStore) WorkerMentionedCoordinatorSince(ctx context.Context, runID, workerName string, since time.Time) (bool, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT mentions_json FROM command_run_message WHERE run_id = ? AND sender_name = ? AND created_at >= ?`,
		runID, workerName, sqlite.FormatTime(since.UTC()),
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("check worker mentions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return false, sqlite.Classify(fmt.Errorf("scan mentions: %w", err))
		}
		var mentions []string
		if json.Unmarshal([]byte(raw), &mentions) == nil {
			for _, m := range mentions {
				if m == "coordinator" || m == "all" {
					return true, nil
				}
			}
		}
	}
	return false, rows.Err()
}

func (s *SQLiteStore) AppendMessageAndOutboxTx(ctx context.Context, p *AppendMessageParams) (cc.BoardMessage, error) {
	conn := sqlite.Conn(ctx, s.db)
	var currentMax int64
	if err := conn.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM command_run_message WHERE run_id = ?`,
		p.RunID,
	).Scan(&currentMax); err != nil {
		return cc.BoardMessage{}, sqlite.Classify(fmt.Errorf("count command run messages: %w", err))
	}
	if p.MaxMessages > 0 && currentMax >= int64(p.MaxMessages) {
		return cc.BoardMessage{}, Errorf(ErrorCodeMessageLimitExceeded, "command run %q reached message limit (%d)", p.RunID, p.MaxMessages)
	}
	nextSeq := currentMax + 1
	mentions := p.Mentions
	if mentions == nil {
		mentions = []string{}
	}
	mentionsJSON, err := json.Marshal(mentions)
	if err != nil {
		return cc.BoardMessage{}, Errorf(ErrorCodeInvalidArgument, "encode mentions: %v", err)
	}
	nowFormatted := sqlite.FormatTime(p.Now.UTC())
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO command_run_message (run_id, seq, sender_role, sender_name, mentions_json, body, tainted, taint_source, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.RunID, nextSeq, p.SenderRole, p.SenderName, string(mentionsJSON), p.Body, boolToInt(p.Tainted), p.TaintSource, nowFormatted,
	); err != nil {
		return cc.BoardMessage{}, sqlite.Classify(fmt.Errorf("insert command run message: %w", err))
	}
	if p.Tainted {
		if _, err := conn.ExecContext(ctx,
			`UPDATE command_run SET tainted = 1, taint_source = CASE WHEN taint_source = '' THEN 'command_center' ELSE taint_source END, updated_at = ? WHERE id = ?`,
			nowFormatted, p.RunID,
		); err != nil {
			return cc.BoardMessage{}, sqlite.Classify(fmt.Errorf("taint command run: %w", err))
		}
	} else {
		if _, err := conn.ExecContext(ctx,
			`UPDATE command_run SET updated_at = ? WHERE id = ?`,
			nowFormatted, p.RunID,
		); err != nil {
			return cc.BoardMessage{}, sqlite.Classify(fmt.Errorf("touch command run on message: %w", err))
		}
	}
	for _, target := range p.Targets {
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO command_run_outbox (run_id, seq, target_kind, target_name, attempts, created_at)
			 VALUES (?, ?, ?, ?, 0, ?)
			 ON CONFLICT(run_id, seq, target_kind, target_name) DO NOTHING`,
			p.RunID, nextSeq, target.Kind, target.Name, nowFormatted,
		); err != nil {
			return cc.BoardMessage{}, sqlite.Classify(fmt.Errorf("enqueue command run outbox: %w", err))
		}
	}
	return cc.BoardMessage{
		RunID:       p.RunID,
		Seq:         nextSeq,
		SenderRole:  p.SenderRole,
		SenderName:  p.SenderName,
		Mentions:    p.Mentions,
		Body:        p.Body,
		Tainted:     p.Tainted,
		TaintSource: p.TaintSource,
		CreatedAt:   p.Now.UTC(),
	}, nil
}

func (s *SQLiteStore) MessageStats(ctx context.Context, runID string) (count, lastSeq int64, err error) {
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(seq), 0) FROM command_run_message WHERE run_id = ?`,
		runID,
	).Scan(&count, &lastSeq); err != nil {
		return 0, 0, sqlite.Classify(fmt.Errorf("message stats: %w", err))
	}
	return count, lastSeq, nil
}

func (s *SQLiteStore) ListMessages(ctx context.Context, runID string, sinceSeq int64, limit int) ([]cc.BoardMessage, error) {
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT run_id, seq, sender_role, sender_name, mentions_json, body, tainted, taint_source, created_at
		 FROM command_run_message
		 WHERE run_id = ? AND seq > ?
		 ORDER BY seq ASC LIMIT ?`,
		runID, sinceSeq, limit,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list command run messages: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []cc.BoardMessage
	for rows.Next() {
		var msg cc.BoardMessage
		var mentionsRaw, createdRaw string
		var tainted int
		if err := rows.Scan(&msg.RunID, &msg.Seq, &msg.SenderRole, &msg.SenderName, &mentionsRaw, &msg.Body, &tainted, &msg.TaintSource, &createdRaw); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan command run message: %w", err))
		}
		msg.Tainted = tainted != 0
		_ = json.Unmarshal([]byte(mentionsRaw), &msg.Mentions)
		if ts, err := sqlite.ParseTime(createdRaw); err == nil {
			msg.CreatedAt = ts
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ClaimOutbox(ctx context.Context, now time.Time, lease time.Duration, maxAttempts, limit int) ([]OutboxRow, error) {
	if limit <= 0 {
		limit = 16
	}
	cutoff := sqlite.FormatTime(now.UTC().Add(-lease))
	nowFormatted := sqlite.FormatTime(now.UTC())
	var claimed []OutboxRow
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		rows, err := conn.QueryContext(txCtx,
			`SELECT o.run_id, o.seq, o.target_kind, o.target_name, o.attempts,
			        m.body, m.sender_role, m.sender_name, m.tainted, m.taint_source,
			        r.tainted, r.state, r.session_id, r.parent_agent_id, r.parent_origin,
			        r.parent_reply_context_json, r.parent_wakeup_depth
			 FROM command_run_outbox o
			 JOIN command_run_message m ON m.run_id = o.run_id AND m.seq = o.seq
			 JOIN command_run r ON r.id = o.run_id
			 WHERE o.delivered_at IS NULL
			   AND o.attempts < ?
			   AND (o.claimed_at IS NULL OR o.claimed_at < ?)
			 ORDER BY o.created_at ASC, o.seq ASC
			 LIMIT ?`,
			maxAttempts, cutoff, limit,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("select pending command outbox: %w", err))
		}
		err = func() error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var r OutboxRow
				var msgTainted, runTainted int
				var runState string
				if scanErr := rows.Scan(
					&r.RunID, &r.Seq, &r.TargetKind, &r.TargetName, &r.Attempts,
					&r.Body, &r.SenderRole, &r.SenderName, &msgTainted, &r.MessageTaintSource,
					&runTainted, &runState, &r.SessionID, &r.ParentAgentID, &r.ParentOrigin,
					&r.ParentReplyContextJSON, &r.ParentWakeupDepth,
				); scanErr != nil {
					return sqlite.Classify(fmt.Errorf("scan command outbox row: %w", scanErr))
				}
				r.MessageTainted = msgTainted != 0
				r.RunTainted = runTainted != 0
				r.RunState = cc.RunState(runState)
				claimed = append(claimed, r)
			}
			return rows.Err()
		}()
		if err != nil {
			return err
		}
		for i := range claimed {
			r := &claimed[i]
			if _, err := conn.ExecContext(txCtx,
				`UPDATE command_run_outbox SET claimed_at = ?, attempts = attempts + 1
				 WHERE run_id = ? AND seq = ? AND target_kind = ? AND target_name = ?`,
				nowFormatted, r.RunID, r.Seq, r.TargetKind, r.TargetName,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("claim command outbox row: %w", err))
			}
			r.Attempts++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *SQLiteStore) MarkOutboxDelivered(ctx context.Context, runID string, seq int64, targetKind, targetName string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run_outbox SET delivered_at = ? WHERE run_id = ? AND seq = ? AND target_kind = ? AND target_name = ?`,
		sqlite.FormatTime(now.UTC()), runID, seq, targetKind, targetName,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark command outbox delivered: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UnclaimOutbox(ctx context.Context, runID string, seq int64, targetKind, targetName string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run_outbox SET claimed_at = NULL, attempts = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END
		 WHERE run_id = ? AND seq = ? AND target_kind = ? AND target_name = ? AND delivered_at IS NULL`,
		runID, seq, targetKind, targetName,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("unclaim command outbox: %w", err))
	}
	return nil
}

func (s *SQLiteStore) SupersedeRunOutbox(ctx context.Context, runID string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE command_run_outbox SET delivered_at = ? WHERE run_id = ? AND delivered_at IS NULL`,
		sqlite.FormatTime(now.UTC()), runID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("supersede command run outbox: %w", err))
	}
	return nil
}

func (s *SQLiteStore) PruneTerminalRuns(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM command_run WHERE id IN (
			SELECT id FROM command_run
			WHERE state IN ('succeeded','failed','cancelled','interrupted')
			  AND completed_at IS NOT NULL
			  AND completed_at < ?
			ORDER BY completed_at ASC
			LIMIT ?
		)`,
		sqlite.FormatTime(cutoff.UTC()), limit,
	)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("prune terminal command runs: %w", err))
	}
	n, _ := res.RowsAffected()
	return n, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRunRow(row rowScanner) (RunRecord, error) {
	var r RunRecord
	var state, verState string
	var tainted int
	var deadlineRaw, createdRaw, updatedRaw string
	var completedAt sql.NullString
	if err := row.Scan(
		&r.ID, &r.SessionID, &r.ParentTurnID, &r.ParentAgentID,
		&r.ParentOrigin, &r.ParentReplyContextJSON, &r.ParentWakeupDepth,
		&r.Title, &r.Focus, &state, &tainted, &r.TaintSource,
		&verState, &r.VerificationRound, &r.VerificationJSON, &r.PendingActionJSON,
		&r.MaxWorkers, &r.MaxMessages, &r.MaxTokens, &r.MaxCostMicros,
		&r.TokensUsed, &r.CostMicros, &deadlineRaw, &createdRaw, &updatedRaw, &completedAt,
	); err != nil {
		return RunRecord{}, err
	}
	r.State = cc.RunState(state)
	r.Tainted = tainted != 0
	r.VerificationState = cc.VerdictStatus(verState)
	if ts, err := sqlite.ParseTime(deadlineRaw); err == nil {
		r.DeadlineAt = ts
	}
	if ts, err := sqlite.ParseTime(createdRaw); err == nil {
		r.CreatedAt = ts
	}
	if ts, err := sqlite.ParseTime(updatedRaw); err == nil {
		r.UpdatedAt = ts
	}
	if completedAt.Valid && completedAt.String != "" {
		if ts, err := sqlite.ParseTime(completedAt.String); err == nil {
			r.CompletedAt = ts
		}
	}
	return r, nil
}

func scanWorkerRow(row rowScanner) (WorkerRecord, error) {
	var w WorkerRecord
	var role string
	var tainted int
	var createdRaw, updatedRaw string
	var completedAt sql.NullString
	if err := row.Scan(
		&w.RunID, &w.WorkerName, &role, &w.ChildID, &w.ChildSessionID, &w.AgentID,
		&w.State, &tainted, &w.TokensUsed, &w.CostMicros, &w.VerdictJSON,
		&w.WorkspaceRoot, &w.WorktreeBranch,
		&createdRaw, &updatedRaw, &completedAt,
	); err != nil {
		return WorkerRecord{}, err
	}
	w.Role = cc.WorkerRole(role)
	w.Tainted = tainted != 0
	if ts, err := sqlite.ParseTime(createdRaw); err == nil {
		w.CreatedAt = ts
	}
	if ts, err := sqlite.ParseTime(updatedRaw); err == nil {
		w.UpdatedAt = ts
	}
	if completedAt.Valid && completedAt.String != "" {
		if ts, err := sqlite.ParseTime(completedAt.String); err == nil {
			w.CompletedAt = ts
		}
	}
	return w, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullableTime(ts time.Time) any {
	if ts.IsZero() {
		return nil
	}
	return sqlite.FormatTime(ts.UTC())
}
