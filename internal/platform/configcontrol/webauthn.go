package configcontrol

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	coseAlgES256 = -7
	coseAlgEdDSA = -8

	coseKtyOKP = 1
	coseKtyEC2 = 2

	coseCrvP256    = 1
	coseCrvEd25519 = 6

	authDataFlagUP = 0x01
	authDataFlagUV = 0x04
	authDataFlagAT = 0x40

	webAuthnRegChallengeTTL = 5 * time.Minute
	webAuthnDefaultTimeout  = 60000
	maxCBORDepth            = 8
	maxCBORItems            = 64
	maxCBORPayloadBytes     = 65536
)

type WebAuthnRP struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type WebAuthnUser struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

type WebAuthnPubKeyCredParam struct {
	Type string `json:"type"`
	Alg  int    `json:"alg"`
}

type WebAuthnAuthenticatorSelection struct {
	UserVerification string `json:"userVerification"`
	ResidentKey      string `json:"residentKey,omitempty"`
}

type WebAuthnCredentialDescriptor struct {
	Type       string   `json:"type"`
	ID         string   `json:"id"`
	Transports []string `json:"transports,omitempty"`
}

type WebAuthnCreationOptions struct {
	RP                     WebAuthnRP                     `json:"rp"`
	User                   WebAuthnUser                   `json:"user"`
	Challenge              string                         `json:"challenge"`
	PubKeyCredParams       []WebAuthnPubKeyCredParam      `json:"pubKeyCredParams"`
	AuthenticatorSelection WebAuthnAuthenticatorSelection `json:"authenticatorSelection"`
	Attestation            string                         `json:"attestation"`
	Timeout                int                            `json:"timeout"`
	ExcludeCredentials     []WebAuthnCredentialDescriptor `json:"excludeCredentials,omitempty"`
}

type WebAuthnRequestOptions struct {
	Challenge        string                         `json:"challenge"`
	RPID             string                         `json:"rpId"`
	UserVerification string                         `json:"userVerification"`
	Timeout          int                            `json:"timeout"`
	AllowCredentials []WebAuthnCredentialDescriptor `json:"allowCredentials,omitempty"`
}

type WebAuthnRegistrationResponse struct {
	ClientDataJSON    string   `json:"clientDataJSON"`
	AttestationObject string   `json:"attestationObject"`
	Transports        []string `json:"transports,omitempty"`
}

type WebAuthnRegistrationFinishRequest struct {
	ID       string                       `json:"id"`
	RawID    string                       `json:"rawId,omitempty"`
	Type     string                       `json:"type"`
	Response WebAuthnRegistrationResponse `json:"response"`
}

type WebAuthnAssertion struct {
	CredentialID      string `json:"credential_id"`
	ClientDataJSON    string `json:"client_data_json"`
	AuthenticatorData string `json:"authenticator_data"`
	Signature         string `json:"signature"`
	UserHandle        string `json:"user_handle,omitempty"`
}

type WebAuthnCredential struct {
	CredentialIDB64 string    `json:"credential_id"`
	DeviceID        string    `json:"device_id"`
	OwnerID         string    `json:"owner_id"`
	Alg             int       `json:"alg"`
	AAGUID          string    `json:"aaguid"`
	SignCount       uint32    `json:"sign_count"`
	Transports      []string  `json:"transports"`
	CreatedAt       time.Time `json:"created_at"`
	LastUsedAt      time.Time `json:"last_used_at,omitempty"`
}

type pendingWebAuthnReg struct {
	deviceID  string
	ownerID   string
	challenge string
	expiresAt time.Time
}

type webAuthnRegStore struct {
	mu    sync.Mutex
	items map[string]pendingWebAuthnReg
}

func newWebAuthnRegStore() *webAuthnRegStore {
	return &webAuthnRegStore{items: make(map[string]pendingWebAuthnReg)}
}

func (r *webAuthnRegStore) put(challenge, deviceID, ownerID string, now, expiresAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.items {
		if now.After(v.expiresAt) {
			delete(r.items, k)
		}
	}
	r.items[challenge] = pendingWebAuthnReg{
		deviceID:  deviceID,
		ownerID:   ownerID,
		challenge: challenge,
		expiresAt: expiresAt,
	}
}

func (r *webAuthnRegStore) consume(challenge, deviceID, ownerID string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.items[challenge]
	if !ok {
		return errorf(ErrorCodeWebAuthnInvalid, "registration challenge not found or already consumed")
	}
	delete(r.items, challenge)
	if now.After(item.expiresAt) {
		return errorf(ErrorCodeWebAuthnInvalid, "registration challenge has expired")
	}
	if item.deviceID != deviceID || item.ownerID != ownerID {
		return errorf(ErrorCodeWebAuthnInvalid, "registration challenge does not belong to device")
	}
	return nil
}

