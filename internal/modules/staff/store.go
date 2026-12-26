package staff

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	ClarificationStatePending   = "pending"
	ClarificationStateAnswered  = "answered"
	ClarificationStateExpired   = "expired"
	ClarificationStateCancelled = "cancelled"
)

type ClarificationRecord struct {
	TokenID                string
	ClarificationID        string
	RunKey                 string
	SignalName             string
	ChildID                string
	ChildSessionID         string
	SpecialistAgentID      string
	ParentSessionID        string
	ParentTurnID           string
	ParentAgentID          string
	ParentOrigin           string
	ParentReplyContextJSON string
	ParentWakeupDepth      int
	Question               string
	ContextSummary         string
	Tainted                bool
	OwnerOnly              bool
	State                  string
	Answer                 string
	AnsweredBy             string
	WakeupAttempts         int
	WakeupClaimedAt        time.Time
	WakeupDeliveredAt      time.Time
	CreatedAt              time.Time
	ExpiresAt              time.Time
	ResolvedAt             time.Time
}

const selectClarificationColumns = `SELECT token_id, clarification_id, run_key, signal_name,
	child_id, child_session_id, specialist_agent_id,
	parent_session_id, parent_turn_id, parent_agent_id,
	parent_origin, parent_reply_context_json, parent_wakeup_depth,
	question, context_summary, tainted, owner_only, state, answer, answered_by,
	wakeup_attempts, wakeup_claimed_at, wakeup_delivered_at,
	created_at, expires_at, resolved_at FROM staff_clarification`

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

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func isUniqueConstraint(err error) bool {
	classified := sqlite.Classify(err)
	return fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey)
}

func scanClarification(scanner interface{ Scan(...any) error }) (ClarificationRecord, error) {
	var rec ClarificationRecord
	var tainted, ownerOnly int
	var answer, answeredBy sql.NullString
	var claimedAt, deliveredAt, resolvedAt sql.NullString
	var createdAt, expiresAt string
	if err := scanner.Scan(
		&rec.TokenID, &rec.ClarificationID, &rec.RunKey, &rec.SignalName,
		&rec.ChildID, &rec.ChildSessionID, &rec.SpecialistAgentID,
		&rec.ParentSessionID, &rec.ParentTurnID, &rec.ParentAgentID,
		&rec.ParentOrigin, &rec.ParentReplyContextJSON, &rec.ParentWakeupDepth,
		&rec.Question, &rec.ContextSummary, &tainted, &ownerOnly, &rec.State, &answer, &answeredBy,
		&rec.WakeupAttempts, &claimedAt, &deliveredAt,
		&createdAt, &expiresAt, &resolvedAt,
	); err != nil {
		return ClarificationRecord{}, err
	}
	rec.Tainted = tainted != 0
	rec.OwnerOnly = ownerOnly != 0
	if answer.Valid {
		rec.Answer = answer.String
	}
	if answeredBy.Valid {
		rec.AnsweredBy = answeredBy.String
	}
	var err error
	if rec.CreatedAt, err = sqlite.ParseTime(createdAt); err != nil {
		return ClarificationRecord{}, fmt.Errorf("parse clarification created_at: %w", err)
	}
	if rec.ExpiresAt, err = sqlite.ParseTime(expiresAt); err != nil {
		return ClarificationRecord{}, fmt.Errorf("parse clarification expires_at: %w", err)
	}
	if claimedAt.Valid && claimedAt.String != "" {
		if rec.WakeupClaimedAt, err = sqlite.ParseTime(claimedAt.String); err != nil {
			return ClarificationRecord{}, fmt.Errorf("parse clarification wakeup_claimed_at: %w", err)
		}
	}
	if deliveredAt.Valid && deliveredAt.String != "" {
		if rec.WakeupDeliveredAt, err = sqlite.ParseTime(deliveredAt.String); err != nil {
			return ClarificationRecord{}, fmt.Errorf("parse clarification wakeup_delivered_at: %w", err)
		}
	}
	if resolvedAt.Valid && resolvedAt.String != "" {
		if rec.ResolvedAt, err = sqlite.ParseTime(resolvedAt.String); err != nil {
			return ClarificationRecord{}, fmt.Errorf("parse clarification resolved_at: %w", err)
		}
	}
	return rec, nil
}

