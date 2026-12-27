package goals

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals store requires a database")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func newID(prefix string) (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("goals: generate id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(buf), nil
}

func storageErr(detail string, err error) error {
	if err == nil {
		return nil
	}
	return wrapError(ErrorCodeStorageFailed, detail, sqlite.Classify(err))
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return formatTime(t)
}

func parseRequiredTime(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, raw)
}

func parseOptionalTime(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func encodeStringSlice(items []string) (string, error) {
	if items == nil {
		items = []string{}
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeStringSlice(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return []string{}, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

const goalSelectCols = `id, owner_id, agent_id, title, intent, status,
	constraints_json, resource_keys_json, required_dependencies_json,
	budget_micros, deadline_at, lead_time_seconds,
	active_envelope_id, active_plan_revision,
	origin_session_id, reply_channel, reply_account, reply_channel_id, reply_thread_id,
	tainted_external, pause_reason, summary,
	deadline_risk_alerted_at, conflict_alerted_digest,
	created_at, updated_at, completed_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanGoal(scanner rowScanner) (*Goal, error) {
	var (
		g               Goal
		constraintsRaw  string
		resourceKeysRaw string
		requiredDepsRaw string
		deadlineRaw     string
		taintedInt      int
		deadlineRiskRaw string
		createdRaw      string
		updatedRaw      string
		completedRaw    string
	)
	if err := scanner.Scan(
		&g.ID, &g.OwnerID, &g.AgentID, &g.Title, &g.Intent, &g.Status,
		&constraintsRaw, &resourceKeysRaw, &requiredDepsRaw,
		&g.BudgetMicros, &deadlineRaw, &g.LeadTimeSeconds,
		&g.ActiveEnvelopeID, &g.ActivePlanRevision,
		&g.OriginSessionID, &g.Reply.Channel, &g.Reply.Account, &g.Reply.ChannelID, &g.Reply.ThreadID,
		&taintedInt, &g.PauseReason, &g.Summary,
		&deadlineRiskRaw, &g.ConflictAlertedDigest,
		&createdRaw, &updatedRaw, &completedRaw,
	); err != nil {
		return nil, err
	}
	g.TaintedExternal = taintedInt != 0
	var err error
	if g.Constraints, err = decodeStringSlice(constraintsRaw); err != nil {
		return nil, fmt.Errorf("goals: decode constraints: %w", err)
	}
	if g.ResourceKeys, err = decodeStringSlice(resourceKeysRaw); err != nil {
		return nil, fmt.Errorf("goals: decode resource keys: %w", err)
	}
	if g.RequiredDependencies, err = decodeStringSlice(requiredDepsRaw); err != nil {
		return nil, fmt.Errorf("goals: decode required dependencies: %w", err)
	}
	if g.DeadlineAt, err = parseOptionalTime(deadlineRaw); err != nil {
		return nil, fmt.Errorf("goals: parse deadline_at: %w", err)
	}
	if g.DeadlineRiskAlertedAt, err = parseOptionalTime(deadlineRiskRaw); err != nil {
		return nil, fmt.Errorf("goals: parse deadline_risk_alerted_at: %w", err)
	}
	if g.CreatedAt, err = parseRequiredTime(createdRaw); err != nil {
		return nil, fmt.Errorf("goals: parse created_at: %w", err)
	}
	if g.UpdatedAt, err = parseRequiredTime(updatedRaw); err != nil {
		return nil, fmt.Errorf("goals: parse updated_at: %w", err)
	}
	if g.CompletedAt, err = parseOptionalTime(completedRaw); err != nil {
		return nil, fmt.Errorf("goals: parse completed_at: %w", err)
	}
	return &g, nil
}

func (s *SQLiteStore) CreateGoal(ctx context.Context, g *Goal) error {
	if g == nil {
		return errorf(ErrorCodeInvalidArgument, "goal must not be nil")
	}
	if g.BudgetMicros <= 0 {
		return errorf(ErrorCodeBudgetInvalid, "goal budget_micros must be positive")
	}
	constraintsRaw, err := encodeStringSlice(g.Constraints)
	if err != nil {
		return err
	}
	resourceRaw, err := encodeStringSlice(g.ResourceKeys)
	if err != nil {
		return err
	}
	depsRaw, err := encodeStringSlice(g.RequiredDependencies)
	if err != nil {
		return err
	}
	ownerID := principal.OwnerID
	g.OwnerID = ownerID
	agentID := strings.TrimSpace(g.AgentID)
	if agentID == "" {
		agentID = "main"
		g.AgentID = agentID
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO goal (
			id, owner_id, agent_id, title, intent, status,
			constraints_json, resource_keys_json, required_dependencies_json,
			budget_micros, deadline_at, lead_time_seconds,
			active_envelope_id, active_plan_revision,
			origin_session_id, reply_channel, reply_account, reply_channel_id, reply_thread_id,
			tainted_external, pause_reason, summary,
			deadline_risk_alerted_at, conflict_alerted_digest,
			created_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, ownerID, agentID, g.Title, g.Intent, g.Status,
		constraintsRaw, resourceRaw, depsRaw,
		g.BudgetMicros, formatOptionalTime(g.DeadlineAt), g.LeadTimeSeconds,
		g.ActiveEnvelopeID, g.ActivePlanRevision,
		g.OriginSessionID, g.Reply.Channel, g.Reply.Account, g.Reply.ChannelID, g.Reply.ThreadID,
		boolToInt(g.TaintedExternal), g.PauseReason, g.Summary,
		formatOptionalTime(g.DeadlineRiskAlertedAt), g.ConflictAlertedDigest,
		formatTime(g.CreatedAt), formatTime(g.UpdatedAt), formatOptionalTime(g.CompletedAt),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: insert goal: %w", err))
	}
	return nil
}

func (s *SQLiteStore) GetGoal(ctx context.Context, id string) (*Goal, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+goalSelectCols+` FROM goal WHERE id = ?`, id)
	g, err := scanGoal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeGoalNotFound, "goal %q not found", id)
	}
	if err != nil {
		return nil, storageErr("get goal", err)
	}
	return g, nil
}

func (s *SQLiteStore) ListGoals(ctx context.Context, ownerID, statusFilter string, limit int) ([]Goal, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 50
	}
	query := `SELECT ` + goalSelectCols + ` FROM goal WHERE owner_id = ?`
	args := []any{ownerID}
	if statusFilter != "" {
		query += ` AND status = ?`
		args = append(args, statusFilter)
	}
	query += ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr("list goals", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, storageErr("scan goal", err)
		}
		out = append(out, *g)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate goals", err)
	}
	return out, nil
}

func (s *SQLiteStore) ListNonTerminalGoals(ctx context.Context, ownerID string) ([]Goal, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+goalSelectCols+`
		FROM goal
		WHERE owner_id = ? AND status NOT IN (?, ?, ?, ?)
		ORDER BY updated_at DESC, id DESC`,
		ownerID, StatusCompleted, StatusExpired, StatusCancelled, StatusFailed,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("goals: list non-terminal goals: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, fmt.Errorf("goals: scan non-terminal goal: %w", err)
		}
		out = append(out, *g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("goals: iterate non-terminal goals: %w", err)
	}
	return out, nil
}

func (s *SQLiteStore) CountNonTerminalGoals(ctx context.Context, ownerID string) (int, error) {
	var n int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*) FROM goal
		WHERE owner_id = ? AND status NOT IN (?, ?, ?, ?)`,
		ownerID, StatusCompleted, StatusExpired, StatusCancelled, StatusFailed,
	).Scan(&n)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("goals: count active goals: %w", err))
	}
	return n, nil
}

