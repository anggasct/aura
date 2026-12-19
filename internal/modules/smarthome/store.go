package smarthome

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
	fixedTimeFormat = "2006-01-02T15:04:05.000000000Z"
	entityColumns   = `entity_id, domain, device_class, area_id, area_name, friendly_name, status, access_mode, hazard_floor, hazard_class, last_state, last_attributes_json, last_changed_at, synced_at, approved_at, approved_by, updated_at`
	ruleColumns     = `id, owner_id, name, priority, entity_filter_json, event_kind, predicate_json, script_skill_ref, script_rel_path, script_sha256, action_kind, action_config_json, cooldown_seconds, debounce_seconds, enabled, last_fired_at, fire_count, created_at, updated_at`
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome store requires a database")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(fixedTimeFormat)
}

func parseTime(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func storageErr(detail string, err error) error {
	if err == nil {
		return nil
	}
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) {
		return wrapError(ErrorCodeConflict, detail, classified)
	}
	return wrapError(ErrorCodeStorageFailed, detail, classified)
}

func (s *SQLiteStore) UpsertSyncedEntity(ctx context.Context, snap *EntitySnapshot, now time.Time) (EntityRecord, error) {
	if s == nil || s.db == nil {
		return EntityRecord{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if snap == nil {
		return EntityRecord{}, errorf(ErrorCodeInvalidArgument, "entity snapshot must not be nil")
	}
	if !IsValidEntityID(snap.EntityID) {
		return EntityRecord{}, errorf(ErrorCodeInvalidArgument, "invalid entity id %q", snap.EntityID)
	}
	dom := strings.ToLower(strings.TrimSpace(snap.Domain))
	if dom == "" {
		dom = entityDomain(snap.EntityID)
	}
	if !IsValidDomain(dom) {
		return EntityRecord{}, errorf(ErrorCodeInvalidArgument, "invalid domain %q", dom)
	}
	dc := SanitizeUntrustedText(snap.DeviceClass, 64)
	areaID := SanitizeUntrustedText(snap.AreaID, 64)
	areaName := SanitizeUntrustedText(snap.AreaName, 128)
	friendly := SanitizeUntrustedText(snap.FriendlyName, maxFriendlyNameRunes)
	state := SanitizeUntrustedText(snap.State, maxStateRunes)
	_, attrJSON := SanitizeAttributesJSON(snap.Attributes)
	floor := ComputeHazardFloor(dom, dc)
	defClass := DefaultHazardClass(dom, dc)
	nowStr := formatTime(now.UTC())
	changedStr := formatTime(snap.LastChangedAt)

	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
INSERT INTO smarthome_entity (
    entity_id, domain, device_class, area_id, area_name, friendly_name,
    status, access_mode, hazard_floor, hazard_class,
    last_state, last_attributes_json, last_changed_at,
    synced_at, approved_at, approved_by, updated_at
) VALUES (?, ?, ?, ?, ?, ?, 'pending', 'none', ?, ?, ?, ?, ?, ?, '', '', ?)
ON CONFLICT(entity_id) DO UPDATE SET
    domain = excluded.domain,
    device_class = excluded.device_class,
    area_id = CASE WHEN excluded.area_id <> '' THEN excluded.area_id ELSE smarthome_entity.area_id END,
    area_name = CASE WHEN excluded.area_name <> '' THEN excluded.area_name ELSE smarthome_entity.area_name END,
    friendly_name = CASE WHEN excluded.friendly_name <> '' THEN excluded.friendly_name ELSE smarthome_entity.friendly_name END,
    hazard_floor = excluded.hazard_floor,
    hazard_class = CASE
        WHEN excluded.hazard_floor = 'physical_irreversible' THEN 'physical_irreversible'
        WHEN excluded.hazard_floor = 'security_critical' AND smarthome_entity.hazard_class IN ('informational', 'reversible_env') THEN 'security_critical'
        WHEN excluded.hazard_floor = 'reversible_env' AND smarthome_entity.hazard_class = 'informational' THEN 'reversible_env'
        ELSE smarthome_entity.hazard_class
    END,
    last_state = excluded.last_state,
    last_attributes_json = excluded.last_attributes_json,
    last_changed_at = CASE WHEN excluded.last_changed_at <> '' THEN excluded.last_changed_at ELSE smarthome_entity.last_changed_at END,
    synced_at = excluded.synced_at,
    updated_at = excluded.updated_at`,
		snap.EntityID, dom, dc, areaID, areaName, friendly,
		string(floor), string(defClass),
		state, attrJSON, changedStr,
		nowStr, nowStr,
	)
	if err != nil {
		return EntityRecord{}, storageErr("upsert synced entity", err)
	}
	return s.GetEntity(ctx, snap.EntityID)
}

func (s *SQLiteStore) UpdateEntityLiveState(ctx context.Context, snap *EntitySnapshot, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if snap == nil {
		return errorf(ErrorCodeInvalidArgument, "entity snapshot must not be nil")
	}
	state := SanitizeUntrustedText(snap.State, maxStateRunes)
	_, attrJSON := SanitizeAttributesJSON(snap.Attributes)
	changedStr := formatTime(snap.LastChangedAt)
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
UPDATE smarthome_entity
SET last_state = ?,
    last_attributes_json = ?,
    last_changed_at = CASE WHEN ? <> '' THEN ? ELSE last_changed_at END,
    updated_at = ?
WHERE entity_id = ?`,
		state, attrJSON, changedStr, changedStr, nowStr, snap.EntityID,
	)
	if err != nil {
		return storageErr("update entity live state", err)
	}
	return nil
}

func (s *SQLiteStore) GetEntity(ctx context.Context, entityID string) (EntityRecord, error) {
	if s == nil || s.db == nil {
		return EntityRecord{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `SELECT `+entityColumns+` FROM smarthome_entity WHERE entity_id = ?`, entityID)
	rec, err := scanEntity(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return EntityRecord{}, errorf(ErrorCodeNotFound, "entity %q not found", entityID)
		}
		return EntityRecord{}, storageErr("get entity", err)
	}
	return rec, nil
}

func (s *SQLiteStore) ListEntities(ctx context.Context, filter *EntityListFilter) ([]EntityRecord, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	f := EntityListFilter{}
	if filter != nil {
		f = *filter
	}
	if f.Limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if f.Limit == 0 || f.Limit > 500 {
		f.Limit = 200
	}
	var where []string
	var args []any

	switch {
	case f.IncludePending && f.IncludeRevoked:
	case f.IncludePending:
		where = append(where, "status IN ('allowed', 'pending')")
	case f.IncludeRevoked:
		where = append(where, "status IN ('allowed', 'revoked')")
	default:
		where = append(where, "status = 'allowed'")
	}
	if strings.TrimSpace(f.AreaID) != "" {
		where = append(where, "(area_id = ? OR lower(area_name) = lower(?))")
		args = append(args, strings.TrimSpace(f.AreaID), strings.TrimSpace(f.AreaID))
	}
	if strings.TrimSpace(f.Domain) != "" {
		where = append(where, "domain = ?")
		args = append(args, strings.ToLower(strings.TrimSpace(f.Domain)))
	}
	if f.HazardClass != "" {
		where = append(where, "hazard_class = ?")
		args = append(args, string(f.HazardClass))
	}
	if strings.TrimSpace(f.State) != "" {
		where = append(where, "last_state = ?")
		args = append(args, strings.TrimSpace(f.State))
	}

	query := `SELECT ` + entityColumns + ` FROM smarthome_entity`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY area_id ASC, domain ASC, entity_id ASC LIMIT ?`
	args = append(args, f.Limit)

	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr("list entities", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]EntityRecord, 0)
	for rows.Next() {
		rec, scanErr := scanEntity(rows)
		if scanErr != nil {
			return nil, storageErr("scan entity", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate entities", err)
	}
	return out, nil
}

func (s *SQLiteStore) AllowEntity(ctx context.Context, entityID string, mode AccessMode, hazardClass HazardClass, approvedBy string, now time.Time) (EntityRecord, error) {
	if s == nil || s.db == nil {
		return EntityRecord{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if mode != AccessModeReadOnly && mode != AccessModeControl {
		return EntityRecord{}, errorf(ErrorCodeInvalidArgument, "access_mode must be read_only or control")
	}
	if strings.TrimSpace(approvedBy) == "" {
		return EntityRecord{}, errorf(ErrorCodeInvalidArgument, "approved_by is required")
	}
	rec, err := s.GetEntity(ctx, entityID)
	if err != nil {
		return EntityRecord{}, err
	}
	targetHazard := rec.HazardClass
	if hazardClass != "" {
		if err := ValidateHazardClass(rec.HazardFloor, hazardClass); err != nil {
			return EntityRecord{}, err
		}
		targetHazard = hazardClass
	}
	if mode == AccessModeControl && rec.HazardFloor == HazardInformational {
		return EntityRecord{}, errorf(ErrorCodeReadOnlyEntity, "informational entity %q cannot be granted control access", entityID)
	}
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
UPDATE smarthome_entity
SET status = 'allowed',
    access_mode = ?,
    hazard_class = ?,
    approved_at = ?,
    approved_by = ?,
    updated_at = ?
WHERE entity_id = ?`,
		string(mode), string(targetHazard), nowStr, strings.TrimSpace(approvedBy), nowStr, entityID,
	)
	if err != nil {
		return EntityRecord{}, storageErr("allow entity", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return EntityRecord{}, storageErr("allow entity rows affected", err)
	}
	if affected == 0 {
		return EntityRecord{}, errorf(ErrorCodeNotFound, "entity %q not found", entityID)
	}
	return s.GetEntity(ctx, entityID)
}

func (s *SQLiteStore) RevokeEntity(ctx context.Context, entityID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
UPDATE smarthome_entity
SET status = 'revoked',
    access_mode = 'none',
    updated_at = ?
WHERE entity_id = ?`,
		nowStr, entityID,
	)
	if err != nil {
		return storageErr("revoke entity", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return storageErr("revoke entity rows affected", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "entity %q not found", entityID)
	}
	return nil
}

func (s *SQLiteStore) RevokeArea(ctx context.Context, areaID string, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
UPDATE smarthome_entity
SET status = 'revoked',
    access_mode = 'none',
    updated_at = ?
WHERE area_id = ? OR lower(area_name) = lower(?)`,
		nowStr, strings.TrimSpace(areaID), strings.TrimSpace(areaID),
	)
	if err != nil {
		return 0, storageErr("revoke area", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, storageErr("revoke area rows affected", err)
	}
	return affected, nil
}

func (s *SQLiteStore) UpsertRule(ctx context.Context, rule *RuleRecord, now time.Time) (RuleRecord, error) {
	if s == nil || s.db == nil {
		return RuleRecord{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if rule == nil {
		return RuleRecord{}, errorf(ErrorCodeInvalidArgument, "rule must not be nil")
	}
	filterJSON, err := json.Marshal(rule.EntityFilter)
	if err != nil {
		return RuleRecord{}, wrapError(ErrorCodeInvalidArgument, "marshal entity filter", err)
	}
	predJSON, err := json.Marshal(rule.Predicate)
	if err != nil {
		return RuleRecord{}, wrapError(ErrorCodeInvalidArgument, "marshal rule predicate", err)
	}
	actionJSON, err := json.Marshal(rule.ActionConfig)
	if err != nil {
		return RuleRecord{}, wrapError(ErrorCodeInvalidArgument, "marshal action config", err)
	}
	nowStr := formatTime(now.UTC())
	createdStr := formatTime(rule.CreatedAt)
	if createdStr == "" {
		createdStr = nowStr
	}
	enabledInt := 0
	if rule.Enabled {
		enabledInt = 1
	}
	eventKind := strings.TrimSpace(rule.EventKind)
	if eventKind == "" {
		eventKind = EventKindState
	}

	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
INSERT INTO smarthome_rule (
    id, owner_id, name, priority, entity_filter_json, event_kind,
    predicate_json, script_skill_ref, script_rel_path, script_sha256,
    action_kind, action_config_json, cooldown_seconds, debounce_seconds,
    enabled, last_fired_at, fire_count, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    name = excluded.name,
    priority = excluded.priority,
    entity_filter_json = excluded.entity_filter_json,
    event_kind = excluded.event_kind,
    predicate_json = excluded.predicate_json,
    script_skill_ref = excluded.script_skill_ref,
    script_rel_path = excluded.script_rel_path,
    script_sha256 = excluded.script_sha256,
    action_kind = excluded.action_kind,
    action_config_json = excluded.action_config_json,
    cooldown_seconds = excluded.cooldown_seconds,
    debounce_seconds = excluded.debounce_seconds,
    enabled = excluded.enabled,
    updated_at = excluded.updated_at`,
		rule.ID, rule.OwnerID, rule.Name, rule.Priority, string(filterJSON), eventKind,
		string(predJSON), rule.ScriptSkillRef, rule.ScriptRelPath, rule.ScriptSHA256,
		string(rule.ActionKind), string(actionJSON), rule.CooldownSeconds, rule.DebounceSeconds,
		enabledInt, formatTime(rule.LastFiredAt), rule.FireCount, createdStr, nowStr,
	)
	if err != nil {
		return RuleRecord{}, storageErr("upsert rule", err)
	}
	return s.GetRule(ctx, rule.ID)
}

func (s *SQLiteStore) GetRule(ctx context.Context, id string) (RuleRecord, error) {
	if s == nil || s.db == nil {
		return RuleRecord{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `SELECT `+ruleColumns+` FROM smarthome_rule WHERE id = ?`, id)
	rec, err := scanRule(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RuleRecord{}, errorf(ErrorCodeNotFound, "rule %q not found", id)
		}
		return RuleRecord{}, storageErr("get rule", err)
	}
	return rec, nil
}

func (s *SQLiteStore) ListRules(ctx context.Context, enabledOnly bool) ([]RuleRecord, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	query := `SELECT ` + ruleColumns + ` FROM smarthome_rule`
	if enabledOnly {
		query += ` WHERE enabled = 1`
	}
	query += ` ORDER BY priority ASC, id ASC`

	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return nil, storageErr("list rules", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RuleRecord, 0)
	for rows.Next() {
		rec, scanErr := scanRule(rows)
		if scanErr != nil {
			return nil, storageErr("scan rule", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate rules", err)
	}
	return out, nil
}

func (s *SQLiteStore) DeleteRule(ctx context.Context, id string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `DELETE FROM smarthome_rule WHERE id = ?`, id)
	if err != nil {
		return storageErr("delete rule", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return storageErr("delete rule rows affected", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "rule %q not found", id)
	}
	return nil
}

func (s *SQLiteStore) ClaimRuleCooldown(ctx context.Context, ruleID string, cooldown time.Duration, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	nowUTC := now.UTC()
	nowStr := formatTime(nowUTC)
	cutoffStr := formatTime(nowUTC.Add(-cooldown))

	var claimed bool
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res, execErr := conn.ExecContext(txCtx, `
UPDATE smarthome_rule
SET last_fired_at = ?, fire_count = fire_count + 1, updated_at = ?
WHERE id = ? AND enabled = 1 AND (last_fired_at = '' OR last_fired_at <= ?)`,
			nowStr, nowStr, ruleID, cutoffStr,
		)
		if execErr != nil {
			return storageErr("claim rule cooldown", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return storageErr("claim rule cooldown rows affected", affErr)
		}
		claimed = affected == 1
		return nil
	})
	return claimed, err
}

func (s *SQLiteStore) InsertEventLog(ctx context.Context, rec *EventLogRecord) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if rec == nil {
		return false, errorf(ErrorCodeInvalidArgument, "event log record must not be nil")
	}
	nodeID := strings.TrimSpace(rec.NodeID)
	if nodeID == "" {
		nodeID = DefaultNodeID
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
INSERT OR IGNORE INTO smarthome_event_log (
    id, node_id, entity_id, event_kind, dedupe_key, outcome, rule_id, payload_sha256, occurred_at, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, nodeID, rec.EntityID, rec.EventKind, rec.DedupeKey,
		string(rec.Outcome), rec.RuleID, rec.PayloadSHA256,
		formatTime(rec.OccurredAt), formatTime(rec.CreatedAt),
	)
	if err != nil {
		return false, storageErr("insert event log", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, storageErr("insert event log rows affected", err)
	}
	return affected == 1, nil
}

func (s *SQLiteStore) UpdateEventLogOutcome(ctx context.Context, id string, outcome EventOutcome, ruleID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `UPDATE smarthome_event_log SET outcome = ?, rule_id = ? WHERE id = ?`, string(outcome), ruleID, id)
	if err != nil {
		return storageErr("update event log outcome", err)
	}
	return nil
}

func (s *SQLiteStore) ListRecentEventLogs(ctx context.Context, limit int) ([]EventLogRecord, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 || limit > 200 {
		limit = 50
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
SELECT id, node_id, entity_id, event_kind, dedupe_key, outcome, rule_id, payload_sha256, occurred_at, created_at
FROM smarthome_event_log
ORDER BY created_at DESC, id DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, storageErr("list event logs", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]EventLogRecord, 0)
	for rows.Next() {
		var r EventLogRecord
		var outcome, occurredRaw, createdRaw string
		if scanErr := rows.Scan(&r.ID, &r.NodeID, &r.EntityID, &r.EventKind, &r.DedupeKey, &outcome, &r.RuleID, &r.PayloadSHA256, &occurredRaw, &createdRaw); scanErr != nil {
			return nil, storageErr("scan event log", scanErr)
		}
		r.Outcome = EventOutcome(outcome)
		r.OccurredAt, _ = parseTime(occurredRaw)
		r.CreatedAt, _ = parseTime(createdRaw)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate event logs", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpsertEntityOverride(ctx context.Context, ov *EntityOverride) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if ov == nil {
		return errorf(ErrorCodeInvalidArgument, "override must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
INSERT INTO smarthome_entity_override (entity_id, reason, overridden_by, override_until, created_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(entity_id) DO UPDATE SET
    reason = excluded.reason,
    overridden_by = excluded.overridden_by,
    override_until = excluded.override_until,
    created_at = excluded.created_at`,
		ov.EntityID, ov.Reason, ov.OverriddenBy, formatTime(ov.OverrideUntil), formatTime(ov.CreatedAt),
	)
	if err != nil {
		return storageErr("upsert entity override", err)
	}
	return nil
}

func (s *SQLiteStore) GetActiveOverride(ctx context.Context, entityID string, now time.Time) (EntityOverride, bool, error) {
	if s == nil || s.db == nil {
		return EntityOverride{}, false, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `
SELECT entity_id, reason, overridden_by, override_until, created_at
FROM smarthome_entity_override
WHERE entity_id = ? AND override_until > ?`,
		entityID, formatTime(now.UTC()),
	)
	var ov EntityOverride
	var untilRaw, createdRaw string
	if err := row.Scan(&ov.EntityID, &ov.Reason, &ov.OverriddenBy, &untilRaw, &createdRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return EntityOverride{}, false, nil
		}
		return EntityOverride{}, false, storageErr("get active override", err)
	}
	ov.OverrideUntil, _ = parseTime(untilRaw)
	ov.CreatedAt, _ = parseTime(createdRaw)
	return ov, true, nil
}

func (s *SQLiteStore) ListActiveOverrides(ctx context.Context, now time.Time) ([]EntityOverride, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
SELECT entity_id, reason, overridden_by, override_until, created_at
FROM smarthome_entity_override
WHERE override_until > ?
ORDER BY entity_id ASC`,
		formatTime(now.UTC()),
	)
	if err != nil {
		return nil, storageErr("list active overrides", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]EntityOverride, 0)
	for rows.Next() {
		var ov EntityOverride
		var untilRaw, createdRaw string
		if scanErr := rows.Scan(&ov.EntityID, &ov.Reason, &ov.OverriddenBy, &untilRaw, &createdRaw); scanErr != nil {
			return nil, storageErr("scan override", scanErr)
		}
		ov.OverrideUntil, _ = parseTime(untilRaw)
		ov.CreatedAt, _ = parseTime(createdRaw)
		out = append(out, ov)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate overrides", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpsertActionReceipt(ctx context.Context, receipt *ActionReceipt) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if receipt == nil {
		return errorf(ErrorCodeInvalidArgument, "action receipt must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
INSERT INTO smarthome_action_receipt (
    idempotency_key, operation_id, entity_id, domain, service,
    pre_call_state, expected_state, pre_call_last_changed, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(idempotency_key) DO NOTHING`,
		receipt.IdempotencyKey, receipt.OperationID, receipt.EntityID, receipt.Domain, receipt.Service,
		receipt.PreCallState, receipt.ExpectedState, formatTime(receipt.PreCallLastChanged), formatTime(receipt.CreatedAt),
	)
	if err != nil {
		return storageErr("upsert action receipt", err)
	}
	return nil
}

func (s *SQLiteStore) GetActionReceipt(ctx context.Context, idempotencyKey string) (ActionReceipt, bool, error) {
	if s == nil || s.db == nil {
		return ActionReceipt{}, false, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `
SELECT idempotency_key, operation_id, entity_id, domain, service, pre_call_state, expected_state, pre_call_last_changed, created_at
FROM smarthome_action_receipt
WHERE idempotency_key = ?`, idempotencyKey)
	var r ActionReceipt
	var preChangedRaw, createdRaw string
	if err := row.Scan(&r.IdempotencyKey, &r.OperationID, &r.EntityID, &r.Domain, &r.Service, &r.PreCallState, &r.ExpectedState, &preChangedRaw, &createdRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ActionReceipt{}, false, nil
		}
		return ActionReceipt{}, false, storageErr("get action receipt", err)
	}
	r.PreCallLastChanged, _ = parseTime(preChangedRaw)
	r.CreatedAt, _ = parseTime(createdRaw)
	return r, true, nil
}

