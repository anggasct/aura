package proactive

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
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func classifyWriteErr(op string, err error) error {
	classified := sqlite.Classify(err)
	switch {
	case fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique):
		return wrapError(ErrorCodeConflict, "proactive: "+op+": duplicate record", err)
	case fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintNotNull),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey):
		return wrapError(ErrorCodeInvalidArgument, "proactive: "+op+": constraint violation", err)
	default:
		return fmt.Errorf("proactive: %s: %w", op, err)
	}
}

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "proactive database must not be nil")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) LoadState(ctx context.Context, fallback *Config) (*State, error) {
	var (
		enabled        int
		intervalSec    int64
		timezone       string
		destAlias      string
		morningTime    string
		eveningTime    string
		topicsJSON     string
		sourcesJSON    string
		urgentJSON     string
		lastCheckRaw   string
		lastMorningDay string
		lastEveningDay string
		budgetWindow   string
		updatedRaw     string
	)
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT enabled, interval_seconds, timezone, destination_alias,
			morning_brief_time, evening_brief_time, brief_topics_json,
			enabled_sources_json, urgent_rules_json, last_check_at,
			last_morning_brief_day, last_evening_brief_day, budget_paused_window, updated_at
		FROM proactive_state WHERE id = 1`).Scan(
		&enabled, &intervalSec, &timezone, &destAlias,
		&morningTime, &eveningTime, &topicsJSON,
		&sourcesJSON, &urgentJSON, &lastCheckRaw,
		&lastMorningDay, &lastEveningDay, &budgetWindow, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return stateFromConfig(fallback), nil
	}
	if err != nil {
		return nil, fmt.Errorf("proactive: load state: %w", err)
	}
	var topics []string
	if err := json.Unmarshal([]byte(topicsJSON), &topics); err != nil {
		return nil, fmt.Errorf("proactive: decode brief topics: %w", err)
	}
	var sources []string
	if err := json.Unmarshal([]byte(sourcesJSON), &sources); err != nil {
		return nil, fmt.Errorf("proactive: decode enabled sources: %w", err)
	}
	var urgent []UrgentRule
	if err := json.Unmarshal([]byte(urgentJSON), &urgent); err != nil {
		return nil, fmt.Errorf("proactive: decode urgent rules: %w", err)
	}
	lastCheck, err := parseOptionalTime(lastCheckRaw)
	if err != nil {
		return nil, fmt.Errorf("proactive: parse last_check_at: %w", err)
	}
	updatedAt, err := parseRequiredTime(updatedRaw)
	if err != nil {
		return nil, fmt.Errorf("proactive: parse updated_at: %w", err)
	}
	inherited := strings.TrimSpace(timezone) == ""
	effectiveTZ := strings.TrimSpace(timezone)
	if inherited {
		if fallback != nil && strings.TrimSpace(fallback.Timezone) != "" {
			effectiveTZ = strings.TrimSpace(fallback.Timezone)
		} else {
			effectiveTZ = "UTC"
		}
	}
	return &State{
		Enabled:             enabled == 1,
		IntervalSeconds:     intervalSec,
		Timezone:            effectiveTZ,
		TimezoneInherited:   inherited,
		DestinationAlias:    destAlias,
		MorningBriefTime:    morningTime,
		EveningBriefTime:    eveningTime,
		BriefTopics:         topics,
		EnabledSources:      sources,
		UrgentRules:         urgent,
		LastCheckAt:         lastCheck,
		LastMorningBriefDay: lastMorningDay,
		LastEveningBriefDay: lastEveningDay,
		BudgetPausedWindow:  budgetWindow,
		UpdatedAt:           updatedAt,
	}, nil
}

func (s *SQLiteStore) SaveState(ctx context.Context, st *State) error {
	if st == nil {
		return errorf(ErrorCodeInvalidArgument, "proactive state must not be nil")
	}
	topics := st.BriefTopics
	if topics == nil {
		topics = []string{}
	}
	sources := st.EnabledSources
	if sources == nil {
		sources = []string{}
	}
	urgent := st.UrgentRules
	if urgent == nil {
		urgent = []UrgentRule{}
	}
	topicsBytes, err := json.Marshal(topics)
	if err != nil {
		return fmt.Errorf("proactive: encode brief topics: %w", err)
	}
	sourcesBytes, err := json.Marshal(sources)
	if err != nil {
		return fmt.Errorf("proactive: encode enabled sources: %w", err)
	}
	urgentBytes, err := json.Marshal(urgent)
	if err != nil {
		return fmt.Errorf("proactive: encode urgent rules: %w", err)
	}
	enabled := 0
	if st.Enabled {
		enabled = 1
	}
	updated := st.UpdatedAt
	if updated.IsZero() {
		updated = time.Now().UTC()
	}
	storedTZ := strings.TrimSpace(st.Timezone)
	if st.TimezoneInherited {
		storedTZ = ""
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO proactive_state (
			id, enabled, interval_seconds, timezone, destination_alias,
			morning_brief_time, evening_brief_time, brief_topics_json,
			enabled_sources_json, urgent_rules_json, last_check_at,
			last_morning_brief_day, last_evening_brief_day, budget_paused_window, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			interval_seconds = excluded.interval_seconds,
			timezone = excluded.timezone,
			destination_alias = excluded.destination_alias,
			morning_brief_time = excluded.morning_brief_time,
			evening_brief_time = excluded.evening_brief_time,
			brief_topics_json = excluded.brief_topics_json,
			enabled_sources_json = excluded.enabled_sources_json,
			urgent_rules_json = excluded.urgent_rules_json,
			last_check_at = excluded.last_check_at,
			last_morning_brief_day = excluded.last_morning_brief_day,
			last_evening_brief_day = excluded.last_evening_brief_day,
			budget_paused_window = excluded.budget_paused_window,
			updated_at = excluded.updated_at`,
		enabled, st.IntervalSeconds, storedTZ, st.DestinationAlias,
		st.MorningBriefTime, st.EveningBriefTime, string(topicsBytes),
		string(sourcesBytes), string(urgentBytes), formatOptionalTime(st.LastCheckAt),
		st.LastMorningBriefDay, st.LastEveningBriefDay, st.BudgetPausedWindow, formatTime(updated),
	)
	if err != nil {
		return classifyWriteErr("save state", err)
	}
	return nil
}