func (s *SQLiteStore) UpdateGoal(ctx context.Context, g *Goal) error {
	if g == nil {
		return errorf(ErrorCodeInvalidArgument, "goal must not be nil")
	}
	if g.BudgetMicros <= 0 {
		return errorf(ErrorCodeBudgetInvalid, "goal budget_micros must be positive")
	}
	constraintsRaw, err := encodeStringSlice(g.Constraints)
	if err != nil {
		return err
	}
	resourceRaw, err := encodeStringSlice(g.ResourceKeys)
	if err != nil {
		return err
	}
	depsRaw, err := encodeStringSlice(g.RequiredDependencies)
	if err != nil {
		return err
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal SET
			title = ?, intent = ?, status = ?,
			constraints_json = ?, resource_keys_json = ?, required_dependencies_json = ?,
			budget_micros = ?, deadline_at = ?, lead_time_seconds = ?,
			active_envelope_id = ?, active_plan_revision = ?,
			tainted_external = ?, pause_reason = ?, summary = ?,
			deadline_risk_alerted_at = ?, conflict_alerted_digest = ?,
			updated_at = ?, completed_at = ?
		WHERE id = ?`,
		g.Title, g.Intent, g.Status,
		constraintsRaw, resourceRaw, depsRaw,
		g.BudgetMicros, formatOptionalTime(g.DeadlineAt), g.LeadTimeSeconds,
		g.ActiveEnvelopeID, g.ActivePlanRevision,
		boolToInt(g.TaintedExternal), g.PauseReason, g.Summary,
		formatOptionalTime(g.DeadlineRiskAlertedAt), g.ConflictAlertedDigest,
		formatTime(g.UpdatedAt), formatOptionalTime(g.CompletedAt),
		g.ID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: update goal: %w", err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("goals: update goal rows: %w", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeGoalNotFound, "goal %q not found", g.ID)
	}
	return nil
}

func (s *SQLiteStore) UpdateGoalCAS(ctx context.Context, g *Goal, expectStatus string, expectPlanRev int) error {
	if g == nil {
		return errorf(ErrorCodeInvalidArgument, "goal must not be nil")
	}
	if g.BudgetMicros <= 0 {
		return errorf(ErrorCodeBudgetInvalid, "goal budget_micros must be positive")
	}
	constraintsRaw, err := encodeStringSlice(g.Constraints)
	if err != nil {
		return err
	}
	resourceRaw, err := encodeStringSlice(g.ResourceKeys)
	if err != nil {
		return err
	}
	depsRaw, err := encodeStringSlice(g.RequiredDependencies)
	if err != nil {
		return err
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal SET
			title = ?, intent = ?, status = ?,
			constraints_json = ?, resource_keys_json = ?, required_dependencies_json = ?,
			budget_micros = ?, deadline_at = ?, lead_time_seconds = ?,
			active_envelope_id = ?, active_plan_revision = ?,
			tainted_external = ?, pause_reason = ?, summary = ?,
			deadline_risk_alerted_at = ?, conflict_alerted_digest = ?,
			updated_at = ?, completed_at = ?
		WHERE id = ? AND status = ? AND active_plan_revision = ?`,
		g.Title, g.Intent, g.Status,
		constraintsRaw, resourceRaw, depsRaw,
		g.BudgetMicros, formatOptionalTime(g.DeadlineAt), g.LeadTimeSeconds,
		g.ActiveEnvelopeID, g.ActivePlanRevision,
		boolToInt(g.TaintedExternal), g.PauseReason, g.Summary,
		formatOptionalTime(g.DeadlineRiskAlertedAt), g.ConflictAlertedDigest,
		formatTime(g.UpdatedAt), formatOptionalTime(g.CompletedAt),
		g.ID, expectStatus, expectPlanRev,
	)
	if err != nil {
		return storageErr("update goal cas", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return storageErr("update goal cas rows", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeGoalConflict, "goal %q changed concurrently", g.ID)
	}
	return nil
}

func (s *SQLiteStore) UpdateGoalStatusCAS(ctx context.Context, id, expectStatus string, expectRev int, nextStatus, pauseReason, summary string, tainted bool, now time.Time) (bool, error) {
	completedAt := ""
	if IsTerminalStatus(nextStatus) {
		completedAt = formatTime(now)
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal
		SET status = ?, pause_reason = ?, summary = CASE WHEN ? <> '' THEN ? ELSE summary END,
			tainted_external = CASE WHEN ? = 1 THEN 1 ELSE tainted_external END,
			updated_at = ?, completed_at = CASE WHEN ? <> '' THEN ? ELSE completed_at END
		WHERE id = ? AND status = ? AND active_plan_revision = ?`,
		nextStatus, pauseReason, summary, summary, boolToInt(tainted),
		formatTime(now), completedAt, completedAt,
		id, expectStatus, expectRev,
	)
	if err != nil {
		return false, storageErr("update goal status cas", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, storageErr("cas rows affected", err)
	}
	return affected == 1, nil
}

func (s *SQLiteStore) MarkDeadlineRiskAlertedCAS(ctx context.Context, id string, now time.Time) (bool, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal
		SET deadline_risk_alerted_at = ?, updated_at = ?
		WHERE id = ? AND deadline_risk_alerted_at = '' AND status NOT IN (?, ?, ?, ?)`,
		formatTime(now), formatTime(now),
		id, StatusCompleted, StatusExpired, StatusCancelled, StatusFailed,
	)
	if err != nil {
		return false, storageErr("mark deadline risk alerted", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, storageErr("mark deadline risk rows", err)
	}
	return n == 1, nil
}

func (s *SQLiteStore) UpdateConflictAlertDigestCAS(ctx context.Context, id, expectDigest, nextDigest string, now time.Time) (bool, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal
		SET conflict_alerted_digest = ?, updated_at = ?
		WHERE id = ? AND conflict_alerted_digest = ? AND status NOT IN (?, ?, ?, ?)`,
		nextDigest, formatTime(now),
		id, expectDigest, StatusCompleted, StatusExpired, StatusCancelled, StatusFailed,
	)
	if err != nil {
		return false, storageErr("update conflict alert digest", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, storageErr("update conflict alert digest rows", err)
	}
	return n == 1, nil
}

func (s *SQLiteStore) ListRecentTerminalGoals(ctx context.Context, ownerID string, since time.Time, limit int) ([]Goal, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 20
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+goalSelectCols+`
		FROM goal
		WHERE owner_id = ?
			AND status IN (?, ?, ?, ?)
			AND completed_at >= ?
		ORDER BY completed_at DESC, id DESC LIMIT ?`,
		ownerID, StatusCompleted, StatusExpired, StatusCancelled, StatusFailed, formatTime(since), limit,
	)
	if err != nil {
		return nil, storageErr("list recent terminal goals", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, storageErr("scan recent terminal goal", err)
		}
		out = append(out, *g)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate recent terminal goals", err)
	}
	return out, nil
}

func (s *SQLiteStore) MarkGoalTainted(ctx context.Context, id string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal SET tainted_external = 1, updated_at = ? WHERE id = ?`,
		formatTime(now), id,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: mark goal tainted: %w", err))
	}
	return nil
}

func (s *SQLiteStore) NextPlanRevision(ctx context.Context, goalID string) (int, error) {
	var maxRev int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) FROM goal_plan WHERE goal_id = ?`, goalID).Scan(&maxRev)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("goals: next plan revision: %w", err))
	}
	return maxRev + 1, nil
}

func (s *SQLiteStore) NextEnvelopeRevision(ctx context.Context, goalID string) (int, error) {
	var maxRev int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) FROM goal_envelope WHERE goal_id = ?`, goalID).Scan(&maxRev)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("goals: next envelope revision: %w", err))
	}
	return maxRev + 1, nil
}

