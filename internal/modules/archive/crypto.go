package archive

import (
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
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	SigAlgEd25519                        = "ed25519"
	EncAlgNone                           = "none"
	EncAlgX25519HKDFAES256GCMChunked     = "x25519-hkdf-sha256-aes256gcm-chunked"
	KDFAlgHKDFSHA256                     = "hkdf-sha256"
	dekSizeBytes                         = 32
	kdfSaltSizeBytes                     = 32
	gcmNonceSize                         = 12
	payloadNoncePrefixSize               = 8
	gcmTagSize                           = 16
	wrapHKDFInfo                         = "aura-archive.v1/dek-wrap"
	keyFileMode                      int = 0o600
	keyDirMode                       int = 0o700
	maxKeyFileBytes                      = 64 * 1024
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
	GenerateKey() (pub, priv []byte, err error)
	Sign(priv, message []byte) ([]byte, error)
	Verify(pub, message, sig []byte) error
}

type EncryptionSuite interface {
	Algorithm() string
	KDFAlgorithm() string
	PayloadAEADAlgorithm() string
	GenerateKey() (pub, priv []byte, err error)
	WrapDEK(recipientPub, dek, aad []byte) (WrappedDEK, error)
	UnwrapDEK(recipientPriv []byte, wrapped *WrappedDEK, aad []byte) ([]byte, error)
	SealStream(dek []byte, headerPrefixSHA256 [32]byte, noncePrefix []byte, chunkSize int, src io.Reader, dst io.Writer) (ciphertextSHA256 string, err error)
	OpenStream(dek []byte, headerPrefixSHA256 [32]byte, noncePrefix []byte, chunkSize int, src io.Reader, dst io.Writer) error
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
	reg.enc[EncAlgX25519HKDFAES256GCMChunked] = x25519AESGCMSuite{}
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
	return EncAlgX25519HKDFAES256GCMChunked
}

func (x25519AESGCMSuite) KDFAlgorithm() string {
	return KDFAlgHKDFSHA256
}

func (x25519AESGCMSuite) PayloadAEADAlgorithm() string {
	return PayloadAEADAlg
}

func (x25519AESGCMSuite) GenerateKey() (pub, priv []byte, err error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate x25519 keypair", err)
	}
	return key.PublicKey().Bytes(), key.Bytes(), nil
}

func (x25519AESGCMSuite) WrapDEK(recipientPub, dek, aad []byte) (WrappedDEK, error) {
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
	fullAAD := make([]byte, 0, len(aad)+len(ephPub))
	fullAAD = append(fullAAD, aad...)
	fullAAD = append(fullAAD, ephPub...)
	sealed := gcm.Seal(nil, wrapNonce, dek, fullAAD)
	return WrappedDEK{
		KEMEphemeralPub: ephPub,
		KDFSalt:         salt,
		WrapNonce:       wrapNonce,
		Ciphertext:      sealed,
	}, nil
}

func (x25519AESGCMSuite) UnwrapDEK(recipientPriv []byte, wrapped *WrappedDEK, aad []byte) ([]byte, error) {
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
	fullAAD := make([]byte, 0, len(aad)+len(wrapped.KEMEphemeralPub))
	fullAAD = append(fullAAD, aad...)
	fullAAD = append(fullAAD, wrapped.KEMEphemeralPub...)
	dek, err := gcm.Open(nil, wrapped.WrapNonce, wrapped.Ciphertext, fullAAD)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to unwrap DEK", err)
	}
	return dek, nil
}

func (x25519AESGCMSuite) SealStream(dek []byte, headerPrefixSHA256 [32]byte, noncePrefix []byte, chunkSize int, src io.Reader, dst io.Writer) (string, error) {
	return SealAESGCMStream(dek, headerPrefixSHA256, noncePrefix, chunkSize, src, dst)
}

func (x25519AESGCMSuite) OpenStream(dek []byte, headerPrefixSHA256 [32]byte, noncePrefix []byte, chunkSize int, src io.Reader, dst io.Writer) error {
	return OpenAESGCMStream(dek, headerPrefixSHA256, noncePrefix, chunkSize, src, dst)
}

