package skills

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	defaultSkillListLimit = 50
	maxSkillListLimit     = 1000
)

type SQLiteStore struct {
	db *sql.DB
}

var _ Registry = (*SQLiteStore)(nil)

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	return &SQLiteStore{db: db}, nil
}

func validSkillState(state string) bool {
	switch state {
	case StateQuarantined, StateActive, StateDisabled, StateRejected, StateConflict:
		return true
	default:
		return false
	}
}

func (s *SQLiteStore) UpsertScan(ctx context.Context, record *Record) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return false, errNilArgument("ctx")
	}
	if record == nil {
		return false, errNilArgument("record")
	}
	if record.ID == "" || record.Name == "" || record.Origin == "" || record.Digest == "" {
		return false, Errorf(ErrorCodeSkillInvalid, "skill identity fields must not be empty")
	}
	if !validSkillState(record.State) {
		return false, Errorf(ErrorCodeSkillInvalid, "skill state is not valid")
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{"validation", record.Validation},
		{"requested", record.Requested},
		{"granted", record.Granted},
	} {
		if !json.Valid([]byte(field.value)) {
			return false, Errorf(ErrorCodeSkillInvalid, "skill %s must be valid JSON", field.name)
		}
	}
	var reviewed any
	if record.ReviewedAt != "" {
		parsed, err := sqlite.ParseTime(record.ReviewedAt)
		if err != nil {
			return false, Errorf(ErrorCodeSkillInvalid, "skill reviewed_at is not valid")
		}
		reviewed = sqlite.FormatTime(parsed)
	}
	now := sqlite.FormatTime(time.Now().UTC())
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO skill_package (id, canonical_name, origin_json, content_digest, state, validation_json, requested_capabilities_json, granted_capabilities_json, reviewed_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO NOTHING
`, record.ID, record.Name, record.Origin, record.Digest, record.State, record.Validation, record.Requested, record.Granted, reviewed, now, now)
	if err != nil {
		return false, fmt.Errorf("record skill scan: %w", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record skill scan: %w", sqlite.Classify(err))
	}
	return affected == 1, nil
}

func (s *SQLiteStore) Get(ctx context.Context, id string) (Record, error) {
	if s == nil || s.db == nil {
		return Record{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return Record{}, errNilArgument("ctx")
	}
	if id == "" {
		return Record{}, Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	var record Record
	var reviewed, created, updated sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT id, canonical_name, origin_json, content_digest, state, validation_json, requested_capabilities_json, granted_capabilities_json, reviewed_at, created_at, updated_at, COALESCE(accepted_taint_source, '')
FROM skill_package WHERE id = ?
`, id).Scan(&record.ID, &record.Name, &record.Origin, &record.Digest, &record.State, &record.Validation, &record.Requested, &record.Granted, &reviewed, &created, &updated, &record.AcceptedTaintSource)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, Errorf(ErrorCodeSkillNotFound, "skill is not registered")
	}
	if err != nil {
		return Record{}, fmt.Errorf("read skill: %w", sqlite.Classify(err))
	}
	if err := bindSkillTimes(&record, reviewed, created, updated); err != nil {
		return Record{}, err
	}
	return record, nil
}

func (s *SQLiteStore) ListByState(ctx context.Context, state string, limit int) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return nil, errNilArgument("ctx")
	}
	if !validSkillState(state) {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill state is not valid")
	}
	if limit < 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = defaultSkillListLimit
	}
	if limit > maxSkillListLimit {
		limit = maxSkillListLimit
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT id, canonical_name, origin_json, content_digest, state, validation_json, requested_capabilities_json, granted_capabilities_json, reviewed_at, created_at, updated_at, COALESCE(accepted_taint_source, '')
FROM skill_package WHERE state = ? ORDER BY updated_at DESC, id ASC LIMIT ?
`, state, limit)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	return scanSkillRecords(rows, limit)
}

func (s *SQLiteStore) ListAll(ctx context.Context, limit int) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return nil, errNilArgument("ctx")
	}
	if limit < 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = defaultSkillListLimit
	}
	if limit > maxSkillListLimit {
		limit = maxSkillListLimit
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT id, canonical_name, origin_json, content_digest, state, validation_json, requested_capabilities_json, granted_capabilities_json, reviewed_at, created_at, updated_at, COALESCE(accepted_taint_source, '')
FROM skill_package ORDER BY updated_at DESC, id ASC LIMIT ?
`, limit)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	return scanSkillRecords(rows, limit)
}

