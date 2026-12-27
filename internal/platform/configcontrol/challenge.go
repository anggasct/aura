package configcontrol

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	ConfigApplyDomain = "aura-config-apply-v1"
	ChallengeTTL      = 60 * time.Second
	utcNanoLayout     = "2006-01-02T15:04:05.000000000Z"

	ActionConfigApply    = "config_apply"
	ActionConfigRollback = "config_rollback"
	ActionConfigImport   = "config_import"
	ActionSecretWrite    = "secret_write"
	ActionSecretDelete   = "secret_delete"
	ActionSystemRestart  = "system_restart"
	ActionBackupGoBack   = "backup_go_back"
	ActionBackupPlace    = "backup_place"
	ActionBackupSave     = "backup_save"
	ActionUpdateAuto     = "update_auto"
	ActionImproveLevel   = "improve_level"
	ActionConfigUndo     = "config_undo"
	ActionAPIKeyManage   = "api_key_manage"
	ActionDataCopy       = "data_copy"
	ActionDataImport     = "data_import"
	ActionDataErase      = "data_erase"
	ActionWebAuthnDelete = "webauthn_delete"
)

func ValidActionKind(kind string) bool {
	switch kind {
	case ActionConfigApply, ActionConfigRollback, ActionConfigImport,
		ActionSecretWrite, ActionSecretDelete, ActionSystemRestart,
		ActionBackupGoBack, ActionBackupPlace, ActionBackupSave,
		ActionUpdateAuto, ActionImproveLevel,
		ActionConfigUndo, ActionAPIKeyManage, ActionDataCopy,
		ActionDataImport, ActionDataErase, ActionWebAuthnDelete:
		return true
	default:
		return false
	}
}

func hashNULFields(fields ...string) string {
	var b bytes.Buffer
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(0)
		}
		b.WriteString(f)
	}
	sum := sha256.Sum256(b.Bytes())
	return hex.EncodeToString(sum[:])
}

func BuildBackupGoBackPayloadSHA256(mode, backupID, manifestSHA256 string) string {
	return hashNULFields(ActionBackupGoBack, strings.TrimSpace(mode), strings.TrimSpace(backupID), strings.ToLower(strings.TrimSpace(manifestSHA256)))
}

func BuildBackupPlacePayloadSHA256(op, kind, target string) string {
	return hashNULFields(ActionBackupPlace, strings.TrimSpace(op), strings.TrimSpace(kind), strings.TrimSpace(target))
}

func BuildBackupSavePayloadSHA256(backupID, manifestSHA256 string) string {
	return hashNULFields(ActionBackupSave, strings.TrimSpace(backupID), strings.ToLower(strings.TrimSpace(manifestSHA256)))
}

func BuildUpdateAutoPayloadSHA256(look, auto string) string {
	return hashNULFields(ActionUpdateAuto, strings.TrimSpace(look), strings.TrimSpace(auto))
}

func BuildImproveLevelPayloadSHA256(level string) string {
	return hashNULFields(ActionImproveLevel, strings.TrimSpace(level))
}

func BuildConfigUndoPayloadSHA256(targetRevision int64, restartAfterApply bool) (string, error) {
	return CanonicalSHA256(map[string]any{
		"action":              ActionConfigUndo,
		"target_revision":     targetRevision,
		"restart_after_apply": restartAfterApply,
	})
}

type APIKeyCreateSpec struct {
	Name           string
	PrincipalClass string
	AgentID        string
	Scopes         []string
	ExpiresAt      string
}

type NormalizedAPIKeyCreateSpec struct {
	Name           string
	PrincipalClass string
	AgentID        string
	Scopes         []string
	ExpiresAt      string
	ExpiresAtTime  time.Time
}

