package configcontrol

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	MeshScopeGlobal          = "global"
	MeshScopeNodeLocal       = "node_local"
	DraftMasterKeySecretName = "server_draft_master_key"
	DraftMasterKeySize       = 32
	BotBlockPepperSecretName = "bot_block_pepper"
	BotBlockPepperSize       = 32
)

type SecretUsage struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

type SecretMeta struct {
	Name        string        `json:"name"`
	Configured  bool          `json:"configured"`
	Fingerprint string        `json:"fingerprint"`
	KeyVersion  int           `json:"key_version"`
	MeshScope   string        `json:"mesh_scope"`
	UpdatedAt   time.Time     `json:"updated_at"`
	UpdatedBy   string        `json:"updated_by"`
	LastUsedDay string        `json:"last_used_day,omitempty"`
	UsedBy      []SecretUsage `json:"used_by,omitempty"`
}

type SecretStore struct {
	db          *sql.DB
	mu          sync.RWMutex
	cacheMu     sync.Mutex
	lastUsedMu  sync.Mutex
	lastUsedDay map[string]string
	kek         []byte
	vault       *secret.Vault
	clock       func() time.Time
}

type SecretStoreOptions struct {
	KEK   []byte
	Vault *secret.Vault
	Clock func() time.Time
}

func NewSecretStore(db *sql.DB, opts SecretStoreOptions) (*SecretStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "database handle is required")
	}
	if len(opts.KEK) != secret.VaultKeySize {
		return nil, errorf(ErrorCodeInvalidArgument, "KEK must be %d bytes", secret.VaultKeySize)
	}
	kekCopy := make([]byte, len(opts.KEK))
	copy(kekCopy, opts.KEK)
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &SecretStore{
		db:          db,
		lastUsedDay: make(map[string]string),
		kek:         kekCopy,
		vault:       opts.Vault,
		clock:       clock,
	}, nil
}

func (s *SecretStore) Put(ctx context.Context, name, value, meshScope, actor string) (SecretMeta, error) {
	var meta SecretMeta
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		var txErr error
		meta, txErr = s.PutTx(txCtx, name, value, meshScope, actor)
		return txErr
	})
	if err != nil {
		return SecretMeta{}, err
	}
	return meta, nil
}