func scanSkillRecords(rows *sql.Rows, limit int) ([]Record, error) {
	out := make([]Record, 0, limit)
	for rows.Next() {
		var record Record
		var reviewed, created, updated sql.NullString
		if err := rows.Scan(&record.ID, &record.Name, &record.Origin, &record.Digest, &record.State, &record.Validation, &record.Requested, &record.Granted, &reviewed, &created, &updated, &record.AcceptedTaintSource); err != nil {
			return nil, fmt.Errorf("list skills: %w", sqlite.Classify(err))
		}
		if err := bindSkillTimes(&record, reviewed, created, updated); err != nil {
			return nil, err
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list skills: %w", sqlite.Classify(err))
	}
	return out, nil
}

func bindSkillTimes(record *Record, reviewed, created, updated sql.NullString) error {
	if reviewed.Valid && reviewed.String != "" {
		parsed, err := sqlite.ParseTime(reviewed.String)
		if err != nil {
			return Errorf(ErrorCodeSkillInvalid, "skill reviewed_at is not valid")
		}
		record.ReviewedAt = sqlite.FormatTime(parsed)
	}
	if !created.Valid {
		return Errorf(ErrorCodeSkillInvalid, "skill created_at is not valid")
	}
	if _, err := sqlite.ParseTime(created.String); err != nil {
		return Errorf(ErrorCodeSkillInvalid, "skill created_at is not valid")
	}
	if !updated.Valid {
		return Errorf(ErrorCodeSkillInvalid, "skill updated_at is not valid")
	}
	if _, err := sqlite.ParseTime(updated.String); err != nil {
		return Errorf(ErrorCodeSkillInvalid, "skill updated_at is not valid")
	}
	return nil
}

func (s *SQLiteStore) AcceptSkill(ctx context.Context, id, digest, granted, taintSource string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return nil, errNilArgument("ctx")
	}
	if id == "" || digest == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "skill id and digest must not be empty")
	}
	if !json.Valid([]byte(granted)) {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill grants must be valid JSON")
	}
	var supersededIDs []string
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		now := sqlite.FormatTime(time.Now().UTC())
		result, err := conn.ExecContext(txCtx, `
UPDATE skill_package
SET state = ?, granted_capabilities_json = ?, reviewed_at = ?, updated_at = ?, accepted_taint_source = NULLIF(?, '')
WHERE id = ? AND state = ? AND content_digest = ?
`, StateActive, granted, now, now, taintSource, id, StateQuarantined, digest)
		if err != nil {
			return fmt.Errorf("accept skill: %w", sqlite.Classify(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("accept skill: %w", sqlite.Classify(err))
		}
		if affected != 1 {
			return s.classifyReviewConflict(txCtx, id, digest)
		}
		var canonicalName, originRaw string
		if err := conn.QueryRowContext(txCtx, `SELECT canonical_name, origin_json FROM skill_package WHERE id = ?`, id).Scan(&canonicalName, &originRaw); err != nil {
			return fmt.Errorf("load accepted skill origin: %w", sqlite.Classify(err))
		}
		registryID, ok := supersedingRegistryID(originRaw)
		if !ok {
			return nil
		}
		rows, err := conn.QueryContext(txCtx, `
SELECT id, origin_json
FROM skill_package
WHERE canonical_name = ? AND state = ? AND id != ?
`, canonicalName, StateActive, id)
		if err != nil {
			return fmt.Errorf("query superseded registry skills: %w", sqlite.Classify(err))
		}
		defer func() { _ = rows.Close() }()
		var toDisable []string
		for rows.Next() {
			var otherID, otherOriginRaw string
			if err := rows.Scan(&otherID, &otherOriginRaw); err != nil {
				return fmt.Errorf("scan superseded registry skill: %w", sqlite.Classify(err))
			}
			if otherRegistryID, ok := supersedingRegistryID(otherOriginRaw); ok && otherRegistryID == registryID {
				toDisable = append(toDisable, otherID)
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate superseded registry skills: %w", sqlite.Classify(err))
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close superseded registry skills: %w", sqlite.Classify(err))
		}
		for _, otherID := range toDisable {
			if _, err := conn.ExecContext(txCtx, `
UPDATE skill_package
SET state = ?, updated_at = ?
WHERE id = ? AND state = ?
`, StateDisabled, now, otherID, StateActive); err != nil {
				return fmt.Errorf("disable superseded registry skill: %w", sqlite.Classify(err))
			}
		}
		supersededIDs = toDisable
		return nil
	})
	if err != nil {
		return nil, err
	}
	return supersededIDs, nil
}

