package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	utcNanoLayout     = "2006-01-02T15:04:05.000000000Z"
	maxAuditListLimit = 500
)

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop store db must not be nil")
	}
	return &Store{db: db}, nil
}

func formatUTCNano(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(utcNanoLayout)
}

func parseUTCNano(raw string) time.Time {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func mapSQLiteErr(err error, contextMsg string) error {
	if err == nil {
		return nil
	}
	classified := sqlite.Classify(err)
	switch {
	case fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique):
		return Wrapf(ErrorCodeInvalidArgument, classified, "%s", contextMsg)
	default:
		return Wrapf(ErrorCodeStorageFailed, classified, "%s", contextMsg)
	}
}

func (s *Store) UpsertNodePolicy(ctx context.Context, policy *NodePolicy) error {
	if s == nil || policy == nil {
		return Errorf(ErrorCodeInvalidArgument, "policy must not be nil")
	}
	if strings.TrimSpace(policy.DeviceID) == "" || strings.TrimSpace(policy.OwnerID) == "" {
		return Errorf(ErrorCodeInvalidArgument, "device_id and owner_id are required")
	}
	apps := policy.AllowedApps
	if policy.OwnerEnabled {
		var err error
		apps, err = NormalizeAllowedApps(apps)
		if err != nil {
			return err
		}
	} else if apps == nil {
		apps = []string{}
	}
	appsJSON, err := json.Marshal(apps)
	if err != nil {
		return Wrapf(ErrorCodeInvalidArgument, err, "encode allowed_apps")
	}
	sensitiveApps, err := NormalizeSensitiveApps(policy.SensitiveApps)
	if err != nil {
		return err
	}
	sensitiveJSON, err := json.Marshal(sensitiveApps)
	if err != nil {
		return Wrapf(ErrorCodeInvalidArgument, err, "encode sensitive_apps")
	}
	hotkey := strings.TrimSpace(policy.PanicHotkey)
	if hotkey == "" {
		hotkey = "Ctrl+Alt+Esc"
	}
	updatedAt := policy.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO desktop_node_policy (
			device_id, owner_id, owner_enabled, allowed_apps_json, sensitive_apps_json,
			builtin_denylist_enabled, manifest_sha256,
			require_screen_unlocked, panic_hotkey, approved_at, approved_by,
			approval_token_id, revoked_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET
			owner_id = excluded.owner_id,
			owner_enabled = excluded.owner_enabled,
			allowed_apps_json = excluded.allowed_apps_json,
			sensitive_apps_json = excluded.sensitive_apps_json,
			builtin_denylist_enabled = excluded.builtin_denylist_enabled,
			manifest_sha256 = excluded.manifest_sha256,
			require_screen_unlocked = excluded.require_screen_unlocked,
			panic_hotkey = excluded.panic_hotkey,
			approved_at = excluded.approved_at,
			approved_by = excluded.approved_by,
			approval_token_id = excluded.approval_token_id,
			revoked_at = excluded.revoked_at,
			updated_at = excluded.updated_at
	`,
		policy.DeviceID,
		policy.OwnerID,
		boolToInt(policy.OwnerEnabled),
		string(appsJSON),
		string(sensitiveJSON),
		boolToInt(policy.EffectiveBuiltinDenylistEnabled()),
		policy.ManifestSHA256,
		boolToInt(policy.RequireScreenUnlocked),
		hotkey,
		formatUTCNano(policy.ApprovedAt),
		policy.ApprovedBy,
		policy.ApprovalTokenID,
		formatUTCNano(policy.RevokedAt),
		formatUTCNano(updatedAt),
	)
	return mapSQLiteErr(err, "upsert desktop node policy")
}

func (s *Store) GetNodePolicy(ctx context.Context, deviceID string) (NodePolicy, bool, error) {
	if s == nil || strings.TrimSpace(deviceID) == "" {
		return NodePolicy{}, false, Errorf(ErrorCodeInvalidArgument, "device_id is required")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT device_id, owner_id, owner_enabled, allowed_apps_json, sensitive_apps_json,
		       builtin_denylist_enabled, manifest_sha256,
		       require_screen_unlocked, panic_hotkey, approved_at, approved_by,
		       approval_token_id, revoked_at, updated_at
		FROM desktop_node_policy
		WHERE device_id = ?
	`, deviceID)

	var (
		p               NodePolicy
		ownerEnabled    int
		appsJSON        string
		sensitiveJSON   string
		builtinDenylist int
		requireUnlocked int
		approvedAt      string
		revokedAt       string
		updatedAt       string
	)
	err := row.Scan(
		&p.DeviceID, &p.OwnerID, &ownerEnabled, &appsJSON, &sensitiveJSON,
		&builtinDenylist, &p.ManifestSHA256,
		&requireUnlocked, &p.PanicHotkey, &approvedAt, &p.ApprovedBy,
		&p.ApprovalTokenID, &revokedAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return NodePolicy{}, false, nil
	}
	if err != nil {
		return NodePolicy{}, false, mapSQLiteErr(err, "get desktop node policy")
	}
	p.OwnerEnabled = ownerEnabled == 1
	builtinEnabled := builtinDenylist == 1
	p.BuiltinDenylistEnabled = &builtinEnabled
	p.RequireScreenUnlocked = requireUnlocked == 1
	p.ApprovedAt = parseUTCNano(approvedAt)
	p.RevokedAt = parseUTCNano(revokedAt)
	p.UpdatedAt = parseUTCNano(updatedAt)
	if err := json.Unmarshal([]byte(appsJSON), &p.AllowedApps); err != nil {
		return NodePolicy{}, false, Wrapf(ErrorCodeStorageFailed, err, "decode allowed_apps_json")
	}
	if err := json.Unmarshal([]byte(sensitiveJSON), &p.SensitiveApps); err != nil {
		return NodePolicy{}, false, Wrapf(ErrorCodeStorageFailed, err, "decode sensitive_apps_json")
	}
	return p, true, nil
}

