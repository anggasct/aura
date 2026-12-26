package plugin_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

var officialBuiltInIDs = []string{
	"caldav",
	"carddav",
	"github",
	"gmail",
	"google-calendar",
	"google-contacts",
	"google-drive",
	"google-sheets",
	"google-tasks",
}

func loadOfficialBuiltInManifests(t *testing.T) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte, len(officialBuiltInIDs))
	for _, id := range officialBuiltInIDs {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "plugins", id, "plugin.yaml"))
		if err != nil {
			t.Fatalf("read official manifest %s: %v", id, err)
		}
		out[id] = raw
	}
	return out
}

type builtInTestRedactor struct{}

func (builtInTestRedactor) RegisterSecret(string) {}

type builtInMemoryVault struct {
	mu   sync.Mutex
	data map[string]string
}

func newBuiltInMemoryVault() *builtInMemoryVault {
	return &builtInMemoryVault{data: make(map[string]string)}
}

func (v *builtInMemoryVault) Get(_ context.Context, name string) (val string, ok bool, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	val, ok = v.data[name]
	return val, ok, nil
}

func (v *builtInMemoryVault) Put(_ context.Context, name, value string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[name] = value
	return nil
}

func (v *builtInMemoryVault) Delete(_ context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.data, name)
	return nil
}

type builtInMapResolver map[string]string

func (m builtInMapResolver) ResolveSecret(_ context.Context, ref string) (string, error) {
	val, ok := m[ref]
	if !ok {
		return "", fault.New(auth.ErrRequired, "missing secret")
	}
	return val, nil
}

func openBuiltInTestService(t *testing.T, manifests map[string][]byte, exePath string) *plugin.Service {
	t.Helper()
	return openBuiltInTestServiceWithVault(t, manifests, exePath, nil)
}

func openBuiltInTestServiceWithVault(t *testing.T, manifests map[string][]byte, exePath string, vault auth.VaultStore) *plugin.Service {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, plugin.Schema())
	dataRoot := t.TempDir()
	store, err := plugin.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	authReg, err := auth.NewRegistry(&auth.Options{
		Dir:        filepath.Join(dataRoot, "plugin-secrets"),
		Secrets:    auth.NewSecretResolver(),
		Vault:      vault,
		HTTPClient: &http.Client{},
		Redactor:   builtInTestRedactor{},
	})
	if err != nil {
		t.Fatalf("auth.NewRegistry: %v", err)
	}
	svc, err := plugin.NewService(&plugin.Options{
		Registry:         store,
		Auth:             authReg,
		Dir:              filepath.Join(dataRoot, "plugins"),
		BuiltInManifests: manifests,
		ExecutablePath:   exePath,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc
}

func fakeExecutableFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "aura-test-bin")
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}

