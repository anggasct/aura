package smarthome

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

func homeRuleFromLegacy(rule *RuleRecord) HomeRule {
	if rule == nil {
		return HomeRule{}
	}
	eventKind := strings.TrimSpace(rule.EventKind)
	if eventKind == "" {
		eventKind = EventKindState
	}
	return HomeRule{
		ID:           rule.ID,
		OwnerID:      rule.OwnerID,
		Name:         rule.Name,
		SourceOrigin: RuleSourceSmartHome,
		Priority:     rule.Priority,
		StopOnMatch:  true,
		TriggerKind:  TriggerKindStateChanged,
		TriggerConfig: HomeRuleTriggerConfig{
			EntityFilter: rule.EntityFilter,
			EventKind:    eventKind,
		},
		Conditions: HomeRuleConditions{
			Match:            rule.Predicate.Match,
			Predicates:       rule.Predicate.Predicates,
			Presence:         rule.Predicate.Presence,
			LocalTimeBetween: rule.Predicate.LocalTimeBetween,
			Timezone:         rule.Predicate.Timezone,
		},
		ScriptSkillRef:          rule.ScriptSkillRef,
		ScriptRelPath:           rule.ScriptRelPath,
		ScriptSHA256:            rule.ScriptSHA256,
		Actions:                 []HomeRuleAction{{ActionKind: rule.ActionKind, ActionConfig: rule.ActionConfig}},
		CooldownSeconds:         rule.CooldownSeconds,
		DebounceSeconds:         rule.DebounceSeconds,
		OverrideCooldownSeconds: 1800,
		Enabled:                 rule.Enabled,
		LastRunAt:               rule.LastFiredAt,
		FireCount:               rule.FireCount,
		CreatedAt:               rule.CreatedAt,
		UpdatedAt:               rule.UpdatedAt,
	}
}

func legacyFromHomeRule(rule *HomeRule) RuleRecord {
	if rule == nil {
		return RuleRecord{}
	}
	var actKind RuleActionKind
	var actCfg RuleActionConfig
	if len(rule.Actions) > 0 {
		actKind = rule.Actions[0].ActionKind
		actCfg = rule.Actions[0].ActionConfig
	}
	return RuleRecord{
		ID:           rule.ID,
		OwnerID:      rule.OwnerID,
		Name:         rule.Name,
		Priority:     rule.Priority,
		EntityFilter: rule.TriggerConfig.EntityFilter,
		EventKind:    rule.TriggerConfig.EventKind,
		Predicate: RuleCondition{
			Match:            rule.Conditions.Match,
			Predicates:       rule.Conditions.Predicates,
			Presence:         rule.Conditions.Presence,
			LocalTimeBetween: rule.Conditions.LocalTimeBetween,
			Timezone:         rule.Conditions.Timezone,
		},
		ScriptSkillRef:  rule.ScriptSkillRef,
		ScriptRelPath:   rule.ScriptRelPath,
		ScriptSHA256:    rule.ScriptSHA256,
		ActionKind:      actKind,
		ActionConfig:    actCfg,
		CooldownSeconds: rule.CooldownSeconds,
		DebounceSeconds: rule.DebounceSeconds,
		Enabled:         rule.Enabled,
		LastFiredAt:     rule.LastRunAt,
		FireCount:       rule.FireCount,
		CreatedAt:       rule.CreatedAt,
		UpdatedAt:       rule.UpdatedAt,
	}
}

func (s *SQLiteStore) MarkMissingEntities(ctx context.Context, presentIDs map[string]struct{}, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	all, err := s.ListEntities(ctx, &EntityListFilter{IncludePending: true, IncludeRevoked: true, IncludeMissing: true, Unlimited: true})
	if err != nil {
		return 0, err
	}
	nowStr := formatTime(now.UTC())
	var marked int64
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		for i := range all {
			ent := &all[i]
			if _, ok := presentIDs[ent.EntityID]; ok {
				continue
			}
			res, execErr := conn.ExecContext(txCtx, `
UPDATE smarthome_entity
SET missing_since = CASE WHEN missing_since = '' THEN ? ELSE missing_since END,
    available = 0,
    updated_at = ?
WHERE entity_id = ?`, nowStr, nowStr, ent.EntityID)
			if execErr != nil {
				return storageErr("mark missing entity", execErr)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				marked += n
			}
		}
		return nil
	})
	return marked, err
}

