package selfimprove

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteStore struct {
	db         *sql.DB
	defaultCfg Config
	now        func() time.Time
}

func NewSQLiteStore(db *sql.DB, defaultCfg *Config, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errf(ErrorCodeInvalidArgument, "database must not be nil")
	}
	cfg := Default()
	if defaultCfg != nil {
		cfg = *defaultCfg
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SQLiteStore{
		db:         db,
		defaultCfg: cfg,
		now:        now,
	}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	return s.db
}

func (s *SQLiteStore) ensureState(ctx context.Context) error {
	zones := s.defaultCfg.Zones.Map()
	encodedZones, err := json.Marshal(zones)
	if err != nil {
		return wrapErr(ErrorCodeStorageUnavailable, "encode default zone levels", err)
	}
	enabled := 0
	if s.defaultCfg.Enabled {
		enabled = 1
	}
	cycleSec := int64(time.Duration(s.defaultCfg.CycleInterval).Seconds())
	if cycleSec < 300 || cycleSec > 604800 {
		cycleSec = int64(defaultCycleInterval.Seconds())
	}
	curateSec := int64(time.Duration(s.defaultCfg.CurationInterval).Seconds())
	if curateSec < 3600 || curateSec > 2592000 {
		curateSec = int64(defaultCurationInterval.Seconds())
	}
	nowStr := sqlite.FormatTime(s.now().UTC())
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO self_improve_state (
    id, enabled, paused, pause_reason, zone_levels_json,
    cycle_interval_seconds, curation_interval_seconds, updated_at
) VALUES (1, ?, 0, '', ?, ?, ?, ?)
ON CONFLICT(id) DO NOTHING
`, enabled, string(encodedZones), cycleSec, curateSec, nowStr)
	if err != nil {
		return wrapErr(ErrorCodeStorageUnavailable, "seed self_improve_state", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) GetState(ctx context.Context) (State, error) {
	if err := s.ensureState(ctx); err != nil {
		return State{}, err
	}
	var st State
	var enabledInt, pausedInt int
	var zonesRaw, updatedRaw string
	var lastCycle, lastCuration sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT enabled, paused, pause_reason, zone_levels_json,
       cycle_interval_seconds, curation_interval_seconds,
       last_cycle_at, last_curation_at, budget_paused_window, updated_at
FROM self_improve_state
WHERE id = 1
`).Scan(&enabledInt, &pausedInt, &st.PauseReason, &zonesRaw,
		&st.CycleIntervalSeconds, &st.CurationIntervalSeconds,
		&lastCycle, &lastCuration, &st.BudgetPausedWindow, &updatedRaw)
	if err != nil {
		return State{}, wrapErr(ErrorCodeStorageUnavailable, "read self_improve_state", sqlite.Classify(err))
	}
	st.Enabled = enabledInt == 1
	st.Paused = pausedInt == 1
	if err := json.Unmarshal([]byte(zonesRaw), &st.ZoneLevels); err != nil {
		return State{}, wrapErr(ErrorCodeStorageUnavailable, "decode zone_levels_json", err)
	}
	if st.ZoneLevels == nil {
		zones := DefaultZones()
		st.ZoneLevels = zones.Map()
	}
	if lastCycle.Valid && lastCycle.String != "" {
		if parsed, perr := sqlite.ParseTime(lastCycle.String); perr == nil {
			st.LastCycleAt = parsed
		}
	}
	if lastCuration.Valid && lastCuration.String != "" {
		if parsed, perr := sqlite.ParseTime(lastCuration.String); perr == nil {
			st.LastCurationAt = parsed
		}
	}
	if parsed, perr := sqlite.ParseTime(updatedRaw); perr == nil {
		st.UpdatedAt = parsed
	}
	return st, nil
}

