package archive

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	SigAlgEd25519                 = "ed25519"
	EncAlgNone                    = "none"
	EncAlgX25519HKDFAES256GCM     = "x25519-hkdf-sha256-aes256gcm"
	KDFAlgHKDFSHA256              = "hkdf-sha256"
	dekSizeBytes                  = 32
	kdfSaltSizeBytes              = 32
	gcmNonceSize                  = 12
	gcmTagSize                    = 16
	wrapHKDFInfo                  = "aura-archive.v1/dek-wrap"
	keyFileMode               int = 0o600
	keyDirMode                int = 0o700
	maxKeyFileBytes               = 64 * 1024
)

type WrappedDEK struct {
	KEMEphemeralPub []byte
	KEMCiphertext   []byte
	KDFSalt         []byte
	WrapNonce       []byte
	Ciphertext      []byte
}

type SigningSuite interface {
	Algorithm() string
	GenerateKey() (pub []byte, priv []byte, err error)
	Sign(priv []byte, message []byte) ([]byte, error)
	Verify(pub []byte, message []byte, sig []byte) error
}

type EncryptionSuite interface {
	Algorithm() string
	KDFAlgorithm() string
	GenerateKey() (pub []byte, priv []byte, err error)
	WrapDEK(recipientPub []byte, dek []byte) (WrappedDEK, error)
	UnwrapDEK(recipientPriv []byte, wrapped *WrappedDEK) ([]byte, error)
	SealChunks(dek []byte, headerAAD []byte, baseNonce []byte, chunkSize int, plaintext []byte) ([]byte, error)
	OpenChunks(dek []byte, headerAAD []byte, baseNonce []byte, chunkSize int, ciphertext []byte) ([]byte, error)
}

type CryptoRegistry struct {
	mu      sync.RWMutex
	signing map[string]SigningSuite
	enc     map[string]EncryptionSuite
}

func NewDefaultCryptoRegistry() *CryptoRegistry {
	reg := &CryptoRegistry{
		signing: make(map[string]SigningSuite),
		enc:     make(map[string]EncryptionSuite),
	}
	reg.signing[SigAlgEd25519] = ed25519Suite{}
	reg.enc[EncAlgX25519HKDFAES256GCM] = x25519AESGCMSuite{}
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

func (r *CryptoRegistry) RegisterEncryptionSuite(suite EncryptionSuite) error {
	if r == nil || suite == nil || strings.TrimSpace(suite.Algorithm()) == "" {
		return errorf(ErrorCodeInvalidArgument, "encryption suite and algorithm must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enc[suite.Algorithm()] = suite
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

func (r *CryptoRegistry) EncryptionSuite(alg string) (EncryptionSuite, error) {
	if r == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "crypto registry must not be nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	suite, ok := r.enc[alg]
	if !ok {
		return nil, errorf(ErrorCodeUnsupportedSuite, "unsupported encryption algorithm %q", alg)
	}
	return suite, nil
}

type ed25519Suite struct{}

func (ed25519Suite) Algorithm() string {
	return SigAlgEd25519
}

func (ed25519Suite) GenerateKey() (pub, priv []byte, err error) {
	pub, priv, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate ed25519 keypair", err)
	}
	return pub, priv, nil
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

type x25519AESGCMSuite struct{}

func (x25519AESGCMSuite) Algorithm() string {
	return EncAlgX25519HKDFAES256GCM
}

func (x25519AESGCMSuite) KDFAlgorithm() string {
	return KDFAlgHKDFSHA256
}

func (x25519AESGCMSuite) GenerateKey() (pub, priv []byte, err error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate x25519 keypair", err)
	}
	return key.PublicKey().Bytes(), key.Bytes(), nil
}

func (x25519AESGCMSuite) WrapDEK(recipientPub, dek []byte) (WrappedDEK, error) {
	if len(dek) != dekSizeBytes {
		return WrappedDEK{}, errorf(ErrorCodeCryptoFailed, "invalid DEK length")
	}
	pub, err := ecdh.X25519().NewPublicKey(recipientPub)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "invalid recipient x25519 public key", err)
	}
	ephemeral, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "failed to generate ephemeral x25519 key", err)
	}
	shared, err := ephemeral.ECDH(pub)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "failed to derive x25519 shared secret", err)
	}
	ephPub := ephemeral.PublicKey().Bytes()
	salt := make([]byte, kdfSaltSizeBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "failed to generate KDF salt", err)
	}
	kek, err := hkdf.Key(sha256.New, shared, salt, wrapHKDFInfo, dekSizeBytes)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "failed to derive key encryption key", err)
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	wrapNonce := make([]byte, gcmNonceSize)
	if _, err := io.ReadFull(rand.Reader, wrapNonce); err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeCryptoFailed, "failed to generate wrap nonce", err)
	}
	sealed := gcm.Seal(nil, wrapNonce, dek, ephPub)
	return WrappedDEK{
		KEMEphemeralPub: ephPub,
		KDFSalt:         salt,
		WrapNonce:       wrapNonce,
		Ciphertext:      sealed,
	}, nil
}