func (s *SQLiteStore) ensureStateRow(ctx context.Context, fallback *Config, now time.Time) error {
	st := stateFromConfig(fallback)
	topics := st.BriefTopics
	if topics == nil {
		topics = []string{}
	}
	sources := st.EnabledSources
	if sources == nil {
		sources = []string{}
	}
	topicsBytes, err := json.Marshal(topics)
	if err != nil {
		return fmt.Errorf("proactive: encode brief topics: %w", err)
	}
	sourcesBytes, err := json.Marshal(sources)
	if err != nil {
		return fmt.Errorf("proactive: encode enabled sources: %w", err)
	}
	enabled := 0
	if st.Enabled {
		enabled = 1
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO proactive_state (
			id, enabled, interval_seconds, timezone, destination_alias,
			morning_brief_time, evening_brief_time, brief_topics_json,
			enabled_sources_json, urgent_rules_json, last_check_at,
			last_morning_brief_day, last_evening_brief_day, budget_paused_window, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, '[]', '', '', '', '', ?)`,
		enabled, st.IntervalSeconds, "", st.DestinationAlias,
		st.MorningBriefTime, st.EveningBriefTime, string(topicsBytes),
		string(sourcesBytes), formatTime(now),
	)
	if err != nil {
		return classifyWriteErr("init state row", err)
	}
	return nil
}

func (s *SQLiteStore) UpdateLastCheckAt(ctx context.Context, fallback *Config, at, updatedAt time.Time) error {
	if err := s.ensureStateRow(ctx, fallback, updatedAt); err != nil {
		return err
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_state SET last_check_at = ?, updated_at = ? WHERE id = 1`,
		formatOptionalTime(at), formatTime(updatedAt),
	); err != nil {
		return classifyWriteErr("update last_check_at", err)
	}
	return nil
}

func (s *SQLiteStore) UpdateBriefDay(ctx context.Context, fallback *Config, kind, day string, updatedAt time.Time) error {
	if err := s.ensureStateRow(ctx, fallback, updatedAt); err != nil {
		return err
	}
	query := `UPDATE proactive_state SET last_morning_brief_day = ?, updated_at = ? WHERE id = 1`
	if kind == CheckKindEveningBrief {
		query = `UPDATE proactive_state SET last_evening_brief_day = ?, updated_at = ? WHERE id = 1`
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, query, day, formatTime(updatedAt)); err != nil {
		return classifyWriteErr("update brief day", err)
	}
	return nil
}

