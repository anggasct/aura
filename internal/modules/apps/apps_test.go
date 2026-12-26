package apps_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/apps"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func buildTestTarGz(t *testing.T, entries []struct {
	name     string
	typeflag byte
	body     string
	linkname string
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: tf,
			Mode:     0o644,
			Size:     int64(len(e.body)),
			Linkname: e.linkname,
		}
		if tf == tar.TypeSymlink || tf == tar.TypeLink {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if tf == tar.TypeReg && e.body != "" {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("write tar body: %v", err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestHonestPresetsCatalogAndPlatformGating(t *testing.T) {
	t.Parallel()
	presets := apps.CuratedPresets()
	if len(presets) == 0 {
		t.Fatal("CuratedPresets returned empty")
	}

	var foundPlaywright, foundPostgres, foundNotion, foundLinear, foundContext7 bool
	for i := range presets {
		p := &presets[i]
		if p.ID == "figma" {
			t.Fatal("figma must not be present in CuratedPresets")
		}
		if p.ID == "playwright" {
			foundPlaywright = true
			availNoBrowser, reasonNoBrowser := p.Availability(apps.HostPosture{
				OS: "linux", Arch: "amd64", LinuxSandbox: true, BrowserLinux: false, ManagedNodeSupported: true,
			})
			if availNoBrowser || reasonNoBrowser != apps.ReasonNeedsBrowserCapability {
				t.Fatalf("playwright without browser-linux = %t, %q", availNoBrowser, reasonNoBrowser)
			}
			availWithBrowser, reasonWithBrowser := p.Availability(apps.HostPosture{
				OS: "linux", Arch: "amd64", LinuxSandbox: true, BrowserLinux: true, ManagedNodeSupported: true,
			})
			if !availWithBrowser || reasonWithBrowser != "" {
				t.Fatalf("playwright with browser-linux = %t, %q", availWithBrowser, reasonWithBrowser)
			}
		}
		if p.ID == "postgres" {
			foundPostgres = true
			if !p.Unconfined || p.UnconfinedWarning == "" {
				t.Fatalf("postgres must require explicit unconfined warning: %+v", p)
			}
			if len(p.Secrets) != 1 || p.Secrets[0].VaultName != "aura_mcp_postgres_url" {
				t.Fatalf("postgres secrets = %+v", p.Secrets)
			}
			if strings.Contains(p.Secrets[0].Placeholder, "secret") || strings.Contains(p.Description, "postgres://postgres:postgres") {
				t.Fatalf("postgres contains hardcoded credentials")
			}
		}
		if p.ID == "notion" {
			foundNotion = true
			if p.AuthKind != "oauth2" || p.Transport != "streamable_http" {
				t.Fatalf("notion preset = %+v", p)
			}
		}
		if p.ID == "linear" {
			foundLinear = true
			if p.AuthKind != "oauth2" || p.Transport != "streamable_http" {
				t.Fatalf("linear preset = %+v", p)
			}
		}
		if p.ID == "context7" {
			foundContext7 = true
			if p.PinnedPackage == nil || !strings.HasPrefix(p.PinnedPackage.Integrity, "sha512-") {
				t.Fatalf("context7 must pin sha512 SRI package: %+v", p)
			}
		}
		if p.PinnedPackage != nil {
			rawB64, ok := strings.CutPrefix(p.PinnedPackage.Integrity, "sha512-")
			if !ok {
				t.Fatalf("preset %s integrity missing sha512- prefix", p.ID)
			}
			decoded, decErr := base64.StdEncoding.DecodeString(rawB64)
			if decErr != nil || len(decoded) != 64 {
				t.Fatalf("preset %s integrity is not a valid 64-byte sha512 base64 digest: %v len=%d", p.ID, decErr, len(decoded))
			}
			if len(p.PinnedPackage.Dependencies) == 0 {
				t.Fatalf("preset %s missing pinned transitive dependencies", p.ID)
			}
			for _, dep := range p.PinnedPackage.Dependencies {
				depB64, depOK := strings.CutPrefix(dep.Integrity, "sha512-")
				depBytes, depErr := base64.StdEncoding.DecodeString(depB64)
				if !depOK || depErr != nil || len(depBytes) != 64 {
					t.Fatalf("preset %s dep %s has invalid sha512 integrity", p.ID, dep.InstallPath)
				}
			}
		}
	}
	if !foundPlaywright || !foundPostgres || !foundNotion || !foundLinear || !foundContext7 {
		t.Fatalf("missing expected presets: playwright=%t postgres=%t notion=%t linear=%t context7=%t", foundPlaywright, foundPostgres, foundNotion, foundLinear, foundContext7)
	}

	macHost := apps.HostPosture{OS: "darwin", Arch: "arm64", LinuxSandbox: false, BrowserLinux: false, ManagedNodeSupported: false}
	if ok, reason := apps.BuiltInConnectorAvailability(macHost); ok || reason != apps.ReasonNeedsLinux {
		t.Fatalf("non-Linux built-in availability = %t, %q; want false, needs_linux", ok, reason)
	}
	ctx7, ok := apps.FindPreset("context7")
	if !ok {
		t.Fatal("FindPreset(context7) missing")
	}
	if avail, reason := ctx7.Availability(macHost); avail || reason != apps.ReasonUnsupportedPlatform {
		t.Fatalf("context7 on darwin = %t, %q; want false, unsupported_platform", avail, reason)
	}
}

func TestNPMPackageInstallerSRISecurityAndReadOnlySeal(t *testing.T) {
	t.Parallel()
	goodTarball := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		body     string
		linkname string
	}{
		{name: "package/dist/index.js", body: "console.log('ok');\n"},
		{name: "package/package.json", body: `{"name":"demo","version":"1.0.0"}`},
	})
	goodSRI := apps.ComputeSHA512SRI(goodTarball)

	symlinkTarball := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		body     string
		linkname string
	}{
		{name: "package/dist/index.js", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
	})
	traversalTarball := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		body     string
		linkname string
	}{
		{name: "package/../../escape.js", body: "bad"},
	})
	collisionTarball := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		body     string
		linkname string
	}{
		{name: "package/dist/Index.js", body: "a"},
		{name: "package/dist/index.js", body: "b"},
	})

	payload := goodTarball
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dataRoot := t.TempDir()
	installer, err := apps.NewNPMPackageInstaller(dataRoot, srv.Client(), nil)
	if err != nil {
		t.Fatalf("NewNPMPackageInstaller: %v", err)
	}

	installed, err := installer.Install(t.Context(), "context7", &apps.PinnedNPMPackage{
		PackageName: "@upstash/context7-mcp",
		Version:     "1.0.21",
		TarballURL:  srv.URL + "/good.tgz",
		Integrity:   goodSRI,
		EntryPath:   "package/dist/index.js",
	})
	if err != nil {
		t.Fatalf("Install valid tarball: %v", err)
	}
	dirInfo, err := os.Stat(installed.Dir)
	if err != nil || dirInfo.Mode().Perm() != 0o555 {
		t.Fatalf("sealed dir mode = %v (%v), want 0555", dirInfo, err)
	}
	fileInfo, err := os.Stat(installed.EntryPath)
	if err != nil || fileInfo.Mode().Perm() != 0o444 {
		t.Fatalf("sealed entry mode = %v (%v), want 0444", fileInfo, err)
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(dataRoot, func(p string, d os.DirEntry, _ error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	})

	if _, err := installer.Install(t.Context(), "bad-sri", &apps.PinnedNPMPackage{
		PackageName: "demo",
		Version:     "1.0.0",
		TarballURL:  srv.URL + "/good.tgz",
		Integrity:   apps.ComputeSHA512SRI([]byte("different")),
		EntryPath:   "package/dist/index.js",
	}); !fault.HasCode(err, apps.ErrSRIMismatch) {
		t.Fatalf("SRI mismatch err = %v, want %s", err, apps.ErrSRIMismatch)
	}

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "symlink", data: symlinkTarball},
		{name: "traversal", data: traversalTarball},
		{name: "case_collision", data: collisionTarball},
	} {
		payload = tc.data
		_, err := installer.Install(t.Context(), "bad-"+tc.name, &apps.PinnedNPMPackage{
			PackageName: "demo",
			Version:     "1.0.0",
			TarballURL:  srv.URL + "/" + tc.name + ".tgz",
			Integrity:   apps.ComputeSHA512SRI(tc.data),
			EntryPath:   "package/dist/index.js",
		})
		if !fault.HasCode(err, apps.ErrArchiveUnsafe) {
			t.Fatalf("%s err = %v, want %s", tc.name, err, apps.ErrArchiveUnsafe)
		}
	}
}

