package reviewer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const defaultSuggestionArgMaxLength = 4096

type State struct {
	Paused            bool      `json:"paused"`
	PausedAt          string    `json:"paused_at,omitempty"`
	PausedBy          string    `json:"paused_by,omitempty"`
	LastDigestAt      string    `json:"last_digest_at,omitempty"`
	UnavailableSince  string    `json:"unavailable_since,omitempty"`
	UnavailableReason string    `json:"unavailable_reason,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type DecisionRecord struct {
	ID                string    `json:"id"`
	SessionID         string    `json:"session_id"`
	TurnID            string    `json:"turn_id"`
	ToolCallID        string    `json:"tool_call_id"`
	IdempotencyKey    string    `json:"idempotency_key"`
	EffectIntentID    string    `json:"effect_intent_id,omitempty"`
	ToolName          string    `json:"tool_name"`
	ToolVersion       string    `json:"tool_version"`
	OperationID       string    `json:"operation_id,omitempty"`
	OperationClass    string    `json:"operation_class"`
	TrustTier         string    `json:"trust_tier"`
	RequestDigest     string    `json:"request_digest"`
	ArgumentsDigest   string    `json:"arguments_digest"`
	Tainted           bool      `json:"tainted"`
	Verdict           string    `json:"verdict"`
	RuleID            string    `json:"rule_id,omitempty"`
	RuleVersion       int       `json:"rule_version,omitempty"`
	Confidence        string    `json:"confidence,omitempty"`
	Reason            string    `json:"reason,omitempty"`
	AssessmentJSON    string    `json:"assessment_json,omitempty"`
	FallbackReason    string    `json:"fallback_reason,omitempty"`
	ModelDefinitionID string    `json:"model_definition_id,omitempty"`
	CostMicros        int64     `json:"cost_micros"`
	LatencyMS         int64     `json:"latency_ms"`
	DigestSentAt      string    `json:"digest_sent_at,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

type Suggestion struct {
	ID               string    `json:"id"`
	PatternKey       string    `json:"pattern_key"`
	Status           string    `json:"status"`
	DraftName        string    `json:"draft_name"`
	DraftDescription string    `json:"draft_description"`
	DraftScopeJSON   string    `json:"draft_scope_json"`
	DraftLimitsJSON  string    `json:"draft_limits_json"`
	EvidenceCount    int       `json:"evidence_count"`
	CooldownUntil    string    `json:"cooldown_until,omitempty"`
	AcceptedRuleID   string    `json:"accepted_rule_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errf(ErrorCodeInvalidArgument, "reviewer: database handle must not be nil")
	}
	return &Store{db: db}, nil
}

func newID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("reviewer: generate id: %w", err)
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func fmtTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func (s *Store) GetState(ctx context.Context) (State, error) {
	var st State
	var paused int
	var updatedAt string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT paused, paused_at, paused_by, last_digest_at, unavailable_since, unavailable_reason, updated_at
		FROM reviewer_state WHERE id = 1`,
	).Scan(&paused, &st.PausedAt, &st.PausedBy, &st.LastDigestAt, &st.UnavailableSince, &st.UnavailableReason, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return State{}, nil
	}
	if err != nil {
		return State{}, wrapStorageErr("read reviewer state", err)
	}
	st.Paused = paused != 0
	if ts, pErr := parseTime(updatedAt); pErr == nil {
		st.UpdatedAt = ts
	}
	return st, nil
}

func (s *Store) SetPaused(ctx context.Context, paused bool, actor string, now time.Time) (State, error) {
	nowStr := fmtTime(now)
	pausedAt := ""
	pausedBy := ""
	unavailableSince := ""
	unavailableReason := ""
	if paused {
		pausedAt = nowStr
		pausedBy = actor
		unavailableSince = nowStr
		unavailableReason = "paused"
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO reviewer_state (id, paused, paused_at, paused_by, last_digest_at, unavailable_since, unavailable_reason, updated_at)
		VALUES (1, ?, ?, ?, '', ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			paused = excluded.paused,
			paused_at = excluded.paused_at,
			paused_by = excluded.paused_by,
			unavailable_since = excluded.unavailable_since,
			unavailable_reason = excluded.unavailable_reason,
			updated_at = excluded.updated_at`,
		boolToInt(paused), pausedAt, pausedBy, unavailableSince, unavailableReason, nowStr,
	)
	if err != nil {
		return State{}, wrapStorageErr("update reviewer paused state", err)
	}
	return s.GetState(ctx)
}

func (s *Store) SetUnavailable(ctx context.Context, reason string, now time.Time) (State, error) {
	nowStr := fmtTime(now)
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		trimmed = "model_error"
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO reviewer_state (id, paused, paused_at, paused_by, last_digest_at, unavailable_since, unavailable_reason, updated_at)
		VALUES (1, 0, '', '', '', ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			unavailable_since = CASE WHEN reviewer_state.unavailable_since = '' THEN excluded.unavailable_since ELSE reviewer_state.unavailable_since END,
			unavailable_reason = excluded.unavailable_reason,
			updated_at = excluded.updated_at`,
		nowStr, trimmed, nowStr,
	)
	if err != nil {
		return State{}, wrapStorageErr("update reviewer unavailable state", err)
	}
	return s.GetState(ctx)
}

func (s *Store) ClearUnavailable(ctx context.Context, now time.Time) (State, error) {
	nowStr := fmtTime(now)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE reviewer_state
		SET unavailable_since = '', unavailable_reason = '', updated_at = ?
		WHERE id = 1 AND paused = 0 AND (unavailable_since <> '' OR unavailable_reason <> '')`,
		nowStr,
	)
	if err != nil {
		return State{}, wrapStorageErr("clear reviewer unavailable state", err)
	}
	return s.GetState(ctx)
}

func (s *Store) SetLastDigestAt(ctx context.Context, now time.Time) error {
	nowStr := fmtTime(now)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO reviewer_state (id, paused, paused_at, paused_by, last_digest_at, updated_at)
		VALUES (1, 0, '', '', ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			last_digest_at = excluded.last_digest_at,
			updated_at = excluded.updated_at`,
		nowStr, nowStr,
	)
	if err != nil {
		return wrapStorageErr("update reviewer last_digest_at", err)
	}
	return nil
}