func (x25519AESGCMSuite) UnwrapDEK(recipientPriv []byte, wrapped *WrappedDEK) ([]byte, error) {
	if wrapped == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "wrapped DEK must not be nil")
	}
	priv, err := ecdh.X25519().NewPrivateKey(recipientPriv)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid recipient x25519 private key", err)
	}
	ephPub, err := ecdh.X25519().NewPublicKey(wrapped.KEMEphemeralPub)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid ephemeral x25519 public key", err)
	}
	shared, err := priv.ECDH(ephPub)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to derive x25519 shared secret", err)
	}
	kek, err := hkdf.Key(sha256.New, shared, wrapped.KDFSalt, wrapHKDFInfo, dekSizeBytes)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to derive key encryption key", err)
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	if len(wrapped.WrapNonce) != gcm.NonceSize() {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid wrap nonce length")
	}
	dek, err := gcm.Open(nil, wrapped.WrapNonce, wrapped.Ciphertext, wrapped.KEMEphemeralPub)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to unwrap DEK", err)
	}
	return dek, nil
}

func (x25519AESGCMSuite) SealChunks(dek, headerAAD, baseNonce []byte, chunkSize int, plaintext []byte) ([]byte, error) {
	return SealAESGCMChunks(dek, headerAAD, baseNonce, chunkSize, plaintext)
}

func (x25519AESGCMSuite) OpenChunks(dek, headerAAD, baseNonce []byte, chunkSize int, ciphertext []byte) ([]byte, error) {
	return OpenAESGCMChunks(dek, headerAAD, baseNonce, chunkSize, ciphertext)
}

func SealAESGCMChunks(dek, headerAAD, baseNonce []byte, chunkSize int, plaintext []byte) ([]byte, error) {
	if len(dek) != dekSizeBytes {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid DEK length")
	}
	if chunkSize <= 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "chunk size must be positive")
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	if len(baseNonce) != gcm.NonceSize() {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid base nonce length")
	}

	var out bytes.Buffer
	totalLen := len(plaintext)
	if totalLen == 0 {
		nonce := deriveChunkNonce(baseNonce, 0)
		aad := deriveChunkAAD(headerAAD, 0, true)
		sealed := gcm.Seal(nil, nonce, nil, aad)
		out.Write(sealed)
		return out.Bytes(), nil
	}

	var chunkIdx uint64
	for offset := 0; offset < totalLen; offset += chunkSize {
		end := min(offset+chunkSize, totalLen)
		isFinal := end == totalLen
		nonce := deriveChunkNonce(baseNonce, chunkIdx)
		aad := deriveChunkAAD(headerAAD, chunkIdx, isFinal)
		sealed := gcm.Seal(nil, nonce, plaintext[offset:end], aad)
		out.Write(sealed)
		chunkIdx++
	}
	return out.Bytes(), nil
}

