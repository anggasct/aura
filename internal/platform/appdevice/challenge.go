package appdevice

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	unlockMessagePrefix = "aura-approval-unlock-v1"
	unlockChallengeTTL  = 60 * time.Second
)

var ed25519SmallOrderPoints = [8][32]byte{
	{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	{0xec, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
	{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80},
	{0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98, 0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53, 0xfc, 0x05},
	{0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98, 0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53, 0xfc, 0x85},
	{0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67, 0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac, 0x03, 0x7a},
	{0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67, 0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac, 0x03, 0xfa},
}

func isSmallOrderEd25519(raw []byte) bool {
	if len(raw) != ed25519.PublicKeySize {
		return true
	}
	for i := range ed25519SmallOrderPoints {
		if bytes.Equal(raw, ed25519SmallOrderPoints[i][:]) {
			return true
		}
	}
	return false
}

func NormalizeDevicePublicKey(alg, rawB64 string) (string, error) {
	alg = strings.ToLower(strings.TrimSpace(alg))
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawB64))
	if err != nil || len(raw) == 0 {
		return "", invalidArg("public_key_b64 must be valid base64")
	}
	switch alg {
	case KeyAlgEd25519:
		var pub ed25519.PublicKey
		if len(raw) == ed25519.PublicKeySize {
			pub = ed25519.PublicKey(raw)
		} else {
			parsed, parseErr := x509.ParsePKIXPublicKey(raw)
			if parseErr != nil {
				return "", invalidArg("invalid ed25519 public key")
			}
			edPub, ok := parsed.(ed25519.PublicKey)
			if !ok || len(edPub) != ed25519.PublicKeySize {
				return "", invalidArg("public key is not ed25519")
			}
			pub = edPub
		}
		if isSmallOrderEd25519(pub) {
			return "", invalidArg("ed25519 public key is a low-order or identity point")
		}
		return base64.StdEncoding.EncodeToString(pub), nil

	case KeyAlgECDSAP256:
		var uncompressed []byte
		if len(raw) == 65 && raw[0] == 0x04 {
			uncompressed = raw
		} else {
			parsed, parseErr := x509.ParsePKIXPublicKey(raw)
			if parseErr != nil {
				return "", invalidArg("invalid ecdsa_p256 public key")
			}
			ecPub, ok := parsed.(*ecdsa.PublicKey)
			if !ok || ecPub.Curve != elliptic.P256() {
				return "", invalidArg("public key is not ecdsa P-256")
			}
			ecdhKey, ecdhErr := ecPub.ECDH()
			if ecdhErr != nil {
				return "", invalidArg("invalid ecdsa P-256 curve point")
			}
			uncompressed = ecdhKey.Bytes()
		}
		ecdhPub, err := ecdh.P256().NewPublicKey(uncompressed)
		if err != nil {
			return "", invalidArg("invalid ecdsa P-256 uncompressed point")
		}
		return base64.StdEncoding.EncodeToString(ecdhPub.Bytes()), nil

	default:
		return "", invalidArg("unsupported public_key_alg: " + alg)
	}
}