func (s *SQLiteStore) ForgetMissingEntity(ctx context.Context, entityID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `DELETE FROM smarthome_entity WHERE entity_id = ? AND missing_since <> ''`, strings.TrimSpace(entityID))
	if err != nil {
		return storageErr("forget missing entity", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return storageErr("forget missing entity rows affected", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "missing entity %q not found", entityID)
	}
	return nil
}

func (s *SQLiteStore) PurgeExpiredMissingEntities(ctx context.Context, cutoff time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `DELETE FROM smarthome_entity WHERE missing_since <> '' AND missing_since <= ?`, formatTime(cutoff.UTC()))
	if err != nil {
		return 0, storageErr("purge expired missing entities", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, storageErr("purge expired missing entities rows affected", err)
	}
	return n, nil
}

func (s *SQLiteStore) ClearLiveStatesOnDisconnect(ctx context.Context, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
UPDATE smarthome_entity
SET last_state = '',
    last_attributes_json = '{}',
    available = 0,
    updated_at = ?`, nowStr)
	if err != nil {
		return storageErr("clear live states on disconnect", err)
	}
	return nil
}

func (s *SQLiteStore) PurgeDisconnectedHAState(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	var total int64
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res1, err := conn.ExecContext(txCtx, `DELETE FROM smarthome_entity`)
		if err != nil {
			return storageErr("purge retained HA entities", err)
		}
		if n, _ := res1.RowsAffected(); n > 0 {
			total += n
		}
		res2, err := conn.ExecContext(txCtx, `DELETE FROM home_rule WHERE source_origin <> 'ambient' AND trigger_kind <> 'ambient_event'`)
		if err != nil {
			return storageErr("purge retained HA rules", err)
		}
		if n, _ := res2.RowsAffected(); n > 0 {
			total += n
		}
		return nil
	})
	return total, err
}

func (s *SQLiteStore) UpdateEntityChoiceAndMeta(ctx context.Context, entityID string, choice *AccessChoice, customName, areaID, areaName *string, confirmReviewed bool, actor string, now time.Time) (EntityRecord, error) {
	if s == nil || s.db == nil {
		return EntityRecord{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	rec, err := s.GetEntity(ctx, entityID)
	if err != nil {
		return EntityRecord{}, err
	}
	nextStatus := rec.Status
	nextMode := rec.AccessMode
	nextHazard := rec.HazardClass
	approvedAt := formatTime(rec.ApprovedAt)
	approvedBy := rec.ApprovedBy
	nowStr := formatTime(now.UTC())

	if choice != nil {
		var mapErr error
		nextStatus, nextMode, nextHazard, mapErr = MapChoiceToEntityFields(&rec, *choice, confirmReviewed)
		if mapErr != nil {
			return EntityRecord{}, mapErr
		}
		if nextStatus == EntityStatusAllowed {
			approvedAt = nowStr
			if strings.TrimSpace(actor) != "" {
				approvedBy = strings.TrimSpace(actor)
			} else if approvedBy == "" {
				approvedBy = "owner"
			}
		}
	}

	nextCustom := rec.CustomName
	if customName != nil {
		nextCustom = SanitizeUntrustedText(*customName, maxFriendlyNameRunes)
	}
	nextAreaID := rec.AreaID
	nextAreaName := rec.AreaName
	if areaID != nil {
		trimmed := SanitizeUntrustedText(*areaID, 64)
		if trimmed == UnassignedRoomID {
			nextAreaID = ""
			nextAreaName = ""
		} else {
			nextAreaID = trimmed
		}
	}
	if areaName != nil {
		nextAreaName = SanitizeUntrustedText(*areaName, 128)
	}

	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
UPDATE smarthome_entity
SET status = ?,
    access_mode = ?,
    hazard_class = ?,
    custom_name = ?,
    area_id = ?,
    area_name = ?,
    approved_at = ?,
    approved_by = ?,
    updated_at = ?
WHERE entity_id = ?`,
		string(nextStatus), string(nextMode), string(nextHazard),
		nextCustom, nextAreaID, nextAreaName,
		approvedAt, approvedBy, nowStr, rec.EntityID,
	)
	if err != nil {
		return EntityRecord{}, storageErr("update entity choice and meta", err)
	}
	return s.GetEntity(ctx, rec.EntityID)
}