func OpenAESGCMChunks(dek, headerAAD, baseNonce []byte, chunkSize int, ciphertext []byte) ([]byte, error) {
	if len(dek) != dekSizeBytes {
		return nil, errorf(ErrorCodeCryptoFailed, "invalid DEK length")
	}
	if chunkSize <= 0 {
		return nil, errorf(ErrorCodeVerificationFailed, "invalid chunk size")
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}
	if len(baseNonce) != gcm.NonceSize() {
		return nil, errorf(ErrorCodeVerificationFailed, "invalid base nonce length")
	}
	if len(ciphertext) < gcmTagSize {
		return nil, errorf(ErrorCodeVerificationFailed, "encrypted payload is truncated")
	}

	encChunkSize := chunkSize + gcmTagSize
	var out bytes.Buffer
	var chunkIdx uint64
	for offset := 0; offset < len(ciphertext); offset += encChunkSize {
		end := min(offset+encChunkSize, len(ciphertext))
		isFinal := end == len(ciphertext)
		chunk := ciphertext[offset:end]
		if len(chunk) < gcmTagSize {
			return nil, errorf(ErrorCodeVerificationFailed, "encrypted chunk is truncated")
		}
		nonce := deriveChunkNonce(baseNonce, chunkIdx)
		aad := deriveChunkAAD(headerAAD, chunkIdx, isFinal)
		plain, err := gcm.Open(nil, nonce, chunk, aad)
		if err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "failed to authenticate encrypted archive chunk", err)
		}
		out.Write(plain)
		chunkIdx++
	}
	return out.Bytes(), nil
}

func deriveChunkNonce(baseNonce []byte, chunkIdx uint64) []byte {
	nonce := make([]byte, len(baseNonce))
	copy(nonce, baseNonce)
	var idxBuf [8]byte
	binary.BigEndian.PutUint64(idxBuf[:], chunkIdx)
	start := len(nonce) - 8
	for i := range 8 {
		nonce[start+i] ^= idxBuf[i]
	}
	return nonce
}

func deriveChunkAAD(headerAAD []byte, chunkIdx uint64, isFinal bool) []byte {
	aad := make([]byte, 0, len(headerAAD)+9)
	aad = append(aad, headerAAD...)
	var idxBuf [8]byte
	binary.BigEndian.PutUint64(idxBuf[:], chunkIdx)
	aad = append(aad, idxBuf[:]...)
	if isFinal {
		aad = append(aad, 1)
	} else {
		aad = append(aad, 0)
	}
	return aad
}

type KeyMaterial struct {
	KeyID          string `json:"key_id"`
	SigAlg         string `json:"sig_alg"`
	SignPublicB64  string `json:"sign_public_b64"`
	SignPrivateB64 string `json:"sign_private_b64"`
	EncAlg         string `json:"enc_alg"`
	EncPublicB64   string `json:"enc_public_b64"`
	EncPrivateB64  string `json:"enc_private_b64"`
	CreatedAt      string `json:"created_at"`
}

type DecodedKey struct {
	KeyID       string
	SigAlg      string
	SignPublic  []byte
	SignPrivate []byte
	EncAlg      string
	EncPublic   []byte
	EncPrivate  []byte
	CreatedAt   string
}

func (k *KeyMaterial) Decode() (DecodedKey, error) {
	if k == nil {
		return DecodedKey{}, errorf(ErrorCodeInvalidArgument, "key material must not be nil")
	}
	signPub, err := base64.StdEncoding.DecodeString(k.SignPublicB64)
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeCryptoFailed, "invalid signing public key encoding", err)
	}
	signPriv, err := base64.StdEncoding.DecodeString(k.SignPrivateB64)
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeCryptoFailed, "invalid signing private key encoding", err)
	}
	encPub, err := base64.StdEncoding.DecodeString(k.EncPublicB64)
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeCryptoFailed, "invalid encryption public key encoding", err)
	}
	encPriv, err := base64.StdEncoding.DecodeString(k.EncPrivateB64)
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeCryptoFailed, "invalid encryption private key encoding", err)
	}
	return DecodedKey{
		KeyID:       k.KeyID,
		SigAlg:      k.SigAlg,
		SignPublic:  signPub,
		SignPrivate: signPriv,
		EncAlg:      k.EncAlg,
		EncPublic:   encPub,
		EncPrivate:  encPriv,
		CreatedAt:   k.CreatedAt,
	}, nil
}

