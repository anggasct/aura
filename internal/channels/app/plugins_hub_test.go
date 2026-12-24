package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

type stubPluginsHubProvider struct {
	catalog       appchannel.PluginsCatalogResponse
	startResp     appchannel.PluginOAuthStartResponse
	startErr      error
	callbackErr   error
	pasteErr      error
	lastCallback  string
	lastParams    appchannel.PluginOAuthCallbackParams
	lastPasteBody struct {
		id, state, url string
	}
}

func (s *stubPluginsHubProvider) PluginsCatalog(_ context.Context) (appchannel.PluginsCatalogResponse, error) {
	return s.catalog, nil
}

func (s *stubPluginsHubProvider) StartPluginOAuth(_ context.Context, _, callbackURL string) (appchannel.PluginOAuthStartResponse, error) {
	s.lastCallback = callbackURL
	if s.startErr != nil {
		return appchannel.PluginOAuthStartResponse{}, s.startErr
	}
	return s.startResp, nil
}

func (s *stubPluginsHubProvider) CompletePluginOAuthCallback(_ context.Context, _ string, params appchannel.PluginOAuthCallbackParams) (bool, error) {
	s.lastParams = params
	if s.callbackErr != nil {
		return false, s.callbackErr
	}
	return true, nil
}

func (s *stubPluginsHubProvider) CompletePluginOAuthPaste(_ context.Context, pluginID, state, callbackURL string) (bool, error) {
	s.lastPasteBody.id = pluginID
	s.lastPasteBody.state = state
	s.lastPasteBody.url = callbackURL
	if s.pasteErr != nil {
		return false, s.pasteErr
	}
	return true, nil
}

func TestPluginsHubCatalogRequiresConfigAdminAndNormalizesOrder(t *testing.T) {
	t.Parallel()

	provider := &stubPluginsHubProvider{
		catalog: appchannel.PluginsCatalogResponse{
			GoogleOAuthConfigured: true,
			RegistryStatus:        appchannel.PluginRegistryStatus{Enabled: true, Reachable: false, ErrorHint: "offline"},
			Installed: appchannel.InstalledPluginsBundle{
				Plugins: []appchannel.InstalledPluginItem{
					{ID: "gmail", Name: "Gmail", State: "active", Enabled: true, AuthKind: "oauth2", AuthStatus: "needs_login"},
					{ID: "caldav", Name: "CalDAV", State: "quarantined", PendingApproval: true, AuthKind: "basic", AuthStatus: "needs_credentials"},
				},
			},
			Discover: []appchannel.DiscoverPluginItem{
				{ID: "context7", Kind: "mcp_preset", Category: "curated_mcp", CategoryLabel: "Curated MCP Presets", Name: "Context7", AuthKind: "none", InstallSource: "mcp_preset"},
				{ID: "gmail", Kind: "connector", Category: "google_workspace", CategoryLabel: "Google Workspace", Name: "Gmail", AuthKind: "oauth2", InstallSource: "registry"},
			},
		},
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.PluginsHub = provider
	})
	_, chatTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	_, adminTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	unauthReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/plugins/catalog", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp, err := rig.server.Client().Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauthResp.StatusCode)
	}

	chatReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/plugins/catalog", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	chatReq.Header.Set("Authorization", "Bearer "+chatTok)
	chatResp, err := rig.server.Client().Do(chatReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = chatResp.Body.Close()
	if chatResp.StatusCode != http.StatusForbidden {
		t.Fatalf("chat-only status = %d, want 403", chatResp.StatusCode)
	}

	adminReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/plugins/catalog", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	adminReq.Header.Set("Authorization", "Bearer "+adminTok)
	adminResp, err := rig.server.Client().Do(adminReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = adminResp.Body.Close() }()
	if adminResp.StatusCode != http.StatusOK {
		t.Fatalf("admin status = %d, want 200", adminResp.StatusCode)
	}
	if adminResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", adminResp.Header.Get("Cache-Control"))
	}

	var got appchannel.PluginsCatalogResponse
	if err := json.NewDecoder(adminResp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if !got.GoogleOAuthConfigured {
		t.Fatal("expected google_oauth_configured = true")
	}
	if len(got.Installed.Plugins) != 2 || got.Installed.Plugins[0].ID != "caldav" {
		t.Fatalf("installed plugins order = %+v", got.Installed.Plugins)
	}
	if len(got.Discover) != 2 || got.Discover[0].ID != "gmail" {
		t.Fatalf("discover category order = %+v", got.Discover)
	}
}