const ruleColumns = `
	id, owner_id, version, name, description, effect, enabled,
	scope_json, limits_json, rule_sha256, origin, approved_card_id,
	expires_at, revoked_at, revoked_reason, sentence, created_at, updated_at`

func scanRule(scanner interface{ Scan(dest ...any) error }) (Rule, error) {
	var r Rule
	var effectStr, originStr, scopeJSON, limitsJSON, createdAt, updatedAt string
	var enabled int
	if err := scanner.Scan(
		&r.ID, &r.OwnerID, &r.Version, &r.Name, &r.Description, &effectStr, &enabled,
		&scopeJSON, &limitsJSON, &r.RuleSHA256, &originStr, &r.ApprovedCardID,
		&r.ExpiresAt, &r.RevokedAt, &r.RevokedReason, &r.Sentence, &createdAt, &updatedAt,
	); err != nil {
		return Rule{}, err
	}
	r.Effect = RuleEffect(effectStr)
	r.Origin = RuleOrigin(originStr)
	r.Enabled = enabled != 0
	if err := json.Unmarshal([]byte(scopeJSON), &r.Scope); err != nil {
		return Rule{}, fmt.Errorf("reviewer: decode rule scope: %w", err)
	}
	if err := json.Unmarshal([]byte(limitsJSON), &r.Limits); err != nil {
		return Rule{}, fmt.Errorf("reviewer: decode rule limits: %w", err)
	}
	var err error
	if r.CreatedAt, err = parseTime(createdAt); err != nil {
		return Rule{}, fmt.Errorf("reviewer: parse rule created_at: %w", err)
	}
	if r.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return Rule{}, fmt.Errorf("reviewer: parse rule updated_at: %w", err)
	}
	if strings.TrimSpace(r.Sentence) == "" {
		r.Sentence = RenderRuleSentence(&r)
	}
	return r, nil
}

func (s *Store) CreateRule(ctx context.Context, rule *Rule, actor string, now time.Time) (Rule, error) {
	if rule == nil {
		return Rule{}, errf(ErrorCodeInvalidArgument, "reviewer: rule must not be nil")
	}
	if rule.ID == "" {
		id, err := newID("rvr_")
		if err != nil {
			return Rule{}, err
		}
		rule.ID = id
	}
	if rule.OwnerID == "" {
		rule.OwnerID = "owner"
	}
	if rule.Origin == "" {
		rule.Origin = RuleOriginOwner
	}
	rule.Version = 1
	rule.Enabled = true
	rule.CreatedAt = now.UTC()
	rule.UpdatedAt = now.UTC()
	if rule.ExpiresAt == "" && rule.Limits.ExpiresAt != "" {
		rule.ExpiresAt = rule.Limits.ExpiresAt
	}
	if strings.TrimSpace(rule.Sentence) == "" {
		rule.Sentence = RenderRuleSentence(rule)
	}
	digest, err := ComputeRuleSHA256(rule.Effect, &rule.Scope, &rule.Limits)
	if err != nil {
		return Rule{}, err
	}
	rule.RuleSHA256 = digest
	scopeJSON, err := json.Marshal(rule.Scope)
	if err != nil {
		return Rule{}, fmt.Errorf("reviewer: marshal scope: %w", err)
	}
	limitsJSON, err := json.Marshal(rule.Limits)
	if err != nil {
		return Rule{}, fmt.Errorf("reviewer: marshal limits: %w", err)
	}

	err = sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		matchedSugID, matchErr := s.findMatchingPendingSuggestionID(ctx, rule)
		if matchErr != nil {
			return matchErr
		}
		if matchedSugID != "" && rule.Origin == RuleOriginOwner {
			rule.Origin = RuleOriginSuggestionAccepted
		}
		_, execErr := q.ExecContext(ctx, `
			INSERT INTO reviewer_rule (
				id, owner_id, version, name, description, effect, enabled,
				scope_json, limits_json, rule_sha256, origin, approved_card_id,
				expires_at, revoked_at, revoked_reason, sentence, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?)`,
			rule.ID, rule.OwnerID, rule.Version, strings.TrimSpace(rule.Name), strings.TrimSpace(rule.Description),
			string(rule.Effect), 1, string(scopeJSON), string(limitsJSON), rule.RuleSHA256,
			string(rule.Origin), rule.ApprovedCardID, rule.ExpiresAt, rule.Sentence, fmtTime(rule.CreatedAt), fmtTime(rule.UpdatedAt),
		)
		if execErr != nil {
			if fault.HasCode(sqlite.Classify(execErr), sqlite.ErrorCodeConstraintUnique) ||
				fault.HasCode(sqlite.Classify(execErr), sqlite.ErrorCodeConstraintPrimaryKey) {
				return errf(ErrorCodeConflict, "reviewer: rule %q already exists", rule.ID)
			}
			return wrapStorageErr("insert reviewer rule", execErr)
		}
		_, revErr := q.ExecContext(ctx, `
			INSERT INTO reviewer_rule_revision (
				rule_id, version, effect, scope_json, limits_json, rule_sha256,
				change_kind, actor, approved_card_id, created_at
			) VALUES (?, ?, ?, ?, ?, ?, 'create', ?, ?, ?)`,
			rule.ID, rule.Version, string(rule.Effect), string(scopeJSON), string(limitsJSON),
			rule.RuleSHA256, actor, rule.ApprovedCardID, fmtTime(rule.CreatedAt),
		)
		if revErr != nil {
			return wrapStorageErr("insert reviewer rule revision", revErr)
		}
		if matchedSugID != "" {
			if _, updErr := q.ExecContext(ctx, `
				UPDATE reviewer_suggestion
				SET status = 'accepted', accepted_rule_id = ?, updated_at = ?
				WHERE id = ? AND status = 'pending'`,
				rule.ID, fmtTime(rule.CreatedAt), matchedSugID,
			); updErr != nil {
				return wrapStorageErr("mark reviewer suggestion accepted", updErr)
			}
		}
		return nil
	})
	if err != nil {
		return Rule{}, err
	}
	return *rule, nil
}