func (s *SQLiteStore) SaveEnvelope(ctx context.Context, env *Envelope) error {
	if env == nil {
		return errorf(ErrorCodeInvalidArgument, "envelope must not be nil")
	}
	toolsRaw, err := encodeStringSlice(env.AllowedTools)
	if err != nil {
		return err
	}
	recRaw, err := encodeStringSlice(env.AllowedRecipients)
	if err != nil {
		return err
	}
	domRaw, err := encodeStringSlice(env.AllowedDomains)
	if err != nil {
		return err
	}
	env.ApprovedBy = principal.OwnerID
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO goal_envelope (
			id, goal_id, revision, allowed_tools_json, allowed_recipients_json, allowed_domains_json,
			max_budget_micros, max_runs, max_steps_per_run, digest, approved_by, approved_at, expires_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		env.ID, env.GoalID, env.Revision, toolsRaw, recRaw, domRaw,
		env.MaxBudgetMicros, env.MaxRuns, env.MaxStepsPerRun, env.Digest,
		env.ApprovedBy, formatTime(env.ApprovedAt), formatOptionalTime(env.ExpiresAt), formatOptionalTime(env.RevokedAt),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: insert envelope: %w", err))
	}
	return nil
}

func (s *SQLiteStore) GetEnvelope(ctx context.Context, id string) (*Envelope, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errorf(ErrorCodeGoalNotFound, "envelope id is empty")
	}
	var (
		e           Envelope
		toolsRaw    string
		recRaw      string
		domRaw      string
		approvedRaw string
		expiresRaw  string
		revokedRaw  string
	)
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, goal_id, revision, allowed_tools_json, allowed_recipients_json, allowed_domains_json,
			max_budget_micros, max_runs, max_steps_per_run, digest, approved_by, approved_at, expires_at, revoked_at
		FROM goal_envelope WHERE id = ?`, id,
	).Scan(
		&e.ID, &e.GoalID, &e.Revision, &toolsRaw, &recRaw, &domRaw,
		&e.MaxBudgetMicros, &e.MaxRuns, &e.MaxStepsPerRun, &e.Digest,
		&e.ApprovedBy, &approvedRaw, &expiresRaw, &revokedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeGoalNotFound, "goal envelope %q not found", id)
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("goals: get envelope: %w", err))
	}
	if e.AllowedTools, err = decodeStringSlice(toolsRaw); err != nil {
		return nil, err
	}
	if e.AllowedRecipients, err = decodeStringSlice(recRaw); err != nil {
		return nil, err
	}
	if e.AllowedDomains, err = decodeStringSlice(domRaw); err != nil {
		return nil, err
	}
	if e.ApprovedAt, err = parseRequiredTime(approvedRaw); err != nil {
		return nil, err
	}
	if e.ExpiresAt, err = parseOptionalTime(expiresRaw); err != nil {
		return nil, err
	}
	if e.RevokedAt, err = parseOptionalTime(revokedRaw); err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *SQLiteStore) NarrowActiveEnvelopeBudget(ctx context.Context, goalID, envelopeID string, newBudgetMicros int64, now time.Time) (*Envelope, error) {
	var updated *Envelope
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE goal SET budget_micros = ?, updated_at = ? WHERE id = ?`,
			newBudgetMicros, formatTime(now), goalID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("goals: narrow goal budget: %w", err))
		}
		if envelopeID == "" {
			return nil
		}
		env, err := s.GetEnvelope(txCtx, envelopeID)
		if err != nil {
			return err
		}
		if env.MaxBudgetMicros <= newBudgetMicros {
			updated = env
			return nil
		}
		proposed := ProposedEnvelope{
			AllowedTools:      env.AllowedTools,
			AllowedRecipients: env.AllowedRecipients,
			AllowedDomains:    env.AllowedDomains,
			MaxBudgetMicros:   newBudgetMicros,
			MaxRuns:           env.MaxRuns,
			MaxStepsPerRun:    env.MaxStepsPerRun,
			ExpiresAt:         env.ExpiresAt,
		}
		digest := ComputeEnvelopeDigest(&proposed)
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE goal_envelope SET max_budget_micros = ?, digest = ? WHERE id = ? AND goal_id = ?`,
			newBudgetMicros, digest, envelopeID, goalID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("goals: narrow envelope budget: %w", err))
		}
		env.MaxBudgetMicros = newBudgetMicros
		env.Digest = digest
		updated = env
		return nil
	})
	return updated, err
}

func (s *SQLiteStore) RevokeEnvelopesForGoal(ctx context.Context, goalID string, at time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_envelope SET revoked_at = ? WHERE goal_id = ? AND revoked_at = ''`,
		formatTime(at), goalID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: revoke envelopes: %w", err))
	}
	return nil
}