func TestPluginsHubOAuthStartCallbackAndCompleteFlows(t *testing.T) {
	t.Parallel()

	provider := &stubPluginsHubProvider{
		startResp: appchannel.PluginOAuthStartResponse{
			Status:       "ready",
			AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth?state=st-123",
			State:        "st-123",
			RedirectURI:  "https://aura.example.com/v1/app/plugins/gmail/oauth/callback",
			Mode:         "callback",
			ExpiresAt:    "2026-12-24T10:10:00Z",
		},
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Config.PublicBaseURL = "https://aura.example.com"
		opts.PluginsHub = provider
	})
	_, adminTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	startReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/plugins/gmail/oauth/start", bytes.NewBufferString(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	startReq.Header.Set("Authorization", "Bearer "+adminTok)
	startReq.Header.Set("Content-Type", "application/json")
	startResp, err := rig.server.Client().Do(startReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("start status = %d, want 200", startResp.StatusCode)
	}
	if provider.lastCallback != "https://aura.example.com/v1/app/plugins/gmail/oauth/callback" {
		t.Fatalf("callback url = %q", provider.lastCallback)
	}

	cbReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/plugins/gmail/oauth/callback?state=st-123&code=secret-auth-code-999&iss=https://accounts.google.com", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	cbResp, err := rig.server.Client().Do(cbReq)
	if err != nil {
		t.Fatal(err)
	}
	cbBody, err := io.ReadAll(cbResp.Body)
	_ = cbResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, want 200 (body=%s)", cbResp.StatusCode, string(cbBody))
	}
	if cbResp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", cbResp.Header.Get("Referrer-Policy"))
	}
	if strings.Contains(string(cbBody), "secret-auth-code-999") || strings.Contains(string(cbBody), "st-123") {
		t.Fatalf("callback HTML leaked OAuth code or state: %s", string(cbBody))
	}
	if !strings.Contains(string(cbBody), "aura-plugin-oauth-complete") {
		t.Fatalf("callback HTML missing postMessage event: %s", string(cbBody))
	}

	provider.callbackErr = fault.New(appchannel.ErrorCodeInvalidArgument, "expired state")
	badCBReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/plugins/gmail/oauth/callback?state=expired&code=abc", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	badCBResp, err := rig.server.Client().Do(badCBReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badCBResp.Body.Close()
	if badCBResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid callback status = %d, want 400", badCBResp.StatusCode)
	}

	pasteReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/plugins/gmail/oauth/complete", bytes.NewBufferString(`{"state":"st-123","callback_url":"http://127.0.0.1:53682/callback?code=ok&state=st-123"}`))
	if err != nil {
		t.Fatal(err)
	}
	pasteReq.Header.Set("Authorization", "Bearer "+adminTok)
	pasteReq.Header.Set("Content-Type", "application/json")
	pasteResp, err := rig.server.Client().Do(pasteReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = pasteResp.Body.Close()
	if pasteResp.StatusCode != http.StatusOK {
		t.Fatalf("complete status = %d, want 200", pasteResp.StatusCode)
	}
	if provider.lastPasteBody.id != "gmail" || provider.lastPasteBody.state != "st-123" {
		t.Fatalf("unexpected paste call: %+v", provider.lastPasteBody)
	}
}
