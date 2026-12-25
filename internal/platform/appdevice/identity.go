package appdevice

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/anggasct/aura/internal/platform/relayproto"
)

const (
	IdentityFileName       = "app-identity.key"
	identityChallengePref  = "aura-app-identity-v1"
	pairingAEADContext     = "aura-app-pairing-cred-aead-v1"
	relayX25519Salt        = "aura-relay-x25519-salt-v1"
	relayX25519Info        = "aura-relay-x25519-static-v1"
	minIdentityNonceHexLen = 16
	maxIdentityNonceHexLen = 64
	identityFileMode       = 0o600
)

type ServerIdentity struct {
	privateKey ed25519.PrivateKey
	publicKey  ed25519.PublicKey
	aeadKey    []byte
	fp         string
}

func LoadOrCreateIdentity(storageDir string) (*ServerIdentity, error) {
	if strings.TrimSpace(storageDir) == "" {
		return nil, invalidArg("storage directory is required for app server identity")
	}
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return nil, fmt.Errorf("create storage directory for app identity: %w", err)
	}
	root, err := os.OpenRoot(storageDir)
	if err != nil {
		return nil, fmt.Errorf("open storage directory for app identity: %w", err)
	}
	defer func() { _ = root.Close() }()

	info, err := root.Lstat(IdentityFileName)
	if err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("app identity key %s must be a regular file", IdentityFileName)
		}
		if info.Mode().Perm() != identityFileMode {
			return nil, fmt.Errorf("app identity key %s has unsafe permissions %04o; expected 0600", IdentityFileName, info.Mode().Perm())
		}
		f, openErr := root.Open(IdentityFileName)
		if openErr != nil {
			return nil, fmt.Errorf("open app identity key: %w", openErr)
		}
		raw, readErr := io.ReadAll(io.LimitReader(f, ed25519.SeedSize+1))
		_ = f.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read app identity key: %w", readErr)
		}
		if len(raw) != ed25519.SeedSize {
			return nil, fmt.Errorf("app identity key has invalid length %d", len(raw))
		}
		return identityFromSeed(raw)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat app identity key: %w", err)
	}

	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, fmt.Errorf("generate app identity seed: %w", err)
	}
	tmpRand := make([]byte, 8)
	if _, err := rand.Read(tmpRand); err != nil {
		return nil, fmt.Errorf("generate app identity temp suffix: %w", err)
	}
	tmpName := fmt.Sprintf("%s.tmp-%s", IdentityFileName, hex.EncodeToString(tmpRand))
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, identityFileMode)
	if err != nil {
		return nil, fmt.Errorf("create temp app identity key: %w", err)
	}
	if _, err := f.Write(seed); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("write app identity key: %w", err)
	}
	if err := f.Chmod(identityFileMode); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("chmod app identity key: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("sync app identity key: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("close app identity key: %w", err)
	}
	if err := root.Rename(tmpName, IdentityFileName); err != nil {
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("install app identity key: %w", err)
	}
	if dir, err := root.Open("."); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return identityFromSeed(seed)
}

func identityFromSeed(seed []byte) (*ServerIdentity, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, invalidArg("ed25519 seed must be 32 bytes")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("unexpected ed25519 public key type")
	}
	aeadKey, err := hkdf.Key(sha256.New, seed, nil, pairingAEADContext, 32)
	if err != nil {
		return nil, fmt.Errorf("derive pairing credential key: %w", err)
	}
	sum := sha256.Sum256(pub)
	return &ServerIdentity{
		privateKey: priv,
		publicKey:  pub,
		aeadKey:    aeadKey,
		fp:         "sha256:" + hex.EncodeToString(sum[:]),
	}, nil
}

func (id *ServerIdentity) Fingerprint() string {
	if id == nil {
		return ""
	}
	return id.fp
}

func (id *ServerIdentity) PublicKey() ed25519.PublicKey {
	if id == nil {
		return nil
	}
	return append(ed25519.PublicKey(nil), id.publicKey...)
}

func (id *ServerIdentity) PrivateKey() ed25519.PrivateKey {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return nil
	}
	return append(ed25519.PrivateKey(nil), id.privateKey...)
}

func (id *ServerIdentity) PublicKeyBase64() string {
	if id == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(id.publicKey)
}

func (id *ServerIdentity) DeriveSecretVaultKEK() ([]byte, error) {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return nil, invalidArg("server identity is not initialized")
	}
	return hkdf.Key(sha256.New, id.privateKey.Seed(), []byte("aura-secret-vault-kek-v1"), "aura-secret-vault-aead-v1", 32)
}

