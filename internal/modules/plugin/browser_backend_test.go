package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestParseManifestBrowserBackendAndBrowserSessionValidation(t *testing.T) {
	t.Parallel()
	validYAML := `api_version: aura.plugin/v1
id: portal-helper
version: 1.0.0
name: Portal Helper
description: Drives portal UI through isolated browser
capabilities: []
tools:
  - name: read_status
    description: Read portal status
    tier: read
  - name: submit_form
    description: Submit portal form
    tier: effect
    display: [item_id]
egress:
  - app.example.com
  - api.example.com:8443
secrets: []
auth:
  kind: browser_session
  hosts:
    - app.example.com
  login_url: https://app.example.com/login
backend:
  kind: browser
  command: bin/portal
`
	m, err := ParseManifest([]byte(validYAML))
	if err != nil {
		t.Fatalf("ParseManifest valid browser plugin: %v", err)
	}
	srv := m.ServerConfig("/tmp/bundle")
	if time.Duration(srv.RequestTimeout) != defaultBrowserRequestTimeout {
		t.Fatalf("browser default RequestTimeout = %s, want %s", time.Duration(srv.RequestTimeout), defaultBrowserRequestTimeout)
	}
	spec := m.AuthSpec("fp-1")
	if spec.Kind != AuthBrowserSession || !slices.Equal(spec.Hosts, []string{"app.example.com"}) || spec.LoginURL != "https://app.example.com/login" {
		t.Fatalf("AuthSpec = %+v", spec)
	}

	invalidCases := []struct {
		name string
		yaml string
	}{
		{
			name: "empty egress rejected",
			yaml: strings.Replace(validYAML, "  - app.example.com\n  - api.example.com:8443", "  []", 1),
		},
		{
			name: "ip literal egress rejected",
			yaml: strings.Replace(validYAML, "  - api.example.com:8443", "  - 127.0.0.1", 1),
		},
		{
			name: "localhost egress rejected",
			yaml: strings.Replace(validYAML, "  - api.example.com:8443", "  - localhost", 1),
		},
		{
			name: "port in auth.hosts rejected for browser_session",
			yaml: strings.Replace(validYAML, "    - app.example.com", "    - app.example.com:443", 1),
		},
		{
			name: "login_url outside auth.hosts rejected",
			yaml: strings.Replace(validYAML, "https://app.example.com/login", "https://api.example.com/login", 1),
		},
		{
			name: "browser_session rejected on connector backend",
			yaml: strings.Replace(validYAML, "  kind: browser", "  kind: connector", 1),
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(tc.yaml)); !fault.HasCode(err, ErrManifestInvalid) {
				t.Fatalf("ParseManifest(%s) err = %v, want %s", tc.name, err, ErrManifestInvalid)
			}
		})
	}
}

type testBrowserSessionStarter struct{}

type testBrowserSessionConn struct{}

func (testBrowserSessionConn) Request(_ context.Context, payload []byte) ([]byte, error) {
	if strings.Contains(string(payload), `"describe"`) {
		return []byte(`{"v":"aura.connector/v1","type":"tools","tools":[{"name":"read_status","description":"Read","input_schema":{"type":"object","additionalProperties":false}}],"capabilities":["browser_v1"]}`), nil
	}
	var inv struct {
		Call string `json:"call"`
	}
	_ = json.Unmarshal(payload, &inv)
	return []byte(`{"v":"aura.connector/v1","type":"result","call":"` + inv.Call + `","output":{"ok":true}}`), nil
}

func (testBrowserSessionConn) Close(context.Context) error { return nil }

func (testBrowserSessionStarter) StartSession(context.Context, *connector.SessionRequest) (connector.Session, error) {
	return testBrowserSessionConn{}, nil
}

