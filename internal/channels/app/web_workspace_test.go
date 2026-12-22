package appchannel_test

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	webworkspace "github.com/anggasct/aura/web/workspace"
)

func httpGetWithCtx(t *testing.T, client *http.Client, targetURL string) *http.Response {
	t.Helper()
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, targetURL, http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext(%s): %v", targetURL, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", targetURL, err)
	}
	return resp
}

func assertWebWorkspaceHeaders(t *testing.T, route string, h http.Header) {
	t.Helper()
	if got := h.Get("Content-Security-Policy"); got != appchannel.WebWorkspaceCSP {
		t.Fatalf("GET %s CSP = %q, want %q", route, got, appchannel.WebWorkspaceCSP)
	}
	if got := h.Get("Permissions-Policy"); got != appchannel.WebWorkspacePermissionsPolicy {
		t.Fatalf("GET %s Permissions-Policy = %q, want %q", route, got, appchannel.WebWorkspacePermissionsPolicy)
	}
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("GET %s X-Content-Type-Options = %q, want nosniff", route, got)
	}
	if got := h.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("GET %s Referrer-Policy = %q, want no-referrer", route, got)
	}
}

func TestWebWorkspaceEmbeddedServingCSPAndAdminRedirect(t *testing.T) {
	_, devStore, _ := openWebAdminTestDB(t)
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "http://127.0.0.1:8285"

	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &cfg,
		Store:         devStore,
		ConfigControl: &testConfigControl{},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	spaRoutes := []string{
		"/",
		"/login",
		"/pair",
		"/setup",
		"/setup?token=setup-tok-123",
		"/chat",
		"/chat/ses_123",
		"/agents",
		"/canvas",
		"/ops/inbox",
		"/settings/models",
		"/settings/advanced",
	}
	for _, route := range spaRoutes {
		resp := httpGetWithCtx(t, nil, srv.URL+route)
		var body bytes.Buffer
		_, _ = body.ReadFrom(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", route, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html", route, ct)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want no-store", route, cc)
		}
		assertWebWorkspaceHeaders(t, route, resp.Header)
		html := body.String()
		if !strings.Contains(html, "<div id=\"root\">") || !strings.Contains(html, "Aura Workspace") {
			t.Fatalf("GET %s did not return unified workspace index.html", route)
		}
	}

	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	redirectCases := []struct {
		from string
		want string
	}{
		{from: "/admin", want: "/settings"},
		{from: "/admin/", want: "/settings"},
		{from: "/admin/models", want: "/settings/models"},
		{from: "/admin/advanced?section=raw", want: "/settings/advanced?section=raw"},
	}
	for _, tc := range redirectCases {
		resp := httpGetWithCtx(t, noRedirectClient, srv.URL+tc.from)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusPermanentRedirect {
			t.Fatalf("GET %s status = %d, want 308", tc.from, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != tc.want {
			t.Fatalf("GET %s Location = %q, want %q", tc.from, loc, tc.want)
		}
		assertWebWorkspaceHeaders(t, tc.from, resp.Header)
	}

	distFS, err := webworkspace.DistFS()
	if err != nil {
		t.Fatalf("webworkspace.DistFS: %v", err)
	}
	entries, err := fs.ReadDir(distFS, "assets")
	if err != nil || len(entries) == 0 {
		t.Fatalf("read embedded assets dir: err=%v count=%d", err, len(entries))
	}
	var hashedJS string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".js") {
			hashedJS = "/assets/" + entry.Name()
			break
		}
	}
	if hashedJS == "" {
		t.Fatalf("expected at least one hashed .js asset in web/workspace/dist/assets")
	}
	jsResp := httpGetWithCtx(t, nil, srv.URL+hashedJS)
	_ = jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", hashedJS, jsResp.StatusCode)
	}
	if cc := jsResp.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("GET %s Cache-Control = %q, want immutable", hashedJS, cc)
	}
	assertWebWorkspaceHeaders(t, hashedJS, jsResp.Header)

	assetResp := httpGetWithCtx(t, nil, srv.URL+"/assets/nonexistent.js")
	_ = assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing asset status = %d, want 404", assetResp.StatusCode)
	}
	assertWebWorkspaceHeaders(t, "/assets/nonexistent.js", assetResp.Header)

	for _, hiddenPath := range []string{"/.gitkeep", "/assets/.hidden", "/.hidden/file", "/.vite/manifest.json"} {
		dotfileResp := httpGetWithCtx(t, nil, srv.URL+hiddenPath)
		_ = dotfileResp.Body.Close()
		if dotfileResp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", hiddenPath, dotfileResp.StatusCode)
		}
		assertWebWorkspaceHeaders(t, hiddenPath, dotfileResp.Header)
	}

	for _, apiPath := range []string{"/v1/app/config", "/v1/app/unknown", "/ws"} {
		apiResp := httpGetWithCtx(t, nil, srv.URL+apiPath)
		_ = apiResp.Body.Close()
		if apiResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without auth status = %d, want 401 (must not serve SPA)", apiPath, apiResp.StatusCode)
		}
	}

	qResp := httpGetWithCtx(t, nil, srv.URL+"/v1/app/config?token=leak")
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/app/config?token=leak status = %d, want 401", qResp.StatusCode)
	}
}