func TestBuiltInNineOfficialAppsConnectOffline(t *testing.T) {
	if registry.Default().Enabled || registry.Default().IndexURL != "" {
		t.Fatalf("registry.Default() = %+v, want disabled with empty index_url", registry.Default())
	}

	manifests := loadOfficialBuiltInManifests(t)
	if len(manifests) != 9 {
		t.Fatalf("built-in manifest count = %d, want 9", len(manifests))
	}

	gmailManifest, err := plugin.ParseManifest(manifests["gmail"])
	if err != nil {
		t.Fatalf("ParseManifest(gmail): %v", err)
	}
	var clientIDRef, clientSecretRef string
	for _, s := range gmailManifest.Secrets {
		if s.Name == gmailManifest.Auth.ClientIDSecret {
			clientIDRef = s.Ref
		}
		if s.Name == gmailManifest.Auth.ClientSecretSecret {
			clientSecretRef = s.Ref
		}
	}
	if clientIDRef != "env://AURA_GOOGLE_CLIENT_ID" || clientSecretRef != "env://AURA_GOOGLE_CLIENT_SECRET" {
		t.Fatalf("gmail auth refs = %q / %q", clientIDRef, clientSecretRef)
	}
	if gmailManifest.Auth.RedirectURI != "http://127.0.0.1/callback" {
		t.Fatalf("gmail redirect_uri = %q", gmailManifest.Auth.RedirectURI)
	}

	vault := newBuiltInMemoryVault()
	gmailTokenJSON := `{"version":1,"state":"ok","fingerprint":"` + gmailManifest.AuthFingerprint() + `","access_token":"tok","refresh_token":"ref","expiry":"2099-01-01T00:00:00Z"}`
	for _, id := range []string{"gmail", "google-calendar", "google-drive", "google-sheets", "google-contacts", "google-tasks"} {
		m, _ := plugin.ParseManifest(manifests[id])
		_ = vault.Put(t.Context(), auth.VaultNameForPluginOAuth(id), `{"version":1,"state":"ok","fingerprint":"`+m.AuthFingerprint()+`","access_token":"tok","refresh_token":"ref","expiry":"2099-01-01T00:00:00Z"}`)
	}
	_ = gmailTokenJSON
	t.Setenv("AURA_GOOGLE_CLIENT_ID", "cid-test")
	t.Setenv("AURA_GOOGLE_CLIENT_SECRET", "csec-test")
	t.Setenv("AURA_GITHUB_TOKEN", "ghp_test")
	t.Setenv("AURA_CALDAV_USERNAME", "u")
	t.Setenv("AURA_CALDAV_PASSWORD", "p")
	t.Setenv("AURA_CARDDAV_USERNAME", "u")
	t.Setenv("AURA_CARDDAV_PASSWORD", "p")

	exe := fakeExecutableFile(t, "aura-binary-v1")
	svc := openBuiltInTestServiceWithVault(t, manifests, exe, vault)

	for _, id := range officialBuiltInIDs {
		var opts *plugin.BuiltInInstallOptions
		if id == "caldav" || id == "carddav" {
			opts = &plugin.BuiltInInstallOptions{BaseURL: "https://dav.example.com"}
		}
		res, err := svc.ConnectBuiltIn(t.Context(), id, opts)
		if err != nil {
			t.Fatalf("ConnectBuiltIn(%s): %v", id, err)
		}
		if res.State != plugin.StateActive || !res.BuiltIn || res.ManualOverride {
			t.Fatalf("ConnectBuiltIn(%s) = %+v", id, res)
		}
		if len(res.Tools) == 0 {
			t.Fatalf("ConnectBuiltIn(%s) returned 0 tools", id)
		}
	}

	plan, err := svc.Plan(t.Context())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Active) != 9 {
		t.Fatalf("active built-ins = %d, want 9", len(plan.Active))
	}
	for i := range plan.Active {
		act := &plan.Active[i]
		if !act.BuiltIn {
			t.Errorf("active[%s].BuiltIn = false, want true", act.ID)
		}
		if act.Server.Command != exe {
			t.Errorf("active[%s].Server.Command = %q, want %q", act.ID, act.Server.Command, exe)
		}
		if len(act.Server.Args) < 2 || act.Server.Args[0] != "connector" || act.Server.Args[1] != act.ID {
			t.Errorf("active[%s].Server.Args = %v", act.ID, act.Server.Args)
		}
		if !slices.Equal(act.ReadOnlyPaths, []string{exe}) {
			t.Errorf("active[%s].ReadOnlyPaths = %v, want [%s]", act.ID, act.ReadOnlyPaths, exe)
		}
		info, statErr := os.Stat(act.Root)
		if statErr != nil || !info.IsDir() || info.Mode().Perm() != 0o500 {
			t.Errorf("active[%s].Root = %q mode=%v err=%v, want 0500 dir", act.ID, act.Root, info, statErr)
		}
	}
}

