package appchannel_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

func TestPairRedeemMatchFieldAndApprovalCardPairingPayload(t *testing.T) {
	rig := newTestRig(t)
	ctx := t.Context()

	idReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/identity?nonce=0123456789abcdef0123456789abcdef", http.NoBody)
	if err != nil {
		t.Fatalf("new identity request: %v", err)
	}
	idResp, err := http.DefaultClient.Do(idReq)
	if err != nil {
		t.Fatalf("GET /v1/app/identity: %v", err)
	}
	var proof appdevice.IdentityProof
	if err := json.NewDecoder(idResp.Body).Decode(&proof); err != nil {
		_ = idResp.Body.Close()
		t.Fatalf("decode identity: %v", err)
	}
	_ = idResp.Body.Close()
	if proof.APILevel != appchannel.CurrentAPILevel || proof.APILevel < 2 {
		t.Fatalf("identity api_level = %d, want >= 2 (CurrentAPILevel=%d)", proof.APILevel, appchannel.CurrentAPILevel)
	}

	_, ownerCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	codeReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/code", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("new pair/code request: %v", err)
	}
	codeReq.Header.Set("Authorization", "Bearer "+ownerCred)
	codeReq.Header.Set("Content-Type", "application/json")
	codeResp, err := http.DefaultClient.Do(codeReq)
	if err != nil {
		t.Fatalf("POST /v1/app/pair/code: %v", err)
	}
	var codeOut struct {
		CodeID string `json:"code_id"`
		Code   string `json:"code"`
	}
	if err := json.NewDecoder(codeResp.Body).Decode(&codeOut); err != nil {
		_ = codeResp.Body.Close()
		t.Fatalf("decode pair/code: %v", err)
	}
	_ = codeResp.Body.Close()
	if codeResp.StatusCode != http.StatusCreated || codeOut.CodeID == "" || codeOut.Code == "" {
		t.Fatalf("pair/code status=%d out=%+v", codeResp.StatusCode, codeOut)
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemRaw, err := json.Marshal(map[string]any{
		"setup_code":             codeOut.Code,
		"device_name":            "Pixel 9",
		"platform":               appdevice.PlatformAndroid,
		"public_key_alg":         appdevice.KeyAlgEd25519,
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
		"match":                  1,
	})
	if err != nil {
		t.Fatalf("marshal redeem: %v", err)
	}
	redeemReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/redeem", bytes.NewReader(redeemRaw))
	if err != nil {
		t.Fatalf("new redeem request: %v", err)
	}
	redeemReq.Header.Set("Content-Type", "application/json")
	redeemResp, err := http.DefaultClient.Do(redeemReq)
	if err != nil {
		t.Fatalf("POST /v1/app/pair/redeem: %v", err)
	}
	var redeemOut struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.NewDecoder(redeemResp.Body).Decode(&redeemOut); err != nil {
		_ = redeemResp.Body.Close()
		t.Fatalf("decode redeem: %v", err)
	}
	_ = redeemResp.Body.Close()
	if redeemResp.StatusCode != http.StatusAccepted || redeemOut.RequestID == "" {
		t.Fatalf("redeem status=%d out=%+v", redeemResp.StatusCode, redeemOut)
	}

	wantMatchNum, err := relayproto.PairMatchNumber(redeemOut.RequestID, appdevice.KeyAlgEd25519, pub, rig.identity.Fingerprint())
	if err != nil {
		t.Fatalf("PairMatchNumber: %v", err)
	}

	listReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/approvals", http.NoBody)
	if err != nil {
		t.Fatalf("new list approvals request: %v", err)
	}
	listReq.Header.Set("Authorization", "Bearer "+ownerCred)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatalf("GET /v1/app/approvals: %v", err)
	}
	var listOut struct {
		Approvals []struct {
			TokenID string                            `json:"token_id"`
			Kind    string                            `json:"kind"`
			Pairing *appdevice.PairingApprovalPayload `json:"pairing"`
		} `json:"approvals"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listOut); err != nil {
		_ = listResp.Body.Close()
		t.Fatalf("decode approvals: %v", err)
	}
	_ = listResp.Body.Close()
	if len(listOut.Approvals) != 1 {
		t.Fatalf("approvals count = %d, want 1", len(listOut.Approvals))
	}
	card := listOut.Approvals[0]
	if card.Pairing == nil {
		t.Fatal("expected pairing payload on approval card view")
	}
	if card.Pairing.CodeID != codeOut.CodeID || card.Pairing.DeviceName != "Pixel 9" || card.Pairing.MatchNumber != wantMatchNum {
		t.Fatalf("unexpected pairing payload: %+v (want code_id=%s match_number=%s)", card.Pairing, codeOut.CodeID, wantMatchNum)
	}
	if len(card.Pairing.Abilities) != 2 {
		t.Fatalf("unexpected abilities: %v", card.Pairing.Abilities)
	}

	prevHost := appchannel.OfficialServicesHost
	prevRelay := appchannel.DefaultPublicRelayURL
	appchannel.OfficialServicesHost = "aura-relay.kirana.dev"
	appchannel.DefaultPublicRelayURL = "wss://aura-relay.kirana.dev"
	t.Cleanup(func() {
		appchannel.OfficialServicesHost = prevHost
		appchannel.DefaultPublicRelayURL = prevRelay
	})

	legacyCode, _, err := rig.store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode legacy: %v", err)
	}
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	legacyRaw, err := json.Marshal(map[string]any{
		"setup_code":             legacyCode,
		"device_name":            "Older App",
		"platform":               appdevice.PlatformAndroid,
		"public_key_alg":         appdevice.KeyAlgEd25519,
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub2),
		"requested_capabilities": []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("marshal legacy redeem: %v", err)
	}
	legacyReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/redeem", bytes.NewReader(legacyRaw))
	legacyReq.Header.Set("Content-Type", "application/json")
	legacyResp, err := http.DefaultClient.Do(legacyReq)
	if err != nil {
		t.Fatalf("legacy redeem: %v", err)
	}
	var upgradeEnv struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Platform    string `json:"platform"`
		DownloadURL string `json:"download_url"`
	}
	_ = json.NewDecoder(legacyResp.Body).Decode(&upgradeEnv)
	_ = legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("omitting match field must return 426, got %d", legacyResp.StatusCode)
	}
	if upgradeEnv.Error.Code != string(appchannel.ErrorCodeClientUpgradeRequired) || upgradeEnv.DownloadURL != "https://aura-relay.kirana.dev/p" {
		t.Fatalf("unexpected 426 payload: %+v", upgradeEnv)
	}

	appchannel.OfficialServicesHost = ""
	appchannel.DefaultPublicRelayURL = ""
	legacyReq2, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/redeem", bytes.NewReader(legacyRaw))
	legacyReq2.Header.Set("Content-Type", "application/json")
	legacyResp2, err := http.DefaultClient.Do(legacyReq2)
	if err != nil {
		t.Fatalf("legacy redeem without official host: %v", err)
	}
	var upgradeEnv2 struct {
		DownloadURL string `json:"download_url"`
	}
	_ = json.NewDecoder(legacyResp2.Body).Decode(&upgradeEnv2)
	_ = legacyResp2.Body.Close()
	if legacyResp2.StatusCode != http.StatusUpgradeRequired || upgradeEnv2.DownloadURL != "" {
		t.Fatalf("expected 426 with empty download_url when no official host, got status=%d env=%+v", legacyResp2.StatusCode, upgradeEnv2)
	}
}
