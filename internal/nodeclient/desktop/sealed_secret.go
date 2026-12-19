package desktop

import (
	"crypto/ecdh"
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

func OpenSecretEnvelope(devicePrivKey *ecdh.PrivateKey, intentID, deviceID string, envelope []byte) ([]byte, error) {
	if devicePrivKey == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "device private key must not be nil")
	}
	if intentID == "" || deviceID == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "intent_id and device_id are required")
	}
	if len(envelope) < 3 {
		return nil, Errorf(ErrorCodeInvalidEnvelope, "secret envelope too short")
	}
	if envelope[0] != sealedEnvelopeVersion {
		return nil, Errorf(ErrorCodeInvalidEnvelope, "unsupported secret envelope version")
	}
	pubLen := int(binary.BigEndian.Uint16(envelope[1:3]))
	offset := 3
	if len(envelope) < offset+pubLen+chacha20poly1305.NonceSize+chacha20poly1305.Overhead {
		return nil, Errorf(ErrorCodeInvalidEnvelope, "malformed secret envelope length")
	}
	ephPubBytes := envelope[offset : offset+pubLen]
	offset += pubLen
	nonce := envelope[offset : offset+chacha20poly1305.NonceSize]
	offset += chacha20poly1305.NonceSize
	ciphertext := envelope[offset:]

	ephPub, err := ecdh.X25519().NewPublicKey(ephPubBytes)
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidEnvelope, err, "invalid ephemeral public key")
	}
	shared, err := devicePrivKey.ECDH(ephPub)
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidEnvelope, err, "compute x25519 shared secret")
	}
	defer clear(shared)

	symKey := make([]byte, chacha20poly1305.KeySize)
	defer clear(symKey)
	kdf := hkdf.New(sha256.New, shared, nil, []byte(sealedKeyInfo))
	if _, err := io.ReadFull(kdf, symKey); err != nil {
		return nil, Wrapf(ErrorCodeInvalidEnvelope, err, "derive envelope key")
	}

	aead, err := chacha20poly1305.New(symKey)
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidEnvelope, err, "init chacha20poly1305")
	}
	aad := buildSecretEnvelopeAAD(intentID, deviceID, ephPubBytes)
	plaintext, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidEnvelope, err, "decrypt secret envelope")
	}
	return plaintext, nil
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