func BuildUnlockMessage(tokenID, deviceID, argumentsDigest, previewDigest, nonce, action string) ([]byte, error) {
	switch action {
	case durable.ApprovalActionApprove, durable.ApprovalActionAllowStanding, durable.ApprovalActionAllowScoped:
	default:
		return nil, fault.New(ErrorCodeUnlockProofInvalid, "unlock proof action must be approve, allow_standing, or allow_scoped")
	}
	fields := []string{tokenID, deviceID, argumentsDigest, previewDigest, nonce, action}
	for _, f := range fields {
		if strings.ContainsRune(f, 0) {
			return nil, fault.New(ErrorCodeUnlockProofInvalid, "unlock proof fields must not contain null bytes")
		}
	}
	if tokenID == "" || deviceID == "" || len(argumentsDigest) != 64 || len(nonce) < 32 {
		return nil, fault.New(ErrorCodeUnlockProofInvalid, "unlock proof fields are incomplete")
	}
	if previewDigest != "" && len(previewDigest) != 64 {
		return nil, fault.New(ErrorCodeUnlockProofInvalid, "invalid preview digest")
	}
	var b bytes.Buffer
	b.WriteString(unlockMessagePrefix)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

type ecdsaDERSignature struct {
	R, S *big.Int
}

func VerifyDeviceUnlockSignature(alg, normalizedPubB64 string, msg []byte, sigFormat, sigB64 string) error {
	pubBytes, err := base64.StdEncoding.DecodeString(normalizedPubB64)
	if err != nil {
		return fault.New(ErrorCodeUnlockProofInvalid, "invalid stored device public key")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sigBytes) == 0 {
		return fault.New(ErrorCodeUnlockProofInvalid, "invalid unlock signature encoding")
	}

	switch alg {
	case KeyAlgEd25519:
		if sigFormat != "" && sigFormat != SigFormatEd25519 {
			return fault.New(ErrorCodeUnlockProofInvalid, "ed25519 device requires ed25519 signature format")
		}
		if len(pubBytes) != ed25519.PublicKeySize || len(sigBytes) != ed25519.SignatureSize {
			return fault.New(ErrorCodeUnlockProofInvalid, "invalid ed25519 signature length")
		}
		if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
			return fault.New(ErrorCodeUnlockProofInvalid, "ed25519 unlock signature verification failed")
		}
		return nil

	case KeyAlgECDSAP256:
		if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
			return fault.New(ErrorCodeUnlockProofInvalid, "invalid stored P-256 public key")
		}
		if _, err := ecdh.P256().NewPublicKey(pubBytes); err != nil {
			return fault.New(ErrorCodeUnlockProofInvalid, "invalid stored P-256 point")
		}
		ecPub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(pubBytes[1:33]),
			Y:     new(big.Int).SetBytes(pubBytes[33:65]),
		}
		var r, s *big.Int
		switch sigFormat {
		case SigFormatASN1DER:
			var parsed ecdsaDERSignature
			rest, asnErr := asn1.Unmarshal(sigBytes, &parsed)
			if asnErr != nil || len(rest) != 0 || parsed.R == nil || parsed.S == nil {
				return fault.New(ErrorCodeUnlockProofInvalid, "invalid asn1_der signature")
			}
			r, s = parsed.R, parsed.S
		case SigFormatP1363:
			if len(sigBytes) != 64 {
				return fault.New(ErrorCodeUnlockProofInvalid, "p1363 signature must be 64 bytes")
			}
			r = new(big.Int).SetBytes(sigBytes[:32])
			s = new(big.Int).SetBytes(sigBytes[32:64])
		default:
			return fault.New(ErrorCodeUnlockProofInvalid, "ecdsa_p256 requires sig_format asn1_der or p1363")
		}
		order := elliptic.P256().Params().N
		if r.Sign() <= 0 || s.Sign() <= 0 || r.Cmp(order) >= 0 || s.Cmp(order) >= 0 {
			return fault.New(ErrorCodeUnlockProofInvalid, "ecdsa signature integers out of range")
		}
		digest := sha256.Sum256(msg)
		if !ecdsa.Verify(ecPub, digest[:], r, s) {
			return fault.New(ErrorCodeUnlockProofInvalid, "ecdsa_p256 unlock signature verification failed")
		}
		return nil

	default:
		return fault.New(ErrorCodeUnlockProofInvalid, "unsupported device key algorithm")
	}
}

