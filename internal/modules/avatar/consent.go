package avatar

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

const (
	consentMessagePrefix    = "aura-avatar-consent-v1"
	consentChallengeTTL     = 60 * time.Second
	consentChallengeMaxSize = 1024
	consentMaxClockSkew     = 5 * time.Minute
)

type OwnerDeviceKey struct {
	DeviceID     string
	OwnerID      string
	PublicKeyAlg string
	PublicKeyB64 string
	Revoked      bool
}

type DeviceKeyLookup interface {
	GetOwnerDevice(ctx context.Context, ownerID, deviceID string) (OwnerDeviceKey, error)
}

type challengeEntry struct {
	ownerID   string
	deviceID  string
	expiresAt time.Time
}

type ConsentChallengeStore struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]challengeEntry
}

func NewConsentChallengeStore(now func() time.Time) *ConsentChallengeStore {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &ConsentChallengeStore{
		now:     now,
		entries: map[string]challengeEntry{},
	}
}

func (c *ConsentChallengeStore) Issue(ownerID, deviceID string) (ConsentChallenge, error) {
	cleanOwner := strings.TrimSpace(ownerID)
	cleanDevice := strings.TrimSpace(deviceID)
	if cleanOwner == "" || cleanDevice == "" {
		return ConsentChallenge{}, errorf(ErrorCodeInvalidArgument, "owner_id and device_id are required")
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ConsentChallenge{}, wrapErr(ErrorCodeUnavailable, "generate consent challenge nonce", err)
	}
	nonce := hex.EncodeToString(raw[:])
	now := c.now().UTC()
	exp := now.Add(consentChallengeTTL)

	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if !e.expiresAt.After(now) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) >= consentChallengeMaxSize {
		return ConsentChallenge{}, errorf(ErrorCodeUnavailable, "consent challenge capacity reached")
	}
	c.entries[nonce] = challengeEntry{
		ownerID:   cleanOwner,
		deviceID:  cleanDevice,
		expiresAt: exp,
	}
	return ConsentChallenge{
		DeviceID:  cleanDevice,
		Nonce:     nonce,
		ExpiresAt: exp,
	}, nil
}

func (c *ConsentChallengeStore) Consume(ownerID, deviceID, nonce string) bool {
	cleanNonce := strings.TrimSpace(nonce)
	if cleanNonce == "" {
		return false
	}
	now := c.now().UTC()
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[cleanNonce]
	if !ok {
		return false
	}
	delete(c.entries, cleanNonce)
	if !entry.expiresAt.After(now) {
		return false
	}
	return entry.ownerID == strings.TrimSpace(ownerID) && entry.deviceID == strings.TrimSpace(deviceID)
}

