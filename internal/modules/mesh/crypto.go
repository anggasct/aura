package mesh

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
)

const (
	SigAlgEd25519   = "ed25519"
	SigAlgECDSAP256 = "ecdsa_p256"
	SigAlgMLDSA65   = "ml_dsa_65"

	KEMAlgX25519         = "x25519"
	KEMAlgX25519MLKEM768 = "x25519_ml_kem_768"

	CryptoSuiteX25519AES256GCM = "x25519-hkdf-sha256-aes256gcm"
	EnvelopeVersionV1          = "mesh-envelope.v1"

	relayGroupHKDFInfo = "aura-mesh-relay-group-v1"
	relayAuthHKDFInfo  = "aura-mesh-relay-auth-v1"
	blobKeyHKDFInfo    = "aura-mesh-blob-v1"
	epochWrapHKDFInfo  = "aura-mesh-epoch-wrap-v1"

	keySizeBytes   = 32
	saltSizeBytes  = 32
	nonceSizeBytes = 12
)

type SigningSuite interface {
	Algorithm() string
	GenerateKey() (pub, priv []byte, err error)
	ValidatePublicKey(pub []byte) error
	Sign(priv, message []byte) ([]byte, error)
	Verify(pub, message, sig []byte) error
}

type WrappedEpochKey struct {
	KEMAlg          string `json:"kem_alg"`
	KEMEphemeralPub string `json:"kem_ephemeral_pub_b64"`
	KDFSalt         string `json:"kdf_salt_b64"`
	WrapNonce       string `json:"wrap_nonce_b64"`
	Ciphertext      string `json:"ciphertext_b64"`
}

type KEMSuite interface {
	Algorithm() string
	CryptoSuiteName() string
	GenerateKey() (pub, priv []byte, err error)
	ValidatePublicKey(pub []byte) error
	WrapKey(recipientPub, epochKey, aad []byte) (WrappedEpochKey, error)
	UnwrapKey(recipientPriv []byte, wrapped *WrappedEpochKey, aad []byte) ([]byte, error)
}

type CryptoRegistry struct {
	mu      sync.RWMutex
	signing map[string]SigningSuite
	kem     map[string]KEMSuite
}

func NewDefaultCryptoRegistry() *CryptoRegistry {
	reg := &CryptoRegistry{
		signing: make(map[string]SigningSuite),
		kem:     make(map[string]KEMSuite),
	}
	reg.signing[SigAlgEd25519] = ed25519Suite{}
	reg.signing[SigAlgECDSAP256] = ecdsaP256Suite{}
	reg.kem[KEMAlgX25519] = x25519KEMSuite{}
	return reg
}

func (r *CryptoRegistry) RegisterSigningSuite(suite SigningSuite) error {
	if r == nil || suite == nil || strings.TrimSpace(suite.Algorithm()) == "" {
		return errorf(ErrorCodeInvalidArgument, "signing suite and algorithm must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.signing[suite.Algorithm()] = suite
	return nil
}

func (r *CryptoRegistry) RegisterKEMSuite(suite KEMSuite) error {
	if r == nil || suite == nil || strings.TrimSpace(suite.Algorithm()) == "" {
		return errorf(ErrorCodeInvalidArgument, "KEM suite and algorithm must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kem[suite.Algorithm()] = suite
	return nil
}

func (r *CryptoRegistry) SigningSuite(alg string) (SigningSuite, error) {
	if r == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "crypto registry must not be nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	suite, ok := r.signing[alg]
	if !ok {
		return nil, errorf(ErrorCodeUnsupportedSuite, "unsupported signing algorithm %q", alg)
	}
	return suite, nil
}

func (r *CryptoRegistry) KEMSuite(alg string) (KEMSuite, error) {
	if r == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "crypto registry must not be nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	suite, ok := r.kem[alg]
	if !ok {
		return nil, errorf(ErrorCodeUnsupportedSuite, "unsupported KEM algorithm %q", alg)
	}
	return suite, nil
}

type ed25519Suite struct{}

func (ed25519Suite) Algorithm() string { return SigAlgEd25519 }

func (ed25519Suite) GenerateKey() (pub, priv []byte, err error) {
	pub, priv, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate ed25519 keypair", err)
	}
	return pub, priv, nil
}

func (ed25519Suite) ValidatePublicKey(pub []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return errorf(ErrorCodeInvalidArgument, "invalid ed25519 public key length")
	}
	return nil
}

func (ed25519Suite) Sign(priv, message []byte) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid ed25519 private key length")
	}
	return ed25519.Sign(ed25519.PrivateKey(priv), message), nil
}