func isLoopbackOrWildcardHost(host string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if trimmed == "localhost" || trimmed == "0.0.0.0" || trimmed == "::" {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func ResolveSetupBaseURL(publicBaseURL, listenAddr string) string {
	if raw := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"); raw != "" {
		return raw
	}
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		addr = "127.0.0.1:8285"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || strings.TrimSpace(host) == "" {
		host = "localhost"
		port = "8285"
	}
	host = strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if isLoopbackOrWildcardHost(host) {
		host = "localhost"
	}
	if port == "" || port == "80" {
		return "http://" + host
	}
	return "http://" + net.JoinHostPort(host, port)
}

func ResolveWebAuthnOrigin(publicBaseURL, listenAddr string) (rpID string, origins []string) {
	if raw := strings.TrimSpace(publicBaseURL); raw != "" {
		if parsed, err := url.Parse(raw); err == nil && parsed.Hostname() != "" {
			scheme := strings.ToLower(parsed.Scheme)
			if scheme == "https" || scheme == "http" {
				host := strings.ToLower(parsed.Hostname())
				port := parsed.Port()
				if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
					port = ""
				}
				hostPort := host
				if port != "" {
					hostPort = net.JoinHostPort(host, port)
				}
				return host, []string{scheme + "://" + hostPort}
			}
		}
	}
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		addr = "127.0.0.1:8285"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		host = "localhost"
		port = "8285"
	}
	host = strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if isLoopbackOrWildcardHost(host) {
		host = "localhost"
	}
	if port == "" || port == "80" {
		return host, []string{"http://" + host}
	}
	return host, []string{"http://" + net.JoinHostPort(host, port)}
}

func (s *Store) webAuthnPolicy() (rpID string, origins []string) {
	if strings.TrimSpace(s.webauthnRPID) != "" && len(s.webauthnOrigins) > 0 {
		return s.webauthnRPID, s.webauthnOrigins
	}
	return ResolveWebAuthnOrigin("", "")
}

func (s *Store) BeginWebAuthnRegistration(ctx context.Context, dev *appdevice.Device) (*WebAuthnCreationOptions, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if dev == nil || strings.TrimSpace(dev.ID) == "" || strings.TrimSpace(dev.OwnerID) == "" {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "authenticated web owner device is required")
	}
	if dev.Platform != appdevice.PlatformWeb {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "webauthn passkey registration requires platform web")
	}
	if !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "webauthn passkey registration requires config_admin capability")
	}

	var rawChallenge [32]byte
	if _, err := rand.Read(rawChallenge[:]); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "generate webauthn registration challenge", err)
	}
	challengeB64 := base64.RawURLEncoding.EncodeToString(rawChallenge[:])
	now := s.nowUTC()
	s.webauthnRegs.put(challengeB64, dev.ID, dev.OwnerID, now, now.Add(webAuthnRegChallengeTTL))

	existing, err := s.ListWebAuthnCredentials(ctx, dev.ID)
	if err != nil {
		return nil, err
	}
	exclude := make([]WebAuthnCredentialDescriptor, 0, len(existing))
	for i := range existing {
		exclude = append(exclude, WebAuthnCredentialDescriptor{
			Type:       "public-key",
			ID:         existing[i].CredentialIDB64,
			Transports: existing[i].Transports,
		})
	}

	rpID, _ := s.webAuthnPolicy()
	displayName := strings.TrimSpace(dev.Name)
	if displayName == "" {
		displayName = dev.OwnerID
	}

	return &WebAuthnCreationOptions{
		RP: WebAuthnRP{
			ID:   rpID,
			Name: "Aura Control Plane",
		},
		User: WebAuthnUser{
			ID:          base64.RawURLEncoding.EncodeToString([]byte(dev.OwnerID)),
			Name:        dev.OwnerID,
			DisplayName: displayName,
		},
		Challenge: challengeB64,
		PubKeyCredParams: []WebAuthnPubKeyCredParam{
			{Type: "public-key", Alg: coseAlgES256},
			{Type: "public-key", Alg: coseAlgEdDSA},
		},
		AuthenticatorSelection: WebAuthnAuthenticatorSelection{
			UserVerification: "required",
			ResidentKey:      "preferred",
		},
		Attestation:        "none",
		Timeout:            webAuthnDefaultTimeout,
		ExcludeCredentials: exclude,
	}, nil
}

type webAuthnClientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin,omitempty"`
}