const planSelectCols = `id, goal_id, revision, status, summary,
	steps_json, workflows_json, watchers_json, proposed_envelope_json,
	rendered_plan, plan_digest, expansion_reasons_json, tainted_source,
	approval_requested_at, approval_reminded_at, approved_at, created_at, updated_at`

func scanPlan(scanner rowScanner) (*Plan, error) {
	var (
		p             Plan
		stepsRaw      string
		workflowsRaw  string
		watchersRaw   string
		envRaw        string
		reasonsRaw    string
		taintedInt    int
		reqAtRaw      string
		remindedAtRaw string
		approvedAtRaw string
		createdAtRaw  string
		updatedAtRaw  string
	)
	if err := scanner.Scan(
		&p.ID, &p.GoalID, &p.Revision, &p.Status, &p.Summary,
		&stepsRaw, &workflowsRaw, &watchersRaw, &envRaw,
		&p.RenderedPlan, &p.PlanDigest, &reasonsRaw, &taintedInt,
		&reqAtRaw, &remindedAtRaw, &approvedAtRaw, &createdAtRaw, &updatedAtRaw,
	); err != nil {
		return nil, err
	}
	p.TaintedSource = taintedInt != 0
	if err := json.Unmarshal([]byte(stepsRaw), &p.Steps); err != nil {
		return nil, fmt.Errorf("goals: decode plan steps: %w", err)
	}
	if err := json.Unmarshal([]byte(workflowsRaw), &p.Workflows); err != nil {
		return nil, fmt.Errorf("goals: decode plan workflows: %w", err)
	}
	if err := json.Unmarshal([]byte(watchersRaw), &p.Watchers); err != nil {
		return nil, fmt.Errorf("goals: decode plan watchers: %w", err)
	}
	if err := json.Unmarshal([]byte(envRaw), &p.ProposedEnvelope); err != nil {
		return nil, fmt.Errorf("goals: decode proposed envelope: %w", err)
	}
	var err error
	if p.ExpansionReasons, err = decodeStringSlice(reasonsRaw); err != nil {
		return nil, err
	}
	if p.ApprovalRequestedAt, err = parseOptionalTime(reqAtRaw); err != nil {
		return nil, err
	}
	if p.ApprovalRemindedAt, err = parseOptionalTime(remindedAtRaw); err != nil {
		return nil, err
	}
	if p.ApprovedAt, err = parseOptionalTime(approvedAtRaw); err != nil {
		return nil, err
	}
	if p.CreatedAt, err = parseRequiredTime(createdAtRaw); err != nil {
		return nil, err
	}
	if p.UpdatedAt, err = parseRequiredTime(updatedAtRaw); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *SQLiteStore) CreatePlanSupersedingPending(ctx context.Context, p *Plan, now time.Time) error {
	if p == nil {
		return errorf(ErrorCodeInvalidArgument, "plan must not be nil")
	}
	steps := p.Steps
	if steps == nil {
		steps = []PlanStep{}
	}
	workflows := p.Workflows
	if workflows == nil {
		workflows = []WorkflowSpecRef{}
	}
	watchers := p.Watchers
	if watchers == nil {
		watchers = []WatcherSpec{}
	}
	stepsBytes, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	wfBytes, err := json.Marshal(workflows)
	if err != nil {
		return err
	}
	watchBytes, err := json.Marshal(watchers)
	if err != nil {
		return err
	}
	envBytes, err := json.Marshal(p.ProposedEnvelope)
	if err != nil {
		return err
	}
	reasonsRaw, err := encodeStringSlice(p.ExpansionReasons)
	if err != nil {
		return err
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		if _, err := q.ExecContext(txCtx, `
			UPDATE goal_plan SET status = ?, updated_at = ?
			WHERE goal_id = ? AND status IN (?, ?)`,
			PlanSuperseded, formatTime(now), p.GoalID, PlanDraft, PlanPendingApproval,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("goals: supersede pending plans: %w", err))
		}
		if _, err := q.ExecContext(txCtx, `
			INSERT INTO goal_plan (
				id, goal_id, revision, status, summary,
				steps_json, workflows_json, watchers_json, proposed_envelope_json,
				rendered_plan, plan_digest, expansion_reasons_json, tainted_source,
				approval_requested_at, approval_reminded_at, approved_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.GoalID, p.Revision, p.Status, p.Summary,
			string(stepsBytes), string(wfBytes), string(watchBytes), string(envBytes),
			p.RenderedPlan, p.PlanDigest, reasonsRaw, boolToInt(p.TaintedSource),
			formatOptionalTime(p.ApprovalRequestedAt), formatOptionalTime(p.ApprovalRemindedAt), formatOptionalTime(p.ApprovedAt),
			formatTime(p.CreatedAt), formatTime(p.UpdatedAt),
		); err != nil {
			return sqlite.Classify(fmt.Errorf("goals: insert plan: %w", err))
		}
		return nil
	})
}

func (s *SQLiteStore) GetPlan(ctx context.Context, goalID string, revision int) (*Plan, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+planSelectCols+` FROM goal_plan WHERE goal_id = ? AND revision = ?`,
		goalID, revision,
	)
	p, err := scanPlan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodePlanNotFound, "plan revision %d for goal %q not found", revision, goalID)
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("goals: get plan: %w", err))
	}
	return p, nil
}

func (s *SQLiteStore) LatestPlan(ctx context.Context, goalID string) (*Plan, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+planSelectCols+` FROM goal_plan WHERE goal_id = ? ORDER BY revision DESC LIMIT 1`,
		goalID,
	)
	p, err := scanPlan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, sqlite.Classify(fmt.Errorf("goals: latest plan: %w", err))
	}
	return p, true, nil
}

func (s *SQLiteStore) PendingApprovalPlan(ctx context.Context, goalID string) (*Plan, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+planSelectCols+` FROM goal_plan
		WHERE goal_id = ? AND status = ?
		ORDER BY revision DESC LIMIT 1`,
		goalID, PlanPendingApproval,
	)
	p, err := scanPlan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, sqlite.Classify(fmt.Errorf("goals: pending approval plan: %w", err))
	}
	return p, true, nil
}

func (s *SQLiteStore) ListPlansAwaitingReminder(ctx context.Context, cutoff time.Time) ([]Plan, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+planSelectCols+` FROM goal_plan
		WHERE status = ? AND approval_requested_at <> '' AND approval_requested_at <= ? AND approval_reminded_at = ''
		ORDER BY approval_requested_at ASC, id ASC`,
		PlanPendingApproval, formatTime(cutoff),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("goals: list plans awaiting reminder: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Plan
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) MarkPlanRemindedCAS(ctx context.Context, planID string, at time.Time) (bool, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_plan SET approval_reminded_at = ?, updated_at = ?
		WHERE id = ? AND status = ? AND approval_reminded_at = ''`,
		formatTime(at), formatTime(at), planID, PlanPendingApproval,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("goals: mark plan reminded: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *SQLiteStore) ActivatePlan(ctx context.Context, goalID string, revision int, approvedAt time.Time) error {
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		res, err := q.ExecContext(txCtx, `
			UPDATE goal_plan SET status = ?, approved_at = ?, updated_at = ?
			WHERE goal_id = ? AND revision = ? AND status = ?`,
			PlanActive, formatTime(approvedAt), formatTime(approvedAt), goalID, revision, PlanPendingApproval,
		)
		if err != nil {
			return storageErr("activate plan", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return storageErr("activate plan rows", err)
		}
		if n == 0 {
			return errorf(ErrorCodeGoalConflict, "plan revision %d for goal %q is no longer pending approval", revision, goalID)
		}
		if _, err := q.ExecContext(txCtx, `
			UPDATE goal_plan SET status = ?, updated_at = ?
			WHERE goal_id = ? AND revision <> ? AND status IN (?, ?, ?)`,
			PlanSuperseded, formatTime(approvedAt), goalID, revision, PlanPendingApproval, PlanApproved, PlanActive,
		); err != nil {
			return storageErr("supersede previous active plan", err)
		}
		return nil
	})
}

func (s *SQLiteStore) CancelOpenPlans(ctx context.Context, goalID string, at time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_plan SET status = ?, updated_at = ?
		WHERE goal_id = ? AND status IN (?, ?, ?, ?)`,
		PlanCancelled, formatTime(at), goalID, PlanDraft, PlanPendingApproval, PlanApproved, PlanActive,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: cancel open plans: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpsertGoalRun(ctx context.Context, r *GoalRun) error {
	if r == nil {
		return errorf(ErrorCodeInvalidArgument, "goal run must not be nil")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO goal_run (
			id, goal_id, plan_revision, slot_name, durable_key,
			workflow_run_id, workflow_def_id, status, error_code, result_summary, tainted,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(durable_key) DO UPDATE SET
			workflow_run_id = CASE WHEN excluded.workflow_run_id <> '' THEN excluded.workflow_run_id ELSE goal_run.workflow_run_id END,
			workflow_def_id = CASE WHEN excluded.workflow_def_id <> '' THEN excluded.workflow_def_id ELSE goal_run.workflow_def_id END,
			status = excluded.status,
			error_code = excluded.error_code,
			result_summary = CASE WHEN excluded.result_summary <> '' THEN excluded.result_summary ELSE goal_run.result_summary END,
			tainted = CASE WHEN excluded.tainted = 1 THEN 1 ELSE goal_run.tainted END,
			updated_at = excluded.updated_at`,
		r.ID, r.GoalID, r.PlanRevision, r.SlotName, r.DurableKey,
		r.WorkflowRunID, r.WorkflowDefID, r.Status, r.ErrorCode, r.ResultSummary, boolToInt(r.Tainted),
		formatTime(r.CreatedAt), formatTime(r.UpdatedAt),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: upsert goal run: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ListGoalRuns(ctx context.Context, goalID string) ([]GoalRun, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, goal_id, plan_revision, slot_name, durable_key,
			workflow_run_id, workflow_def_id, status, error_code, result_summary, tainted,
			created_at, updated_at
		FROM goal_run WHERE goal_id = ?
		ORDER BY plan_revision ASC, slot_name ASC`, goalID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("goals: list goal runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GoalRun
	for rows.Next() {
		var (
			r          GoalRun
			taintedInt int
			createdRaw string
			updatedRaw string
		)
		if err := rows.Scan(
			&r.ID, &r.GoalID, &r.PlanRevision, &r.SlotName, &r.DurableKey,
			&r.WorkflowRunID, &r.WorkflowDefID, &r.Status, &r.ErrorCode, &r.ResultSummary, &taintedInt,
			&createdRaw, &updatedRaw,
		); err != nil {
			return nil, err
		}
		r.Tainted = taintedInt != 0
		if r.CreatedAt, err = parseRequiredTime(createdRaw); err != nil {
			return nil, err
		}
		if r.UpdatedAt, err = parseRequiredTime(updatedRaw); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetGoalRunByWorkflowRunID(ctx context.Context, workflowRunID string) (*GoalRun, bool, error) {
	var (
		r          GoalRun
		taintedInt int
		createdRaw string
		updatedRaw string
	)
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, goal_id, plan_revision, slot_name, durable_key,
			workflow_run_id, workflow_def_id, status, error_code, result_summary, tainted,
			created_at, updated_at
		FROM goal_run WHERE workflow_run_id = ?`, workflowRunID,
	).Scan(
		&r.ID, &r.GoalID, &r.PlanRevision, &r.SlotName, &r.DurableKey,
		&r.WorkflowRunID, &r.WorkflowDefID, &r.Status, &r.ErrorCode, &r.ResultSummary, &taintedInt,
		&createdRaw, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, sqlite.Classify(fmt.Errorf("goals: get goal run by workflow run: %w", err))
	}
	r.Tainted = taintedInt != 0
	if r.CreatedAt, err = parseRequiredTime(createdRaw); err != nil {
		return nil, false, err
	}
	if r.UpdatedAt, err = parseRequiredTime(updatedRaw); err != nil {
		return nil, false, err
	}
	return &r, true, nil
}

func (s *SQLiteStore) UpdateGoalRunStatus(ctx context.Context, runID, status, errorCode, summary string, tainted bool, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_run
		SET status = ?, error_code = ?, result_summary = CASE WHEN ? <> '' THEN ? ELSE result_summary END,
			tainted = CASE WHEN ? = 1 THEN 1 ELSE tainted END,
			updated_at = ?
		WHERE id = ?`,
		status, errorCode, summary, summary, boolToInt(tainted), formatTime(now), runID,
	)
	if err != nil {
		return storageErr("update goal run status", err)
	}
	return nil
}

func (s *SQLiteStore) ListOpenRunsForTerminalGoals(ctx context.Context) ([]GoalRun, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT r.id, r.goal_id, r.plan_revision, r.slot_name, r.durable_key,
			r.workflow_run_id, r.workflow_def_id, r.status, r.error_code, r.result_summary, r.tainted,
			r.created_at, r.updated_at
		FROM goal_run r
		JOIN goal g ON g.id = r.goal_id
		WHERE g.status IN (?, ?, ?, ?)
			AND r.status IN (?, ?)`,
		StatusCompleted, StatusExpired, StatusCancelled, StatusFailed,
		RunPending, RunRunning,
	)
	if err != nil {
		return nil, storageErr("list orphaned terminal goal runs", err)
	}
	defer func() { _ = rows.Close() }()
	var out []GoalRun
	for rows.Next() {
		var (
			r          GoalRun
			taintedInt int
			createdRaw string
			updatedRaw string
		)
		if err := rows.Scan(
			&r.ID, &r.GoalID, &r.PlanRevision, &r.SlotName, &r.DurableKey,
			&r.WorkflowRunID, &r.WorkflowDefID, &r.Status, &r.ErrorCode, &r.ResultSummary, &taintedInt,
			&createdRaw, &updatedRaw,
		); err != nil {
			return nil, storageErr("scan orphaned terminal goal run", err)
		}
		r.Tainted = taintedInt != 0
		if r.CreatedAt, err = parseRequiredTime(createdRaw); err != nil {
			return nil, storageErr("parse orphaned run created_at", err)
		}
		if r.UpdatedAt, err = parseRequiredTime(updatedRaw); err != nil {
			return nil, storageErr("parse orphaned run updated_at", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate orphaned terminal goal runs", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpdateGoalTriggerStateByProactiveID(ctx context.Context, proactiveTriggerID, nextState string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_trigger SET state = ?, updated_at = ?
		WHERE proactive_trigger_id = ? AND state = ?`,
		nextState, formatTime(now), proactiveTriggerID, TriggerActive,
	)
	if err != nil {
		return storageErr("update goal trigger state by proactive id", err)
	}
	return nil
}

func (s *SQLiteStore) SaveGoalTrigger(ctx context.Context, tr *GoalTrigger) error {
	if tr == nil {
		return errorf(ErrorCodeInvalidArgument, "goal trigger must not be nil")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO goal_trigger (
			id, goal_id, plan_revision, watcher_key, proactive_trigger_id, state, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(proactive_trigger_id) DO UPDATE SET
			state = excluded.state,
			updated_at = excluded.updated_at`,
		tr.ID, tr.GoalID, tr.PlanRevision, tr.WatcherKey, tr.ProactiveTriggerID,
		tr.State, formatTime(tr.CreatedAt), formatTime(tr.UpdatedAt),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: save goal trigger: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ListGoalTriggers(ctx context.Context, goalID string) ([]GoalTrigger, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, goal_id, plan_revision, watcher_key, proactive_trigger_id, state, created_at, updated_at
		FROM goal_trigger WHERE goal_id = ?
		ORDER BY created_at ASC, id ASC`, goalID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("goals: list goal triggers: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []GoalTrigger
	for rows.Next() {
		var (
			tr         GoalTrigger
			createdRaw string
			updatedRaw string
		)
		if err := rows.Scan(
			&tr.ID, &tr.GoalID, &tr.PlanRevision, &tr.WatcherKey, &tr.ProactiveTriggerID,
			&tr.State, &createdRaw, &updatedRaw,
		); err != nil {
			return nil, err
		}
		if tr.CreatedAt, err = parseRequiredTime(createdRaw); err != nil {
			return nil, err
		}
		if tr.UpdatedAt, err = parseRequiredTime(updatedRaw); err != nil {
			return nil, err
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateGoalTriggersState(ctx context.Context, goalID, fromState, toState string, now time.Time) error {
	if fromState == "" {
		_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
			UPDATE goal_trigger SET state = ?, updated_at = ? WHERE goal_id = ? AND state <> ?`,
			toState, formatTime(now), goalID, toState,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("goals: update goal triggers state: %w", err))
		}
		return nil
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_trigger SET state = ?, updated_at = ? WHERE goal_id = ? AND state = ?`,
		toState, formatTime(now), goalID, fromState,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: update goal triggers state: %w", err))
	}
	return nil
}

func (s *SQLiteStore) RecordEvent(ctx context.Context, ev *GoalEvent) error {
	if ev == nil {
		return errorf(ErrorCodeInvalidArgument, "goal event must not be nil")
	}
	if ev.ID == "" {
		id, err := newID("gev")
		if err != nil {
			return err
		}
		ev.ID = id
	}
	detail := string(ev.DetailJSON)
	if strings.TrimSpace(detail) == "" {
		detail = "{}"
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO goal_event (id, goal_id, kind, summary, detail_json, tainted, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.GoalID, ev.Kind, ev.Summary, detail, boolToInt(ev.Tainted), formatTime(ev.CreatedAt),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("goals: record event: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ListEvents(ctx context.Context, goalID string, limit int) ([]GoalEvent, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 20
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, goal_id, kind, summary, detail_json, tainted, created_at
		FROM goal_event WHERE goal_id = ?
		ORDER BY created_at DESC, id DESC LIMIT ?`, goalID, limit,
	)
	if err != nil {
		return nil, storageErr("list events", err)
	}
	defer func() { _ = rows.Close() }()
	var out []GoalEvent
	for rows.Next() {
		var (
			ev         GoalEvent
			detailRaw  string
			taintedInt int
			createdRaw string
		)
		if err := rows.Scan(&ev.ID, &ev.GoalID, &ev.Kind, &ev.Summary, &detailRaw, &taintedInt, &createdRaw); err != nil {
			return nil, storageErr("scan event", err)
		}
		ev.DetailJSON = json.RawMessage(detailRaw)
		ev.Tainted = taintedInt != 0
		if ev.CreatedAt, err = parseRequiredTime(createdRaw); err != nil {
			return nil, storageErr("parse event timestamp", err)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate events", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpdatePlanSteps(ctx context.Context, goalID string, revision int, steps []PlanStep, now time.Time) error {
	if steps == nil {
		steps = []PlanStep{}
	}
	encoded, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_plan SET steps_json = ?, updated_at = ?
		WHERE goal_id = ? AND revision = ?`,
		string(encoded), formatTime(now), goalID, revision,
	)
	if err != nil {
		return storageErr("update plan steps", err)
	}
	return nil
}

func (s *SQLiteStore) UpdatePlanWatchersWhen(ctx context.Context, goalID string, revision int, canonicalWhen string, now time.Time) error {
	plan, err := s.GetPlan(ctx, goalID, revision)
	if err != nil {
		return err
	}
	for i := range plan.Watchers {
		plan.Watchers[i].When = json.RawMessage(canonicalWhen)
		plan.Watchers[i].ScheduleExpr = ""
	}
	encoded, err := json.Marshal(plan.Watchers)
	if err != nil {
		return err
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_plan SET watchers_json = ?, updated_at = ?
		WHERE goal_id = ? AND revision = ?`,
		string(encoded), formatTime(now), goalID, revision,
	)
	if err != nil {
		return storageErr("update plan watchers when", err)
	}
	return nil
}

func scanQuestion(scanner rowScanner) (*GoalQuestion, error) {
	var (
		q          GoalQuestion
		payloadRaw string
		answer     sql.NullString
		answeredAt sql.NullString
		createdAt  string
	)
	if err := scanner.Scan(
		&q.ID, &q.GoalID, &q.StepID, &payloadRaw, &q.State, &answer, &answeredAt, &createdAt,
	); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(payloadRaw), &q.Payload); err != nil {
		return nil, fmt.Errorf("goals: decode question payload: %w", err)
	}
	if answer.Valid {
		q.Answer = answer.String
	}
	var err error
	if answeredAt.Valid && strings.TrimSpace(answeredAt.String) != "" {
		if q.AnsweredAt, err = parseOptionalTime(answeredAt.String); err != nil {
			return nil, fmt.Errorf("goals: parse question answered_at: %w", err)
		}
	}
	if q.CreatedAt, err = parseRequiredTime(createdAt); err != nil {
		return nil, fmt.Errorf("goals: parse question created_at: %w", err)
	}
	return &q, nil
}

func (s *SQLiteStore) CreateQuestion(ctx context.Context, q *GoalQuestion) error {
	if q == nil {
		return errorf(ErrorCodeInvalidArgument, "question must not be nil")
	}
	if q.ID == "" {
		id, err := newID("gq")
		if err != nil {
			return err
		}
		q.ID = id
	}
	if q.State == "" {
		q.State = QuestionOpen
	}
	payloadRaw, err := json.Marshal(q.Payload)
	if err != nil {
		return err
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO goal_question (id, goal_id, step_id, question_json, state, answer, answered_at, created_at)
		VALUES (?, ?, ?, ?, ?, NULL, NULL, ?)`,
		q.ID, q.GoalID, q.StepID, string(payloadRaw), q.State, formatTime(q.CreatedAt),
	)
	if err != nil {
		return storageErr("create goal question", err)
	}
	return nil
}

func (s *SQLiteStore) GetOpenQuestion(ctx context.Context, goalID string) (*GoalQuestion, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, goal_id, step_id, question_json, state, answer, answered_at, created_at
		FROM goal_question
		WHERE goal_id = ? AND state = ?
		ORDER BY created_at DESC LIMIT 1`,
		goalID, QuestionOpen,
	)
	q, err := scanQuestion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, storageErr("get open goal question", err)
	}
	return q, true, nil
}