func (s *SQLiteStore) PruneExpired(ctx context.Context, retention time.Duration, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if retention <= 0 {
		return 0, errorf(ErrorCodeInvalidArgument, "retention must be positive")
	}
	cutoff := formatTime(now.UTC().Add(-retention))
	nowStr := formatTime(now.UTC())
	var total int64
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		for _, stmt := range []struct {
			query string
			arg   string
		}{
			{`DELETE FROM smarthome_event_log WHERE created_at < ?`, cutoff},
			{`DELETE FROM smarthome_action_receipt WHERE created_at < ?`, cutoff},
			{`DELETE FROM smarthome_entity_override WHERE override_until <= ?`, nowStr},
		} {
			res, execErr := conn.ExecContext(txCtx, stmt.query, stmt.arg)
			if execErr != nil {
				return storageErr("prune expired smarthome rows", execErr)
			}
			n, affErr := res.RowsAffected()
			if affErr != nil {
				return storageErr("prune rows affected", affErr)
			}
			total += n
		}
		return nil
	})
	return total, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEntity(row rowScanner) (EntityRecord, error) {
	var rec EntityRecord
	var status, mode, floor, class string
	var lastChangedRaw, syncedRaw, approvedRaw, updatedRaw string
	if err := row.Scan(
		&rec.EntityID, &rec.Domain, &rec.DeviceClass, &rec.AreaID, &rec.AreaName, &rec.FriendlyName,
		&status, &mode, &floor, &class,
		&rec.LastState, &rec.LastAttributesJSON, &lastChangedRaw,
		&syncedRaw, &approvedRaw, &rec.ApprovedBy, &updatedRaw,
	); err != nil {
		return EntityRecord{}, err
	}
	rec.Status = EntityStatus(status)
	rec.AccessMode = AccessMode(mode)
	rec.HazardFloor = HazardClass(floor)
	rec.HazardClass = HazardClass(class)
	rec.LastChangedAt, _ = parseTime(lastChangedRaw)
	rec.SyncedAt, _ = parseTime(syncedRaw)
	rec.ApprovedAt, _ = parseTime(approvedRaw)
	rec.UpdatedAt, _ = parseTime(updatedRaw)
	if rec.LastAttributesJSON != "" {
		var attrs map[string]any
		if json.Unmarshal([]byte(rec.LastAttributesJSON), &attrs) == nil {
			rec.LastAttributes = attrs
		}
	}
	return rec, nil
}

