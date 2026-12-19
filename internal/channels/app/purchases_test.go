package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type stubAppPurchasesService struct {
	listRaw      json.RawMessage
	detailRaw    json.RawMessage
	reconcileRaw json.RawMessage
}

func (s *stubAppPurchasesService) ListOrdersAndBudget(context.Context, *appchannel.PurchasesListRequest) (json.RawMessage, error) {
	return s.listRaw, nil
}

func (s *stubAppPurchasesService) GetOrderDetail(context.Context, string, string) (json.RawMessage, error) {
	return s.detailRaw, nil
}

func (s *stubAppPurchasesService) ReconcileOrder(context.Context, string, string) (json.RawMessage, error) {
	return s.reconcileRaw, nil
}

func TestPurchasesBiometricApprovalAndMobileCardView(t *testing.T) {
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Purchases = &stubAppPurchasesService{
			listRaw:      json.RawMessage(`{"orders":[{"id":"ord_bio_1","status":"prepared"}],"budget":{"policy":{"daily_limit_minor":10000}}}`),
			detailRaw:    json.RawMessage(`{"order":{"id":"ord_bio_1","status":"paid"},"virtual_card":{"last4":"4242","status":"used"}}`),
			reconcileRaw: json.RawMessage(`{"order":{"id":"ord_bio_1","status":"paid"},"settled_state":"paid"}`),
		}
	})
	devID, cred, priv := rig.pairDevice(t, []string{appdevice.CapabilityApprovals, appdevice.CapabilityChat})

	purchasePayload := `{"order_id":"ord_bio_1","order_digest":"` + sha256Hex("ord_bio_1") + `","merchant_name":"Acme Store","merchant_domain":"acme.example","currency":"USD","subtotal_minor":4500,"shipping_minor":500,"tax_minor":400,"fees_minor":0,"total_minor":5400,"max_charge_minor":5508,"line_items":[{"name":"Widget","quantity":1,"unit_price_minor":4500,"total_minor":4500}],"return_policy_summary":"30-day free returns"}`
	argsDigest := sha256Hex(`{"order_id":"ord_bio_1"}`)
	previewDigest := sha256Hex("preview-ord-bio-1")
	now := time.Now().UTC()
	card := &durable.ApprovalCard{
		TokenID:             "tok_purchase_1",
		ApprovalID:          "appr_purchase_1",
		Kind:                durable.ApprovalKindPurchase,
		RiskClass:           durable.ApprovalRiskChange,
		FreshApproval:       true,
		SignalName:          "purchase:ord_bio_1",
		SessionID:           "sess-1",
		TurnID:              "turn-1",
		ToolName:            "aura_purchases_checkout",
		ToolVersion:         "v1",
		ArgumentsDigest:     argsDigest,
		PreviewDigest:       previewDigest,
		Requester:           principal.OwnerID,
		RequesterClass:      string(principal.ClassOwner),
		PersonaID:           "main",
		Channel:             durable.ApprovalChannelApp,
		OwnerActor:          principal.OwnerID,
		CardText:            "Pay 5400 USD to Acme Store",
		State:               durable.ApprovalCardStatePending,
		PurchasePayloadJSON: purchasePayload,
		CreatedAt:           now,
		ExpiresAt:           now.Add(15 * time.Minute),
	}
	if !card.RequiresAppUnlock() {
		t.Fatalf("expected purchase card RequiresAppUnlock() == true")
	}
	if err := rig.resolver.Store().CreateCard(t.Context(), card); err != nil {
		t.Fatalf("create purchase approval card: %v", err)
	}

	getReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/approvals/tok_purchase_1", http.NoBody)
	getReq.Header.Set("Authorization", "Bearer "+cred)
	getRec := httptest.NewRecorder()
	rig.handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET approval status = %d body = %s", getRec.Code, getRec.Body.String())
	}
	var view struct {
		Kind           string          `json:"kind"`
		UnlockRequired bool            `json:"unlock_required"`
		PurchaseCard   json.RawMessage `json:"purchase_card"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode approval view: %v", err)
	}
	if view.Kind != durable.ApprovalKindPurchase || !view.UnlockRequired || len(view.PurchaseCard) == 0 {
		t.Fatalf("unexpected purchase approval view: %+v", view)
	}

	noProofBody := `{"action":"approve","arguments_digest":"` + argsDigest + `","preview_digest":"` + previewDigest + `"}`
	noProofReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/approvals/tok_purchase_1/resolve", bytes.NewBufferString(noProofBody))
	noProofReq.Header.Set("Authorization", "Bearer "+cred)
	noProofRec := httptest.NewRecorder()
	rig.handler.ServeHTTP(noProofRec, noProofReq)
	if noProofRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without biometric proof, got %d body=%s", noProofRec.Code, noProofRec.Body.String())
	}

	_, err := rig.resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         "tok_purchase_1",
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelTelegram,
		Actor:           principal.OwnerID,
		ResolvedBy:      principal.OwnerID,
		ArgumentsDigest: argsDigest,
		PreviewDigest:   previewDigest,
		CheckDigest:     true,
	})
	if !fault.HasCode(err, durablesqlite.ErrorCodePurchaseBiometricRequired) {
		t.Fatalf("expected purchase_biometric_required for non-app approve, got %v", err)
	}

	chalReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/approvals/tok_purchase_1/challenge", http.NoBody)
	chalReq.Header.Set("Authorization", "Bearer "+cred)
	chalRec := httptest.NewRecorder()
	rig.handler.ServeHTTP(chalRec, chalReq)
	if chalRec.Code != http.StatusOK {
		t.Fatalf("challenge status = %d body = %s", chalRec.Code, chalRec.Body.String())
	}
	var chal appdevice.ApprovalChallenge
	if err := json.Unmarshal(chalRec.Body.Bytes(), &chal); err != nil {
		t.Fatalf("decode challenge: %v", err)
	}
	unlockMsg, err := appdevice.BuildUnlockMessage(chal.TokenID, devID, argsDigest, previewDigest, chal.Nonce, durable.ApprovalActionApprove)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	sig := ed25519.Sign(priv, unlockMsg)
	proofPayload, err := json.Marshal(map[string]any{
		"action":           durable.ApprovalActionApprove,
		"arguments_digest": argsDigest,
		"preview_digest":   previewDigest,
		"unlock_proof": map[string]any{
			"nonce":         chal.Nonce,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(sig),
		},
	})
	if err != nil {
		t.Fatalf("marshal proof payload: %v", err)
	}
	okReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/approvals/tok_purchase_1/resolve", bytes.NewReader(proofPayload))
	okReq.Header.Set("Authorization", "Bearer "+cred)
	okRec := httptest.NewRecorder()
	rig.handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid biometric proof, got %d body=%s", okRec.Code, okRec.Body.String())
	}

	rejectCard := *card
	rejectCard.TokenID = "tok_purchase_reject"
	rejectCard.ApprovalID = "appr_purchase_reject"
	if err := rig.resolver.Store().CreateCard(t.Context(), &rejectCard); err != nil {
		t.Fatalf("create reject card: %v", err)
	}
	res, err := rig.resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         "tok_purchase_reject",
		Action:          durable.ApprovalActionReject,
		Channel:         durable.ApprovalChannelTelegram,
		Actor:           principal.OwnerID,
		ResolvedBy:      principal.OwnerID,
		ArgumentsDigest: argsDigest,
		PreviewDigest:   previewDigest,
		CheckDigest:     true,
	})
	if err != nil || res.Decision != durable.ApprovalDecisionRejected {
		t.Fatalf("expected non-app reject to succeed, got res=%+v err=%v", res, err)
	}

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/app/purchases"},
		{http.MethodGet, "/v1/app/purchases/ord_bio_1"},
		{http.MethodPost, "/v1/app/purchases/ord_bio_1/reconcile"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, http.NoBody)
		req.Header.Set("Authorization", "Bearer "+cred)
		rec := httptest.NewRecorder()
		rig.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
