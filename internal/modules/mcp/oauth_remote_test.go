package mcp_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/fault"
)

type memMCPVault struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemMCPVault() *memMCPVault {
	return &memMCPVault{data: make(map[string]string)}
}

func (v *memMCPVault) Get(_ context.Context, name string) (val string, ok bool, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	val, ok = v.data[name]
	return val, ok, nil
}

func (v *memMCPVault) Put(_ context.Context, name, value string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[name] = value
	return nil
}

func (v *memMCPVault) Delete(_ context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.data, name)
	return nil
}

type allowLoopbackPolicy struct{}

func (allowLoopbackPolicy) ValidateEndpoint(_ context.Context, rawURL string) error {
	if strings.Contains(rawURL, "169.254.169.254") || strings.Contains(rawURL, "10.0.0.") {
		return fault.New(mcp.ErrEgressDenied, "private address blocked")
	}
	return nil
}

func TestVaultTokenStoreLegacyMigrationAndShredding(t *testing.T) {
	t.Parallel()
	legacyPath := filepath.Join(t.TempDir(), "notion-token.json")
	legacyData, err := json.Marshal(mcp.TokenRecord{
		AccessToken:  "tok-legacy-access",
		RefreshToken: "tok-legacy-refresh",
		TokenType:    "Bearer",
		Expiry:       time.Now().UTC().Add(time.Hour),
		ServerURL:    "https://mcp.notion.com/mcp",
		Issuer:       "https://auth.notion.com",
	})
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	if err := os.WriteFile(legacyPath, legacyData, 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}

	vault := newMemMCPVault()
	store, err := mcp.NewVaultTokenStore("notion", vault, legacyPath)
	if err != nil {
		t.Fatalf("NewVaultTokenStore: %v", err)
	}
	rec, ok, err := store.LoadContext(t.Context())
	if err != nil || !ok || rec.AccessToken != "tok-legacy-access" || rec.Issuer != "https://auth.notion.com" {
		t.Fatalf("LoadContext migrated = %+v, %t, %v", rec, ok, err)
	}
	if _, statErr := os.Stat(legacyPath); !os.IsNotExist(statErr) {
		t.Fatalf("legacy mcp token file still exists: %v", statErr)
	}
	if _, exists, _ := vault.Get(t.Context(), mcp.VaultNameForMCPOAuth("notion")); !exists {
		t.Fatalf("token not persisted in vault under %s", mcp.VaultNameForMCPOAuth("notion"))
	}
}

