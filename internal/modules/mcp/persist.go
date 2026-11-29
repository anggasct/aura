package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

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

type TokenRecord struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Expiry       time.Time `json:"expiry,omitempty"`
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

func (s *FileTokenStore) Store(record TokenRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(record)
	if err != nil {
		return Errorf(ErrServerUnavailable, "token storage encoding failed")
	}
	return writeFileAtomic(s.path, raw)
}
