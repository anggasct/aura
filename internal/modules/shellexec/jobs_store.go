package shellexec

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	JobStateRunning              = "running"
	JobStateSucceeded            = "succeeded"
	JobStateFailed               = "failed"
	JobStateTimedOut             = "timed_out"
	JobStateStopped              = "stopped"
	JobStateInterruptedByRestart = "interrupted_by_restart"

	jobTimeFormat          = "2006-01-02T15:04:05.000000000Z"
	maxCommandSummaryBytes = 160
)

type Job struct {
	ID               string `json:"id"`
	IdempotencyKey   string `json:"-"`
	SessionID        string `json:"session_id"`
	TurnID           string `json:"turn_id,omitempty"`
	AgentID          string `json:"agent_id,omitempty"`
	OwnerID          string `json:"owner_id,omitempty"`
	Origin           string `json:"origin,omitempty"`
	ReplyContextJSON string `json:"-"`
	WakeupDepth      int    `json:"wakeup_depth,omitempty"`
	CommandSummary   string `json:"command"`
	Cwd              string `json:"cwd"`
	Shell            bool   `json:"shell"`
	State            string `json:"state"`
	Tainted          bool   `json:"tainted"`
	TaintSource      string `json:"taint_source,omitempty"`
	ExitCode         *int   `json:"exit_code,omitempty"`
	Signal           int    `json:"signal,omitempty"`
	SignalName       string `json:"signal_name,omitempty"`
	Reason           string `json:"reason,omitempty"`
	OOMKilled        bool   `json:"oom_killed,omitempty"`
	PidsLimited      bool   `json:"pids_limited,omitempty"`
	DiskLimited      bool   `json:"disk_limited,omitempty"`
	FileLimited      bool   `json:"file_limited,omitempty"`
	StdoutTail       string `json:"stdout"`
	StderrTail       string `json:"stderr"`
	StdoutBytes      int64  `json:"stdout_bytes"`
	StderrBytes      int64  `json:"stderr_bytes"`
	StdoutTruncated  bool   `json:"stdout_truncated"`
	StderrTruncated  bool   `json:"stderr_truncated"`
	TimeoutMS        int64  `json:"timeout_ms"`
	DurationMS       int64  `json:"duration_ms"`
	StartedAt        string `json:"started_at"`
	FinishedAt       string `json:"finished_at,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

type JobListFilter struct {
	SessionID string
	State     string
	Limit     int
}

type JobSettleUpdate struct {
	ID              string
	State           string
	Tainted         bool
	TaintSource     string
	ExitCode        *int
	Signal          int
	SignalName      string
	Reason          string
	OOMKilled       bool
	PidsLimited     bool
	DiskLimited     bool
	FileLimited     bool
	StdoutTail      string
	StderrTail      string
	StdoutBytes     int64
	StderrBytes     int64
	StdoutTruncated bool
	StderrTruncated bool
	DurationMS      int64
	EnqueueOutbox   bool
	OutboxSummary   string
}

type JobStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewJobStore(db *sql.DB, now func() time.Time) *JobStore {
	if now == nil {
		now = time.Now
	}
	return &JobStore{db: db, now: now}
}

func newJobID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fault.Wrap(ErrorCodeExecJobStorageFailed, "generate exec job id", err)
	}
	return "ej_" + hex.EncodeToString(raw[:]), nil
}

func (s *JobStore) Insert(ctx context.Context, job *Job) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeExecJobUnavailable, "exec job store is not available")
	}
	nowStr := s.now().UTC().Format(jobTimeFormat)
	if job.StartedAt == "" {
		job.StartedAt = nowStr
	}
	if job.UpdatedAt == "" {
		job.UpdatedAt = nowStr
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO exec_job (
			id, idempotency_key, session_id, turn_id, agent_id, owner_id, origin,
			reply_context_json, wakeup_depth, command_summary, cwd, shell, state,
			tainted, taint_source, timeout_ms, duration_ms, started_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		job.ID, job.IdempotencyKey, job.SessionID, job.TurnID, job.AgentID, job.OwnerID, job.Origin,
		job.ReplyContextJSON, job.WakeupDepth, job.CommandSummary, job.Cwd, boolToInt(job.Shell), job.State,
		boolToInt(job.Tainted), job.TaintSource, job.TimeoutMS, job.StartedAt, job.UpdatedAt,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeExecJobStorageFailed, "insert exec job", err)
	}
	return nil
}

func (s *JobStore) Get(ctx context.Context, id string) (*Job, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeExecJobUnavailable, "exec job store is not available")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "job id is required")
	}
	conn := sqlite.Conn(ctx, s.db)
	job, err := scanJob(conn.QueryRowContext(ctx, selectJobCols+` WHERE id = ?`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fault.New(ErrorCodeExecJobNotFound, "exec job not found")
		}
		return nil, fault.Wrap(ErrorCodeExecJobStorageFailed, "query exec job", err)
	}
	return &job, nil
}

func (s *JobStore) GetByIdempotency(ctx context.Context, sessionID, key string) (*Job, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, fault.New(ErrorCodeExecJobUnavailable, "exec job store is not available")
	}
	if sessionID == "" || key == "" {
		return nil, false, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	job, err := scanJob(conn.QueryRowContext(ctx, selectJobCols+` WHERE session_id = ? AND idempotency_key = ?`, sessionID, key))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fault.Wrap(ErrorCodeExecJobStorageFailed, "query exec job by idempotency key", err)
	}
	return &job, true, nil
}

func (s *JobStore) List(ctx context.Context, filter *JobListFilter) ([]Job, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeExecJobUnavailable, "exec job store is not available")
	}
	if filter == nil {
		filter = &JobListFilter{}
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var conds []string
	var args []any
	if filter.SessionID != "" {
		conds = append(conds, "session_id = ?")
		args = append(args, filter.SessionID)
	}
	if filter.State != "" && filter.State != "all" {
		conds = append(conds, "state = ?")
		args = append(args, filter.State)
	}
	query := selectJobCols
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY started_at DESC, id DESC LIMIT ?"
	args = append(args, limit)

	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeExecJobStorageFailed, "list exec jobs", err)
	}
	defer func() { _ = rows.Close() }()

	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fault.Wrap(ErrorCodeExecJobStorageFailed, "scan exec job", err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeExecJobStorageFailed, "iterate exec jobs", err)
	}
	return out, nil
}

func (s *JobStore) Settle(ctx context.Context, update *JobSettleUpdate) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeExecJobUnavailable, "exec job store is not available")
	}
	if update == nil || update.ID == "" {
		return fault.New(ErrorCodeInvalidArgument, "job settle update requires id")
	}
	nowStr := s.now().UTC().Format(jobTimeFormat)
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var exitCode any
		if update.ExitCode != nil {
			exitCode = *update.ExitCode
		}
		res, err := conn.ExecContext(txCtx, `
			UPDATE exec_job
			SET state = ?,
			    tainted = ?,
			    taint_source = ?,
			    exit_code = ?,
			    signal = ?,
			    signal_name = ?,
			    reason = ?,
			    oom_killed = ?,
			    pids_limited = ?,
			    disk_limited = ?,
			    file_limited = ?,
			    stdout_tail = ?,
			    stderr_tail = ?,
			    stdout_bytes = ?,
			    stderr_bytes = ?,
			    stdout_truncated = ?,
			    stderr_truncated = ?,
			    duration_ms = ?,
			    finished_at = ?,
			    updated_at = ?
			WHERE id = ? AND state = 'running'`,
			update.State,
			boolToInt(update.Tainted),
			update.TaintSource,
			exitCode,
			update.Signal,
			update.SignalName,
			update.Reason,
			boolToInt(update.OOMKilled),
			boolToInt(update.PidsLimited),
			boolToInt(update.DiskLimited),
			boolToInt(update.FileLimited),
			update.StdoutTail,
			update.StderrTail,
			update.StdoutBytes,
			update.StderrBytes,
			boolToInt(update.StdoutTruncated),
			boolToInt(update.StderrTruncated),
			update.DurationMS,
			nowStr,
			nowStr,
			update.ID,
		)
		if err != nil {
			return fault.Wrap(ErrorCodeExecJobStorageFailed, "settle exec job", err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 || !update.EnqueueOutbox {
			return nil
		}
		var sessionID, agentID, origin, replyCtx string
		var wakeupDepth int
		if err := conn.QueryRowContext(txCtx, `
			SELECT session_id, agent_id, origin, reply_context_json, wakeup_depth
			FROM exec_job WHERE id = ?`, update.ID).Scan(&sessionID, &agentID, &origin, &replyCtx, &wakeupDepth); err != nil {
			return fault.Wrap(ErrorCodeExecJobStorageFailed, "load settled exec job for outbox", err)
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO exec_completion_outbox (
				job_id, session_id, agent_id, origin, reply_context_json,
				wakeup_depth, job_state, tainted, summary, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(job_id) DO NOTHING`,
			update.ID, sessionID, agentID, origin, replyCtx,
			wakeupDepth, update.State, boolToInt(update.Tainted), update.OutboxSummary, nowStr,
		); err != nil {
			return fault.Wrap(ErrorCodeExecJobStorageFailed, "enqueue exec completion outbox", err)
		}
		return nil
	})
}