func (s *Store) FinishWebAuthnRegistration(ctx context.Context, dev *appdevice.Device, req *WebAuthnRegistrationFinishRequest) (*WebAuthnCredential, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if dev == nil || strings.TrimSpace(dev.ID) == "" || strings.TrimSpace(dev.OwnerID) == "" {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "authenticated web owner device is required")
	}
	if dev.Platform != appdevice.PlatformWeb {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "webauthn passkey registration requires platform web")
	}
	if !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "webauthn passkey registration requires config_admin capability")
	}
	if req == nil || req.Type != "public-key" {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "credential type must be public-key")
	}

	clientDataBytes, err := decodeBase64URL(req.Response.ClientDataJSON)
	if err != nil {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "invalid clientDataJSON encoding")
	}
	var clientData webAuthnClientData
	if err := json.Unmarshal(clientDataBytes, &clientData); err != nil {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "malformed clientDataJSON")
	}
	if clientData.Type != "webauthn.create" {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "clientDataJSON type must be webauthn.create")
	}
	if clientData.CrossOrigin {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "cross-origin webauthn registration is forbidden")
	}

	rpID, allowedOrigins := s.webAuthnPolicy()
	if !slices.Contains(allowedOrigins, clientData.Origin) {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "clientDataJSON origin %q is not allowed", clientData.Origin)
	}

	now := s.nowUTC()
	if err := s.webauthnRegs.consume(clientData.Challenge, dev.ID, dev.OwnerID, now); err != nil {
		return nil, err
	}

	attObjBytes, err := decodeBase64URL(req.Response.AttestationObject)
	if err != nil {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "invalid attestationObject encoding")
	}
	authData, err := extractAuthDataFromAttestationObject(attObjBytes)
	if err != nil {
		return nil, err
	}

	parsedAtt, err := parseAttestedAuthData(authData, rpID)
	if err != nil {
		return nil, err
	}
	coseKey, err := parseCOSEPublicKey(parsedAtt.coseKeyBytes)
	if err != nil {
		return nil, err
	}

	credIDB64 := base64.RawURLEncoding.EncodeToString(parsedAtt.credentialID)
	if req.ID != "" && req.ID != credIDB64 {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "credential id does not match attested credential data")
	}
	if req.RawID != "" && strings.TrimRight(req.RawID, "=") != credIDB64 {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "credential rawId does not match attested credential data")
	}

	transports := normalizeTransports(req.Response.Transports)
	transportsJSON, err := json.Marshal(transports)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "marshal webauthn transports", err)
	}

	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_webauthn_credential (
			credential_id_b64, device_id, owner_id, public_key_cose, aaguid, sign_count, transports_json, created_at, last_used_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '')`,
		credIDB64, dev.ID, dev.OwnerID, parsedAtt.coseKeyBytes, parsedAtt.aaguid, parsedAtt.signCount, string(transportsJSON), formatUTCNano(now),
	); err != nil {
		return nil, wrapError(ErrorCodeWebAuthnInvalid, "persist webauthn credential", err)
	}

	return &WebAuthnCredential{
		CredentialIDB64: credIDB64,
		DeviceID:        dev.ID,
		OwnerID:         dev.OwnerID,
		Alg:             coseKey.alg,
		AAGUID:          parsedAtt.aaguid,
		SignCount:       parsedAtt.signCount,
		Transports:      transports,
		CreatedAt:       now,
	}, nil
}

func (s *Store) ListWebAuthnCredentials(ctx context.Context, deviceID string) ([]WebAuthnCredential, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT credential_id_b64, device_id, owner_id, public_key_cose, aaguid, sign_count, transports_json, created_at, last_used_at
		FROM app_webauthn_credential
		WHERE device_id = ?
		ORDER BY created_at ASC`, deviceID)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "list webauthn credentials", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]WebAuthnCredential, 0)
	for rows.Next() {
		var cred WebAuthnCredential
		var coseBytes []byte
		var transportsRaw, createdRaw, lastUsedRaw string
		var signCount int64
		if scanErr := rows.Scan(&cred.CredentialIDB64, &cred.DeviceID, &cred.OwnerID, &coseBytes, &cred.AAGUID, &signCount, &transportsRaw, &createdRaw, &lastUsedRaw); scanErr != nil {
			return nil, wrapError(ErrorCodeUnavailable, "scan webauthn credential", scanErr)
		}
		if parsedKey, keyErr := parseCOSEPublicKey(coseBytes); keyErr == nil {
			cred.Alg = parsedKey.alg
		}
		if signCount >= 0 {
			cred.SignCount = uint32(signCount)
		}
		_ = json.Unmarshal([]byte(transportsRaw), &cred.Transports)
		if cred.Transports == nil {
			cred.Transports = []string{}
		}
		if parsed, pErr := time.Parse(utcNanoLayout, createdRaw); pErr == nil {
			cred.CreatedAt = parsed
		}
		if lastUsedRaw != "" {
			if parsed, pErr := time.Parse(utcNanoLayout, lastUsedRaw); pErr == nil {
				cred.LastUsedAt = parsed
			}
		}
		out = append(out, cred)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "iterate webauthn credentials", err)
	}
	return out, nil
}

func (s *Store) CountOwnerWebAuthnCredentials(ctx context.Context, ownerID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	trimmed := strings.TrimSpace(ownerID)
	if trimmed == "" {
		return 0, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	var count int
	if err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM app_webauthn_credential
		WHERE owner_id = ?`, trimmed,
	).Scan(&count); err != nil {
		return 0, wrapError(ErrorCodeUnavailable, "count owner webauthn credentials", err)
	}
	return count, nil
}

func (s *Store) ListOwnerWebAuthnCredentials(ctx context.Context, ownerID string) ([]WebAuthnCredential, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	trimmed := strings.TrimSpace(ownerID)
	if trimmed == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT credential_id_b64, device_id, owner_id, public_key_cose, aaguid, sign_count, transports_json, created_at, last_used_at
		FROM app_webauthn_credential
		WHERE owner_id = ?
		ORDER BY created_at ASC`, trimmed)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "list owner webauthn credentials", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]WebAuthnCredential, 0)
	for rows.Next() {
		var cred WebAuthnCredential
		var coseBytes []byte
		var transportsRaw, createdRaw, lastUsedRaw string
		var signCount int64
		if scanErr := rows.Scan(&cred.CredentialIDB64, &cred.DeviceID, &cred.OwnerID, &coseBytes, &cred.AAGUID, &signCount, &transportsRaw, &createdRaw, &lastUsedRaw); scanErr != nil {
			return nil, wrapError(ErrorCodeUnavailable, "scan owner webauthn credential", scanErr)
		}
		if parsedKey, keyErr := parseCOSEPublicKey(coseBytes); keyErr == nil {
			cred.Alg = parsedKey.alg
		}
		if signCount >= 0 {
			cred.SignCount = uint32(signCount)
		}
		_ = json.Unmarshal([]byte(transportsRaw), &cred.Transports)
		if cred.Transports == nil {
			cred.Transports = []string{}
		}
		if parsed, pErr := time.Parse(utcNanoLayout, createdRaw); pErr == nil {
			cred.CreatedAt = parsed
		}
		if lastUsedRaw != "" {
			if parsed, pErr := time.Parse(utcNanoLayout, lastUsedRaw); pErr == nil {
				cred.LastUsedAt = parsed
			}
		}
		out = append(out, cred)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "iterate owner webauthn credentials", err)
	}
	return out, nil
}

