package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	dirMode             = 0o700
	fileMode            = 0o600
	tokenFileName       = "token.json"
	maxTokenFileBytes   = 64 << 10
	tokenFileVersion    = 1
	vaultOAuthKeyPrefix = "aura_plugin_oauth_"
	maxVaultKeyLen      = 64

	stateOK     = "ok"
	stateFailed = "failed"
)

type tokenFile struct {
	Version        int       `json:"version"`
	State          string    `json:"state"`
	Fingerprint    string    `json:"fingerprint"`
	AccessToken    string    `json:"access_token,omitempty"`
	RefreshToken   string    `json:"refresh_token,omitempty"`
	Expiry         time.Time `json:"expiry,omitzero"`
	GrantedScopes  []string  `json:"granted_scopes,omitempty"`
	AccountSubject string    `json:"account_subject,omitempty"`
	AccountLabel   string    `json:"account_label,omitempty"`
	CreatedAt      time.Time `json:"created_at,omitzero"`
}

type tokenStore struct {
	dir             string
	id              string
	vault           VaultStore
	allowLegacyFile bool
}

func VaultNameForPluginOAuth(pluginID string) string {
	clean := strings.ToLower(strings.TrimSpace(pluginID))
	candidate := vaultOAuthKeyPrefix + clean
	if len(candidate) <= maxVaultKeyLen && secret.ValidVaultName(candidate) {
		return candidate
	}
	sum := sha256.Sum256([]byte(clean))
	return vaultOAuthKeyPrefix + hex.EncodeToString(sum[:16])
}

func (s *tokenStore) valid() error {
	if !auraagent.ValidPluginID(s.id) {
		return Errorf(ErrInvalid, "the plugin id is not valid")
	}
	return nil
}

func (s *tokenStore) namespace(create bool) (*os.Root, error) {
	if err := s.valid(); err != nil {
		return nil, err
	}
	if create {
		if err := os.MkdirAll(s.dir, dirMode); err != nil {
			return nil, fault.New(ErrUnavailable, "the secrets directory cannot be created")
		}
		if err := os.Chmod(s.dir, dirMode); err != nil {
			return nil, fault.New(ErrUnavailable, "the secrets directory cannot be protected")
		}
	}
	base, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = base.Close() }()
	if create {
		if err := base.Mkdir(s.id, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fault.New(ErrUnavailable, "the plugin secrets directory cannot be created")
		}
		if err := base.Chmod(s.id, dirMode); err != nil {
			return nil, fault.New(ErrUnavailable, "the plugin secrets directory cannot be protected")
		}
	}
	return base.OpenRoot(s.id)
}

func decodeTokenPayload(data []byte) (tokenFile, bool) {
	if len(data) == 0 || len(data) > maxTokenFileBytes {
		return tokenFile{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var stored tokenFile
	if err := decoder.Decode(&stored); err != nil || decoder.More() {
		return tokenFile{}, false
	}
	if stored.Version != tokenFileVersion || (stored.State != stateOK && stored.State != stateFailed) {
		return tokenFile{}, false
	}
	return stored, true
}

func (s *tokenStore) loadContext(ctx context.Context) (tokenFile, bool, error) {
	if err := s.valid(); err != nil {
		return tokenFile{}, false, err
	}
	if s.vault != nil {
		vaultKey := VaultNameForPluginOAuth(s.id)
		raw, found, err := s.vault.Get(ctx, vaultKey)
		if err != nil {
			return tokenFile{}, false, asUnavailable(err, "the stored token cannot be read from vault")
		}
		if found {
			stored, ok := decodeTokenPayload([]byte(raw))
			if !ok {
				return tokenFile{}, false, nil
			}
			_ = s.shredLegacyTokenFile()
			return stored, true, nil
		}
		legacy, legacyFound, legacyErr := s.loadLegacyFile()
		if legacyErr != nil {
			return tokenFile{}, false, legacyErr
		}
		if !legacyFound {
			return tokenFile{}, false, nil
		}
		if err := s.migrateLegacyToVault(ctx, vaultKey, &legacy); err != nil {
			return tokenFile{}, false, err
		}
		return legacy, true, nil
	}
	if !s.allowLegacyFile {
		return tokenFile{}, false, fault.New(ErrUnavailable, "secret vault is required for oauth token storage")
	}
	return s.loadLegacyFile()
}

func (s *tokenStore) migrateLegacyToVault(ctx context.Context, vaultKey string, legacy *tokenFile) error {
	legacy.Version = tokenFileVersion
	encoded, err := json.Marshal(*legacy)
	if err != nil {
		return fault.New(ErrUnavailable, "the token cannot be encoded")
	}
	if err := s.vault.Put(ctx, vaultKey, string(encoded)); err != nil {
		return asUnavailable(err, "the token cannot be migrated into vault")
	}
	readBack, found, err := s.vault.Get(ctx, vaultKey)
	if err != nil || !found || readBack != string(encoded) {
		return fault.New(ErrUnavailable, "the migrated token could not be verified in vault")
	}
	return s.shredLegacyTokenFile()
}

func (s *tokenStore) loadLegacyFile() (tokenFile, bool, error) {
	ns, err := s.namespace(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return tokenFile{}, false, nil
		}
		return tokenFile{}, false, asUnavailable(err, "the stored token cannot be read")
	}
	defer func() { _ = ns.Close() }()
	file, err := ns.Open(tokenFileName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return tokenFile{}, false, nil
		}
		return tokenFile{}, false, fault.New(ErrUnavailable, "the stored token cannot be read")
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxTokenFileBytes+1))
	if err != nil {
		return tokenFile{}, false, fault.New(ErrUnavailable, "the stored token cannot be read")
	}
	stored, ok := decodeTokenPayload(data)
	return stored, ok, nil
}