func TestAppStoreStateConfigAndTestingModeInvalidGrant(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, apps.Schema())
	store, err := apps.NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	createdAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := store.UpsertState(t.Context(), &apps.AppState{
		AppID:          "gmail",
		State:          apps.StateConnected,
		AccountSubject: "sub-1",
		AccountLabel:   "owner@example.com",
		AuthCreatedAt:  &createdAt,
		GrantedScopes:  []string{"https://www.googleapis.com/auth/gmail.readonly"},
		Since:          createdAt,
		UpdatedAt:      createdAt,
	}); err != nil {
		t.Fatalf("UpsertState: %v", err)
	}

	sevenDaysLater := createdAt.Add(7 * 24 * time.Hour)
	st, err := store.RecordRefreshInvalidGrant(t.Context(), "gmail", sevenDaysLater)
	if err != nil {
		t.Fatalf("RecordRefreshInvalidGrant: %v", err)
	}
	if st.SevenDayExpiryCount != 1 || st.State != apps.StateSignIn {
		t.Fatalf("7-day expiry state = %+v", st)
	}
	if !apps.IsGoogleTestModeSuspected(&st, &createdAt, sevenDaysLater) {
		t.Fatal("expected IsGoogleTestModeSuspected = true for 7-day expiry on new client")
	}

	revokedAt := sevenDaysLater.Add(time.Minute)
	st.OwnerRevokedAt = &revokedAt
	st.AuthCreatedAt = &createdAt
	if err := store.UpsertState(t.Context(), &st); err != nil {
		t.Fatalf("UpsertState owner revoked: %v", err)
	}
	stAfterRevoke, err := store.RecordRefreshInvalidGrant(t.Context(), "gmail", sevenDaysLater.Add(time.Hour))
	if err != nil {
		t.Fatalf("RecordRefreshInvalidGrant after revoke: %v", err)
	}
	if stAfterRevoke.SevenDayExpiryCount != 1 {
		t.Fatalf("owner-revoked grant must not increment SevenDayExpiryCount: got %d", stAfterRevoke.SevenDayExpiryCount)
	}

	if err := store.UpsertConfig(t.Context(), &apps.AppConfig{
		AppID:            "caldav",
		BaseURL:          "https://caldav.fastmail.com/dav/calendars",
		PinnedEgressHost: "caldav.fastmail.com",
		ProviderPreset:   "fastmail",
		UpdatedAt:        sevenDaysLater,
	}); err != nil {
		t.Fatalf("UpsertConfig: %v", err)
	}
	cfg, ok, err := store.GetConfig(t.Context(), "caldav")
	if err != nil || !ok || cfg.ProviderPreset != "fastmail" || cfg.PinnedEgressHost != "caldav.fastmail.com" {
		t.Fatalf("GetConfig = %+v, %t, %v", cfg, ok, err)
	}
}