func (s *Store) RevokeNodePolicy(ctx context.Context, deviceID string, now time.Time) error {
	if s == nil || strings.TrimSpace(deviceID) == "" {
		return Errorf(ErrorCodeInvalidArgument, "device_id is required")
	}
	ts := formatUTCNano(now.UTC())
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE desktop_node_policy
		SET owner_enabled = 0, revoked_at = ?, updated_at = ?
		WHERE device_id = ?
	`, ts, ts, deviceID)
	return mapSQLiteErr(err, "revoke desktop node policy")
}

func (s *Store) CreateSession(ctx context.Context, rec *SessionRecord) error {
	if s == nil || rec == nil {
		return Errorf(ErrorCodeInvalidArgument, "session record must not be nil")
	}
	mode := rec.Mode
	if mode == "" {
		if rec.TargetKind == TargetNode {
			mode = ModeGuide
		} else {
			mode = ModeBackground
		}
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO desktop_session (
			id, owner_id, conversation_session_id, target_kind, mode, talk_session_id,
			device_id, state, step_count, max_steps, abort_reason, compiled_skill_id, started_at, ended_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		rec.ID,
		rec.OwnerID,
		rec.ConversationSessionID,
		string(rec.TargetKind),
		string(mode),
		rec.TalkSessionID,
		rec.DeviceID,
		string(rec.State),
		rec.StepCount,
		rec.MaxSteps,
		rec.AbortReason,
		rec.CompiledSkillID,
		formatUTCNano(rec.StartedAt),
		formatUTCNano(rec.EndedAt),
		formatUTCNano(rec.UpdatedAt),
	)
	return mapSQLiteErr(err, "create desktop session")
}

func (s *Store) UpdateSessionMode(ctx context.Context, sessionID string, mode SessionMode, updatedAt time.Time) error {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return Errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE desktop_session
		SET mode = ?, updated_at = ?
		WHERE id = ?
	`, string(mode), formatUTCNano(updatedAt), sessionID)
	if err != nil {
		return mapSQLiteErr(err, "update desktop session mode")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return mapSQLiteErr(err, "check desktop session mode update rows")
	}
	if n == 0 {
		return Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	return nil
}

func (s *Store) UpdateSessionState(ctx context.Context, sessionID string, state SessionState, stepCount int, abortReason string, endedAt, updatedAt time.Time) error {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return Errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE desktop_session
		SET state = ?, step_count = ?, abort_reason = ?, ended_at = ?, updated_at = ?
		WHERE id = ?
	`, string(state), stepCount, abortReason, formatUTCNano(endedAt), formatUTCNano(updatedAt), sessionID)
	if err != nil {
		return mapSQLiteErr(err, "update desktop session")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return mapSQLiteErr(err, "check desktop session update rows")
	}
	if n == 0 {
		return Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	return nil
}

func (s *Store) UpdateSessionStateIfCurrent(ctx context.Context, sessionID string, expectedState, nextState SessionState, stepCount int, abortReason string, endedAt, updatedAt time.Time) (bool, error) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return false, Errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE desktop_session
		SET state = ?, step_count = ?, abort_reason = ?, ended_at = ?, updated_at = ?
		WHERE id = ? AND state = ?
	`, string(nextState), stepCount, abortReason, formatUTCNano(endedAt), formatUTCNano(updatedAt), sessionID, string(expectedState))
	if err != nil {
		return false, mapSQLiteErr(err, "update desktop session state conditionally")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, mapSQLiteErr(err, "check conditional desktop session update rows")
	}
	return n > 0, nil
}

