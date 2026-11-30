package capability

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const timeFormat = "2006-01-02T15:04:05.000000000Z"

type EvalCase struct {
	ID              string `json:"id"`
	Slug            string `json:"slug"`
	Title           string `json:"title"`
	CapabilityGroup string `json:"capability_group"`
	AgentID         string `json:"agent_id"`
	LimitationID    string `json:"limitation_id"`
	Kind            string `json:"kind"`
	Status          string `json:"status"`
	Origin          string `json:"origin"`
	SpecJSON        string `json:"spec"`
	ContentDigest   string `json:"content_digest"`
	Tainted         bool   `json:"tainted"`
	TaintSource     string `json:"taint_source"`
	RetiredReason   string `json:"retired_reason"`
	Version         int    `json:"version"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	ActivatedAt     string `json:"activated_at,omitempty"`
	RetiredAt       string `json:"retired_at,omitempty"`
}

type CaseResult struct {
	RunID       string  `json:"run_id"`
	CaseID      string  `json:"case_id"`
	CaseDigest  string  `json:"case_digest"`
	Passed      bool    `json:"passed"`
	Score       float64 `json:"score"`
	FailureCode string  `json:"failure_code"`
	CostMicros  int64   `json:"cost_micros"`
	DurationMS  int64   `json:"duration_ms"`
}

type EvalCaseDetail struct {
	EvalCase
	RecentResults []CaseResult `json:"recent_results"`
}

type CreateActiveInput struct {
	Slug            string
	Title           string
	CapabilityGroup string
	AgentID         string
	LimitationID    string
	Kind            string
	CanonicalSpec   string
	ContentDigest   string
	Surface         string
}

type ProposeInput struct {
	Slug                  string
	Title                 string
	CapabilityGroup       string
	AgentID               string
	LimitationID          string
	Kind                  string
	Origin                string
	Surface               string
	CanonicalSpec         string
	ContentDigest         string
	Tainted               bool
	TaintSource           string
	SessionID             string
	IdempotencyKey        string
	MaxPerHour            int
	MaxPerSessionPerHour  int
	EnforceAgentRateLimit bool
}

type ActivateInput struct {
	ID      string
	Surface string
}

type ActivateResult struct {
	ID             string `json:"id"`
	Slug           string `json:"slug"`
	Status         string `json:"status"`
	ContentDigest  string `json:"content_digest"`
	TaintedCleared bool   `json:"tainted_cleared"`
}

type UpdateInput struct {
	ID            string
	Title         string
	CanonicalSpec string
	ContentDigest string
	Reason        string
	Surface       string
}

type UpdateResult struct {
	ID         string `json:"id"`
	Slug       string `json:"slug"`
	Version    int    `json:"version"`
	FromDigest string `json:"from_digest"`
	ToDigest   string `json:"to_digest"`
}

type RetireInput struct {
	ID      string
	Reason  string
	Surface string
}

type RetireResult struct {
	ID            string `json:"id"`
	Slug          string `json:"slug"`
	Status        string `json:"status"`
	RetiredReason string `json:"retired_reason"`
}

type ListFilter struct {
	Status          string
	CapabilityGroup string
	AgentID         string
	Kind            string
	Limit           int
}

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "capability eval store requires a database")
	}
	if now == nil {
		now = time.Now
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func (s *SQLiteStore) formatTime(t time.Time) string {
	return t.UTC().Format(timeFormat)
}

func newID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", storageErr(err, "generate capability eval id")
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed")
}

func (s *SQLiteStore) withTx(ctx context.Context, fn func(context.Context, sqlite.Querier) error) error {
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		return fn(txCtx, sqlite.Conn(txCtx, s.db))
	})
}

func (s *SQLiteStore) insertAudit(ctx context.Context, conn sqlite.Querier, caseID, action, surface, fromDigest, toDigest, reason, nowStr string) error {
	auditID, err := newID("cea_")
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `
		INSERT INTO capability_eval_case_audit (
			id, case_id, action, surface, from_digest, to_digest, reason, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		auditID, caseID, action, surface, fromDigest, toDigest, reason, nowStr)
	if err != nil {
		return storageErr(err, "insert capability eval audit row")
	}
	return nil
}