func (s *SQLiteStore) RecordSceneUsed(ctx context.Context, entityID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
UPDATE smarthome_entity
SET scene_last_used_at = ?, scene_use_count = scene_use_count + 1, updated_at = ?
WHERE entity_id = ? AND domain = 'scene'`, nowStr, nowStr, entityID)
	if err != nil {
		return storageErr("record scene used", err)
	}
	return nil
}

func (s *SQLiteStore) DeleteEntityOverride(ctx context.Context, entityID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `DELETE FROM smarthome_entity_override WHERE entity_id = ?`, strings.TrimSpace(entityID))
	if err != nil {
		return storageErr("delete entity override", err)
	}
	return nil
}

func (s *SQLiteStore) GetConnectionMeta(ctx context.Context) (ConnectionMeta, bool, error) {
	if s == nil || s.db == nil {
		return ConnectionMeta{}, false, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `
SELECT ha_version, ha_location_name, ha_unit_system, owner_unit_override,
       ha_timezone, ha_latitude, ha_longitude, disconnected_at, last_sync_at, updated_at
FROM home_connection_meta
WHERE id = 1`)
	var (
		meta            ConnectionMeta
		lat, lon        sql.NullFloat64
		disconnectedRaw string
		lastSyncRaw     string
		updatedRaw      string
	)
	if err := row.Scan(
		&meta.HAVersion, &meta.HALocationName, &meta.HAUnitSystem, &meta.OwnerUnitOverride,
		&meta.HATimezone, &lat, &lon, &disconnectedRaw, &lastSyncRaw, &updatedRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ConnectionMeta{HAUnitSystem: "°C"}, false, nil
		}
		return ConnectionMeta{}, false, storageErr("get home connection meta", err)
	}
	if lat.Valid {
		v := lat.Float64
		meta.HALatitude = &v
	}
	if lon.Valid {
		v := lon.Float64
		meta.HALongitude = &v
	}
	meta.DisconnectedAt, _ = parseTime(disconnectedRaw)
	meta.LastSyncAt, _ = parseTime(lastSyncRaw)
	meta.UpdatedAt, _ = parseTime(updatedRaw)
	return meta, true, nil
}

func (s *SQLiteStore) UpsertConnectionMeta(ctx context.Context, meta *ConnectionMeta, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if meta == nil {
		return errorf(ErrorCodeInvalidArgument, "connection meta must not be nil")
	}
	unitSys := meta.HAUnitSystem
	if strings.TrimSpace(unitSys) == "" {
		unitSys = "°C"
	}
	override := strings.ToUpper(strings.TrimSpace(meta.OwnerUnitOverride))
	if override != "" && override != "C" && override != "F" {
		return errorf(ErrorCodeInvalidArgument, "owner_unit_override must be empty, C, or F")
	}
	var lat, lon any
	if meta.HALatitude != nil {
		lat = *meta.HALatitude
	}
	if meta.HALongitude != nil {
		lon = *meta.HALongitude
	}
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
INSERT INTO home_connection_meta (
    id, ha_version, ha_location_name, ha_unit_system, owner_unit_override,
    ha_timezone, ha_latitude, ha_longitude, disconnected_at, last_sync_at, updated_at
) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    ha_version = excluded.ha_version,
    ha_location_name = excluded.ha_location_name,
    ha_unit_system = excluded.ha_unit_system,
    owner_unit_override = CASE WHEN excluded.owner_unit_override <> '' THEN excluded.owner_unit_override ELSE home_connection_meta.owner_unit_override END,
    ha_timezone = excluded.ha_timezone,
    ha_latitude = COALESCE(excluded.ha_latitude, home_connection_meta.ha_latitude),
    ha_longitude = COALESCE(excluded.ha_longitude, home_connection_meta.ha_longitude),
    disconnected_at = excluded.disconnected_at,
    last_sync_at = CASE WHEN excluded.last_sync_at <> '' THEN excluded.last_sync_at ELSE home_connection_meta.last_sync_at END,
    updated_at = excluded.updated_at`,
		meta.HAVersion, meta.HALocationName, unitSys, override,
		meta.HATimezone, lat, lon, formatTime(meta.DisconnectedAt), formatTime(meta.LastSyncAt), nowStr,
	)
	if err != nil {
		return storageErr("upsert home connection meta", err)
	}
	return nil
}