func (s *SecretStore) PutTx(txCtx context.Context, name, value, meshScope, actor string) (SecretMeta, error) {
	if s == nil || s.db == nil {
		return SecretMeta{}, errorf(ErrorCodeUnavailable, "secret store is unavailable")
	}
	if !secret.ValidVaultName(name) {
		return SecretMeta{}, errorf(ErrorCodeInvalidArgument, "invalid vault secret name")
	}
	if strings.TrimSpace(value) == "" {
		return SecretMeta{}, errorf(ErrorCodeInvalidArgument, "secret value must not be empty")
	}
	if meshScope == "" {
		meshScope = MeshScopeGlobal
	}
	if meshScope != MeshScopeGlobal && meshScope != MeshScopeNodeLocal {
		return SecretMeta{}, errorf(ErrorCodeInvalidArgument, "mesh_scope must be global or node_local")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "owner"
	}
	if !dbsqlite.InTx(txCtx, s.db) {
		var meta SecretMeta
		err := dbsqlite.RunInTx(txCtx, s.db, func(innerCtx context.Context) error {
			var txErr error
			meta, txErr = s.PutTx(innerCtx, name, value, meshScope, actor)
			return txErr
		})
		return meta, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.putTxLocked(txCtx, name, value, meshScope, actor)
}

func (s *SecretStore) putTxLocked(txCtx context.Context, name, value, meshScope, actor string) (SecretMeta, error) {
	conn := dbsqlite.Conn(txCtx, s.db)
	keyVersion := 1
	var existingVersion int
	scanErr := conn.QueryRowContext(txCtx, `SELECT key_version FROM secret_vault WHERE name = ?`, name).Scan(&existingVersion)
	if scanErr == nil && existingVersion >= 1 {
		keyVersion = existingVersion
	} else if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		return SecretMeta{}, wrapError(ErrorCodeUnavailable, "query secret_vault", scanErr)
	}

	env, encErr := secret.EnvelopeEncrypt(s.kek, name, keyVersion, []byte(value))
	if encErr != nil {
		return SecretMeta{}, encErr
	}
	now := s.clock().UTC()
	if _, execErr := conn.ExecContext(txCtx, `
		INSERT INTO secret_vault (name, wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint, mesh_scope, updated_at, updated_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			wrapped_dek = excluded.wrapped_dek,
			dek_nonce = excluded.dek_nonce,
			ciphertext = excluded.ciphertext,
			value_nonce = excluded.value_nonce,
			key_version = excluded.key_version,
			fingerprint = excluded.fingerprint,
			mesh_scope = excluded.mesh_scope,
			updated_at = excluded.updated_at,
			updated_by = excluded.updated_by`,
		name, env.WrappedDEK, env.DEKNonce, env.Ciphertext, env.ValueNonce, env.KeyVersion, env.Fingerprint, meshScope, formatUTCNano(now), actor,
	); execErr != nil {
		return SecretMeta{}, wrapError(ErrorCodeUnavailable, "write secret_vault", execErr)
	}
	readCtx := dbsqlite.WithoutTx(context.WithoutCancel(txCtx))
	dbsqlite.AfterCommit(txCtx, s.db, func() {
		s.refreshCacheKey(readCtx, name)
	})
	return SecretMeta{
		Name:        name,
		Configured:  true,
		Fingerprint: env.Fingerprint,
		KeyVersion:  env.KeyVersion,
		MeshScope:   meshScope,
		UpdatedAt:   now,
		UpdatedBy:   actor,
	}, nil
}

func (s *SecretStore) refreshCacheKey(ctx context.Context, name string) {
	if s == nil || s.vault == nil {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	val, err := s.getRaw(ctx, name)
	if err == nil {
		s.vault.Set("vault:"+name, val)
		return
	}
	if fault.HasCode(err, ErrorCodeSecretNotFound) {
		s.vault.Delete("vault:" + name)
	}
}

func (s *SecretStore) getRaw(ctx context.Context, name string) (string, error) {
	if !secret.ValidVaultName(name) {
		return "", errorf(ErrorCodeInvalidArgument, "invalid vault secret name")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var env secret.Envelope
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint
		FROM secret_vault
		WHERE name = ?`, name,
	).Scan(&env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errorf(ErrorCodeSecretNotFound, "vault secret %q not found", name)
	}
	if err != nil {
		return "", wrapError(ErrorCodeUnavailable, "read secret_vault", err)
	}
	plain, err := secret.EnvelopeDecrypt(s.kek, name, &env)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *SecretStore) touchLastUsedDay(ctx context.Context, name string) {
	if s == nil || s.db == nil || name == "" {
		return
	}
	today := s.clock().UTC().Format("2006-01-02")
	s.lastUsedMu.Lock()
	if s.lastUsedDay[name] == today {
		s.lastUsedMu.Unlock()
		return
	}
	s.lastUsedMu.Unlock()

	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE secret_vault
		SET last_used_day = ?
		WHERE name = ? AND last_used_day <> ?`,
		today, name, today,
	); err != nil {
		return
	}
	mark := func() {
		s.lastUsedMu.Lock()
		if s.lastUsedDay == nil {
			s.lastUsedDay = make(map[string]string)
		}
		s.lastUsedDay[name] = today
		s.lastUsedMu.Unlock()
	}
	if dbsqlite.InTx(ctx, s.db) {
		dbsqlite.AfterCommit(ctx, s.db, mark)
	} else {
		mark()
	}
}

func (s *SecretStore) Get(ctx context.Context, name string) (string, error) {
	val, err := s.getRaw(ctx, name)
	if err != nil {
		return "", err
	}
	s.touchLastUsedDay(ctx, name)
	return val, nil
}

func (s *SecretStore) GetWithoutTouch(ctx context.Context, name string) (string, error) {
	return s.getRaw(ctx, name)
}

func (s *SecretStore) List(ctx context.Context) ([]SecretMeta, error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT name, fingerprint, key_version, mesh_scope, updated_at, updated_by, last_used_day
		FROM secret_vault
		ORDER BY name ASC`)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "list secret_vault", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]SecretMeta, 0)
	for rows.Next() {
		var m SecretMeta
		var updatedRaw string
		if err := rows.Scan(&m.Name, &m.Fingerprint, &m.KeyVersion, &m.MeshScope, &updatedRaw, &m.UpdatedBy, &m.LastUsedDay); err != nil {
			return nil, wrapError(ErrorCodeUnavailable, "scan secret_vault", err)
		}
		m.Configured = true
		if parsed, parseErr := time.Parse(utcNanoLayout, updatedRaw); parseErr == nil {
			m.UpdatedAt = parsed
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "iterate secret_vault", err)
	}
	return out, nil
}

func (s *SecretStore) Delete(ctx context.Context, name string) error {
	if !secret.ValidVaultName(name) {
		return errorf(ErrorCodeInvalidArgument, "invalid vault secret name")
	}
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM secret_vault WHERE name = ?`, name)
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "delete secret_vault", err)
	}
	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return errorf(ErrorCodeSecretNotFound, "vault secret %q not found", name)
	}
	readCtx := dbsqlite.WithoutTx(context.WithoutCancel(ctx))
	dbsqlite.AfterCommit(ctx, s.db, func() {
		s.lastUsedMu.Lock()
		delete(s.lastUsedDay, name)
		s.lastUsedMu.Unlock()
		s.refreshCacheKey(readCtx, name)
	})
	return nil
}

