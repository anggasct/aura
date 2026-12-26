package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	StateConnected   = "connected"
	StateSignIn      = "sign_in"
	StateChanged     = "changed"
	StateStopped     = "stopped"
	StateMissing     = "missing"
	StateUnavailable = "unavailable"

	maxErrorTextBytes       = 512
	testingModeMinWindow    = 6 * 24 * time.Hour
	testingModeMaxWindow    = 8 * 24 * time.Hour
	testingModeNewClientAge = 30 * 24 * time.Hour
)

type AppState struct {
	AppID               string     `json:"app_id"`
	State               string     `json:"state"`
	ReasonCode          string     `json:"reason_code,omitempty"`
	AccountSubject      string     `json:"account_subject,omitempty"`
	AccountLabel        string     `json:"account_label,omitempty"`
	AuthCreatedAt       *time.Time `json:"auth_created_at,omitempty"`
	SevenDayExpiryCount int        `json:"seven_day_expiry_count"`
	OwnerRevokedAt      *time.Time `json:"owner_revoked_at,omitempty"`
	GrantedScopes       []string   `json:"granted_scopes"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	NextRetryAt         *time.Time `json:"next_retry_at,omitempty"`
	LastErrorText       string     `json:"last_error_text,omitempty"`
	LastErrorAt         *time.Time `json:"last_error_at,omitempty"`
	Since               time.Time  `json:"since"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type AppConfig struct {
	AppID            string    `json:"app_id"`
	BaseURL          string    `json:"base_url"`
	PinnedEgressHost string    `json:"pinned_egress_host"`
	ProviderPreset   string    `json:"provider_preset"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, Errorf(ErrInvalidArgument, "database must not be nil")
	}
	return &Store{db: db}, nil
}

func validState(state string) bool {
	switch state {
	case StateConnected, StateSignIn, StateChanged, StateStopped, StateMissing, StateUnavailable:
		return true
	default:
		return false
	}
}

func truncateErrorText(text string) string {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) <= maxErrorTextBytes {
		return trimmed
	}
	return trimmed[:maxErrorTextBytes]
}

func formatNullableTime(t *time.Time) sql.NullString {
	if t == nil || t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: sqlite.FormatTime(t.UTC()), Valid: true}
}

func parseNullableTime(ns sql.NullString) (ts time.Time, present bool, err error) {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return time.Time{}, false, nil
	}
	parsed, err := sqlite.ParseTime(ns.String)
	if err != nil {
		return time.Time{}, false, err
	}
	return parsed, true, nil
}

func (s *Store) UpsertState(ctx context.Context, st *AppState) error {
	if s == nil || s.db == nil {
		return Errorf(ErrStorage, "apps store is unavailable")
	}
	if st == nil || strings.TrimSpace(st.AppID) == "" || !validState(st.State) {
		return Errorf(ErrInvalidArgument, "valid app_id and state are required")
	}
	now := st.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	since := st.Since.UTC()
	if since.IsZero() {
		since = now
	}
	scopes := st.GrantedScopes
	if scopes == nil {
		scopes = []string{}
	}
	scopesJSON, err := json.Marshal(scopes)
	if err != nil {
		return Errorf(ErrStorage, "marshal granted scopes: %v", err)
	}
	_, execErr := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO app_state (
	app_id, state, reason_code, account_subject, account_label,
	auth_created_at, seven_day_expiry_count, owner_revoked_at,
	granted_scopes_json, consecutive_failures, next_retry_at,
	last_error_text, last_error_at, since, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(app_id) DO UPDATE SET
	state = excluded.state,
	reason_code = excluded.reason_code,
	account_subject = excluded.account_subject,
	account_label = excluded.account_label,
	auth_created_at = excluded.auth_created_at,
	seven_day_expiry_count = excluded.seven_day_expiry_count,
	owner_revoked_at = excluded.owner_revoked_at,
	granted_scopes_json = excluded.granted_scopes_json,
	consecutive_failures = excluded.consecutive_failures,
	next_retry_at = excluded.next_retry_at,
	last_error_text = excluded.last_error_text,
	last_error_at = excluded.last_error_at,
	since = CASE WHEN app_state.state = excluded.state THEN app_state.since ELSE excluded.since END,
	updated_at = excluded.updated_at`,
		strings.TrimSpace(st.AppID),
		st.State,
		strings.TrimSpace(st.ReasonCode),
		strings.TrimSpace(st.AccountSubject),
		strings.TrimSpace(st.AccountLabel),
		formatNullableTime(st.AuthCreatedAt),
		max(0, st.SevenDayExpiryCount),
		formatNullableTime(st.OwnerRevokedAt),
		string(scopesJSON),
		max(0, st.ConsecutiveFailures),
		formatNullableTime(st.NextRetryAt),
		truncateErrorText(st.LastErrorText),
		formatNullableTime(st.LastErrorAt),
		sqlite.FormatTime(since),
		sqlite.FormatTime(now),
	)
	if execErr != nil {
		return fault.Wrap(ErrStorage, "upsert app state", sqlite.Classify(execErr))
	}
	return nil
}

