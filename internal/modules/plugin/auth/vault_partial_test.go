package auth_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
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

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/platform/fault"
)

type memoryVault struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemoryVault() *memoryVault {
	return &memoryVault{data: make(map[string]string)}
}

func (v *memoryVault) Get(_ context.Context, name string) (val string, ok bool, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	val, ok = v.data[name]
	return val, ok, nil
}

func (v *memoryVault) Put(_ context.Context, name, value string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[name] = value
	return nil
}

func (v *memoryVault) Delete(_ context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.data, name)
	return nil
}

type mapSecretResolver map[string]string

func (m mapSecretResolver) ResolveSecret(_ context.Context, ref string) (string, error) {
	val, ok := m[ref]
	if !ok {
		return "", fault.New(auth.ErrRequired, "missing secret")
	}
	return val, nil
}

type noopRedactor struct{}

func (noopRedactor) RegisterSecret(string) {}

func fakeIDToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	bodyBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	body := base64.RawURLEncoding.EncodeToString(bodyBytes)
	return hdr + "." + body + ".sig"
}

func TestVaultStoreAtomicMigrationAndShredding(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "gmail", "token.json")
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	legacyPayload := map[string]any{
		"version":       1,
		"state":         "ok",
		"fingerprint":   "fp-gmail-v1",
		"access_token":  "ya29.legacy-secret-access",
		"refresh_token": "1//legacy-secret-refresh",
		"expiry":        time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano),
	}
	raw, err := json.Marshal(legacyPayload)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	if err := os.WriteFile(legacyPath, raw, 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}

	vault := newMemoryVault()
	reg, err := auth.NewRegistry(&auth.Options{
		Dir:   dir,
		Vault: vault,
		Secrets: mapSecretResolver{
			"env://AURA_GOOGLE_CLIENT_ID":     "123456.apps.googleusercontent.com",
			"env://AURA_GOOGLE_CLIENT_SECRET": "GOCSPX-secret-value",
		},
		HTTPClient: &http.Client{},
		Redactor:   noopRedactor{},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	spec := auth.Spec{
		PluginID:        "gmail",
		Kind:            auth.KindOAuth2,
		AuthorizeURL:    "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:        "https://oauth2.googleapis.com/token",
		RedirectURI:     "http://127.0.0.1/callback",
		Scopes:          []string{"https://www.googleapis.com/auth/gmail.readonly"},
		ClientIDRef:     "env://AURA_GOOGLE_CLIENT_ID",
		ClientSecretRef: "env://AURA_GOOGLE_CLIENT_SECRET",
		Fingerprint:     "fp-gmail-v1",
	}
	strategy, err := reg.Strategy(&spec)
	if err != nil {
		t.Fatalf("Strategy: %v", err)
	}
	if err := strategy.Ready(t.Context()); err != nil {
		t.Fatalf("Ready after legacy migration: %v", err)
	}
	if _, statErr := os.Stat(legacyPath); !os.IsNotExist(statErr) {
		t.Fatalf("legacy token.json still exists after migration: %v", statErr)
	}
	vaultVal, ok, _ := vault.Get(t.Context(), auth.VaultNameForPluginOAuth("gmail"))
	if !ok || !strings.Contains(vaultVal, "ya29.legacy-secret-access") {
		t.Fatalf("expected migrated token in vault %s", auth.VaultNameForPluginOAuth("gmail"))
	}

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://gmail.googleapis.com/gmail/v1/users/me/messages", http.NoBody)
	if err := strategy.Authorize(t.Context(), req); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if req.Header.Get("Authorization") != "Bearer ya29.legacy-secret-access" {
		t.Fatalf("Authorization = %q", req.Header.Get("Authorization"))
	}
}

func TestWebLoginPartialScopeAccountBindingAndCallbackValidation(t *testing.T) {
	t.Parallel()
	var (
		mu             sync.Mutex
		nextScope      = "https://www.googleapis.com/auth/gmail.readonly"
		nextSubject    = "sub-alice-1"
		nextEmail      = "alice@example.com"
		nextAccessTok  = "ya29.super-secret-access-token"
		nextRefreshTok = "1//super-secret-refresh-token"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			mu.Lock()
			scope := nextScope
			sub := nextSubject
			email := nextEmail
			acc := nextAccessTok
			ref := nextRefreshTok
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  acc,
				"refresh_token": ref,
				"token_type":    "Bearer",
				"expires_in":    3600,
				"scope":         scope,
				"id_token":      fakeIDToken(t, map[string]any{"sub": sub, "email": email}),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	vault := newMemoryVault()
	dir := t.TempDir()
	reg, err := auth.NewRegistry(&auth.Options{
		Dir:        dir,
		Vault:      vault,
		HTTPClient: srv.Client(),
		Secrets: mapSecretResolver{
			"env://AURA_GOOGLE_CLIENT_ID":     "123456.apps.googleusercontent.com",
			"env://AURA_GOOGLE_CLIENT_SECRET": "GOCSPX-secret-value",
		},
		Redactor: noopRedactor{},
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	spec := auth.Spec{
		PluginID:        "gmail",
		Kind:            auth.KindOAuth2,
		Issuer:          srv.URL,
		AuthorizeURL:    srv.URL + "/authorize",
		TokenURL:        srv.URL + "/token",
		Scopes:          []string{"https://www.googleapis.com/auth/gmail.readonly", "https://www.googleapis.com/auth/gmail.compose"},
		ClientIDRef:     "env://AURA_GOOGLE_CLIENT_ID",
		ClientSecretRef: "env://AURA_GOOGLE_CLIENT_SECRET",
		RedirectURI:     "http://127.0.0.1/callback",
		Fingerprint:     "fp-gmail-v1",
	}
	strategy, err := reg.Strategy(&spec)
	if err != nil {
		t.Fatalf("Strategy: %v", err)
	}
	web, ok := strategy.(auth.WebInteractiveDetailed)
	if !ok {
		t.Fatalf("strategy %T does not implement WebInteractiveDetailed", strategy)
	}

	started, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{
		RequestedScopes: []string{"https://www.googleapis.com/auth/gmail.readonly", "https://www.googleapis.com/auth/gmail.compose"},
	})
	if err != nil {
		t.Fatalf("BeginWebLogin: %v", err)
	}

	if _, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:       started.State,
		CallbackURL: "http://127.0.0.1/callback?state=" + started.State,
	}); !fault.HasCode(err, auth.ErrStateInvalid) {
		t.Fatalf("missing code err = %v, want %s", err, auth.ErrStateInvalid)
	}
	if _, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:       "wrong-state",
		CallbackURL: "http://127.0.0.1/callback?code=abc&state=wrong-state",
	}); !fault.HasCode(err, auth.ErrStateInvalid) {
		t.Fatalf("wrong state err = %v, want %s", err, auth.ErrStateInvalid)
	}

	issQuery := "&iss=" + url.QueryEscape(srv.URL)
	done, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:       started.State,
		CallbackURL: "http://127.0.0.1/callback?code=code-1&state=" + started.State + issQuery,
	})
	if err != nil {
		t.Fatalf("CompleteWebLoginPasteDetailed partial: %v", err)
	}
	if done.GrantStatus != auth.GrantStatusPartial {
		t.Fatalf("GrantStatus = %q, want %q", done.GrantStatus, auth.GrantStatusPartial)
	}
	if !slices.Equal(done.GrantedScopes, []string{"https://www.googleapis.com/auth/gmail.readonly"}) {
		t.Fatalf("GrantedScopes = %v", done.GrantedScopes)
	}
	if !slices.Equal(done.MissingScopes, []string{"https://www.googleapis.com/auth/gmail.compose"}) {
		t.Fatalf("MissingScopes = %v", done.MissingScopes)
	}
	if done.AccountSubject != "sub-alice-1" || done.AccountLabel != "alice@example.com" {
		t.Fatalf("account = %q / %q", done.AccountSubject, done.AccountLabel)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "gmail", "token.json")); !os.IsNotExist(statErr) {
		t.Fatalf("vault-backed login created plaintext token.json")
	}

	if _, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:       started.State,
		CallbackURL: "http://127.0.0.1/callback?code=code-1&state=" + started.State,
	}); !fault.HasCode(err, auth.ErrStateInvalid) {
		t.Fatalf("reused state err = %v, want %s", err, auth.ErrStateInvalid)
	}

	startedIss, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{})
	if err != nil {
		t.Fatalf("BeginWebLogin issuer: %v", err)
	}
	if _, err := web.CompleteWebLoginCallbackDetailed(t.Context(), &auth.WebLoginCallbackInput{
		State:   startedIss.State,
		Code:    "code-iss",
		Issuers: []string{"https://evil-issuer.example"},
	}); !fault.HasCode(err, auth.ErrIssuerChanged) {
		t.Fatalf("issuer mismatch err = %v, want %s", err, auth.ErrIssuerChanged)
	}

	started2, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{})
	if err != nil {
		t.Fatalf("BeginWebLogin 2: %v", err)
	}
	mu.Lock()
	nextSubject = "sub-mallory-2"
	nextEmail = "mallory@example.com"
	nextAccessTok = "ya29.mallory-token"
	mu.Unlock()

	_, err = web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:                  started2.State,
		CallbackURL:            "http://127.0.0.1/callback?code=code-2&state=" + started2.State + issQuery,
		ExpectedAccountSubject: "sub-alice-1",
		AllowAccountChange:     false,
	})
	if !fault.HasCode(err, auth.ErrAccountChanged) {
		t.Fatalf("account change without confirmation err = %v, want %s", err, auth.ErrAccountChanged)
	}
	if strings.Contains(err.Error(), "ya29.mallory-token") || strings.Contains(err.Error(), "GOCSPX") {
		t.Fatalf("error leaked secret: %v", err)
	}
	rawStored, ok, _ := vault.Get(t.Context(), auth.VaultNameForPluginOAuth("gmail"))
	if !ok || strings.Contains(rawStored, "ya29.mallory-token") {
		t.Fatalf("vault was overwritten before account-change confirmation")
	}

	startedEmptySub, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{})
	if err != nil {
		t.Fatalf("BeginWebLogin empty subject: %v", err)
	}
	mu.Lock()
	nextSubject = ""
	nextEmail = ""
	nextAccessTok = "ya29.empty-sub-token"
	mu.Unlock()
	if _, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:                  startedEmptySub.State,
		CallbackURL:            "http://127.0.0.1/callback?code=code-empty&state=" + startedEmptySub.State + issQuery,
		ExpectedAccountSubject: "sub-alice-1",
		AllowAccountChange:     false,
	}); !fault.HasCode(err, auth.ErrAccountChanged) {
		t.Fatalf("empty subject with expected account err = %v, want %s", err, auth.ErrAccountChanged)
	}
	rawStoredAfterEmpty, _, _ := vault.Get(t.Context(), auth.VaultNameForPluginOAuth("gmail"))
	if strings.Contains(rawStoredAfterEmpty, "ya29.empty-sub-token") {
		t.Fatalf("vault was overwritten on empty subject mismatch")
	}

	mu.Lock()
	nextSubject = "sub-mallory-2"
	nextEmail = "mallory@example.com"
	nextAccessTok = "ya29.mallory-token"
	mu.Unlock()

	started3, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{})
	if err != nil {
		t.Fatalf("BeginWebLogin 3: %v", err)
	}
	done3, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:                  started3.State,
		CallbackURL:            "http://127.0.0.1/callback?code=code-3&state=" + started3.State + issQuery,
		ExpectedAccountSubject: "sub-alice-1",
		AllowAccountChange:     true,
	})
	if err != nil {
		t.Fatalf("CompleteWebLoginPasteDetailed confirmed account change: %v", err)
	}
	if done3.AccountSubject != "sub-mallory-2" {
		t.Fatalf("AccountSubject = %q, want sub-mallory-2", done3.AccountSubject)
	}

	startedZero, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{})
	if err != nil {
		t.Fatalf("BeginWebLogin zero scope: %v", err)
	}
	mu.Lock()
	nextScope = "https://www.googleapis.com/auth/unrelated.scope"
	mu.Unlock()
	if _, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:       startedZero.State,
		CallbackURL: "http://127.0.0.1/callback?code=code-zero&state=" + startedZero.State + issQuery,
	}); !fault.HasCode(err, auth.ErrLogin) {
		t.Fatalf("zero usable scope err = %v, want %s", err, auth.ErrLogin)
	}

	startedExp, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{})
	if err != nil {
		t.Fatalf("BeginWebLogin expiry: %v", err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := web.CompleteWebLoginPasteDetailed(t.Context(), &auth.WebLoginCompleteOptions{
		State:       startedExp.State,
		CallbackURL: "http://127.0.0.1/callback?code=code-exp&state=" + startedExp.State,
	}); !fault.HasCode(err, auth.ErrStateExpired) {
		t.Fatalf("expired state err = %v, want %s", err, auth.ErrStateExpired)
	}

	for range 32 {
		if _, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{}); err != nil {
			t.Fatalf("fill pending queue: %v", err)
		}
	}
	if _, err := web.BeginWebLogin(t.Context(), &auth.WebLoginStartOptions{}); !fault.HasCode(err, auth.ErrRateLimited) {
		t.Fatalf("33rd pending login err = %v, want %s", err, auth.ErrRateLimited)
	}
}