func TestLiveValidatorsGitHubAndDAV(t *testing.T) {
	t.Parallel()
	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghp_valid" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 42, "login": "octocat"})
	}))
	defer ghServer.Close()

	res, err := apps.ValidateGitHubToken(t.Context(), ghServer.Client(), ghServer.URL, "ghp_valid")
	if err != nil || res.AccountLabel != "octocat" || res.AccountSubject != "42" {
		t.Fatalf("ValidateGitHubToken(valid) = %+v, %v", res, err)
	}
	if _, err := apps.ValidateGitHubToken(t.Context(), ghServer.Client(), ghServer.URL, "ghp_wrong"); !fault.HasCode(err, apps.ErrValidationFailed) {
		t.Fatalf("ValidateGitHubToken(wrong) err = %v, want %s", err, apps.ErrValidationFailed)
	}

	davServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "alice" || pass != "app-pass" || r.Method != "PROPFIND" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
	}))
	defer davServer.Close()

	davRes, err := apps.ValidateDAVCredentials(t.Context(), davServer.Client(), davServer.URL, "alice", "app-pass")
	if err != nil || davRes.AccountLabel != "alice" {
		t.Fatalf("ValidateDAVCredentials(valid) = %+v, %v", davRes, err)
	}
	if _, err := apps.ValidateDAVCredentials(t.Context(), davServer.Client(), davServer.URL, "alice", "bad-pass"); !fault.HasCode(err, apps.ErrValidationFailed) {
		t.Fatalf("ValidateDAVCredentials(wrong) err = %v, want %s", err, apps.ErrValidationFailed)
	}
}