func (s *SQLiteStore) StampDisconnectedAt(ctx context.Context, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	nowStr := formatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
INSERT INTO home_connection_meta (id, disconnected_at, updated_at)
VALUES (1, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    disconnected_at = excluded.disconnected_at,
    updated_at = excluded.updated_at`, nowStr, nowStr)
	if err != nil {
		return storageErr("stamp disconnected_at", err)
	}
	return nil
}

func (s *SQLiteStore) UpsertHomeRule(ctx context.Context, rule *HomeRule, now time.Time) (HomeRule, error) {
	if s == nil || s.db == nil {
		return HomeRule{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if rule == nil {
		return HomeRule{}, errorf(ErrorCodeInvalidArgument, "home rule must not be nil")
	}
	id := strings.TrimSpace(rule.ID)
	if id == "" {
		id = randomID("hr_")
	}
	ownerID := strings.TrimSpace(rule.OwnerID)
	if ownerID == "" {
		ownerID = "owner"
	}
	origin := rule.SourceOrigin
	if origin == "" {
		origin = RuleSourceUnified
	}
	trigKind := rule.TriggerKind
	if trigKind == "" {
		trigKind = TriggerKindStateChanged
	}
	trigJSON, err := json.Marshal(rule.TriggerConfig)
	if err != nil {
		return HomeRule{}, wrapError(ErrorCodeInvalidArgument, "marshal trigger_config", err)
	}
	condJSON, err := json.Marshal(rule.Conditions)
	if err != nil {
		return HomeRule{}, wrapError(ErrorCodeInvalidArgument, "marshal conditions", err)
	}
	actions := rule.Actions
	if actions == nil {
		actions = []HomeRuleAction{}
	}
	actionsJSON, err := json.Marshal(actions)
	if err != nil {
		return HomeRule{}, wrapError(ErrorCodeInvalidArgument, "marshal actions", err)
	}
	stopInt := 0
	if rule.StopOnMatch {
		stopInt = 1
	}
	urgentInt := 0
	if rule.UrgentNightRing {
		urgentInt = 1
	}
	enabledInt := 0
	if rule.Enabled {
		enabledInt = 1
	}
	overrideCooldown := rule.OverrideCooldownSeconds
	if overrideCooldown == 0 {
		overrideCooldown = 1800
	}
	nowStr := formatTime(now.UTC())
	createdStr := formatTime(rule.CreatedAt)
	if createdStr == "" {
		createdStr = nowStr
	}

	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
INSERT INTO home_rule (
    id, owner_id, name, source_origin, priority, stop_on_match,
    trigger_kind, trigger_config_json, conditions_json,
    script_skill_ref, script_rel_path, script_sha256,
    actions_json, cooldown_seconds, debounce_seconds, override_cooldown_seconds,
    urgent_night_ring, enabled, paused_reason, last_run_at, last_outcome, last_skip_reason,
    fire_count, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    name = excluded.name,
    source_origin = excluded.source_origin,
    priority = excluded.priority,
    stop_on_match = excluded.stop_on_match,
    trigger_kind = excluded.trigger_kind,
    trigger_config_json = excluded.trigger_config_json,
    conditions_json = excluded.conditions_json,
    script_skill_ref = excluded.script_skill_ref,
    script_rel_path = excluded.script_rel_path,
    script_sha256 = excluded.script_sha256,
    actions_json = excluded.actions_json,
    cooldown_seconds = excluded.cooldown_seconds,
    debounce_seconds = excluded.debounce_seconds,
    override_cooldown_seconds = excluded.override_cooldown_seconds,
    urgent_night_ring = excluded.urgent_night_ring,
    enabled = excluded.enabled,
    paused_reason = excluded.paused_reason,
    updated_at = excluded.updated_at`,
		id, ownerID, strings.TrimSpace(rule.Name), string(origin), rule.Priority, stopInt,
		string(trigKind), string(trigJSON), string(condJSON),
		strings.TrimSpace(rule.ScriptSkillRef), strings.TrimSpace(rule.ScriptRelPath), strings.TrimSpace(rule.ScriptSHA256),
		string(actionsJSON), rule.CooldownSeconds, rule.DebounceSeconds, overrideCooldown,
		urgentInt, enabledInt, strings.TrimSpace(rule.PausedReason),
		formatTime(rule.LastRunAt), strings.TrimSpace(rule.LastOutcome), strings.TrimSpace(rule.LastSkipReason),
		rule.FireCount, createdStr, nowStr,
	)
	if err != nil {
		return HomeRule{}, storageErr("upsert home rule", err)
	}
	return s.GetHomeRule(ctx, id)
}