func (s *SQLiteStore) UpdateState(ctx context.Context, mutate func(st *State) error) (State, error) {
	var updated State
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		st, err := s.GetState(txCtx)
		if err != nil {
			return err
		}
		st.ZoneLevels = maps.Clone(st.ZoneLevels)
		if err := mutate(&st); err != nil {
			return err
		}
		encodedZones, err := json.Marshal(st.ZoneLevels)
		if err != nil {
			return wrapErr(ErrorCodeInvalidArgument, "encode zone_levels_json", err)
		}
		enabledInt := 0
		if st.Enabled {
			enabledInt = 1
		}
		pausedInt := 0
		if st.Paused {
			pausedInt = 1
		}
		var lastCycle, lastCuration any
		if !st.LastCycleAt.IsZero() {
			lastCycle = sqlite.FormatTime(st.LastCycleAt.UTC())
		}
		if !st.LastCurationAt.IsZero() {
			lastCuration = sqlite.FormatTime(st.LastCurationAt.UTC())
		}
		now := s.now().UTC()
		st.UpdatedAt = now
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
UPDATE self_improve_state
SET enabled = ?, paused = ?, pause_reason = ?, zone_levels_json = ?,
    cycle_interval_seconds = ?, curation_interval_seconds = ?,
    last_cycle_at = ?, last_curation_at = ?, budget_paused_window = ?, updated_at = ?
WHERE id = 1
`, enabledInt, pausedInt, st.PauseReason, string(encodedZones),
			st.CycleIntervalSeconds, st.CurationIntervalSeconds,
			lastCycle, lastCuration, st.BudgetPausedWindow, sqlite.FormatTime(now)); err != nil {
			return wrapErr(ErrorCodeStorageUnavailable, "update self_improve_state", sqlite.Classify(err))
		}
		updated = st
		return nil
	})
	if err != nil {
		return State{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) SetZoneLevel(ctx context.Context, zone, level string) (fromLevel string, st State, err error) {
	if err := ValidateZoneLevelChange(zone, level); err != nil {
		return "", State{}, err
	}
	st, err = s.UpdateState(ctx, func(cur *State) error {
		fromLevel = cur.ZoneLevels[zone]
		cur.ZoneLevels[zone] = level
		return nil
	})
	return fromLevel, st, err
}

func (s *SQLiteStore) CreateProposal(ctx context.Context, p *Proposal, actor, surface, detail string) (*Proposal, error) {
	if p == nil {
		return nil, errf(ErrorCodeInvalidArgument, "proposal must not be nil")
	}
	if !IsValidProposalKind(p.Kind) || !IsValidZone(p.Zone) || !IsValidStatus(p.Status) {
		return nil, errf(ErrorCodeInvalidArgument, "proposal carries invalid kind, zone, or status")
	}
	if (p.Status == StatusDeferredPin) != (p.PendingPinAction != PinActionNone) {
		return nil, errf(ErrorCodeInvalidArgument, "pending_pin_action must be set if and only if status is deferred_pin")
	}
	copied := *p
	if copied.ID == "" {
		id, err := NewID("sip")
		if err != nil {
			return nil, err
		}
		copied.ID = id
	}
	if len(copied.ArtifactJSON) == 0 {
		copied.ArtifactJSON = json.RawMessage(`{}`)
	}
	if copied.ArtifactDigest == "" {
		copied.ArtifactDigest = SHA256Hex(copied.ArtifactJSON)
	}
	if len(copied.RollbackSnapshotJSON) == 0 {
		copied.RollbackSnapshotJSON = json.RawMessage(`{}`)
	}
	if len(copied.EvalCompareJSON) == 0 {
		copied.EvalCompareJSON = json.RawMessage(`{}`)
	}
	now := s.now().UTC()
	copied.CreatedAt = now
	copied.UpdatedAt = now
	nowStr := sqlite.FormatTime(now)

	reqApprovalInt := 0
	if copied.RequiresOwnerApproval {
		reqApprovalInt = 1
	}

	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		_, execErr := conn.ExecContext(txCtx, `
INSERT INTO self_improve_proposal (
    id, kind, zone, status, pending_pin_action, origin,
    limitation_id, limitation_occurrence_snapshot, target_key, target_base_digest,
    idea_fingerprint, title, rationale, artifact_json, artifact_digest,
    rollback_snapshot_json, requires_owner_approval, approval_reason, approval_token_id,
    baseline_eval_run_id, candidate_eval_run_id, eval_compare_json, proposed_eval_case_id,
    reviewer_verdict, reviewer_rationale, reviewer_model, cost_micros, outcome_note,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, copied.ID, copied.Kind, copied.Zone, copied.Status, copied.PendingPinAction, copied.Origin,
			copied.LimitationID, copied.LimitationOccurrenceSnapshot, copied.TargetKey, copied.TargetBaseDigest,
			copied.IdeaFingerprint, copied.Title, copied.Rationale, string(copied.ArtifactJSON), copied.ArtifactDigest,
			string(copied.RollbackSnapshotJSON), reqApprovalInt, copied.ApprovalReason, copied.ApprovalTokenID,
			copied.BaselineEvalRunID, copied.CandidateEvalRunID, string(copied.EvalCompareJSON), copied.ProposedEvalCaseID,
			copied.ReviewerVerdict, copied.ReviewerRationale, copied.ReviewerModel, copied.CostMicros, copied.OutcomeNote,
			nowStr, nowStr)
		if execErr != nil {
			classified := sqlite.Classify(execErr)
			if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) {
				return wrapErr(ErrorCodeConflict, fmt.Sprintf("an active proposal already exists for (%s, %s)", copied.Zone, copied.TargetKey), classified)
			}
			return wrapErr(ErrorCodeStorageUnavailable, "insert self_improve_proposal", classified)
		}
		return insertProposalEvent(txCtx, conn, copied.ID, "", copied.Status, actor, surface, detail, nowStr)
	})
	if err != nil {
		return nil, err
	}
	return &copied, nil
}