func (s *Store) UpdateRule(ctx context.Context, rule *Rule, actor string, now time.Time) (Rule, error) {
	if rule == nil || strings.TrimSpace(rule.ID) == "" {
		return Rule{}, errf(ErrorCodeInvalidArgument, "reviewer: rule id must not be empty")
	}
	var updated Rule
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		existing, found, err := getRuleWithQueryer(ctx, q, rule.ID)
		if err != nil {
			return err
		}
		if !found {
			return errf(ErrorCodeNotFound, "reviewer: rule %q not found", rule.ID)
		}
		nextVersion := existing.Version + 1
		digest, err := ComputeRuleSHA256(rule.Effect, &rule.Scope, &rule.Limits)
		if err != nil {
			return err
		}
		scopeJSON, err := json.Marshal(rule.Scope)
		if err != nil {
			return fmt.Errorf("reviewer: marshal scope: %w", err)
		}
		limitsJSON, err := json.Marshal(rule.Limits)
		if err != nil {
			return fmt.Errorf("reviewer: marshal limits: %w", err)
		}
		expiresAt := rule.ExpiresAt
		if expiresAt == "" && rule.Limits.ExpiresAt != "" {
			expiresAt = rule.Limits.ExpiresAt
		}
		sentence := strings.TrimSpace(rule.Sentence)
		if sentence == "" {
			sentence = RenderRuleSentence(rule)
		}
		nowUTC := now.UTC()
		_, err = q.ExecContext(ctx, `
			UPDATE reviewer_rule
			SET version = ?, name = ?, description = ?, effect = ?, enabled = ?,
			    scope_json = ?, limits_json = ?, rule_sha256 = ?,
			    approved_card_id = ?, expires_at = ?, sentence = ?, updated_at = ?
			WHERE id = ?`,
			nextVersion, strings.TrimSpace(rule.Name), strings.TrimSpace(rule.Description),
			string(rule.Effect), boolToInt(rule.Enabled), string(scopeJSON), string(limitsJSON),
			digest, rule.ApprovedCardID, expiresAt, sentence, fmtTime(nowUTC), rule.ID,
		)
		if err != nil {
			return wrapStorageErr("update reviewer rule", err)
		}
		_, err = q.ExecContext(ctx, `
			INSERT INTO reviewer_rule_revision (
				rule_id, version, effect, scope_json, limits_json, rule_sha256,
				change_kind, actor, approved_card_id, created_at
			) VALUES (?, ?, ?, ?, ?, ?, 'update', ?, ?, ?)`,
			rule.ID, nextVersion, string(rule.Effect), string(scopeJSON), string(limitsJSON),
			digest, actor, rule.ApprovedCardID, fmtTime(nowUTC),
		)
		if err != nil {
			return wrapStorageErr("insert reviewer rule update revision", err)
		}
		updated = existing
		updated.Version = nextVersion
		updated.Name = strings.TrimSpace(rule.Name)
		updated.Description = strings.TrimSpace(rule.Description)
		updated.Effect = rule.Effect
		updated.Enabled = rule.Enabled
		updated.Scope = rule.Scope
		updated.Limits = rule.Limits
		updated.RuleSHA256 = digest
		updated.ApprovedCardID = rule.ApprovedCardID
		updated.ExpiresAt = expiresAt
		updated.Sentence = sentence
		updated.UpdatedAt = nowUTC
		return nil
	})
	if err != nil {
		return Rule{}, err
	}
	return updated, nil
}