func (s *SecretStore) SyncVault(ctx context.Context, target *secret.Vault) error {
	if target == nil {
		target = s.vault
	}
	if target == nil {
		return nil
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT name, wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint
		FROM secret_vault
		ORDER BY name ASC`)
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "load secret_vault for redaction", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var name string
		var env secret.Envelope
		if err := rows.Scan(&name, &env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint); err != nil {
			return wrapError(ErrorCodeUnavailable, "scan secret_vault", err)
		}
		plain, decErr := secret.EnvelopeDecrypt(s.kek, name, &env)
		if decErr != nil {
			return decErr
		}
		target.Set("vault:"+name, string(plain))
	}
	return rows.Err()
}

func (s *SecretStore) RotateKEK(ctx context.Context, newKEK []byte, actor string) (int, error) {
	if len(newKEK) != secret.VaultKeySize {
		return 0, errorf(ErrorCodeInvalidArgument, "new KEK must be %d bytes", secret.VaultKeySize)
	}
	if strings.TrimSpace(actor) == "" {
		actor = "host"
	}
	newKEKCopy := append([]byte(nil), newKEK...)
	rotated := 0
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		s.mu.Lock()
		unlockNow := true
		defer func() {
			if unlockNow {
				s.mu.Unlock()
			}
		}()
		dbsqlite.OnTxComplete(txCtx, func() {
			s.kek = newKEKCopy
			s.mu.Unlock()
		}, func() {
			s.mu.Unlock()
		})
		unlockNow = false

		oldKEK := append([]byte(nil), s.kek...)
		conn := dbsqlite.Conn(txCtx, s.db)
		type rowItem struct {
			name string
			env  secret.Envelope
		}
		var items []rowItem
		if err := func() error {
			rows, err := conn.QueryContext(txCtx, `
				SELECT name, wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint
				FROM secret_vault
				ORDER BY name ASC`)
			if err != nil {
				return wrapError(ErrorCodeUnavailable, "list secrets for rotation", err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var it rowItem
				if scanErr := rows.Scan(&it.name, &it.env.WrappedDEK, &it.env.DEKNonce, &it.env.Ciphertext, &it.env.ValueNonce, &it.env.KeyVersion, &it.env.Fingerprint); scanErr != nil {
					return wrapError(ErrorCodeUnavailable, "scan secret for rotation", scanErr)
				}
				items = append(items, it)
			}
			if iterErr := rows.Err(); iterErr != nil {
				return wrapError(ErrorCodeUnavailable, "iterate secret rows", iterErr)
			}
			return nil
		}(); err != nil {
			return err
		}

		now := formatUTCNano(s.clock().UTC())
		for i := range items {
			it := &items[i]
			plain, decErr := secret.EnvelopeDecrypt(oldKEK, it.name, &it.env)
			if decErr != nil {
				return decErr
			}
			nextVersion := it.env.KeyVersion + 1
			nextEnv, encErr := secret.EnvelopeEncrypt(newKEKCopy, it.name, nextVersion, plain)
			if encErr != nil {
				return encErr
			}
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE secret_vault
				SET wrapped_dek = ?, dek_nonce = ?, ciphertext = ?, value_nonce = ?, key_version = ?, fingerprint = ?, updated_at = ?, updated_by = ?
				WHERE name = ?`,
				nextEnv.WrappedDEK, nextEnv.DEKNonce, nextEnv.Ciphertext, nextEnv.ValueNonce, nextEnv.KeyVersion, nextEnv.Fingerprint, now, actor, it.name,
			); execErr != nil {
				return wrapError(ErrorCodeUnavailable, "update rotated secret", execErr)
			}
			rotated++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return rotated, nil
}