func (s *SQLiteStore) UpdateBudgetPausedWindow(ctx context.Context, fallback *Config, windowKey string, updatedAt time.Time) error {
	if err := s.ensureStateRow(ctx, fallback, updatedAt); err != nil {
		return err
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_state SET budget_paused_window = ?, updated_at = ? WHERE id = 1`,
		windowKey, formatTime(updatedAt),
	); err != nil {
		return classifyWriteErr("update budget_paused_window", err)
	}
	return nil
}

const triggerSelectCols = `id, name, kind, state, source, condition_json, priority,
	schedule_expr, when_json, fire_at, expires_at, cooldown_seconds,
	last_evaluated_at, last_fired_at, fire_count,
	consumer_ref, delivery_mode, last_state_key,
	created_at, updated_at`

func prefixUpperBound(prefix string) (string, bool) {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1]), true
		}
	}
	return "", false
}

func (s *SQLiteStore) CreateTrigger(ctx context.Context, tr *Trigger) error {
	if tr == nil {
		return errorf(ErrorCodeInvalidArgument, "trigger must not be nil")
	}
	condBytes, err := json.Marshal(tr.Condition)
	if err != nil {
		return fmt.Errorf("proactive: encode trigger condition: %w", err)
	}
	deliveryMode := tr.DeliveryMode
	if deliveryMode == "" {
		deliveryMode = TriggerDeliveryNotify
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO proactive_trigger (
			id, name, kind, state, source, condition_json, priority,
			schedule_expr, when_json, fire_at, expires_at, cooldown_seconds,
			last_evaluated_at, last_fired_at, fire_count,
			consumer_ref, delivery_mode, last_state_key,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tr.ID, tr.Name, tr.Kind, tr.State, tr.Source, string(condBytes), normalizePriority(tr.Priority),
		tr.ScheduleExpr, tr.WhenJSON, formatOptionalTime(tr.FireAt), formatOptionalTime(tr.ExpiresAt), tr.CooldownSeconds,
		formatOptionalTime(tr.LastEvaluatedAt), formatOptionalTime(tr.LastFiredAt), tr.FireCount,
		tr.ConsumerRef, deliveryMode, tr.LastStateKey,
		formatTime(tr.CreatedAt), formatTime(tr.UpdatedAt),
	)
	if err != nil {
		return classifyWriteErr("insert trigger", err)
	}
	return nil
}

func (s *SQLiteStore) GetTrigger(ctx context.Context, id string) (*Trigger, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+triggerSelectCols+`
		FROM proactive_trigger WHERE id = ?`, id)
	tr, err := scanTrigger(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "proactive trigger not found")
	}
	if err != nil {
		return nil, fmt.Errorf("proactive: get trigger: %w", err)
	}
	return tr, nil
}

func (s *SQLiteStore) ListTriggers(ctx context.Context, stateFilter string, limit int) ([]Trigger, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 200
	}
	query := `SELECT ` + triggerSelectCols + ` FROM proactive_trigger`
	var args []any
	if stateFilter != "" {
		query += ` WHERE state = ?`
		args = append(args, stateFilter)
	} else {
		query += ` WHERE state <> ?`
		args = append(args, TriggerStateDeleted)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("proactive: list triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Trigger
	for rows.Next() {
		tr, err := scanTrigger(rows)
		if err != nil {
			return nil, fmt.Errorf("proactive: scan trigger: %w", err)
		}
		out = append(out, *tr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("proactive: iterate triggers: %w", err)
	}
	return out, nil
}

func (s *SQLiteStore) ListActiveTriggersByConsumerPrefix(ctx context.Context, consumerPrefix string) ([]Trigger, error) {
	if strings.TrimSpace(consumerPrefix) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "consumer prefix is required")
	}
	upper, hasUpper := prefixUpperBound(consumerPrefix)
	var (
		rows *sql.Rows
		err  error
	)
	if hasUpper {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT `+triggerSelectCols+`
			FROM proactive_trigger
			WHERE consumer_ref >= ? AND consumer_ref < ? AND state = ?
			ORDER BY created_at ASC, id ASC`,
			consumerPrefix, upper, TriggerStateActive,
		)
	} else {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT `+triggerSelectCols+`
			FROM proactive_trigger
			WHERE consumer_ref >= ? AND state = ?
			ORDER BY created_at ASC, id ASC`,
			consumerPrefix, TriggerStateActive,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("proactive: list consumer triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Trigger
	for rows.Next() {
		tr, err := scanTrigger(rows)
		if err != nil {
			return nil, fmt.Errorf("proactive: scan consumer trigger: %w", err)
		}
		out = append(out, *tr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("proactive: iterate consumer triggers: %w", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpdateTrigger(ctx context.Context, tr *Trigger) error {
	if tr == nil {
		return errorf(ErrorCodeInvalidArgument, "trigger must not be nil")
	}
	condBytes, err := json.Marshal(tr.Condition)
	if err != nil {
		return fmt.Errorf("proactive: encode trigger condition: %w", err)
	}
	deliveryMode := tr.DeliveryMode
	if deliveryMode == "" {
		deliveryMode = TriggerDeliveryNotify
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_trigger SET
			name = ?, kind = ?, state = ?, source = ?, condition_json = ?, priority = ?,
			schedule_expr = ?, when_json = ?, fire_at = ?, expires_at = ?, cooldown_seconds = ?,
			last_evaluated_at = ?, last_fired_at = ?, fire_count = ?,
			consumer_ref = ?, delivery_mode = ?, last_state_key = ?,
			updated_at = ?
		WHERE id = ?`,
		tr.Name, tr.Kind, tr.State, tr.Source, string(condBytes), normalizePriority(tr.Priority),
		tr.ScheduleExpr, tr.WhenJSON, formatOptionalTime(tr.FireAt), formatOptionalTime(tr.ExpiresAt), tr.CooldownSeconds,
		formatOptionalTime(tr.LastEvaluatedAt), formatOptionalTime(tr.LastFiredAt), tr.FireCount,
		tr.ConsumerRef, deliveryMode, tr.LastStateKey,
		formatTime(tr.UpdatedAt), tr.ID,
	)
	if err != nil {
		return classifyWriteErr("update trigger", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("proactive: trigger rows affected: %w", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "proactive trigger not found")
	}
	return nil
}

