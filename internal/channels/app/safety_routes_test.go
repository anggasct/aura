package appchannel_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
)

type stubFullReviewerControl struct {
	stubReviewerControl
	loosening bool
}

func (s *stubFullReviewerControl) Overview(_ context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"status":{"enabled":true,"paused":false},"rules":[],"decisions":[],"suggestions":[],"eligible_targets":[],"locked_categories":[]}`), nil
}

func (s *stubFullReviewerControl) CreateRule(_ context.Context, _ string, req *appchannel.ReviewerRuleWriteRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": "rvr_new", "name": req.Name, "enabled": true})
}

func (s *stubFullReviewerControl) IsRuleUpdateLoosening(_ context.Context, _ string, _ *appchannel.ReviewerRuleWriteRequest) (bool, error) {
	return s.loosening, nil
}

func (s *stubFullReviewerControl) UpdateRule(_ context.Context, ruleID, _ string, req *appchannel.ReviewerRuleWriteRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": ruleID, "name": req.Name})
}

func (s *stubFullReviewerControl) DeleteRule(_ context.Context, ruleID, _ string) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": ruleID, "enabled": false})
}

func (s *stubFullReviewerControl) AcceptSuggestion(_ context.Context, sugID, _ string, _ *appchannel.ReviewerSuggestionAcceptRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": "rvr_from_" + sugID, "enabled": true})
}

func (s *stubFullReviewerControl) DismissSuggestion(_ context.Context, _ string) error {
	return nil
}

type stubLimitsService struct {
	mu           sync.Mutex
	applyStatus  string
	cancelledIDs []string
	demotedOps   []string
	promotedOps  []string
}

func (s *stubLimitsService) Overview(_ context.Context, _ string) (json.RawMessage, error) {
	return json.RawMessage(`{"enabled":true,"version":1,"sentences":[],"trust_states":[]}`), nil
}

func (s *stubLimitsService) Understand(_ context.Context, _ string, req *appchannel.LimitsUnderstandRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"checkable": true, "kind": "spend_limit", "confirmation_sentence": req.Text})
}

func (s *stubLimitsService) Apply(_ context.Context, _ string, _ json.RawMessage) (appchannel.LimitsApplyOutcome, error) {
	s.mu.Lock()
	status := s.applyStatus
	s.mu.Unlock()
	if status == "" {
		status = "applied"
	}
	raw, err := json.Marshal(map[string]any{"status": status, "version": 2})
	if err != nil {
		return appchannel.LimitsApplyOutcome{}, err
	}
	return appchannel.LimitsApplyOutcome{Status: status, RawJSON: raw}, nil
}

func (s *stubLimitsService) CancelPending(_ context.Context, _, pendingID, _ string) (json.RawMessage, error) {
	s.mu.Lock()
	s.cancelledIDs = append(s.cancelledIDs, pendingID)
	s.mu.Unlock()
	return json.Marshal(map[string]any{"id": pendingID, "status": "cancelled"})
}

func (s *stubLimitsService) PromoteTrust(_ context.Context, _, opClass, targetLevel string, _ bool) (json.RawMessage, error) {
	s.mu.Lock()
	s.promotedOps = append(s.promotedOps, opClass+":"+targetLevel)
	s.mu.Unlock()
	return json.Marshal(map[string]any{"operation_class": opClass, "level": targetLevel})
}

func (s *stubLimitsService) DemoteTrust(_ context.Context, _, opClass, _ string) (json.RawMessage, error) {
	s.mu.Lock()
	s.demotedOps = append(s.demotedOps, opClass)
	s.mu.Unlock()
	return json.Marshal(map[string]any{"operation_class": opClass, "level": "L0"})
}

type stubExtendedPurchasesService struct {
	loosening bool
	acked     []string
}

func (s *stubExtendedPurchasesService) ListOrdersAndBudget(_ context.Context, _ *appchannel.PurchasesListRequest) (json.RawMessage, error) {
	return json.RawMessage(`{"orders":[],"budget":{}}`), nil
}

func (s *stubExtendedPurchasesService) GetOrderDetail(_ context.Context, _, orderID string) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": orderID})
}

func (s *stubExtendedPurchasesService) ReconcileOrder(_ context.Context, _, orderID string) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": orderID})
}

func (s *stubExtendedPurchasesService) GetPolicyLimits(_ context.Context, _ string) (json.RawMessage, error) {
	return json.RawMessage(`{"policy":{"base_currency":"USD","per_purchase_limit_minor":5000}}`), nil
}

func (s *stubExtendedPurchasesService) IsPolicyUpdateLoosening(_ context.Context, _ string, _ *appchannel.PurchasesLimitsUpdateRequest) (bool, error) {
	return s.loosening, nil
}

func (s *stubExtendedPurchasesService) SetPolicyLimits(_ context.Context, _ string, req *appchannel.PurchasesLimitsUpdateRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"updated": true, "per_purchase_limit_minor": req.PerPurchaseLimitMinor})
}

func (s *stubExtendedPurchasesService) AcknowledgeAnomaly(_ context.Context, _, orderID string) (json.RawMessage, error) {
	s.acked = append(s.acked, orderID)
	return json.Marshal(map[string]any{"id": orderID, "anomaly_ack_at": "2026-08-01T12:00:00Z"})
}

type stubAgentsService struct {
	revokedPeers  []string
	revokedGrants []string
}

func (s *stubAgentsService) Overview(_ context.Context, _ string) (json.RawMessage, error) {
	return json.RawMessage(`{"a2a_server_enabled":true,"peers":[]}`), nil
}

func (s *stubAgentsService) AddPeer(_ context.Context, _ string, req *appchannel.AddAgentPeerRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": "peer_1", "name": req.Name})
}

func (s *stubAgentsService) RevokePeer(_ context.Context, _, peerID, _ string) (json.RawMessage, error) {
	s.revokedPeers = append(s.revokedPeers, peerID)
	return json.Marshal(map[string]any{"id": peerID, "status": "revoked"})
}

func (s *stubAgentsService) CreatePeerGrant(_ context.Context, _, peerID string, req *appchannel.CreateAgentRightsRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"id": "apg_1", "peer_id": peerID, "scopes": req.Scopes})
}

func (s *stubAgentsService) RevokePeerGrant(_ context.Context, _, grantID, _ string) (json.RawMessage, error) {
	s.revokedGrants = append(s.revokedGrants, grantID)
	return json.Marshal(map[string]any{"id": grantID, "revoked_at": "2026-08-01T12:00:00Z"})
}

func (s *stubAgentsService) ListReceipts(_ context.Context, _ string, _ int) (json.RawMessage, error) {
	return json.RawMessage(`{"receipts":[{"id":"rcpt_1","sentence":"Action int_1 settled."}]}`), nil
}

func (s *stubAgentsService) VerifyReceipt(_ context.Context, _ string, req *appchannel.VerifyReceiptRequest) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"verified": true, "receipt_id": req.ReceiptID})
}

func issueCustomSafetyProof(t *testing.T, baseURL, devID, token string, priv ed25519.PrivateKey, opID, payloadSHA string) *durable.ApprovalUnlockProof {
	t.Helper()
	st, _, raw := doJSON(t, http.MethodPost, baseURL+"/v1/app/operations/"+opID+"/challenge", token, map[string]any{
		"request_digest": payloadSHA,
		"preview_digest": payloadSHA,
	}, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /v1/app/operations/%s/challenge status=%d body=%s", opID, st, raw)
	}
	var chal struct {
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(raw, &chal); err != nil || chal.Nonce == "" {
		t.Fatalf("decode challenge(%s): %v (%s)", opID, err, raw)
	}
	return signOperationUnlock(t, priv, opID, devID, payloadSHA, payloadSHA, chal.Nonce)
}

func TestAppSafetyExtendedRoutesUnlockProofAndProtectiveActions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	revCtrl := &stubFullReviewerControl{
		stubReviewerControl: stubReviewerControl{rules: map[string]bool{"rvr_1": true}, revoked: map[string]string{}},
	}
	limSvc := &stubLimitsService{}
	purSvc := &stubExtendedPurchasesService{}
	agtSvc := &stubAgentsService{}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return now }
		opts.Reviewer = revCtrl
		opts.Limits = limSvc
		opts.Purchases = purSvc
		opts.Agents = agtSvc
	})
	devID, tok, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin})

	st, _, raw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/reviewer", tok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/app/reviewer = %d %s", st, raw)
	}

	st, _, _ = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/reviewer/rules", tok, map[string]any{"name": "Calendar", "effect": "allow"}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("POST /v1/app/reviewer/rules without proof = %d, want 403", st)
	}
	rulePayloadSHA, err := appchannel.ComputeJSONActionPayloadSHA256(appchannel.ReviewerRuleCreateOp, principal.OwnerID, map[string]any{
		"name":        "Calendar",
		"description": "",
		"effect":      "allow",
		"scope":       json.RawMessage(`{}`),
		"limits":      json.RawMessage(`{}`),
		"expires_at":  "",
	})
	if err != nil {
		t.Fatalf("ComputeJSONActionPayloadSHA256: %v", err)
	}
	ruleProof := issueCustomSafetyProof(t, rig.server.URL, devID, tok, priv, appchannel.ReviewerRuleCreateOp, rulePayloadSHA)
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/reviewer/rules", tok, map[string]any{
		"name":         "Calendar",
		"effect":       "allow",
		"unlock_proof": ruleProof,
	}, nil)
	if st != http.StatusCreated {
		t.Fatalf("POST /v1/app/reviewer/rules with proof = %d %s, want 201", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/reviewer/suggestions/sug_1/dismiss", tok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("POST dismiss without proof = %d %s, want 200", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/limits", tok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/app/limits = %d %s", st, raw)
	}
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/limits/understand", tok, map[string]any{"text": "Never spend over $50"}, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /v1/app/limits/understand = %d %s", st, raw)
	}

	docRaw := json.RawMessage(`{"spend_limits":{"currency":"USD","max_tx_minor":5000}}`)
	st, _, _ = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/limits", tok, map[string]any{"document": docRaw}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("POST /v1/app/limits without proof = %d, want 403", st)
	}
	limSHA, _ := appchannel.ComputeJSONActionPayloadSHA256(appchannel.LimitsApplyOp, principal.OwnerID, docRaw)
	limProof := issueCustomSafetyProof(t, rig.server.URL, devID, tok, priv, appchannel.LimitsApplyOp, limSHA)
	limSvc.applyStatus = "pending"
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/limits", tok, map[string]any{
		"document":     docRaw,
		"unlock_proof": limProof,
	}, nil)
	if st != http.StatusAccepted {
		t.Fatalf("POST /v1/app/limits pending = %d %s, want 202", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/limits/pending/pnd_1/cancel", tok, nil, nil)
	if st != http.StatusOK || len(limSvc.cancelledIDs) != 1 {
		t.Fatalf("POST cancel pending without proof = %d %s, want 200", st, raw)
	}

	st, _, _ = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/limits/trust/calendar.create/promote", tok, map[string]any{"target_level": "L1", "replay_passed": true}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("POST trust promote without proof = %d, want 403", st)
	}
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/limits/trust/calendar.create/demote", tok, nil, nil)
	if st != http.StatusOK || len(limSvc.demotedOps) != 1 {
		t.Fatalf("POST trust demote without proof = %d %s, want 200", st, raw)
	}

	purSvc.loosening = false
	tightLimit := int64(2500)
	st, _, raw = doJSON(t, http.MethodPut, rig.server.URL+"/v1/app/purchases/limits", tok, map[string]any{"per_purchase_limit_minor": tightLimit}, nil)
	if st != http.StatusOK {
		t.Fatalf("PUT tightening purchase limits without proof = %d %s, want 200", st, raw)
	}
	purSvc.loosening = true
	st, _, _ = doJSON(t, http.MethodPut, rig.server.URL+"/v1/app/purchases/limits", tok, map[string]any{"per_purchase_limit_minor": int64(9000)}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("PUT loosening purchase limits without proof = %d, want 403", st)
	}
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/purchases/ord_1/anomaly/ack", tok, nil, nil)
	if st != http.StatusOK || len(purSvc.acked) != 1 {
		t.Fatalf("POST anomaly ack without proof = %d %s, want 200", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/agents", tok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/app/agents = %d %s", st, raw)
	}
	st, _, _ = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/agents/peer_1/rights", tok, map[string]any{"scopes": []string{"a2a:message:leave"}, "ttl_hours": 48}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("POST agent rights without proof = %d, want 403", st)
	}
	st, _, raw = doJSON(t, http.MethodDelete, rig.server.URL+"/v1/app/agents/rights/apg_1", tok, nil, nil)
	if st != http.StatusOK || len(agtSvc.revokedGrants) != 1 {
		t.Fatalf("DELETE agent rights without proof = %d %s, want 200", st, raw)
	}
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/agents/peer_1/revoke", tok, nil, nil)
	if st != http.StatusOK || len(agtSvc.revokedPeers) != 1 {
		t.Fatalf("POST revoke agent without proof = %d %s, want 200", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/receipts?limit=10", tok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/app/receipts = %d %s", st, raw)
	}
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/receipts/verify", tok, map[string]any{"receipt_id": "rcpt_1"}, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /v1/app/receipts/verify = %d %s", st, raw)
	}

	revCtrl.loosening = true
	st, _, _ = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/reviewer/rules/rvr_1", tok, map[string]any{"name": "Widened"}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("PATCH loosening reviewer rule without proof = %d, want 403", st)
	}
	revCtrl.loosening = false
	st, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/reviewer/rules/rvr_1", tok, map[string]any{"name": "Narrowed"}, nil)
	if st != http.StatusOK {
		t.Fatalf("PATCH tightening reviewer rule without proof = %d %s, want 200", st, raw)
	}

	_, approvalsTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityApprovals})
	st, _, _ = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/reviewer/resume/challenge", approvalsTok, nil, nil)
	if st != http.StatusForbidden {
		t.Fatalf("POST /v1/app/reviewer/resume/challenge with approvals-only = %d, want 403", st)
	}
	st, _, _ = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/reviewer/resume", approvalsTok, map[string]any{"nonce": "n", "sig_format": "ed25519", "signature_b64": "AA=="}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("POST /v1/app/reviewer/resume with approvals-only = %d, want 403", st)
	}
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/reviewer/pause", approvalsTok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /v1/app/reviewer/pause with approvals-only = %d %s, want 200", st, raw)
	}

	_, adminOnlyTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityConfigAdmin})
	st, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/purchases/ord_1", adminOnlyTok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/app/purchases/ord_1 with config_admin = %d %s, want 200", st, raw)
	}
	st, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/purchases/ord_1/reconcile", adminOnlyTok, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /v1/app/purchases/ord_1/reconcile with config_admin = %d %s, want 200", st, raw)
	}
}