func (s *SecretStore) GetOrCreateBotBlockPepper(ctx context.Context) ([]byte, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "secret store is unavailable")
	}
	var pepper []byte
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		s.mu.RLock()
		defer s.mu.RUnlock()

		var env secret.Envelope
		scanErr := dbsqlite.Conn(txCtx, s.db).QueryRowContext(txCtx, `
			SELECT wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint
			FROM secret_vault
			WHERE name = ?`, BotBlockPepperSecretName,
		).Scan(&env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint)
		if scanErr == nil {
			plain, decErr := secret.EnvelopeDecrypt(s.kek, BotBlockPepperSecretName, &env)
			if decErr != nil {
				return decErr
			}
			raw, b64Err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(plain)))
			if b64Err != nil || len(raw) != BotBlockPepperSize {
				return errorf(ErrorCodeUnavailable, "corrupt bot block pepper in secret vault")
			}
			pepper = raw
			return nil
		}
		if !errors.Is(scanErr, sql.ErrNoRows) {
			return wrapError(ErrorCodeUnavailable, "read bot block pepper", scanErr)
		}

		raw := make([]byte, BotBlockPepperSize)
		if _, randErr := rand.Read(raw); randErr != nil {
			return fmt.Errorf("generate bot block pepper: %w", randErr)
		}
		encoded := base64.StdEncoding.EncodeToString(raw)
		if _, putErr := s.putTxLocked(txCtx, BotBlockPepperSecretName, encoded, MeshScopeGlobal, "system"); putErr != nil {
			return putErr
		}
		pepper = raw
		return nil
	})
	if err != nil {
		return nil, err
	}
	return pepper, nil
}