func (s *Store) DeleteWebAuthnCredential(ctx context.Context, dev *appdevice.Device, credentialID string, proof *UnlockProof) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if dev == nil || strings.TrimSpace(dev.ID) == "" || strings.TrimSpace(dev.OwnerID) == "" {
		return errorf(ErrorCodeUnlockInvalid, "authenticated owner device is required")
	}
	if !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		return errorf(ErrorCodeUnlockInvalid, "webauthn credential deletion requires config_admin capability")
	}
	credID := strings.TrimSpace(credentialID)
	if credID == "" {
		return errorf(ErrorCodeInvalidArgument, "credential_id is required")
	}
	payloadSHA, err := BuildWebAuthnDeletePayloadSHA256(credID)
	if err != nil {
		return err
	}
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if err := s.verifyAndConsumeChallengeConn(txCtx, conn, dev, ActionWebAuthnDelete, 0, payloadSHA, proof); err != nil {
			return err
		}
		var exists int
		if qErr := conn.QueryRowContext(txCtx, `
			SELECT COUNT(*)
			FROM app_webauthn_credential
			WHERE credential_id_b64 = ? AND owner_id = ?`,
			credID, dev.OwnerID,
		).Scan(&exists); qErr != nil {
			return wrapError(ErrorCodeUnavailable, "check webauthn credential existence", qErr)
		}
		if exists == 0 {
			return errorf(ErrorCodeWebAuthnNotFound, "webauthn credential not found")
		}
		var totalPasskeys int
		if qErr := conn.QueryRowContext(txCtx, `
			SELECT COUNT(*)
			FROM app_webauthn_credential
			WHERE owner_id = ?`,
			dev.OwnerID,
		).Scan(&totalPasskeys); qErr != nil {
			return wrapError(ErrorCodeUnavailable, "count owner webauthn credentials", qErr)
		}
		remainingPasskeys := totalPasskeys - 1
		if remainingPasskeys < 1 {
			if s.countActiveMobileDevices == nil {
				return errorf(ErrorCodeLastSignInMethod, "cannot remove the last sign-in method")
			}
			mobileCount, mErr := s.countActiveMobileDevices(txCtx, dev.OwnerID)
			if mErr != nil {
				return wrapError(ErrorCodeUnavailable, "count active mobile devices", mErr)
			}
			if mobileCount < 1 {
				return errorf(ErrorCodeLastSignInMethod, "cannot remove the last sign-in method")
			}
		}
		res, delErr := conn.ExecContext(txCtx, `
			DELETE FROM app_webauthn_credential
			WHERE credential_id_b64 = ? AND owner_id = ?`,
			credID, dev.OwnerID,
		)
		if delErr != nil {
			return wrapError(ErrorCodeUnavailable, "delete webauthn credential", delErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil || affected == 0 {
			return errorf(ErrorCodeWebAuthnNotFound, "webauthn credential not found")
		}
		return nil
	})
}

func (s *Store) BuildWebAuthnAssertionOptions(ctx context.Context, deviceID, challengeB64 string) (*WebAuthnRequestOptions, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	challengeB64 = strings.TrimSpace(challengeB64)
	if len(challengeB64) < 32 {
		return nil, errorf(ErrorCodeInvalidArgument, "webauthn challenge must be at least 32 characters")
	}
	rpID, _ := s.webAuthnPolicy()
	var allow []WebAuthnCredentialDescriptor
	if trimmed := strings.TrimSpace(deviceID); trimmed != "" {
		creds, err := s.ListWebAuthnCredentials(ctx, trimmed)
		if err != nil {
			return nil, err
		}
		allow = make([]WebAuthnCredentialDescriptor, 0, len(creds))
		for i := range creds {
			allow = append(allow, WebAuthnCredentialDescriptor{
				Type:       "public-key",
				ID:         creds[i].CredentialIDB64,
				Transports: creds[i].Transports,
			})
		}
	}
	return &WebAuthnRequestOptions{
		Challenge:        challengeB64,
		RPID:             rpID,
		UserVerification: "required",
		Timeout:          webAuthnDefaultTimeout,
		AllowCredentials: allow,
	}, nil
}

func (s *Store) VerifyApprovalWebAuthn(
	ctx context.Context,
	dev *appdevice.Device,
	expectedChallengeDigest []byte,
	assertion *durable.ApprovalWebAuthnAssertion,
) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if assertion == nil {
		return errorf(ErrorCodeUnlockInvalid, "webauthn assertion is required")
	}
	return s.verifyWebAuthnAssertionConn(ctx, dbsqlite.Conn(ctx, s.db), dev, expectedChallengeDigest, &WebAuthnAssertion{
		CredentialID:      assertion.CredentialID,
		ClientDataJSON:    assertion.ClientDataJSON,
		AuthenticatorData: assertion.AuthenticatorData,
		Signature:         assertion.Signature,
		UserHandle:        assertion.UserHandle,
	})
}

