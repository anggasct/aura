package relayserver

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/pushfcm"
)

const (
	pushHandleAAD                = "aura-push-handle-v1"
	pushHandleVersion       byte = 1
	pushHandleNonceSize          = 12
	pushHandleTagSize            = 16
	pushHandleHeaderLen          = 1 + 8 + ed25519.PublicKeySize
	pushHandleMaxAge             = 90 * 24 * time.Hour
	pushMaxTokenBytes            = 4096
	pushMaxProjectIDBytes        = 128
	pushMaxHandleEncodedLen      = 8192
	maxPushSecretFileBytes       = 4096
	maxPushCredsFileBytes        = 64 * 1024
)

type pushHandleData struct {
	IssuedAt  int64
	ServerKey ed25519.PublicKey
	Token     string
}

type pushHandleSealer struct {
	aeads []cipher.AEAD
}

func newPushHandleSealer(secrets [][32]byte) (*pushHandleSealer, error) {
	if len(secrets) == 0 || len(secrets) > 2 {
		return nil, errNew(ErrorCodeInvalidArgument, "push gateway requires 1 or 2 32-byte secrets")
	}
	aeads := make([]cipher.AEAD, 0, len(secrets))
	for i := range secrets {
		block, err := aes.NewCipher(secrets[i][:])
		if err != nil {
			return nil, errWrap(ErrorCodeInvalidArgument, "init push handle cipher", err)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, errWrap(ErrorCodeInvalidArgument, "init push handle aead", err)
		}
		aeads = append(aeads, aead)
	}
	return &pushHandleSealer{aeads: aeads}, nil
}

func (h *pushHandleSealer) Seal(now time.Time, serverKey ed25519.PublicKey, token string) (string, error) {
	if h == nil || len(h.aeads) == 0 {
		return "", errNew(ErrorCodeInvalidArgument, "push handle sealer is not initialized")
	}
	if len(serverKey) != ed25519.PublicKeySize {
		return "", errNew(ErrorCodeInvalidArgument, "server key must be 32 bytes")
	}
	if token == "" || len(token) > pushMaxTokenBytes {
		return "", errNew(ErrorCodeInvalidArgument, "push token length out of bounds")
	}
	plain := make([]byte, pushHandleHeaderLen+len(token))
	plain[0] = pushHandleVersion
	issuedUnix := now.UTC().Unix()
	if issuedUnix <= 0 {
		return "", errNew(ErrorCodeInvalidArgument, "invalid handle issue timestamp")
	}
	binary.BigEndian.PutUint64(plain[1:9], uint64(issuedUnix))
	copy(plain[9:9+ed25519.PublicKeySize], serverKey)
	copy(plain[pushHandleHeaderLen:], token)

	nonce := make([]byte, pushHandleNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", errWrap(ErrorCodeInvalidArgument, "generate handle nonce", err)
	}
	ct := h.aeads[0].Seal(nil, nonce, plain, []byte(pushHandleAAD))
	out := make([]byte, 1+len(nonce)+len(ct))
	out[0] = pushHandleVersion
	copy(out[1:1+len(nonce)], nonce)
	copy(out[1+len(nonce):], ct)
	return base64.RawURLEncoding.EncodeToString(out), nil
}

func (h *pushHandleSealer) Open(now time.Time, encoded string) (pushHandleData, bool) {
	if h == nil || len(h.aeads) == 0 {
		return pushHandleData{}, false
	}
	if encoded == "" || len(encoded) > pushMaxHandleEncodedLen {
		return pushHandleData{}, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return pushHandleData{}, false
	}
	minLen := 1 + pushHandleNonceSize + pushHandleTagSize + pushHandleHeaderLen + 1
	if len(raw) < minLen || raw[0] != pushHandleVersion {
		return pushHandleData{}, false
	}
	nonce := raw[1 : 1+pushHandleNonceSize]
	ct := raw[1+pushHandleNonceSize:]
	aad := []byte(pushHandleAAD)

	var plain []byte
	opened := false
	for _, aead := range h.aeads {
		candidate, openErr := aead.Open(nil, nonce, ct, aad)
		if openErr == nil {
			plain = candidate
			opened = true
			break
		}
	}
	if !opened || len(plain) <= pushHandleHeaderLen || plain[0] != pushHandleVersion {
		return pushHandleData{}, false
	}
	issuedRaw := binary.BigEndian.Uint64(plain[1:9])
	if issuedRaw == 0 || issuedRaw > (1<<63-1) {
		return pushHandleData{}, false
	}
	issuedAt := int64(issuedRaw)
	issuedTime := time.Unix(issuedAt, 0).UTC()
	if now.UTC().Sub(issuedTime) > pushHandleMaxAge {
		return pushHandleData{}, false
	}
	serverKey := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(serverKey, plain[9:9+ed25519.PublicKeySize])
	token := string(plain[pushHandleHeaderLen:])
	if token == "" || len(token) > pushMaxTokenBytes {
		return pushHandleData{}, false
	}
	return pushHandleData{
		IssuedAt:  issuedAt,
		ServerKey: serverKey,
		Token:     token,
	}, true
}

