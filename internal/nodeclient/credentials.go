package nodeclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

type Credentials struct {
	ServerURL       string                         `json:"server_url"`
	ServerPubKeyB64 string                         `json:"server_pubkey_b64"`
	Fingerprint     string                         `json:"fingerprint"`
	DeviceID        string                         `json:"device_id"`
	BearerToken     string                         `json:"bearer_token"`
	DevicePubKeyB64 string                         `json:"device_pubkey_b64"`
	DevicePrivB64   string                         `json:"device_privkey_b64"`
	Role            string                         `json:"role,omitempty"`
	MeshNodeID      string                         `json:"mesh_node_id,omitempty"`
	MeshBootstrap   *appdevice.MeshBootstrapBundle `json:"mesh_bootstrap,omitempty"`
}

func DefaultCredentialsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", wrapErr(ErrorCodeInvalidConfig, "resolve home directory", err)
	}
	return filepath.Join(home, ".config", "aura", "node-credentials.json"), nil
}

func SaveCredentials(path string, creds *Credentials) error {
	if creds == nil {
		return newErr(ErrorCodeInvalidArgument, "credentials must not be nil")
	}
	cleaned := filepath.Clean(strings.TrimSpace(path))
	dir := filepath.Dir(cleaned)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "create credentials directory", err)
	}
	raw, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "encode credentials", err)
	}
	tmp, err := os.CreateTemp(dir, ".node-creds-*.tmp")
	if err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "create temp credentials file", err)
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "chmod temp credentials file", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "write credentials file", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "sync credentials file", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "close credentials file", err)
	}
	if err := os.Rename(tmpName, cleaned); err != nil {
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "rename credentials file", err)
	}
	if runtime.GOOS != "windows" {
		if dirRoot, dErr := os.OpenRoot(dir); dErr == nil {
			if dirFile, oErr := dirRoot.Open("."); oErr == nil {
				_ = dirFile.Sync()
				_ = dirFile.Close()
			}
			_ = dirRoot.Close()
		}
	}
	return nil
}

func LoadCredentials(path string) (*Credentials, error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	root, err := os.OpenRoot(filepath.Dir(cleaned))
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "open credentials directory", err)
	}
	defer func() { _ = root.Close() }()
	base := filepath.Base(cleaned)
	info, err := root.Stat(base)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "stat credentials file", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, newErr(ErrorCodePermissionDenied, "credentials file must have owner-only 0600 permissions")
	}
	raw, err := root.ReadFile(base)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "read credentials file", err)
	}
	var creds Credentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "parse credentials file", err)
	}
	return &creds, nil
}