type KeyStore struct {
	dir      string
	registry *CryptoRegistry
	now      func() time.Time
	mu       sync.Mutex
}

type keyRingIndex struct {
	ActiveKeyID string `json:"active_key_id"`
}

func NewKeyStore(dir string, registry *CryptoRegistry, now func() time.Time) (*KeyStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "key directory must not be empty")
	}
	if registry == nil {
		registry = NewDefaultCryptoRegistry()
	}
	if now == nil {
		now = time.Now
	}
	return &KeyStore{dir: dir, registry: registry, now: now}, nil
}

func (s *KeyStore) EnsureActive(sigAlg, encAlg string) (DecodedKey, error) {
	if s == nil {
		return DecodedKey{}, errorf(ErrorCodeInvalidArgument, "key store must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, os.FileMode(keyDirMode)); err != nil {
		return DecodedKey{}, wrapError(ErrorCodeIOFailed, "failed to create key directory", err)
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeIOFailed, "failed to open key directory", err)
	}
	defer func() { _ = root.Close() }()

	if idx, ok, err := readKeyRingIndex(root); err != nil {
		return DecodedKey{}, err
	} else if ok && idx.ActiveKeyID != "" {
		key, loadErr := readKeyFromRoot(root, idx.ActiveKeyID)
		if loadErr != nil {
			return DecodedKey{}, loadErr
		}
		return key, nil
	}
	return s.generateAndStoreLocked(root, sigAlg, encAlg, true)
}

func (s *KeyStore) Generate(sigAlg, encAlg string, activate bool) (DecodedKey, error) {
	if s == nil {
		return DecodedKey{}, errorf(ErrorCodeInvalidArgument, "key store must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, os.FileMode(keyDirMode)); err != nil {
		return DecodedKey{}, wrapError(ErrorCodeIOFailed, "failed to create key directory", err)
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeIOFailed, "failed to open key directory", err)
	}
	defer func() { _ = root.Close() }()
	return s.generateAndStoreLocked(root, sigAlg, encAlg, activate)
}

func (s *KeyStore) Load(keyID string) (DecodedKey, error) {
	if s == nil {
		return DecodedKey{}, errorf(ErrorCodeInvalidArgument, "key store must not be nil")
	}
	if !isSafeKeyID(keyID) {
		return DecodedKey{}, errorf(ErrorCodeInvalidArgument, "invalid key identifier")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DecodedKey{}, errorf(ErrorCodeKeyNotFound, "archive key %q not found", keyID)
		}
		return DecodedKey{}, wrapError(ErrorCodeIOFailed, "failed to open key directory", err)
	}
	defer func() { _ = root.Close() }()
	return readKeyFromRoot(root, keyID)
}

func (s *KeyStore) generateAndStoreLocked(root *os.Root, sigAlg, encAlg string, activate bool) (DecodedKey, error) {
	sigSuite, err := s.registry.SigningSuite(sigAlg)
	if err != nil {
		return DecodedKey{}, err
	}
	encSuite, err := s.registry.EncryptionSuite(encAlg)
	if err != nil {
		return DecodedKey{}, err
	}
	signPub, signPriv, err := sigSuite.GenerateKey()
	if err != nil {
		return DecodedKey{}, err
	}
	encPub, encPriv, err := encSuite.GenerateKey()
	if err != nil {
		return DecodedKey{}, err
	}
	keyID := generateKeyID(signPub, encPub)
	mat := KeyMaterial{
		KeyID:          keyID,
		SigAlg:         sigAlg,
		SignPublicB64:  base64.StdEncoding.EncodeToString(signPub),
		SignPrivateB64: base64.StdEncoding.EncodeToString(signPriv),
		EncAlg:         encAlg,
		EncPublicB64:   base64.StdEncoding.EncodeToString(encPub),
		EncPrivateB64:  base64.StdEncoding.EncodeToString(encPriv),
		CreatedAt:      s.now().UTC().Format(time.RFC3339Nano),
	}
	raw, err := json.Marshal(mat)
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeCryptoFailed, "failed to marshal archive key", err)
	}
	if err := atomicWriteInRoot(s.dir, root, keyFileName(keyID), raw); err != nil {
		return DecodedKey{}, err
	}
	if activate {
		idxRaw, err := json.Marshal(keyRingIndex{ActiveKeyID: keyID})
		if err != nil {
			return DecodedKey{}, wrapError(ErrorCodeCryptoFailed, "failed to marshal keyring index", err)
		}
		if err := atomicWriteInRoot(s.dir, root, "active.json", idxRaw); err != nil {
			return DecodedKey{}, err
		}
	}
	return mat.Decode()
}