func (s *SQLiteStore) ListQuestions(ctx context.Context, goalID string) ([]GoalQuestion, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, goal_id, step_id, question_json, state, answer, answered_at, created_at
		FROM goal_question
		WHERE goal_id = ?
		ORDER BY created_at DESC, id DESC`,
		goalID,
	)
	if err != nil {
		return nil, storageErr("list goal questions", err)
	}
	defer func() { _ = rows.Close() }()
	var out []GoalQuestion
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, storageErr("scan goal question", err)
		}
		out = append(out, *q)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate goal questions", err)
	}
	return out, nil
}

func (s *SQLiteStore) ListAllOpenQuestions(ctx context.Context, ownerID string) ([]GoalQuestion, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT q.id, q.goal_id, q.step_id, q.question_json, q.state, q.answer, q.answered_at, q.created_at
		FROM goal_question q
		JOIN goal g ON g.id = q.goal_id
		WHERE g.owner_id = ?
			AND g.status IN (?, ?, ?)
			AND q.state = ?
		ORDER BY q.created_at DESC, q.id DESC`,
		ownerID, StatusActive, StatusWatching, StatusWaitingAnswer, QuestionOpen,
	)
	if err != nil {
		return nil, storageErr("list open goal questions", err)
	}
	defer func() { _ = rows.Close() }()
	var out []GoalQuestion
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, storageErr("scan open goal question", err)
		}
		out = append(out, *q)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate open goal questions", err)
	}
	return out, nil
}

