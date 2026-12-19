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