func (s *Store) UpdateSessionCompiledSkillID(ctx context.Context, sessionID, compiledSkillID string, updatedAt time.Time) error {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return Errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE desktop_session
		SET compiled_skill_id = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(compiledSkillID), formatUTCNano(updatedAt), sessionID)
	if err != nil {
		return mapSQLiteErr(err, "update desktop session compiled skill id")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return mapSQLiteErr(err, "check desktop session compiled skill update rows")
	}
	if n == 0 {
		return Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	return nil
}

func (s *Store) GetSession(ctx context.Context, sessionID string) (SessionRecord, bool, error) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return SessionRecord{}, false, Errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, owner_id, conversation_session_id, target_kind, mode, talk_session_id,
		       device_id, state, step_count, max_steps, abort_reason, compiled_skill_id, started_at, ended_at, updated_at
		FROM desktop_session
		WHERE id = ?
	`, sessionID)

	var (
		rec       SessionRecord
		target    string
		mode      string
		state     string
		startedAt string
		endedAt   string
		updatedAt string
	)
	err := row.Scan(
		&rec.ID, &rec.OwnerID, &rec.ConversationSessionID, &target, &mode, &rec.TalkSessionID,
		&rec.DeviceID, &state, &rec.StepCount, &rec.MaxSteps, &rec.AbortReason, &rec.CompiledSkillID, &startedAt, &endedAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionRecord{}, false, nil
	}
	if err != nil {
		return SessionRecord{}, false, mapSQLiteErr(err, "get desktop session")
	}
	rec.TargetKind = TargetKind(target)
	rec.Mode = SessionMode(mode)
	rec.State = SessionState(state)
	rec.StartedAt = parseUTCNano(startedAt)
	rec.EndedAt = parseUTCNano(endedAt)
	rec.UpdatedAt = parseUTCNano(updatedAt)
	return rec, true, nil
}

func (s *Store) AppendAudit(ctx context.Context, entry *ActionAuditEntry) error {
	if s == nil || entry == nil {
		return Errorf(ErrorCodeInvalidArgument, "audit entry must not be nil")
	}
	locatorJSON := strings.TrimSpace(entry.StepLocatorJSON)
	if locatorJSON == "" {
		locatorJSON = "{}"
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO desktop_action_audit (
			id, session_id, step_seq, effect_intent_id, operation_id, action_kind,
			target_app_id, target_summary_redacted, step_locator_json, commit_class, approval_token_id,
			pre_screenshot_artifact_id, post_screenshot_artifact_id,
			pre_screen_hash, post_screen_hash, outcome, error_code, duration_ms, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		entry.ID,
		entry.SessionID,
		entry.StepSeq,
		entry.EffectIntentID,
		entry.OperationID,
		entry.ActionKind,
		entry.TargetAppID,
		entry.TargetSummaryRedacted,
		locatorJSON,
		string(entry.CommitClass),
		entry.ApprovalTokenID,
		entry.PreScreenshotArtifactID,
		entry.PostScreenshotArtifactID,
		entry.PreScreenHash,
		entry.PostScreenHash,
		string(entry.Outcome),
		entry.ErrorCode,
		entry.DurationMs,
		formatUTCNano(entry.CreatedAt),
	)
	return mapSQLiteErr(err, "append desktop action audit")
}

func (s *Store) ListAudit(ctx context.Context, sessionID string, limit int) ([]ActionAuditEntry, error) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	if limit <= 0 || limit > maxAuditListLimit {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit must be between 1 and %d", maxAuditListLimit)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, session_id, step_seq, effect_intent_id, operation_id, action_kind,
		       target_app_id, target_summary_redacted, step_locator_json, commit_class, approval_token_id,
		       pre_screenshot_artifact_id, post_screenshot_artifact_id,
		       pre_screen_hash, post_screen_hash, outcome, error_code, duration_ms, created_at
		FROM desktop_action_audit
		WHERE session_id = ?
		ORDER BY step_seq ASC
		LIMIT ?
	`, sessionID, limit)
	if err != nil {
		return nil, mapSQLiteErr(err, "list desktop action audit")
	}
	defer func() { _ = rows.Close() }()

	var out []ActionAuditEntry
	for rows.Next() {
		var (
			e           ActionAuditEntry
			commitClass string
			outcome     string
			createdAt   string
		)
		if scanErr := rows.Scan(
			&e.ID, &e.SessionID, &e.StepSeq, &e.EffectIntentID, &e.OperationID, &e.ActionKind,
			&e.TargetAppID, &e.TargetSummaryRedacted, &e.StepLocatorJSON, &commitClass, &e.ApprovalTokenID,
			&e.PreScreenshotArtifactID, &e.PostScreenshotArtifactID,
			&e.PreScreenHash, &e.PostScreenHash, &outcome, &e.ErrorCode, &e.DurationMs, &createdAt,
		); scanErr != nil {
			return nil, mapSQLiteErr(scanErr, "scan desktop action audit")
		}
		e.CommitClass = CommitClass(commitClass)
		e.Outcome = ActionOutcome(outcome)
		e.CreatedAt = parseUTCNano(createdAt)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteErr(err, "iterate desktop action audit")
	}
	return out, nil
}