func (s *SQLiteStore) AnswerQuestionCAS(ctx context.Context, goalID, questionID, answer string, answeredAt time.Time) (*GoalQuestion, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_question
		SET state = ?, answer = ?, answered_at = ?
		WHERE id = ? AND goal_id = ? AND state = ?`,
		QuestionAnswered, answer, formatTime(answeredAt), questionID, goalID, QuestionOpen,
	)
	if err != nil {
		return nil, storageErr("answer goal question", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, storageErr("answer goal question rows", err)
	}
	if affected == 0 {
		var existingState string
		err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
			SELECT state FROM goal_question WHERE id = ? AND goal_id = ?`,
			questionID, goalID,
		).Scan(&existingState)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorf(ErrorCodeQuestionNotFound, "goal question %q not found", questionID)
		}
		if err != nil {
			return nil, storageErr("check goal question state", err)
		}
		return nil, errorf(ErrorCodeQuestionAnswered, "goal question %q is already %s", questionID, existingState)
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, goal_id, step_id, question_json, state, answer, answered_at, created_at
		FROM goal_question WHERE id = ? AND goal_id = ?`,
		questionID, goalID,
	)
	q, err := scanQuestion(row)
	if err != nil {
		return nil, storageErr("read answered goal question", err)
	}
	return q, nil
}

func (s *SQLiteStore) CloseOpenQuestions(ctx context.Context, goalID string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE goal_question SET state = ? WHERE goal_id = ? AND state = ?`,
		QuestionClosed, goalID, QuestionOpen,
	)
	if err != nil {
		return storageErr("close open goal questions", err)
	}
	return nil
}
