package configcontrol

import (
	"context"
	"database/sql"

	"github.com/anggasct/aura/internal/platform/secret"
)

func (s *SecretStore) VerifyRestoredDB(ctx context.Context, restoredDB *sql.DB) (int, error) {
	if s == nil {
		return 0, errorf(ErrorCodeInvalidArgument, "secret store must not be nil")
	}
	s.mu.RLock()
	kek := append([]byte(nil), s.kek...)
	s.mu.RUnlock()
	defer clear(kek)
	return VerifyVaultDB(ctx, restoredDB, kek)
}

func VerifyVaultDB(ctx context.Context, db *sql.DB, kek []byte) (int, error) {
	if len(kek) != secret.VaultKeySize {
		return 0, errorf(ErrorCodeInvalidArgument, "KEK must be %d bytes", secret.VaultKeySize)
	}
	return VerifyVaultDBWithKEK(ctx, db, func() ([]byte, error) {
		return append([]byte(nil), kek...), nil
	})
}

func VerifyVaultDBWithKEK(ctx context.Context, db *sql.DB, resolveKEK func() ([]byte, error)) (int, error) {
	if db == nil {
		return 0, errorf(ErrorCodeInvalidArgument, "database handle must not be nil")
	}
	if resolveKEK == nil {
		return 0, errorf(ErrorCodeInvalidArgument, "KEK resolver must not be nil")
	}
	var hasTable int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='secret_vault'`).Scan(&hasTable); err != nil {
		return 0, wrapError(ErrorCodeUnavailable, "inspect secret_vault schema", err)
	}
	if hasTable == 0 {
		return 0, nil
	}

	rows, err := db.QueryContext(ctx, `
		SELECT name, wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint
		FROM secret_vault
		ORDER BY name ASC`)
	if err != nil {
		return 0, wrapError(ErrorCodeUnavailable, "query secret_vault for restore verification", err)
	}
	defer func() { _ = rows.Close() }()

	var kek []byte
	defer func() { clear(kek) }()

	verified := 0
	for rows.Next() {
		if kek == nil {
			resolved, kekErr := resolveKEK()
			if kekErr != nil {
				return 0, wrapError(ErrorCodeUnavailable, "resolve KEK for restore verification", kekErr)
			}
			if len(resolved) != secret.VaultKeySize {
				clear(resolved)
				return 0, errorf(ErrorCodeInvalidArgument, "KEK must be %d bytes", secret.VaultKeySize)
			}
			kek = resolved
		}
		var name string
		var env secret.Envelope
		if scanErr := rows.Scan(&name, &env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint); scanErr != nil {
			return 0, wrapError(ErrorCodeUnavailable, "scan secret_vault for restore verification", scanErr)
		}
		plain, decErr := secret.EnvelopeDecrypt(kek, name, &env)
		if decErr != nil {
			return 0, wrapError(ErrorCodeUnavailable, "decrypt secret_vault entry during restore verification", decErr)
		}
		clear(plain)
		verified++
	}
	if iterErr := rows.Err(); iterErr != nil {
		return 0, wrapError(ErrorCodeUnavailable, "iterate secret_vault for restore verification", iterErr)
	}
	return verified, nil
}