func (s *Store) ListExpiredAuditArtifacts(ctx context.Context, cutoff time.Time, limit int) ([]string, error) {
	if s == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop store must not be nil")
	}
	if limit <= 0 || limit > maxAuditListLimit {
		limit = maxAuditListLimit
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT pre_screenshot_artifact_id, post_screenshot_artifact_id
		FROM desktop_action_audit
		WHERE created_at < ?
		ORDER BY created_at ASC
		LIMIT ?
	`, formatUTCNano(cutoff), limit)
	if err != nil {
		return nil, mapSQLiteErr(err, "list expired desktop audit artifacts")
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[string]bool)
	var ids []string
	for rows.Next() {
		var preID, postID string
		if scanErr := rows.Scan(&preID, &postID); scanErr != nil {
			return nil, mapSQLiteErr(scanErr, "scan expired desktop audit artifacts")
		}
		for _, id := range []string{preID, postID} {
			if id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteErr(err, "iterate expired desktop audit artifacts")
	}
	return ids, nil
}

func (s *Store) ListNodePolicies(ctx context.Context, ownerID string) ([]NodePolicy, error) {
	if s == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT device_id, owner_id, owner_enabled, allowed_apps_json, sensitive_apps_json,
		       builtin_denylist_enabled, manifest_sha256, require_screen_unlocked, panic_hotkey,
		       approved_at, approved_by, approval_token_id, revoked_at, updated_at
		FROM desktop_node_policy
		WHERE owner_id = ?
		ORDER BY device_id ASC
	`, ownerID)
	if err != nil {
		return nil, mapSQLiteErr(err, "list desktop node policies")
	}
	defer func() { _ = rows.Close() }()

	var out []NodePolicy
	for rows.Next() {
		var (
			p               NodePolicy
			ownerEnabled    int
			allowedJSON     string
			sensitiveJSON   string
			builtinDenylist int
			requireUnlocked int
			approvedAt      string
			revokedAt       string
			updatedAt       string
		)
		if scanErr := rows.Scan(
			&p.DeviceID, &p.OwnerID, &ownerEnabled, &allowedJSON, &sensitiveJSON,
			&builtinDenylist, &p.ManifestSHA256, &requireUnlocked, &p.PanicHotkey,
			&approvedAt, &p.ApprovedBy, &p.ApprovalTokenID, &revokedAt, &updatedAt,
		); scanErr != nil {
			return nil, mapSQLiteErr(scanErr, "scan desktop node policy")
		}
		p.OwnerEnabled = ownerEnabled == 1
		p.RequireScreenUnlocked = requireUnlocked == 1
		builtinBool := builtinDenylist == 1
		p.BuiltinDenylistEnabled = &builtinBool
		_ = json.Unmarshal([]byte(allowedJSON), &p.AllowedApps)
		_ = json.Unmarshal([]byte(sensitiveJSON), &p.SensitiveApps)
		p.ApprovedAt = parseUTCNano(approvedAt)
		p.RevokedAt = parseUTCNano(revokedAt)
		p.UpdatedAt = parseUTCNano(updatedAt)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteErr(err, "iterate desktop node policies")
	}
	return out, nil
}

