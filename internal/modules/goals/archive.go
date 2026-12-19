package goals

import (
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ArchiveGoal struct {
	ID                       string
	OwnerID                  string
	AgentID                  string
	Title                    string
	Intent                   string
	Status                   string
	ConstraintsJSON          string
	ResourceKeysJSON         string
	RequiredDependenciesJSON string
	BudgetMicros             int64
	DeadlineAt               string
	LeadTimeSeconds          int64
	ActiveEnvelopeID         string
	ActivePlanRevision       int64
	OriginSessionID          string
	ReplyChannel             string
	ReplyAccount             string
	ReplyChannelID           string
	ReplyThreadID            string
	TaintedExternal          bool
	PauseReason              string
	Summary                  string
	DeadlineRiskAlertedAt    string
	ConflictAlertedDigest    string
	CreatedAt                string
	UpdatedAt                string
	CompletedAt              string
}

type ArchiveGoalEnvelope struct {
	ID                    string
	GoalID                string
	Revision              int64
	AllowedToolsJSON      string
	AllowedRecipientsJSON string
	AllowedDomainsJSON    string
	MaxBudgetMicros       int64
	MaxRuns               int64
	MaxStepsPerRun        int64
	Digest                string
	ApprovedBy            string
	ApprovedAt            string
	ExpiresAt             string
	RevokedAt             string
}

type ArchiveGoalPlan struct {
	ID                   string
	GoalID               string
	Revision             int64
	Status               string
	Summary              string
	StepsJSON            string
	WorkflowsJSON        string
	WatchersJSON         string
	ProposedEnvelopeJSON string
	RenderedPlan         string
	PlanDigest           string
	ExpansionReasonsJSON string
	TaintedSource        bool
	ApprovalRequestedAt  string
	ApprovalRemindedAt   string
	ApprovedAt           string
	CreatedAt            string
	UpdatedAt            string
}

func (s *SQLiteStore) ListOwnerGoalsForArchive(ctx context.Context, ownerID string) ([]ArchiveGoal, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "goals store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, agent_id, title, intent, status,
		       constraints_json, resource_keys_json, required_dependencies_json,
		       budget_micros, deadline_at, lead_time_seconds,
		       active_envelope_id, active_plan_revision, origin_session_id,
		       reply_channel, reply_account, reply_channel_id, reply_thread_id,
		       tainted_external, pause_reason, summary,
		       deadline_risk_alerted_at, conflict_alerted_digest,
		       created_at, updated_at, completed_at
		FROM goal
		WHERE owner_id = ?
		ORDER BY created_at ASC, id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveGoal, 0)
	for rows.Next() {
		var rec ArchiveGoal
		var tainted int64
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.AgentID, &rec.Title, &rec.Intent, &rec.Status,
			&rec.ConstraintsJSON, &rec.ResourceKeysJSON, &rec.RequiredDependenciesJSON,
			&rec.BudgetMicros, &rec.DeadlineAt, &rec.LeadTimeSeconds,
			&rec.ActiveEnvelopeID, &rec.ActivePlanRevision, &rec.OriginSessionID,
			&rec.ReplyChannel, &rec.ReplyAccount, &rec.ReplyChannelID, &rec.ReplyThreadID,
			&tainted, &rec.PauseReason, &rec.Summary,
			&rec.DeadlineRiskAlertedAt, &rec.ConflictAlertedDigest,
			&rec.CreatedAt, &rec.UpdatedAt, &rec.CompletedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		rec.TaintedExternal = tainted != 0
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *SQLiteStore) ImportArchiveGoal(ctx context.Context, rec *ArchiveGoal) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "goals store and record must not be nil")
	}
	tainted := 0
	if rec.TaintedExternal {
		tainted = 1
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO goal (
			id, owner_id, agent_id, title, intent, status,
			constraints_json, resource_keys_json, required_dependencies_json,
			budget_micros, deadline_at, lead_time_seconds,
			active_envelope_id, active_plan_revision, origin_session_id,
			reply_channel, reply_account, reply_channel_id, reply_thread_id,
			tainted_external, pause_reason, summary,
			deadline_risk_alerted_at, conflict_alerted_digest,
			created_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.AgentID, rec.Title, rec.Intent, rec.Status,
		rec.ConstraintsJSON, rec.ResourceKeysJSON, rec.RequiredDependenciesJSON,
		rec.BudgetMicros, rec.DeadlineAt, rec.LeadTimeSeconds,
		rec.ActiveEnvelopeID, rec.ActivePlanRevision, rec.OriginSessionID,
		rec.ReplyChannel, rec.ReplyAccount, rec.ReplyChannelID, rec.ReplyThreadID,
		tainted, rec.PauseReason, rec.Summary,
		rec.DeadlineRiskAlertedAt, rec.ConflictAlertedDigest,
		rec.CreatedAt, rec.UpdatedAt, rec.CompletedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) ListOwnerGoalEnvelopesForArchive(ctx context.Context, ownerID string) ([]ArchiveGoalEnvelope, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "goals store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT ge.id, ge.goal_id, ge.revision,
		       ge.allowed_tools_json, ge.allowed_recipients_json, ge.allowed_domains_json,
		       ge.max_budget_micros, ge.max_runs, ge.max_steps_per_run,
		       ge.digest, ge.approved_by, ge.approved_at, ge.expires_at, ge.revoked_at
		FROM goal_envelope ge
		INNER JOIN goal g ON g.id = ge.goal_id
		WHERE g.owner_id = ?
		ORDER BY ge.goal_id ASC, ge.revision ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveGoalEnvelope, 0)
	for rows.Next() {
		var rec ArchiveGoalEnvelope
		if err := rows.Scan(
			&rec.ID, &rec.GoalID, &rec.Revision,
			&rec.AllowedToolsJSON, &rec.AllowedRecipientsJSON, &rec.AllowedDomainsJSON,
			&rec.MaxBudgetMicros, &rec.MaxRuns, &rec.MaxStepsPerRun,
			&rec.Digest, &rec.ApprovedBy, &rec.ApprovedAt, &rec.ExpiresAt, &rec.RevokedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *SQLiteStore) ImportArchiveGoalEnvelope(ctx context.Context, rec *ArchiveGoalEnvelope) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "goals store and envelope record must not be nil")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO goal_envelope (
			id, goal_id, revision,
			allowed_tools_json, allowed_recipients_json, allowed_domains_json,
			max_budget_micros, max_runs, max_steps_per_run,
			digest, approved_by, approved_at, expires_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.GoalID, rec.Revision,
		rec.AllowedToolsJSON, rec.AllowedRecipientsJSON, rec.AllowedDomainsJSON,
		rec.MaxBudgetMicros, rec.MaxRuns, rec.MaxStepsPerRun,
		rec.Digest, rec.ApprovedBy, rec.ApprovedAt, rec.ExpiresAt, rec.RevokedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) ListOwnerGoalPlansForArchive(ctx context.Context, ownerID string) ([]ArchiveGoalPlan, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "goals store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT gp.id, gp.goal_id, gp.revision, gp.status, gp.summary,
		       gp.steps_json, gp.workflows_json, gp.watchers_json,
		       gp.proposed_envelope_json, gp.rendered_plan, gp.plan_digest,
		       gp.expansion_reasons_json, gp.tainted_source,
		       gp.approval_requested_at, gp.approval_reminded_at, gp.approved_at,
		       gp.created_at, gp.updated_at
		FROM goal_plan gp
		INNER JOIN goal g ON g.id = gp.goal_id
		WHERE g.owner_id = ?
		ORDER BY gp.goal_id ASC, gp.revision ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveGoalPlan, 0)
	for rows.Next() {
		var rec ArchiveGoalPlan
		var tainted int64
		if err := rows.Scan(
			&rec.ID, &rec.GoalID, &rec.Revision, &rec.Status, &rec.Summary,
			&rec.StepsJSON, &rec.WorkflowsJSON, &rec.WatchersJSON,
			&rec.ProposedEnvelopeJSON, &rec.RenderedPlan, &rec.PlanDigest,
			&rec.ExpansionReasonsJSON, &tainted,
			&rec.ApprovalRequestedAt, &rec.ApprovalRemindedAt, &rec.ApprovedAt,
			&rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		rec.TaintedSource = tainted != 0
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *SQLiteStore) ImportArchiveGoalPlan(ctx context.Context, rec *ArchiveGoalPlan) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "goals store and plan record must not be nil")
	}
	tainted := 0
	if rec.TaintedSource {
		tainted = 1
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO goal_plan (
			id, goal_id, revision, status, summary,
			steps_json, workflows_json, watchers_json,
			proposed_envelope_json, rendered_plan, plan_digest,
			expansion_reasons_json, tainted_source,
			approval_requested_at, approval_reminded_at, approved_at,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.GoalID, rec.Revision, rec.Status, rec.Summary,
		rec.StepsJSON, rec.WorkflowsJSON, rec.WatchersJSON,
		rec.ProposedEnvelopeJSON, rec.RenderedPlan, rec.PlanDigest,
		rec.ExpansionReasonsJSON, tainted,
		rec.ApprovalRequestedAt, rec.ApprovalRemindedAt, rec.ApprovedAt,
		rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}