func (s *SQLiteStore) Open(ctx context.Context, rec *ClarificationRecord) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if rec == nil {
		return errNilArgument("record")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO staff_clarification (
			token_id, clarification_id, run_key, signal_name,
			child_id, child_session_id, specialist_agent_id,
			parent_session_id, parent_turn_id, parent_agent_id,
			parent_origin, parent_reply_context_json, parent_wakeup_depth,
			question, context_summary, tainted, owner_only, state,
			wakeup_attempts, created_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		rec.TokenID, rec.ClarificationID, rec.RunKey, rec.SignalName,
		rec.ChildID, rec.ChildSessionID, rec.SpecialistAgentID,
		rec.ParentSessionID, rec.ParentTurnID, rec.ParentAgentID,
		rec.ParentOrigin, rec.ParentReplyContextJSON, rec.ParentWakeupDepth,
		rec.Question, rec.ContextSummary, boolToInt(rec.Tainted), boolToInt(rec.OwnerOnly), ClarificationStatePending,
		sqlite.FormatTime(rec.CreatedAt.UTC()), sqlite.FormatTime(rec.ExpiresAt.UTC()),
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return Errorf(ErrorCodeConflict, "clarification already exists or child already has a pending question")
		}
		return sqlite.Classify(fmt.Errorf("insert staff clarification: %w", err))
	}
	return nil
}

func (s *SQLiteStore) GetByToken(ctx context.Context, tokenID string) (ClarificationRecord, bool, error) {
	if s == nil || s.db == nil {
		return ClarificationRecord{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, selectClarificationColumns+` WHERE token_id = ?`, strings.TrimSpace(tokenID))
	rec, err := scanClarification(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ClarificationRecord{}, false, nil
		}
		return ClarificationRecord{}, false, sqlite.Classify(fmt.Errorf("get staff clarification: %w", err))
	}
	return rec, true, nil
}

func (s *SQLiteStore) GetByClarificationID(ctx context.Context, clarificationID string) (ClarificationRecord, bool, error) {
	if s == nil || s.db == nil {
		return ClarificationRecord{}, false, errNilArgument("db")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, selectClarificationColumns+` WHERE clarification_id = ?`, strings.TrimSpace(clarificationID))
	rec, err := scanClarification(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ClarificationRecord{}, false, nil
		}
		return ClarificationRecord{}, false, sqlite.Classify(fmt.Errorf("get staff clarification by id: %w", err))
	}
	return rec, true, nil
}

