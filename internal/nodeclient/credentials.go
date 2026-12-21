package nodeclient

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		return newErr(ErrorCodeInvalidConfig, "credentials path is required")
	}
	cleaned := filepath.Clean(trimmedPath)
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return newErr(ErrorCodeInvalidConfig, "credentials path must be a regular file")
	}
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
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		return nil, newErr(ErrorCodeInvalidConfig, "credentials path is required")
	}
	cleaned := filepath.Clean(trimmedPath)
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return nil, newErr(ErrorCodeInvalidConfig, "credentials path must be a regular file")
	}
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
	if info.IsDir() {
		return nil, newErr(ErrorCodeInvalidConfig, "credentials path must be a regular file")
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

type MeshIdentityKeys struct {
	NodeID     string `json:"node_id"`
	SigAlg     string `json:"sig_alg"`
	SigPubB64  string `json:"sig_pub_b64"`
	SigPrivB64 string `json:"sig_priv_b64"`
	KEMAlg     string `json:"kem_alg"`
	KEMPubB64  string `json:"kem_pub_b64"`
	KEMPrivB64 string `json:"kem_priv_b64"`
}

func LoadOrCreateMeshIdentity(path string) (*MeshIdentityKeys, error) {
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		return nil, newErr(ErrorCodeInvalidConfig, "mesh identity path is required")
	}
	cleaned := filepath.Clean(trimmedPath)
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return nil, newErr(ErrorCodeInvalidConfig, "mesh identity path must be a regular file")
	}
	dir := filepath.Dir(cleaned)
	base := filepath.Base(cleaned)
	if root, err := os.OpenRoot(dir); err == nil {
		defer func() { _ = root.Close() }()
		if info, sErr := root.Stat(base); sErr == nil {
			if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
				return nil, newErr(ErrorCodePermissionDenied, "mesh identity file must have owner-only 0600 permissions")
			}
			raw, rErr := root.ReadFile(base)
			if rErr != nil {
				return nil, wrapErr(ErrorCodeInvalidConfig, "read mesh identity file", rErr)
			}
			var existing MeshIdentityKeys
			if uErr := json.Unmarshal(raw, &existing); uErr != nil {
				return nil, wrapErr(ErrorCodeInvalidConfig, "parse mesh identity file", uErr)
			}
			if existing.NodeID != "" && existing.SigPubB64 != "" && existing.SigPrivB64 != "" && existing.KEMPubB64 != "" && existing.KEMPrivB64 != "" {
				return &existing, nil
			}
		} else if !errors.Is(sErr, os.ErrNotExist) {
			return nil, wrapErr(ErrorCodeInvalidConfig, "stat mesh identity file", sErr)
		}
	}

	sigPub, sigPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	kemPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	keys := &MeshIdentityKeys{
		NodeID:     "mesh_" + strings.ToLower(rand.Text())[:16],
		SigAlg:     "ed25519",
		SigPubB64:  base64.StdEncoding.EncodeToString(sigPub),
		SigPrivB64: base64.StdEncoding.EncodeToString(sigPriv),
		KEMAlg:     "x25519",
		KEMPubB64:  base64.StdEncoding.EncodeToString(kemPriv.PublicKey().Bytes()),
		KEMPrivB64: base64.StdEncoding.EncodeToString(kemPriv.Bytes()),
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "create mesh identity directory", err)
	}
	raw, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "encode mesh identity", err)
	}
	tmp, err := os.CreateTemp(dir, ".node-mesh-id-*.tmp")
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "create temp mesh identity file", err)
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return nil, wrapErr(ErrorCodeInvalidConfig, "chmod temp mesh identity file", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return nil, wrapErr(ErrorCodeInvalidConfig, "write mesh identity file", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return nil, wrapErr(ErrorCodeInvalidConfig, "sync mesh identity file", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, wrapErr(ErrorCodeInvalidConfig, "close mesh identity file", err)
	}
	if err := os.Rename(tmpName, cleaned); err != nil {
		_ = os.Remove(tmpName)
		return nil, wrapErr(ErrorCodeInvalidConfig, "rename mesh identity file", err)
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
	return keys, nil
}