func insertProposalEvent(ctx context.Context, conn sqlite.Querier, proposalID, fromStatus, toStatus, actor, surface, detail, nowStr string) error {
	eventID, err := NewID("siev")
	if err != nil {
		return err
	}
	if actor == "" {
		actor = "system"
	}
	if surface == "" {
		surface = "internal"
	}
	if len(detail) > 512 {
		detail = detail[:512]
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO self_improve_proposal_event (id, proposal_id, from_status, to_status, actor, surface, detail, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`, eventID, proposalID, fromStatus, toStatus, actor, surface, detail, nowStr); err != nil {
		return wrapErr(ErrorCodeStorageUnavailable, "insert self_improve_proposal_event", sqlite.Classify(err))
	}
	return nil
}

const proposalSelectColumns = `
    id, kind, zone, status, pending_pin_action, origin,
    limitation_id, limitation_occurrence_snapshot, target_key, target_base_digest,
    idea_fingerprint, title, rationale, artifact_json, artifact_digest,
    rollback_snapshot_json, requires_owner_approval, approval_reason, approval_token_id,
    baseline_eval_run_id, candidate_eval_run_id, eval_compare_json, proposed_eval_case_id,
    reviewer_verdict, reviewer_rationale, reviewer_model, cost_micros, outcome_note,
    promoted_at, undone_at, created_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProposal(row rowScanner) (*Proposal, error) {
	var p Proposal
	var artRaw, rbRaw, cmpRaw, createdRaw, updatedRaw string
	var promotedRaw, undoneRaw sql.NullString
	var reqAppInt int
	if err := row.Scan(
		&p.ID, &p.Kind, &p.Zone, &p.Status, &p.PendingPinAction, &p.Origin,
		&p.LimitationID, &p.LimitationOccurrenceSnapshot, &p.TargetKey, &p.TargetBaseDigest,
		&p.IdeaFingerprint, &p.Title, &p.Rationale, &artRaw, &p.ArtifactDigest,
		&rbRaw, &reqAppInt, &p.ApprovalReason, &p.ApprovalTokenID,
		&p.BaselineEvalRunID, &p.CandidateEvalRunID, &cmpRaw, &p.ProposedEvalCaseID,
		&p.ReviewerVerdict, &p.ReviewerRationale, &p.ReviewerModel, &p.CostMicros, &p.OutcomeNote,
		&promotedRaw, &undoneRaw, &createdRaw, &updatedRaw,
	); err != nil {
		return nil, err
	}
	p.ArtifactJSON = json.RawMessage(artRaw)
	p.RollbackSnapshotJSON = json.RawMessage(rbRaw)
	p.EvalCompareJSON = json.RawMessage(cmpRaw)
	p.RequiresOwnerApproval = reqAppInt == 1
	if promotedRaw.Valid && promotedRaw.String != "" {
		if parsed, err := sqlite.ParseTime(promotedRaw.String); err == nil {
			p.PromotedAt = parsed
		}
	}
	if undoneRaw.Valid && undoneRaw.String != "" {
		if parsed, err := sqlite.ParseTime(undoneRaw.String); err == nil {
			p.UndoneAt = parsed
		}
	}
	if parsed, err := sqlite.ParseTime(createdRaw); err == nil {
		p.CreatedAt = parsed
	}
	if parsed, err := sqlite.ParseTime(updatedRaw); err == nil {
		p.UpdatedAt = parsed
	}
	return &p, nil
}

func (s *SQLiteStore) GetProposal(ctx context.Context, id string) (*Proposal, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errf(ErrorCodeInvalidArgument, "proposal id must not be empty")
	}
	p, err := scanProposal(sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+proposalSelectColumns+` FROM self_improve_proposal WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(ErrorCodeNotFound, "proposal %q not found", id)
	}
	if err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "read proposal", sqlite.Classify(err))
	}
	return p, nil
}

func (s *SQLiteStore) GetProposalByApprovalToken(ctx context.Context, tokenID string) (*Proposal, bool, error) {
	if strings.TrimSpace(tokenID) == "" {
		return nil, false, nil
	}
	p, err := scanProposal(sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+proposalSelectColumns+` FROM self_improve_proposal WHERE approval_token_id = ?`, tokenID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, wrapErr(ErrorCodeStorageUnavailable, "read proposal by approval token", sqlite.Classify(err))
	}
	return p, true, nil
}

type ListProposalsFilter struct {
	Status       string
	Zone         string
	LimitationID string
	Limit        int
}

func (s *SQLiteStore) ListProposals(ctx context.Context, filter ListProposalsFilter) ([]*Proposal, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var clauses []string
	var args []any
	switch filter.Status {
	case "", "active":
		clauses = append(clauses, `status IN ('proposed','building','proving','reviewing','awaiting_approval','deferred_pin')`)
	case "all":
	default:
		if !IsValidStatus(filter.Status) {
			return nil, errf(ErrorCodeInvalidArgument, "invalid proposal status %q", filter.Status)
		}
		clauses = append(clauses, `status = ?`)
		args = append(args, filter.Status)
	}
	if filter.Zone != "" {
		if !IsValidZone(filter.Zone) {
			return nil, errf(ErrorCodeInvalidArgument, "invalid zone %q", filter.Zone)
		}
		clauses = append(clauses, `zone = ?`)
		args = append(args, filter.Zone)
	}
	if filter.LimitationID != "" {
		clauses = append(clauses, `limitation_id = ?`)
		args = append(args, filter.LimitationID)
	}
	query := `SELECT ` + proposalSelectColumns + ` FROM self_improve_proposal`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	query += ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "list proposals", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	out := []*Proposal{}
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, wrapErr(ErrorCodeStorageUnavailable, "scan proposal", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "iterate proposals", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) ListDeferredPinProposals(ctx context.Context) ([]*Proposal, error) {
	return s.ListProposals(ctx, ListProposalsFilter{Status: StatusDeferredPin, Limit: 100})
}

func (s *SQLiteStore) ListAwaitingApprovalProposals(ctx context.Context) ([]*Proposal, error) {
	if s == nil || s.db == nil {
		return nil, errf(ErrorCodeStorageUnavailable, "self-improvement store requires a database")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+proposalSelectColumns+` FROM self_improve_proposal WHERE status = ? ORDER BY created_at ASC, id ASC`,
		StatusAwaitingApproval,
	)
	if err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "list awaiting approval proposals", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	out := []*Proposal{}
	for rows.Next() {
		p, scanErr := scanProposal(rows)
		if scanErr != nil {
			return nil, wrapErr(ErrorCodeStorageUnavailable, "scan awaiting approval proposal", scanErr)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "iterate awaiting approval proposals", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) TransitionProposal(
	ctx context.Context,
	id string,
	expectedStatus string,
	mutate func(p *Proposal) error,
	actor, surface, detail string,
) (*Proposal, error) {
	var result *Proposal
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		cur, err := s.GetProposal(txCtx, id)
		if err != nil {
			return err
		}
		if expectedStatus != "" && cur.Status != expectedStatus {
			return errf(ErrorCodeConflict, "proposal %q is in status %q, expected %q", id, cur.Status, expectedStatus)
		}
		fromStatus := cur.Status
		if err := mutate(cur); err != nil {
			return err
		}
		if !IsValidStatus(cur.Status) {
			return errf(ErrorCodeInvalidArgument, "invalid target status %q", cur.Status)
		}
		if (cur.Status == StatusDeferredPin) != (cur.PendingPinAction != PinActionNone) {
			return errf(ErrorCodeInvalidArgument, "pending_pin_action must be set if and only if status is deferred_pin")
		}
		if len(cur.ArtifactJSON) == 0 {
			cur.ArtifactJSON = json.RawMessage(`{}`)
		}
		if cur.ArtifactDigest == "" {
			cur.ArtifactDigest = SHA256Hex(cur.ArtifactJSON)
		}
		if len(cur.RollbackSnapshotJSON) == 0 {
			cur.RollbackSnapshotJSON = json.RawMessage(`{}`)
		}
		if len(cur.EvalCompareJSON) == 0 {
			cur.EvalCompareJSON = json.RawMessage(`{}`)
		}
		now := s.now().UTC()
		cur.UpdatedAt = now
		nowStr := sqlite.FormatTime(now)

		var promotedAt, undoneAt any
		if !cur.PromotedAt.IsZero() {
			promotedAt = sqlite.FormatTime(cur.PromotedAt.UTC())
		}
		if !cur.UndoneAt.IsZero() {
			undoneAt = sqlite.FormatTime(cur.UndoneAt.UTC())
		}
		reqAppInt := 0
		if cur.RequiresOwnerApproval {
			reqAppInt = 1
		}
		conn := sqlite.Conn(txCtx, s.db)
		_, execErr := conn.ExecContext(txCtx, `
UPDATE self_improve_proposal
SET status = ?, pending_pin_action = ?, target_base_digest = ?,
    artifact_json = ?, artifact_digest = ?, rollback_snapshot_json = ?,
    requires_owner_approval = ?, approval_reason = ?, approval_token_id = ?,
    baseline_eval_run_id = ?, candidate_eval_run_id = ?, eval_compare_json = ?,
    proposed_eval_case_id = ?, reviewer_verdict = ?, reviewer_rationale = ?,
    reviewer_model = ?, cost_micros = ?, outcome_note = ?,
    promoted_at = ?, undone_at = ?, updated_at = ?
WHERE id = ?
`, cur.Status, cur.PendingPinAction, cur.TargetBaseDigest,
			string(cur.ArtifactJSON), cur.ArtifactDigest, string(cur.RollbackSnapshotJSON),
			reqAppInt, cur.ApprovalReason, cur.ApprovalTokenID,
			cur.BaselineEvalRunID, cur.CandidateEvalRunID, string(cur.EvalCompareJSON),
			cur.ProposedEvalCaseID, cur.ReviewerVerdict, cur.ReviewerRationale,
			cur.ReviewerModel, cur.CostMicros, cur.OutcomeNote,
			promotedAt, undoneAt, nowStr, cur.ID)
		if execErr != nil {
			classified := sqlite.Classify(execErr)
			if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) {
				return wrapErr(ErrorCodeConflict, "active target conflict during transition", classified)
			}
			return wrapErr(ErrorCodeStorageUnavailable, "update self_improve_proposal", classified)
		}
		if err := insertProposalEvent(txCtx, conn, cur.ID, fromStatus, cur.Status, actor, surface, detail, nowStr); err != nil {
			return err
		}
		result = cur
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *SQLiteStore) ListProposalEvents(ctx context.Context, proposalID string, limit int) ([]ProposalEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT id, proposal_id, from_status, to_status, actor, surface, detail, created_at
FROM self_improve_proposal_event
WHERE proposal_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?
`, proposalID, limit)
	if err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "list proposal events", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	out := []ProposalEvent{}
	for rows.Next() {
		var ev ProposalEvent
		var createdRaw string
		if err := rows.Scan(&ev.ID, &ev.ProposalID, &ev.FromStatus, &ev.ToStatus, &ev.Actor, &ev.Surface, &ev.Detail, &createdRaw); err != nil {
			return nil, wrapErr(ErrorCodeStorageUnavailable, "scan proposal event", err)
		}
		if parsed, perr := sqlite.ParseTime(createdRaw); perr == nil {
			ev.CreatedAt = parsed
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "iterate proposal events", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) LatestRejectedOrRolledBackByFingerprint(ctx context.Context, ideaFingerprint string) (*Proposal, bool, error) {
	p, err := scanProposal(sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT `+proposalSelectColumns+`
FROM self_improve_proposal
WHERE idea_fingerprint = ? AND status IN ('rejected', 'rolled_back')
ORDER BY created_at DESC, id DESC
LIMIT 1
`, ideaFingerprint))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, wrapErr(ErrorCodeStorageUnavailable, "query anti-repeat proposal", sqlite.Classify(err))
	}
	return p, true, nil
}

func (s *SQLiteStore) CountProposalsByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT status, COUNT(*) FROM self_improve_proposal GROUP BY status`)
	if err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "count proposals by status", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	counts := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, wrapErr(ErrorCodeStorageUnavailable, "scan proposal count", err)
		}
		counts[status] = n
	}
	if err := rows.Err(); err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "iterate proposal counts", sqlite.Classify(err))
	}
	return counts, nil
}

