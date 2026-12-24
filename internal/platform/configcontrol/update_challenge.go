package configcontrol

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	SystemUpdateDomain         = "aura-system-update-v1"
	SystemUpdateActionApply    = "apply"
	SystemUpdateActionRollback = "rollback"
)

func ValidSystemUpdateAction(action string) bool {
	return action == SystemUpdateActionApply || action == SystemUpdateActionRollback
}

type SystemUpdateChallenge struct {
	Nonce           string                  `json:"nonce"`
	Domain          string                  `json:"domain"`
	DeviceID        string                  `json:"device_id"`
	Action          string                  `json:"action"`
	TargetVersion   string                  `json:"target_version"`
	TargetSHA256    string                  `json:"target_sha256"`
	ExpiresAt       time.Time               `json:"expires_at"`
	WebAuthnOptions *WebAuthnRequestOptions `json:"webauthn_options,omitempty"`
}

func BuildSystemUpdateMessage(deviceID, nonce, action, targetVersion, targetSHA256 string) ([]byte, error) {
	if strings.TrimSpace(deviceID) == "" || len(nonce) < 32 || !ValidSystemUpdateAction(action) || strings.TrimSpace(targetVersion) == "" {
		return nil, errorf(ErrorCodeUnlockInvalid, "system update unlock proof fields are incomplete")
	}
	digest := strings.ToLower(strings.TrimSpace(targetSHA256))
	if len(digest) != 64 {
		return nil, errorf(ErrorCodeUnlockInvalid, "target_sha256 must be 64 hex characters")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, errorf(ErrorCodeUnlockInvalid, "target_sha256 must be valid hex")
	}
	fields := []string{deviceID, nonce, action, targetVersion, digest}
	for _, f := range fields {
		if strings.ContainsRune(f, 0) {
			return nil, errorf(ErrorCodeUnlockInvalid, "system update unlock proof fields must not contain NUL bytes")
		}
	}
	var b bytes.Buffer
	b.WriteString(SystemUpdateDomain)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

func (s *Store) IssueSystemUpdateChallenge(ctx context.Context, deviceID, ownerID, action, targetVersion, targetSHA256 string) (*SystemUpdateChallenge, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(ownerID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "device_id and owner_id are required")
	}
	if !ValidSystemUpdateAction(action) {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported system update action: %q", action)
	}
	ver := strings.TrimSpace(targetVersion)
	if ver == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "target_version is required")
	}
	if strings.ContainsRune(deviceID, 0) || strings.ContainsRune(ownerID, 0) || strings.ContainsRune(ver, 0) {
		return nil, errorf(ErrorCodeInvalidArgument, "system update challenge fields must not contain NUL bytes")
	}
	digest := strings.ToLower(strings.TrimSpace(targetSHA256))
	if len(digest) != 64 {
		return nil, errorf(ErrorCodeInvalidArgument, "target_sha256 must be 64 hex characters")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, errorf(ErrorCodeInvalidArgument, "target_sha256 must be valid hex")
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "generate system update challenge nonce", err)
	}
	nonce := hex.EncodeToString(raw[:])
	now := s.nowUTC()
	expiresAt := now.Add(ChallengeTTL)
	conn := dbsqlite.Conn(ctx, s.db)
	_, _ = conn.ExecContext(ctx, `DELETE FROM app_system_update_challenge WHERE consumed_at IS NOT NULL OR expires_at < ?`, formatUTCNano(now))

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO app_system_update_challenge (nonce, device_id, owner_id, action, target_version, target_sha256, expires_at, consumed_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
		nonce, deviceID, ownerID, action, ver, digest, formatUTCNano(expiresAt), formatUTCNano(now),
	); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "persist system update challenge", err)
	}

	ch := &SystemUpdateChallenge{
		Nonce:         nonce,
		Domain:        SystemUpdateDomain,
		DeviceID:      deviceID,
		Action:        action,
		TargetVersion: ver,
		TargetSHA256:  digest,
		ExpiresAt:     expiresAt,
	}

	if creds, listErr := s.ListWebAuthnCredentials(ctx, deviceID); listErr == nil && len(creds) > 0 {
		if msg, msgErr := BuildSystemUpdateMessage(deviceID, nonce, action, ver, digest); msgErr == nil {
			sum := sha256.Sum256(msg)
			rpID, _ := s.webAuthnPolicy()
			allow := make([]WebAuthnCredentialDescriptor, 0, len(creds))
			for i := range creds {
				allow = append(allow, WebAuthnCredentialDescriptor{
					Type:       "public-key",
					ID:         creds[i].CredentialIDB64,
					Transports: creds[i].Transports,
				})
			}
			ch.WebAuthnOptions = &WebAuthnRequestOptions{
				Challenge:        base64.RawURLEncoding.EncodeToString(sum[:]),
				RPID:             rpID,
				UserVerification: "required",
				Timeout:          webAuthnDefaultTimeout,
				AllowCredentials: allow,
			}
		}
	}

	return ch, nil
}

func (s *Store) VerifyAndConsumeSystemUpdateChallenge(ctx context.Context, dev *appdevice.Device, action, targetVersion, targetSHA256 string, proof *UnlockProof) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		return s.verifyAndConsumeSystemUpdateChallengeConn(txCtx, dbsqlite.Conn(txCtx, s.db), dev, action, targetVersion, targetSHA256, proof)
	})
}