func BuildConsentMessage(ownerID, subjectType, subjectLabel, statementSHA256, deviceID, challengeNonce, signedAt string, biometricVerified bool) ([]byte, error) {
	bioField := "biometric:false"
	if biometricVerified {
		bioField = "biometric:true"
	}
	fields := []string{
		strings.TrimSpace(ownerID),
		strings.TrimSpace(subjectType),
		strings.TrimSpace(subjectLabel),
		strings.ToLower(strings.TrimSpace(statementSHA256)),
		strings.TrimSpace(deviceID),
		strings.TrimSpace(challengeNonce),
		strings.TrimSpace(signedAt),
		bioField,
	}
	for _, f := range fields {
		if f == "" {
			return nil, errorf(ErrorCodeInvalidArgument, "consent message fields must be non-empty")
		}
		if strings.ContainsRune(f, 0) {
			return nil, errorf(ErrorCodeInvalidArgument, "consent message fields must not contain null bytes")
		}
	}
	var b bytes.Buffer
	b.WriteString(consentMessagePrefix)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

type ValidatedConsentRequest struct {
	SubjectType            string
	SubjectLabel           string
	ConsentStatementSHA256 string
	OwnerDeviceID          string
	OwnerSignatureAlg      string
	OwnerSignatureFormat   string
	OwnerSignatureB64      string
	ChallengeNonce         string
	SignedAt               string
}

func ValidateConsentRequest(req *RecordConsentRequest, now time.Time) (ValidatedConsentRequest, error) {
	if req == nil {
		return ValidatedConsentRequest{}, errorf(ErrorCodeInvalidArgument, "consent request is required")
	}
	subjectType := strings.ToLower(strings.TrimSpace(req.SubjectType))
	switch subjectType {
	case SubjectSelfOwner, SubjectConsentedThirdParty:
	case LikenessPublicFigure, "celebrity", "unconsented_third_party":
		return ValidatedConsentRequest{}, errorf(ErrorCodeImpersonationRefused, "public figure or unconsented third-party likenesses are prohibited")
	default:
		return ValidatedConsentRequest{}, errorf(ErrorCodeInvalidArgument, "subject_type must be self_owner or consented_third_party")
	}
	subjectLabel := strings.TrimSpace(req.SubjectLabel)
	if subjectLabel == "" || utf8.RuneCountInString(subjectLabel) > MaxSubjectLabelRunes || strings.ContainsRune(subjectLabel, 0) {
		return ValidatedConsentRequest{}, errorf(ErrorCodeInvalidArgument, "subject_label must be between 1 and 120 characters")
	}
	statementSHA256 := strings.ToLower(strings.TrimSpace(req.ConsentStatementSHA256))
	if len(statementSHA256) != 64 {
		return ValidatedConsentRequest{}, errorf(ErrorCodeInvalidArgument, "consent_statement_sha256 must be a 64-character hex digest")
	}
	if _, decErr := hex.DecodeString(statementSHA256); decErr != nil {
		return ValidatedConsentRequest{}, errorf(ErrorCodeInvalidArgument, "consent_statement_sha256 must be valid hex")
	}
	deviceID := strings.TrimSpace(req.OwnerDeviceID)
	if deviceID == "" || strings.ContainsRune(deviceID, 0) {
		return ValidatedConsentRequest{}, errorf(ErrorCodeInvalidArgument, "owner_device_id is required")
	}
	sigAlg := strings.ToLower(strings.TrimSpace(req.OwnerSignatureAlg))
	switch sigAlg {
	case SigAlgEd25519, SigAlgECDSAP256:
	default:
		return ValidatedConsentRequest{}, errorf(ErrorCodeConsentSignatureInvalid, "owner_signature_alg must be ed25519 or ecdsa_p256")
	}
	sigB64 := strings.TrimSpace(req.OwnerSignatureB64)
	if sigB64 == "" {
		return ValidatedConsentRequest{}, errorf(ErrorCodeConsentSignatureInvalid, "owner_signature_b64 is required")
	}
	challengeNonce := strings.TrimSpace(req.ChallengeNonce)
	if len(challengeNonce) < 32 || strings.ContainsRune(challengeNonce, 0) {
		return ValidatedConsentRequest{}, errorf(ErrorCodeLikenessConsentRequired, "server-issued step-up challenge_nonce is required")
	}
	signedAtRaw := strings.TrimSpace(req.SignedAt)
	signedAtTime, parseErr := time.Parse(time.RFC3339Nano, signedAtRaw)
	if parseErr != nil {
		return ValidatedConsentRequest{}, errorf(ErrorCodeConsentSignatureInvalid, "signed_at must be a valid RFC3339 timestamp")
	}
	skew := now.UTC().Sub(signedAtTime.UTC())
	if skew < -consentMaxClockSkew || skew > consentMaxClockSkew {
		return ValidatedConsentRequest{}, errorf(ErrorCodeConsentSignatureInvalid, "consent signed_at timestamp is outside allowed skew window")
	}
	sigFormat := strings.ToLower(strings.TrimSpace(req.OwnerSignatureFormat))
	if !req.BiometricVerified {
		return ValidatedConsentRequest{}, errorf(ErrorCodeLikenessConsentRequired, "biometric verification is required to record likeness consent")
	}
	return ValidatedConsentRequest{
		SubjectType:            subjectType,
		SubjectLabel:           subjectLabel,
		ConsentStatementSHA256: statementSHA256,
		OwnerDeviceID:          deviceID,
		OwnerSignatureAlg:      sigAlg,
		OwnerSignatureFormat:   sigFormat,
		OwnerSignatureB64:      sigB64,
		ChallengeNonce:         challengeNonce,
		SignedAt:               signedAtRaw,
	}, nil
}

func VerifyOwnerConsentSignature(ctx context.Context, lookup DeviceKeyLookup, challenges *ConsentChallengeStore, ownerID string, req *RecordConsentRequest, now time.Time) (ValidatedConsentRequest, error) {
	if lookup == nil {
		return ValidatedConsentRequest{}, errorf(ErrorCodeUnavailable, "device key lookup is unavailable")
	}
	if challenges == nil {
		return ValidatedConsentRequest{}, errorf(ErrorCodeUnavailable, "consent challenge store is unavailable")
	}
	v, err := ValidateConsentRequest(req, now)
	if err != nil {
		return ValidatedConsentRequest{}, err
	}
	if !challenges.Consume(ownerID, v.OwnerDeviceID, v.ChallengeNonce) {
		return ValidatedConsentRequest{}, errorf(ErrorCodeConsentSignatureInvalid, "consent step-up challenge nonce is invalid, expired, or already used")
	}
	devKey, err := lookup.GetOwnerDevice(ctx, ownerID, v.OwnerDeviceID)
	if err != nil {
		return ValidatedConsentRequest{}, wrapErr(ErrorCodeConsentSignatureInvalid, "paired owner device not found for consent signature", err)
	}
	if devKey.Revoked || devKey.OwnerID != ownerID || devKey.DeviceID != v.OwnerDeviceID {
		return ValidatedConsentRequest{}, errorf(ErrorCodeConsentSignatureInvalid, "owner device is revoked or does not belong to owner")
	}
	if strings.ToLower(strings.TrimSpace(devKey.PublicKeyAlg)) != v.OwnerSignatureAlg {
		return ValidatedConsentRequest{}, errorf(ErrorCodeConsentSignatureInvalid, "consent signature algorithm does not match paired device key")
	}
	normalizedPub, err := appdevice.NormalizeDevicePublicKey(devKey.PublicKeyAlg, devKey.PublicKeyB64)
	if err != nil {
		return ValidatedConsentRequest{}, wrapErr(ErrorCodeConsentSignatureInvalid, "paired device public key is invalid", err)
	}
	msg, err := BuildConsentMessage(ownerID, v.SubjectType, v.SubjectLabel, v.ConsentStatementSHA256, v.OwnerDeviceID, v.ChallengeNonce, v.SignedAt, true)
	if err != nil {
		return ValidatedConsentRequest{}, err
	}
	if err := verifySignatureWithFormatFallback(v.OwnerSignatureAlg, normalizedPub, msg, v.OwnerSignatureFormat, v.OwnerSignatureB64); err != nil {
		return ValidatedConsentRequest{}, wrapErr(ErrorCodeConsentSignatureInvalid, "consent signature verification failed", err)
	}
	return v, nil
}

func verifySignatureWithFormatFallback(sigAlg, normalizedPub string, msg []byte, sigFormat, sigB64 string) error {
	if sigAlg == SigAlgEd25519 {
		if sigFormat == "" {
			sigFormat = appdevice.SigFormatEd25519
		}
		return appdevice.VerifyDeviceUnlockSignature(appdevice.KeyAlgEd25519, normalizedPub, msg, sigFormat, sigB64)
	}
	if sigFormat != "" {
		return appdevice.VerifyDeviceUnlockSignature(appdevice.KeyAlgECDSAP256, normalizedPub, msg, sigFormat, sigB64)
	}
	rawSig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return err
	}
	if len(rawSig) == 64 {
		if verifyErr := appdevice.VerifyDeviceUnlockSignature(appdevice.KeyAlgECDSAP256, normalizedPub, msg, appdevice.SigFormatP1363, sigB64); verifyErr == nil {
			return nil
		}
	}
	return appdevice.VerifyDeviceUnlockSignature(appdevice.KeyAlgECDSAP256, normalizedPub, msg, appdevice.SigFormatASN1DER, sigB64)
}

func ValidateLikenessClass(raw string) (string, error) {
	class := strings.ToLower(strings.TrimSpace(raw))
	switch class {
	case "", LikenessSyntheticAI:
		return LikenessSyntheticAI, nil
	case LikenessRealPerson:
		return LikenessRealPerson, nil
	case LikenessPublicFigure, "celebrity", "unconsented_third_party":
		return "", errorf(ErrorCodeImpersonationRefused, "public figure or unconsented likenesses are prohibited")
	default:
		return "", errorf(ErrorCodeInvalidArgument, "likeness_class must be synthetic_ai or real_person")
	}
}