func (s *Store) VerifyWebAuthnLoginAssertion(
	ctx context.Context,
	expectedChallengeB64 string,
	expectedDeviceID string,
	assertion *WebAuthnAssertion,
) (string, error) {
	if s == nil || s.db == nil {
		return "", errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if assertion == nil || strings.TrimSpace(assertion.CredentialID) == "" ||
		strings.TrimSpace(assertion.ClientDataJSON) == "" ||
		strings.TrimSpace(assertion.AuthenticatorData) == "" ||
		strings.TrimSpace(assertion.Signature) == "" {
		return "", errorf(ErrorCodeUnlockInvalid, "webauthn assertion fields are incomplete")
	}
	expectedChallengeB64 = strings.TrimSpace(expectedChallengeB64)
	if len(expectedChallengeB64) < 32 {
		return "", errorf(ErrorCodeUnlockInvalid, "invalid webauthn login challenge")
	}

	var matchedDeviceID string
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var deviceID string
		var coseBytes []byte
		var storedSignCount int64
		qErr := conn.QueryRowContext(txCtx, `
			SELECT device_id, public_key_cose, sign_count
			FROM app_webauthn_credential
			WHERE credential_id_b64 = ?`,
			assertion.CredentialID,
		).Scan(&deviceID, &coseBytes, &storedSignCount)
		if errors.Is(qErr, sql.ErrNoRows) {
			return errorf(ErrorCodeUnlockInvalid, "webauthn credential not found")
		}
		if qErr != nil {
			return wrapError(ErrorCodeUnavailable, "lookup webauthn credential", qErr)
		}
		if trimmedExpected := strings.TrimSpace(expectedDeviceID); trimmedExpected != "" && deviceID != trimmedExpected {
			return errorf(ErrorCodeUnlockInvalid, "webauthn credential does not belong to requested device")
		}
		if err := s.verifyAndAdvanceWebAuthnCredential(txCtx, conn, deviceID, coseBytes, storedSignCount, expectedChallengeB64, assertion); err != nil {
			return err
		}
		matchedDeviceID = deviceID
		return nil
	})
	if err != nil {
		return "", err
	}
	return matchedDeviceID, nil
}

func (s *Store) verifyWebAuthnAssertionReadOnlyConn(
	ctx context.Context,
	conn dbsqlite.Querier,
	dev *appdevice.Device,
	expectedChallengeDigest []byte,
	assertion *WebAuthnAssertion,
) error {
	coseBytes, storedSignCount, err := s.loadWebAuthnCredentialForDevice(ctx, conn, dev, assertion)
	if err != nil {
		return err
	}
	expectedChallengeB64 := base64.RawURLEncoding.EncodeToString(expectedChallengeDigest)
	_, err = s.verifyWebAuthnCredentialReadOnly(coseBytes, storedSignCount, expectedChallengeB64, assertion)
	return err
}

func (s *Store) loadWebAuthnCredentialForDevice(
	ctx context.Context,
	conn dbsqlite.Querier,
	dev *appdevice.Device,
	assertion *WebAuthnAssertion,
) (coseBytes []byte, storedSignCount int64, err error) {
	if dev == nil || dev.Platform != appdevice.PlatformWeb {
		return nil, 0, errorf(ErrorCodeUnlockInvalid, "webauthn assertion requires platform web device")
	}
	if assertion == nil || strings.TrimSpace(assertion.CredentialID) == "" ||
		strings.TrimSpace(assertion.ClientDataJSON) == "" ||
		strings.TrimSpace(assertion.AuthenticatorData) == "" ||
		strings.TrimSpace(assertion.Signature) == "" {
		return nil, 0, errorf(ErrorCodeUnlockInvalid, "webauthn assertion fields are incomplete")
	}

	err = conn.QueryRowContext(ctx, `
		SELECT public_key_cose, sign_count
		FROM app_webauthn_credential
		WHERE credential_id_b64 = ? AND device_id = ? AND owner_id = ?`,
		assertion.CredentialID, dev.ID, dev.OwnerID,
	).Scan(&coseBytes, &storedSignCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, errorf(ErrorCodeUnlockInvalid, "webauthn credential not registered for device")
	}
	if err != nil {
		return nil, 0, wrapError(ErrorCodeUnavailable, "lookup webauthn credential", err)
	}
	return coseBytes, storedSignCount, nil
}

func (s *Store) verifyWebAuthnAssertionConn(
	ctx context.Context,
	conn dbsqlite.Querier,
	dev *appdevice.Device,
	expectedChallengeDigest []byte,
	assertion *WebAuthnAssertion,
) error {
	coseBytes, storedSignCount, err := s.loadWebAuthnCredentialForDevice(ctx, conn, dev, assertion)
	if err != nil {
		return err
	}
	expectedChallengeB64 := base64.RawURLEncoding.EncodeToString(expectedChallengeDigest)
	return s.verifyAndAdvanceWebAuthnCredential(ctx, conn, dev.ID, coseBytes, storedSignCount, expectedChallengeB64, assertion)
}

