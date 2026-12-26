package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	VaultKEKSalt        = "aura-secret-vault-kek-v1"
	VaultKEKInfo        = "aura-secret-vault-aead-v1"
	VaultMasterKEKSalt  = "aura-secret-vault-master-v1"
	VaultKEKFPInfo      = "aura-kek-fingerprint-v1"
	VaultAADPrefix      = "aura-secret-vault-v1"
	VaultKeySize        = 32
	VaultNonceSize      = 12
	MasterKeyFileEnvVar = "AURA_MASTER_KEY_FILE"
	fingerprintHexChars = 8
)

type Envelope struct {
	WrappedDEK  []byte
	DEKNonce    []byte
	Ciphertext  []byte
	ValueNonce  []byte
	KeyVersion  int
	Fingerprint string
}

func DeriveDefaultKEK(identitySeed []byte) ([]byte, error) {
	if len(identitySeed) != ed25519.SeedSize {
		return nil, Errorf(ErrorCodeScopeViolation, "identity seed must be %d bytes", ed25519.SeedSize)
	}
	kek, err := hkdf.Key(sha256.New, identitySeed, []byte(VaultKEKSalt), VaultKEKInfo, VaultKeySize)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "derive secret vault KEK: %v", err)
	}
	return kek, nil
}

func ResolveMasterKEK(masterKeyRef Ref, identitySeed []byte) ([]byte, error) {
	return ResolveMasterKEKWithDefault(masterKeyRef, func() ([]byte, error) {
		return DeriveDefaultKEK(identitySeed)
	})
}

func ResolveMasterKEKWithDefault(masterKeyRef Ref, defaultKEK func() ([]byte, error)) ([]byte, error) {
	if !masterKeyRef.IsZero() {
		ref := masterKeyRef.Reference()
		if ref.Vault != "" {
			return nil, Errorf(ErrorCodeScopeViolation, "master_key_ref must not use vault:// scheme")
		}
		raw, err := ref.Resolve()
		if err != nil {
			return nil, err
		}
		return deriveKEKFromMaterial(raw)
	}
	if filePath := strings.TrimSpace(os.Getenv(MasterKeyFileEnvVar)); filePath != "" {
		raw, err := Reference{File: filePath}.Resolve()
		if err != nil {
			return nil, err
		}
		return deriveKEKFromMaterial(raw)
	}
	if defaultKEK == nil {
		return nil, Errorf(ErrorCodeScopeViolation, "default KEK provider is unavailable")
	}
	return defaultKEK()
}

func deriveKEKFromMaterial(material string) ([]byte, error) {
	trimmed := strings.TrimSpace(material)
	if trimmed == "" {
		return nil, Errorf(ErrorCodeScopeViolation, "master key material must not be empty")
	}
	if len(trimmed) == VaultKeySize*2 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == VaultKeySize {
			return decoded, nil
		}
	}
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(decoded) == VaultKeySize {
		return decoded, nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil && len(decoded) == VaultKeySize {
		return decoded, nil
	}
	if len(trimmed) == VaultKeySize {
		out := make([]byte, VaultKeySize)
		copy(out, trimmed)
		return out, nil
	}
	kek, err := hkdf.Key(sha256.New, []byte(trimmed), []byte(VaultMasterKEKSalt), VaultKEKInfo, VaultKeySize)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "derive master KEK: %v", err)
	}
	return kek, nil
}

func SecretFingerprint(plaintext []byte) string {
	sum := sha256.Sum256(plaintext)
	return "sha256:" + hex.EncodeToString(sum[:])[:fingerprintHexChars]
}

func KEKFingerprint(kek []byte) (string, error) {
	if len(kek) != VaultKeySize {
		return "", Errorf(ErrorCodeScopeViolation, "KEK must be %d bytes", VaultKeySize)
	}
	derived, err := hkdf.Key(sha256.New, kek, nil, VaultKEKFPInfo, 16)
	if err != nil {
		return "", fault.Wrap(ErrorCodeScopeViolation, "derive KEK fingerprint", err)
	}
	defer clear(derived)
	return hex.EncodeToString(derived), nil
}

