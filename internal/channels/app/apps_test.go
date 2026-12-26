package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

type stubAppsProvider struct {
	mu                 sync.Mutex
	listResp           appchannel.AppsListResponse
	detailResp         appchannel.AppDetailResponse
	connectResp        appchannel.AppConnectResponse
	connectErr         error
	connectCalls       int
	connectedIDs       map[string]bool
	oauthStartResp     appchannel.AppOAuthStartResponse
	oauthStartErr      error
	lastStartCallback  string
	oauthCompleteResp  appchannel.AppOAuthCompleteResponse
	oauthCompleteErr   error
	oauthAccountChange bool
	lookResp           appchannel.AppLookResponse
	lookErr            error
	lookCalls          int
	clientMeta         appchannel.OAuthClientMetadataDocument
}

func (s *stubAppsProvider) ListApps(_ context.Context) (appchannel.AppsListResponse, error) {
	return s.listResp, nil
}

func (s *stubAppsProvider) GetApp(_ context.Context, _ string) (appchannel.AppDetailResponse, error) {
	return s.detailResp, nil
}

func (s *stubAppsProvider) ConnectApp(_ context.Context, _ *appchannel.AppConnectRequest, _ string) (appchannel.AppConnectResponse, error) {
	s.mu.Lock()
	s.connectCalls++
	s.mu.Unlock()
	if s.connectErr != nil {
		return appchannel.AppConnectResponse{}, s.connectErr
	}
	return s.connectResp, nil
}

func (s *stubAppsProvider) IsAppConnected(_ context.Context, appID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connectedIDs[appID]
}

func (s *stubAppsProvider) StartAppOAuth(_ context.Context, _, callbackURL string, _ *appchannel.AppOAuthStartRequest) (appchannel.AppOAuthStartResponse, error) {
	s.mu.Lock()
	s.lastStartCallback = callbackURL
	s.mu.Unlock()
	if s.oauthStartErr != nil {
		return appchannel.AppOAuthStartResponse{}, s.oauthStartErr
	}
	return s.oauthStartResp, nil
}

func (s *stubAppsProvider) ResolveOAuthCallbackApp(_ context.Context, state string) (string, error) {
	if state == "s1" {
		return "gmail", nil
	}
	return "", fault.New(appchannel.ErrorCodeOAuthStateInvalid, "unknown state")
}

func (s *stubAppsProvider) CompleteAppOAuthCallback(_ context.Context, _ string, _ appchannel.PluginOAuthCallbackParams) (appchannel.AppOAuthCompleteResponse, error) {
	if s.oauthCompleteErr != nil {
		return appchannel.AppOAuthCompleteResponse{}, s.oauthCompleteErr
	}
	return s.oauthCompleteResp, nil
}

func (s *stubAppsProvider) CompleteAppOAuthPaste(_ context.Context, _ string, _ *appchannel.AppOAuthCompleteRequest, allowAccountChange bool) (appchannel.AppOAuthCompleteResponse, error) {
	s.mu.Lock()
	s.oauthAccountChange = allowAccountChange
	s.mu.Unlock()
	if s.oauthCompleteErr != nil {
		return appchannel.AppOAuthCompleteResponse{}, s.oauthCompleteErr
	}
	return s.oauthCompleteResp, nil
}

func (s *stubAppsProvider) LookApp(_ context.Context, _ *appchannel.AppLookRequest) (appchannel.AppLookResponse, error) {
	s.mu.Lock()
	s.lookCalls++
	s.mu.Unlock()
	if s.lookErr != nil {
		return appchannel.AppLookResponse{}, s.lookErr
	}
	return s.lookResp, nil
}

func (s *stubAppsProvider) ClientMetadata(_ context.Context) (appchannel.OAuthClientMetadataDocument, error) {
	return s.clientMeta, nil
}