func (s *Store) verifyWebAuthnCredentialReadOnly(
	coseBytes []byte,
	storedSignCount int64,
	expectedChallengeB64 string,
	assertion *WebAuthnAssertion,
) (uint32, error) {
	clientDataBytes, err := decodeBase64URL(assertion.ClientDataJSON)
	if err != nil {
		return 0, errorf(ErrorCodeUnlockInvalid, "invalid webauthn client_data_json")
	}
	var clientData webAuthnClientData
	if err := json.Unmarshal(clientDataBytes, &clientData); err != nil {
		return 0, errorf(ErrorCodeUnlockInvalid, "malformed webauthn client_data_json")
	}
	if clientData.Type != "webauthn.get" {
		return 0, errorf(ErrorCodeUnlockInvalid, "webauthn assertion type must be webauthn.get")
	}
	if clientData.CrossOrigin {
		return 0, errorf(ErrorCodeUnlockInvalid, "cross-origin webauthn assertion is forbidden")
	}

	if subtle.ConstantTimeCompare([]byte(clientData.Challenge), []byte(expectedChallengeB64)) != 1 {
		return 0, errorf(ErrorCodeUnlockInvalid, "webauthn challenge mismatch")
	}

	rpID, allowedOrigins := s.webAuthnPolicy()
	if !slices.Contains(allowedOrigins, clientData.Origin) {
		return 0, errorf(ErrorCodeUnlockInvalid, "webauthn origin %q is not allowed", clientData.Origin)
	}

	authDataBytes, err := decodeBase64URL(assertion.AuthenticatorData)
	if err != nil || len(authDataBytes) < 37 {
		return 0, errorf(ErrorCodeUnlockInvalid, "invalid webauthn authenticator_data")
	}

	rpHash := sha256.Sum256([]byte(rpID))
	if subtle.ConstantTimeCompare(authDataBytes[:32], rpHash[:]) != 1 {
		return 0, errorf(ErrorCodeUnlockInvalid, "webauthn rpIdHash mismatch")
	}

	flags := authDataBytes[32]
	if flags&authDataFlagUP == 0 || flags&authDataFlagUV == 0 {
		return 0, errorf(ErrorCodeUnlockInvalid, "webauthn assertion requires both UP and UV flags")
	}

	newSignCount := binary.BigEndian.Uint32(authDataBytes[33:37])
	if (storedSignCount > 0 || newSignCount > 0) && int64(newSignCount) <= storedSignCount {
		return 0, errorf(ErrorCodeUnlockInvalid, "webauthn sign_count did not advance monotonically")
	}

	sigBytes, err := decodeBase64URL(assertion.Signature)
	if err != nil || len(sigBytes) == 0 {
		return 0, errorf(ErrorCodeUnlockInvalid, "invalid webauthn signature encoding")
	}

	coseKey, err := parseCOSEPublicKey(coseBytes)
	if err != nil {
		return 0, errorf(ErrorCodeUnlockInvalid, "stored webauthn COSE key is invalid")
	}

	clientDataHash := sha256.Sum256(clientDataBytes)
	signedPayload := make([]byte, len(authDataBytes)+len(clientDataHash))
	copy(signedPayload, authDataBytes)
	copy(signedPayload[len(authDataBytes):], clientDataHash[:])

	if err := verifyCOSESignature(coseKey, signedPayload, sigBytes); err != nil {
		return 0, err
	}
	return newSignCount, nil
}

func (s *Store) verifyAndAdvanceWebAuthnCredential(
	ctx context.Context,
	conn dbsqlite.Querier,
	deviceID string,
	coseBytes []byte,
	storedSignCount int64,
	expectedChallengeB64 string,
	assertion *WebAuthnAssertion,
) error {
	newSignCount, err := s.verifyWebAuthnCredentialReadOnly(coseBytes, storedSignCount, expectedChallengeB64, assertion)
	if err != nil {
		return err
	}

	res, err := conn.ExecContext(ctx, `
		UPDATE app_webauthn_credential
		SET sign_count = ?, last_used_at = ?
		WHERE credential_id_b64 = ? AND device_id = ? AND sign_count = ?`,
		int64(newSignCount), formatUTCNano(s.nowUTC()), assertion.CredentialID, deviceID, storedSignCount,
	)
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "update webauthn sign_count", err)
	}
	affected, err := res.RowsAffected()
	if err != nil || affected != 1 {
		return errorf(ErrorCodeUnlockInvalid, "webauthn credential sign_count update conflict")
	}
	return nil
}

type parsedAttestedData struct {
	signCount    uint32
	aaguid       string
	credentialID []byte
	coseKeyBytes []byte
}

func parseAttestedAuthData(authData []byte, rpID string) (*parsedAttestedData, error) {
	if len(authData) < 55 {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "authenticator data too short for attested credential")
	}
	rpHash := sha256.Sum256([]byte(rpID))
	if subtle.ConstantTimeCompare(authData[:32], rpHash[:]) != 1 {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "authenticator data rpIdHash mismatch")
	}
	flags := authData[32]
	if flags&authDataFlagUP == 0 || flags&authDataFlagUV == 0 {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "registration requires user presence and user verification")
	}
	if flags&authDataFlagAT == 0 {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "registration authenticator data missing attested credential flag")
	}
	signCount := binary.BigEndian.Uint32(authData[33:37])
	aaguidBytes := authData[37:53]
	aaguid := formatUUID(aaguidBytes)
	credLen := int(binary.BigEndian.Uint16(authData[53:55]))
	if credLen == 0 || credLen > 1023 || 55+credLen >= len(authData) {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "invalid attested credential id length")
	}
	credID := append([]byte(nil), authData[55:55+credLen]...)
	coseStart := 55 + credLen
	dec := cborDecoder{data: authData[coseStart:]}
	if _, err := dec.decodeValue(0); err != nil {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "invalid COSE public key CBOR: %v", err)
	}
	coseKeyBytes := append([]byte(nil), authData[coseStart:coseStart+dec.pos]...)
	return &parsedAttestedData{
		signCount:    signCount,
		aaguid:       aaguid,
		credentialID: credID,
		coseKeyBytes: coseKeyBytes,
	}, nil
}