func supersedingRegistryID(originRaw string) (string, bool) {
	origin, err := parseLocalOrigin(originRaw)
	if err != nil || origin.Kind != OriginRegistry || origin.RegistryID == "" {
		return "", false
	}
	return origin.RegistryID, true
}

func (s *SQLiteStore) ClearSkillTaint(ctx context.Context, id, digest, granted string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if id == "" || digest == "" {
		return Errorf(ErrorCodeInvalidArgument, "skill id and digest must not be empty")
	}
	if !json.Valid([]byte(granted)) {
		return Errorf(ErrorCodeSkillInvalid, "skill grants must be valid JSON")
	}
	now := sqlite.FormatTime(time.Now().UTC())
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE skill_package
SET granted_capabilities_json = ?, reviewed_at = ?, updated_at = ?, accepted_taint_source = NULL
WHERE id = ? AND state = ? AND content_digest = ? AND accepted_taint_source IS NOT NULL
`, granted, now, now, id, StateActive, digest)
	if err != nil {
		return fmt.Errorf("clear skill taint: %w", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("clear skill taint: %w", sqlite.Classify(err))
	}
	if affected == 1 {
		return nil
	}
	return s.classifyReviewConflict(ctx, id, digest)
}

func (s *SQLiteStore) RejectSkill(ctx context.Context, id string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if id == "" {
		return Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	now := sqlite.FormatTime(time.Now().UTC())
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE skill_package
SET state = ?, reviewed_at = ?, updated_at = ?
WHERE id = ? AND state = ?
`, StateRejected, now, now, id, StateQuarantined)
	if err != nil {
		return fmt.Errorf("reject skill: %w", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("reject skill: %w", sqlite.Classify(err))
	}
	if affected == 1 {
		return nil
	}
	return s.classifyReviewConflict(ctx, id, "")
}

func (s *SQLiteStore) DisableSkill(ctx context.Context, id string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if id == "" {
		return Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	now := sqlite.FormatTime(time.Now().UTC())
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE skill_package
SET state = ?, updated_at = ?
WHERE id = ? AND state = ?
`, StateDisabled, now, id, StateActive)
	if err != nil {
		return fmt.Errorf("disable skill: %w", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("disable skill: %w", sqlite.Classify(err))
	}
	if affected == 1 {
		return nil
	}
	return s.classifyReviewConflict(ctx, id, "")
}

func (s *SQLiteStore) classifyReviewConflict(ctx context.Context, id, digest string) error {
	var state, current string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT state, content_digest FROM skill_package WHERE id = ?`, id).Scan(&state, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return Errorf(ErrorCodeSkillNotFound, "skill is not registered")
	}
	if err != nil {
		return fmt.Errorf("read skill: %w", sqlite.Classify(err))
	}
	if digest != "" && current != digest {
		return Errorf(ErrorCodeSkillDigestChanged, "skill content changed since review")
	}
	return Errorf(ErrorCodeSkillInvalid, "skill state does not allow the transition")
}

type PackageStats struct {
	ID              string
	Name            string
	Digest          string
	ActivationCount int64
	LastActivatedAt time.Time
	CreatedAt       time.Time
	RetiredReason   string
}