func (s *SQLiteStore) CountForChild(ctx context.Context, childID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	var count int
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT COUNT(*) FROM staff_clarification WHERE child_id = ?`,
		strings.TrimSpace(childID),
	).Scan(&count); err != nil {
		return 0, sqlite.Classify(fmt.Errorf("count child clarifications: %w", err))
	}
	return count, nil
}

func (s *SQLiteStore) ListPendingByParent(ctx context.Context, parentSessionID string, limit int) ([]ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit must be positive")
	}
	query := selectClarificationColumns + ` WHERE state = 'pending'`
	args := []any{}
	if trimmed := strings.TrimSpace(parentSessionID); trimmed != "" {
		query += ` AND parent_session_id = ?`
		args = append(args, trimmed)
	}
	query += ` ORDER BY created_at ASC, token_id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list pending staff clarifications: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []ClarificationRecord
	for rows.Next() {
		rec, scanErr := scanClarification(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff clarification: %w", scanErr))
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate pending staff clarifications: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListAllPendingClarifications(ctx context.Context) ([]ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectClarificationColumns+` WHERE state = 'pending' ORDER BY created_at ASC, token_id ASC`,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list all pending staff clarifications: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []ClarificationRecord
	for rows.Next() {
		rec, scanErr := scanClarification(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff clarification: %w", scanErr))
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate all pending staff clarifications: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListSettledClarificationsSince(ctx context.Context, since time.Time) ([]ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectClarificationColumns+` WHERE state IN ('answered', 'expired', 'cancelled') AND COALESCE(resolved_at, created_at) >= ? ORDER BY COALESCE(resolved_at, created_at) DESC, token_id ASC`,
		sqlite.FormatTime(since.UTC()),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list settled staff clarifications: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []ClarificationRecord
	for rows.Next() {
		rec, scanErr := scanClarification(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan settled staff clarification: %w", scanErr))
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate settled staff clarifications: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListPendingByChildIDs(ctx context.Context, childIDs []string) ([]ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if len(childIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(childIDs))
	args := make([]any, len(childIDs))
	for i, id := range childIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := selectClarificationColumns + ` WHERE state = 'pending' AND child_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY created_at ASC, token_id ASC`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list pending clarifications by child ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []ClarificationRecord
	for rows.Next() {
		rec, scanErr := scanClarification(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff clarification: %w", scanErr))
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate pending clarifications by child ids: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) MarkAnswered(ctx context.Context, tokenID, answer, answeredBy string, now time.Time) (ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return ClarificationRecord{}, errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE staff_clarification
		 SET state = 'answered', answer = ?, answered_by = ?, resolved_at = ?, wakeup_delivered_at = COALESCE(wakeup_delivered_at, ?)
		 WHERE token_id = ? AND state = 'pending'`,
		answer, answeredBy, nowText, nowText, strings.TrimSpace(tokenID),
	)
	if err != nil {
		return ClarificationRecord{}, sqlite.Classify(fmt.Errorf("mark staff clarification answered: %w", err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return ClarificationRecord{}, sqlite.Classify(fmt.Errorf("mark staff clarification answered rows: %w", err))
	}
	if affected == 0 {
		existing, found, getErr := s.GetByToken(ctx, tokenID)
		if getErr != nil {
			return ClarificationRecord{}, getErr
		}
		if !found {
			return ClarificationRecord{}, Errorf(ErrorCodeNotFound, "clarification %q not found", tokenID)
		}
		return ClarificationRecord{}, Errorf(ErrorCodeConflict, "clarification %q is already %s", tokenID, existing.State)
	}
	rec, found, err := s.GetByToken(ctx, tokenID)
	if err != nil {
		return ClarificationRecord{}, err
	}
	if !found {
		return ClarificationRecord{}, Errorf(ErrorCodeNotFound, "clarification %q not found", tokenID)
	}
	return rec, nil
}

func (s *SQLiteStore) MarkExpired(ctx context.Context, tokenID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE staff_clarification SET state = 'expired', resolved_at = ? WHERE token_id = ? AND state = 'pending'`,
		sqlite.FormatTime(now.UTC()), strings.TrimSpace(tokenID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("expire staff clarification: %w", err))
	}
	return nil
}

func (s *SQLiteStore) MarkCancelled(ctx context.Context, tokenID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE staff_clarification SET state = 'cancelled', resolved_at = ? WHERE token_id = ? AND state = 'pending'`,
		nowText, strings.TrimSpace(tokenID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("cancel staff clarification: %w", err))
	}
	return nil
}

func (s *SQLiteStore) CancelByChild(ctx context.Context, childID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	nowText := sqlite.FormatTime(now.UTC())
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE staff_clarification SET state = 'cancelled', resolved_at = ? WHERE child_id = ? AND state = 'pending'`,
		nowText, strings.TrimSpace(childID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("cancel staff clarifications by child: %w", err))
	}
	return nil
}

func (s *SQLiteStore) CancelByParentTurn(ctx context.Context, parentSessionID, parentTurnID string, now time.Time) ([]ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		selectClarificationColumns+` WHERE parent_session_id = ? AND parent_turn_id = ? AND state = 'pending' ORDER BY created_at ASC, token_id ASC`,
		strings.TrimSpace(parentSessionID), strings.TrimSpace(parentTurnID),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list pending clarifications for turn cancel: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var pending []ClarificationRecord
	for rows.Next() {
		rec, scanErr := scanClarification(rows)
		if scanErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan staff clarification: %w", scanErr))
		}
		pending = append(pending, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate pending clarifications for turn cancel: %w", err))
	}
	if len(pending) == 0 {
		return nil, nil
	}
	nowText := sqlite.FormatTime(now.UTC())
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE staff_clarification SET state = 'cancelled', resolved_at = ? WHERE parent_session_id = ? AND parent_turn_id = ? AND state = 'pending'`,
		nowText, strings.TrimSpace(parentSessionID), strings.TrimSpace(parentTurnID),
	); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("cancel clarifications for turn: %w", err))
	}
	return pending, nil
}

func (s *SQLiteStore) ExpireOverdue(ctx context.Context, now time.Time, limit int) ([]ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit must be positive")
	}
	nowText := sqlite.FormatTime(now.UTC())
	var expired []ClarificationRecord
	err := s.RunInTx(ctx, func(txCtx context.Context) error {
		rows, qErr := sqlite.Conn(txCtx, s.db).QueryContext(txCtx,
			selectClarificationColumns+` WHERE state = 'pending' AND expires_at <= ? ORDER BY expires_at ASC, token_id ASC LIMIT ?`,
			nowText, limit,
		)
		if qErr != nil {
			return sqlite.Classify(fmt.Errorf("select overdue staff clarifications: %w", qErr))
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			rec, scanErr := scanClarification(rows)
			if scanErr != nil {
				return sqlite.Classify(fmt.Errorf("scan overdue staff clarification: %w", scanErr))
			}
			expired = append(expired, rec)
		}
		if err := rows.Err(); err != nil {
			return sqlite.Classify(fmt.Errorf("iterate overdue staff clarifications: %w", err))
		}
		for i := range expired {
			if _, execErr := sqlite.Conn(txCtx, s.db).ExecContext(txCtx,
				`UPDATE staff_clarification SET state = 'expired', resolved_at = ? WHERE token_id = ? AND state = 'pending'`,
				nowText, expired[i].TokenID,
			); execErr != nil {
				return sqlite.Classify(fmt.Errorf("expire staff clarification: %w", execErr))
			}
			expired[i].State = ClarificationStateExpired
			expired[i].ResolvedAt = now.UTC()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return expired, nil
}

func (s *SQLiteStore) ClaimPendingWakeups(ctx context.Context, now time.Time, lease time.Duration, maxAttempts, limit int, excludeChildIDs ...string) ([]ClarificationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	if limit <= 0 || maxAttempts <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit and maxAttempts must be positive")
	}
	nowUTC := now.UTC()
	nowText := sqlite.FormatTime(nowUTC)
	leaseCutoff := sqlite.FormatTime(nowUTC.Add(-lease))
	excluded := make(map[string]struct{}, len(excludeChildIDs))
	for _, id := range excludeChildIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			excluded[trimmed] = struct{}{}
		}
	}
	var claimed []ClarificationRecord
	err := s.RunInTx(ctx, func(txCtx context.Context) error {
		rows, qErr := sqlite.Conn(txCtx, s.db).QueryContext(txCtx,
			selectClarificationColumns+`
			WHERE state = 'pending'
			  AND owner_only = 0
			  AND wakeup_delivered_at IS NULL
			  AND wakeup_attempts < ?
			  AND expires_at > ?
			  AND (wakeup_claimed_at IS NULL OR wakeup_claimed_at <= ?)
			ORDER BY created_at ASC, token_id ASC
			LIMIT ?`,
			maxAttempts, nowText, leaseCutoff, limit+len(excluded),
		)
		if qErr != nil {
			return sqlite.Classify(fmt.Errorf("select pending staff wakeups: %w", qErr))
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			rec, scanErr := scanClarification(rows)
			if scanErr != nil {
				return sqlite.Classify(fmt.Errorf("scan staff wakeup: %w", scanErr))
			}
			if _, skip := excluded[rec.ChildID]; skip {
				continue
			}
			claimed = append(claimed, rec)
			if len(claimed) >= limit {
				break
			}
		}
		if err := rows.Err(); err != nil {
			return sqlite.Classify(fmt.Errorf("iterate staff wakeups: %w", err))
		}
		for i := range claimed {
			if _, execErr := sqlite.Conn(txCtx, s.db).ExecContext(txCtx,
				`UPDATE staff_clarification
				 SET wakeup_attempts = wakeup_attempts + 1, wakeup_claimed_at = ?
				 WHERE token_id = ? AND state = 'pending' AND wakeup_delivered_at IS NULL`,
				nowText, claimed[i].TokenID,
			); execErr != nil {
				return sqlite.Classify(fmt.Errorf("claim staff wakeup: %w", execErr))
			}
			claimed[i].WakeupAttempts++
			claimed[i].WakeupClaimedAt = nowUTC
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *SQLiteStore) MarkWakeupDeliveredIfPending(ctx context.Context, tokenID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE staff_clarification SET wakeup_delivered_at = COALESCE(wakeup_delivered_at, ?) WHERE token_id = ? AND state = 'pending'`,
		sqlite.FormatTime(now.UTC()), strings.TrimSpace(tokenID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark staff wakeup delivered: %w", err))
	}
	return nil
}

func (s *SQLiteStore) Prune(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	if limit <= 0 {
		return 0, Errorf(ErrorCodeInvalidArgument, "limit must be positive")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM staff_clarification
		 WHERE token_id IN (
			SELECT token_id FROM staff_clarification
			WHERE state IN ('answered', 'expired', 'cancelled') AND resolved_at <= ?
			ORDER BY resolved_at ASC, token_id ASC
			LIMIT ?
		 )`,
		sqlite.FormatTime(cutoff.UTC()), limit,
	)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("prune staff clarifications: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("prune staff clarifications rows: %w", err))
	}
	return n, nil
}
