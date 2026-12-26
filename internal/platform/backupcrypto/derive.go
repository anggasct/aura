package backupcrypto

import (
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

const (
	KDFName             = "argon2id"
	Argon2MemoryKiB     = uint32(65536)
	Argon2Time          = uint32(3)
	Argon2Threads       = uint8(1)
	Argon2KeyLen        = 32
	SaltSize            = 32
	X25519KeySize       = 32
	BlobNameKeySize     = 32
	X25519Info          = "aura-backup-x25519-v1"
	BlobNameKeyInfo     = "aura-backup-blobname-v1"
	WrapKeyInfo         = "aura-backup-wrap-v1"
	MaxConcurrentArgon2 = 2
	maxArgon2MemoryKiB  = uint32(262144)
	maxArgon2Time       = uint32(16)
	maxArgon2Threads    = uint8(4)
)

type Argon2Params struct {
	MemoryKiB uint32 `json:"m"`
	Time      uint32 `json:"t"`
	Threads   uint8  `json:"p"`
}

func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		MemoryKiB: Argon2MemoryKiB,
		Time:      Argon2Time,
		Threads:   Argon2Threads,
	}
}

func (p Argon2Params) Validate() error {
	if p.MemoryKiB < 8192 || p.MemoryKiB > maxArgon2MemoryKiB {
		return errorf(ErrorCodeInvalidArgument, "argon2 memory %d KiB out of range", p.MemoryKiB)
	}
	if p.Time < 1 || p.Time > maxArgon2Time {
		return errorf(ErrorCodeInvalidArgument, "argon2 time %d out of range", p.Time)
	}
	if p.Threads < 1 || p.Threads > maxArgon2Threads {
		return errorf(ErrorCodeInvalidArgument, "argon2 parallelism %d out of range", p.Threads)
	}
	return nil
}

type DerivationLimiter struct {
	sem chan struct{}
}

func NewDerivationLimiter(maxConcurrent int) *DerivationLimiter {
	if maxConcurrent < 1 {
		maxConcurrent = MaxConcurrentArgon2
	}
	return &DerivationLimiter{sem: make(chan struct{}, maxConcurrent)}
}

func (l *DerivationLimiter) TryAcquire() (func(), bool) {
	if l == nil {
		return nil, false
	}
	select {
	case l.sem <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-l.sem }) }, true
	default:
		return nil, false
	}
}

var defaultDerivationLimiter = NewDerivationLimiter(MaxConcurrentArgon2)

type DerivedKeys struct {
	X25519Priv  []byte
	X25519Pub   []byte
	BlobNameKey []byte
	Salt        []byte
	Params      Argon2Params
}

func (k *DerivedKeys) Zero() {
	if k == nil {
		return
	}
	clear(k.X25519Priv)
	clear(k.BlobNameKey)
	k.X25519Priv = nil
	k.BlobNameKey = nil
}

func GenerateSalt() ([]byte, error) {
	salt := make([]byte, SaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "generate salt", err)
	}
	return salt, nil
}

func DeriveFromWords(ctx context.Context, words []string, salt []byte, params Argon2Params) (*DerivedKeys, error) {
	return DeriveFromWordsWithLimiter(ctx, defaultDerivationLimiter, words, salt, params)
}

func DeriveFromWordsWithLimiter(ctx context.Context, limiter *DerivationLimiter, words []string, salt []byte, params Argon2Params) (*DerivedKeys, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(salt) != SaltSize {
		return nil, errorf(ErrorCodeInvalidArgument, "salt must be %d bytes", SaltSize)
	}
	if err := params.Validate(); err != nil {
		return nil, err
	}
	canonical, err := CanonicalWords(words)
	if err != nil {
		return nil, err
	}
	canonicalBytes := []byte(canonical)
	defer clear(canonicalBytes)

	if limiter == nil {
		limiter = defaultDerivationLimiter
	}
	release, ok := limiter.TryAcquire()
	if !ok {
		return nil, errorf(ErrorCodeBusy, "key derivation capacity saturated")
	}
	defer release()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	masterSeed := argon2.IDKey(canonicalBytes, salt, params.Time, params.MemoryKiB, params.Threads, Argon2KeyLen)
	defer clear(masterSeed)

	x25519PrivRaw, err := hkdf.Key(sha256.New, masterSeed, nil, X25519Info, X25519KeySize)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "derive x25519 private key", err)
	}
	clampX25519Scalar(x25519PrivRaw)

	privKey, err := ecdh.X25519().NewPrivateKey(x25519PrivRaw)
	if err != nil {
		clear(x25519PrivRaw)
		return nil, wrapError(ErrorCodeInvalidArgument, "construct x25519 private key", err)
	}
	x25519Pub := privKey.PublicKey().Bytes()

	blobNameKey, err := hkdf.Key(sha256.New, masterSeed, nil, BlobNameKeyInfo, BlobNameKeySize)
	if err != nil {
		clear(x25519PrivRaw)
		return nil, wrapError(ErrorCodeInvalidArgument, "derive blob name key", err)
	}

	saltCopy := make([]byte, len(salt))
	copy(saltCopy, salt)

	return &DerivedKeys{
		X25519Priv:  x25519PrivRaw,
		X25519Pub:   x25519Pub,
		BlobNameKey: blobNameKey,
		Salt:        saltCopy,
		Params:      params,
	}, nil
}

func VerifyWords(ctx context.Context, words []string, salt []byte, params Argon2Params, expectedX25519Pub []byte) (bool, error) {
	return VerifyWordsWithLimiter(ctx, defaultDerivationLimiter, words, salt, params, expectedX25519Pub)
}

func VerifyWordsWithLimiter(ctx context.Context, limiter *DerivationLimiter, words []string, salt []byte, params Argon2Params, expectedX25519Pub []byte) (bool, error) {
	if len(expectedX25519Pub) != X25519KeySize {
		return false, errorf(ErrorCodeInvalidArgument, "expected public key must be %d bytes", X25519KeySize)
	}
	derived, err := DeriveFromWordsWithLimiter(ctx, limiter, words, salt, params)
	if err != nil {
		return false, err
	}
	defer derived.Zero()
	return subtle.ConstantTimeCompare(derived.X25519Pub, expectedX25519Pub) == 1, nil
}

func EncryptedBlobName(blobNameKey []byte, plaintextSHA256 string) (string, error) {
	if len(blobNameKey) != BlobNameKeySize {
		return "", errorf(ErrorCodeInvalidArgument, "blob name key must be %d bytes", BlobNameKeySize)
	}
	normHash := strings.ToLower(strings.TrimSpace(plaintextSHA256))
	if len(normHash) != 64 {
		return "", errorf(ErrorCodeInvalidArgument, "plaintext sha256 must be 64 hex characters")
	}
	if _, err := hex.DecodeString(normHash); err != nil {
		return "", errorf(ErrorCodeInvalidArgument, "plaintext sha256 must be valid hex")
	}
	mac := hmac.New(sha256.New, blobNameKey)
	_, _ = mac.Write([]byte(normHash))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func clampX25519Scalar(scalar []byte) {
	if len(scalar) != X25519KeySize {
		return
	}
	scalar[0] &= 248
	scalar[31] &= 127
	scalar[31] |= 64
}