func (s *Store) IssueApprovalChallenge(ctx context.Context, tokenID, deviceID, argumentsDigest, previewDigest string) (*ApprovalChallenge, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if tokenID == "" || deviceID == "" || len(argumentsDigest) != 64 {
		return nil, invalidArg("token_id, device_id, and arguments_digest are required")
	}
	if previewDigest != "" && len(previewDigest) != 64 {
		return nil, invalidArg("preview_digest must be empty or 64 hex chars")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate unlock challenge nonce: %w", err)
	}
	nonce := hex.EncodeToString(raw[:])
	now := s.nowUTC()
	expiresAt := now.Add(unlockChallengeTTL)
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_approval_challenge (nonce, token_id, device_id, arguments_digest, preview_digest, expires_at, consumed_at)
		VALUES (?, ?, ?, ?, ?, ?, '')`,
		nonce, tokenID, deviceID, argumentsDigest, previewDigest, formatUTCNano(expiresAt),
	); err != nil {
		return nil, fmt.Errorf("insert approval challenge: %w", err)
	}
	return &ApprovalChallenge{
		Nonce:           nonce,
		TokenID:         tokenID,
		DeviceID:        deviceID,
		ArgumentsDigest: argumentsDigest,
		PreviewDigest:   previewDigest,
		ExpiresAt:       expiresAt,
	}, nil
}

func (s *Store) VerifyAndConsume(ctx context.Context, req *durable.ApprovalUnlockVerifyRequest) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeUnlockProofInvalid, "unlock verifier is not configured")
	}
	if req == nil || req.Proof == nil {
		return fault.New(ErrorCodeUnlockProofInvalid, "unlock proof is required")
	}
	msg, err := BuildUnlockMessage(
		req.TokenID, req.DeviceID, req.ArgumentsDigest, req.PreviewDigest,
		req.Proof.Nonce, req.Action,
	)
	if err != nil {
		return err
	}

	now := s.nowUTC()
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		if err := s.verifyActiveDeviceSignature(txCtx, req.DeviceID, msg, req.Proof, now); err != nil {
			return err
		}

		res, err := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE app_approval_challenge
			SET consumed_at = ?
			WHERE nonce = ?
			  AND token_id = ?
			  AND device_id = ?
			  AND arguments_digest = ?
			  AND preview_digest = ?
			  AND consumed_at = ''
			  AND expires_at > ?`,
			formatUTCNano(now),
			req.Proof.Nonce, req.TokenID, req.DeviceID,
			req.ArgumentsDigest, req.PreviewDigest,
			formatUTCNano(now),
		)
		if err != nil {
			return fmt.Errorf("consume approval challenge: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("approval challenge rows affected: %w", err)
		}
		if affected != 1 {
			return fault.New(ErrorCodeUnlockProofInvalid, "unlock challenge is invalid, expired, or already consumed")
		}
		return nil
	})
}

func (s *Store) verifyActiveDeviceSignature(ctx context.Context, deviceID string, msg []byte, proof *durable.ApprovalUnlockProof, now time.Time) error {
	dev, found, err := s.getDeviceTx(ctx, deviceID)
	if err != nil {
		return fmt.Errorf("load device for unlock proof: %w", err)
	}
	if !found {
		return fault.New(ErrorCodeUnlockProofInvalid, "device not found for unlock proof")
	}
	if !dev.RevokedAt.IsZero() {
		return fault.New(ErrorCodeUnlockProofInvalid, "device is revoked")
	}
	if !now.Before(dev.IdleExpiresAt) {
		return fault.New(ErrorCodeUnlockProofInvalid, "device session is idle-expired")
	}
	if proof.WebAuthn != nil {
		if s.webauthnVerifier == nil {
			return fault.New(ErrorCodeUnlockProofInvalid, "webauthn unlock verifier is not configured")
		}
		digest := sha256.Sum256(msg)
		if err := s.webauthnVerifier.VerifyApprovalWebAuthn(ctx, dev, digest[:], proof.WebAuthn); err != nil {
			return fault.Wrap(ErrorCodeUnlockProofInvalid, "webauthn unlock verification failed", err)
		}
		return nil
	}
	return VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, msg, proof.SigFormat, proof.SignatureB64)
}