func (s *SQLiteStore) AdvanceTriggerEvaluationCAS(ctx context.Context, tr *Trigger, handoff *TriggerHandoff) (bool, error) {
	if tr == nil {
		return false, errorf(ErrorCodeInvalidArgument, "trigger must not be nil")
	}
	advanced := false
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		res, err := q.ExecContext(txCtx, `
			UPDATE proactive_trigger
			SET state = ?, last_evaluated_at = ?, last_fired_at = ?, fire_count = ?, last_state_key = ?, updated_at = ?
			WHERE id = ? AND state = ?`,
			tr.State, formatOptionalTime(tr.LastEvaluatedAt), formatOptionalTime(tr.LastFiredAt),
			tr.FireCount, tr.LastStateKey, formatTime(tr.UpdatedAt),
			tr.ID, TriggerStateActive,
		)
		if err != nil {
			return classifyWriteErr("advance trigger evaluation", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("proactive: advance trigger rows affected: %w", err)
		}
		if affected == 0 {
			return nil
		}
		if handoff != nil {
			untrusted := 0
			if handoff.Untrusted {
				untrusted = 1
			}
			if _, err := q.ExecContext(txCtx, `
				INSERT OR IGNORE INTO proactive_trigger_handoff (
					id, trigger_id, consumer_ref, fire_count, fired_at, untrusted, payload_json, acked_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, '')`,
				handoff.ID, handoff.TriggerID, handoff.ConsumerRef, handoff.FireCount,
				formatTime(handoff.FiredAt), untrusted, string(handoff.Payload),
			); err != nil {
				return classifyWriteErr("insert trigger handoff", err)
			}
		}
		advanced = true
		return nil
	})
	return advanced, err
}