func NormalizeAPIKeyCreateSpec(spec *APIKeyCreateSpec, defaultAgentID string, now time.Time) (NormalizedAPIKeyCreateSpec, error) {
	if spec == nil {
		return NormalizedAPIKeyCreateSpec{}, errorf(ErrorCodeInvalidArgument, "api key create spec is required")
	}
	name := strings.TrimSpace(spec.Name)
	if name == "" || len([]rune(name)) > 80 {
		return NormalizedAPIKeyCreateSpec{}, errorf(ErrorCodeInvalidArgument, "name must be between 1 and 80 characters")
	}
	class := strings.ToLower(strings.TrimSpace(spec.PrincipalClass))
	if class == "" {
		class = "trusted"
	}
	if class != "owner" && class != "trusted" && class != "public" {
		return NormalizedAPIKeyCreateSpec{}, errorf(ErrorCodeInvalidArgument, "principal_class must be owner, trusted, or public")
	}
	agentID := strings.TrimSpace(spec.AgentID)
	if agentID == "" {
		agentID = strings.TrimSpace(defaultAgentID)
	}
	scopes := make([]string, 0, len(spec.Scopes))
	for _, sc := range spec.Scopes {
		trimmed := strings.TrimSpace(sc)
		if trimmed == "" {
			return NormalizedAPIKeyCreateSpec{}, errorf(ErrorCodeInvalidArgument, "scopes must not contain empty values")
		}
		if !slices.Contains(scopes, trimmed) {
			scopes = append(scopes, trimmed)
		}
	}
	slices.Sort(scopes)

	var expiresNorm string
	var expiresTime time.Time
	rawExpires := strings.TrimSpace(spec.ExpiresAt)
	if rawExpires != "" {
		parsed, err := time.Parse(time.RFC3339, rawExpires)
		if err != nil {
			return NormalizedAPIKeyCreateSpec{}, errorf(ErrorCodeInvalidArgument, "expires_at must be a valid RFC3339 timestamp")
		}
		parsedUTC := parsed.UTC()
		if !now.IsZero() && !parsedUTC.After(now.UTC()) {
			return NormalizedAPIKeyCreateSpec{}, errorf(ErrorCodeInvalidArgument, "expires_at must be in the future")
		}
		expiresTime = parsedUTC
		expiresNorm = parsedUTC.Format(time.RFC3339)
	}

	return NormalizedAPIKeyCreateSpec{
		Name:           name,
		PrincipalClass: class,
		AgentID:        agentID,
		Scopes:         scopes,
		ExpiresAt:      expiresNorm,
		ExpiresAtTime:  expiresTime,
	}, nil
}

func BuildAPIKeyCreatePayloadSHA256(spec *NormalizedAPIKeyCreateSpec) (string, error) {
	if spec == nil {
		return "", errorf(ErrorCodeInvalidArgument, "api key create spec is required")
	}
	scopes := spec.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return CanonicalSHA256(map[string]any{
		"action":          "create",
		"name":            spec.Name,
		"principal_class": spec.PrincipalClass,
		"agent_id":        spec.AgentID,
		"scopes":          scopes,
		"expires_at":      spec.ExpiresAt,
	})
}

func BuildAPIKeyDeletePayloadSHA256(id string) (string, error) {
	return CanonicalSHA256(map[string]any{
		"action": "delete",
		"id":     strings.TrimSpace(id),
	})
}

func BuildWebAuthnDeletePayloadSHA256(credentialID string) (string, error) {
	return CanonicalSHA256(map[string]any{
		"action":        ActionWebAuthnDelete,
		"credential_id": strings.TrimSpace(credentialID),
	})
}

type Challenge struct {
	Nonce           string                  `json:"nonce"`
	Domain          string                  `json:"domain"`
	DeviceID        string                  `json:"device_id"`
	ActionKind      string                  `json:"action_kind"`
	BaseRevision    int64                   `json:"base_revision"`
	PayloadSHA256   string                  `json:"payload_sha256"`
	ExpiresAt       time.Time               `json:"expires_at"`
	WebAuthnOptions *WebAuthnRequestOptions `json:"webauthn_options,omitempty"`
}