func (s *Store) RevokeRule(ctx context.Context, ruleID, changeKind, reason, actor, approvedCardID string, now time.Time) (Rule, error) {
	if strings.TrimSpace(ruleID) == "" {
		return Rule{}, errf(ErrorCodeInvalidArgument, "reviewer: rule id must not be empty")
	}
	var updated Rule
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		existing, found, err := getRuleWithQueryer(ctx, q, ruleID)
		if err != nil {
			return err
		}
		if !found {
			return errf(ErrorCodeNotFound, "reviewer: rule %q not found", ruleID)
		}
		if !existing.Enabled && changeKind == "undo" {
			updated = existing
			return nil
		}
		nextVersion := existing.Version + 1
		scopeJSON, err := json.Marshal(existing.Scope)
		if err != nil {
			return fmt.Errorf("reviewer: marshal scope: %w", err)
		}
		limitsJSON, err := json.Marshal(existing.Limits)
		if err != nil {
			return fmt.Errorf("reviewer: marshal limits: %w", err)
		}
		nowUTC := now.UTC()
		nowStr := fmtTime(nowUTC)
		_, err = q.ExecContext(ctx, `
			UPDATE reviewer_rule
			SET version = ?, enabled = 0, revoked_at = ?, revoked_reason = ?, updated_at = ?
			WHERE id = ?`,
			nextVersion, nowStr, reason, nowStr, ruleID,
		)
		if err != nil {
			return wrapStorageErr("revoke reviewer rule", err)
		}
		_, err = q.ExecContext(ctx, `
			INSERT INTO reviewer_rule_revision (
				rule_id, version, effect, scope_json, limits_json, rule_sha256,
				change_kind, actor, approved_card_id, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ruleID, nextVersion, string(existing.Effect), string(scopeJSON), string(limitsJSON),
			existing.RuleSHA256, changeKind, actor, approvedCardID, nowStr,
		)
		if err != nil {
			return wrapStorageErr("insert reviewer revoke revision", err)
		}
		updated = existing
		updated.Version = nextVersion
		updated.Enabled = false
		updated.RevokedAt = nowStr
		updated.RevokedReason = reason
		updated.UpdatedAt = nowUTC
		return nil
	})
	if err != nil {
		return Rule{}, err
	}
	return updated, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getRuleWithQueryer(ctx context.Context, q queryer, ruleID string) (Rule, bool, error) {
	row := q.QueryRowContext(ctx, `SELECT `+ruleColumns+` FROM reviewer_rule WHERE id = ?`, ruleID)
	rule, err := scanRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Rule{}, false, nil
	}
	if err != nil {
		return Rule{}, false, wrapStorageErr("read reviewer rule", err)
	}
	return rule, true, nil
}

func (s *Store) GetRule(ctx context.Context, ruleID string) (Rule, bool, error) {
	return getRuleWithQueryer(ctx, sqlite.Conn(ctx, s.db), ruleID)
}

func (s *Store) ListRules(ctx context.Context, effectFilter string, enabledOnly *bool) ([]Rule, error) {
	var conds []string
	var args []any
	if effectFilter != "" {
		conds = append(conds, "effect = ?")
		args = append(args, effectFilter)
	}
	if enabledOnly != nil {
		conds = append(conds, "enabled = ?")
		args = append(args, boolToInt(*enabledOnly))
	}
	query := `SELECT ` + ruleColumns + ` FROM reviewer_rule`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, " AND ")
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, wrapStorageErr("list reviewer rules", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Rule
	for rows.Next() {
		r, scanErr := scanRule(rows)
		if scanErr != nil {
			return nil, wrapStorageErr("scan reviewer rule", scanErr)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapStorageErr("iterate reviewer rules", err)
	}
	return out, nil
}

func (s *Store) ListRuleRevisions(ctx context.Context, ruleID string) ([]RuleRevision, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT rule_id, version, effect, scope_json, limits_json, rule_sha256,
		       change_kind, actor, approved_card_id, created_at
		FROM reviewer_rule_revision
		WHERE rule_id = ?
		ORDER BY version ASC`, ruleID)
	if err != nil {
		return nil, wrapStorageErr("list reviewer rule revisions", err)
	}
	defer func() { _ = rows.Close() }()
	var out []RuleRevision
	for rows.Next() {
		var rev RuleRevision
		var effectStr, createdAt string
		if err := rows.Scan(
			&rev.RuleID, &rev.Version, &effectStr, &rev.ScopeJSON, &rev.LimitsJSON,
			&rev.RuleSHA256, &rev.ChangeKind, &rev.Actor, &rev.ApprovedCardID, &createdAt,
		); err != nil {
			return nil, wrapStorageErr("scan reviewer rule revision", err)
		}
		rev.Effect = RuleEffect(effectStr)
		if ts, pErr := parseTime(createdAt); pErr == nil {
			rev.CreatedAt = ts
		}
		out = append(out, rev)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapStorageErr("iterate reviewer rule revisions", err)
	}
	return out, nil
}

