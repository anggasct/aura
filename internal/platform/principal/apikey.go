package principal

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

const apiKeyDigestLength = 64

type APIKey struct {
	ID                   string
	KeySHA256            string
	PersonaID            string
	Class                string
	Label                string
	Scopes               []string
	MaxRequestsPerMinute int
	DailyBudgetMicros    int64
	CreatedAt            time.Time
	ExpiresAt            time.Time
	RevokedAt            time.Time
}

func (k *APIKey) Active() bool {
	return k != nil && k.RevokedAt.IsZero()
}

func (k *APIKey) ExpiredAt(now time.Time) bool {
	return k != nil && !k.ExpiresAt.IsZero() && !now.Before(k.ExpiresAt)
}

func (k *APIKey) ActiveAt(now time.Time) bool {
	return k != nil && k.Active() && !k.ExpiredAt(now)
}

func (k *APIKey) HasScope(scope string) bool {
	return k != nil && slices.Contains(k.Scopes, scope)
}

type APIKeyStore interface {
	Create(ctx context.Context, key *APIKey) error
	GetByID(ctx context.Context, id string) (APIKey, error)
	List(ctx context.Context) ([]APIKey, error)
	Revoke(ctx context.Context, id string, at time.Time) (bool, error)
}

type sqliteAPIKeyStore struct {
	db *sql.DB
}

func NewAPIKeyStore(db *sql.DB) APIKeyStore {
	return &sqliteAPIKeyStore{db: db}
}

const channelKeyColumns = `id, key_sha256, persona_id, class, label, scopes_json, max_requests_per_minute, daily_budget_micros, created_at, COALESCE(revoked_at, ''), expires_at`

func (s *sqliteAPIKeyStore) Create(ctx context.Context, key *APIKey) error {
	if key == nil {
		return errNilArgument("api key")
	}
	if len(key.ID) != HTTPKeyIDLength || len(key.KeySHA256) != apiKeyDigestLength {
		return fault.New(ErrorCodeAPIKeyInvalid, "api key id and digest have the wrong length")
	}
	if strings.TrimSpace(key.PersonaID) == "" || strings.TrimSpace(key.Label) == "" {
		return fault.New(ErrorCodeAPIKeyInvalid, "api key needs a persona and a label")
	}
	if key.CreatedAt.IsZero() {
		return fault.New(ErrorCodeAPIKeyInvalid, "api key needs a creation time")
	}
	if !key.ExpiresAt.IsZero() && !key.ExpiresAt.After(key.CreatedAt) {
		return fault.New(ErrorCodeAPIKeyInvalid, "api key expires_at must be after created_at")
	}
	if key.MaxRequestsPerMinute < 0 {
		return fault.New(ErrorCodeAPIKeyInvalid, "api key max_requests_per_minute must not be negative")
	}
	if key.DailyBudgetMicros < 0 {
		return fault.New(ErrorCodeAPIKeyInvalid, "api key daily_budget_micros must not be negative")
	}
	scopes := key.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	for _, sc := range scopes {
		if strings.TrimSpace(sc) == "" {
			return fault.New(ErrorCodeAPIKeyInvalid, "api key scope must not be blank")
		}
	}
	scopesJSON, err := json.Marshal(scopes)
	if err != nil {
		return fault.Wrap(ErrorCodeAPIKeyInvalid, "marshal api key scopes", err)
	}
	expiresRaw := ""
	if !key.ExpiresAt.IsZero() {
		expiresRaw = sqlite.FormatTime(key.ExpiresAt.UTC())
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO api_key (id, key_sha256, persona_id, class, label, scopes_json, max_requests_per_minute, daily_budget_micros, created_at, revoked_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
		key.ID, key.KeySHA256, key.PersonaID, key.Class, key.Label, string(scopesJSON), key.MaxRequestsPerMinute, key.DailyBudgetMicros, sqlite.FormatTime(key.CreatedAt), expiresRaw)
	if err != nil {
		switch {
		case isConstraintUnique(err):
			return fault.Wrap(ErrorCodeAPIKeyConflict, "api key id or digest already exists", err)
		case isConstraintCheck(err):
			return fault.Wrap(ErrorCodeAPIKeyInvalid, "api key violates a storage constraint", err)
		}
		return classify(fmt.Errorf("create api key: %w", err))
	}
	return nil
}

func (s *sqliteAPIKeyStore) GetByID(ctx context.Context, id string) (APIKey, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+channelKeyColumns+` FROM api_key WHERE id = ?`, id)
	key, err := scanAPIKey(row)
	if errors.Is(err, sql.ErrNoRows) {
		return APIKey{}, fault.New(ErrorCodeAPIKeyNotFound, "api key does not exist")
	}
	if err != nil {
		return APIKey{}, classify(fmt.Errorf("read api key: %w", err))
	}
	return key, nil
}

func (s *sqliteAPIKeyStore) List(ctx context.Context) ([]APIKey, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT `+channelKeyColumns+` FROM api_key ORDER BY created_at, id`)
	if err != nil {
		return nil, classify(fmt.Errorf("list api keys: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var keys []APIKey
	for rows.Next() {
		key, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("list api keys: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("list api keys: %w", err))
	}
	return keys, nil
}

func (s *sqliteAPIKeyStore) Revoke(ctx context.Context, id string, at time.Time) (bool, error) {
	q := sqlite.Conn(ctx, s.db)
	result, err := q.ExecContext(ctx, `UPDATE api_key SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, sqlite.FormatTime(at), id)
	if err != nil {
		return false, classify(fmt.Errorf("revoke api key: %w", err))
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, classify(fmt.Errorf("revoke api key: %w", err))
	}
	if changed == 1 {
		return true, nil
	}
	if !rowExists(ctx, q, `SELECT 1 FROM api_key WHERE id = ?`, id) {
		return false, fault.New(ErrorCodeAPIKeyNotFound, "api key does not exist")
	}
	return false, nil
}

func scanAPIKey(row rowScanner) (APIKey, error) {
	var key APIKey
	var scopesRaw, created, revoked, expires string
	if err := row.Scan(&key.ID, &key.KeySHA256, &key.PersonaID, &key.Class, &key.Label, &scopesRaw, &key.MaxRequestsPerMinute, &key.DailyBudgetMicros, &created, &revoked, &expires); err != nil {
		return APIKey{}, err
	}
	if err := json.Unmarshal([]byte(scopesRaw), &key.Scopes); err != nil {
		return APIKey{}, fmt.Errorf("parse api key scopes: %w", err)
	}
	var err error
	if key.CreatedAt, err = sqlite.ParseTime(created); err != nil {
		return APIKey{}, fmt.Errorf("parse api key creation time: %w", err)
	}
	if revoked != "" {
		if key.RevokedAt, err = sqlite.ParseTime(revoked); err != nil {
			return APIKey{}, fmt.Errorf("parse api key revocation time: %w", err)
		}
	}
	if expires != "" {
		if key.ExpiresAt, err = sqlite.ParseTime(expires); err != nil {
			return APIKey{}, fmt.Errorf("parse api key expiration time: %w", err)
		}
	}
	return key, nil
}