func (s *tokenStore) shredLegacyTokenFile() error {
	ns, err := s.namespace(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fault.New(ErrUnavailable, "the legacy token directory cannot be opened")
	}
	defer func() { _ = ns.Close() }()
	info, err := ns.Lstat(tokenFileName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fault.New(ErrUnavailable, "the legacy token file cannot be inspected")
	}
	if info.Mode().IsRegular() && info.Size() > 0 {
		if f, openErr := ns.OpenFile(tokenFileName, os.O_WRONLY, 0); openErr == nil {
			zeros := make([]byte, min(info.Size(), maxTokenFileBytes))
			remaining := info.Size()
			for remaining > 0 {
				chunk := min(remaining, int64(len(zeros)))
				if _, wErr := f.Write(zeros[:chunk]); wErr != nil {
					break
				}
				remaining -= chunk
			}
			_ = f.Sync()
			_ = f.Close()
		}
	}
	if err := ns.Remove(tokenFileName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fault.New(ErrUnavailable, "the legacy token file cannot be removed")
	}
	_ = syncDirectory(ns)
	return nil
}

func asUnavailable(err error, detail string) error {
	if _, coded := fault.CodeOf[ErrorCode](err); coded {
		return err
	}
	return fault.New(ErrUnavailable, detail)
}

func (s *tokenStore) saveContext(ctx context.Context, stored *tokenFile) error {
	if err := s.valid(); err != nil {
		return err
	}
	stored.Version = tokenFileVersion
	data, err := json.Marshal(*stored)
	if err != nil {
		return fault.New(ErrUnavailable, "the token cannot be encoded")
	}
	if s.vault != nil {
		vaultKey := VaultNameForPluginOAuth(s.id)
		if err := s.vault.Put(ctx, vaultKey, string(data)); err != nil {
			return asUnavailable(err, "the token cannot be stored in vault")
		}
		_ = s.shredLegacyTokenFile()
		return nil
	}
	if !s.allowLegacyFile {
		return fault.New(ErrUnavailable, "secret vault is required to store oauth tokens")
	}
	ns, err := s.namespace(true)
	if err != nil {
		return asUnavailable(err, "the token cannot be stored")
	}
	defer func() { _ = ns.Close() }()
	temp := ".tmp-" + rand.Text()
	file, err := ns.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return fault.New(ErrUnavailable, "the token cannot be stored")
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the token cannot be stored")
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the token cannot be stored")
	}
	if err := file.Close(); err != nil {
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the token cannot be stored")
	}
	if err := ns.Rename(temp, tokenFileName); err != nil {
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the token cannot be stored")
	}
	return syncDirectory(ns)
}

func syncDirectory(ns *os.Root) error {
	dir, err := ns.Open(".")
	if err != nil {
		return fault.New(ErrUnavailable, "the token cannot be stored")
	}
	defer func() { _ = dir.Close() }()
	if err := dir.Sync(); err != nil {
		return fault.New(ErrUnavailable, "the token cannot be stored")
	}
	return nil
}

func (s *tokenStore) erase() error {
	return s.eraseContext(context.Background())
}

func (s *tokenStore) eraseContext(ctx context.Context) error {
	if err := s.valid(); err != nil {
		return err
	}
	if s.vault != nil {
		vaultKey := VaultNameForPluginOAuth(s.id)
		if err := s.vault.Delete(ctx, vaultKey); err != nil {
			return asUnavailable(err, "the plugin vault secret cannot be erased")
		}
	}
	_ = s.shredLegacyTokenFile()
	base, err := os.OpenRoot(s.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fault.New(ErrUnavailable, "the secrets directory cannot be opened")
	}
	defer func() { _ = base.Close() }()
	if err := base.RemoveAll(s.id); err != nil {
		return fault.New(ErrUnavailable, "the plugin secrets cannot be erased")
	}
	return nil
}

func (r *Registry) store(id string) *tokenStore {
	return &tokenStore{
		dir:             r.dir,
		id:              id,
		vault:           r.vault,
		allowLegacyFile: r.allowLegacyFileStore,
	}
}

func (r *Registry) Erase(id string) error {
	return r.store(id).erase()
}

func (r *Registry) EraseContext(ctx context.Context, id string) error {
	return r.store(id).eraseContext(ctx)
}