func buildVaultAAD(name string, keyVersion int) []byte {
	return []byte(VaultAADPrefix + "\x00" + name + "\x00" + strconv.Itoa(keyVersion))
}

func EnvelopeEncrypt(kek []byte, name string, keyVersion int, plaintext []byte) (Envelope, error) {
	if len(kek) != VaultKeySize {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "KEK must be %d bytes", VaultKeySize)
	}
	if !ValidVaultName(name) {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "invalid vault secret name")
	}
	if keyVersion < 1 {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "key version must be at least 1")
	}
	if len(plaintext) == 0 {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "secret value must not be empty")
	}

	dek := make([]byte, VaultKeySize)
	if _, err := rand.Read(dek); err != nil {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "generate secret DEK: %v", err)
	}
	dekNonce := make([]byte, VaultNonceSize)
	if _, err := rand.Read(dekNonce); err != nil {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "generate DEK nonce: %v", err)
	}
	valueNonce := make([]byte, VaultNonceSize)
	if _, err := rand.Read(valueNonce); err != nil {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "generate value nonce: %v", err)
	}

	aad := buildVaultAAD(name, keyVersion)

	kekBlock, err := aes.NewCipher(kek)
	if err != nil {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "initialize KEK cipher: %v", err)
	}
	kekGCM, err := cipher.NewGCM(kekBlock)
	if err != nil {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "initialize KEK AEAD: %v", err)
	}
	wrappedDEK := kekGCM.Seal(nil, dekNonce, dek, aad)

	dekBlock, err := aes.NewCipher(dek)
	if err != nil {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "initialize DEK cipher: %v", err)
	}
	dekGCM, err := cipher.NewGCM(dekBlock)
	if err != nil {
		return Envelope{}, Errorf(ErrorCodeScopeViolation, "initialize DEK AEAD: %v", err)
	}
	ciphertext := dekGCM.Seal(nil, valueNonce, plaintext, aad)

	return Envelope{
		WrappedDEK:  wrappedDEK,
		DEKNonce:    dekNonce,
		Ciphertext:  ciphertext,
		ValueNonce:  valueNonce,
		KeyVersion:  keyVersion,
		Fingerprint: SecretFingerprint(plaintext),
	}, nil
}

func EnvelopeDecrypt(kek []byte, name string, env *Envelope) ([]byte, error) {
	if env == nil {
		return nil, Errorf(ErrorCodeScopeViolation, "envelope must not be nil")
	}
	if len(kek) != VaultKeySize {
		return nil, Errorf(ErrorCodeScopeViolation, "KEK must be %d bytes", VaultKeySize)
	}
	if !ValidVaultName(name) {
		return nil, Errorf(ErrorCodeScopeViolation, "invalid vault secret name")
	}
	if env.KeyVersion < 1 {
		return nil, Errorf(ErrorCodeScopeViolation, "key version must be at least 1")
	}
	if len(env.DEKNonce) != VaultNonceSize || len(env.ValueNonce) != VaultNonceSize {
		return nil, Errorf(ErrorCodeScopeViolation, "invalid envelope nonce size")
	}

	aad := buildVaultAAD(name, env.KeyVersion)

	kekBlock, err := aes.NewCipher(kek)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "initialize KEK cipher: %v", err)
	}
	kekGCM, err := cipher.NewGCM(kekBlock)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "initialize KEK AEAD: %v", err)
	}
	dek, err := kekGCM.Open(nil, env.DEKNonce, env.WrappedDEK, aad)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "decrypt secret DEK failed")
	}
	if len(dek) != VaultKeySize {
		return nil, Errorf(ErrorCodeScopeViolation, "unwrapped DEK has invalid length")
	}

	dekBlock, err := aes.NewCipher(dek)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "initialize DEK cipher: %v", err)
	}
	dekGCM, err := cipher.NewGCM(dekBlock)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "initialize DEK AEAD: %v", err)
	}
	plaintext, err := dekGCM.Open(nil, env.ValueNonce, env.Ciphertext, aad)
	if err != nil {
		return nil, Errorf(ErrorCodeScopeViolation, "decrypt secret value failed")
	}
	return plaintext, nil
}