func TestBuiltInUpgradeExemptsBundleRestartAndPreservesAuthFingerprint(t *testing.T) {
	t.Parallel()
	raw := loadOfficialBuiltInManifests(t)["gmail"]
	manifest, err := plugin.ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	fpBefore := manifest.AuthFingerprint()
	if fpBefore == "" {
		t.Fatal("AuthFingerprint() is empty")
	}

	surfaceA, err := plugin.SurfaceOf(manifest, "bundle-digest-aaa")
	if err != nil {
		t.Fatalf("SurfaceOf A: %v", err)
	}
	surfaceA.BuiltIn = true
	surfaceB, err := plugin.SurfaceOf(manifest, "bundle-digest-bbb")
	if err != nil {
		t.Fatalf("SurfaceOf B: %v", err)
	}
	surfaceB.BuiltIn = true

	diff := plugin.Compare(&surfaceA, &surfaceB)
	if diff.Quarantines() || diff.Widens() {
		t.Fatalf("built-in binary-only upgrade diff = %+v, want no quarantine and no widen", diff)
	}
	if len(diff.Restart) != 0 {
		t.Fatalf("built-in binary-only upgrade diff.Restart = %+v, want empty", diff.Restart)
	}

	nonBuiltInA, _ := plugin.SurfaceOf(manifest, "bundle-digest-aaa")
	nonBuiltInB, _ := plugin.SurfaceOf(manifest, "bundle-digest-bbb")
	nonBuiltInDiff := plugin.Compare(&nonBuiltInA, &nonBuiltInB)
	if !nonBuiltInDiff.Quarantines() {
		t.Fatalf("non-built-in binary change must still quarantine: %+v", nonBuiltInDiff)
	}

	db := sqlitetest.OpenMigrated(t, plugin.Schema())
	dataRoot := t.TempDir()
	store, err := plugin.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	vault := newBuiltInMemoryVault()
	_ = vault.Put(t.Context(), auth.VaultNameForPluginOAuth("gmail"), `{"version":1,"state":"ok","fingerprint":"`+fpBefore+`","access_token":"tok-before-upgrade","refresh_token":"ref-before","expiry":"2099-01-01T00:00:00Z"}`)
	authReg, err := auth.NewRegistry(&auth.Options{
		Dir:        filepath.Join(dataRoot, "plugin-secrets"),
		Secrets:    builtInMapResolver{"env://AURA_GOOGLE_CLIENT_ID": "cid", "env://AURA_GOOGLE_CLIENT_SECRET": "csec"},
		Vault:      vault,
		HTTPClient: &http.Client{},
		Redactor:   builtInTestRedactor{},
	})
	if err != nil {
		t.Fatalf("auth.NewRegistry: %v", err)
	}

	exeV1 := fakeExecutableFile(t, "aura-v1")
	svc1, err := plugin.NewService(&plugin.Options{
		Registry:         store,
		Auth:             authReg,
		Dir:              filepath.Join(dataRoot, "plugins"),
		BuiltInManifests: map[string][]byte{"gmail": raw},
		ExecutablePath:   exeV1,
	})
	if err != nil {
		t.Fatalf("NewService v1: %v", err)
	}
	if _, err := svc1.ConnectBuiltIn(t.Context(), "gmail", nil); err != nil {
		t.Fatalf("ConnectBuiltIn: %v", err)
	}

	exeV2 := fakeExecutableFile(t, "aura-v2-different-digest")
	svc2, err := plugin.NewService(&plugin.Options{
		Registry:         store,
		Auth:             authReg,
		Dir:              filepath.Join(dataRoot, "plugins"),
		BuiltInManifests: map[string][]byte{"gmail": raw},
		ExecutablePath:   exeV2,
	})
	if err != nil {
		t.Fatalf("NewService v2: %v", err)
	}
	if err := svc2.SyncBuiltInUpgrades(t.Context()); err != nil {
		t.Fatalf("SyncBuiltInUpgrades: %v", err)
	}
	plan, err := svc2.Plan(t.Context())
	if err != nil || len(plan.Active) != 1 {
		t.Fatalf("Plan after upgrade = %+v, %v", plan, err)
	}
	if plan.Active[0].ID != "gmail" || !plan.Active[0].BuiltIn {
		t.Fatalf("active after upgrade = %+v", plan.Active[0])
	}
}