func (ed25519Suite) Verify(pub, message, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return errorf(ErrorCodeVerificationFailed, "invalid ed25519 public key length")
	}
	if len(sig) != ed25519.SignatureSize {
		return errorf(ErrorCodeVerificationFailed, "invalid ed25519 signature length")
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), message, sig) {
		return errorf(ErrorCodeVerificationFailed, "ed25519 signature verification failed")
	}
	return nil
}

type ecdsaP256Suite struct{}

func (ecdsaP256Suite) Algorithm() string { return SigAlgECDSAP256 }

func (ecdsaP256Suite) GenerateKey() (pub, priv []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate ecdsa p256 keypair", err)
	}
	privBytes, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to marshal ecdsa p256 private key", err)
	}
	pubBytes, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to marshal ecdsa p256 public key", err)
	}
	return pubBytes, privBytes, nil
}

func (ecdsaP256Suite) ValidatePublicKey(pub []byte) error {
	parsed, err := x509.ParsePKIXPublicKey(pub)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid ecdsa p256 public key", err)
	}
	if _, ok := parsed.(*ecdsa.PublicKey); !ok {
		return errorf(ErrorCodeInvalidArgument, "public key is not ecdsa")
	}
	return nil
}

func (ecdsaP256Suite) Sign(priv, message []byte) ([]byte, error) {
	key, err := x509.ParseECPrivateKey(priv)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid ecdsa p256 private key", err)
	}
	digest := sha256.Sum256(message)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "ecdsa p256 signing failed", err)
	}
	return sig, nil
}

func (ecdsaP256Suite) Verify(pub, message, sig []byte) error {
	parsed, err := x509.ParsePKIXPublicKey(pub)
	if err != nil {
		return wrapError(ErrorCodeVerificationFailed, "invalid ecdsa p256 public key", err)
	}
	ecPub, ok := parsed.(*ecdsa.PublicKey)
	if !ok {
		return errorf(ErrorCodeVerificationFailed, "public key is not ecdsa")
	}
	digest := sha256.Sum256(message)
	if !ecdsa.VerifyASN1(ecPub, digest[:], sig) {
		return errorf(ErrorCodeVerificationFailed, "ecdsa p256 signature verification failed")
	}
	return nil
}

type x25519KEMSuite struct{}

func (x25519KEMSuite) Algorithm() string       { return KEMAlgX25519 }
func (x25519KEMSuite) CryptoSuiteName() string { return CryptoSuiteX25519AES256GCM }

func (x25519KEMSuite) GenerateKey() (pub, priv []byte, err error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate x25519 keypair", err)
	}
	return key.PublicKey().Bytes(), key.Bytes(), nil
}

func (x25519KEMSuite) ValidatePublicKey(pub []byte) error {
	if _, err := ecdh.X25519().NewPublicKey(pub); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid x25519 public key", err)
	}
	return nil
}

func (x25519KEMSuite) WrapKey(recipientPub, epochKey, aad []byte) (WrappedEpochKey, error) {
	if len(epochKey) != keySizeBytes {
		return WrappedEpochKey{}, errorf(ErrorCodeCryptoFailed, "invalid epoch key length")
	}
	pub, err := ecdh.X25519().NewPublicKey(recipientPub)
	if err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "invalid recipient x25519 public key", err)
	}
	ephemeral, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "failed to generate ephemeral x25519 key", err)
	}
	shared, err := ephemeral.ECDH(pub)
	if err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "failed to derive x25519 shared secret", err)
	}
	ephPub := ephemeral.PublicKey().Bytes()
	salt := make([]byte, saltSizeBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "failed to generate wrap salt", err)
	}
	kek, err := hkdf.Key(sha256.New, shared, salt, epochWrapHKDFInfo, keySizeBytes)
	if err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "failed to derive KEK", err)
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	nonce := make([]byte, nonceSizeBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return WrappedEpochKey{}, wrapError(ErrorCodeCryptoFailed, "failed to generate wrap nonce", err)
	}
	fullAAD := make([]byte, 0, len(aad)+len(ephPub))
	fullAAD = append(fullAAD, aad...)
	fullAAD = append(fullAAD, ephPub...)
	sealed := gcm.Seal(nil, nonce, epochKey, fullAAD)
	return WrappedEpochKey{
		KEMAlg:          KEMAlgX25519,
		KEMEphemeralPub: base64.StdEncoding.EncodeToString(ephPub),
		KDFSalt:         base64.StdEncoding.EncodeToString(salt),
		WrapNonce:       base64.StdEncoding.EncodeToString(nonce),
		Ciphertext:      base64.StdEncoding.EncodeToString(sealed),
	}, nil
}