func TestRemoteOAuthStaticCIMDAndDCRWithRFC8707(t *testing.T) {
	t.Parallel()
	var (
		mu             sync.Mutex
		lastTokenForm  url.Values
		dcrCalls       int
		issuerOverride string
		allowDCR       = true
		metadataServer *httptest.Server
		lastClientID   string
	)

	metadataServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp/.well-known/oauth-protected-resource":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              metadataServer.URL + "/mcp",
				"authorization_servers": []string{metadataServer.URL},
			})
		case "/.well-known/oauth-authorization-server":
			mu.Lock()
			iss := issuerOverride
			dcr := allowDCR
			mu.Unlock()
			if iss == "" {
				iss = metadataServer.URL
			}
			doc := map[string]any{
				"issuer":                 iss,
				"authorization_endpoint": metadataServer.URL + "/authorize",
				"token_endpoint":         metadataServer.URL + "/token",
				"scopes_supported":       []string{"read", "write"},
			}
			if dcr {
				doc["registration_endpoint"] = metadataServer.URL + "/register"
			}
			_ = json.NewEncoder(w).Encode(doc)
		case "/register":
			mu.Lock()
			dcrCalls++
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id":     "dcr-client-99",
				"client_secret": "dcr-secret-99",
			})
		case "/token":
			body, _ := io.ReadAll(r.Body)
			vals, _ := url.ParseQuery(string(body))
			mu.Lock()
			lastTokenForm = vals
			lastClientID = vals.Get("client_id")
			if lastClientID == "" {
				if u, _, ok := r.BasicAuth(); ok {
					lastClientID = u
				}
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "mcp-access-tok",
				"refresh_token": "mcp-refresh-tok",
				"token_type":    "Bearer",
				"expires_in":    3600,
				"scope":         "read write",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer metadataServer.Close()

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	vault := newMemMCPVault()
	mgr, err := mcp.NewRemoteOAuthManager(metadataServer.Client(), allowLoopbackPolicy{}, vault, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewRemoteOAuthManager: %v", err)
	}

	serverURL := metadataServer.URL + "/mcp"

	staticStart, err := mgr.Begin(t.Context(), &mcp.RemoteOAuthStartOptions{
		ServerName:     "static-srv",
		ServerURL:      serverURL,
		StaticClientID: "static-cid-1",
		CallbackURL:    "http://127.0.0.1/callback",
		Scopes:         []string{"read"},
	})
	if err != nil || staticStart.ClientMethod != mcp.ClientMethodStatic {
		t.Fatalf("static Begin = %+v, %v", staticStart, err)
	}
	parsedAuth, err := url.Parse(staticStart.AuthorizeURL)
	if err != nil || parsedAuth.Query().Get("resource") != serverURL || parsedAuth.Query().Get("client_id") != "static-cid-1" {
		t.Fatalf("static authorize url = %q", staticStart.AuthorizeURL)
	}
	resStatic, err := mgr.CompleteCallback(t.Context(), "static-srv", mcp.RemoteOAuthCallbackInput{
		State: staticStart.State,
		Code:  "code-static",
	})
	if err != nil || resStatic.Issuer != metadataServer.URL || !slices.Equal(resStatic.GrantedScopes, []string{"read", "write"}) {
		t.Fatalf("static CompleteCallback = %+v, %v", resStatic, err)
	}
	mu.Lock()
	gotResource := lastTokenForm.Get("resource")
	mu.Unlock()
	if gotResource != serverURL {
		t.Fatalf("token request RFC 8707 resource = %q, want %q", gotResource, serverURL)
	}

	cimdURL := "https://aura.example.com/v1/app/oauth/client-metadata.json"
	cimdStart, err := mgr.Begin(t.Context(), &mcp.RemoteOAuthStartOptions{
		ServerName:    "cimd-srv",
		ServerURL:     serverURL,
		PublicCIMDURL: cimdURL,
		CallbackURL:   "https://aura.example.com/v1/app/apps/cimd-srv/oauth/callback",
	})
	if err != nil || cimdStart.ClientMethod != mcp.ClientMethodCIMD {
		t.Fatalf("CIMD Begin = %+v, %v", cimdStart, err)
	}
	parsedCIMD, _ := url.Parse(cimdStart.AuthorizeURL)
	if parsedCIMD.Query().Get("client_id") != cimdURL {
		t.Fatalf("CIMD client_id = %q, want %q", parsedCIMD.Query().Get("client_id"), cimdURL)
	}

	dcrStart, err := mgr.Begin(t.Context(), &mcp.RemoteOAuthStartOptions{
		ServerName:  "dcr-srv",
		ServerURL:   serverURL,
		CallbackURL: "http://127.0.0.1/callback",
	})
	if err != nil || dcrStart.ClientMethod != mcp.ClientMethodDCR {
		t.Fatalf("DCR Begin = %+v, %v", dcrStart, err)
	}
	if _, exists, _ := vault.Get(t.Context(), mcp.VaultNameForMCPOAuthClient("dcr-srv")); !exists {
		t.Fatalf("DCR client was not saved in vault under %s", mcp.VaultNameForMCPOAuthClient("dcr-srv"))
	}
	if _, err := mgr.CompletePaste(t.Context(), "dcr-srv", dcrStart.State, "http://127.0.0.1/callback?code=code-dcr&state="+dcrStart.State); err != nil {
		t.Fatalf("DCR CompletePaste: %v", err)
	}
	mu.Lock()
	gotDCRClient := lastClientID
	gotDCRCalls := dcrCalls
	mu.Unlock()
	if gotDCRClient != "dcr-client-99" || gotDCRCalls != 1 {
		t.Fatalf("DCR client_id=%q calls=%d", gotDCRClient, gotDCRCalls)
	}

	mu.Lock()
	issuerOverride = "https://changed-issuer.example"
	mu.Unlock()
	if _, err := mgr.Begin(t.Context(), &mcp.RemoteOAuthStartOptions{
		ServerName:     "static-srv",
		ServerURL:      serverURL,
		StaticClientID: "static-cid-1",
	}); !fault.HasCode(err, mcp.ErrIssuerChanged) {
		t.Fatalf("issuer drift err = %v, want %s", err, mcp.ErrIssuerChanged)
	}

	mu.Lock()
	issuerOverride = ""
	mu.Unlock()
	if _, err := mgr.Begin(t.Context(), &mcp.RemoteOAuthStartOptions{
		ServerName:     "static-srv",
		ServerURL:      metadataServer.URL + "/other-mcp",
		StaticClientID: "static-cid-1",
	}); !fault.HasCode(err, mcp.ErrIssuerChanged) {
		t.Fatalf("server_url binding drift err = %v, want %s", err, mcp.ErrIssuerChanged)
	}
	expStart, err := mgr.Begin(t.Context(), &mcp.RemoteOAuthStartOptions{
		ServerName:     "exp-srv",
		ServerURL:      serverURL,
		StaticClientID: "static-cid-1",
	})
	if err != nil {
		t.Fatalf("exp Begin: %v", err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := mgr.CompleteCallback(t.Context(), "exp-srv", mcp.RemoteOAuthCallbackInput{
		State: expStart.State,
		Code:  "code-late",
	}); !fault.HasCode(err, mcp.ErrStateExpired) {
		t.Fatalf("expired state err = %v, want %s", err, mcp.ErrStateExpired)
	}
	if _, err := mgr.CompleteCallback(t.Context(), "exp-srv", mcp.RemoteOAuthCallbackInput{
		State: "unknown-state",
		Code:  "code-bad",
	}); !fault.HasCode(err, mcp.ErrStateInvalid) {
		t.Fatalf("invalid state err = %v, want %s", err, mcp.ErrStateInvalid)
	}
}

func TestRemoteOAuthEgressBlocksPrivateMetadataEndpoints(t *testing.T) {
	t.Parallel()
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 "https://auth.example.com",
				"authorization_endpoint": "https://169.254.169.254/latest/meta-data",
				"token_endpoint":         "https://10.0.0.5/token",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer badSrv.Close()

	_, err := mcp.DiscoverRemoteOAuth(t.Context(), badSrv.Client(), allowLoopbackPolicy{}, badSrv.URL+"/mcp")
	if !fault.HasCode(err, mcp.ErrEgressDenied) {
		t.Fatalf("private metadata OAuth URL err = %v, want %s", err, mcp.ErrEgressDenied)
	}
}

func TestProbeRemoteServerDiscovery(t *testing.T) {
	t.Parallel()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-authorization-server" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 srv.URL,
				"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint":         srv.URL + "/token",
			})
			return
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	res, err := mcp.ProbeRemoteServer(t.Context(), srv.Client(), allowLoopbackPolicy{}, srv.URL+"/mcp", nil)
	if err != nil {
		t.Fatalf("ProbeRemoteServer: %v", err)
	}
	if !res.Reachable || res.AuthKind != "oauth2" || res.OAuthDiscovered == nil || res.OAuthDiscovered.Issuer != srv.URL {
		t.Fatalf("ProbeRemoteServer result = %+v", res)
	}
}