func (s *SQLiteStore) ActivateOverlay(ctx context.Context, agentID, proposalID, overlayText, baseSoulSHA256, effectiveSoulSHA256 string) (*PersonaOverlay, error) {
	if agentID == "" || proposalID == "" || len(baseSoulSHA256) != 64 || len(effectiveSoulSHA256) != 64 {
		return nil, errf(ErrorCodeInvalidArgument, "overlay requires agent_id, proposal_id, and 64-char soul digests")
	}
	var created *PersonaOverlay
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		now := s.now().UTC()
		nowStr := sqlite.FormatTime(now)
		if _, err := conn.ExecContext(txCtx, `
UPDATE self_improve_persona_overlay
SET active = 0, deactivated_at = ?
WHERE agent_id = ? AND active = 1
`, nowStr, agentID); err != nil {
			return wrapErr(ErrorCodeStorageUnavailable, "deactivate prior persona overlay", sqlite.Classify(err))
		}
		var maxRev int
		if err := conn.QueryRowContext(txCtx, `
SELECT COALESCE(MAX(revision), 0) FROM self_improve_persona_overlay WHERE agent_id = ?
`, agentID).Scan(&maxRev); err != nil {
			return wrapErr(ErrorCodeStorageUnavailable, "read next overlay revision", sqlite.Classify(err))
		}
		id, err := NewID("siov")
		if err != nil {
			return err
		}
		rev := maxRev + 1
		if _, err := conn.ExecContext(txCtx, `
INSERT INTO self_improve_persona_overlay (
    id, agent_id, revision, proposal_id, overlay_text,
    base_soul_sha256, effective_soul_sha256, active, created_at, activated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
`, id, agentID, rev, proposalID, overlayText, baseSoulSHA256, effectiveSoulSHA256, nowStr, nowStr); err != nil {
			return wrapErr(ErrorCodeStorageUnavailable, "insert persona overlay", sqlite.Classify(err))
		}
		created = &PersonaOverlay{
			ID:                  id,
			AgentID:             agentID,
			Revision:            rev,
			ProposalID:          proposalID,
			OverlayText:         overlayText,
			BaseSoulSHA256:      baseSoulSHA256,
			EffectiveSoulSHA256: effectiveSoulSHA256,
			Active:              true,
			CreatedAt:           now,
			ActivatedAt:         now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *SQLiteStore) GetActiveOverlay(ctx context.Context, agentID string) (*PersonaOverlay, bool, error) {
	ov, err := scanOverlay(sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT id, agent_id, revision, proposal_id, overlay_text, base_soul_sha256, effective_soul_sha256, active, created_at, activated_at, deactivated_at
FROM self_improve_persona_overlay
WHERE agent_id = ? AND active = 1
`, agentID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, wrapErr(ErrorCodeStorageUnavailable, "read active persona overlay", sqlite.Classify(err))
	}
	return ov, true, nil
}

func (s *SQLiteStore) ListActiveOverlays(ctx context.Context) ([]*PersonaOverlay, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT id, agent_id, revision, proposal_id, overlay_text, base_soul_sha256, effective_soul_sha256, active, created_at, activated_at, deactivated_at
FROM self_improve_persona_overlay
WHERE active = 1
ORDER BY agent_id ASC
`)
	if err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "list active persona overlays", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	out := []*PersonaOverlay{}
	for rows.Next() {
		ov, err := scanOverlay(rows)
		if err != nil {
			return nil, wrapErr(ErrorCodeStorageUnavailable, "scan persona overlay", err)
		}
		out = append(out, ov)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "iterate persona overlays", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) DeactivateActiveOverlay(ctx context.Context, agentID, expectedOverlayID string) error {
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		cur, found, err := s.GetActiveOverlay(txCtx, agentID)
		if err != nil {
			return err
		}
		if !found {
			if expectedOverlayID != "" {
				return errf(ErrorCodeStaleTarget, "no active overlay found for persona %q", agentID)
			}
			return nil
		}
		if expectedOverlayID != "" && cur.ID != expectedOverlayID {
			return errf(ErrorCodeStaleTarget, "active overlay %q does not match expected %q", cur.ID, expectedOverlayID)
		}
		nowStr := sqlite.FormatTime(s.now().UTC())
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
UPDATE self_improve_persona_overlay
SET active = 0, deactivated_at = ?
WHERE id = ? AND active = 1
`, nowStr, cur.ID); err != nil {
			return wrapErr(ErrorCodeStorageUnavailable, "deactivate persona overlay", sqlite.Classify(err))
		}
		return nil
	})
}

func (s *SQLiteStore) RestoreOverlayRevision(ctx context.Context, agentID, expectedActiveOverlayID, restoreOverlayID string) (*PersonaOverlay, error) {
	var restored *PersonaOverlay
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		cur, found, err := s.GetActiveOverlay(txCtx, agentID)
		if err != nil {
			return err
		}
		if expectedActiveOverlayID != "" && (!found || cur.ID != expectedActiveOverlayID) {
			return errf(ErrorCodeStaleTarget, "active overlay for %q has been superseded", agentID)
		}
		now := s.now().UTC()
		nowStr := sqlite.FormatTime(now)
		if found {
			if _, err := conn.ExecContext(txCtx, `
UPDATE self_improve_persona_overlay
SET active = 0, deactivated_at = ?
WHERE id = ? AND active = 1
`, nowStr, cur.ID); err != nil {
				return wrapErr(ErrorCodeStorageUnavailable, "deactivate current overlay", sqlite.Classify(err))
			}
		}
		if restoreOverlayID == "" {
			return nil
		}
		res, err := conn.ExecContext(txCtx, `
UPDATE self_improve_persona_overlay
SET active = 1, activated_at = ?, deactivated_at = NULL
WHERE id = ? AND agent_id = ?
`, nowStr, restoreOverlayID, agentID)
		if err != nil {
			return wrapErr(ErrorCodeStorageUnavailable, "restore persona overlay", sqlite.Classify(err))
		}
		affected, err := res.RowsAffected()
		if err != nil || affected != 1 {
			return errf(ErrorCodeNotFound, "overlay %q not found for persona %q", restoreOverlayID, agentID)
		}
		ov, _, err := s.GetActiveOverlay(txCtx, agentID)
		if err != nil {
			return err
		}
		restored = ov
		return nil
	})
	if err != nil {
		return nil, err
	}
	return restored, nil
}

func scanOverlay(row rowScanner) (*PersonaOverlay, error) {
	var ov PersonaOverlay
	var activeInt int
	var createdRaw string
	var actRaw, deactRaw sql.NullString
	if err := row.Scan(
		&ov.ID, &ov.AgentID, &ov.Revision, &ov.ProposalID, &ov.OverlayText,
		&ov.BaseSoulSHA256, &ov.EffectiveSoulSHA256, &activeInt, &createdRaw, &actRaw, &deactRaw,
	); err != nil {
		return nil, err
	}
	ov.Active = activeInt == 1
	if parsed, err := sqlite.ParseTime(createdRaw); err == nil {
		ov.CreatedAt = parsed
	}
	if actRaw.Valid && actRaw.String != "" {
		if parsed, err := sqlite.ParseTime(actRaw.String); err == nil {
			ov.ActivatedAt = parsed
		}
	}
	if deactRaw.Valid && deactRaw.String != "" {
		if parsed, err := sqlite.ParseTime(deactRaw.String); err == nil {
			ov.DeactivatedAt = parsed
		}
	}
	return &ov, nil
}

func (s *SQLiteStore) RecordCycleLog(ctx context.Context, log *CycleLog) (*CycleLog, error) {
	if log == nil {
		return nil, errf(ErrorCodeInvalidArgument, "cycle log must not be nil")
	}
	copied := *log
	if copied.ID == "" {
		id, err := NewID("sicyc")
		if err != nil {
			return nil, err
		}
		copied.ID = id
	}
	if copied.CreatedAt.IsZero() {
		copied.CreatedAt = s.now().UTC()
	}
	if len(copied.Reason) > 512 {
		copied.Reason = copied.Reason[:512]
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO self_improve_cycle_log (
    id, kind, outcome, limitations_inspected, proposals_created,
    proposals_promoted, cost_micros, reason, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
`, copied.ID, copied.Kind, copied.Outcome, copied.LimitationsInspected,
		copied.ProposalsCreated, copied.ProposalsPromoted, copied.CostMicros,
		copied.Reason, sqlite.FormatTime(copied.CreatedAt.UTC())); err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "insert self_improve_cycle_log", sqlite.Classify(err))
	}
	return &copied, nil
}

