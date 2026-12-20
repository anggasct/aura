package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubUnlockOperations struct {
	requestDigest string
	previewDigest string
	executed      int
}

func (s *stubUnlockOperations) Catalog() []operation.ChatGroup {
	return nil
}

func (s *stubUnlockOperations) Operation(id string) (*operation.Descriptor, error) {
	return &operation.Descriptor{
		ID:      id,
		Summary: "Rewind workspace to checkpoint",
		Risk:    operation.RiskDestructive,
	}, nil
}

func (s *stubUnlockOperations) Preview(_ context.Context, _ *operation.Caller, operationID string, raw json.RawMessage) (operation.ChatPreview, error) {
	return operation.ChatPreview{
		OperationID:    operationID,
		RequestDigest:  s.requestDigest,
		PreviewDigest:  s.previewDigest,
		Lines:          []string{"Will restore 2 files"},
		UnlockRequired: true,
		Input:          raw,
	}, nil
}

func (s *stubUnlockOperations) Confirm(_ context.Context, _ *operation.Caller, operationID string, raw json.RawMessage, previewDigest string) (operation.ChatPreview, error) {
	return operation.ChatPreview{
		OperationID:   operationID,
		RequestDigest: s.requestDigest,
		PreviewDigest: previewDigest,
		Input:         raw,
	}, nil
}

func (s *stubUnlockOperations) Execute(_ context.Context, exec *operation.ChatExecution) (operation.ChatResult, error) {
	s.executed++
	return operation.ChatResult{
		OperationID:   exec.OperationID,
		Data:          json.RawMessage(`{"rewound":true}`),
		Lines:         []string{"Rewound successfully"},
		RequestDigest: s.requestDigest,
		Performed:     true,
	}, nil
}