func (s *SecretStore) GetOrCreateDraftMasterKey(ctx context.Context) (rawKey []byte, keyVersion int, err error) {
	if s == nil || s.db == nil {
		return nil, 0, errorf(ErrorCodeUnavailable, "secret store is unavailable")
	}
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		s.mu.RLock()
		defer s.mu.RUnlock()

		var env secret.Envelope
		scanErr := dbsqlite.Conn(txCtx, s.db).QueryRowContext(txCtx, `
			SELECT wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint
			FROM secret_vault
			WHERE name = ?`, DraftMasterKeySecretName,
		).Scan(&env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint)
		if scanErr == nil {
			plain, decErr := secret.EnvelopeDecrypt(s.kek, DraftMasterKeySecretName, &env)
			if decErr != nil {
				return decErr
			}
			raw, b64Err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(plain)))
			if b64Err != nil || len(raw) != DraftMasterKeySize {
				return errorf(ErrorCodeUnavailable, "corrupt draft master key in secret vault")
			}
			rawKey = raw
			keyVersion = env.KeyVersion
			return nil
		}
		if !errors.Is(scanErr, sql.ErrNoRows) {
			return wrapError(ErrorCodeUnavailable, "read draft master key", scanErr)
		}

		raw := make([]byte, DraftMasterKeySize)
		if _, randErr := rand.Read(raw); randErr != nil {
			return fmt.Errorf("generate draft master key: %w", randErr)
		}
		encoded := base64.StdEncoding.EncodeToString(raw)
		meta, putErr := s.putTxLocked(txCtx, DraftMasterKeySecretName, encoded, MeshScopeNodeLocal, "system")
		if putErr != nil {
			return putErr
		}
		rawKey = raw
		keyVersion = meta.KeyVersion
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return rawKey, keyVersion, nil
}

func (s *SecretStore) RotateDraftMasterKey(ctx context.Context, actor string) (rawKey []byte, keyVersion int, err error) {
	if s == nil || s.db == nil {
		return nil, 0, errorf(ErrorCodeUnavailable, "secret store is unavailable")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "owner"
	}
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		s.mu.RLock()
		defer s.mu.RUnlock()

		conn := dbsqlite.Conn(txCtx, s.db)
		nextVersion := 1
		var existingVersion int
		scanErr := conn.QueryRowContext(txCtx, `SELECT key_version FROM secret_vault WHERE name = ?`, DraftMasterKeySecretName).Scan(&existingVersion)
		if scanErr == nil && existingVersion >= 1 {
			nextVersion = existingVersion + 1
		} else if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
			return wrapError(ErrorCodeUnavailable, "query draft master key version", scanErr)
		}

		raw := make([]byte, DraftMasterKeySize)
		if _, randErr := rand.Read(raw); randErr != nil {
			return fmt.Errorf("generate rotated draft master key: %w", randErr)
		}
		encoded := base64.StdEncoding.EncodeToString(raw)
		env, encErr := secret.EnvelopeEncrypt(s.kek, DraftMasterKeySecretName, nextVersion, []byte(encoded))
		if encErr != nil {
			return encErr
		}
		now := s.clock().UTC()
		if _, execErr := conn.ExecContext(txCtx, `
			INSERT INTO secret_vault (name, wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint, mesh_scope, updated_at, updated_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET
				wrapped_dek = excluded.wrapped_dek,
				dek_nonce = excluded.dek_nonce,
				ciphertext = excluded.ciphertext,
				value_nonce = excluded.value_nonce,
				key_version = excluded.key_version,
				fingerprint = excluded.fingerprint,
				mesh_scope = excluded.mesh_scope,
				updated_at = excluded.updated_at,
				updated_by = excluded.updated_by`,
			DraftMasterKeySecretName, env.WrappedDEK, env.DEKNonce, env.Ciphertext, env.ValueNonce, env.KeyVersion, env.Fingerprint, MeshScopeNodeLocal, formatUTCNano(now), actor,
		); execErr != nil {
			return wrapError(ErrorCodeUnavailable, "rotate draft master key", execErr)
		}
		readCtx := dbsqlite.WithoutTx(context.WithoutCancel(txCtx))
		dbsqlite.AfterCommit(txCtx, s.db, func() {
			s.refreshCacheKey(readCtx, DraftMasterKeySecretName)
		})
		rawKey = raw
		keyVersion = nextVersion
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return rawKey, keyVersion, nil
}