type staleRunningJob struct {
	id          string
	sessionID   string
	agentID     string
	origin      string
	replyCtx    string
	wakeupDepth int
	tainted     int
}

func loadRunningJobsForReconcile(ctx context.Context, db *sql.DB) ([]staleRunningJob, error) {
	conn := sqlite.Conn(ctx, db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, session_id, agent_id, origin, reply_context_json, wakeup_depth, tainted
		FROM exec_job WHERE state = 'running'`)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeExecJobStorageFailed, "query running exec jobs on start", err)
	}
	defer func() { _ = rows.Close() }()
	var stale []staleRunningJob
	for rows.Next() {
		var r staleRunningJob
		if err := rows.Scan(&r.id, &r.sessionID, &r.agentID, &r.origin, &r.replyCtx, &r.wakeupDepth, &r.tainted); err != nil {
			return nil, fault.Wrap(ErrorCodeExecJobStorageFailed, "scan running exec job on start", err)
		}
		stale = append(stale, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeExecJobStorageFailed, "iterate running exec jobs on start", err)
	}
	return stale, nil
}

func (s *JobStore) ReconcileRunningOnStart(ctx context.Context, reason string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeExecJobStorageFailed, "exec job store requires a database")
	}
	if reason == "" {
		reason = "process terminated when aura server restarted"
	}
	nowStr := s.now().UTC().Format(jobTimeFormat)
	var reconciled int
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		stale, err := loadRunningJobsForReconcile(txCtx, s.db)
		if err != nil {
			return err
		}
		conn := sqlite.Conn(txCtx, s.db)
		for _, r := range stale {
			if _, err := conn.ExecContext(txCtx, `
				UPDATE exec_job
				SET state = ?, reason = ?, finished_at = ?, updated_at = ?
				WHERE id = ? AND state = 'running'`,
				JobStateInterruptedByRestart, reason, nowStr, nowStr, r.id,
			); err != nil {
				return fault.Wrap(ErrorCodeExecJobStorageFailed, "reconcile running exec job", err)
			}
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO exec_completion_outbox (
					job_id, session_id, agent_id, origin, reply_context_json,
					wakeup_depth, job_state, tainted, summary, created_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(job_id) DO NOTHING`,
				r.id, r.sessionID, r.agentID, r.origin, r.replyCtx,
				r.wakeupDepth, JobStateInterruptedByRestart, r.tainted, reason, nowStr,
			); err != nil {
				return fault.Wrap(ErrorCodeExecJobStorageFailed, "enqueue reconciled exec job outbox", err)
			}
		}
		reconciled = len(stale)
		return nil
	})
	return reconciled, err
}