func (id *ServerIdentity) DeriveRelayStaticX25519() (*ecdh.PrivateKey, error) {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return nil, invalidArg("server identity is not initialized")
	}
	raw, err := hkdf.Key(sha256.New, id.privateKey.Seed(), []byte(relayX25519Salt), relayX25519Info, 32)
	if err != nil {
		return nil, fmt.Errorf("derive relay static x25519 key: %w", err)
	}
	defer clear(raw)
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("create relay static x25519 key: %w", err)
	}
	return priv, nil
}

func (id *ServerIdentity) RelayRouteID() (string, error) {
	if id == nil || len(id.publicKey) != ed25519.PublicKeySize {
		return "", invalidArg("server identity is not initialized")
	}
	return relayproto.DeriveRouteID(id.publicKey)
}

func (id *ServerIdentity) SignRelayRegistration(canonicalRelayHost string, nonceRaw32 []byte) (routeID, pubKeyB64, sigB64 string, err error) {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return "", "", "", invalidArg("server identity is not initialized")
	}
	routeID, err = id.RelayRouteID()
	if err != nil {
		return "", "", "", err
	}
	msg, err := relayproto.BuildRegisterMessage(routeID, canonicalRelayHost, nonceRaw32)
	if err != nil {
		return "", "", "", err
	}
	sig := ed25519.Sign(id.privateKey, msg)
	return routeID, id.PublicKeyBase64(), base64.StdEncoding.EncodeToString(sig), nil
}

func (id *ServerIdentity) SignRelayX25519Binding() (routeID, rpkB64, sigB64 string, err error) {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return "", "", "", invalidArg("server identity is not initialized")
	}
	routeID, err = id.RelayRouteID()
	if err != nil {
		return "", "", "", err
	}
	xPriv, err := id.DeriveRelayStaticX25519()
	if err != nil {
		return "", "", "", err
	}
	rpk := xPriv.PublicKey().Bytes()
	msg, err := relayproto.BuildX25519BindingMessage(routeID, rpk)
	if err != nil {
		return "", "", "", err
	}
	sig := ed25519.Sign(id.privateKey, msg)
	return routeID, base64.StdEncoding.EncodeToString(rpk), base64.StdEncoding.EncodeToString(sig), nil
}

func VerifyRelayX25519Binding(pub ed25519.PublicKey, routeID, rpkB64, sigB64 string) error {
	if len(pub) != ed25519.PublicKeySize {
		return invalidArg("ed25519 public key must be 32 bytes")
	}
	rpk, err := base64.StdEncoding.DecodeString(rpkB64)
	if err != nil || len(rpk) != 32 {
		return invalidArg("invalid relay x25519 public key encoding")
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return invalidArg("invalid relay binding signature encoding")
	}
	if err := relayproto.VerifyX25519BindingSignature(pub, routeID, rpk, sig); err != nil {
		return invalidArg(err.Error())
	}
	return nil
}

func (id *ServerIdentity) SignGlobalConfigEnvelope(payload []byte) ([]byte, error) {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return nil, invalidArg("server identity is not initialized")
	}
	const domainPrefix = "aura-config-global-v1\x00"
	if !strings.HasPrefix(string(payload), domainPrefix) {
		return nil, invalidArg("payload does not carry global config envelope domain prefix")
	}
	return ed25519.Sign(id.privateKey, payload), nil
}

func (id *ServerIdentity) SignImageProvenance(payload []byte) ([]byte, error) {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return nil, invalidArg("server identity is not initialized")
	}
	const domainPrefix = "aura-image-provenance-v1\x00"
	if !strings.HasPrefix(string(payload), domainPrefix) {
		return nil, invalidArg("payload does not carry image provenance domain prefix")
	}
	return ed25519.Sign(id.privateKey, payload), nil
}

func VerifyImageProvenance(pub ed25519.PublicKey, payload, sig []byte) bool {
	const domainPrefix = "aura-image-provenance-v1\x00"
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	if !strings.HasPrefix(string(payload), domainPrefix) {
		return false
	}
	return ed25519.Verify(pub, payload, sig)
}

func CanonicalPublicBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", invalidArg("public_base_url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", invalidArg("public_base_url is invalid")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", invalidArg("public_base_url must use https or http")
	}
	if u.Host == "" || strings.TrimSpace(u.Hostname()) == "" {
		return "", invalidArg("public_base_url must include a host")
	}
	if u.User != nil {
		return "", invalidArg("public_base_url must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", invalidArg("public_base_url must not contain query or fragment")
	}
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	host := hostname
	if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	if port != "" {
		host += ":" + port
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	return scheme + "://" + host + path, nil
}

func ValidateIdentityNonce(nonceHex string) ([]byte, error) {
	if len(nonceHex) < minIdentityNonceHexLen || len(nonceHex) > maxIdentityNonceHexLen || len(nonceHex)%2 != 0 {
		return nil, invalidArg("nonce must be 16 to 64 lowercase hex characters")
	}
	for i := range len(nonceHex) {
		c := nonceHex[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return nil, invalidArg("nonce must be lowercase hex")
		}
	}
	raw, err := hex.DecodeString(nonceHex)
	if err != nil {
		return nil, invalidArg("nonce is not valid hex")
	}
	return raw, nil
}

func buildIdentityChallengeMessage(nonceBytes []byte, canonicalURL string) ([]byte, error) {
	if strings.ContainsRune(canonicalURL, 0) {
		return nil, invalidArg("canonical url must not contain null bytes")
	}
	msg := make([]byte, 0, len(identityChallengePref)+1+len(nonceBytes)+1+len(canonicalURL))
	msg = append(msg, identityChallengePref...)
	msg = append(msg, 0)
	msg = append(msg, nonceBytes...)
	msg = append(msg, 0)
	msg = append(msg, canonicalURL...)
	return msg, nil
}

func (id *ServerIdentity) Sign(payload []byte) []byte {
	if id == nil || len(id.privateKey) != ed25519.PrivateKeySize {
		return nil
	}
	return ed25519.Sign(id.privateKey, payload)
}

func (id *ServerIdentity) SignIdentityChallenge(nonceHex, rawBaseURL string) (IdentityProof, error) {
	if id == nil {
		return IdentityProof{}, invalidArg("server identity is not initialized")
	}
	nonceBytes, err := ValidateIdentityNonce(nonceHex)
	if err != nil {
		return IdentityProof{}, err
	}
	canonicalURL, err := CanonicalPublicBaseURL(rawBaseURL)
	if err != nil {
		return IdentityProof{}, err
	}
	msg, err := buildIdentityChallengeMessage(nonceBytes, canonicalURL)
	if err != nil {
		return IdentityProof{}, err
	}
	sig := ed25519.Sign(id.privateKey, msg)
	relayRouteID, relayRPKB64, relayBindSigB64, err := id.SignRelayX25519Binding()
	if err != nil {
		return IdentityProof{}, err
	}
	return IdentityProof{
		ProtocolVersion:          ProtocolVersion,
		Fingerprint:              id.fp,
		PublicKeyEd25519:         id.PublicKeyBase64(),
		PublicBaseURL:            canonicalURL,
		Nonce:                    nonceHex,
		Signature:                base64.StdEncoding.EncodeToString(sig),
		RelayRouteID:             relayRouteID,
		RelayStaticX25519B64:     relayRPKB64,
		RelayBindingSignatureB64: relayBindSigB64,
	}, nil
}

func VerifyIdentityChallenge(pub ed25519.PublicKey, nonceHex, rawBaseURL, sigB64 string) error {
	if len(pub) != ed25519.PublicKeySize {
		return invalidArg("ed25519 public key must be 32 bytes")
	}
	nonceBytes, err := ValidateIdentityNonce(nonceHex)
	if err != nil {
		return err
	}
	canonicalURL, err := CanonicalPublicBaseURL(rawBaseURL)
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return invalidArg("invalid identity signature encoding")
	}
	msg, err := buildIdentityChallengeMessage(nonceBytes, canonicalURL)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, msg, sig) {
		return invalidArg("identity signature verification failed")
	}
	return nil
}

func pairingCredAAD(requestID, deviceID string) []byte {
	aad := make([]byte, 0, len(requestID)+1+len(deviceID))
	aad = append(aad, requestID...)
	aad = append(aad, 0)
	aad = append(aad, deviceID...)
	return aad
}

func (id *ServerIdentity) EncryptPairingCredential(requestID, deviceID, plaintext string) (string, error) {
	if id == nil || len(id.aeadKey) != 32 {
		return "", invalidArg("server identity is not initialized")
	}
	if requestID == "" || deviceID == "" || plaintext == "" {
		return "", invalidArg("request_id, device_id, and credential are required")
	}
	block, err := aes.NewCipher(id.aeadKey)
	if err != nil {
		return "", fmt.Errorf("create pairing cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create pairing gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate pairing nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), pairingCredAAD(requestID, deviceID))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (id *ServerIdentity) DecryptPairingCredential(requestID, deviceID, ciphertextB64 string) (string, error) {
	if id == nil || len(id.aeadKey) != 32 {
		return "", invalidArg("server identity is not initialized")
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		return "", fmt.Errorf("decode pairing credential: %w", err)
	}
	block, err := aes.NewCipher(id.aeadKey)
	if err != nil {
		return "", fmt.Errorf("create pairing cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create pairing gcm: %w", err)
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return "", errors.New("encrypted pairing credential is truncated")
	}
	nonce := raw[:gcm.NonceSize()]
	ciphertext := raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, pairingCredAAD(requestID, deviceID))
	if err != nil {
		return "", fmt.Errorf("decrypt pairing credential: %w", err)
	}
	return string(plain), nil
}