func (s *SQLiteStore) CreateActiveFromLimitation(ctx context.Context, in *CreateActiveInput) (*EvalCase, error) {
	if in == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "create active input is required")
	}
	var created *EvalCase
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		id, err := newID("cec_")
		if err != nil {
			return err
		}
		nowStr := s.formatTime(s.now().UTC())
		surface := in.Surface
		if surface == "" {
			surface = "cli"
		}
		_, err = conn.ExecContext(txCtx, `
			INSERT INTO capability_eval_case (
				id, slug, title, capability_group, agent_id, limitation_id,
				kind, status, origin, spec_json, content_digest,
				tainted, taint_source, session_id, idempotency_key,
				retired_reason, version, created_at, updated_at, activated_at, retired_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', 'owner', ?, ?, 0, '', '', '', '', 1, ?, ?, ?, NULL)`,
			id, in.Slug, in.Title, in.CapabilityGroup, in.AgentID, in.LimitationID,
			in.Kind, in.CanonicalSpec, in.ContentDigest, nowStr, nowStr, nowStr)
		if err != nil {
			if isUniqueConstraintErr(err) {
				return errorf(ErrorCodeConflict, "eval case slug %q already exists", in.Slug)
			}
			return storageErr(err, "insert active capability eval case")
		}
		if err := s.insertAudit(txCtx, conn, id, ActionActivated, surface, "", in.ContentDigest, "promoted from limitation", nowStr); err != nil {
			return err
		}
		created = &EvalCase{
			ID:              id,
			Slug:            in.Slug,
			Title:           in.Title,
			CapabilityGroup: in.CapabilityGroup,
			AgentID:         in.AgentID,
			LimitationID:    in.LimitationID,
			Kind:            in.Kind,
			Status:          StatusActive,
			Origin:          OriginOwner,
			SpecJSON:        in.CanonicalSpec,
			ContentDigest:   in.ContentDigest,
			Version:         1,
			CreatedAt:       nowStr,
			UpdatedAt:       nowStr,
			ActivatedAt:     nowStr,
		}
		return nil
	})
	return created, err
}

func (s *SQLiteStore) IsCaseRetired(ctx context.Context, caseID string) (bool, error) {
	if caseID == "" {
		return false, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	var status string
	err := conn.QueryRowContext(ctx, `SELECT status FROM capability_eval_case WHERE id = ?`, caseID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, storageErr(err, "check capability eval case status")
	}
	return status == StatusRetired, nil
}

func (s *SQLiteStore) HasProposalKey(ctx context.Context, idempotencyKey string) (bool, error) {
	if idempotencyKey == "" {
		return false, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	var found int
	err := conn.QueryRowContext(ctx, `
		SELECT 1 FROM capability_eval_case
		WHERE idempotency_key = ? LIMIT 1`, idempotencyKey).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, storageErr(err, "check eval proposal idempotency key")
	}
	return true, nil
}

func (s *SQLiteStore) CountProposalsSince(ctx context.Context, sessionID string, since time.Time) (sessionCount, globalCount int, err error) {
	conn := sqlite.Conn(ctx, s.db)
	sinceStr := s.formatTime(since)
	if err = conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM capability_eval_case
		WHERE origin = 'agent' AND created_at >= ?`, sinceStr).Scan(&globalCount); err != nil {
		return 0, 0, storageErr(err, "count global eval proposals")
	}
	if sessionID != "" {
		if err = conn.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM capability_eval_case
			WHERE origin = 'agent' AND session_id = ? AND created_at >= ?`,
			sessionID, sinceStr).Scan(&sessionCount); err != nil {
			return 0, 0, storageErr(err, "count session eval proposals")
		}
	}
	return sessionCount, globalCount, nil
}

