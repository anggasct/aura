package configcontrol

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	MeshScopeGlobal    = "global"
	MeshScopeNodeLocal = "node_local"
)

type SecretMeta struct {
	Name        string    `json:"name"`
	Configured  bool      `json:"configured"`
	Fingerprint string    `json:"fingerprint"`
	KeyVersion  int       `json:"key_version"`
	MeshScope   string    `json:"mesh_scope"`
	UpdatedAt   time.Time `json:"updated_at"`
	UpdatedBy   string    `json:"updated_by"`
}

type SecretStore struct {
	db    *sql.DB
	mu    sync.RWMutex
	kek   []byte
	vault *secret.Vault
	clock func() time.Time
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
		db:    db,
		kek:   kekCopy,
		vault: opts.Vault,
		clock: clock,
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
	s.CacheInMemory(name, value)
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

	s.mu.RLock()
	kek := append([]byte(nil), s.kek...)
	s.mu.RUnlock()

	conn := dbsqlite.Conn(txCtx, s.db)
	keyVersion := 1
	var existingVersion int
	scanErr := conn.QueryRowContext(txCtx, `SELECT key_version FROM secret_vault WHERE name = ?`, name).Scan(&existingVersion)
	if scanErr == nil && existingVersion >= 1 {
		keyVersion = existingVersion
	} else if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		return SecretMeta{}, wrapError(ErrorCodeUnavailable, "query secret_vault", scanErr)
	}

	env, encErr := secret.EnvelopeEncrypt(kek, name, keyVersion, []byte(value))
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

func (s *SecretStore) CacheInMemory(name, value string) {
	if s == nil || s.vault == nil {
		return
	}
	s.vault.Set("vault:"+name, value)
}

func (s *SecretStore) Get(ctx context.Context, name string) (string, error) {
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

func (s *SecretStore) List(ctx context.Context) ([]SecretMeta, error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT name, fingerprint, key_version, mesh_scope, updated_at, updated_by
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
		if err := rows.Scan(&m.Name, &m.Fingerprint, &m.KeyVersion, &m.MeshScope, &updatedRaw, &m.UpdatedBy); err != nil {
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
	if s.vault != nil {
		s.vault.Delete("vault:" + name)
	}
	return nil
}

func (s *SecretStore) SyncVault(ctx context.Context, target *secret.Vault) error {
	if target == nil {
		target = s.vault
	}
	if target == nil {
		return nil
	}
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
	s.mu.Lock()
	defer s.mu.Unlock()
	oldKEK := append([]byte(nil), s.kek...)
	rotated := 0
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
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
			nextEnv, encErr := secret.EnvelopeEncrypt(newKEK, it.name, nextVersion, plain)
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
	s.kek = append([]byte(nil), newKEK...)
	return rotated, nil
}
