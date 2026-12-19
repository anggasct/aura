package talk

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "talk store requires a database")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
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

func parseTime(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, raw)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *SQLiteStore) GetPreference(ctx context.Context, ownerID string) (Preference, error) {
	if s == nil || s.db == nil {
		return Preference{}, errorf(ErrorCodeUnavailable, "talk store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return Preference{}, validationErr("owner_id is required")
	}
	var (
		pref         Preference
		wakeWordInt  int
		bargeInInt   int
		visionInt    int
		updatedAtRaw string
	)
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT owner_id, mode, tts_mode, voice, speed, language, wake_word_enabled, wake_phrase, barge_in_enabled, vision_enabled, realtime_adapter, updated_at
		FROM talk_preference
		WHERE owner_id = ?`, ownerID).Scan(
		&pref.OwnerID,
		&pref.Mode,
		&pref.TTSMode,
		&pref.Voice,
		&pref.Speed,
		&pref.Language,
		&wakeWordInt,
		&pref.WakePhrase,
		&bargeInInt,
		&visionInt,
		&pref.RealtimeAdapter,
		&updatedAtRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPreference(ownerID), nil
	}
	if err != nil {
		return Preference{}, storageErr("load talk preference", err)
	}
	parsedTime, parseErr := parseTime(updatedAtRaw)
	if parseErr != nil {
		return Preference{}, storageErr("parse talk preference updated_at", parseErr)
	}
	pref.WakeWordEnabled = wakeWordInt != 0
	pref.BargeInEnabled = bargeInInt != 0
	pref.VisionEnabled = visionInt != 0
	pref.UpdatedAt = parsedTime.UTC()
	return pref, nil
}

func (s *SQLiteStore) UpsertPreference(ctx context.Context, pref *Preference) (Preference, error) {
	if s == nil || s.db == nil {
		return Preference{}, errorf(ErrorCodeUnavailable, "talk store is unavailable")
	}
	if pref == nil {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "preference must not be nil")
	}
	copied := *pref
	if err := ValidatePreference(&copied); err != nil {
		return Preference{}, err
	}
	now := s.now().UTC()
	copied.UpdatedAt = now
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO talk_preference (
			owner_id, mode, tts_mode, voice, speed, language,
			wake_word_enabled, wake_phrase, barge_in_enabled, vision_enabled, realtime_adapter, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner_id) DO UPDATE SET
			mode = excluded.mode,
			tts_mode = excluded.tts_mode,
			voice = excluded.voice,
			speed = excluded.speed,
			language = excluded.language,
			wake_word_enabled = excluded.wake_word_enabled,
			wake_phrase = excluded.wake_phrase,
			barge_in_enabled = excluded.barge_in_enabled,
			vision_enabled = excluded.vision_enabled,
			realtime_adapter = excluded.realtime_adapter,
			updated_at = excluded.updated_at`,
		copied.OwnerID,
		copied.Mode,
		copied.TTSMode,
		copied.Voice,
		copied.Speed,
		copied.Language,
		boolToInt(copied.WakeWordEnabled),
		copied.WakePhrase,
		boolToInt(copied.BargeInEnabled),
		boolToInt(copied.VisionEnabled),
		copied.RealtimeAdapter,
		formatTime(now),
	)
	if err != nil {
		return Preference{}, storageErr("upsert talk preference", err)
	}
	return copied, nil
}