func (s *Store) InsertDecision(ctx context.Context, rec *DecisionRecord) error {
	if rec == nil {
		return errf(ErrorCodeInvalidArgument, "reviewer: decision record must not be nil")
	}
	if rec.ID == "" {
		id, err := newID("rvd_")
		if err != nil {
			return err
		}
		rec.ID = id
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO reviewer_decision (
			id, session_id, turn_id, tool_call_id, idempotency_key, effect_intent_id,
			tool_name, tool_version, operation_id, operation_class, trust_tier,
			request_digest, arguments_digest, tainted, verdict, rule_id, rule_version,
			confidence, reason, assessment_json, fallback_reason, model_definition_id,
			cost_micros, latency_ms, digest_sent_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.SessionID, rec.TurnID, rec.ToolCallID, rec.IdempotencyKey, rec.EffectIntentID,
		rec.ToolName, rec.ToolVersion, rec.OperationID, rec.OperationClass, rec.TrustTier,
		rec.RequestDigest, rec.ArgumentsDigest, boolToInt(rec.Tainted), rec.Verdict, rec.RuleID, rec.RuleVersion,
		rec.Confidence, rec.Reason, rec.AssessmentJSON, rec.FallbackReason, rec.ModelDefinitionID,
		rec.CostMicros, rec.LatencyMS, rec.DigestSentAt, fmtTime(rec.CreatedAt),
	)
	if err != nil {
		return wrapStorageErr("insert reviewer decision", err)
	}
	return nil
}

func localDayWindowUTC(now time.Time, loc *time.Location) (startUTC, nextUTC string) {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	next := start.AddDate(0, 0, 1)
	return fmtTime(start.UTC()), fmtTime(next.UTC())
}

func (s *Store) RecordApprovalWithinQuota(ctx context.Context, rec *DecisionRecord, rule *Rule, ownerLoc *time.Location, now time.Time) (bool, error) {
	if rec == nil || rule == nil {
		return false, errf(ErrorCodeInvalidArgument, "reviewer: decision and rule must not be nil")
	}
	if rec.ID == "" {
		id, err := newID("rvd_")
		if err != nil {
			return false, err
		}
		rec.ID = id
	}
	dayStart, dayEnd := localDayWindowUTC(now, ownerLoc)
	approved := false
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var dayCount int
		if err := q.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM reviewer_decision
			WHERE rule_id = ? AND verdict = 'approve' AND created_at >= ? AND created_at < ?`,
			rule.ID, dayStart, dayEnd,
		).Scan(&dayCount); err != nil {
			return wrapStorageErr("count rule daily approvals", err)
		}
		if rule.Limits.MaxApprovalsPerDay > 0 && dayCount >= rule.Limits.MaxApprovalsPerDay {
			return nil
		}
		var sessCount int
		if err := q.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM reviewer_decision
			WHERE rule_id = ? AND session_id = ? AND verdict = 'approve'`,
			rule.ID, rec.SessionID,
		).Scan(&sessCount); err != nil {
			return wrapStorageErr("count rule session approvals", err)
		}
		if rule.Limits.MaxApprovalsPerSession > 0 && sessCount >= rule.Limits.MaxApprovalsPerSession {
			return nil
		}
		_, err := q.ExecContext(ctx, `
			INSERT INTO reviewer_decision (
				id, session_id, turn_id, tool_call_id, idempotency_key, effect_intent_id,
				tool_name, tool_version, operation_id, operation_class, trust_tier,
				request_digest, arguments_digest, tainted, verdict, rule_id, rule_version,
				confidence, reason, assessment_json, fallback_reason, model_definition_id,
				cost_micros, latency_ms, digest_sent_at, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'approve', ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)`,
			rec.ID, rec.SessionID, rec.TurnID, rec.ToolCallID, rec.IdempotencyKey, rec.EffectIntentID,
			rec.ToolName, rec.ToolVersion, rec.OperationID, rec.OperationClass, rec.TrustTier,
			rec.RequestDigest, rec.ArgumentsDigest, boolToInt(rec.Tainted), rec.RuleID, rec.RuleVersion,
			rec.Confidence, rec.Reason, rec.AssessmentJSON, rec.FallbackReason, rec.ModelDefinitionID,
			rec.CostMicros, rec.LatencyMS, fmtTime(rec.CreatedAt),
		)
		if err != nil {
			return wrapStorageErr("insert approved reviewer decision", err)
		}
		approved = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return approved, nil
}

func (s *Store) LinkEffectIntent(ctx context.Context, decisionID, effectIntentID string) error {
	if strings.TrimSpace(decisionID) == "" || strings.TrimSpace(effectIntentID) == "" {
		return nil
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE reviewer_decision SET effect_intent_id = ? WHERE id = ?`,
		effectIntentID, decisionID,
	)
	if err != nil {
		return wrapStorageErr("link effect intent to reviewer decision", err)
	}
	return nil
}

func (s *Store) GetDecision(ctx context.Context, decisionID string) (DecisionRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, session_id, turn_id, tool_call_id, idempotency_key, effect_intent_id,
		       tool_name, tool_version, operation_id, operation_class, trust_tier,
		       request_digest, arguments_digest, tainted, verdict, rule_id, rule_version,
		       confidence, reason, assessment_json, fallback_reason, model_definition_id,
		       cost_micros, latency_ms, digest_sent_at, created_at
		FROM reviewer_decision WHERE id = ?`, decisionID)
	rec, err := scanDecision(row)
	if errors.Is(err, sql.ErrNoRows) {
		return DecisionRecord{}, false, nil
	}
	if err != nil {
		return DecisionRecord{}, false, wrapStorageErr("get reviewer decision", err)
	}
	return rec, true, nil
}

func scanDecision(scanner interface{ Scan(dest ...any) error }) (DecisionRecord, error) {
	var rec DecisionRecord
	var tainted int
	var createdAt string
	if err := scanner.Scan(
		&rec.ID, &rec.SessionID, &rec.TurnID, &rec.ToolCallID, &rec.IdempotencyKey, &rec.EffectIntentID,
		&rec.ToolName, &rec.ToolVersion, &rec.OperationID, &rec.OperationClass, &rec.TrustTier,
		&rec.RequestDigest, &rec.ArgumentsDigest, &tainted, &rec.Verdict, &rec.RuleID, &rec.RuleVersion,
		&rec.Confidence, &rec.Reason, &rec.AssessmentJSON, &rec.FallbackReason, &rec.ModelDefinitionID,
		&rec.CostMicros, &rec.LatencyMS, &rec.DigestSentAt, &createdAt,
	); err != nil {
		return DecisionRecord{}, err
	}
	rec.Tainted = tainted != 0
	if ts, err := parseTime(createdAt); err == nil {
		rec.CreatedAt = ts
	}
	return rec, nil
}