func SealAESGCMStream(dek []byte, headerPrefixSHA256 [32]byte, noncePrefix []byte, chunkSize int, src io.Reader, dst io.Writer) (string, error) {
	if len(dek) != dekSizeBytes {
		return "", errorf(ErrorCodeCryptoFailed, "invalid DEK length")
	}
	if chunkSize < MinChunkSize || chunkSize > MaxChunkSize {
		return "", errorf(ErrorCodeInvalidArgument, "chunk size %d out of bounds [%d..%d]", chunkSize, MinChunkSize, MaxChunkSize)
	}
	if len(noncePrefix) != payloadNoncePrefixSize {
		return "", errorf(ErrorCodeCryptoFailed, "invalid payload nonce prefix length")
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return "", wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}

	hasher := sha256.New()
	mw := io.MultiWriter(dst, hasher)
	buf := make([]byte, chunkSize+1)
	var sealedBuf []byte
	var chunkIdx uint32

	for {
		n, readErr := io.ReadFull(src, buf)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return "", wrapError(ErrorCodeIOFailed, "failed to read plaintext chunk", readErr)
		}
		if n == 0 && chunkIdx > 0 {
			break
		}
		isFinal := n <= chunkSize
		plainLen := n
		var carry byte
		if !isFinal {
			plainLen = chunkSize
			carry = buf[chunkSize]
		}
		nonce := makeChunkNonce(noncePrefix, chunkIdx)
		aad := makeChunkAAD(headerPrefixSHA256, chunkIdx, isFinal)
		sealedBuf = gcm.Seal(sealedBuf[:0], nonce, buf[:plainLen], aad)
		if _, err := mw.Write(sealedBuf); err != nil {
			return "", wrapError(ErrorCodeIOFailed, "failed to write encrypted chunk", err)
		}
		if isFinal {
			break
		}
		if chunkIdx == math.MaxUint32 {
			return "", errorf(ErrorCodeCryptoFailed, "archive exceeds maximum chunk count")
		}
		chunkIdx++
		buf[0] = carry
		rem, remErr := io.ReadFull(src, buf[1:])
		if remErr != nil && !errors.Is(remErr, io.EOF) && !errors.Is(remErr, io.ErrUnexpectedEOF) {
			return "", wrapError(ErrorCodeIOFailed, "failed to read next plaintext chunk", remErr)
		}
		total := 1 + rem
		for {
			isLast := total <= chunkSize
			curLen := total
			var nextCarry byte
			if !isLast {
				curLen = chunkSize
				nextCarry = buf[chunkSize]
			}
			nonce = makeChunkNonce(noncePrefix, chunkIdx)
			aad = makeChunkAAD(headerPrefixSHA256, chunkIdx, isLast)
			sealedBuf = gcm.Seal(sealedBuf[:0], nonce, buf[:curLen], aad)
			if _, err := mw.Write(sealedBuf); err != nil {
				return "", wrapError(ErrorCodeIOFailed, "failed to write encrypted chunk", err)
			}
			if isLast {
				return hex.EncodeToString(hasher.Sum(nil)), nil
			}
			if chunkIdx == math.MaxUint32 {
				return "", errorf(ErrorCodeCryptoFailed, "archive exceeds maximum chunk count")
			}
			chunkIdx++
			buf[0] = nextCarry
			rem, remErr = io.ReadFull(src, buf[1:])
			if remErr != nil && !errors.Is(remErr, io.EOF) && !errors.Is(remErr, io.ErrUnexpectedEOF) {
				return "", wrapError(ErrorCodeIOFailed, "failed to read next plaintext chunk", remErr)
			}
			total = 1 + rem
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func OpenAESGCMStream(dek []byte, headerPrefixSHA256 [32]byte, noncePrefix []byte, chunkSize int, src io.Reader, dst io.Writer) error {
	if len(dek) != dekSizeBytes {
		return errorf(ErrorCodeCryptoFailed, "invalid DEK length")
	}
	if chunkSize < MinChunkSize || chunkSize > MaxChunkSize {
		return errorf(ErrorCodeVerificationFailed, "chunk size %d out of bounds [%d..%d]", chunkSize, MinChunkSize, MaxChunkSize)
	}
	if len(noncePrefix) != payloadNoncePrefixSize {
		return errorf(ErrorCodeVerificationFailed, "invalid payload nonce prefix length")
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return wrapError(ErrorCodeCryptoFailed, "failed to initialize AES cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return wrapError(ErrorCodeCryptoFailed, "failed to initialize AES-GCM", err)
	}

	encChunkSize := chunkSize + gcmTagSize
	buf := make([]byte, encChunkSize+1)
	var plainBuf []byte
	var chunkIdx uint32

	n, readErr := io.ReadFull(src, buf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return wrapError(ErrorCodeIOFailed, "failed to read encrypted chunk", readErr)
	}
	if n < gcmTagSize {
		return errorf(ErrorCodeVerificationFailed, "encrypted payload is truncated")
	}

	for {
		isFinal := n <= encChunkSize
		curLen := n
		var carry byte
		if !isFinal {
			curLen = encChunkSize
			carry = buf[encChunkSize]
		}
		if curLen < gcmTagSize {
			return errorf(ErrorCodeVerificationFailed, "encrypted chunk is truncated")
		}
		nonce := makeChunkNonce(noncePrefix, chunkIdx)
		aad := makeChunkAAD(headerPrefixSHA256, chunkIdx, isFinal)
		plainBuf, err = gcm.Open(plainBuf[:0], nonce, buf[:curLen], aad)
		if err != nil {
			return wrapError(ErrorCodeVerificationFailed, "failed to authenticate encrypted archive chunk", err)
		}
		if len(plainBuf) > 0 {
			if _, err := dst.Write(plainBuf); err != nil {
				return wrapError(ErrorCodeIOFailed, "failed to write decrypted chunk", err)
			}
		}
		if isFinal {
			return nil
		}
		if chunkIdx == math.MaxUint32 {
			return errorf(ErrorCodeVerificationFailed, "archive exceeds maximum chunk count")
		}
		chunkIdx++
		buf[0] = carry
		rem, remErr := io.ReadFull(src, buf[1:])
		if remErr != nil && !errors.Is(remErr, io.EOF) && !errors.Is(remErr, io.ErrUnexpectedEOF) {
			return wrapError(ErrorCodeIOFailed, "failed to read next encrypted chunk", remErr)
		}
		n = 1 + rem
	}
}

func makeChunkNonce(noncePrefix []byte, chunkIdx uint32) []byte {
	var nonce [gcmNonceSize]byte
	copy(nonce[:payloadNoncePrefixSize], noncePrefix)
	binary.BigEndian.PutUint32(nonce[payloadNoncePrefixSize:], chunkIdx)
	return nonce[:]
}

func makeChunkAAD(headerPrefixSHA256 [32]byte, chunkIdx uint32, isFinal bool) []byte {
	var aad [32 + 4 + 1]byte
	copy(aad[:32], headerPrefixSHA256[:])
	binary.BigEndian.PutUint32(aad[32:36], chunkIdx)
	if isFinal {
		aad[36] = 1
	}
	return aad[:]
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

func NewKeyStore(keyPathOrDir string, registry *CryptoRegistry, now func() time.Time) (*KeyStore, error) {
	clean := strings.TrimSpace(keyPathOrDir)
	if clean == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "key path must not be empty")
	}
	dir := clean
	if strings.HasSuffix(strings.ToLower(clean), ".json") {
		dir = filepath.Dir(clean)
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

func (s *KeyStore) Delete(keyID string) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "key store must not be nil")
	}
	if !isSafeKeyID(keyID) {
		return errorf(ErrorCodeInvalidArgument, "invalid key identifier")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return wrapError(ErrorCodeIOFailed, "failed to open key directory", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(keyFileName(keyID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return wrapError(ErrorCodeIOFailed, "failed to remove archive key", err)
	}
	return nil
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