func (s *SQLiteStore) RecordActivation(ctx context.Context, id string, at time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if id == "" {
		return Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	ts := sqlite.FormatTime(at.UTC())
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE skill_package
SET activation_count = activation_count + 1,
    last_activated_at = ?,
    updated_at = ?
WHERE id = ? AND state = ?
`, ts, ts, id, StateActive)
	if err != nil {
		return fmt.Errorf("record skill activation: %w", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) ListStats(ctx context.Context) ([]PackageStats, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return nil, errNilArgument("ctx")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT id, canonical_name, content_digest, activation_count, last_activated_at, created_at, retired_reason
FROM skill_package
WHERE state = ?
ORDER BY canonical_name ASC, id ASC
`, StateActive)
	if err != nil {
		return nil, fmt.Errorf("list skill stats: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	out := []PackageStats{}
	for rows.Next() {
		var item PackageStats
		var lastAct, created sql.NullString
		if err := rows.Scan(&item.ID, &item.Name, &item.Digest, &item.ActivationCount, &lastAct, &created, &item.RetiredReason); err != nil {
			return nil, fmt.Errorf("scan skill stats: %w", sqlite.Classify(err))
		}
		if lastAct.Valid && lastAct.String != "" {
			parsed, perr := sqlite.ParseTime(lastAct.String)
			if perr != nil {
				return nil, fmt.Errorf("parse skill last_activated_at: %w", perr)
			}
			item.LastActivatedAt = parsed
		}
		if created.Valid && created.String != "" {
			parsed, perr := sqlite.ParseTime(created.String)
			if perr != nil {
				return nil, fmt.Errorf("parse skill created_at: %w", perr)
			}
			item.CreatedAt = parsed
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate skill stats: %w", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) RequeueScan(ctx context.Context, record *Record) (bool, error) {
	inserted, err := s.UpsertScan(ctx, record)
	if err != nil || inserted {
		return inserted, err
	}
	now := sqlite.FormatTime(time.Now().UTC())
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE skill_package
SET state = ?,
    validation_json = ?,
    requested_capabilities_json = ?,
    granted_capabilities_json = ?,
    retired_reason = '',
    updated_at = ?
WHERE id = ? AND canonical_name = ? AND origin_json = ? AND content_digest = ?
  AND state IN (?, ?)
`, StateQuarantined, record.Validation, record.Requested, record.Granted, now,
		record.ID, record.Name, record.Origin, record.Digest, StateRejected, StateDisabled)
	if err != nil {
		return false, fmt.Errorf("requeue skill scan: %w", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("requeue skill scan: %w", sqlite.Classify(err))
	}
	return affected == 1, nil
}

func (s *SQLiteStore) AcceptAndSupersede(ctx context.Context, id, digest, granted, taintSource string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return nil, errNilArgument("ctx")
	}
	if id == "" || digest == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "skill id and digest must not be empty")
	}
	if !json.Valid([]byte(granted)) {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill grants must be valid JSON")
	}
	now := sqlite.FormatTime(time.Now().UTC())
	var supersededIDs []string
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		result, err := conn.ExecContext(txCtx, `
UPDATE skill_package
SET state = ?, granted_capabilities_json = ?, reviewed_at = ?, updated_at = ?, accepted_taint_source = NULLIF(?, ''), retired_reason = ''
WHERE id = ? AND state = ? AND content_digest = ?
`, StateActive, granted, now, now, taintSource, id, StateQuarantined, digest)
		if err != nil {
			return fmt.Errorf("accept skill: %w", sqlite.Classify(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("accept skill: %w", sqlite.Classify(err))
		}
		if affected != 1 {
			return s.classifyReviewConflict(txCtx, id, digest)
		}
		var canonicalName string
		if err := conn.QueryRowContext(txCtx, `SELECT canonical_name FROM skill_package WHERE id = ?`, id).Scan(&canonicalName); err != nil {
			return fmt.Errorf("load accepted skill name: %w", sqlite.Classify(err))
		}
		rows, err := conn.QueryContext(txCtx, `
SELECT id FROM skill_package
WHERE canonical_name = ? AND state = ? AND id != ?
ORDER BY id ASC
`, canonicalName, StateActive, id)
		if err != nil {
			return fmt.Errorf("query superseded skills: %w", sqlite.Classify(err))
		}
		defer func() { _ = rows.Close() }()
		var toDisable []string
		for rows.Next() {
			var otherID string
			if err := rows.Scan(&otherID); err != nil {
				return fmt.Errorf("scan superseded skill: %w", sqlite.Classify(err))
			}
			toDisable = append(toDisable, otherID)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate superseded skills: %w", sqlite.Classify(err))
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close superseded skills: %w", sqlite.Classify(err))
		}
		for _, otherID := range toDisable {
			if _, err := conn.ExecContext(txCtx, `
UPDATE skill_package
SET state = ?, retired_reason = 'superseded', updated_at = ?
WHERE id = ? AND state = ?
`, StateDisabled, now, otherID, StateActive); err != nil {
				return fmt.Errorf("disable superseded skill: %w", sqlite.Classify(err))
			}
		}
		supersededIDs = toDisable
		return nil
	})
	if err != nil {
		return nil, err
	}
	return supersededIDs, nil
}

func (s *SQLiteStore) RetireSkill(ctx context.Context, id, reason string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if id == "" {
		return Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	if len(reason) > 512 {
		return Errorf(ErrorCodeInvalidArgument, "retired reason exceeds 512 bytes")
	}
	now := sqlite.FormatTime(time.Now().UTC())
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE skill_package
SET state = ?, retired_reason = ?, updated_at = ?
WHERE id = ? AND state = ?
`, StateDisabled, reason, now, id, StateActive)
	if err != nil {
		return fmt.Errorf("retire skill: %w", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("retire skill: %w", sqlite.Classify(err))
	}
	if affected == 1 {
		return nil
	}
	return s.classifyReviewConflict(ctx, id, "")
}

func (s *SQLiteStore) RestoreSkill(ctx context.Context, disableID, restoreID, expectedRestoreDigest, reason string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if disableID == "" && restoreID == "" {
		return Errorf(ErrorCodeInvalidArgument, "disable or restore skill id is required")
	}
	if len(reason) > 512 {
		return Errorf(ErrorCodeInvalidArgument, "retired reason exceeds 512 bytes")
	}
	now := sqlite.FormatTime(time.Now().UTC())
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if disableID != "" {
			res, err := conn.ExecContext(txCtx, `
UPDATE skill_package
SET state = ?, retired_reason = ?, updated_at = ?
WHERE id = ? AND state = ?
`, StateDisabled, reason, now, disableID, StateActive)
			if err != nil {
				return fmt.Errorf("disable promoted skill: %w", sqlite.Classify(err))
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("disable promoted skill: %w", sqlite.Classify(err))
			}
			if affected != 1 {
				return s.classifyReviewConflict(txCtx, disableID, "")
			}
		}
		if restoreID == "" {
			return nil
		}
		var canonicalName, currentState, currentDigest string
		err := conn.QueryRowContext(txCtx, `
SELECT canonical_name, state, content_digest FROM skill_package WHERE id = ?
`, restoreID).Scan(&canonicalName, &currentState, &currentDigest)
		if errors.Is(err, sql.ErrNoRows) {
			return Errorf(ErrorCodeSkillNotFound, "restore skill is not registered")
		}
		if err != nil {
			return fmt.Errorf("read restore skill: %w", sqlite.Classify(err))
		}
		if expectedRestoreDigest != "" && currentDigest != expectedRestoreDigest {
			return Errorf(ErrorCodeSkillDigestChanged, "restore skill digest mismatch")
		}
		var otherActive int
		if err := conn.QueryRowContext(txCtx, `
SELECT COUNT(*) FROM skill_package WHERE canonical_name = ? AND state = ? AND id != ?
`, canonicalName, StateActive, restoreID).Scan(&otherActive); err != nil {
			return fmt.Errorf("check active skill conflict: %w", sqlite.Classify(err))
		}
		if otherActive > 0 {
			return Errorf(ErrorCodeSkillInvalid, "another revision of this skill is currently active")
		}
		res, err := conn.ExecContext(txCtx, `
UPDATE skill_package
SET state = ?, retired_reason = '', updated_at = ?
WHERE id = ? AND state IN (?, ?)
`, StateActive, now, restoreID, StateDisabled, StateQuarantined)
		if err != nil {
			return fmt.Errorf("restore skill: %w", sqlite.Classify(err))
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("restore skill: %w", sqlite.Classify(err))
		}
		if affected != 1 {
			return s.classifyReviewConflict(txCtx, restoreID, expectedRestoreDigest)
		}
		return nil
	})
}