func (s *Store) ListDecisions(ctx context.Context, limit int) ([]DecisionRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, session_id, turn_id, tool_call_id, idempotency_key, effect_intent_id,
		       tool_name, tool_version, operation_id, operation_class, trust_tier,
		       request_digest, arguments_digest, tainted, verdict, rule_id, rule_version,
		       confidence, reason, assessment_json, fallback_reason, model_definition_id,
		       cost_micros, latency_ms, digest_sent_at, created_at
		FROM reviewer_decision
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, wrapStorageErr("list reviewer decisions", err)
	}
	defer func() { _ = rows.Close() }()
	var out []DecisionRecord
	for rows.Next() {
		rec, err := scanDecision(rows)
		if err != nil {
			return nil, wrapStorageErr("scan reviewer decision", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapStorageErr("iterate reviewer decisions", err)
	}
	return out, nil
}

func (s *Store) ListUndigestedDecisions(ctx context.Context) ([]DecisionRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, session_id, turn_id, tool_call_id, idempotency_key, effect_intent_id,
		       tool_name, tool_version, operation_id, operation_class, trust_tier,
		       request_digest, arguments_digest, tainted, verdict, rule_id, rule_version,
		       confidence, reason, assessment_json, fallback_reason, model_definition_id,
		       cost_micros, latency_ms, digest_sent_at, created_at
		FROM reviewer_decision
		WHERE digest_sent_at = '' AND verdict IN ('approve', 'deny')
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, wrapStorageErr("list undigested reviewer decisions", err)
	}
	defer func() { _ = rows.Close() }()
	var out []DecisionRecord
	for rows.Next() {
		rec, err := scanDecision(rows)
		if err != nil {
			return nil, wrapStorageErr("scan undigested reviewer decision", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapStorageErr("iterate undigested reviewer decisions", err)
	}
	return out, nil
}

func (s *Store) CountAllowedDecisionsSince(ctx context.Context, since time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, errf(ErrorCodeInvalidArgument, "reviewer store requires a database")
	}
	var count int
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT COUNT(*) FROM reviewer_decision WHERE verdict = 'approve' AND created_at >= ?`,
		fmtTime(since.UTC()),
	).Scan(&count); err != nil {
		return 0, wrapStorageErr("count allowed reviewer decisions", err)
	}
	return count, nil
}

func (s *Store) MarkDecisionsDigested(ctx context.Context, ids []string, sentAt time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return fmt.Errorf("reviewer: marshal digest ids: %w", err)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE reviewer_decision
		SET digest_sent_at = ?
		WHERE digest_sent_at = '' AND id IN (SELECT value FROM json_each(?))`,
		fmtTime(sentAt), string(rawIDs),
	)
	if err != nil {
		return wrapStorageErr("mark decisions digested", err)
	}
	return nil
}

func (s *Store) RuleDailyHitCounts(ctx context.Context, ownerLoc *time.Location, now time.Time) (map[string]int, error) {
	dayStart, dayEnd := localDayWindowUTC(now, ownerLoc)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT rule_id, COUNT(*)
		FROM reviewer_decision
		WHERE rule_id <> '' AND verdict = 'approve' AND created_at >= ? AND created_at < ?
		GROUP BY rule_id`, dayStart, dayEnd)
	if err != nil {
		return nil, wrapStorageErr("count daily rule hits", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var ruleID string
		var count int
		if err := rows.Scan(&ruleID, &count); err != nil {
			return nil, wrapStorageErr("scan daily rule hit count", err)
		}
		out[ruleID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, wrapStorageErr("iterate daily rule hit counts", err)
	}
	return out, nil
}

func (s *Store) RecordApprovalPattern(ctx context.Context, patternKey, toolName, operationID, shapeJSON string, approved bool, threshold, windowDays int, now time.Time) error {
	nowStr := fmtTime(now)
	windowCutoff := fmtTime(now.AddDate(0, 0, -windowDays))
	return sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var approvals, rejections int
		var firstSeen string
		err := q.QueryRowContext(ctx, `
			SELECT approval_count, rejection_count, first_seen_at
			FROM reviewer_approval_pattern WHERE pattern_key = ?`, patternKey).
			Scan(&approvals, &rejections, &firstSeen)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if approved {
				approvals = 1
			} else {
				rejections = 1
			}
			_, insErr := q.ExecContext(ctx, `
				INSERT INTO reviewer_approval_pattern (
					pattern_key, tool_name, operation_id, shape_json,
					approval_count, rejection_count, first_seen_at, last_seen_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				patternKey, toolName, operationID, shapeJSON, approvals, rejections, nowStr, nowStr,
			)
			if insErr != nil {
				return wrapStorageErr("insert approval pattern", insErr)
			}
		case err != nil:
			return wrapStorageErr("read approval pattern", err)
		default:
			if firstSeen < windowCutoff {
				approvals = 0
				rejections = 0
				firstSeen = nowStr
			}
			if approved {
				approvals++
			} else {
				rejections++
			}
			_, updErr := q.ExecContext(ctx, `
				UPDATE reviewer_approval_pattern
				SET approval_count = ?, rejection_count = ?, first_seen_at = ?, last_seen_at = ?
				WHERE pattern_key = ?`,
				approvals, rejections, firstSeen, nowStr, patternKey,
			)
			if updErr != nil {
				return wrapStorageErr("update approval pattern", updErr)
			}
		}

		if !approved || rejections > 0 || approvals < threshold {
			return nil
		}

		var existingStatus, cooldownUntil string
		err = q.QueryRowContext(ctx, `
			SELECT status, cooldown_until FROM reviewer_suggestion WHERE pattern_key = ?`, patternKey).
			Scan(&existingStatus, &cooldownUntil)
		if err == nil {
			if existingStatus == "pending" || existingStatus == "accepted" {
				return nil
			}
			if cooldownUntil != "" {
				if exp, pErr := parseTime(cooldownUntil); pErr == nil && exp.After(now.UTC()) {
					return nil
				}
			}
			_, updErr := q.ExecContext(ctx, `
				UPDATE reviewer_suggestion
				SET status = 'pending', evidence_count = ?, cooldown_until = '', updated_at = ?
				WHERE pattern_key = ?`,
				approvals, nowStr, patternKey,
			)
			if updErr != nil {
				return wrapStorageErr("reopen suggestion", updErr)
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return wrapStorageErr("check existing suggestion", err)
		}

		target := toolName
		if operationID != "" {
			target = operationID
		}
		draftScope, mErr := json.Marshal(RuleScope{
			Targets:             []string{target},
			ArgumentConstraints: constraintsFromPatternShape(shapeJSON),
		})
		if mErr != nil {
			return mErr
		}
		draftLimits, mErr := json.Marshal(RuleLimits{
			MaxApprovalsPerDay:     20,
			MaxApprovalsPerSession: 5,
			AllowedOrigins:         []string{"telegram", "discord", "app", "terminal"},
		})
		if mErr != nil {
			return mErr
		}
		sugID, idErr := newID("rvs_")
		if idErr != nil {
			return idErr
		}
		_, insErr := q.ExecContext(ctx, `
			INSERT INTO reviewer_suggestion (
				id, pattern_key, status, draft_name, draft_description,
				draft_scope_json, draft_limits_json, evidence_count,
				cooldown_until, accepted_rule_id, created_at, updated_at
			) VALUES (?, ?, 'pending', ?, ?, ?, ?, ?, '', '', ?, ?)`,
			sugID, patternKey,
			"Allow "+target,
			fmt.Sprintf("Auto-approve routine %s calls matching %d recent owner approvals", target, approvals),
			string(draftScope), string(draftLimits), approvals, nowStr, nowStr,
		)
		if insErr != nil {
			return wrapStorageErr("insert rule suggestion", insErr)
		}
		return nil
	})
}