func TestVaultRequiredFailsClosedWithoutVault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	reg, err := auth.NewRegistry(&auth.Options{
		Dir: dir,
		Secrets: mapSecretResolver{
			"env://AURA_GOOGLE_CLIENT_ID":     "cid",
			"env://AURA_GOOGLE_CLIENT_SECRET": "csec",
		},
		HTTPClient: &http.Client{},
		Redactor:   noopRedactor{},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	spec := auth.Spec{
		PluginID:        "gmail",
		Kind:            auth.KindOAuth2,
		AuthorizeURL:    "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:        "https://oauth2.googleapis.com/token",
		RedirectURI:     "http://127.0.0.1/callback",
		Scopes:          []string{"https://www.googleapis.com/auth/gmail.readonly"},
		ClientIDRef:     "env://AURA_GOOGLE_CLIENT_ID",
		ClientSecretRef: "env://AURA_GOOGLE_CLIENT_SECRET",
		Fingerprint:     "fp-1",
	}
	strategy, err := reg.Strategy(&spec)
	if err != nil {
		t.Fatalf("Strategy: %v", err)
	}
	if err := strategy.Ready(t.Context()); !fault.HasCode(err, auth.ErrUnavailable) {
		t.Fatalf("Ready without vault err = %v, want %s", err, auth.ErrUnavailable)
	}
}
