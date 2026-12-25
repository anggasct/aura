package relayproto

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"strconv"
	"strings"
)

const pairMatchDomain = "aura-pair-match-v1"

func NormalizePairRawPublicKey(keyAlg string, keyBytes []byte) ([]byte, error) {
	alg := strings.ToLower(strings.TrimSpace(keyAlg))
	if len(keyBytes) == 0 {
		return nil, errNew(ErrorCodeInvalidArgument, "public key bytes are required")
	}
	switch alg {
	case "ed25519":
		if len(keyBytes) == ed25519.PublicKeySize {
			out := make([]byte, ed25519.PublicKeySize)
			copy(out, keyBytes)
			return out, nil
		}
		parsed, err := x509.ParsePKIXPublicKey(keyBytes)
		if err != nil {
			return nil, errNew(ErrorCodeInvalidArgument, "invalid ed25519 public key")
		}
		edPub, ok := parsed.(ed25519.PublicKey)
		if !ok || len(edPub) != ed25519.PublicKeySize {
			return nil, errNew(ErrorCodeInvalidArgument, "public key is not ed25519")
		}
		out := make([]byte, ed25519.PublicKeySize)
		copy(out, edPub)
		return out, nil

	case "ecdsa_p256":
		var uncompressed []byte
		if len(keyBytes) == 65 && keyBytes[0] == 0x04 {
			uncompressed = keyBytes
		} else {
			parsed, err := x509.ParsePKIXPublicKey(keyBytes)
			if err != nil {
				return nil, errNew(ErrorCodeInvalidArgument, "invalid ecdsa_p256 public key")
			}
			ecPub, ok := parsed.(*ecdsa.PublicKey)
			if !ok || ecPub.Curve != elliptic.P256() {
				return nil, errNew(ErrorCodeInvalidArgument, "public key is not ecdsa P-256")
			}
			ecdhKey, err := ecPub.ECDH()
			if err != nil {
				return nil, errNew(ErrorCodeInvalidArgument, "invalid ecdsa P-256 curve point")
			}
			uncompressed = ecdhKey.Bytes()
		}
		pub, err := ecdh.P256().NewPublicKey(uncompressed)
		if err != nil {
			return nil, errNew(ErrorCodeInvalidArgument, "invalid ecdsa P-256 uncompressed point")
		}
		return pub.Bytes(), nil

	default:
		return nil, errNew(ErrorCodeInvalidArgument, "unsupported key_alg for pair match number")
	}
}

func PairMatchNumber(requestID, keyAlg string, rawPublicKey []byte, serverFingerprint string) (string, error) {
	reqID := strings.TrimSpace(requestID)
	alg := strings.ToLower(strings.TrimSpace(keyAlg))
	fp := strings.ToLower(strings.TrimSpace(serverFingerprint))
	if reqID == "" || strings.ContainsRune(reqID, 0) {
		return "", errNew(ErrorCodeInvalidArgument, "request_id is invalid")
	}
	if fp == "" || strings.ContainsRune(fp, 0) {
		return "", errNew(ErrorCodeInvalidArgument, "server_fingerprint is invalid")
	}
	rawKey, err := NormalizePairRawPublicKey(alg, rawPublicKey)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(pairMatchDomain))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(reqID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(alg))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(rawKey)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(fp))
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	val := binary.BigEndian.Uint64(sum[:8])
	return strconv.FormatUint(val%90+10, 10), nil
}

func PairMatchNumberFromBase64(requestID, keyAlg, publicKeyB64, serverFingerprint string) (string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKeyB64))
	if err != nil || len(decoded) == 0 {
		return "", errNew(ErrorCodeInvalidArgument, "public_key_b64 must be valid base64")
	}
	return PairMatchNumber(requestID, keyAlg, decoded, serverFingerprint)
}