func issueOpProof(t *testing.T, rig *testRig, token, deviceID string, priv ed25519.PrivateKey, opID, reqDigest, prevDigest string) *durable.ApprovalUnlockProof {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"request_digest": reqDigest,
		"preview_digest": prevDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/operations/"+opID+"/challenge", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := rig.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("challenge %s status = %d", opID, resp.StatusCode)
	}
	var ch struct {
		OperationID   string `json:"operation_id"`
		RequestDigest string `json:"request_digest"`
		PreviewDigest string `json:"preview_digest"`
		Nonce         string `json:"nonce"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ch); err != nil {
		t.Fatal(err)
	}
	return signOperationUnlock(t, priv, ch.OperationID, deviceID, ch.RequestDigest, ch.PreviewDigest, ch.Nonce)
}

func TestAppsEndpointsAuthHeadersIdempotencyAndLookProof(t *testing.T) {
	t.Parallel()
	provider := &stubAppsProvider{
		connectedIDs: map[string]bool{},
		clientMeta: appchannel.OAuthClientMetadataDocument{
			ClientID:                "https://aura.example/v1/app/oauth/client-metadata.json",
			ClientName:              "Aura",
			RedirectURIs:            []string{"http://127.0.0.1/callback"},
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			TokenEndpointAuthMethod: "none",
		},
		listResp: appchannel.AppsListResponse{
			Apps: []appchannel.AppSummaryView{
				{ID: "gmail", Kind: "builtin", Name: "Gmail", BuiltIn: true, Available: true, State: "sign_in"},
			},
			Host: appchannel.AppHostPosture{OS: "linux", Arch: "amd64", LinuxSandbox: true, ManagedNodeSupported: true},
		},
		connectResp: appchannel.AppConnectResponse{
			App:   appchannel.AppSummaryView{ID: "gmail", Kind: "builtin", Name: "Gmail", Installed: true, BuiltIn: true, Available: true, State: "sign_in"},
			State: appchannel.AppStateView{AppID: "gmail", State: "sign_in"},
		},
		oauthStartResp: appchannel.AppOAuthStartResponse{
			Status:       "ready",
			AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth?state=s1",
			State:        "s1",
			Mode:         "paste",
		},
		oauthCompleteResp: appchannel.AppOAuthCompleteResponse{
			State:         appchannel.AppStateView{AppID: "gmail", State: "connected"},
			AccountLabel:  "owner@example.com",
			GrantStatus:   "full",
			GrantedScopes: []string{"read"},
		},
		lookResp: appchannel.AppLookResponse{
			Reachable: true,
			AuthKind:  "oauth2",
			Functions: []appchannel.AppProbedFunction{{Name: "search", Description: "Search", ReadOnly: true}},
		},
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Apps = provider
		opts.MinClientVersions = map[string]string{"web": "99.0.0"}
	})
	_, chatTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	_, adminTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	cimdReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/oauth/client-metadata.json", http.NoBody)
	cimdReq.Header.Set("X-Aura-Client", "web/0.0.1")
	cimdResp, err := rig.server.Client().Do(cimdReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = cimdResp.Body.Close()
	if cimdResp.StatusCode != http.StatusOK || cimdResp.Header.Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("CIMD status=%d cache=%q, want 200 public max-age=300", cimdResp.StatusCode, cimdResp.Header.Get("Cache-Control"))
	}

	rigNoMin := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Apps = provider
	})
	_, chatTok2, _ := rigNoMin.pairDevice(t, []string{appdevice.CapabilityChat})
	adminDevID, adminTok2, adminPriv := rigNoMin.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin, appdevice.CapabilityApprovals})
	_ = chatTok
	_ = adminTok

	listReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, rigNoMin.server.URL+"/v1/app/apps", http.NoBody)
	listReq.Header.Set("Authorization", "Bearer "+adminTok2)
	listResp, err := rigNoMin.server.Client().Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || listResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /v1/app/apps status=%d cache=%q", listResp.StatusCode, listResp.Header.Get("Cache-Control"))
	}

	denyConnectReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/connect", strings.NewReader(`{"app_id":"gmail","kind":"builtin"}`))
	denyConnectReq.Header.Set("Authorization", "Bearer "+chatTok2)
	denyConnectReq.Header.Set("Content-Type", "application/json")
	denyConnectResp, err := rigNoMin.server.Client().Do(denyConnectReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = denyConnectResp.Body.Close()
	if denyConnectResp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin connect status = %d, want 403", denyConnectResp.StatusCode)
	}

	noProofReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/connect", strings.NewReader(`{"app_id":"gmail","kind":"builtin"}`))
	noProofReq.Header.Set("Authorization", "Bearer "+adminTok2)
	noProofReq.Header.Set("Content-Type", "application/json")
	noProofResp, err := rigNoMin.server.Client().Do(noProofReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = noProofResp.Body.Close()
	if noProofResp.StatusCode != http.StatusForbidden {
		t.Fatalf("connect without unlock_proof status = %d, want 403", noProofResp.StatusCode)
	}

	connectDigest := appchannel.AppsConnectDigest(&appchannel.AppConnectRequest{AppID: "gmail", Kind: "builtin"})
	connectProof := issueOpProof(t, rigNoMin, adminTok2, adminDevID, adminPriv, "apps.connect", connectDigest, connectDigest)
	connectPayload, err := json.Marshal(map[string]any{
		"app_id":       "gmail",
		"kind":         "builtin",
		"unlock_proof": connectProof,
	})
	if err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/connect", bytes.NewReader(connectPayload))
		req.Header.Set("Authorization", "Bearer "+adminTok2)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "idem-connect-1")
		resp, err := rigNoMin.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("connect attempt %d status = %d, want 200", attempt, resp.StatusCode)
		}
	}
	if provider.connectCalls != 1 {
		t.Fatalf("idempotent connect called provider %d times, want 1", provider.connectCalls)
	}

	conflictPayload, err := json.Marshal(map[string]any{
		"app_id":       "github",
		"kind":         "builtin",
		"unlock_proof": connectProof,
	})
	if err != nil {
		t.Fatal(err)
	}
	conflictReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/connect", bytes.NewReader(conflictPayload))
	conflictReq.Header.Set("Authorization", "Bearer "+adminTok2)
	conflictReq.Header.Set("Content-Type", "application/json")
	conflictReq.Header.Set("Idempotency-Key", "idem-connect-1")
	conflictResp, err := rigNoMin.server.Client().Do(conflictReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = conflictResp.Body.Close()
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("idempotency key conflict status = %d, want 409", conflictResp.StatusCode)
	}

	remoteLookReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/look", strings.NewReader(`{"transport":"streamable_http","url":"https://mcp.notion.com/mcp"}`))
	remoteLookReq.Header.Set("Authorization", "Bearer "+adminTok2)
	remoteLookReq.Header.Set("Content-Type", "application/json")
	remoteLookResp, err := rigNoMin.server.Client().Do(remoteLookReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = remoteLookResp.Body.Close()
	if remoteLookResp.StatusCode != http.StatusOK || provider.lookCalls != 1 {
		t.Fatalf("remote look status=%d calls=%d", remoteLookResp.StatusCode, provider.lookCalls)
	}

	stdioNoProofReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/look", strings.NewReader(`{"transport":"stdio","command":"/usr/bin/node","args":["server.js"]}`))
	stdioNoProofReq.Header.Set("Authorization", "Bearer "+adminTok2)
	stdioNoProofReq.Header.Set("Content-Type", "application/json")
	stdioNoProofResp, err := rigNoMin.server.Client().Do(stdioNoProofReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = stdioNoProofResp.Body.Close()
	if stdioNoProofResp.StatusCode != http.StatusForbidden || provider.lookCalls != 1 {
		t.Fatalf("stdio look without unlock_proof status=%d calls=%d, want 403 and 1", stdioNoProofResp.StatusCode, provider.lookCalls)
	}

	stdioReqObj := &appchannel.AppLookRequest{Transport: "stdio", Command: "/usr/bin/node", Args: []string{"server.js"}}
	stdioDigest := appchannel.AppsLookStdioDigest(stdioReqObj)
	stdioProof := issueOpProof(t, rigNoMin, adminTok2, adminDevID, adminPriv, "apps.look.stdio", stdioDigest, stdioDigest)
	stdioWithProofBody, err := json.Marshal(map[string]any{
		"transport":    "stdio",
		"command":      "/usr/bin/node",
		"args":         []string{"server.js"},
		"unlock_proof": stdioProof,
	})
	if err != nil {
		t.Fatal(err)
	}
	stdioWithProofReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/look", bytes.NewReader(stdioWithProofBody))
	stdioWithProofReq.Header.Set("Authorization", "Bearer "+adminTok2)
	stdioWithProofReq.Header.Set("Content-Type", "application/json")
	stdioWithProofResp, err := rigNoMin.server.Client().Do(stdioWithProofReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = stdioWithProofResp.Body.Close()
	if stdioWithProofResp.StatusCode != http.StatusOK || provider.lookCalls != 2 {
		t.Fatalf("stdio look with valid unlock_proof status=%d calls=%d, want 200 and 2", stdioWithProofResp.StatusCode, provider.lookCalls)
	}

	for _, tc := range []struct {
		code       appchannel.ErrorCode
		wantStatus int
	}{
		{code: appchannel.ErrorCodeOAuthStateInvalid, wantStatus: http.StatusBadRequest},
		{code: appchannel.ErrorCodeOAuthStateExpired, wantStatus: http.StatusGone},
		{code: appchannel.ErrorCodeOAuthAccountChanged, wantStatus: http.StatusForbidden},
		{code: appchannel.ErrorCodeOAuthIssuerChanged, wantStatus: http.StatusConflict},
	} {
		provider.oauthCompleteErr = fault.New(tc.code, "test error")
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rigNoMin.server.URL+"/v1/app/apps/gmail/oauth/complete", strings.NewReader(`{"state":"s1","callback_url":"http://127.0.0.1/callback?code=c&state=s1"}`))
		req.Header.Set("Authorization", "Bearer "+adminTok2)
		req.Header.Set("Content-Type", "application/json")
		resp, err := rigNoMin.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("error %s status = %d, want %d", tc.code, resp.StatusCode, tc.wantStatus)
		}
	}

	provider.oauthCompleteErr = nil
	cbReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, rigNoMin.server.URL+"/v1/app/apps/gmail/oauth/callback?state=s1&code=c1", http.NoBody)
	cbResp, err := rigNoMin.server.Client().Do(cbReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK || cbResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("callback status=%d cache=%q", cbResp.StatusCode, cbResp.Header.Get("Cache-Control"))
	}

	unifiedCbReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, rigNoMin.server.URL+"/v1/app/apps/oauth/callback?state=s1&code=c1", http.NoBody)
	unifiedCbResp, err := rigNoMin.server.Client().Do(unifiedCbReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = unifiedCbResp.Body.Close()
	if unifiedCbResp.StatusCode != http.StatusOK || unifiedCbResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unified callback status=%d cache=%q", unifiedCbResp.StatusCode, unifiedCbResp.Header.Get("Cache-Control"))
	}
}

type stubOwnerHaltGate struct {
	halted bool
}

func (g *stubOwnerHaltGate) IsHalted(_ context.Context, _ string) (bool, error) {
	return g.halted, nil
}

func TestAppsCIMDRedirectAlignmentAndOwnerHaltLocked(t *testing.T) {
	t.Parallel()
	const publicBase = "https://aura.example.com"
	provider := &stubAppsProvider{
		connectedIDs: map[string]bool{},
		clientMeta: appchannel.OAuthClientMetadataDocument{
			ClientID:                publicBase + "/v1/app/oauth/client-metadata.json",
			ClientName:              "Aura",
			RedirectURIs:            []string{publicBase + "/v1/app/apps/oauth/callback", "http://127.0.0.1/callback"},
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			TokenEndpointAuthMethod: "none",
		},
		oauthStartResp: appchannel.AppOAuthStartResponse{
			Status:       "ready",
			AuthorizeURL: "https://auth.example.com/authorize?state=s1",
			State:        "s1",
			RedirectURI:  publicBase + "/v1/app/apps/oauth/callback",
			Mode:         "callback",
		},
	}
	haltGate := &stubOwnerHaltGate{halted: false}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Config.PublicBaseURL = publicBase
		opts.Apps = provider
		opts.OwnerHaltGate = haltGate
	})
	_, adminTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin, appdevice.CapabilityApprovals})

	cimdReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/oauth/client-metadata.json", http.NoBody)
	cimdResp, err := rig.server.Client().Do(cimdReq)
	if err != nil {
		t.Fatal(err)
	}
	var cimdDoc appchannel.OAuthClientMetadataDocument
	if err := json.NewDecoder(cimdResp.Body).Decode(&cimdDoc); err != nil {
		t.Fatal(err)
	}
	_ = cimdResp.Body.Close()

	startReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/apps/notion/oauth/start", strings.NewReader(`{}`))
	startReq.Header.Set("Authorization", "Bearer "+adminTok)
	startReq.Header.Set("Content-Type", "application/json")
	startResp, err := rig.server.Client().Do(startReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("oauth start status = %d", startResp.StatusCode)
	}
	matchedRedirect := false
	for _, uri := range cimdDoc.RedirectURIs {
		if uri == provider.lastStartCallback {
			matchedRedirect = true
		}
	}
	if !matchedRedirect {
		t.Fatalf("oauth start callback %q not present in CIMD redirect_uris %v", provider.lastStartCallback, cimdDoc.RedirectURIs)
	}

	haltGate.halted = true
	for _, tc := range []struct {
		path string
		body string
	}{
		{path: "/v1/app/apps/connect", body: `{"app_id":"gmail","kind":"builtin"}`},
		{path: "/v1/app/apps/look", body: `{"transport":"streamable_http","url":"https://mcp.notion.com/mcp"}`},
		{path: "/v1/app/apps/gmail/oauth/start", body: `{}`},
		{path: "/v1/app/apps/gmail/oauth/complete", body: `{"state":"s1","callback_url":"http://127.0.0.1/callback?code=c&state=s1"}`},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := rig.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusLocked {
			t.Fatalf("POST %s while halted = %d, want 423 Locked", tc.path, resp.StatusCode)
		}
	}
}
