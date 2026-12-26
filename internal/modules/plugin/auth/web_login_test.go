package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

type webLoginNoopRedactor struct{}

func (webLoginNoopRedactor) RegisterSecret(string) {}

func newWebLoginTestRegistry(t *testing.T, tokenURL string, nowFn func() time.Time) (*Registry, *Spec) {
	t.Helper()
	t.Setenv("AURA_TEST_WEB_CLIENT_ID", "cid-web")
	t.Setenv("AURA_TEST_WEB_CLIENT_SECRET", "csec-web")
	reg, err := NewRegistry(&Options{
		Dir:                  t.TempDir(),
		Secrets:              NewSecretResolver(),
		AllowLegacyFileStore: true,
		HTTPClient:           NewHTTPClient(nil),
		Redactor:             webLoginNoopRedactor{},
		Now:                  nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	spec := &Spec{
		PluginID:        "gmail",
		Kind:            KindOAuth2,
		Fingerprint:     "fp-web-1",
		AuthorizeURL:    "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:        tokenURL,
		RedirectURI:     "http://127.0.0.1:53682/callback",
		Scopes:          []string{"https://www.googleapis.com/auth/gmail.readonly"},
		ClientIDRef:     "env://AURA_TEST_WEB_CLIENT_ID",
		ClientSecretRef: "env://AURA_TEST_WEB_CLIENT_SECRET",
		AuthorizeParams: map[string]string{"access_type": "offline", "prompt": "consent"},
		Issuer:          "https://accounts.google.com",
	}
	return reg, spec
}

func newTokenStubServer(t *testing.T, gotVerifier *string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		mu.Lock()
		if gotVerifier != nil {
			*gotVerifier = r.FormValue("code_verifier")
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "tok-access-123",
			"refresh_token": "tok-refresh-456",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         "https://www.googleapis.com/auth/gmail.readonly",
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestWebLoginCallbackHappyPathAndSingleUseReplayRejection(t *testing.T) {
	var verifier string
	tokenSrv := newTokenStubServer(t, &verifier)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reg, spec := newWebLoginTestRegistry(t, tokenSrv.URL, func() time.Time { return now })

	strategy, err := reg.Strategy(spec)
	if err != nil {
		t.Fatal(err)
	}
	web, ok := strategy.(WebInteractive)
	if !ok {
		t.Fatal("expected WebInteractive strategy")
	}
	started, err := web.BeginWebLogin(t.Context(), &WebLoginStartOptions{
		CallbackURL: "https://aura.example.com/v1/app/plugins/gmail/oauth/callback",
	})
	if err != nil {
		t.Fatalf("BeginWebLogin failed: %v", err)
	}
	if started.Mode != WebLoginModeCallback {
		t.Fatalf("mode = %q, want %q", started.Mode, WebLoginModeCallback)
	}
	parsedAuth, err := url.Parse(started.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsedAuth.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("expected PKCE S256 challenge in %s", started.AuthorizeURL)
	}
	if parsedAuth.Query().Get("state") != started.State {
		t.Fatalf("authorize state mismatch")
	}

	strategy2, err := reg.Strategy(spec)
	if err != nil {
		t.Fatal(err)
	}
	web2, ok := strategy2.(WebInteractive)
	if !ok {
		t.Fatal("expected WebInteractive strategy")
	}
	err = web2.CompleteWebLoginCallback(t.Context(), &WebLoginCallbackInput{
		State:   started.State,
		Code:    "auth-code-xyz",
		Issuers: []string{"https://accounts.google.com"},
	})
	if err != nil {
		t.Fatalf("CompleteWebLoginCallback failed: %v", err)
	}
	if verifier == "" {
		t.Fatal("expected non-empty PKCE code_verifier sent to token endpoint")
	}
	if err := strategy2.Ready(t.Context()); err != nil {
		t.Fatalf("expected strategy ready after login, got: %v", err)
	}

	replayErr := web2.CompleteWebLoginCallback(t.Context(), &WebLoginCallbackInput{
		State:   started.State,
		Code:    "auth-code-xyz",
		Issuers: []string{"https://accounts.google.com"},
	})
	if !fault.HasCode(replayErr, ErrStateInvalid) {
		t.Fatalf("replay error = %v, want %s", replayErr, ErrStateInvalid)
	}
}

func TestWebLoginPasteHappyPathAndMismatch(t *testing.T) {
	tokenSrv := newTokenStubServer(t, nil)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reg, spec := newWebLoginTestRegistry(t, tokenSrv.URL, func() time.Time { return now })

	strategy, err := reg.Strategy(spec)
	if err != nil {
		t.Fatal(err)
	}
	web, ok := strategy.(WebInteractive)
	if !ok {
		t.Fatal("expected WebInteractive strategy")
	}
	started, err := web.BeginWebLogin(t.Context(), &WebLoginStartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if started.Mode != WebLoginModePaste {
		t.Fatalf("mode = %q, want %q", started.Mode, WebLoginModePaste)
	}

	badErr := web.CompleteWebLoginPaste(t.Context(), &WebLoginCompleteOptions{
		State:       started.State,
		CallbackURL: "https://evil.example.com/callback?code=abc&state=" + started.State,
	})
	if !fault.HasCode(badErr, ErrStateInvalid) {
		t.Fatalf("wrong redirect uri error = %v, want %s", badErr, ErrStateInvalid)
	}

	pasted := started.RedirectURI + "?code=ok-code&state=" + url.QueryEscape(started.State) + "&iss=" + url.QueryEscape("https://accounts.google.com")
	if err := web.CompleteWebLoginPaste(t.Context(), &WebLoginCompleteOptions{
		State:       started.State,
		CallbackURL: pasted,
	}); err != nil {
		t.Fatalf("CompleteWebLoginPaste failed: %v", err)
	}
}

func TestWebLoginTTLExpiryAndBoundedCap(t *testing.T) {
	tokenSrv := newTokenStubServer(t, nil)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reg, spec := newWebLoginTestRegistry(t, tokenSrv.URL, func() time.Time { return now })

	strategy, err := reg.Strategy(spec)
	if err != nil {
		t.Fatal(err)
	}
	web, ok := strategy.(WebInteractive)
	if !ok {
		t.Fatal("expected WebInteractive strategy")
	}
	first, err := web.BeginWebLogin(t.Context(), &WebLoginStartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(webLoginTTL + time.Second)
	expErr := web.CompleteWebLoginCallback(t.Context(), &WebLoginCallbackInput{
		State:   first.State,
		Code:    "code-1",
		Issuers: []string{"https://accounts.google.com"},
	})
	if !fault.HasCode(expErr, ErrStateExpired) {
		t.Fatalf("expired login error = %v, want %s", expErr, ErrStateExpired)
	}

	for i := range maxPendingWebLogins {
		if _, err := web.BeginWebLogin(t.Context(), &WebLoginStartOptions{}); err != nil {
			t.Fatalf("BeginWebLogin #%d failed: %v", i, err)
		}
	}
	if _, capErr := web.BeginWebLogin(t.Context(), &WebLoginStartOptions{}); !fault.HasCode(capErr, ErrRateLimited) {
		t.Fatalf("over-cap error = %v, want %s", capErr, ErrRateLimited)
	}
}

func TestSecretResolverFallsBackToVaultAndSharedGoogleCredentials(t *testing.T) {
	vaultValues := map[string]string{
		"aura_github_token":         "ghp_vault_secret",
		"aura_google_client_id":     "google-shared-cid",
		"aura_google_client_secret": "google-shared-csec",
	}
	restore := secret.RegisterVaultResolver(func(name string) (string, error) {
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", secret.Errorf(secret.ErrorCodeScopeViolation, "missing vault secret")
	})
	t.Cleanup(restore)

	resolver := NewSecretResolver()
	gotGH, err := resolver.ResolveSecret(t.Context(), "env://AURA_GITHUB_TOKEN")
	if err != nil || gotGH != "ghp_vault_secret" {
		t.Fatalf("github vault fallback = %q, %v", gotGH, err)
	}
	gotGmailID, err := resolver.ResolveSecret(t.Context(), "env://AURA_GMAIL_CLIENT_ID")
	if err != nil || gotGmailID != "google-shared-cid" {
		t.Fatalf("gmail shared google client_id fallback = %q, %v", gotGmailID, err)
	}
	gotGmailSecret, err := resolver.ResolveSecret(t.Context(), "env://AURA_GMAIL_CLIENT_SECRET")
	if err != nil || gotGmailSecret != "google-shared-csec" {
		t.Fatalf("gmail shared google client_secret fallback = %q, %v", gotGmailSecret, err)
	}
	if got := VaultNameForSecretRef("env://AURA_GMAIL_CLIENT_ID"); got != "aura_google_client_id" {
		t.Fatalf("VaultNameForSecretRef = %q", got)
	}
	if got := VaultNameForSecretRef("env://AURA_CALDAV_PASSWORD"); !strings.EqualFold(got, "aura_caldav_password") {
		t.Fatalf("VaultNameForSecretRef(caldav) = %q", got)
	}
}

func TestBeginWebLoginRejectsUnsafeCallbackURLs(t *testing.T) {
	tokenSrv := newTokenStubServer(t, nil)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reg, spec := newWebLoginTestRegistry(t, tokenSrv.URL, func() time.Time { return now })

	strategy, err := reg.Strategy(spec)
	if err != nil {
		t.Fatal(err)
	}
	web, ok := strategy.(WebInteractive)
	if !ok {
		t.Fatal("expected WebInteractive strategy")
	}

	unsafeURLs := []string{
		"http://aura.example.com/v1/app/plugins/gmail/oauth/callback",
		"https://user:pass@aura.example.com/v1/app/plugins/gmail/oauth/callback",
		"https://aura.example.com/v1/app/plugins/gmail/oauth/callback?foo=bar",
		"https://aura.example.com/v1/app/plugins/gmail/oauth/callback#frag",
		"javascript:alert(1)",
	}
	for _, bad := range unsafeURLs {
		if _, err := web.BeginWebLogin(t.Context(), &WebLoginStartOptions{CallbackURL: bad}); !fault.HasCode(err, ErrInvalid) {
			t.Fatalf("BeginWebLogin(%q) = %v, want %s", bad, err, ErrInvalid)
		}
	}

	if _, err := web.BeginWebLogin(t.Context(), &WebLoginStartOptions{
		CallbackURL: "http://127.0.0.1:8285/v1/app/plugins/gmail/oauth/callback",
	}); err != nil {
		t.Fatalf("expected loopback http callback url to succeed, got: %v", err)
	}
}