func (s *Store) GetState(ctx context.Context, appID string) (AppState, bool, error) {
	if s == nil || s.db == nil {
		return AppState{}, false, Errorf(ErrStorage, "apps store is unavailable")
	}
	if strings.TrimSpace(appID) == "" {
		return AppState{}, false, Errorf(ErrInvalidArgument, "app_id is required")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT app_id, state, reason_code, account_subject, account_label,
	auth_created_at, seven_day_expiry_count, owner_revoked_at,
	granted_scopes_json, consecutive_failures, next_retry_at,
	last_error_text, last_error_at, since, updated_at
FROM app_state WHERE app_id = ?`, strings.TrimSpace(appID))
	st, err := scanAppState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AppState{}, false, nil
	}
	if err != nil {
		return AppState{}, false, fault.Wrap(ErrStorage, "get app state", sqlite.Classify(err))
	}
	return st, true, nil
}

func (s *Store) ListStates(ctx context.Context) ([]AppState, error) {
	if s == nil || s.db == nil {
		return nil, Errorf(ErrStorage, "apps store is unavailable")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT app_id, state, reason_code, account_subject, account_label,
	auth_created_at, seven_day_expiry_count, owner_revoked_at,
	granted_scopes_json, consecutive_failures, next_retry_at,
	last_error_text, last_error_at, since, updated_at
FROM app_state ORDER BY app_id ASC`)
	if err != nil {
		return nil, fault.Wrap(ErrStorage, "list app states", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	out := make([]AppState, 0)
	for rows.Next() {
		st, scanErr := scanAppState(rows)
		if scanErr != nil {
			return nil, fault.Wrap(ErrStorage, "scan app state", scanErr)
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrStorage, "iterate app states", sqlite.Classify(err))
	}
	return out, nil
}

func (s *Store) UpdateOAuthGrant(ctx context.Context, appID, subject, label string, grantedScopes []string, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	existing, found, err := s.GetState(ctx, appID)
	if err != nil {
		return err
	}
	next := AppState{
		AppID:               strings.TrimSpace(appID),
		State:               StateConnected,
		AccountSubject:      strings.TrimSpace(subject),
		AccountLabel:        strings.TrimSpace(label),
		AuthCreatedAt:       &now,
		GrantedScopes:       slices.Clone(grantedScopes),
		Since:               now,
		UpdatedAt:           now,
		ConsecutiveFailures: 0,
	}
	if found {
		next.SevenDayExpiryCount = existing.SevenDayExpiryCount
		next.OwnerRevokedAt = existing.OwnerRevokedAt
		if next.AccountSubject == "" {
			next.AccountSubject = existing.AccountSubject
		}
		if next.AccountLabel == "" {
			next.AccountLabel = existing.AccountLabel
		}
	}
	return s.UpsertState(ctx, &next)
}

func (s *Store) RecordRefreshInvalidGrant(ctx context.Context, appID string, now time.Time) (AppState, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	st, found, err := s.GetState(ctx, appID)
	if err != nil {
		return AppState{}, err
	}
	if !found {
		st = AppState{
			AppID:         strings.TrimSpace(appID),
			GrantedScopes: []string{},
			Since:         now,
		}
	}
	if st.AuthCreatedAt != nil && !st.AuthCreatedAt.IsZero() {
		ownerRevokedAfterAuth := st.OwnerRevokedAt != nil && !st.OwnerRevokedAt.Before(*st.AuthCreatedAt)
		age := now.Sub(*st.AuthCreatedAt)
		if !ownerRevokedAfterAuth && age >= testingModeMinWindow && age <= testingModeMaxWindow {
			st.SevenDayExpiryCount++
		}
	}
	st.State = StateSignIn
	st.ReasonCode = "invalid_grant"
	st.UpdatedAt = now
	if st.Since.IsZero() {
		st.Since = now
	}
	if err := s.UpsertState(ctx, &st); err != nil {
		return AppState{}, err
	}
	return st, nil
}

func IsGoogleTestModeSuspected(st *AppState, clientSecretCreatedAt *time.Time, now time.Time) bool {
	if st == nil {
		return false
	}
	if st.SevenDayExpiryCount >= 2 {
		return true
	}
	if st.SevenDayExpiryCount == 1 && clientSecretCreatedAt != nil && !clientSecretCreatedAt.IsZero() {
		if now.IsZero() {
			now = time.Now().UTC()
		}
		return now.Sub(*clientSecretCreatedAt) < testingModeNewClientAge
	}
	return false
}

func (s *Store) DeleteState(ctx context.Context, appID string) error {
	if s == nil || s.db == nil {
		return Errorf(ErrStorage, "apps store is unavailable")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM app_state WHERE app_id = ?`, strings.TrimSpace(appID)); err != nil {
		return fault.Wrap(ErrStorage, "delete app state", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) UpsertConfig(ctx context.Context, cfg *AppConfig) error {
	if s == nil || s.db == nil {
		return Errorf(ErrStorage, "apps store is unavailable")
	}
	if cfg == nil || strings.TrimSpace(cfg.AppID) == "" {
		return Errorf(ErrInvalidArgument, "app_id is required")
	}
	now := cfg.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO app_config (app_id, base_url, pinned_egress_host, provider_preset, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(app_id) DO UPDATE SET
	base_url = excluded.base_url,
	pinned_egress_host = excluded.pinned_egress_host,
	provider_preset = excluded.provider_preset,
	updated_at = excluded.updated_at`,
		strings.TrimSpace(cfg.AppID),
		strings.TrimSpace(cfg.BaseURL),
		strings.ToLower(strings.TrimSpace(cfg.PinnedEgressHost)),
		strings.TrimSpace(cfg.ProviderPreset),
		sqlite.FormatTime(now),
	)
	if err != nil {
		return fault.Wrap(ErrStorage, "upsert app config", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) GetConfig(ctx context.Context, appID string) (AppConfig, bool, error) {
	if s == nil || s.db == nil {
		return AppConfig{}, false, Errorf(ErrStorage, "apps store is unavailable")
	}
	var cfg AppConfig
	var updatedRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT app_id, base_url, pinned_egress_host, provider_preset, updated_at
FROM app_config WHERE app_id = ?`, strings.TrimSpace(appID)).
		Scan(&cfg.AppID, &cfg.BaseURL, &cfg.PinnedEgressHost, &cfg.ProviderPreset, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return AppConfig{}, false, nil
	}
	if err != nil {
		return AppConfig{}, false, fault.Wrap(ErrStorage, "get app config", sqlite.Classify(err))
	}
	parsed, pErr := sqlite.ParseTime(updatedRaw)
	if pErr != nil {
		return AppConfig{}, false, fmt.Errorf("parse app_config updated_at: %w", pErr)
	}
	cfg.UpdatedAt = parsed
	return cfg, true, nil
}

func (s *Store) DeleteConfig(ctx context.Context, appID string) error {
	if s == nil || s.db == nil {
		return Errorf(ErrStorage, "apps store is unavailable")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM app_config WHERE app_id = ?`, strings.TrimSpace(appID)); err != nil {
		return fault.Wrap(ErrStorage, "delete app config", sqlite.Classify(err))
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanAppState(row rowScanner) (AppState, error) {
	var st AppState
	var authCreated, ownerRevoked, nextRetry, lastErrAt sql.NullString
	var scopesJSON, sinceRaw, updatedRaw string
	if err := row.Scan(
		&st.AppID, &st.State, &st.ReasonCode, &st.AccountSubject, &st.AccountLabel,
		&authCreated, &st.SevenDayExpiryCount, &ownerRevoked,
		&scopesJSON, &st.ConsecutiveFailures, &nextRetry,
		&st.LastErrorText, &lastErrAt, &sinceRaw, &updatedRaw,
	); err != nil {
		return AppState{}, err
	}
	if ts, ok, err := parseNullableTime(authCreated); err != nil {
		return AppState{}, err
	} else if ok {
		st.AuthCreatedAt = &ts
	}
	if ts, ok, err := parseNullableTime(ownerRevoked); err != nil {
		return AppState{}, err
	} else if ok {
		st.OwnerRevokedAt = &ts
	}
	if ts, ok, err := parseNullableTime(nextRetry); err != nil {
		return AppState{}, err
	} else if ok {
		st.NextRetryAt = &ts
	}
	if ts, ok, err := parseNullableTime(lastErrAt); err != nil {
		return AppState{}, err
	} else if ok {
		st.LastErrorAt = &ts
	}
	var err error
	if st.Since, err = sqlite.ParseTime(sinceRaw); err != nil {
		return AppState{}, err
	}
	if st.UpdatedAt, err = sqlite.ParseTime(updatedRaw); err != nil {
		return AppState{}, err
	}
	if err := json.Unmarshal([]byte(scopesJSON), &st.GrantedScopes); err != nil {
		return AppState{}, err
	}
	if st.GrantedScopes == nil {
		st.GrantedScopes = []string{}
	}
	return st, nil
}