func (s *SQLiteStore) Propose(ctx context.Context, in *ProposeInput) (evalCase *EvalCase, replayed bool, err error) {
	if in == nil {
		return nil, false, errorf(ErrorCodeInvalidArgument, "propose input is required")
	}
	err = s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		if in.IdempotencyKey != "" {
			row := conn.QueryRowContext(txCtx, selectCaseCols+` WHERE idempotency_key = ?`, in.IdempotencyKey)
			existing, scanErr := scanCase(row)
			if scanErr == nil {
				evalCase = &existing
				replayed = true
				return nil
			}
			if !errors.Is(scanErr, sql.ErrNoRows) {
				return storageErr(scanErr, "lookup eval proposal by idempotency key")
			}
		}

		now := s.now().UTC()
		if in.EnforceAgentRateLimit && in.Origin == OriginAgent {
			maxGlobal := in.MaxPerHour
			if maxGlobal <= 0 {
				maxGlobal = DefaultAgentProposalsPerHour
			}
			maxSession := in.MaxPerSessionPerHour
			if maxSession <= 0 {
				maxSession = DefaultAgentProposalsPerSessionHour
			}
			sessCount, globCount, countErr := s.CountProposalsSince(txCtx, in.SessionID, now.Add(-time.Hour))
			if countErr != nil {
				return countErr
			}
			if in.SessionID != "" && sessCount >= maxSession {
				return errorf(ErrorCodeRateLimited, "session eval proposal rate limit reached")
			}
			if globCount >= maxGlobal {
				return errorf(ErrorCodeRateLimited, "global eval proposal rate limit reached")
			}
		}

		id, err := newID("cec_")
		if err != nil {
			return err
		}
		nowStr := s.formatTime(now)
		surface := in.Surface
		if surface == "" {
			surface = "agent"
		}
		_, err = conn.ExecContext(txCtx, `
			INSERT INTO capability_eval_case (
				id, slug, title, capability_group, agent_id, limitation_id,
				kind, status, origin, spec_json, content_digest,
				tainted, taint_source, session_id, idempotency_key,
				retired_reason, version, created_at, updated_at, activated_at, retired_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, 'proposed', ?, ?, ?, ?, ?, ?, ?, '', 1, ?, ?, NULL, NULL)`,
			id, in.Slug, in.Title, in.CapabilityGroup, in.AgentID, in.LimitationID,
			in.Kind, in.Origin, in.CanonicalSpec, in.ContentDigest,
			boolToInt(in.Tainted), in.TaintSource, in.SessionID, in.IdempotencyKey,
			nowStr, nowStr)
		if err != nil {
			if isUniqueConstraintErr(err) {
				return errorf(ErrorCodeConflict, "eval case slug %q already exists", in.Slug)
			}
			return storageErr(err, "insert proposed capability eval case")
		}
		if err := s.insertAudit(txCtx, conn, id, ActionProposed, surface, "", in.ContentDigest, "", nowStr); err != nil {
			return err
		}
		evalCase = &EvalCase{
			ID:              id,
			Slug:            in.Slug,
			Title:           in.Title,
			CapabilityGroup: in.CapabilityGroup,
			AgentID:         in.AgentID,
			LimitationID:    in.LimitationID,
			Kind:            in.Kind,
			Status:          StatusProposed,
			Origin:          in.Origin,
			SpecJSON:        in.CanonicalSpec,
			ContentDigest:   in.ContentDigest,
			Tainted:         in.Tainted,
			TaintSource:     in.TaintSource,
			Version:         1,
			CreatedAt:       nowStr,
			UpdatedAt:       nowStr,
		}
		return nil
	})
	return evalCase, replayed, err
}

