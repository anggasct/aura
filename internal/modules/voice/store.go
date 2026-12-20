package voice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	ScopeGlobal          = "global"
	ScopeChannelTelegram = "channel:telegram"
	ScopeChannelDiscord  = "channel:discord"
	ScopeSessionPrefix   = "session:"

	maxScopeBytes    = 256
	maxTTSVoiceBytes = 64
	maxLangBytes     = 16
)

type Preference struct {
	Scope       string
	ReplyMode   string
	TTSVoice    string
	STTLanguage string
	UpdatedAt   time.Time
}

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "voice store db must not be nil")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func ValidateScope(scope string) error {
	trimmed := strings.TrimSpace(scope)
	if trimmed == "" || len(trimmed) > maxScopeBytes {
		return errorf(ErrorCodeInvalidArgument, "invalid voice preference scope")
	}
	switch trimmed {
	case ScopeGlobal, ScopeChannelTelegram, ScopeChannelDiscord:
		return nil
	default:
		if strings.HasPrefix(trimmed, ScopeSessionPrefix) && strings.TrimSpace(strings.TrimPrefix(trimmed, ScopeSessionPrefix)) != "" {
			return nil
		}
		return errorf(ErrorCodeInvalidArgument, "unsupported voice preference scope %q", scope)
	}
}

func ValidateReplyMode(mode string) error {
	switch mode {
	case "off", "inbound_voice", "always":
		return nil
	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported reply_mode %q", mode)
	}
}

func (s *SQLiteStore) Get(ctx context.Context, scope string) (Preference, bool, error) {
	if s == nil || s.db == nil {
		return Preference{}, false, errorf(ErrorCodeStorage, "voice store is not initialized")
	}
	if err := ValidateScope(scope); err != nil {
		return Preference{}, false, err
	}
	var pref Preference
	var updatedRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT scope, reply_mode, tts_voice, stt_language, updated_at FROM voice_preference WHERE scope = ?`,
		scope,
	).Scan(&pref.Scope, &pref.ReplyMode, &pref.TTSVoice, &pref.STTLanguage, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return Preference{}, false, nil
	}
	if err != nil {
		return Preference{}, false, wrapf(ErrorCodeStorage, err, "query voice preference")
	}
	if parsed, parseErr := sqlite.ParseTime(updatedRaw); parseErr == nil {
		pref.UpdatedAt = parsed
	}
	return pref, true, nil
}

func (s *SQLiteStore) Upsert(ctx context.Context, pref *Preference) (Preference, error) {
	if s == nil || s.db == nil {
		return Preference{}, errorf(ErrorCodeStorage, "voice store is not initialized")
	}
	if pref == nil {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "voice preference must not be nil")
	}
	scope := strings.TrimSpace(pref.Scope)
	if err := ValidateScope(scope); err != nil {
		return Preference{}, err
	}
	mode := strings.TrimSpace(pref.ReplyMode)
	if err := ValidateReplyMode(mode); err != nil {
		return Preference{}, err
	}
	ttsVoice := strings.TrimSpace(pref.TTSVoice)
	if len(ttsVoice) > maxTTSVoiceBytes {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "tts_voice exceeds %d bytes", maxTTSVoiceBytes)
	}
	sttLang := strings.TrimSpace(pref.STTLanguage)
	if len(sttLang) > maxLangBytes {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "stt_language exceeds %d bytes", maxLangBytes)
	}
	updatedAt := s.now().UTC()
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO voice_preference (scope, reply_mode, tts_voice, stt_language, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(scope) DO UPDATE SET
		   reply_mode = excluded.reply_mode,
		   tts_voice = excluded.tts_voice,
		   stt_language = excluded.stt_language,
		   updated_at = excluded.updated_at`,
		scope, mode, ttsVoice, sttLang, sqlite.FormatTime(updatedAt),
	); err != nil {
		return Preference{}, wrapf(ErrorCodeStorage, err, "upsert voice preference")
	}
	return Preference{
		Scope:       scope,
		ReplyMode:   mode,
		TTSVoice:    ttsVoice,
		STTLanguage: sttLang,
		UpdatedAt:   updatedAt,
	}, nil
}

func (s *SQLiteStore) List(ctx context.Context) ([]Preference, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeStorage, "voice store is not initialized")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT scope, reply_mode, tts_voice, stt_language, updated_at FROM voice_preference ORDER BY scope ASC`,
	)
	if err != nil {
		return nil, wrapf(ErrorCodeStorage, err, "list voice preferences")
	}
	defer func() { _ = rows.Close() }()
	var out []Preference
	for rows.Next() {
		var p Preference
		var updatedRaw string
		if err := rows.Scan(&p.Scope, &p.ReplyMode, &p.TTSVoice, &p.STTLanguage, &updatedRaw); err != nil {
			return nil, wrapf(ErrorCodeStorage, err, "scan voice preference")
		}
		if parsed, parseErr := sqlite.ParseTime(updatedRaw); parseErr == nil {
			p.UpdatedAt = parsed
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapf(ErrorCodeStorage, err, "iterate voice preferences")
	}
	return out, nil
}

func (s *SQLiteStore) DeleteSessionScope(ctx context.Context, sessionID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeStorage, "voice store requires a database")
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM voice_preference WHERE scope = ?`, ScopeSessionPrefix+strings.TrimSpace(sessionID))
	if err != nil {
		return wrapf(ErrorCodeStorage, err, "delete session voice preference")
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
		return errorf(ErrorCodeStorage, "voice session eraser is not initialized")
	}
	if state == nil {
		return errorf(ErrorCodeInvalidArgument, "voice session eraser requires erasure state")
	}
	scope := state.Scope()
	if !scope.Apply {
		return nil
	}
	normal, err := e.sessions.SessionIDs(ctx, scope.PrincipalID, false)
	if err != nil {
		return fmt.Errorf("voice: list principal sessions: %w", err)
	}
	runs, err := e.sessions.SessionIDs(ctx, scope.PrincipalID, true)
	if err != nil {
		return fmt.Errorf("voice: list principal run sessions: %w", err)
	}
	store, err := NewSQLiteStore(e.db, nil)
	if err != nil {
		return err
	}
	for _, id := range append(normal, runs...) {
		if err := store.DeleteSessionScope(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
