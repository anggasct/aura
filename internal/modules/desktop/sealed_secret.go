package desktop

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const (
	sealedEnvelopeVersion byte = 1
	sealedKeyInfo              = "aura.desktop.secret.v1"
)

func ZeroBytes(b []byte) {
	clear(b)
}

func SealSecretForNode(recipientPubKey []byte, intentID, deviceID string, plaintext []byte) ([]byte, error) {
	if len(recipientPubKey) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "recipient public key is required")
	}
	if intentID == "" || deviceID == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "intent_id and device_id are required")
	}
	peerPub, err := ecdh.X25519().NewPublicKey(recipientPubKey)
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "invalid recipient x25519 public key")
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "generate ephemeral x25519 key")
	}
	shared, err := ephPriv.ECDH(peerPub)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "compute x25519 shared secret")
	}
	defer ZeroBytes(shared)

	symKey := make([]byte, chacha20poly1305.KeySize)
	defer ZeroBytes(symKey)
	kdf := hkdf.New(sha256.New, shared, nil, []byte(sealedKeyInfo))
	if _, err := io.ReadFull(kdf, symKey); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "derive envelope key")
	}

	aead, err := chacha20poly1305.New(symKey)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "init chacha20poly1305")
	}
	nonce := make([]byte, chacha20poly1305.NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "generate envelope nonce")
	}

	const x25519PubKeyLen uint16 = 32
	ephPubBytes := ephPriv.PublicKey().Bytes()
	if len(ephPubBytes) != int(x25519PubKeyLen) {
		return nil, Errorf(ErrorCodeBackendFailed, "unexpected ephemeral public key length")
	}
	aad := buildSecretEnvelopeAAD(intentID, deviceID, ephPubBytes)
	ciphertext := aead.Seal(nil, nonce, plaintext, aad)

	out := make([]byte, 0, 1+2+len(ephPubBytes)+len(nonce)+len(ciphertext))
	out = append(out, sealedEnvelopeVersion)
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], x25519PubKeyLen)
	out = append(out, lenBuf[:]...)
	out = append(out, ephPubBytes...)
	out = append(out, nonce...)
	out = append(out, ciphertext...)
	return out, nil
}

func buildSecretEnvelopeAAD(intentID, deviceID string, ephPub []byte) []byte {
	aad := make([]byte, 0, len(sealedKeyInfo)+len(intentID)+len(deviceID)+len(ephPub)+3)
	aad = append(aad, sealedKeyInfo...)
	aad = append(aad, 0)
	aad = append(aad, intentID...)
	aad = append(aad, 0)
	aad = append(aad, deviceID...)
	aad = append(aad, 0)
	aad = append(aad, ephPub...)
	return aad
}