func (s *SQLiteStore) ListCycleLogs(ctx context.Context, limit int) ([]CycleLog, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT id, kind, outcome, limitations_inspected, proposals_created,
       proposals_promoted, cost_micros, reason, created_at
FROM self_improve_cycle_log
ORDER BY created_at DESC, id DESC
LIMIT ?
`, limit)
	if err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "list cycle logs", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	out := []CycleLog{}
	for rows.Next() {
		var entry CycleLog
		var createdRaw string
		if err := rows.Scan(&entry.ID, &entry.Kind, &entry.Outcome, &entry.LimitationsInspected,
			&entry.ProposalsCreated, &entry.ProposalsPromoted, &entry.CostMicros, &entry.Reason, &createdRaw); err != nil {
			return nil, wrapErr(ErrorCodeStorageUnavailable, "scan cycle log", err)
		}
		if parsed, perr := sqlite.ParseTime(createdRaw); perr == nil {
			entry.CreatedAt = parsed
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapErr(ErrorCodeStorageUnavailable, "iterate cycle logs", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) PruneCycleLogs(ctx context.Context, olderThan time.Time) (int64, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
DELETE FROM self_improve_cycle_log WHERE created_at < ?
`, sqlite.FormatTime(olderThan.UTC()))
	if err != nil {
		return 0, wrapErr(ErrorCodeStorageUnavailable, "prune self_improve_cycle_log", sqlite.Classify(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, wrapErr(ErrorCodeStorageUnavailable, "prune self_improve_cycle_log", sqlite.Classify(err))
	}
	return n, nil
}