func scanRule(row rowScanner) (RuleRecord, error) {
	var rec RuleRecord
	var filterRaw, predRaw, actionKind, actionRaw string
	var enabledInt int
	var lastFiredRaw, createdRaw, updatedRaw string
	if err := row.Scan(
		&rec.ID, &rec.OwnerID, &rec.Name, &rec.Priority, &filterRaw, &rec.EventKind,
		&predRaw, &rec.ScriptSkillRef, &rec.ScriptRelPath, &rec.ScriptSHA256,
		&actionKind, &actionRaw, &rec.CooldownSeconds, &rec.DebounceSeconds,
		&enabledInt, &lastFiredRaw, &rec.FireCount, &createdRaw, &updatedRaw,
	); err != nil {
		return RuleRecord{}, err
	}
	rec.ActionKind = RuleActionKind(actionKind)
	rec.Enabled = enabledInt == 1
	rec.LastFiredAt, _ = parseTime(lastFiredRaw)
	rec.CreatedAt, _ = parseTime(createdRaw)
	rec.UpdatedAt, _ = parseTime(updatedRaw)
	if err := json.Unmarshal([]byte(filterRaw), &rec.EntityFilter); err != nil {
		return RuleRecord{}, err
	}
	if err := json.Unmarshal([]byte(predRaw), &rec.Predicate); err != nil {
		return RuleRecord{}, err
	}
	if err := json.Unmarshal([]byte(actionRaw), &rec.ActionConfig); err != nil {
		return RuleRecord{}, err
	}
	return rec, nil
}