func (s *Store) verifyAndConsumeSystemUpdateChallengeConn(ctx context.Context, conn dbsqlite.Querier, dev *appdevice.Device, action, targetVersion, targetSHA256 string, proof *UnlockProof) error {
	if dev == nil || strings.TrimSpace(dev.ID) == "" {
		return errorf(ErrorCodeUnlockInvalid, "authenticated device is required")
	}
	if proof == nil || strings.TrimSpace(proof.Nonce) == "" || (strings.TrimSpace(proof.Signature) == "" && proof.WebAuthn == nil) {
		return errorf(ErrorCodeUnlockRequired, "biometric unlock_proof is required")
	}
	ver := strings.TrimSpace(targetVersion)
	digest := strings.ToLower(strings.TrimSpace(targetSHA256))
	msg, err := BuildSystemUpdateMessage(dev.ID, proof.Nonce, action, ver, digest)
	if err != nil {
		return err
	}
	if proof.WebAuthn != nil {
		challengeDigest := sha256.Sum256(msg)
		if err := s.verifyWebAuthnAssertionConn(ctx, conn, dev, challengeDigest[:], proof.WebAuthn); err != nil {
			return err
		}
	} else {
		if err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, msg, proof.SigFormat, proof.Signature); err != nil {
			return wrapError(ErrorCodeUnlockInvalid, "system update unlock signature verification failed", err)
		}
	}

	var storedDeviceID, storedOwnerID, storedAction, storedVersion, storedDigest, expiresRaw string
	var consumedAt sql.NullString
	err = conn.QueryRowContext(ctx, `
		SELECT device_id, owner_id, action, target_version, target_sha256, expires_at, consumed_at
		FROM app_system_update_challenge
		WHERE nonce = ?`, proof.Nonce,
	).Scan(&storedDeviceID, &storedOwnerID, &storedAction, &storedVersion, &storedDigest, &expiresRaw, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return errorf(ErrorCodeUnlockInvalid, "system update unlock challenge not found")
	}
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "lookup system update unlock challenge", err)
	}
	if consumedAt.Valid && consumedAt.String != "" {
		return errorf(ErrorCodeUnlockInvalid, "system update unlock challenge has already been consumed")
	}
	if storedDeviceID != dev.ID || storedOwnerID != dev.OwnerID || storedAction != action || storedVersion != ver || storedDigest != digest {
		return errorf(ErrorCodeUnlockInvalid, "system update unlock challenge does not match request")
	}
	expiresAt, parseErr := time.Parse(utcNanoLayout, expiresRaw)
	if parseErr != nil {
		return errorf(ErrorCodeUnlockInvalid, "system update unlock challenge expiry is invalid")
	}
	now := s.nowUTC()
	if now.After(expiresAt) {
		return errorf(ErrorCodeUnlockInvalid, "system update unlock challenge has expired")
	}

	res, err := conn.ExecContext(ctx, `
		UPDATE app_system_update_challenge
		SET consumed_at = ?
		WHERE nonce = ? AND consumed_at IS NULL`, formatUTCNano(now), proof.Nonce)
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "consume system update unlock challenge", err)
	}
	affected, err := res.RowsAffected()
	if err != nil || affected != 1 {
		return errorf(ErrorCodeUnlockInvalid, "system update unlock challenge has already been consumed")
	}
	return nil
}

func CanonicalUnlockProofDigest(proof *UnlockProof) (string, error) {
	if proof == nil || strings.TrimSpace(proof.Nonce) == "" || (strings.TrimSpace(proof.Signature) == "" && proof.WebAuthn == nil) {
		return "", errorf(ErrorCodeUnlockRequired, "biometric unlock_proof is required")
	}
	nonce := strings.TrimSpace(proof.Nonce)
	var canonical any
	if proof.WebAuthn != nil {
		canonical = struct {
			Kind              string `json:"kind"`
			Nonce             string `json:"nonce"`
			CredentialID      string `json:"credential_id"`
			ClientDataJSON    string `json:"client_data_json"`
			AuthenticatorData string `json:"authenticator_data"`
			Signature         string `json:"signature"`
			UserHandle        string `json:"user_handle,omitempty"`
		}{
			Kind:              "webauthn",
			Nonce:             nonce,
			CredentialID:      strings.TrimSpace(proof.WebAuthn.CredentialID),
			ClientDataJSON:    strings.TrimSpace(proof.WebAuthn.ClientDataJSON),
			AuthenticatorData: strings.TrimSpace(proof.WebAuthn.AuthenticatorData),
			Signature:         strings.TrimSpace(proof.WebAuthn.Signature),
			UserHandle:        strings.TrimSpace(proof.WebAuthn.UserHandle),
		}
	} else {
		canonical = struct {
			Kind      string `json:"kind"`
			Nonce     string `json:"nonce"`
			SigFormat string `json:"sig_format"`
			Signature string `json:"signature"`
		}{
			Kind:      "device",
			Nonce:     nonce,
			SigFormat: strings.ToLower(strings.TrimSpace(proof.SigFormat)),
			Signature: strings.TrimSpace(proof.Signature),
		}
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", wrapError(ErrorCodeUnlockInvalid, "marshal canonical unlock proof", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
