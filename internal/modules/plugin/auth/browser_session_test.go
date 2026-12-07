package auth

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type testBrowserRedactor struct {
	values []string
}

func (r *testBrowserRedactor) RegisterSecret(v string) {
	r.values = append(r.values, v)
}

type testBrowserResolver struct{}

func (testBrowserResolver) ResolveSecret(context.Context, string) (string, error) {
	return "", nil
}

func TestBrowserSessionLoginReadyCookiesAndRedaction(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	redactor := &testBrowserRedactor{}
	reg, err := NewRegistry(&Options{
		Dir:        dir,
		Secrets:    testBrowserResolver{},
		HTTPClient: http.DefaultClient,
		Redactor:   redactor,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	strategy, err := reg.Strategy(&Spec{
		PluginID:    "portal",
		Kind:        KindBrowserSession,
		Fingerprint: "fp-1",
		Hosts:       []string{"app.example.com"},
		LoginURL:    "https://app.example.com/login",
	})
	if err != nil {
		t.Fatalf("Strategy: %v", err)
	}
	if err := strategy.Ready(t.Context()); !fault.HasCode(err, ErrRequired) {
		t.Fatalf("Ready before login = %v, want %s", err, ErrRequired)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://app.example.com", http.NoBody)
	if err := strategy.Authorize(t.Context(), req); !fault.HasCode(err, ErrInvalid) {
		t.Fatalf("Authorize = %v, want %s", err, ErrInvalid)
	}

	var prompted string
	payload := `{
		"cookies": [
			{
				"name": "sid",
				"value": "session-secret-token-123456",
				"domain": ".app.example.com",
				"path": "/",
				"secure": true,
				"http_only": true,
				"same_site": "lax",
				"expires": 1800000000
			},
			{
				"name": "lang",
				"value": "en",
				"domain": "app.example.com",
				"secure": true
			},
			{
				"name": "expired",
				"value": "old-secret-value-999999",
				"domain": "app.example.com",
				"secure": true,
				"expires": 1700000000
			}
		]
	}`
	interactive, ok := strategy.(Interactive)
	if !ok {
		t.Fatal("strategy does not implement Interactive")
	}
	if err := interactive.Login(t.Context(), &LoginOptions{
		Paste:  true,
		Input:  strings.NewReader(payload),
		Prompt: func(msg string) { prompted = msg },
	}); err != nil {
		t.Fatalf("Login: %v", err)
	}
	if prompted != "https://app.example.com/login" {
		t.Fatalf("prompt = %q, want login_url", prompted)
	}

	snapPath := filepath.Join(dir, "portal", BrowserSessionFileName)
	info, err := os.Stat(snapPath)
	if err != nil {
		t.Fatalf("stat snapshot: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("snapshot mode = %#o, want 0600", perm)
	}

	if err := strategy.Ready(t.Context()); err != nil {
		t.Fatalf("Ready after login: %v", err)
	}
	provider, ok := strategy.(BrowserCookieProvider)
	if !ok {
		t.Fatal("strategy does not implement BrowserCookieProvider")
	}
	cookies, err := provider.Cookies(t.Context())
	if err != nil {
		t.Fatalf("Cookies: %v", err)
	}
	if len(cookies) != 2 || cookies[0].Domain != "app.example.com" || cookies[0].SameSite != "Lax" || cookies[1].Path != "/" {
		t.Fatalf("cookies = %+v, want 2 normalized unexpired cookies", cookies)
	}
	secrets := provider.SecretValues(t.Context())
	if !slices.Equal(secrets, []string{"session-secret-token-123456"}) {
		t.Fatalf("SecretValues = %v, want only >=8 byte cookie value", secrets)
	}
	if slices.Contains(redactor.values, "en") || !slices.Contains(redactor.values, "session-secret-token-123456") {
		t.Fatalf("redactor values = %v, want long secret only", redactor.values)
	}

	changedStrat, err := reg.Strategy(&Spec{
		PluginID:    "portal",
		Kind:        KindBrowserSession,
		Fingerprint: "fp-2",
		Hosts:       []string{"app.example.com"},
	})
	if err != nil {
		t.Fatalf("changed Strategy: %v", err)
	}
	if err := changedStrat.Ready(t.Context()); !fault.HasCode(err, ErrRequired) {
		t.Fatalf("Ready with changed fingerprint = %v, want %s", err, ErrRequired)
	}

	if err := reg.Erase("portal"); err != nil {
		t.Fatalf("Erase: %v", err)
	}
	if err := strategy.Ready(t.Context()); !fault.HasCode(err, ErrRequired) {
		t.Fatalf("Ready after erase = %v, want %s", err, ErrRequired)
	}
}

func TestBrowserSessionLoginRejectsInvalidSnapshotsWithoutWriting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	reg, err := NewRegistry(&Options{
		Dir:        dir,
		Secrets:    testBrowserResolver{},
		HTTPClient: http.DefaultClient,
		Redactor:   &testBrowserRedactor{},
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	strategy, err := reg.Strategy(&Spec{
		PluginID:    "portal",
		Kind:        KindBrowserSession,
		Fingerprint: "fp-1",
		Hosts:       []string{"app.example.com"},
	})
	if err != nil {
		t.Fatalf("Strategy: %v", err)
	}
	interactive, ok := strategy.(Interactive)
	if !ok {
		t.Fatal("strategy does not implement Interactive")
	}

	cases := []struct {
		name string
		body string
	}{
		{"insecure cookie", `[{"name":"sid","value":"secret-12345678","domain":"app.example.com","secure":false}]`},
		{"unmatched host", `[{"name":"sid","value":"secret-12345678","domain":"evil.example.com","secure":true}]`},
		{"subdomain host mismatch", `[{"name":"sid","value":"secret-12345678","domain":"sub.app.example.com","secure":true}]`},
		{"trailing dot", `[{"name":"sid","value":"secret-12345678","domain":"app.example.com.","secure":true}]`},
		{"millisecond expires", `[{"name":"sid","value":"secret-12345678","domain":"app.example.com","secure":true,"expires":1800000000000}]`},
		{"all expired", `[{"name":"sid","value":"secret-12345678","domain":"app.example.com","secure":true,"expires":1000}]`},
		{"empty value", `[{"name":"sid","value":"","domain":"app.example.com","secure":true}]`},
		{"duplicate entry", `[{"name":"sid","value":"secret-12345678","domain":"app.example.com","secure":true},{"name":"sid","value":"secret-87654321","domain":"app.example.com","secure":true}]`},
		{"bad same_site", `[{"name":"sid","value":"secret-12345678","domain":"app.example.com","secure":true,"same_site":"bad"}]`},
		{"unknown field", `[{"name":"sid","value":"secret-12345678","domain":"app.example.com","secure":true,"extra":1}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := interactive.Login(t.Context(), &LoginOptions{Paste: true, Input: strings.NewReader(tc.body)}); !fault.HasCode(err, ErrLogin) {
				t.Fatalf("Login(%s) = %v, want %s", tc.name, err, ErrLogin)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "portal", BrowserSessionFileName)); !os.IsNotExist(err) {
		t.Fatalf("snapshot file should not exist after rejected logins: %v", err)
	}
}