func (x25519KEMSuite) UnwrapKey(recipientPriv []byte, wrapped *WrappedEpochKey, aad []byte) ([]byte, error) {
	if wrapped == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "wrapped epoch key must not be nil")
	}
	priv, err := ecdh.X25519().NewPrivateKey(recipientPriv)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid recipient x25519 private key", err)
	}
	ephPubBytes, err := base64.StdEncoding.DecodeString(wrapped.KEMEphemeralPub)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid ephemeral public key encoding", err)
	}
	ephPub, err := ecdh.X25519().NewPublicKey(ephPubBytes)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid ephemeral x25519 public key", err)
	}
	salt, err := base64.StdEncoding.DecodeString(wrapped.KDFSalt)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid wrap salt encoding", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(wrapped.WrapNonce)
	if err != nil || len(nonce) != nonceSizeBytes {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid wrap nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(wrapped.Ciphertext)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid wrapped ciphertext encoding", err)
	}
	shared, err := priv.ECDH(ephPub)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to derive x25519 shared secret", err)
	}
	kek, err := hkdf.Key(sha256.New, shared, salt, epochWrapHKDFInfo, keySizeBytes)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to derive KEK", err)
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	fullAAD := make([]byte, 0, len(aad)+len(ephPubBytes))
	fullAAD = append(fullAAD, aad...)
	fullAAD = append(fullAAD, ephPubBytes...)
	plain, err := gcm.Open(nil, nonce, ct, fullAAD)
	if err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "failed to unwrap epoch key", err)
	}
	if len(plain) != keySizeBytes {
		return nil, errorf(ErrorCodeVerificationFailed, "unwrapped epoch key has invalid length")
	}
	return plain, nil
}

func GenerateRandomKey() ([]byte, error) {
	key := make([]byte, keySizeBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to generate random key", err)
	}
	return key, nil
}

func DeriveRelayGroupID(groupRootSecret []byte, ownerID string) (string, error) {
	if len(groupRootSecret) < 16 || strings.TrimSpace(ownerID) == "" {
		return "", errorf(ErrorCodeInvalidArgument, "group root secret (>=16 bytes) and owner_id are required")
	}
	derived, err := hkdf.Key(sha256.New, groupRootSecret, []byte(ownerID), relayGroupHKDFInfo, keySizeBytes)
	if err != nil {
		return "", wrapError(ErrorCodeCryptoFailed, "failed to derive relay group id", err)
	}
	return hex.EncodeToString(derived), nil
}

func DeriveRelayAuthKey(groupRootSecret []byte, ownerID string) ([]byte, error) {
	if len(groupRootSecret) < 16 || strings.TrimSpace(ownerID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "group root secret (>=16 bytes) and owner_id are required")
	}
	derived, err := hkdf.Key(sha256.New, groupRootSecret, []byte(ownerID), relayAuthHKDFInfo, keySizeBytes)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to derive relay auth key", err)
	}
	return derived, nil
}

func ComputeRelayRequestHMAC(relayAuthKey []byte, relayGroupID, method, path, timestamp, bodySHA256 string) string {
	mac := hmac.New(sha256.New, relayAuthKey)
	_, _ = mac.Write(lengthPrefixedBytes(relayGroupID, strings.ToUpper(method), path, timestamp, bodySHA256))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifyRelayRequestHMAC(relayAuthKey []byte, relayGroupID, method, path, timestamp, bodySHA256, providedMAC string) bool {
	expected := ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, method, path, timestamp, bodySHA256)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(providedMAC)) == 1
}

func DeriveBlobKey(epochKey []byte, blobSHA256 string) ([]byte, error) {
	if len(epochKey) != keySizeBytes || strings.TrimSpace(blobSHA256) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "epoch key and blob_sha256 are required")
	}
	key, err := hkdf.Key(sha256.New, epochKey, []byte(blobSHA256), blobKeyHKDFInfo, keySizeBytes)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to derive blob key", err)
	}
	return key, nil
}

func DeriveBlobRelayAddress(relayAuthKey []byte, blobSHA256 string) string {
	mac := hmac.New(sha256.New, relayAuthKey)
	_, _ = mac.Write([]byte(blobSHA256))
	return hex.EncodeToString(mac.Sum(nil))
}