func (s *SQLiteStore) GetByIDOrSlug(ctx context.Context, idOrSlug string) (*EvalCase, error) {
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, selectCaseCols+` WHERE id = ? OR slug = ?`, idOrSlug, idOrSlug)
	c, err := scanCase(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "eval case %q not found", idOrSlug)
	}
	if err != nil {
		return nil, storageErr(err, "lookup capability eval case")
	}
	return &c, nil
}

func (s *SQLiteStore) Activate(ctx context.Context, in *ActivateInput) (*ActivateResult, error) {
	if in == nil || in.ID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "eval case id is required")
	}
	var out *ActivateResult
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		cur, err := s.GetByIDOrSlug(txCtx, in.ID)
		if err != nil {
			return err
		}
		if cur.Status != StatusProposed {
			return errorf(ErrorCodeInvalidState, "eval case %q is %s; only proposed cases can be activated", cur.Slug, cur.Status)
		}
		nowStr := s.formatTime(s.now().UTC())
		if _, err := conn.ExecContext(txCtx, `
			UPDATE capability_eval_case
			SET status = 'active', tainted = 0, taint_source = '', activated_at = ?, updated_at = ?
			WHERE id = ?`, nowStr, nowStr, cur.ID); err != nil {
			return storageErr(err, "activate capability eval case")
		}
		if err := s.insertAudit(txCtx, conn, cur.ID, ActionActivated, in.Surface, cur.ContentDigest, cur.ContentDigest, "", nowStr); err != nil {
			return err
		}
		out = &ActivateResult{
			ID:             cur.ID,
			Slug:           cur.Slug,
			Status:         StatusActive,
			ContentDigest:  cur.ContentDigest,
			TaintedCleared: cur.Tainted,
		}
		return nil
	})
	return out, err
}

func (s *SQLiteStore) Update(ctx context.Context, in *UpdateInput) (*UpdateResult, error) {
	if in == nil || in.ID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "eval case id is required")
	}
	var out *UpdateResult
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		cur, err := s.GetByIDOrSlug(txCtx, in.ID)
		if err != nil {
			return err
		}
		if cur.Status == StatusRetired {
			return errorf(ErrorCodeInvalidState, "eval case %q is retired and cannot be updated", cur.Slug)
		}
		title := cur.Title
		if in.Title != "" {
			title = in.Title
		}
		nextVersion := cur.Version + 1
		nowStr := s.formatTime(s.now().UTC())
		if _, err := conn.ExecContext(txCtx, `
			UPDATE capability_eval_case
			SET title = ?, spec_json = ?, content_digest = ?, version = ?, updated_at = ?
			WHERE id = ?`,
			title, in.CanonicalSpec, in.ContentDigest, nextVersion, nowStr, cur.ID); err != nil {
			return storageErr(err, "update capability eval case")
		}
		if err := s.insertAudit(txCtx, conn, cur.ID, ActionUpdated, in.Surface, cur.ContentDigest, in.ContentDigest, in.Reason, nowStr); err != nil {
			return err
		}
		out = &UpdateResult{
			ID:         cur.ID,
			Slug:       cur.Slug,
			Version:    nextVersion,
			FromDigest: cur.ContentDigest,
			ToDigest:   in.ContentDigest,
		}
		return nil
	})
	return out, err
}

func (s *SQLiteStore) Retire(ctx context.Context, in *RetireInput) (*RetireResult, error) {
	if in == nil || in.ID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "eval case id is required")
	}
	var out *RetireResult
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		cur, err := s.GetByIDOrSlug(txCtx, in.ID)
		if err != nil {
			return err
		}
		if cur.Status == StatusRetired {
			return errorf(ErrorCodeInvalidState, "eval case %q is already retired", cur.Slug)
		}
		nowStr := s.formatTime(s.now().UTC())
		if _, err := conn.ExecContext(txCtx, `
			UPDATE capability_eval_case
			SET status = 'retired', retired_reason = ?, retired_at = ?, updated_at = ?
			WHERE id = ?`,
			in.Reason, nowStr, nowStr, cur.ID); err != nil {
			return storageErr(err, "retire capability eval case")
		}
		if err := s.insertAudit(txCtx, conn, cur.ID, ActionRetired, in.Surface, cur.ContentDigest, cur.ContentDigest, in.Reason, nowStr); err != nil {
			return err
		}
		out = &RetireResult{
			ID:            cur.ID,
			Slug:          cur.Slug,
			Status:        StatusRetired,
			RetiredReason: in.Reason,
		}
		return nil
	})
	return out, err
}