type parsedCOSEKey struct {
	alg     int
	ecPub   *ecdsa.PublicKey
	ed25519 ed25519.PublicKey
}

func parseCOSEPublicKey(raw []byte) (*parsedCOSEKey, error) {
	dec := cborDecoder{data: raw}
	val, err := dec.decodeValue(0)
	if err != nil {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "decode COSE key: %v", err)
	}
	if dec.pos != len(raw) {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "trailing bytes in COSE key")
	}
	m, ok := val.(map[int64]any)
	if !ok {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "COSE key must be an integer-keyed CBOR map")
	}
	kty, _ := toInt64(m[1])
	alg, _ := toInt64(m[3])
	crv, _ := toInt64(m[-1])

	switch {
	case kty == coseKtyEC2 && alg == coseAlgES256 && crv == coseCrvP256:
		xBytes, xOK := m[-2].([]byte)
		yBytes, yOK := m[-3].([]byte)
		if !xOK || !yOK || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, errorf(ErrorCodeWebAuthnInvalid, "ES256 COSE key coordinates must be 32 bytes")
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return nil, errorf(ErrorCodeWebAuthnInvalid, "ES256 COSE key is not a valid P-256 point")
		}
		return &parsedCOSEKey{
			alg: coseAlgES256,
			ecPub: &ecdsa.PublicKey{
				Curve: elliptic.P256(),
				X:     new(big.Int).SetBytes(xBytes),
				Y:     new(big.Int).SetBytes(yBytes),
			},
		}, nil

	case kty == coseKtyOKP && alg == coseAlgEdDSA && crv == coseCrvEd25519:
		xBytes, xOK := m[-2].([]byte)
		if !xOK || len(xBytes) != ed25519.PublicKeySize {
			return nil, errorf(ErrorCodeWebAuthnInvalid, "EdDSA COSE key must be 32 bytes")
		}
		if _, err := appdevice.NormalizeDevicePublicKey(appdevice.KeyAlgEd25519, base64.StdEncoding.EncodeToString(xBytes)); err != nil {
			return nil, errorf(ErrorCodeWebAuthnInvalid, "invalid Ed25519 COSE key")
		}
		return &parsedCOSEKey{
			alg:     coseAlgEdDSA,
			ed25519: ed25519.PublicKey(append([]byte(nil), xBytes...)),
		}, nil

	default:
		return nil, errorf(ErrorCodeWebAuthnInvalid, "unsupported COSE key algorithm %d (only ES256 and EdDSA are allowed)", alg)
	}
}

type asn1ECDSASig struct {
	R, S *big.Int
}

func verifyCOSESignature(key *parsedCOSEKey, payload, sig []byte) error {
	switch key.alg {
	case coseAlgES256:
		var parsed asn1ECDSASig
		rest, err := asn1.Unmarshal(sig, &parsed)
		if err != nil || len(rest) != 0 || parsed.R == nil || parsed.S == nil {
			return errorf(ErrorCodeUnlockInvalid, "invalid ES256 ASN.1 DER signature")
		}
		order := elliptic.P256().Params().N
		if parsed.R.Sign() <= 0 || parsed.S.Sign() <= 0 || parsed.R.Cmp(order) >= 0 || parsed.S.Cmp(order) >= 0 {
			return errorf(ErrorCodeUnlockInvalid, "ES256 signature values out of range")
		}
		digest := sha256.Sum256(payload)
		if !ecdsa.Verify(key.ecPub, digest[:], parsed.R, parsed.S) {
			return errorf(ErrorCodeUnlockInvalid, "ES256 webauthn signature verification failed")
		}
		return nil

	case coseAlgEdDSA:
		if len(sig) != ed25519.SignatureSize {
			return errorf(ErrorCodeUnlockInvalid, "invalid EdDSA signature length")
		}
		if !ed25519.Verify(key.ed25519, payload, sig) {
			return errorf(ErrorCodeUnlockInvalid, "EdDSA webauthn signature verification failed")
		}
		return nil

	default:
		return errorf(ErrorCodeUnlockInvalid, "unsupported webauthn COSE algorithm")
	}
}

func extractAuthDataFromAttestationObject(raw []byte) ([]byte, error) {
	dec := cborDecoder{data: raw}
	val, err := dec.decodeValue(0)
	if err != nil {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "decode attestationObject CBOR: %v", err)
	}
	if dec.pos != len(raw) {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "trailing bytes in attestationObject")
	}
	m, ok := val.(map[string]any)
	if !ok {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "attestationObject must be a CBOR map")
	}
	authData, ok := m["authData"].([]byte)
	if !ok || len(authData) < 37 {
		return nil, errorf(ErrorCodeWebAuthnInvalid, "attestationObject missing valid authData")
	}
	return authData, nil
}

// Minimal RFC 8949 CBOR decoder covering WebAuthn attestationObject and COSE_Key structures.
type cborDecoder struct {
	data []byte
	pos  int
}