// PadPayload frames plaintext as uint32_be(len(payload)) || payload || zero_pad
// padded to a multiple of bucketBytes before AEAD encryption.
func PadPayload(payload []byte, bucketBytes int) ([]byte, error) {
	if bucketBytes < 256 {
		return nil, errorf(ErrorCodeInvalidArgument, "pad bucket bytes must be at least 256")
	}
	n := len(payload)
	if n < 0 || n > math.MaxUint32-4 {
		return nil, errorf(ErrorCodeFrameTooLarge, "payload too large to frame")
	}
	rawLen := 4 + n
	paddedLen := ((rawLen + bucketBytes - 1) / bucketBytes) * bucketBytes
	out := make([]byte, paddedLen)
	out[0] = byte((n >> 24) & 0xff)
	out[1] = byte((n >> 16) & 0xff)
	out[2] = byte((n >> 8) & 0xff)
	out[3] = byte(n & 0xff)
	copy(out[4:], payload)
	return out, nil
}

func UnpadPayload(framed []byte) ([]byte, error) {
	if len(framed) < 4 {
		return nil, errorf(ErrorCodeVerificationFailed, "padded payload too short")
	}
	payloadLen := int(binary.BigEndian.Uint32(framed[:4]))
	if payloadLen < 0 || 4+payloadLen > len(framed) {
		return nil, errorf(ErrorCodeVerificationFailed, "invalid length prefix in padded payload")
	}
	var padOr byte
	for _, b := range framed[4+payloadLen:] {
		padOr |= b
	}
	if padOr != 0 {
		return nil, errorf(ErrorCodeVerificationFailed, "non-zero padding byte detected")
	}
	out := make([]byte, payloadLen)
	copy(out, framed[4:4+payloadLen])
	return out, nil
}

type Envelope struct {
	Version       string `json:"version"`
	RelayGroupID  string `json:"relay_group_id"`
	SenderNodeID  string `json:"sender_node_id"`
	KeyEpoch      int64  `json:"key_epoch"`
	SenderSeq     int64  `json:"sender_seq"`
	NonceB64      string `json:"nonce_b64"`
	CiphertextB64 string `json:"ciphertext_b64"`
}

// lengthPrefixedBytes encodes fields unambiguously as "<len>:<value>|..." so
// arbitrary characters (including NUL bytes) can never collide across boundaries.
func lengthPrefixedBytes(parts ...string) []byte {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(strconv.Itoa(len(p)))
		b.WriteByte(':')
		b.WriteString(p)
		b.WriteByte('|')
	}
	return []byte(b.String())
}

func buildEnvelopeAAD(version, relayGroupID, senderNodeID string, keyEpoch, senderSeq int64) []byte {
	return lengthPrefixedBytes(version, relayGroupID, senderNodeID, strconv.FormatInt(keyEpoch, 10), strconv.FormatInt(senderSeq, 10))
}

func SealEnvelope(epochKey []byte, relayGroupID, senderNodeID string, keyEpoch, senderSeq int64, plaintext []byte, padBucketBytes int) (*Envelope, error) {
	if len(epochKey) != keySizeBytes {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid epoch key length")
	}
	if strings.TrimSpace(relayGroupID) == "" || strings.TrimSpace(senderNodeID) == "" || keyEpoch < 1 || senderSeq < 1 {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid envelope metadata")
	}
	padded, err := PadPayload(plaintext, padBucketBytes)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(epochKey)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	nonce := make([]byte, nonceSizeBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to generate envelope nonce", err)
	}
	aad := buildEnvelopeAAD(EnvelopeVersionV1, relayGroupID, senderNodeID, keyEpoch, senderSeq)
	ct := gcm.Seal(nil, nonce, padded, aad)
	return &Envelope{
		Version:       EnvelopeVersionV1,
		RelayGroupID:  relayGroupID,
		SenderNodeID:  senderNodeID,
		KeyEpoch:      keyEpoch,
		SenderSeq:     senderSeq,
		NonceB64:      base64.StdEncoding.EncodeToString(nonce),
		CiphertextB64: base64.StdEncoding.EncodeToString(ct),
	}, nil
}