func (s *SQLiteStore) ImportMigratedRuleIfAbsent(ctx context.Context, rule *HomeRule, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if rule == nil || strings.TrimSpace(rule.ID) == "" {
		return false, errorf(ErrorCodeInvalidArgument, "migrated rule requires non-empty id")
	}
	trigJSON, err := json.Marshal(rule.TriggerConfig)
	if err != nil {
		return false, wrapError(ErrorCodeInvalidArgument, "marshal trigger_config", err)
	}
	condJSON, err := json.Marshal(rule.Conditions)
	if err != nil {
		return false, wrapError(ErrorCodeInvalidArgument, "marshal conditions", err)
	}
	actionsJSON, err := json.Marshal(rule.Actions)
	if err != nil {
		return false, wrapError(ErrorCodeInvalidArgument, "marshal actions", err)
	}
	stopInt := 0
	if rule.StopOnMatch {
		stopInt = 1
	}
	enabledInt := 0
	if rule.Enabled {
		enabledInt = 1
	}
	overrideCooldown := rule.OverrideCooldownSeconds
	if overrideCooldown <= 0 {
		overrideCooldown = 1800
	}
	nowStr := formatTime(now.UTC())
	createdStr := formatTime(rule.CreatedAt)
	if createdStr == "" {
		createdStr = nowStr
	}
	updatedStr := formatTime(rule.UpdatedAt)
	if updatedStr == "" {
		updatedStr = nowStr
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
INSERT OR IGNORE INTO home_rule (
    id, owner_id, name, source_origin, priority, stop_on_match,
    trigger_kind, trigger_config_json, conditions_json,
    script_skill_ref, script_rel_path, script_sha256,
    actions_json, cooldown_seconds, debounce_seconds, override_cooldown_seconds,
    urgent_night_ring, enabled, paused_reason, last_run_at, last_outcome, last_skip_reason,
    fire_count, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, '', ?, '', '', ?, ?, ?)`,
		rule.ID, rule.OwnerID, rule.Name, string(rule.SourceOrigin), rule.Priority, stopInt,
		string(rule.TriggerKind), string(trigJSON), string(condJSON),
		rule.ScriptSkillRef, rule.ScriptRelPath, rule.ScriptSHA256,
		string(actionsJSON), rule.CooldownSeconds, rule.DebounceSeconds, overrideCooldown,
		enabledInt, formatTime(rule.LastRunAt), rule.FireCount, createdStr, updatedStr,
	)
	if err != nil {
		return false, storageErr("import migrated home rule", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, storageErr("import migrated home rule rows affected", err)
	}
	return n == 1, nil
}

func (s *SQLiteStore) GetHomeRule(ctx context.Context, id string) (HomeRule, error) {
	if s == nil || s.db == nil {
		return HomeRule{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `SELECT `+homeRuleColumns+` FROM home_rule WHERE id = ?`, strings.TrimSpace(id))
	rec, err := scanHomeRule(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return HomeRule{}, errorf(ErrorCodeNotFound, "rule %q not found", id)
		}
		return HomeRule{}, storageErr("get home rule", err)
	}
	return rec, nil
}

func (s *SQLiteStore) ListHomeRules(ctx context.Context, enabledOnly bool, triggerKind TriggerKind) ([]HomeRule, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	var where []string
	var args []any
	if enabledOnly {
		where = append(where, "enabled = 1")
	}
	if triggerKind != "" {
		where = append(where, "trigger_kind = ?")
		args = append(args, string(triggerKind))
	}
	query := `SELECT ` + homeRuleColumns + ` FROM home_rule`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY priority ASC, id ASC`

	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr("list home rules", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]HomeRule, 0)
	for rows.Next() {
		rec, scanErr := scanHomeRule(rows)
		if scanErr != nil {
			return nil, storageErr("scan home rule", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate home rules", err)
	}
	return out, nil
}

func (s *SQLiteStore) DeleteHomeRule(ctx context.Context, id string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `DELETE FROM home_rule WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return storageErr("delete home rule", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return storageErr("delete home rule rows affected", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "rule %q not found", id)
	}
	return nil
}

func (s *SQLiteStore) ClaimHomeRuleCooldown(ctx context.Context, ruleID string, cooldown time.Duration, now time.Time) (bool, error) {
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
UPDATE home_rule
SET last_run_at = ?, fire_count = fire_count + 1, updated_at = ?
WHERE id = ? AND enabled = 1 AND (last_run_at = '' OR last_run_at <= ?)`,
			nowStr, nowStr, ruleID, cutoffStr,
		)
		if execErr != nil {
			return storageErr("claim home rule cooldown", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return storageErr("claim home rule cooldown rows affected", affErr)
		}
		claimed = affected == 1
		return nil
	})
	return claimed, err
}