func (d *cborDecoder) decodeValue(depth int) (any, error) {
	if depth > maxCBORDepth {
		return nil, errors.New("CBOR nesting limit exceeded")
	}
	if d.pos >= len(d.data) {
		return nil, errors.New("unexpected end of CBOR")
	}
	ib := d.data[d.pos]
	d.pos++
	major := ib >> 5
	ai := ib & 0x1f

	arg, err := d.readUintArg(ai)
	if err != nil {
		return nil, err
	}

	switch major {
	case 0:
		if arg > math.MaxInt64 {
			return nil, errors.New("CBOR uint overflows int64")
		}
		return int64(arg), nil
	case 1:
		if arg > math.MaxInt64 {
			return nil, errors.New("CBOR negint overflows int64")
		}
		return -1 - int64(arg), nil
	case 2:
		if arg > maxCBORPayloadBytes {
			return nil, errors.New("CBOR byte string too large")
		}
		n := int(arg)
		if n > len(d.data)-d.pos {
			return nil, errors.New("CBOR byte string out of bounds")
		}
		out := append([]byte(nil), d.data[d.pos:d.pos+n]...)
		d.pos += n
		return out, nil
	case 3:
		if arg > maxCBORPayloadBytes {
			return nil, errors.New("CBOR text string too large")
		}
		n := int(arg)
		if n > len(d.data)-d.pos {
			return nil, errors.New("CBOR text string out of bounds")
		}
		out := string(d.data[d.pos : d.pos+n])
		d.pos += n
		return out, nil
	case 4:
		if arg > maxCBORItems {
			return nil, errors.New("CBOR array too large")
		}
		arr := make([]any, 0, int(arg))
		for range int(arg) {
			v, err := d.decodeValue(depth + 1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	case 5:
		if arg > maxCBORItems {
			return nil, errors.New("CBOR map too large")
		}
		intMap := make(map[int64]any, int(arg))
		strMap := make(map[string]any, int(arg))
		allInt := true
		allStr := true
		for range int(arg) {
			k, err := d.decodeValue(depth + 1)
			if err != nil {
				return nil, err
			}
			v, err := d.decodeValue(depth + 1)
			if err != nil {
				return nil, err
			}
			switch key := k.(type) {
			case int64:
				allStr = false
				if _, dup := intMap[key]; dup {
					return nil, errors.New("duplicate integer key in CBOR map")
				}
				intMap[key] = v
			case string:
				allInt = false
				if _, dup := strMap[key]; dup {
					return nil, errors.New("duplicate string key in CBOR map")
				}
				strMap[key] = v
			default:
				return nil, errors.New("unsupported CBOR map key type")
			}
		}
		if allInt && len(intMap) > 0 {
			return intMap, nil
		}
		if allStr {
			return strMap, nil
		}
		return strMap, nil
	case 7:
		switch ai {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22, 23:
			return struct{}{}, nil
		default:
			return nil, fmt.Errorf("unsupported CBOR simple value %d", ai)
		}
	default:
		return nil, fmt.Errorf("unsupported CBOR major type %d", major)
	}
}

func (d *cborDecoder) readUintArg(ai byte) (uint64, error) {
	switch {
	case ai < 24:
		return uint64(ai), nil
	case ai == 24:
		if d.pos+1 > len(d.data) {
			return 0, errors.New("truncated CBOR uint8")
		}
		v := uint64(d.data[d.pos])
		d.pos++
		return v, nil
	case ai == 25:
		if d.pos+2 > len(d.data) {
			return 0, errors.New("truncated CBOR uint16")
		}
		v := uint64(binary.BigEndian.Uint16(d.data[d.pos : d.pos+2]))
		d.pos += 2
		return v, nil
	case ai == 26:
		if d.pos+4 > len(d.data) {
			return 0, errors.New("truncated CBOR uint32")
		}
		v := uint64(binary.BigEndian.Uint32(d.data[d.pos : d.pos+4]))
		d.pos += 4
		return v, nil
	case ai == 27:
		if d.pos+8 > len(d.data) {
			return 0, errors.New("truncated CBOR uint64")
		}
		v := binary.BigEndian.Uint64(d.data[d.pos : d.pos+8])
		d.pos += 8
		return v, nil
	default:
		return 0, fmt.Errorf("unsupported CBOR additional info %d", ai)
	}
}

func toInt64(v any) (int64, bool) {
	n, ok := v.(int64)
	return n, ok
}

func decodeBase64URL(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, errors.New("empty base64url string")
	}
	trimmed = strings.TrimRight(trimmed, "=")
	if decoded, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil {
		return decoded, nil
	}
	return base64.RawStdEncoding.DecodeString(trimmed)
}

func formatUUID(b []byte) string {
	if len(b) != 16 {
		return ""
	}
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func normalizeTransports(in []string) []string {
	out := make([]string, 0, len(in))
	for _, t := range in {
		cleaned := strings.ToLower(strings.TrimSpace(t))
		switch cleaned {
		case "usb", "nfc", "ble", "hybrid", "internal":
			if !slices.Contains(out, cleaned) {
				out = append(out, cleaned)
			}
		}
	}
	return out
}

func EncodeCBORUint(buf *bytes.Buffer, major byte, val uint64) {
	prefix := major << 5
	switch {
	case val < 24:
		buf.WriteByte(prefix | byte(val))
	case val <= 0xff:
		buf.WriteByte(prefix | 24)
		buf.WriteByte(byte(val))
	case val <= 0xffff:
		buf.WriteByte(prefix | 25)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(val))
		buf.Write(b[:])
	case val <= 0xffffffff:
		buf.WriteByte(prefix | 26)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(val))
		buf.Write(b[:])
	default:
		buf.WriteByte(prefix | 27)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], val)
		buf.Write(b[:])
	}
}