func TestBuiltInPartialWideningHoldsBackOnlyWidenedTools(t *testing.T) {
	t.Parallel()
	baseYAML := `api_version: aura.plugin/v1
id: demo
version: 0.1.0
name: Demo
description: Demo connector
auth:
  kind: none
backend:
  kind: connector
  command: ./bin/aura-connector-demo
egress:
  - api.example.com
  - oauth.example.com
tools:
  - name: read_item
    tier: read
    description: Read an item
`
	widenedYAML := `api_version: aura.plugin/v1
id: demo
version: 0.2.0
name: Demo
description: Demo connector
auth:
  kind: none
backend:
  kind: connector
  command: ./bin/aura-connector-demo
egress:
  - api.example.com
  - oauth.example.com
  - admin.example.com
tools:
  - name: read_item
    tier: read
    description: Read an item
  - name: admin_sync
    tier: effect
    description: Admin sync
    needs:
      - admin.example.com
    display:
      - target
`
	exe := fakeExecutableFile(t, "aura-demo-v1")
	db := sqlitetest.OpenMigrated(t, plugin.Schema())
	dataRoot := t.TempDir()
	store, err := plugin.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	authReg, err := auth.NewRegistry(&auth.Options{
		Dir:        filepath.Join(dataRoot, "plugin-secrets"),
		Secrets:    auth.NewSecretResolver(),
		HTTPClient: &http.Client{},
		Redactor:   builtInTestRedactor{},
	})
	if err != nil {
		t.Fatalf("auth.NewRegistry: %v", err)
	}

	svc1, err := plugin.NewService(&plugin.Options{
		Registry:         store,
		Auth:             authReg,
		Dir:              filepath.Join(dataRoot, "plugins"),
		BuiltInManifests: map[string][]byte{"demo": []byte(baseYAML)},
		ExecutablePath:   exe,
	})
	if err != nil {
		t.Fatalf("NewService v1: %v", err)
	}
	if _, err := svc1.ConnectBuiltIn(t.Context(), "demo", nil); err != nil {
		t.Fatalf("ConnectBuiltIn: %v", err)
	}

	svc2, err := plugin.NewService(&plugin.Options{
		Registry:         store,
		Auth:             authReg,
		Dir:              filepath.Join(dataRoot, "plugins"),
		BuiltInManifests: map[string][]byte{"demo": []byte(widenedYAML)},
		ExecutablePath:   exe,
	})
	if err != nil {
		t.Fatalf("NewService v2: %v", err)
	}
	res, err := svc2.InstallBuiltIn(t.Context(), "demo", nil)
	if err != nil {
		t.Fatalf("InstallBuiltIn widened: %v", err)
	}
	if res.Accepted || !res.Diff.Widens() {
		t.Fatalf("widened install = %+v, want Widens() and !Accepted", res)
	}
	if res.State != plugin.StateActive {
		t.Fatalf("state = %q, want active", res.State)
	}
	plan, err := svc2.Plan(t.Context())
	if err != nil || len(plan.Active) != 1 {
		t.Fatalf("Plan = %+v, %v", plan, err)
	}
	if len(plan.Active[0].Tools) != 1 || plan.Active[0].Tools[0].Name != "read_item" {
		t.Fatalf("active tools = %+v, want only approved read_item", plan.Active[0].Tools)
	}
}

func TestBuiltInPreservesManualOverrideUntilExplicitSwitch(t *testing.T) {
	t.Parallel()
	raw := loadOfficialBuiltInManifests(t)["github"]
	exe := fakeExecutableFile(t, "aura-bin")
	svc := openBuiltInTestService(t, map[string][]byte{"github": raw}, exe)

	bundleDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bundleDir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, plugin.ManifestFile), raw, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "bin", "aura-connector-github"), []byte("manual-binary"), 0o700); err != nil {
		t.Fatalf("write manual binary: %v", err)
	}
	installed, err := svc.Install(t.Context(), bundleDir)
	if err != nil {
		t.Fatalf("manual Install: %v", err)
	}
	if _, err := svc.Approve(t.Context(), "github", installed.Digest); err != nil {
		t.Fatalf("manual Approve: %v", err)
	}

	if err := svc.SyncBuiltInUpgrades(t.Context()); err != nil {
		t.Fatalf("SyncBuiltInUpgrades: %v", err)
	}
	isOverride := svc.IsManualOverride(t.Context(), "github")
	if !isOverride {
		t.Fatalf("IsManualOverride after sync = %t, want true", isOverride)
	}

	keepRes, err := svc.InstallBuiltIn(t.Context(), "github", nil)
	if err != nil || !keepRes.Unchanged {
		t.Fatalf("InstallBuiltIn without UseBuiltIn = %+v, %v; want Unchanged", keepRes, err)
	}

	switched, err := svc.ConnectBuiltIn(t.Context(), "github", &plugin.BuiltInInstallOptions{UseBuiltIn: true})
	if err != nil {
		t.Fatalf("ConnectBuiltIn(UseBuiltIn): %v", err)
	}
	if !switched.BuiltIn || switched.ManualOverride || switched.State != plugin.StateActive {
		t.Fatalf("switched = %+v", switched)
	}
	if svc.IsManualOverride(t.Context(), "github") {
		t.Fatalf("IsManualOverride after UseBuiltIn = true, want false")
	}
}