func OpenEnvelope(epochKey []byte, expectedRelayGroupID string, env *Envelope) ([]byte, error) {
	if env == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "envelope must not be nil")
	}
	if env.Version != EnvelopeVersionV1 {
		return nil, errorf(ErrorCodeVerificationFailed, "unsupported envelope version %q", env.Version)
	}
	if expectedRelayGroupID != "" && env.RelayGroupID != expectedRelayGroupID {
		return nil, errorf(ErrorCodeVerificationFailed, "envelope relay_group_id mismatch")
	}
	if len(epochKey) != keySizeBytes {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid epoch key length")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.NonceB64)
	if err != nil || len(nonce) != nonceSizeBytes {
		return nil, errorf(ErrorCodeVerificationFailed, "invalid envelope nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(env.CiphertextB64)
	if err != nil {
		return nil, errorf(ErrorCodeVerificationFailed, "invalid envelope ciphertext encoding")
	}
	block, err := aes.NewCipher(epochKey)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	aad := buildEnvelopeAAD(env.Version, env.RelayGroupID, env.SenderNodeID, env.KeyEpoch, env.SenderSeq)
	padded, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "envelope AEAD authentication failed", err)
	}
	return UnpadPayload(padded)
}

func SealBlob(epochKey []byte, blobSHA256 string, plaintext []byte, padBucketBytes int) ([]byte, error) {
	key, err := DeriveBlobKey(epochKey, blobSHA256)
	if err != nil {
		return nil, err
	}
	padded, err := PadPayload(plaintext, padBucketBytes)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	nonce := make([]byte, nonceSizeBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to generate blob nonce", err)
	}
	aad := lengthPrefixedBytes(blobKeyHKDFInfo, blobSHA256)
	ct := gcm.Seal(nonce, nonce, padded, aad)
	return ct, nil
}

func OpenBlob(epochKey []byte, expectedBlobSHA256 string, sealed []byte) ([]byte, error) {
	if len(sealed) <= nonceSizeBytes {
		return nil, errorf(ErrorCodeVerificationFailed, "sealed blob too short")
	}
	key, err := DeriveBlobKey(epochKey, expectedBlobSHA256)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	nonce := sealed[:nonceSizeBytes]
	ct := sealed[nonceSizeBytes:]
	aad := lengthPrefixedBytes(blobKeyHKDFInfo, expectedBlobSHA256)
	padded, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "blob AEAD authentication failed", err)
	}
	plain, err := UnpadPayload(padded)
	if err != nil {
		return nil, err
	}
	actualSum := sha256Hex(plain)
	if subtle.ConstantTimeCompare([]byte(actualSum), []byte(expectedBlobSHA256)) != 1 {
		return nil, errorf(ErrorCodeVerificationFailed, "decrypted blob digest mismatch")
	}
	return plain, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalEpochWrapAAD(ownerID, relayGroupID, recipientNodeID string, epoch int64) []byte {
	return lengthPrefixedBytes(epochWrapHKDFInfo, ownerID, relayGroupID, recipientNodeID, strconv.FormatInt(epoch, 10))
}

func CanonicalRevokePayload(ownerID, revokedNodeID string, newKeyEpoch int64, createdAt string) []byte {
	return lengthPrefixedBytes("mesh.peers-revoke.v1", ownerID, revokedNodeID, strconv.FormatInt(newKeyEpoch, 10), createdAt)
}

func CanonicalLeasePayload(ownerID, leaderNodeID string, fencingEpoch int64, leaseExpiresAt string) []byte {
	return lengthPrefixedBytes("mesh.leader-lease.v1", ownerID, leaderNodeID, strconv.FormatInt(fencingEpoch, 10), leaseExpiresAt)
}

func CanonicalCausalPayload(entry *CausalEntry) ([]byte, error) {
	if entry == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "causal entry must not be nil")
	}
	parents := entry.ParentIDs
	if parents == nil {
		parents = []string{}
	}
	parentsJSON, err := json.Marshal(parents)
	if err != nil {
		return nil, err
	}
	return lengthPrefixedBytes(
		"mesh.causal.v1",
		entry.EntryID,
		entry.OwnerID,
		entry.OriginNodeID,
		strconv.FormatInt(entry.SenderSeq, 10),
		strconv.FormatInt(entry.KeyEpoch, 10),
		entry.HLCTS,
		entry.StreamKind,
		entry.PayloadBlobRef,
		entry.PayloadSHA256,
		string(parentsJSON),
	), nil
}

func CanonicalKeyEpochPayload(ownerID string, epoch int64, cryptoSuite, rotatedByNodeID, wrappedKeysJSON, createdAt string) []byte {
	return lengthPrefixedBytes(
		"mesh.key-epoch.v1",
		ownerID,
		strconv.FormatInt(epoch, 10),
		cryptoSuite,
		rotatedByNodeID,
		wrappedKeysJSON,
		createdAt,
	)
}

func formatDigest(parts ...string) string {
	return sha256Hex(lengthPrefixedBytes(parts...))
}