func (s *SQLiteStore) List(ctx context.Context, filter *ListFilter) ([]EvalCase, error) {
	if filter == nil {
		filter = &ListFilter{}
	}
	conn := sqlite.Conn(ctx, s.db)
	query := selectCaseCols + ` WHERE 1 = 1`
	var args []any
	if filter.Status != "" && filter.Status != "all" {
		query += ` AND status = ?`
		args = append(args, filter.Status)
	}
	if filter.CapabilityGroup != "" {
		query += ` AND capability_group = ?`
		args = append(args, filter.CapabilityGroup)
	}
	if filter.AgentID != "" {
		query += ` AND agent_id = ?`
		args = append(args, filter.AgentID)
	}
	if filter.Kind != "" {
		query += ` AND kind = ?`
		args = append(args, filter.Kind)
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	query += ` ORDER BY status ASC, capability_group ASC, slug ASC LIMIT ?`
	args = append(args, limit)

	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr(err, "list capability eval cases")
	}
	defer func() { _ = rows.Close() }()

	var out []EvalCase
	for rows.Next() {
		c, err := scanCase(rows)
		if err != nil {
			return nil, storageErr(err, "scan capability eval case")
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate capability eval cases")
	}
	return out, nil
}

func (s *SQLiteStore) Show(ctx context.Context, idOrSlug string, runLimit int) (*EvalCaseDetail, error) {
	c, err := s.GetByIDOrSlug(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	detail := &EvalCaseDetail{EvalCase: *c, RecentResults: []CaseResult{}}
	if runLimit <= 0 {
		return detail, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT r.run_id, r.case_id, r.case_digest, r.passed, r.score, r.failure_code, r.cost_micros, r.duration_ms
		FROM capability_eval_case_result r
		JOIN capability_eval_run run ON run.id = r.run_id
		WHERE r.case_id = ?
		ORDER BY run.created_at DESC, r.run_id DESC
		LIMIT ?`, c.ID, runLimit)
	if err != nil {
		return nil, storageErr(err, "query capability eval case results")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var res CaseResult
		var passed int
		if err := rows.Scan(&res.RunID, &res.CaseID, &res.CaseDigest, &passed, &res.Score, &res.FailureCode, &res.CostMicros, &res.DurationMS); err != nil {
			return nil, storageErr(err, "scan capability eval case result")
		}
		res.Passed = passed == 1
		detail.RecentResults = append(detail.RecentResults, res)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate capability eval case results")
	}
	return detail, nil
}

const selectCaseCols = `
	SELECT id, slug, title, capability_group, agent_id, limitation_id,
	       kind, status, origin, spec_json, content_digest,
	       tainted, taint_source, retired_reason, version,
	       created_at, updated_at, COALESCE(activated_at, ''), COALESCE(retired_at, '')
	FROM capability_eval_case`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanCase(r rowScanner) (EvalCase, error) {
	var c EvalCase
	var tainted int
	err := r.Scan(
		&c.ID, &c.Slug, &c.Title, &c.CapabilityGroup, &c.AgentID, &c.LimitationID,
		&c.Kind, &c.Status, &c.Origin, &c.SpecJSON, &c.ContentDigest,
		&tainted, &c.TaintSource, &c.RetiredReason, &c.Version,
		&c.CreatedAt, &c.UpdatedAt, &c.ActivatedAt, &c.RetiredAt,
	)
	if err != nil {
		return EvalCase{}, err
	}
	c.Tainted = tainted == 1
	return c, nil
}