func (s *SQLiteStore) UpdateHomeRuleOutcome(ctx context.Context, ruleID, outcome, skipReason string, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
UPDATE home_rule
SET last_outcome = ?, last_skip_reason = ?, updated_at = ?
WHERE id = ?`, outcome, skipReason, formatTime(now.UTC()), ruleID)
	if err != nil {
		return storageErr("update home rule outcome", err)
	}
	return nil
}

func (s *SQLiteStore) UpdateHomeRuleSkipReason(ctx context.Context, ruleID, skipReason string, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
UPDATE home_rule
SET last_skip_reason = ?, updated_at = ?
WHERE id = ?`, skipReason, formatTime(now.UTC()), ruleID)
	if err != nil {
		return storageErr("update home rule skip reason", err)
	}
	return nil
}

func (s *SQLiteStore) PauseHomeRule(ctx context.Context, ruleID, reason string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
UPDATE home_rule
SET enabled = 0, paused_reason = ?, updated_at = ?
WHERE id = ? AND (enabled = 1 OR paused_reason <> ?)`,
		reason, formatTime(now.UTC()), ruleID, reason,
	)
	if err != nil {
		return false, storageErr("pause home rule", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, storageErr("pause home rule rows affected", err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) ResumeHomeRule(ctx context.Context, ruleID string, now time.Time) (HomeRule, error) {
	if s == nil || s.db == nil {
		return HomeRule{}, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
UPDATE home_rule
SET enabled = 1, paused_reason = '', last_skip_reason = '', updated_at = ?
WHERE id = ?`, formatTime(now.UTC()), strings.TrimSpace(ruleID))
	if err != nil {
		return HomeRule{}, storageErr("resume home rule", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return HomeRule{}, storageErr("resume home rule rows affected", err)
	}
	if n == 0 {
		return HomeRule{}, errorf(ErrorCodeNotFound, "rule %q not found", ruleID)
	}
	return s.GetHomeRule(ctx, ruleID)
}