func (s *SQLiteStore) ListPendingHandoffs(ctx context.Context, consumerPrefix string, limit int) ([]TriggerHandoff, error) {
	if strings.TrimSpace(consumerPrefix) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "consumer prefix is required")
	}
	if limit <= 0 {
		limit = 100
	}
	upper, hasUpper := prefixUpperBound(consumerPrefix)
	var (
		rows *sql.Rows
		err  error
	)
	if hasUpper {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT id, trigger_id, consumer_ref, fire_count, fired_at, untrusted, payload_json, acked_at
			FROM proactive_trigger_handoff
			WHERE consumer_ref >= ? AND consumer_ref < ? AND acked_at = ''
			ORDER BY fired_at ASC, id ASC
			LIMIT ?`,
			consumerPrefix, upper, limit,
		)
	} else {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT id, trigger_id, consumer_ref, fire_count, fired_at, untrusted, payload_json, acked_at
			FROM proactive_trigger_handoff
			WHERE consumer_ref >= ? AND acked_at = ''
			ORDER BY fired_at ASC, id ASC
			LIMIT ?`,
			consumerPrefix, limit,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("proactive: list pending handoffs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []TriggerHandoff
	for rows.Next() {
		var (
			h          TriggerHandoff
			firedAtRaw string
			ackedAtRaw string
			untrusted  int
			payloadRaw string
		)
		if err := rows.Scan(&h.ID, &h.TriggerID, &h.ConsumerRef, &h.FireCount, &firedAtRaw, &untrusted, &payloadRaw, &ackedAtRaw); err != nil {
			return nil, fmt.Errorf("proactive: scan handoff: %w", err)
		}
		h.Untrusted = untrusted != 0
		h.Payload = json.RawMessage(payloadRaw)
		if h.FiredAt, err = parseRequiredTime(firedAtRaw); err != nil {
			return nil, fmt.Errorf("proactive: parse handoff fired_at: %w", err)
		}
		if h.AckedAt, err = parseOptionalTime(ackedAtRaw); err != nil {
			return nil, fmt.Errorf("proactive: parse handoff acked_at: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("proactive: iterate handoffs: %w", err)
	}
	return out, nil
}

func (s *SQLiteStore) AckHandoff(ctx context.Context, id string, ackedAt time.Time) error {
	if strings.TrimSpace(id) == "" {
		return errorf(ErrorCodeInvalidArgument, "handoff id is required")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_trigger_handoff
		SET acked_at = ?
		WHERE id = ? AND acked_at = ''`,
		formatTime(ackedAt), strings.TrimSpace(id),
	); err != nil {
		return classifyWriteErr("ack handoff", err)
	}
	return nil
}

func (s *SQLiteStore) PauseTriggersByConsumer(ctx context.Context, consumerRef string, now time.Time) error {
	if strings.TrimSpace(consumerRef) == "" {
		return errorf(ErrorCodeInvalidArgument, "consumer ref is required")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_trigger
		SET state = ?, updated_at = ?
		WHERE consumer_ref = ? AND state = ?`,
		TriggerStatePaused, formatTime(now), consumerRef, TriggerStateActive,
	); err != nil {
		return classifyWriteErr("pause consumer triggers", err)
	}
	return nil
}

func (s *SQLiteStore) ResumeTriggersByConsumer(ctx context.Context, consumerRef string, now time.Time) error {
	if strings.TrimSpace(consumerRef) == "" {
		return errorf(ErrorCodeInvalidArgument, "consumer ref is required")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_trigger
		SET state = ?, updated_at = ?
		WHERE consumer_ref = ? AND state = ?`,
		TriggerStateActive, formatTime(now), consumerRef, TriggerStatePaused,
	); err != nil {
		return classifyWriteErr("resume consumer triggers", err)
	}
	return nil
}

func (s *SQLiteStore) DeleteTriggersByConsumer(ctx context.Context, consumerRef string, now time.Time) error {
	if strings.TrimSpace(consumerRef) == "" {
		return errorf(ErrorCodeInvalidArgument, "consumer ref is required")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_trigger
		SET state = ?, updated_at = ?
		WHERE consumer_ref = ? AND state <> ?`,
		TriggerStateDeleted, formatTime(now), consumerRef, TriggerStateDeleted,
	); err != nil {
		return classifyWriteErr("delete consumer triggers", err)
	}
	return nil
}

func (s *SQLiteStore) UpdateTriggersWhenByConsumer(ctx context.Context, consumerRef, whenJSON string, now time.Time) error {
	if strings.TrimSpace(consumerRef) == "" {
		return errorf(ErrorCodeInvalidArgument, "consumer ref is required")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_trigger
		SET when_json = ?, schedule_expr = '', updated_at = ?
		WHERE consumer_ref = ? AND state IN (?, ?)`,
		whenJSON, formatTime(now), consumerRef, TriggerStateActive, TriggerStatePaused,
	); err != nil {
		return classifyWriteErr("update consumer triggers when_json", err)
	}
	return nil
}

func (s *SQLiteStore) ListTriggersByConsumer(ctx context.Context, consumerRef string) ([]Trigger, error) {
	if strings.TrimSpace(consumerRef) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "consumer ref is required")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+triggerSelectCols+`
		FROM proactive_trigger
		WHERE consumer_ref = ? AND state <> ?
		ORDER BY created_at ASC, id ASC`,
		consumerRef, TriggerStateDeleted,
	)
	if err != nil {
		return nil, fmt.Errorf("proactive: list triggers by consumer: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Trigger
	for rows.Next() {
		tr, err := scanTrigger(rows)
		if err != nil {
			return nil, fmt.Errorf("proactive: scan trigger by consumer: %w", err)
		}
		out = append(out, *tr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("proactive: iterate triggers by consumer: %w", err)
	}
	return out, nil
}

func (s *SQLiteStore) ExpireDueTriggers(ctx context.Context, now time.Time) (int, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_trigger
		SET state = ?, updated_at = ?
		WHERE state IN (?, ?) AND expires_at <> '' AND expires_at <= ?`,
		TriggerStateExpired, formatTime(now), TriggerStateActive, TriggerStatePaused, formatTime(now),
	)
	if err != nil {
		return 0, fmt.Errorf("proactive: expire triggers: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("proactive: expired trigger count: %w", err)
	}
	return int(n), nil
}

func (s *SQLiteStore) GetFinding(ctx context.Context, fingerprint string) (*Finding, bool, error) {
	var (
		f         Finding
		firstRaw  string
		lastRaw   string
		reportRaw string
	)
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT fingerprint, source, external_id, category, priority, title, summary, status,
			first_seen_at, last_seen_at, reported_at
		FROM proactive_finding WHERE fingerprint = ?`, fingerprint).Scan(
		&f.Fingerprint, &f.Source, &f.ExternalID, &f.Category, &f.Priority, &f.Title, &f.Summary, &f.Status,
		&firstRaw, &lastRaw, &reportRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("proactive: get finding: %w", err)
	}
	if f.FirstSeenAt, err = parseRequiredTime(firstRaw); err != nil {
		return nil, false, fmt.Errorf("proactive: parse finding first_seen_at: %w", err)
	}
	if f.LastSeenAt, err = parseRequiredTime(lastRaw); err != nil {
		return nil, false, fmt.Errorf("proactive: parse finding last_seen_at: %w", err)
	}
	if f.ReportedAt, err = parseOptionalTime(reportRaw); err != nil {
		return nil, false, fmt.Errorf("proactive: parse finding reported_at: %w", err)
	}
	return &f, true, nil
}

func (s *SQLiteStore) UpsertFinding(ctx context.Context, f *Finding) error {
	if f == nil {
		return errorf(ErrorCodeInvalidArgument, "finding must not be nil")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO proactive_finding (
			fingerprint, source, external_id, category, priority, title, summary, status,
			first_seen_at, last_seen_at, reported_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(fingerprint) DO UPDATE SET
			priority = excluded.priority,
			title = excluded.title,
			summary = excluded.summary,
			status = excluded.status,
			last_seen_at = excluded.last_seen_at,
			reported_at = CASE WHEN excluded.reported_at <> '' THEN excluded.reported_at ELSE proactive_finding.reported_at END`,
		f.Fingerprint, f.Source, f.ExternalID, f.Category, normalizePriority(f.Priority), f.Title, f.Summary, f.Status,
		formatTime(f.FirstSeenAt), formatTime(f.LastSeenAt), formatOptionalTime(f.ReportedAt),
	)
	if err != nil {
		return classifyWriteErr("upsert finding", err)
	}
	return nil
}

func (s *SQLiteStore) AddSuppression(ctx context.Context, rule *Suppression) error {
	if rule == nil {
		return errorf(ErrorCodeInvalidArgument, "suppression rule must not be nil")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO proactive_suppression (id, source, category, pattern, match_type, reason, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		rule.ID, rule.Source, rule.Category, rule.Pattern, rule.MatchType, rule.Reason, formatTime(rule.CreatedAt),
	)
	if err != nil {
		return classifyWriteErr("insert suppression", err)
	}
	return nil
}

func (s *SQLiteStore) ListSuppressions(ctx context.Context, limit int) ([]Suppression, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 200
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, source, category, pattern, match_type, reason, created_at
		FROM proactive_suppression
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("proactive: list suppressions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Suppression
	for rows.Next() {
		var r Suppression
		var createdRaw string
		if err := rows.Scan(&r.ID, &r.Source, &r.Category, &r.Pattern, &r.MatchType, &r.Reason, &createdRaw); err != nil {
			return nil, fmt.Errorf("proactive: scan suppression: %w", err)
		}
		var parseErr error
		if r.CreatedAt, parseErr = parseRequiredTime(createdRaw); parseErr != nil {
			return nil, fmt.Errorf("proactive: parse suppression created_at: %w", parseErr)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("proactive: iterate suppressions: %w", err)
	}
	return out, nil
}

func (s *SQLiteStore) DeleteSuppression(ctx context.Context, id string) error {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM proactive_suppression WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("proactive: delete suppression: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("proactive: suppression rows affected: %w", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "suppression rule not found")
	}
	return nil
}

func (s *SQLiteStore) RecordSourceSuccess(ctx context.Context, source string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO proactive_source_health (source, consecutive_failures, last_error_code, last_success_at, last_failure_at, alerted_at)
		VALUES (?, 0, '', ?, '', '')
		ON CONFLICT(source) DO UPDATE SET
			consecutive_failures = 0,
			last_error_code = '',
			last_success_at = excluded.last_success_at,
			alerted_at = ''`,
		source, formatTime(now),
	)
	if err != nil {
		return fmt.Errorf("proactive: record source success: %w", err)
	}
	return nil
}

func (s *SQLiteStore) RecordSourceFailure(ctx context.Context, source, errCode string, now time.Time) (*SourceHealth, error) {
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO proactive_source_health (source, consecutive_failures, last_error_code, last_success_at, last_failure_at, alerted_at)
		VALUES (?, 1, ?, '', ?, '')
		ON CONFLICT(source) DO UPDATE SET
			consecutive_failures = proactive_source_health.consecutive_failures + 1,
			last_error_code = excluded.last_error_code,
			last_failure_at = excluded.last_failure_at`,
		source, errCode, formatTime(now),
	)
	if err != nil {
		return nil, fmt.Errorf("proactive: record source failure: %w", err)
	}
	return s.getSourceHealth(ctx, source)
}

func (s *SQLiteStore) MarkSourceAlerted(ctx context.Context, source string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE proactive_source_health SET alerted_at = ? WHERE source = ?`,
		formatTime(now), source,
	)
	if err != nil {
		return fmt.Errorf("proactive: mark source alerted: %w", err)
	}
	return nil
}

func (s *SQLiteStore) getSourceHealth(ctx context.Context, source string) (*SourceHealth, error) {
	var (
		h          SourceHealth
		successRaw string
		failureRaw string
		alertedRaw string
	)
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT source, consecutive_failures, last_error_code, last_success_at, last_failure_at, alerted_at
		FROM proactive_source_health WHERE source = ?`, source).Scan(
		&h.Source, &h.ConsecutiveFailures, &h.LastErrorCode, &successRaw, &failureRaw, &alertedRaw,
	)
	if err != nil {
		return nil, fmt.Errorf("proactive: read source health: %w", err)
	}
	if h.LastSuccessAt, err = parseOptionalTime(successRaw); err != nil {
		return nil, fmt.Errorf("proactive: parse last_success_at: %w", err)
	}
	if h.LastFailureAt, err = parseOptionalTime(failureRaw); err != nil {
		return nil, fmt.Errorf("proactive: parse last_failure_at: %w", err)
	}
	if h.AlertedAt, err = parseOptionalTime(alertedRaw); err != nil {
		return nil, fmt.Errorf("proactive: parse alerted_at: %w", err)
	}
	return &h, nil
}

func (s *SQLiteStore) InsertCheckLog(ctx context.Context, entry *CheckLog) error {
	if entry == nil {
		return errorf(ErrorCodeInvalidArgument, "check log entry must not be nil")
	}
	sources := entry.Sources
	if sources == nil {
		sources = []string{}
	}
	sourcesBytes, err := json.Marshal(sources)
	if err != nil {
		return fmt.Errorf("proactive: encode log sources: %w", err)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO proactive_check_log (
			id, kind, started_at, finished_at, outcome, sources_json,
			findings_count, notified_count, reason, broadcast_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.Kind, formatTime(entry.StartedAt), formatTime(entry.FinishedAt), entry.Outcome,
		string(sourcesBytes), entry.FindingsCount, entry.NotifiedCount, entry.Reason, entry.BroadcastID,
	)
	if err != nil {
		return fmt.Errorf("proactive: insert check log: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ListCheckLogs(ctx context.Context, limit int) ([]CheckLog, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, kind, started_at, finished_at, outcome, sources_json,
			findings_count, notified_count, reason, broadcast_id
		FROM proactive_check_log
		ORDER BY started_at DESC, id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("proactive: list check logs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []CheckLog
	for rows.Next() {
		var (
			entry      CheckLog
			startRaw   string
			finishRaw  string
			sourcesRaw string
		)
		if err := rows.Scan(
			&entry.ID, &entry.Kind, &startRaw, &finishRaw, &entry.Outcome, &sourcesRaw,
			&entry.FindingsCount, &entry.NotifiedCount, &entry.Reason, &entry.BroadcastID,
		); err != nil {
			return nil, fmt.Errorf("proactive: scan check log: %w", err)
		}
		var parseErr error
		if entry.StartedAt, parseErr = parseRequiredTime(startRaw); parseErr != nil {
			return nil, fmt.Errorf("proactive: parse check log started_at: %w", parseErr)
		}
		if entry.FinishedAt, parseErr = parseRequiredTime(finishRaw); parseErr != nil {
			return nil, fmt.Errorf("proactive: parse check log finished_at: %w", parseErr)
		}
		if err := json.Unmarshal([]byte(sourcesRaw), &entry.Sources); err != nil {
			return nil, fmt.Errorf("proactive: decode check log sources: %w", err)
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("proactive: iterate check logs: %w", err)
	}
	return out, nil
}

func (s *SQLiteStore) PruneLogs(ctx context.Context, before time.Time) (int, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM proactive_check_log WHERE started_at < ?`, formatTime(before))
	if err != nil {
		return 0, fmt.Errorf("proactive: prune check logs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("proactive: pruned log count: %w", err)
	}
	return int(n), nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTrigger(scanner rowScanner) (*Trigger, error) {
	var (
		tr           Trigger
		condRaw      string
		fireAtRaw    string
		expiresAtRaw string
		lastEvalRaw  string
		lastFiredRaw string
		createdAtRaw string
		updatedAtRaw string
	)
	if err := scanner.Scan(
		&tr.ID, &tr.Name, &tr.Kind, &tr.State, &tr.Source, &condRaw, &tr.Priority,
		&tr.ScheduleExpr, &tr.WhenJSON, &fireAtRaw, &expiresAtRaw, &tr.CooldownSeconds,
		&lastEvalRaw, &lastFiredRaw, &tr.FireCount,
		&tr.ConsumerRef, &tr.DeliveryMode, &tr.LastStateKey,
		&createdAtRaw, &updatedAtRaw,
	); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(condRaw), &tr.Condition); err != nil {
		return nil, fmt.Errorf("decode condition: %w", err)
	}
	var err error
	if tr.FireAt, err = parseOptionalTime(fireAtRaw); err != nil {
		return nil, fmt.Errorf("parse fire_at: %w", err)
	}
	if tr.ExpiresAt, err = parseOptionalTime(expiresAtRaw); err != nil {
		return nil, fmt.Errorf("parse expires_at: %w", err)
	}
	if tr.LastEvaluatedAt, err = parseOptionalTime(lastEvalRaw); err != nil {
		return nil, fmt.Errorf("parse last_evaluated_at: %w", err)
	}
	if tr.LastFiredAt, err = parseOptionalTime(lastFiredRaw); err != nil {
		return nil, fmt.Errorf("parse last_fired_at: %w", err)
	}
	if tr.CreatedAt, err = parseRequiredTime(createdAtRaw); err != nil {
		return nil, fmt.Errorf("parse created_at: %w", err)
	}
	if tr.UpdatedAt, err = parseRequiredTime(updatedAtRaw); err != nil {
		return nil, fmt.Errorf("parse updated_at: %w", err)
	}
	return &tr, nil
}

func stateFromConfig(cfg *Config) *State {
	if cfg == nil {
		d := Default()
		cfg = &d
	}
	intervalSec := int64(time.Duration(cfg.CheckInterval).Seconds())
	if intervalSec < 60 {
		intervalSec = 1800
	}
	tz := cfg.Timezone
	if tz == "" {
		tz = "UTC"
	}
	return &State{
		Enabled:           cfg.Enabled,
		IntervalSeconds:   intervalSec,
		Timezone:          tz,
		TimezoneInherited: true,
		DestinationAlias:  cfg.DestinationAlias,
		MorningBriefTime:  cfg.MorningBriefTime,
		EveningBriefTime:  cfg.EveningBriefTime,
		BriefTopics:       slices.Clone(cfg.BriefTopics),
		EnabledSources:    slices.Clone(cfg.EnabledSources),
		UrgentRules:       []UrgentRule{},
	}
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
	if raw == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func newID(prefix string) (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("proactive: generate id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(buf), nil
}