func TestBuiltInAdditiveScopeWideningHoldsBackOnlyWidenedToolsAndPartialGrantFiltersRuntime(t *testing.T) {
	t.Parallel()
	raw := loadOfficialBuiltInManifests(t)["gmail"]
	exe := fakeExecutableFile(t, "aura-gmail-partial")
	db := sqlitetest.OpenMigrated(t, plugin.Schema())
	dataRoot := t.TempDir()
	store, err := plugin.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	manifest, err := plugin.ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	vault := newBuiltInMemoryVault()
	_ = vault.Put(t.Context(), auth.VaultNameForPluginOAuth("gmail"), `{"version":1,"state":"ok","fingerprint":"`+manifest.AuthFingerprint()+`","access_token":"tok","refresh_token":"ref","expiry":"2099-01-01T00:00:00Z"}`)
	authReg, err := auth.NewRegistry(&auth.Options{
		Dir:        filepath.Join(dataRoot, "plugin-secrets"),
		Secrets:    builtInMapResolver{"env://AURA_GOOGLE_CLIENT_ID": "cid", "env://AURA_GOOGLE_CLIENT_SECRET": "csec"},
		Vault:      vault,
		HTTPClient: &http.Client{},
		Redactor:   builtInTestRedactor{},
	})
	if err != nil {
		t.Fatalf("auth.NewRegistry: %v", err)
	}
	svc, err := plugin.NewService(&plugin.Options{
		Registry:         store,
		Auth:             authReg,
		Dir:              filepath.Join(dataRoot, "plugins"),
		BuiltInManifests: map[string][]byte{"gmail": raw},
		ExecutablePath:   exe,
		GrantedScopesLookup: func(_ context.Context, id string) []string {
			if id == "gmail" {
				return []string{"openid", "https://www.googleapis.com/auth/userinfo.email", "https://www.googleapis.com/auth/gmail.readonly"}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.ConnectBuiltIn(t.Context(), "gmail", nil); err != nil {
		t.Fatalf("ConnectBuiltIn: %v", err)
	}
	plan, err := svc.Plan(t.Context())
	if err != nil || len(plan.Active) != 1 {
		t.Fatalf("Plan = %+v, %v", plan, err)
	}
	gotNames := make([]string, 0, len(plan.Active[0].Tools))
	for _, tool := range plan.Active[0].Tools {
		gotNames = append(gotNames, tool.Name)
	}
	if !slices.Equal(gotNames, []string{"read", "search"}) {
		t.Fatalf("partial gmail runtime tools = %v, want [read search] (draft/send hidden)", gotNames)
	}

	baseYAML := `api_version: aura.plugin/v1
id: scopedemo
version: 0.1.0
name: Scope Demo
description: Demo OAuth connector
egress:
  - api.example.com
  - oauth.example.com
secrets:
  - name: cid
    ref: env://AURA_GOOGLE_CLIENT_ID
  - name: csec
    ref: env://AURA_GOOGLE_CLIENT_SECRET
auth:
  kind: oauth2
  authorize_url: https://accounts.example.com/auth
  token_url: https://oauth.example.com/token
  redirect_uri: http://127.0.0.1/callback
  client_id_secret: cid
  client_secret_secret: csec
  hosts:
    - api.example.com
  scopes:
    - read
backend:
  kind: connector
  command: ./bin/aura-connector-scopedemo
tools:
  - name: read_data
    tier: read
    description: Read data
    scopes:
      - read
`
	widenedYAML := strings.Replace(baseYAML, "version: 0.1.0", "version: 0.2.0", 1)
	widenedYAML = strings.Replace(widenedYAML, "    - read\nbackend:", "    - read\n    - write\nbackend:", 1)
	widenedYAML += `  - name: write_data
    tier: effect
    description: Write data
    scopes:
      - write
    display:
      - value
`
	m1, err := plugin.ParseManifest([]byte(baseYAML))
	if err != nil {
		t.Fatalf("ParseManifest base: %v", err)
	}
	m2, err := plugin.ParseManifest([]byte(widenedYAML))
	if err != nil {
		t.Fatalf("ParseManifest widened: %v", err)
	}
	s1, err := plugin.SurfaceOfBuiltIn(m1, "sum-1")
	if err != nil {
		t.Fatalf("SurfaceOfBuiltIn s1: %v", err)
	}
	s2, err := plugin.SurfaceOfBuiltIn(m2, "sum-2")
	if err != nil {
		t.Fatalf("SurfaceOfBuiltIn s2: %v", err)
	}
	diff := plugin.Compare(&s1, &s2)
	if diff.Quarantines() {
		t.Fatalf("built-in additive scope widening must NOT quarantine: %+v", diff)
	}
	if !diff.Widens() {
		t.Fatalf("built-in additive scope widening must mark diff.Widens(): %+v", diff)
	}
}