type UnlockProof struct {
	Nonce     string             `json:"nonce"`
	SigFormat string             `json:"sig_format,omitempty"`
	Signature string             `json:"signature,omitempty"`
	WebAuthn  *WebAuthnAssertion `json:"webauthn,omitempty"`
}

func BuildConfigApplyMessage(deviceID, nonce string, baseRevision int64, payloadSHA256 string) ([]byte, error) {
	if strings.TrimSpace(deviceID) == "" || len(nonce) < 32 || baseRevision < 0 || len(payloadSHA256) != 64 {
		return nil, errorf(ErrorCodeUnlockInvalid, "unlock proof fields are incomplete")
	}
	fields := []string{deviceID, nonce, strconv.FormatInt(baseRevision, 10), strings.ToLower(payloadSHA256)}
	for _, f := range fields {
		if strings.ContainsRune(f, 0) {
			return nil, errorf(ErrorCodeUnlockInvalid, "unlock proof fields must not contain NUL bytes")
		}
	}
	var b bytes.Buffer
	b.WriteString(ConfigApplyDomain)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

func (s *Store) IssueChallenge(ctx context.Context, deviceID, ownerID, actionKind string, baseRevision int64, payloadSHA256 string) (*Challenge, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(ownerID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "device_id and owner_id are required")
	}
	if !ValidActionKind(actionKind) {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported action_kind: %q", actionKind)
	}
	if baseRevision < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "base_revision must be non-negative")
	}
	digest := strings.ToLower(strings.TrimSpace(payloadSHA256))
	if len(digest) != 64 {
		return nil, errorf(ErrorCodeInvalidArgument, "payload_sha256 must be 64 hex characters")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, errorf(ErrorCodeInvalidArgument, "payload_sha256 must be valid hex")
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "generate challenge nonce", err)
	}
	nonce := hex.EncodeToString(raw[:])
	now := s.nowUTC()
	expiresAt := now.Add(ChallengeTTL)
	conn := dbsqlite.Conn(ctx, s.db)
	_, _ = conn.ExecContext(ctx, `DELETE FROM app_config_challenge WHERE consumed_at <> '' OR expires_at < ?`, formatUTCNano(now))

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO app_config_challenge (nonce, device_id, owner_id, action_kind, base_revision, payload_sha256, expires_at, consumed_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', ?)`,
		nonce, deviceID, ownerID, actionKind, baseRevision, digest, formatUTCNano(expiresAt), formatUTCNano(now),
	); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "persist config challenge", err)
	}

	ch := &Challenge{
		Nonce:         nonce,
		Domain:        ConfigApplyDomain,
		DeviceID:      deviceID,
		ActionKind:    actionKind,
		BaseRevision:  baseRevision,
		PayloadSHA256: digest,
		ExpiresAt:     expiresAt,
	}

	if creds, listErr := s.ListWebAuthnCredentials(ctx, deviceID); listErr == nil && len(creds) > 0 {
		if msg, msgErr := BuildConfigApplyMessage(deviceID, nonce, baseRevision, digest); msgErr == nil {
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

func (s *Store) VerifyAndConsumeConfigUnlock(ctx context.Context, dev *appdevice.Device, actionKind string, baseRevision int64, payloadSHA256 string, proof *UnlockProof) error {
	return s.VerifyAndConsumeChallenge(ctx, dev, actionKind, baseRevision, payloadSHA256, proof)
}

func (s *Store) VerifyChallengeWithoutConsuming(ctx context.Context, dev *appdevice.Device, actionKind string, baseRevision int64, payloadSHA256 string, proof *UnlockProof) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	return s.verifyChallengeConn(ctx, dbsqlite.Conn(ctx, s.db), dev, actionKind, baseRevision, payloadSHA256, proof, false)
}

func (s *Store) VerifyAndConsumeChallenge(ctx context.Context, dev *appdevice.Device, actionKind string, baseRevision int64, payloadSHA256 string, proof *UnlockProof) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		return s.verifyAndConsumeChallengeConn(txCtx, dbsqlite.Conn(txCtx, s.db), dev, actionKind, baseRevision, payloadSHA256, proof)
	})
}