func (s *SQLiteStore) UpsertPendingTimer(ctx context.Context, t *PendingTimer) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	if t == nil {
		return errorf(ErrorCodeInvalidArgument, "pending timer must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
INSERT INTO home_rule_pending_timer (rule_id, entity_id, condition_hash, started_at, due_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(rule_id, entity_id) DO UPDATE SET
    condition_hash = excluded.condition_hash,
    started_at = CASE WHEN home_rule_pending_timer.condition_hash = excluded.condition_hash THEN home_rule_pending_timer.started_at ELSE excluded.started_at END,
    due_at = CASE WHEN home_rule_pending_timer.condition_hash = excluded.condition_hash THEN home_rule_pending_timer.due_at ELSE excluded.due_at END`,
		t.RuleID, t.EntityID, t.ConditionHash, formatTime(t.StartedAt), formatTime(t.DueAt),
	)
	if err != nil {
		return storageErr("upsert pending timer", err)
	}
	return nil
}

func (s *SQLiteStore) DeletePendingTimer(ctx context.Context, ruleID, entityID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `DELETE FROM home_rule_pending_timer WHERE rule_id = ? AND entity_id = ?`, ruleID, entityID)
	if err != nil {
		return storageErr("delete pending timer", err)
	}
	return nil
}

func (s *SQLiteStore) DeletePendingTimersForEntity(ctx context.Context, entityID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `DELETE FROM home_rule_pending_timer WHERE entity_id = ?`, entityID)
	if err != nil {
		return storageErr("delete pending timers for entity", err)
	}
	return nil
}

func (s *SQLiteStore) DeleteAllPendingTimers(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `DELETE FROM home_rule_pending_timer`)
	if err != nil {
		return storageErr("delete all pending timers", err)
	}
	return nil
}

func (s *SQLiteStore) ListDuePendingTimers(ctx context.Context, now time.Time) ([]PendingTimer, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
SELECT rule_id, entity_id, condition_hash, started_at, due_at
FROM home_rule_pending_timer
WHERE due_at <= ?
ORDER BY due_at ASC`, formatTime(now.UTC()))
	if err != nil {
		return nil, storageErr("list due pending timers", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]PendingTimer, 0)
	for rows.Next() {
		var pt PendingTimer
		var startedRaw, dueRaw string
		if scanErr := rows.Scan(&pt.RuleID, &pt.EntityID, &pt.ConditionHash, &startedRaw, &dueRaw); scanErr != nil {
			return nil, storageErr("scan pending timer", scanErr)
		}
		pt.StartedAt, _ = parseTime(startedRaw)
		pt.DueAt, _ = parseTime(dueRaw)
		out = append(out, pt)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate pending timers", err)
	}
	return out, nil
}

func (s *SQLiteStore) ListAllPendingTimers(ctx context.Context) ([]PendingTimer, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome store is unavailable")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
SELECT rule_id, entity_id, condition_hash, started_at, due_at
FROM home_rule_pending_timer
ORDER BY due_at ASC`)
	if err != nil {
		return nil, storageErr("list pending timers", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]PendingTimer, 0)
	for rows.Next() {
		var pt PendingTimer
		var startedRaw, dueRaw string
		if scanErr := rows.Scan(&pt.RuleID, &pt.EntityID, &pt.ConditionHash, &startedRaw, &dueRaw); scanErr != nil {
			return nil, storageErr("scan pending timer", scanErr)
		}
		pt.StartedAt, _ = parseTime(startedRaw)
		pt.DueAt, _ = parseTime(dueRaw)
		out = append(out, pt)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate pending timers", err)
	}
	return out, nil
}

func scanHomeRule(row rowScanner) (HomeRule, error) {
	var rec HomeRule
	var originRaw, trigKindRaw, trigRaw, condRaw, actionsRaw string
	var stopInt, urgentInt, enabledInt int
	var lastRunRaw, createdRaw, updatedRaw string
	if err := row.Scan(
		&rec.ID, &rec.OwnerID, &rec.Name, &originRaw, &rec.Priority, &stopInt,
		&trigKindRaw, &trigRaw, &condRaw,
		&rec.ScriptSkillRef, &rec.ScriptRelPath, &rec.ScriptSHA256,
		&actionsRaw, &rec.CooldownSeconds, &rec.DebounceSeconds, &rec.OverrideCooldownSeconds,
		&urgentInt, &enabledInt, &rec.PausedReason,
		&lastRunRaw, &rec.LastOutcome, &rec.LastSkipReason,
		&rec.FireCount, &createdRaw, &updatedRaw,
	); err != nil {
		return HomeRule{}, err
	}
	rec.SourceOrigin = RuleSourceOrigin(originRaw)
	rec.StopOnMatch = stopInt == 1
	rec.TriggerKind = TriggerKind(trigKindRaw)
	rec.UrgentNightRing = urgentInt == 1
	rec.Enabled = enabledInt == 1
	rec.LastRunAt, _ = parseTime(lastRunRaw)
	rec.CreatedAt, _ = parseTime(createdRaw)
	rec.UpdatedAt, _ = parseTime(updatedRaw)
	if err := json.Unmarshal([]byte(trigRaw), &rec.TriggerConfig); err != nil {
		return HomeRule{}, err
	}
	if err := json.Unmarshal([]byte(condRaw), &rec.Conditions); err != nil {
		return HomeRule{}, err
	}
	if err := json.Unmarshal([]byte(actionsRaw), &rec.Actions); err != nil {
		return HomeRule{}, err
	}
	return rec, nil
}