func (s *Store) ListSuggestions(ctx context.Context, statusFilter string) ([]Suggestion, error) {
	query := `
		SELECT id, pattern_key, status, draft_name, draft_description,
		       draft_scope_json, draft_limits_json, evidence_count,
		       cooldown_until, accepted_rule_id, created_at, updated_at
		FROM reviewer_suggestion`
	var args []any
	if statusFilter != "" {
		query += ` WHERE status = ?`
		args = append(args, statusFilter)
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, wrapStorageErr("list reviewer suggestions", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Suggestion
	for rows.Next() {
		var sug Suggestion
		var createdAt, updatedAt string
		if err := rows.Scan(
			&sug.ID, &sug.PatternKey, &sug.Status, &sug.DraftName, &sug.DraftDescription,
			&sug.DraftScopeJSON, &sug.DraftLimitsJSON, &sug.EvidenceCount,
			&sug.CooldownUntil, &sug.AcceptedRuleID, &createdAt, &updatedAt,
		); err != nil {
			return nil, wrapStorageErr("scan reviewer suggestion", err)
		}
		if ts, pErr := parseTime(createdAt); pErr == nil {
			sug.CreatedAt = ts
		}
		if ts, pErr := parseTime(updatedAt); pErr == nil {
			sug.UpdatedAt = ts
		}
		out = append(out, sug)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapStorageErr("iterate reviewer suggestions", err)
	}
	return out, nil
}

func (s *Store) PatternShape(ctx context.Context, patternKey string) (string, error) {
	var shapeJSON string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT shape_json FROM reviewer_approval_pattern WHERE pattern_key = ?`,
		patternKey,
	).Scan(&shapeJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", wrapStorageErr("read reviewer approval pattern shape", err)
	}
	return shapeJSON, nil
}

func constraintsFromPatternShape(shapeJSON string) []ArgumentConstraint {
	var parsed struct {
		Keys []string `json:"keys"`
	}
	if err := json.Unmarshal([]byte(shapeJSON), &parsed); err != nil || len(parsed.Keys) == 0 {
		return nil
	}
	out := make([]ArgumentConstraint, 0, min(len(parsed.Keys), maxRuleConstraints))
	for _, rawKey := range parsed.Keys {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		limit := float64(defaultSuggestionArgMaxLength)
		out = append(out, ArgumentConstraint{
			Field:  key,
			Op:     constraintOpMaxLength,
			Number: &limit,
		})
		if len(out) >= maxRuleConstraints {
			break
		}
	}
	return out
}

func (s *Store) findMatchingPendingSuggestionID(ctx context.Context, rule *Rule) (string, error) {
	if rule == nil || rule.Effect != RuleEffectAllow || len(rule.Scope.Targets) == 0 {
		return "", nil
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, draft_name, draft_description, draft_scope_json
		FROM reviewer_suggestion
		WHERE status = 'pending'
		ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return "", wrapStorageErr("query pending reviewer suggestions", err)
	}
	defer func() { _ = rows.Close() }()
	ruleName := strings.TrimSpace(rule.Name)
	ruleDesc := strings.TrimSpace(rule.Description)
	for rows.Next() {
		var id, draftName, draftDesc, draftScopeJSON string
		if scanErr := rows.Scan(&id, &draftName, &draftDesc, &draftScopeJSON); scanErr != nil {
			return "", wrapStorageErr("scan pending reviewer suggestion", scanErr)
		}
		var draftScope RuleScope
		if unmarshalErr := json.Unmarshal([]byte(draftScopeJSON), &draftScope); unmarshalErr != nil {
			continue
		}
		if !slices.Equal(draftScope.Targets, rule.Scope.Targets) {
			continue
		}
		if strings.TrimSpace(draftName) == ruleName ||
			strings.TrimSpace(draftDesc) == ruleDesc ||
			strings.Contains(ruleDesc, id) {
			return id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", wrapStorageErr("iterate pending reviewer suggestions", err)
	}
	return "", nil
}

func (s *Store) GetSuggestion(ctx context.Context, id string) (Suggestion, bool, error) {
	if strings.TrimSpace(id) == "" {
		return Suggestion{}, false, errf(ErrorCodeInvalidArgument, "reviewer: suggestion id must not be empty")
	}
	var sug Suggestion
	var createdAt, updatedAt string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, pattern_key, status, draft_name, draft_description,
		       draft_scope_json, draft_limits_json, evidence_count,
		       cooldown_until, accepted_rule_id, created_at, updated_at
		FROM reviewer_suggestion WHERE id = ?`, id).Scan(
		&sug.ID, &sug.PatternKey, &sug.Status, &sug.DraftName, &sug.DraftDescription,
		&sug.DraftScopeJSON, &sug.DraftLimitsJSON, &sug.EvidenceCount,
		&sug.CooldownUntil, &sug.AcceptedRuleID, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Suggestion{}, false, nil
	}
	if err != nil {
		return Suggestion{}, false, wrapStorageErr("get reviewer suggestion", err)
	}
	if ts, pErr := parseTime(createdAt); pErr == nil {
		sug.CreatedAt = ts
	}
	if ts, pErr := parseTime(updatedAt); pErr == nil {
		sug.UpdatedAt = ts
	}
	return sug, true, nil
}

func (s *Store) MarkSuggestionAccepted(ctx context.Context, id, ruleID string, now time.Time) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(ruleID) == "" {
		return errf(ErrorCodeInvalidArgument, "reviewer: suggestion id and rule id are required")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE reviewer_suggestion
		SET status = 'accepted', accepted_rule_id = ?, updated_at = ?
		WHERE id = ? AND status = 'pending'`,
		ruleID, fmtTime(now), id,
	)
	if err != nil {
		return wrapStorageErr("accept reviewer suggestion", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errf(ErrorCodeConflict, "reviewer: suggestion %q is not pending", id)
	}
	return nil
}

func (s *Store) RecentApprovedTargetCounts(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT tool_name, operation_id, approval_count
		FROM reviewer_approval_pattern
		WHERE last_seen_at >= ?`, fmtTime(since))
	if err != nil {
		return nil, wrapStorageErr("list recent approval target counts", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var toolName, opID string
		var count int
		if err := rows.Scan(&toolName, &opID, &count); err != nil {
			return nil, wrapStorageErr("scan recent approval target count", err)
		}
		if toolName != "" {
			out[toolName] += count
		}
		if opID != "" && opID != toolName {
			out[opID] += count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, wrapStorageErr("iterate recent approval target counts", err)
	}
	return out, nil
}

func (s *Store) DismissSuggestion(ctx context.Context, id string, cooldownDays int, now time.Time) error {
	if strings.TrimSpace(id) == "" {
		return errf(ErrorCodeInvalidArgument, "reviewer: suggestion id must not be empty")
	}
	cooldown := fmtTime(now.AddDate(0, 0, cooldownDays))
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE reviewer_suggestion
		SET status = 'dismissed', cooldown_until = ?, updated_at = ?
		WHERE id = ?`,
		cooldown, fmtTime(now), id,
	)
	if err != nil {
		return wrapStorageErr("dismiss reviewer suggestion", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errf(ErrorCodeNotFound, "reviewer: suggestion %q not found", id)
	}
	return nil
}

func (s *Store) EraseSession(ctx context.Context, sessionID string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM reviewer_decision WHERE session_id = ?`, sessionID)
	if err != nil {
		return wrapStorageErr("erase session reviewer decisions", err)
	}
	return nil
}

func (s *Store) SweepRetention(ctx context.Context, now time.Time, decisionDays, patternDays int) error {
	decCutoff := fmtTime(now.AddDate(0, 0, -decisionDays))
	patCutoff := fmtTime(now.AddDate(0, 0, -patternDays))
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM reviewer_decision WHERE created_at < ?`, decCutoff); err != nil {
		return wrapStorageErr("prune old reviewer decisions", err)
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM reviewer_approval_pattern WHERE last_seen_at < ?`, patCutoff); err != nil {
		return wrapStorageErr("prune old reviewer patterns", err)
	}
	return nil
}