func TestBrowserPluginReviewLoginSecretsAndHotReload(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	bundleDir := t.TempDir()
	manifestYAML := `api_version: aura.plugin/v1
id: portal-helper
version: 1.0.0
name: Portal Helper
description: Drives portal UI through isolated browser
capabilities: []
tools:
  - name: read_status
    description: Read portal status
    tier: read
egress:
  - app.example.com
secrets: []
auth:
  kind: browser_session
  hosts:
    - app.example.com
  login_url: https://app.example.com/login
backend:
  kind: browser
  command: bin/portal
`
	if err := os.WriteFile(filepath.Join(bundleDir, ManifestFile), []byte(manifestYAML), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "bin", "portal"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write bin: %v", err)
	}

	db := sqlitetest.OpenMigrated(t, Schema())
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	capReg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	build, err := capability.NewBuild(string(capability.ProfileNativeLinux), []string{browserCapabilityName}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	report, err := capReg.Resolve(build, []string{browserCapabilityName}, capability.Dependencies{
		capability.DependencyProcessContainment: true,
		capability.DependencyBrowserRuntime:     true,
	})
	if err != nil {
		t.Fatalf("Resolve capabilities: %v", err)
	}

	mod, err := New(t.Context(), &ModuleDeps{
		DB:           db,
		DataRoot:     dataRoot,
		Broker:       broker,
		Capabilities: report,
		Starter:      testBrowserSessionStarter{},
		Validator: func(_ json.RawMessage, _ int64) func(json.RawMessage) (json.RawMessage, error) {
			return func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
		},
	})
	if err != nil {
		t.Fatalf("plugin.New: %v", err)
	}
	defer func() { _ = mod.Close(context.Background()) }()

	reconciler := mod.NewReconciler(nil, nil)
	if err := reconciler.SeedApplied(t.Context()); err != nil {
		t.Fatalf("SeedApplied: %v", err)
	}

	installed, err := mod.Service().Install(t.Context(), bundleDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	review, err := mod.Service().Review(t.Context(), installed.ID)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	summary := strings.Join(FormatReview(review), "\n")
	if !strings.Contains(summary, "browser_session (hosts app.example.com, login url https://app.example.com/login)") {
		t.Fatalf("review summary missing browser_session details:\n%s", summary)
	}
	if _, err := mod.Service().Approve(t.Context(), installed.ID, installed.Digest); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	sumBeforeLogin, err := reconciler.Reconcile(t.Context())
	if err != nil {
		t.Fatalf("Reconcile before login: %v", err)
	}
	if len(sumBeforeLogin.Held) != 1 || sumBeforeLogin.Held[0].Code != ErrAuthRequired {
		t.Fatalf("before login held = %+v, want %s", sumBeforeLogin.Held, ErrAuthRequired)
	}

	cookiesJSON := `[{"name":"sid","value":"cookie-secret-token-xyz","domain":"app.example.com","path":"/","secure":true}]`
	if err := mod.Service().Login(t.Context(), installed.ID, &auth.LoginOptions{
		Paste: true,
		Input: strings.NewReader(cookiesJSON),
	}); err != nil {
		t.Fatalf("Login: %v", err)
	}
	if secrets := mod.Service().ActiveSecretValues(t.Context()); !slices.Contains(secrets, "cookie-secret-token-xyz") {
		t.Fatalf("ActiveSecretValues = %v, want cookie-secret-token-xyz", secrets)
	}

	sumAfterLogin, err := reconciler.Reconcile(t.Context())
	if err != nil {
		t.Fatalf("Reconcile after login: %v", err)
	}
	if !slices.Contains(sumAfterLogin.Active, installed.ID) || len(sumAfterLogin.Held) != 0 {
		t.Fatalf("after login summary = %+v, want active %s", sumAfterLogin, installed.ID)
	}
	wantKey := tools.PluginToolWireName(installed.ID, "read_status") + "@v1"
	if !slices.ContainsFunc(broker.Definitions(), func(d tools.Definition) bool {
		return d.Key() == wantKey
	}) {
		t.Fatalf("expected browser plugin tool %s registered in broker after hot-reload", wantKey)
	}

	if err := mod.Service().Logout(t.Context(), installed.ID); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	sumAfterLogout, err := reconciler.Reconcile(t.Context())
	if err != nil {
		t.Fatalf("Reconcile after logout: %v", err)
	}
	if len(sumAfterLogout.Held) != 1 || sumAfterLogout.Held[0].Code != ErrAuthRequired {
		t.Fatalf("after logout held = %+v, want %s", sumAfterLogout.Held, ErrAuthRequired)
	}
}

func TestRequiredPendingRejectsBrowserPluginWithoutGrantedEgress(t *testing.T) {
	t.Parallel()
	manifest, err := ParseManifest([]byte(`api_version: aura.plugin/v1
id: portal-helper
version: 1.0.0
name: Portal Helper
description: Drives portal UI through isolated browser
capabilities: []
tools:
  - name: read_status
    description: Read portal status
    tier: read
egress:
  - app.example.com
secrets: []
auth:
  kind: browser_session
  hosts: [app.example.com]
backend:
  kind: browser
  command: ./portal-plugin
`))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if pending := requiredPending(manifest, map[GrantKey]string{}); pending == "" {
		t.Fatal("expected requiredPending to reject browser plugin with no granted egress")
	}
	granted := map[GrantKey]string{
		{SurfaceEgress, "app.example.com"}: ValueFingerprint(SurfaceEgress, "app.example.com"),
	}
	if pending := requiredPending(manifest, granted); pending != "" {
		t.Fatalf("requiredPending with granted egress = %q, want empty", pending)
	}
}
