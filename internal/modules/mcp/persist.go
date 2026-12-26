package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	vaultMCPOAuthPrefix       = "aura_mcp_oauth_"
	vaultMCPOAuthClientPrefix = "aura_mcp_oauth_client_"
	maxVaultSecretNameLen     = 64
	maxLegacyTokenFileBytes   = 64 << 10
)

type VaultStore interface {
	Get(ctx context.Context, name string) (string, bool, error)
	Put(ctx context.Context, name, value string) error
	Delete(ctx context.Context, name string) error
}

func VaultNameForMCPOAuth(serverName string) string {
	return boundedVaultKey(vaultMCPOAuthPrefix, serverName)
}

func VaultNameForMCPOAuthClient(serverName string) string {
	return boundedVaultKey(vaultMCPOAuthClientPrefix, serverName)
}

func boundedVaultKey(prefix, name string) string {
	clean := strings.ToLower(strings.TrimSpace(name))
	candidate := prefix + clean
	if len(candidate) <= maxVaultSecretNameLen && secret.ValidVaultName(candidate) {
		return candidate
	}
	sum := sha256.Sum256([]byte(clean))
	avail := maxVaultSecretNameLen - len(prefix)
	hexSum := hex.EncodeToString(sum[:])
	if avail < len(hexSum) {
		hexSum = hexSum[:avail]
	}
	return prefix + hexSum
}

func writeFileAtomic(path string, data []byte) error {
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Errorf(ErrServerUnavailable, "token storage directory is not writable")
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return Errorf(ErrServerUnavailable, "token storage is not writable")
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return Errorf(ErrServerUnavailable, "token storage write failed")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return Errorf(ErrServerUnavailable, "token storage write failed")
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return Errorf(ErrServerUnavailable, "token storage write failed")
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return Errorf(ErrServerUnavailable, "token storage protection failed")
	}
	if err := os.Rename(tmpName, clean); err != nil {
		_ = os.Remove(tmpName)
		return Errorf(ErrServerUnavailable, "token storage write failed")
	}
	dirHandle, err := os.Open(dir)
	if err != nil {
		return Errorf(ErrServerUnavailable, "token storage write failed")
	}
	defer func() { _ = dirHandle.Close() }()
	if err := dirHandle.Sync(); err != nil {
		return Errorf(ErrServerUnavailable, "token storage write failed")
	}
	return nil
}

func shredFile(path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil
	}
	info, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return Errorf(ErrServerUnavailable, "legacy token file cannot be inspected")
	}
	if info.Mode().IsRegular() && info.Size() > 0 {
		if f, openErr := os.OpenFile(clean, os.O_WRONLY, 0); openErr == nil {
			zeros := make([]byte, min(info.Size(), maxLegacyTokenFileBytes))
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
	if err := os.Remove(clean); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Errorf(ErrServerUnavailable, "legacy token file cannot be removed")
	}
	if dir, err := os.Open(filepath.Dir(clean)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

type TokenRecord struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Expiry       time.Time `json:"expiry,omitempty"`
	ServerURL    string    `json:"server_url,omitempty"`
	Issuer       string    `json:"issuer,omitempty"`
	Scopes       []string  `json:"scopes,omitempty"`
}

type DynamicClientRecord struct {
	ClientID             string    `json:"client_id"`
	ClientSecret         string    `json:"client_secret,omitempty"`
	ServerURL            string    `json:"server_url"`
	Issuer               string    `json:"issuer"`
	RegistrationEndpoint string    `json:"registration_endpoint,omitempty"`
	RedirectURI          string    `json:"redirect_uri,omitempty"`
	RegisteredAt         time.Time `json:"registered_at,omitzero"`
}

type FileTokenStore struct {
	mu   sync.Mutex
	path string
}

func NewFileTokenStore(path string) (*FileTokenStore, error) {
	if path == "" {
		return nil, Errorf(ErrConfigInvalid, "token store path must not be empty")
	}
	return &FileTokenStore{path: filepath.Clean(path)}, nil
}

func (s *FileTokenStore) Load() (TokenRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return TokenRecord{}, false, nil
		}
		return TokenRecord{}, false, Errorf(ErrServerUnavailable, "token storage is not readable")
	}
	var record TokenRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return TokenRecord{}, false, Errorf(ErrServerUnavailable, "token storage is corrupt")
	}
	return record, true, nil
}

func (s *FileTokenStore) Store(record *TokenRecord) error {
	if record == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(record)
	if err != nil {
		return Errorf(ErrServerUnavailable, "token storage encoding failed")
	}
	return writeFileAtomic(s.path, raw)
}

type VaultTokenStore struct {
	mu         sync.Mutex
	serverName string
	vault      VaultStore
	legacyPath string
}