type SessionLister interface {
	SessionIDs(ctx context.Context, principalID string, runs bool) ([]string, error)
}

type SessionEraser struct {
	db       *sql.DB
	sessions SessionLister
}

func NewSessionEraser(db *sql.DB, sessions SessionLister) *SessionEraser {
	return &SessionEraser{db: db, sessions: sessions}
}

func (e *SessionEraser) ErasePrincipal(ctx context.Context, state *principal.ErasureState) error {
	if e == nil || e.db == nil || e.sessions == nil {
		return fault.New(ErrorCodeStorage, "reviewer session eraser is not initialized")
	}
	if state == nil {
		return fault.New(ErrorCodeInvalidArgument, "reviewer session eraser requires erasure state")
	}
	scope := state.Scope()
	if !scope.Apply {
		return nil
	}
	normal, err := e.sessions.SessionIDs(ctx, scope.PrincipalID, false)
	if err != nil {
		return fmt.Errorf("reviewer: list principal sessions: %w", err)
	}
	runs, err := e.sessions.SessionIDs(ctx, scope.PrincipalID, true)
	if err != nil {
		return fmt.Errorf("reviewer: list principal run sessions: %w", err)
	}
	store, err := NewStore(e.db)
	if err != nil {
		return err
	}
	for _, id := range append(normal, runs...) {
		if err := store.EraseSession(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