func (s *JobStore) PruneTerminal(ctx context.Context, cutoff time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeExecJobStorageFailed, "exec job store requires a database")
	}
	cutoffStr := cutoff.UTC().Format(jobTimeFormat)
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		DELETE FROM exec_job
		WHERE state != 'running' AND updated_at < ?`, cutoffStr)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeExecJobStorageFailed, "prune terminal exec jobs", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

const selectJobCols = `
	SELECT id, idempotency_key, session_id, turn_id, agent_id, owner_id, origin,
	       reply_context_json, wakeup_depth, command_summary, cwd, shell, state,
	       tainted, taint_source, exit_code, signal, signal_name, reason,
	       oom_killed, pids_limited, disk_limited, file_limited,
	       stdout_tail, stderr_tail, stdout_bytes, stderr_bytes,
	       stdout_truncated, stderr_truncated, timeout_ms, duration_ms,
	       started_at, COALESCE(finished_at, ''), updated_at
	FROM exec_job`

type jobRowScanner interface {
	Scan(dest ...any) error
}

func scanJob(r jobRowScanner) (Job, error) {
	var j Job
	var shellInt, taintedInt, oomInt, pidsInt, diskInt, fileInt, outTruncInt, errTruncInt int
	var exitCode sql.NullInt64
	err := r.Scan(
		&j.ID, &j.IdempotencyKey, &j.SessionID, &j.TurnID, &j.AgentID, &j.OwnerID, &j.Origin,
		&j.ReplyContextJSON, &j.WakeupDepth, &j.CommandSummary, &j.Cwd, &shellInt, &j.State,
		&taintedInt, &j.TaintSource, &exitCode, &j.Signal, &j.SignalName, &j.Reason,
		&oomInt, &pidsInt, &diskInt, &fileInt,
		&j.StdoutTail, &j.StderrTail, &j.StdoutBytes, &j.StderrBytes,
		&outTruncInt, &errTruncInt, &j.TimeoutMS, &j.DurationMS,
		&j.StartedAt, &j.FinishedAt, &j.UpdatedAt,
	)
	if err != nil {
		return Job{}, err
	}
	j.Shell = shellInt == 1
	j.Tainted = taintedInt == 1
	j.OOMKilled = oomInt == 1
	j.PidsLimited = pidsInt == 1
	j.DiskLimited = diskInt == 1
	j.FileLimited = fileInt == 1
	j.StdoutTruncated = outTruncInt == 1
	j.StderrTruncated = errTruncInt == 1
	if exitCode.Valid {
		v := int(exitCode.Int64)
		j.ExitCode = &v
	}
	return j, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func truncateUTF8Bytes(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