func NewVaultTokenStore(serverName string, vault VaultStore, legacyPath string) (*VaultTokenStore, error) {
	if strings.TrimSpace(serverName) == "" {
		return nil, Errorf(ErrConfigInvalid, "server name must not be empty")
	}
	if vault == nil {
		return nil, Errorf(ErrConfigInvalid, "vault store must not be nil")
	}
	return &VaultTokenStore{
		serverName: strings.TrimSpace(serverName),
		vault:      vault,
		legacyPath: strings.TrimSpace(legacyPath),
	}, nil
}

func (s *VaultTokenStore) Load() (TokenRecord, bool, error) {
	return s.LoadContext(context.Background())
}

func (s *VaultTokenStore) LoadContext(ctx context.Context) (TokenRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := VaultNameForMCPOAuth(s.serverName)
	raw, found, err := s.vault.Get(ctx, key)
	if err != nil {
		return TokenRecord{}, false, Errorf(ErrServerUnavailable, "vault token read failed")
	}
	if found {
		var rec TokenRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return TokenRecord{}, false, Errorf(ErrServerUnavailable, "vault token payload is corrupt")
		}
		if s.legacyPath != "" {
			_ = shredFile(s.legacyPath)
		}
		return rec, true, nil
	}
	if s.legacyPath == "" {
		return TokenRecord{}, false, nil
	}
	legacyStore, err := NewFileTokenStore(s.legacyPath)
	if err != nil {
		return TokenRecord{}, false, nil
	}
	legacyRec, legacyFound, legacyErr := legacyStore.Load()
	if legacyErr != nil || !legacyFound {
		return TokenRecord{}, false, legacyErr
	}
	encoded, err := json.Marshal(legacyRec)
	if err != nil {
		return TokenRecord{}, false, Errorf(ErrServerUnavailable, "legacy token encoding failed")
	}
	if err := s.vault.Put(ctx, key, string(encoded)); err != nil {
		return TokenRecord{}, false, Errorf(ErrServerUnavailable, "legacy token migration failed")
	}
	readBack, ok, err := s.vault.Get(ctx, key)
	if err != nil || !ok || readBack != string(encoded) {
		return TokenRecord{}, false, Errorf(ErrServerUnavailable, "legacy token migration verification failed")
	}
	if err := shredFile(s.legacyPath); err != nil {
		return TokenRecord{}, false, err
	}
	return legacyRec, true, nil
}

func (s *VaultTokenStore) Store(record *TokenRecord) error {
	return s.StoreContext(context.Background(), record)
}

func (s *VaultTokenStore) StoreContext(ctx context.Context, record *TokenRecord) error {
	if record == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	encoded, err := json.Marshal(record)
	if err != nil {
		return Errorf(ErrServerUnavailable, "token encoding failed")
	}
	key := VaultNameForMCPOAuth(s.serverName)
	if err := s.vault.Put(ctx, key, string(encoded)); err != nil {
		return Errorf(ErrServerUnavailable, "vault token write failed")
	}
	if s.legacyPath != "" {
		_ = shredFile(s.legacyPath)
	}
	return nil
}

func (s *VaultTokenStore) DeleteContext(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.vault.Delete(ctx, VaultNameForMCPOAuth(s.serverName)); err != nil {
		return Errorf(ErrServerUnavailable, "vault token delete failed")
	}
	_ = s.vault.Delete(ctx, VaultNameForMCPOAuthClient(s.serverName))
	if s.legacyPath != "" {
		_ = shredFile(s.legacyPath)
	}
	return nil
}

func (s *VaultTokenStore) LoadClient(ctx context.Context) (DynamicClientRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, found, err := s.vault.Get(ctx, VaultNameForMCPOAuthClient(s.serverName))
	if err != nil {
		return DynamicClientRecord{}, false, Errorf(ErrServerUnavailable, "vault oauth client read failed")
	}
	if !found {
		return DynamicClientRecord{}, false, nil
	}
	var rec DynamicClientRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return DynamicClientRecord{}, false, Errorf(ErrServerUnavailable, "vault oauth client payload is corrupt")
	}
	return rec, true, nil
}

func (s *VaultTokenStore) StoreClient(ctx context.Context, rec *DynamicClientRecord) error {
	if rec == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	encoded, err := json.Marshal(rec)
	if err != nil {
		return Errorf(ErrServerUnavailable, "oauth client encoding failed")
	}
	if err := s.vault.Put(ctx, VaultNameForMCPOAuthClient(s.serverName), string(encoded)); err != nil {
		return Errorf(ErrServerUnavailable, "vault oauth client write failed")
	}
	return nil
}
