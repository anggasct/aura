package appdevice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const operationUnlockMessagePrefix = "aura-operation-unlock-v1"

type OperationChallenge struct {
	Nonce         string    `json:"nonce"`
	OperationID   string    `json:"operation_id"`
	DeviceID      string    `json:"device_id"`
	RequestDigest string    `json:"request_digest"`
	PreviewDigest string    `json:"preview_digest,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type OperationUnlockRequest struct {
	OperationID   string
	DeviceID      string
	RequestDigest string
	PreviewDigest string
	Proof         *durable.ApprovalUnlockProof
}

func BuildOperationUnlockMessage(operationID, deviceID, requestDigest, previewDigest, nonce string) ([]byte, error) {
	fields := []string{operationID, deviceID, requestDigest, previewDigest, nonce}
	for _, f := range fields {
		if strings.ContainsRune(f, 0) {
			return nil, fault.New(ErrorCodeUnlockProofInvalid, "unlock proof fields must not contain null bytes")
		}
	}
	if strings.TrimSpace(operationID) == "" || deviceID == "" || len(requestDigest) != 64 || len(nonce) < 32 {
		return nil, fault.New(ErrorCodeUnlockProofInvalid, "unlock proof fields are incomplete")
	}
	if previewDigest != "" && len(previewDigest) != 64 {
		return nil, fault.New(ErrorCodeUnlockProofInvalid, "invalid preview digest")
	}
	var b bytes.Buffer
	b.WriteString(operationUnlockMessagePrefix)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

func (s *Store) IssueOperationChallenge(ctx context.Context, operationID, deviceID, requestDigest, previewDigest string) (*OperationChallenge, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if strings.TrimSpace(operationID) == "" || deviceID == "" || len(requestDigest) != 64 {
		return nil, invalidArg("operation_id, device_id, and request_digest are required")
	}
	if previewDigest != "" && len(previewDigest) != 64 {
		return nil, invalidArg("preview_digest must be empty or 64 hex chars")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate operation challenge nonce: %w", err)
	}
	nonce := hex.EncodeToString(raw[:])
	expiresAt := s.nowUTC().Add(unlockChallengeTTL)
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_operation_challenge (nonce, operation_id, device_id, request_digest, preview_digest, expires_at, consumed_at)
		VALUES (?, ?, ?, ?, ?, ?, '')`,
		nonce, operationID, deviceID, requestDigest, previewDigest, formatUTCNano(expiresAt),
	); err != nil {
		return nil, fmt.Errorf("insert operation challenge: %w", err)
	}
	return &OperationChallenge{
		Nonce:         nonce,
		OperationID:   operationID,
		DeviceID:      deviceID,
		RequestDigest: requestDigest,
		PreviewDigest: previewDigest,
		ExpiresAt:     expiresAt,
	}, nil
}

func (s *Store) VerifyAndConsumeOperationUnlock(ctx context.Context, req *OperationUnlockRequest) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeUnlockProofInvalid, "unlock verifier is not configured")
	}
	if req == nil || req.Proof == nil {
		return fault.New(ErrorCodeUnlockProofInvalid, "unlock proof is required")
	}
	msg, err := BuildOperationUnlockMessage(req.OperationID, req.DeviceID, req.RequestDigest, req.PreviewDigest, req.Proof.Nonce)
	if err != nil {
		return err
	}
	now := s.nowUTC()
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		if err := s.verifyActiveDeviceSignature(txCtx, req.DeviceID, msg, req.Proof, now); err != nil {
			return err
		}
		res, err := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE app_operation_challenge
			SET consumed_at = ?
			WHERE nonce = ?
			  AND operation_id = ?
			  AND device_id = ?
			  AND request_digest = ?
			  AND preview_digest = ?
			  AND consumed_at = ''
			  AND expires_at > ?`,
			formatUTCNano(now),
			req.Proof.Nonce, req.OperationID, req.DeviceID,
			req.RequestDigest, req.PreviewDigest,
			formatUTCNano(now),
		)
		if err != nil {
			return fmt.Errorf("consume operation challenge: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("operation challenge rows affected: %w", err)
		}
		if affected != 1 {
			return fault.New(ErrorCodeUnlockProofInvalid, "unlock challenge is invalid, expired, or already consumed")
		}
		return nil
	})
}