func generateKeyID(signPub, encPub []byte) string {
	h := sha256.New()
	_, _ = h.Write(signPub)
	_, _ = h.Write(encPub)
	nonce := make([]byte, 8)
	_, _ = io.ReadFull(rand.Reader, nonce)
	_, _ = h.Write(nonce)
	return "ak_" + hex.EncodeToString(h.Sum(nil)[:12])
}

func isSafeKeyID(keyID string) bool {
	if keyID == "" || len(keyID) > 64 {
		return false
	}
	for i := range len(keyID) {
		c := keyID[i]
		valid := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !valid {
			return false
		}
	}
	return true
}

func keyFileName(keyID string) string {
	return keyID + ".key.json"
}

func readKeyRingIndex(root *os.Root) (keyRingIndex, bool, error) {
	f, err := root.Open("active.json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return keyRingIndex{}, false, nil
		}
		return keyRingIndex{}, false, wrapError(ErrorCodeIOFailed, "failed to read keyring index", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxKeyFileBytes+1))
	if err != nil {
		return keyRingIndex{}, false, wrapError(ErrorCodeIOFailed, "failed to read keyring index", err)
	}
	if len(raw) > maxKeyFileBytes {
		return keyRingIndex{}, false, errorf(ErrorCodeIOFailed, "keyring index exceeds size limit")
	}
	var idx keyRingIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return keyRingIndex{}, false, wrapError(ErrorCodeIOFailed, "failed to parse keyring index", err)
	}
	return idx, true, nil
}

func readKeyFromRoot(root *os.Root, keyID string) (DecodedKey, error) {
	if !isSafeKeyID(keyID) {
		return DecodedKey{}, errorf(ErrorCodeInvalidArgument, "invalid key identifier")
	}
	f, err := root.Open(keyFileName(keyID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DecodedKey{}, errorf(ErrorCodeKeyNotFound, "archive key %q not found", keyID)
		}
		return DecodedKey{}, wrapError(ErrorCodeIOFailed, "failed to read archive key", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxKeyFileBytes+1))
	if err != nil {
		return DecodedKey{}, wrapError(ErrorCodeIOFailed, "failed to read archive key", err)
	}
	if len(raw) > maxKeyFileBytes {
		return DecodedKey{}, errorf(ErrorCodeIOFailed, "archive key file exceeds size limit")
	}
	var mat KeyMaterial
	if err := json.Unmarshal(raw, &mat); err != nil {
		return DecodedKey{}, wrapError(ErrorCodeCryptoFailed, "failed to parse archive key", err)
	}
	return mat.Decode()
}

func atomicWriteInRoot(dir string, root *os.Root, name string, data []byte) error {
	tmpName := name + ".tmp." + randomHex(8)
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(keyFileMode))
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create temporary file", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpName)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return wrapError(ErrorCodeIOFailed, "failed to write file", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return wrapError(ErrorCodeIOFailed, "failed to sync file", err)
	}
	if err := f.Close(); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to close file", err)
	}
	if err := root.Rename(tmpName, name); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to commit file", err)
	}
	cleanup = false
	if err := syncDir(dir); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to sync directory", err)
	}
	return nil
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	if err := os.MkdirAll(dir, os.FileMode(keyDirMode)); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create destination directory", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to open destination directory", err)
	}
	defer func() { _ = root.Close() }()
	return atomicWriteInRoot(dir, root, base, data)
}

func syncDir(dir string) error {
	d, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = io.ReadFull(rand.Reader, b)
	return hex.EncodeToString(b)
}