func (s *Store) verifyAndConsumeChallengeConn(ctx context.Context, conn dbsqlite.Querier, dev *appdevice.Device, actionKind string, baseRevision int64, payloadSHA256 string, proof *UnlockProof) error {
	return s.verifyChallengeConn(ctx, conn, dev, actionKind, baseRevision, payloadSHA256, proof, true)
}

func (s *Store) verifyChallengeConn(ctx context.Context, conn dbsqlite.Querier, dev *appdevice.Device, actionKind string, baseRevision int64, payloadSHA256 string, proof *UnlockProof, consume bool) error {
	if dev == nil || strings.TrimSpace(dev.ID) == "" {
		return errorf(ErrorCodeUnlockInvalid, "authenticated device is required")
	}
	if proof == nil || strings.TrimSpace(proof.Nonce) == "" || (strings.TrimSpace(proof.Signature) == "" && proof.WebAuthn == nil) {
		return errorf(ErrorCodeUnlockRequired, "biometric unlock_proof is required")
	}
	digest := strings.ToLower(strings.TrimSpace(payloadSHA256))
	msg, err := BuildConfigApplyMessage(dev.ID, proof.Nonce, baseRevision, digest)
	if err != nil {
		return err
	}
	if proof.WebAuthn != nil {
		challengeDigest := sha256.Sum256(msg)
		if consume {
			if err := s.verifyWebAuthnAssertionConn(ctx, conn, dev, challengeDigest[:], proof.WebAuthn); err != nil {
				return err
			}
		} else {
			if err := s.verifyWebAuthnAssertionReadOnlyConn(ctx, conn, dev, challengeDigest[:], proof.WebAuthn); err != nil {
				return err
			}
		}
	} else {
		if err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, msg, proof.SigFormat, proof.Signature); err != nil {
			return wrapError(ErrorCodeUnlockInvalid, "unlock signature verification failed", err)
		}
	}

	var storedDeviceID, storedAction, storedDigest, expiresRaw, consumedAt string
	var storedBaseRev int64
	err = conn.QueryRowContext(ctx, `
		SELECT device_id, action_kind, base_revision, payload_sha256, expires_at, consumed_at
		FROM app_config_challenge
		WHERE nonce = ?`, proof.Nonce,
	).Scan(&storedDeviceID, &storedAction, &storedBaseRev, &storedDigest, &expiresRaw, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return errorf(ErrorCodeUnlockInvalid, "unlock challenge not found")
	}
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "lookup unlock challenge", err)
	}
	if consumedAt != "" {
		return errorf(ErrorCodeUnlockInvalid, "unlock challenge has already been consumed")
	}
	if storedDeviceID != dev.ID || storedAction != actionKind || storedBaseRev != baseRevision || storedDigest != digest {
		return errorf(ErrorCodeUnlockInvalid, "unlock challenge does not match request")
	}
	expiresAt, parseErr := time.Parse(utcNanoLayout, expiresRaw)
	if parseErr != nil {
		return errorf(ErrorCodeUnlockInvalid, "unlock challenge expiry is invalid")
	}
	now := s.nowUTC()
	if now.After(expiresAt) {
		return errorf(ErrorCodeUnlockInvalid, "unlock challenge has expired")
	}
	if !consume {
		return nil
	}

	res, err := conn.ExecContext(ctx, `
		UPDATE app_config_challenge
		SET consumed_at = ?
		WHERE nonce = ? AND consumed_at = ''`, formatUTCNano(now), proof.Nonce)
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "consume unlock challenge", err)
	}
	affected, err := res.RowsAffected()
	if err != nil || affected != 1 {
		return errorf(ErrorCodeUnlockInvalid, "unlock challenge has already been consumed")
	}
	return nil
}

func formatUTCNano(t time.Time) string {
	return t.UTC().Format(utcNanoLayout)
}