func readBoundedSecretFile(rawPath string, maxBytes int64, label string) ([]byte, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil, errNew(ErrorCodeInvalidArgument, label+" path is required")
	}
	cleaned := filepath.Clean(trimmed)
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return nil, errNew(ErrorCodeInvalidArgument, "cannot access "+label+" file")
	}
	dir := filepath.Dir(resolved)
	base := filepath.Base(resolved)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errNew(ErrorCodeInvalidArgument, "cannot open "+label+" directory")
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(base)
	if err != nil {
		return nil, errNew(ErrorCodeInvalidArgument, "cannot open "+label+" file")
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, errNew(ErrorCodeInvalidArgument, "cannot read "+label+" file")
	}
	if int64(len(data)) > maxBytes {
		return nil, errNew(ErrorCodeInvalidArgument, label+" file exceeds maximum size")
	}
	return data, nil
}

func loadPushSecretsFile(path string) ([][32]byte, error) {
	raw, err := readBoundedSecretFile(path, maxPushSecretFileBytes, "push secret")
	if err != nil {
		return nil, err
	}
	return parsePushSecrets(raw)
}

func parsePushSecrets(raw []byte) ([][32]byte, error) {
	lines := strings.Split(string(raw), "\n")
	secrets := make([][32]byte, 0, 2)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, err := decode32ByteSecret(trimmed)
		if err != nil {
			return nil, err
		}
		for i := range secrets {
			if bytes.Equal(secrets[i][:], key[:]) {
				return nil, errNew(ErrorCodeInvalidArgument, "push secret file must not contain duplicate keys")
			}
		}
		secrets = append(secrets, key)
		if len(secrets) > 2 {
			return nil, errNew(ErrorCodeInvalidArgument, "push secret file supports at most 2 keys")
		}
	}
	if len(secrets) == 0 {
		return nil, errNew(ErrorCodeInvalidArgument, "push secret file must contain 1 or 2 32-byte keys")
	}
	return secrets, nil
}

func decode32ByteSecret(encoded string) ([32]byte, error) {
	var out [32]byte
	if len(encoded) == 64 {
		if raw, err := hex.DecodeString(encoded); err == nil && len(raw) == 32 {
			copy(out[:], raw)
			return out, nil
		}
	}
	encodings := []*base64.Encoding{
		base64.RawURLEncoding.Strict(),
		base64.StdEncoding.Strict(),
		base64.URLEncoding.Strict(),
		base64.RawStdEncoding.Strict(),
	}
	for _, enc := range encodings {
		if raw, err := enc.DecodeString(encoded); err == nil && len(raw) == 32 {
			copy(out[:], raw)
			return out, nil
		}
	}
	return out, errNew(ErrorCodeInvalidArgument, "push secret must be a 32-byte hex or base64 key")
}

func loadPushCredentialsFile(path string) (string, pushfcm.ServiceAccount, error) {
	raw, err := readBoundedSecretFile(path, maxPushCredsFileBytes, "push credentials")
	if err != nil {
		return "", pushfcm.ServiceAccount{}, err
	}
	sa, err := pushfcm.ParseServiceAccount(raw)
	if err != nil {
		return "", pushfcm.ServiceAccount{}, errWrap(ErrorCodeInvalidArgument, "invalid push credentials file", err)
	}
	if sa.ProjectID == "" {
		return "", pushfcm.ServiceAccount{}, errNew(ErrorCodeInvalidArgument, "push credentials file must include project_id")
	}
	return string(raw), sa, nil
}