func (s *Store) ListOwnerSessions(ctx context.Context, ownerID string, limit int) ([]SessionRecord, error) {
	if s == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, conversation_session_id, target_kind, mode, talk_session_id,
		       device_id, state, step_count, max_steps, abort_reason, compiled_skill_id, started_at, ended_at, updated_at
		FROM desktop_session
		WHERE owner_id = ?
		ORDER BY updated_at DESC
		LIMIT ?
	`, strings.TrimSpace(ownerID), limit)
	if err != nil {
		return nil, mapSQLiteErr(err, "list owner desktop sessions")
	}
	defer func() { _ = rows.Close() }()
	out := make([]SessionRecord, 0)
	for rows.Next() {
		var (
			rec       SessionRecord
			target    string
			mode      string
			state     string
			startedAt string
			endedStr  string
			updatedAt string
		)
		if scanErr := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.ConversationSessionID, &target, &mode, &rec.TalkSessionID,
			&rec.DeviceID, &state, &rec.StepCount, &rec.MaxSteps, &rec.AbortReason, &rec.CompiledSkillID, &startedAt, &endedStr, &updatedAt,
		); scanErr != nil {
			return nil, mapSQLiteErr(scanErr, "scan owner desktop session")
		}
		rec.TargetKind = TargetKind(target)
		rec.Mode = SessionMode(mode)
		rec.State = SessionState(state)
		rec.StartedAt = parseUTCNano(startedAt)
		rec.EndedAt = parseUTCNano(endedStr)
		rec.UpdatedAt = parseUTCNano(updatedAt)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteErr(err, "iterate owner desktop sessions")
	}
	return out, nil
}

func (s *Store) AbortAllNonTerminalSessions(ctx context.Context, ownerID, reason string, endedAt time.Time) ([]SessionRecord, error) {
	return s.abortNonTerminalSessions(ctx, ownerID, "", reason, endedAt)
}

func (s *Store) AbortDeviceNonTerminalSessions(ctx context.Context, ownerID, deviceID, reason string, endedAt time.Time) ([]SessionRecord, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "device_id is required")
	}
	return s.abortNonTerminalSessions(ctx, ownerID, strings.TrimSpace(deviceID), reason, endedAt)
}

func (s *Store) abortNonTerminalSessions(ctx context.Context, ownerID, deviceID, reason string, endedAt time.Time) ([]SessionRecord, error) {
	if s == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop store must not be nil")
	}
	ts := formatUTCNano(endedAt.UTC())
	trimmedOwner := strings.TrimSpace(ownerID)
	trimmedDevice := strings.TrimSpace(deviceID)
	var aborted []SessionRecord
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var conds []string
		var args []any
		conds = append(conds, "state NOT IN ('completed', 'failed', 'aborted_panic')")
		if trimmedOwner != "" {
			conds = append(conds, "owner_id = ?")
			args = append(args, trimmedOwner)
		}
		if trimmedDevice != "" {
			conds = append(conds, "device_id = ?")
			args = append(args, trimmedDevice)
		}
		whereClause := strings.Join(conds, " AND ")

		rows, qErr := conn.QueryContext(txCtx, `
			SELECT id, owner_id, conversation_session_id, target_kind, mode, talk_session_id,
			       device_id, state, step_count, max_steps, abort_reason, compiled_skill_id, started_at, ended_at, updated_at
			FROM desktop_session
			WHERE `+whereClause+`
			ORDER BY started_at ASC
		`, args...)
		if qErr != nil {
			return mapSQLiteErr(qErr, "list non-terminal desktop sessions")
		}
		if sErr := func() error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var (
					rec       SessionRecord
					target    string
					mode      string
					state     string
					startedAt string
					endedStr  string
					updatedAt string
				)
				if scanErr := rows.Scan(
					&rec.ID, &rec.OwnerID, &rec.ConversationSessionID, &target, &mode, &rec.TalkSessionID,
					&rec.DeviceID, &state, &rec.StepCount, &rec.MaxSteps, &rec.AbortReason, &rec.CompiledSkillID, &startedAt, &endedStr, &updatedAt,
				); scanErr != nil {
					return mapSQLiteErr(scanErr, "scan non-terminal desktop session")
				}
				rec.TargetKind = TargetKind(target)
				rec.Mode = SessionMode(mode)
				rec.State = StateAbortedPanic
				rec.AbortReason = reason
				rec.StartedAt = parseUTCNano(startedAt)
				rec.EndedAt = endedAt.UTC()
				rec.UpdatedAt = endedAt.UTC()
				aborted = append(aborted, rec)
			}
			if rErr := rows.Err(); rErr != nil {
				return mapSQLiteErr(rErr, "iterate non-terminal desktop sessions")
			}
			return nil
		}(); sErr != nil {
			return sErr
		}

		if len(aborted) > 0 {
			updateArgs := append([]any{reason, ts, ts}, args...)
			if _, uErr := conn.ExecContext(txCtx, `
				UPDATE desktop_session
				SET state = 'aborted_panic', abort_reason = ?, ended_at = ?, updated_at = ?
				WHERE `+whereClause, updateArgs...); uErr != nil {
				return mapSQLiteErr(uErr, "abort non-terminal desktop sessions")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return aborted, nil
}