func TestApprovalAndOperationUnlockSupportsWebAuthnPasskeyAndP256(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "webauthn_approval.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const (
		origin = "https://aura.kirana.dev"
		rpID   = "aura.kirana.dev"
	)
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    rpID,
			Origins: []string{origin},
		},
	})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	approvalCards := durablesqlite.NewApprovalCardStore(db)
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:               db,
		ApprovalCards:    approvalCards,
		WebAuthnVerifier: ccStore,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: devStore,
	})

	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey P-256: %v", err)
	}
	p256DER, err := x509.MarshalPKIXPublicKey(&p256Priv.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	webDev, webToken, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Browser Passkey Device",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(p256DER),
		Capabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}
	credIDB64, passkeyPriv := enrollTestES256Passkey(t, ccStore, webDev, rpID, origin)

	ops := &stubUnlockOperations{
		requestDigest: strings.Repeat("1a", 32),
		previewDigest: strings.Repeat("2b", 32),
	}
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = origin
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Store:            devStore,
		ApprovalCards:    approvalCards,
		ApprovalResolver: resolver,
		WebAuthn:         ccStore,
		Operations:       ops,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	argDigest := strings.Repeat("aa", 32)
	prevDigest := strings.Repeat("bb", 32)
	card := &durable.ApprovalCard{
		TokenID:         "tok-webauthn-1",
		ApprovalID:      "appr-webauthn-1",
		Kind:            durable.ApprovalKindPurchase,
		Channel:         durable.ApprovalChannelApp,
		RequesterClass:  string(principal.ClassOwner),
		State:           durable.ApprovalCardStatePending,
		RiskClass:       durable.ApprovalRiskDestructive,
		FreshApproval:   true,
		ToolName:        "workspace.delete",
		ArgumentsDigest: argDigest,
		PreviewDigest:   prevDigest,
		CreatedAt:       time.Now().UTC(),
		ExpiresAt:       time.Now().UTC().Add(10 * time.Minute),
	}
	if err := approvalCards.CreateCard(ctx, card); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	chalReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/approvals/"+card.TokenID+"/challenge", http.NoBody)
	chalReq.Header.Set("Authorization", "Bearer "+webToken)
	chalRec := httptest.NewRecorder()
	h.ServeHTTP(chalRec, chalReq)
	if chalRec.Code != http.StatusOK {
		t.Fatalf("approval challenge status = %d body=%s", chalRec.Code, chalRec.Body.String())
	}
	var chalResp struct {
		Nonce           string                                `json:"nonce"`
		WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options"`
	}
	if err := json.Unmarshal(chalRec.Body.Bytes(), &chalResp); err != nil {
		t.Fatalf("decode approval challenge: %v", err)
	}
	if chalResp.WebAuthnOptions == nil || chalResp.WebAuthnOptions.RPID != rpID || len(chalResp.WebAuthnOptions.AllowCredentials) != 1 {
		t.Fatalf("expected populated webauthn_options on approval challenge, got %+v", chalResp.WebAuthnOptions)
	}

	noUV := signTestWebAuthnES256(t, passkeyPriv, credIDB64, chalResp.WebAuthnOptions.Challenge, origin, rpID, 0x01, 1)
	badResolve := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/approvals/"+card.TokenID+"/resolve", bytes.NewReader(mustJSON(t, map[string]any{
		"action":           durable.ApprovalActionApprove,
		"arguments_digest": argDigest,
		"preview_digest":   prevDigest,
		"unlock_proof": map[string]any{
			"nonce":    chalResp.Nonce,
			"webauthn": noUV,
		},
	})))
	badResolve.Header.Set("Authorization", "Bearer "+webToken)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badResolve)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on missing UV flag in approval resolve, got %d body=%s", badRec.Code, badRec.Body.String())
	}

	validAssertion := signTestWebAuthnES256(t, passkeyPriv, credIDB64, chalResp.WebAuthnOptions.Challenge, origin, rpID, 0x01|0x04, 1)
	okResolve := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/approvals/"+card.TokenID+"/resolve", bytes.NewReader(mustJSON(t, map[string]any{
		"action":           durable.ApprovalActionApprove,
		"arguments_digest": argDigest,
		"preview_digest":   prevDigest,
		"unlock_proof": map[string]any{
			"nonce":    chalResp.Nonce,
			"webauthn": validAssertion,
		},
	})))
	okResolve.Header.Set("Authorization", "Bearer "+webToken)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okResolve)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid WebAuthn approval resolve status = %d body=%s", okRec.Code, okRec.Body.String())
	}

	prevReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind/preview", bytes.NewReader(mustJSON(t, map[string]any{
		"input": map[string]any{"target": "chk_1"},
	})))
	prevReq.Header.Set("Authorization", "Bearer "+webToken)
	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("operation preview status = %d body=%s", prevRec.Code, prevRec.Body.String())
	}
	var prevResp struct {
		UnlockChallenge struct {
			Nonce           string                                `json:"nonce"`
			WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options"`
		} `json:"unlock_challenge"`
		WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options"`
	}
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prevResp); err != nil {
		t.Fatalf("decode operation preview: %v", err)
	}
	if prevResp.WebAuthnOptions == nil || prevResp.UnlockChallenge.WebAuthnOptions == nil {
		t.Fatalf("expected webauthn_options on operation preview")
	}

	nonMonotonic := signTestWebAuthnES256(t, passkeyPriv, credIDB64, prevResp.WebAuthnOptions.Challenge, origin, rpID, 0x01|0x04, 1)
	badOpExec := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSON(t, map[string]any{
		"input":          map[string]any{"target": "chk_1"},
		"preview_digest": ops.previewDigest,
		"unlock_proof": map[string]any{
			"nonce":    prevResp.UnlockChallenge.Nonce,
			"webauthn": nonMonotonic,
		},
	})))
	badOpExec.Header.Set("Authorization", "Bearer "+webToken)
	badOpRec := httptest.NewRecorder()
	h.ServeHTTP(badOpRec, badOpExec)
	if badOpRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-monotonic sign_count=1, got %d", badOpRec.Code)
	}

	monotonic := signTestWebAuthnES256(t, passkeyPriv, credIDB64, prevResp.WebAuthnOptions.Challenge, origin, rpID, 0x01|0x04, 2)
	okOpExec := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSON(t, map[string]any{
		"input":          map[string]any{"target": "chk_1"},
		"preview_digest": ops.previewDigest,
		"unlock_proof": map[string]any{
			"nonce":    prevResp.UnlockChallenge.Nonce,
			"webauthn": monotonic,
		},
	})))
	okOpExec.Header.Set("Authorization", "Bearer "+webToken)
	okOpRec := httptest.NewRecorder()
	h.ServeHTTP(okOpRec, okOpExec)
	if okOpRec.Code != http.StatusOK {
		t.Fatalf("valid WebAuthn operation execute status = %d body=%s", okOpRec.Code, okOpRec.Body.String())
	}

	replayOp := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSON(t, map[string]any{
		"input":          map[string]any{"target": "chk_1"},
		"preview_digest": ops.previewDigest,
		"unlock_proof": map[string]any{
			"nonce":    prevResp.UnlockChallenge.Nonce,
			"webauthn": monotonic,
		},
	})))
	replayOp.Header.Set("Authorization", "Bearer "+webToken)
	replayOpRec := httptest.NewRecorder()
	h.ServeHTTP(replayOpRec, replayOp)
	if replayOpRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on replayed operation unlock proof, got %d", replayOpRec.Code)
	}

	opChalReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind/challenge", bytes.NewReader(mustJSON(t, map[string]any{
		"request_digest": ops.requestDigest,
		"preview_digest": ops.previewDigest,
	})))
	opChalReq.Header.Set("Authorization", "Bearer "+webToken)
	opChalRec := httptest.NewRecorder()
	h.ServeHTTP(opChalRec, opChalReq)
	if opChalRec.Code != http.StatusOK {
		t.Fatalf("operation challenge status = %d body=%s", opChalRec.Code, opChalRec.Body.String())
	}
	var opChalResp struct {
		Nonce           string                                `json:"nonce"`
		WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options"`
	}
	if err := json.Unmarshal(opChalRec.Body.Bytes(), &opChalResp); err != nil {
		t.Fatalf("decode operation challenge: %v", err)
	}
	if opChalResp.WebAuthnOptions == nil || opChalResp.WebAuthnOptions.Challenge == "" {
		t.Fatalf("expected webauthn_options on /operations/{id}/challenge")
	}

	msg, err := appdevice.BuildOperationUnlockMessage("sessions.rewind", webDev.ID, ops.requestDigest, ops.previewDigest, opChalResp.Nonce)
	if err != nil {
		t.Fatalf("BuildOperationUnlockMessage: %v", err)
	}
	digest := sha256.Sum256(msg)
	p256Sig, err := ecdsa.SignASN1(rand.Reader, p256Priv, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.SignASN1: %v", err)
	}
	p256Exec := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSON(t, map[string]any{
		"input":          map[string]any{"target": "chk_1"},
		"preview_digest": ops.previewDigest,
		"unlock_proof": map[string]any{
			"nonce":         opChalResp.Nonce,
			"sig_format":    appdevice.SigFormatASN1DER,
			"signature_b64": base64.StdEncoding.EncodeToString(p256Sig),
		},
	})))
	p256Exec.Header.Set("Authorization", "Bearer "+webToken)
	p256Rec := httptest.NewRecorder()
	h.ServeHTTP(p256Rec, p256Exec)
	if p256Rec.Code != http.StatusOK {
		t.Fatalf("ECDSA P-256 fallback operation execute status = %d body=%s", p256Rec.Code, p256Rec.Body.String())
	}
	if ops.executed != 2 {
		t.Fatalf("expected 2 executed operations (WebAuthn + P-256), got %d", ops.executed)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey Ed25519: %v", err)
	}
	edRegOpts, err := ccStore.BeginWebAuthnRegistration(ctx, webDev)
	if err != nil {
		t.Fatalf("BeginWebAuthnRegistration EdDSA: %v", err)
	}
	edCredID := []byte("web-passkey-cred-eddsa")
	edCredIDB64 := base64.RawURLEncoding.EncodeToString(edCredID)
	edRegCD := mustJSON(t, map[string]any{
		"type":      "webauthn.create",
		"challenge": edRegOpts.Challenge,
		"origin":    origin,
	})
	edAttObj := buildTestAttestationObject(rpID, 0x01|0x04|0x40, 0, edCredID, buildTestEdDSACOSEKey(edPub))
	if _, err := ccStore.FinishWebAuthnRegistration(ctx, webDev, &configcontrol.WebAuthnRegistrationFinishRequest{
		ID:   edCredIDB64,
		Type: "public-key",
		Response: configcontrol.WebAuthnRegistrationResponse{
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(edRegCD),
			AttestationObject: base64.RawURLEncoding.EncodeToString(edAttObj),
		},
	}); err != nil {
		t.Fatalf("FinishWebAuthnRegistration EdDSA: %v", err)
	}

	edOpChalReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind/challenge", bytes.NewReader(mustJSON(t, map[string]any{
		"request_digest": ops.requestDigest,
		"preview_digest": ops.previewDigest,
	})))
	edOpChalReq.Header.Set("Authorization", "Bearer "+webToken)
	edOpChalRec := httptest.NewRecorder()
	h.ServeHTTP(edOpChalRec, edOpChalReq)
	if edOpChalRec.Code != http.StatusOK {
		t.Fatalf("EdDSA operation challenge status = %d", edOpChalRec.Code)
	}
	var edOpChal struct {
		Nonce           string                                `json:"nonce"`
		WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options"`
	}
	_ = json.Unmarshal(edOpChalRec.Body.Bytes(), &edOpChal)
	edAssertCD := mustJSON(t, map[string]any{
		"type":      "webauthn.get",
		"challenge": edOpChal.WebAuthnOptions.Challenge,
		"origin":    origin,
	})
	edAssertAD := buildTestAuthData(rpID, 0x01|0x04, 1)
	edAssertCDHash := sha256.Sum256(edAssertCD)
	edSigned := append(append([]byte(nil), edAssertAD...), edAssertCDHash[:]...)
	edSig := ed25519.Sign(edPriv, edSigned)
	edOpExec := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSON(t, map[string]any{
		"input":          map[string]any{"target": "chk_1"},
		"preview_digest": ops.previewDigest,
		"unlock_proof": map[string]any{
			"nonce": edOpChal.Nonce,
			"webauthn": map[string]any{
				"credential_id":      edCredIDB64,
				"client_data_json":   base64.RawURLEncoding.EncodeToString(edAssertCD),
				"authenticator_data": base64.RawURLEncoding.EncodeToString(edAssertAD),
				"signature":          base64.RawURLEncoding.EncodeToString(edSig),
			},
		},
	})))
	edOpExec.Header.Set("Authorization", "Bearer "+webToken)
	edOpRec := httptest.NewRecorder()
	h.ServeHTTP(edOpRec, edOpExec)
	if edOpRec.Code != http.StatusOK {
		t.Fatalf("EdDSA WebAuthn operation execute status = %d body=%s", edOpRec.Code, edOpRec.Body.String())
	}
	if ops.executed != 3 {
		t.Fatalf("expected 3 executed operations (ES256 + P-256 + EdDSA), got %d", ops.executed)
	}
}
