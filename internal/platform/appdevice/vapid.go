package appdevice

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	VAPIDKeyFileName   = "app-vapid.key"
	vapidAEADInfo      = "aura-vapid-key-aead-v1"
	vapidAEADAAD       = "app-vapid.key"
	vapidKeyScalarSize = 32
	vapidJWTExpiry     = 12 * time.Hour
	defaultVAPIDSub    = "mailto:notifications@aura.local"
)

type VAPIDKey struct {
	privateKey *ecdsa.PrivateKey
	pubBytes   []byte
	pubB64URL  string
}

func LoadOrCreateVAPIDKey(storageDir string, identity *ServerIdentity) (*VAPIDKey, error) {
	if strings.TrimSpace(storageDir) == "" {
		return nil, invalidArg("storage directory is required for vapid key")
	}
	if identity == nil || len(identity.privateKey) == 0 {
		return nil, invalidArg("server identity is required for vapid key")
	}
	aeadKey, err := hkdf.Key(sha256.New, identity.privateKey.Seed(), nil, vapidAEADInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("derive vapid storage key: %w", err)
	}
	defer clear(aeadKey)

	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return nil, fmt.Errorf("create storage directory for vapid key: %w", err)
	}
	root, err := os.OpenRoot(storageDir)
	if err != nil {
		return nil, fmt.Errorf("open storage directory for vapid key: %w", err)
	}
	defer func() { _ = root.Close() }()

	block, err := aes.NewCipher(aeadKey)
	if err != nil {
		return nil, fmt.Errorf("create vapid cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create vapid gcm: %w", err)
	}

	info, err := root.Lstat(VAPIDKeyFileName)
	if err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("vapid key %s must be a regular file", VAPIDKeyFileName)
		}
		if info.Mode().Perm() != identityFileMode {
			return nil, fmt.Errorf("vapid key %s has unsafe permissions %04o; expected 0600", VAPIDKeyFileName, info.Mode().Perm())
		}
		f, openErr := root.Open(VAPIDKeyFileName)
		if openErr != nil {
			return nil, fmt.Errorf("open vapid key: %w", openErr)
		}
		maxLen := int64(gcm.NonceSize() + vapidKeyScalarSize + gcm.Overhead() + 1)
		raw, readErr := io.ReadAll(io.LimitReader(f, maxLen))
		_ = f.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read vapid key: %w", readErr)
		}
		if len(raw) != gcm.NonceSize()+vapidKeyScalarSize+gcm.Overhead() {
			return nil, fmt.Errorf("vapid key file has invalid length %d", len(raw))
		}
		plain, decErr := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(vapidAEADAAD))
		if decErr != nil {
			return nil, fmt.Errorf("decrypt vapid key: %w", decErr)
		}
		defer clear(plain)
		return vapidKeyFromScalar(plain)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat vapid key: %w", err)
	}

	ecdhPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate vapid p256 key: %w", err)
	}
	scalar := ecdhPriv.Bytes()
	defer clear(scalar)

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate vapid key nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, scalar, []byte(vapidAEADAAD))

	tmpRand := make([]byte, 8)
	if _, err := rand.Read(tmpRand); err != nil {
		return nil, fmt.Errorf("generate vapid temp suffix: %w", err)
	}
	tmpName := fmt.Sprintf("%s.tmp-%s", VAPIDKeyFileName, hex.EncodeToString(tmpRand))
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, identityFileMode)
	if err != nil {
		return nil, fmt.Errorf("create temp vapid key: %w", err)
	}
	if _, err := f.Write(sealed); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("write vapid key: %w", err)
	}
	if err := f.Chmod(identityFileMode); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("chmod vapid key: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("sync vapid key: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("close vapid key: %w", err)
	}
	if err := root.Rename(tmpName, VAPIDKeyFileName); err != nil {
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("install vapid key: %w", err)
	}
	if dir, err := root.Open("."); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return vapidKeyFromScalar(scalar)
}

func GenerateEphemeralVAPIDKey() (*VAPIDKey, error) {
	ecdhPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ephemeral vapid key: %w", err)
	}
	scalar := ecdhPriv.Bytes()
	defer clear(scalar)
	return vapidKeyFromScalar(scalar)
}

func vapidKeyFromScalar(scalar []byte) (*VAPIDKey, error) {
	if len(scalar) != vapidKeyScalarSize {
		return nil, invalidArg("vapid private key scalar must be 32 bytes")
	}
	ecdhPriv, err := ecdh.P256().NewPrivateKey(scalar)
	if err != nil {
		return nil, fmt.Errorf("validate vapid scalar: %w", err)
	}
	pubBytes := ecdhPriv.PublicKey().Bytes()
	if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, errors.New("unexpected vapid p256 public key format")
	}
	x := new(big.Int).SetBytes(pubBytes[1:33])
	y := new(big.Int).SetBytes(pubBytes[33:65])
	d := new(big.Int).SetBytes(scalar)
	priv := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     x,
			Y:     y,
		},
		D: d,
	}
	return &VAPIDKey{
		privateKey: priv,
		pubBytes:   append([]byte(nil), pubBytes...),
		pubB64URL:  base64.RawURLEncoding.EncodeToString(pubBytes),
	}, nil
}

func (k *VAPIDKey) PublicKeyBase64URL() string {
	if k == nil {
		return ""
	}
	return k.pubB64URL
}

func (k *VAPIDKey) PublicKeyBytes() []byte {
	if k == nil {
		return nil
	}
	return append([]byte(nil), k.pubBytes...)
}

func (k *VAPIDKey) SignAuthorizationHeader(endpointURL, subject string, now time.Time) (string, error) {
	if k == nil || k.privateKey == nil {
		return "", invalidArg("vapid key is not initialized")
	}
	parsed, err := url.Parse(strings.TrimSpace(endpointURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", invalidArg("invalid push endpoint url for vapid audience")
	}
	aud := strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
	sub := strings.TrimSpace(subject)
	if sub == "" || (!strings.HasPrefix(sub, "mailto:") && !strings.HasPrefix(sub, "https://")) {
		sub = defaultVAPIDSub
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	headerRaw, err := json.Marshal(struct {
		Typ string `json:"typ"`
		Alg string `json:"alg"`
	}{Typ: "JWT", Alg: "ES256"})
	if err != nil {
		return "", err
	}
	claimsRaw, err := json.Marshal(struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}{
		Aud: aud,
		Exp: now.UTC().Add(vapidJWTExpiry).Unix(),
		Sub: sub,
	})
	if err != nil {
		return "", err
	}
	signingInput := jwtBase64URL(headerRaw) + "." + jwtBase64URL(claimsRaw)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, k.privateKey, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign vapid jwt: %w", err)
	}
	var sig [64]byte
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	token := signingInput + "." + jwtBase64URL(sig[:])
	return "vapid t=" + token + ", k=" + k.pubB64URL, nil
}
