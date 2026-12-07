package dist

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
)

type zipItem struct {
	name string
	body []byte
	mode fs.FileMode
}

func buildTestZip(t *testing.T, items []zipItem) (raw []byte, shaHex string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, item := range items {
		hdr := &zip.FileHeader{Name: item.name, Method: zip.Deflate}
		hdr.SetMode(item.mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader(%s): %v", item.name, err)
		}
		if _, err := w.Write(item.body); err != nil {
			t.Fatalf("Write(%s): %v", item.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	raw = buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func testManifest(shaHex, downloadURL string, maxArchive, maxExtracted int64) *Manifest {
	if downloadURL == "" {
		downloadURL = "https://storage.googleapis.com/chrome-for-testing-public/149.0.0.1/linux64/chrome.zip"
	}
	return &Manifest{
		Runtimes: []RuntimeEntry{{
			ID:                DefaultRuntimeID,
			Version:           "149.0.0.1",
			ReleaseDate:       "2026-11-06",
			DownloadURL:       downloadURL,
			SHA256:            shaHex,
			Executable:        "chrome/chrome-headless-shell",
			MaxArchiveBytes:   maxArchive,
			MaxExtractedBytes: maxExtracted,
		}},
	}
}

func TestEmbeddedManifestAndFlagsAndDependencies(t *testing.T) {
	t.Parallel()
	m, err := EmbeddedManifest()
	if err != nil {
		t.Fatalf("EmbeddedManifest: %v", err)
	}
	entry, ok := m.Lookup(DefaultRuntimeID)
	if !ok || entry.Executable == "" {
		t.Fatalf("embedded default runtime missing: %+v", entry)
	}
	if _, err := ParseManifest([]byte(`{"runtimes":[],"extra":1}`)); !fault.HasCode(err, ErrorCodeManifestInvalid) {
		t.Fatalf("unknown field err = %v, want %s", err, ErrorCodeManifestInvalid)
	}
	args, err := BuildLaunchArgs(t.TempDir())
	if err != nil {
		t.Fatalf("BuildLaunchArgs: %v", err)
	}
	if err := ValidateLaunchArgs(args); err != nil {
		t.Fatalf("ValidateLaunchArgs(valid): %v", err)
	}
	for _, bad := range [][]string{
		{"--headless", "--no-sandbox"},
		{"--headless", "--disable-web-security"},
		{"--headless", "--remote-debugging-port=9222"},
		{"--headless", "--unknown-flag"},
	} {
		if err := ValidateLaunchArgs(bad); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("ValidateLaunchArgs(%v) = %v, want %s", bad, err, ErrorCodeInvalidArgument)
		}
	}
	env, err := CleanEnvironment(t.TempDir())
	if err != nil || len(env) != 6 {
		t.Fatalf("CleanEnvironment = (%v, %v)", env, err)
	}
	deps := Dependencies("linux", "amd64", capability.Dependencies{capability.DependencyProcessContainment: true})
	if !deps[capability.DependencyBrowserRuntime] {
		t.Fatal("expected browser-runtime dependency on linux/amd64 with containment")
	}
	depsArm := Dependencies("linux", "arm64", capability.Dependencies{capability.DependencyProcessContainment: true})
	if depsArm[capability.DependencyBrowserRuntime] {
		t.Fatal("browser-runtime must be false on arm64")
	}
	depsUncontained := Dependencies("linux", "amd64", capability.Dependencies{})
	if depsUncontained[capability.DependencyBrowserRuntime] {
		t.Fatal("browser-runtime must be false without containment")
	}
}

func TestStoreInstallVerifyTamperStaleAndRemove(t *testing.T) {
	t.Parallel()
	raw, shaHex := buildTestZip(t, []zipItem{
		{name: "chrome/chrome-headless-shell", body: []byte("#!/bin/sh\nexit 0\n"), mode: 0o755},
		{name: "chrome/resources.pak", body: []byte("pak-bytes"), mode: 0o644},
	})
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, err := NewStore(StoreOptions{
		DataRoot: t.TempDir(),
		Manifest: testManifest(shaHex, "", 1<<20, 2<<20),
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	installed, err := store.InstallFromReader(t.Context(), DefaultRuntimeID, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("InstallFromReader: %v", err)
	}
	if installed.Version != "149.0.0.1" || installed.TreeSHA256 == "" {
		t.Fatalf("unexpected installed runtime: %+v", installed)
	}

	verified, err := store.Verify(t.Context(), DefaultRuntimeID, 45*24*time.Hour)
	if err != nil || !verified.Verified || verified.PinStale {
		t.Fatalf("Verify fresh = (%+v, %v), want verified & not stale", verified, err)
	}

	stale, err := store.Verify(t.Context(), DefaultRuntimeID, 5*24*time.Hour)
	if err != nil || !stale.Verified || !stale.PinStale {
		t.Fatalf("Verify stale = (%+v, %v), want verified & stale", stale, err)
	}

	if runtime.GOOS == "linux" {
		target := filepath.Join(verified.BundleDir, "chrome", "resources.pak")
		if err := os.Chmod(filepath.Dir(target), 0o700); err != nil {
			t.Fatalf("chmod dir: %v", err)
		}
		if err := os.Chmod(target, 0o600); err != nil {
			t.Fatalf("chmod file: %v", err)
		}
		if err := os.WriteFile(target, []byte("tampered"), 0o600); err != nil {
			t.Fatalf("write tamper: %v", err)
		}
		tampered, err := store.Verify(t.Context(), DefaultRuntimeID, 45*24*time.Hour)
		if err != nil || tampered.Verified {
			t.Fatalf("tampered bundle must fail verify: %+v, err=%v", tampered, err)
		}
	}

	removed, err := store.Remove(t.Context(), DefaultRuntimeID)
	if err != nil || !removed.Removed {
		t.Fatalf("Remove = (%+v, %v), want removed", removed, err)
	}
	after, err := store.Verify(t.Context(), DefaultRuntimeID, 45*24*time.Hour)
	if err != nil || after.Installed || after.Verified {
		t.Fatalf("Verify after remove = (%+v, %v), want uninstalled", after, err)
	}
}

func TestStoreRejectsBadChecksumSymlinkTraversalAndZipBomb(t *testing.T) {
	t.Parallel()
	t.Run("checksum mismatch", func(t *testing.T) {
		t.Parallel()
		raw, _ := buildTestZip(t, []zipItem{{name: "chrome/chrome-headless-shell", body: []byte("bin"), mode: 0o755}})
		store, err := NewStore(StoreOptions{
			DataRoot: t.TempDir(),
			Manifest: testManifest("0000000000000000000000000000000000000000000000000000000000000000", "", 1<<20, 2<<20),
		})
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		if _, err := store.InstallFromReader(t.Context(), DefaultRuntimeID, bytes.NewReader(raw)); !fault.HasCode(err, ErrorCodeChecksumMismatch) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeChecksumMismatch)
		}
	})

	t.Run("symlink rejected", func(t *testing.T) {
		t.Parallel()
		raw, shaHex := buildTestZip(t, []zipItem{
			{name: "chrome/chrome-headless-shell", body: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777},
		})
		store, err := NewStore(StoreOptions{
			DataRoot: t.TempDir(),
			Manifest: testManifest(shaHex, "", 1<<20, 2<<20),
		})
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		if _, err := store.InstallFromReader(t.Context(), DefaultRuntimeID, bytes.NewReader(raw)); !fault.HasCode(err, ErrorCodeManifestInvalid) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeManifestInvalid)
		}
	})

	t.Run("zip slip rejected", func(t *testing.T) {
		t.Parallel()
		raw, shaHex := buildTestZip(t, []zipItem{
			{name: "../escape", body: []byte("bad"), mode: 0o644},
		})
		store, err := NewStore(StoreOptions{
			DataRoot: t.TempDir(),
			Manifest: testManifest(shaHex, "", 1<<20, 2<<20),
		})
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		if _, err := store.InstallFromReader(t.Context(), DefaultRuntimeID, bytes.NewReader(raw)); !fault.HasCode(err, ErrorCodeManifestInvalid) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeManifestInvalid)
		}
	})

	t.Run("zip bomb rejected", func(t *testing.T) {
		t.Parallel()
		raw, shaHex := buildTestZip(t, []zipItem{
			{name: "chrome/chrome-headless-shell", body: bytes.Repeat([]byte("A"), 64<<10), mode: 0o755},
		})
		store, err := NewStore(StoreOptions{
			DataRoot: t.TempDir(),
			Manifest: testManifest(shaHex, "", 4096, 8192),
		})
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		if _, err := store.InstallFromReader(t.Context(), DefaultRuntimeID, bytes.NewReader(raw)); !fault.HasCode(err, ErrorCodeResourceExceeded) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeResourceExceeded)
		}
	})

	t.Run("upstream download via injected client", func(t *testing.T) {
		t.Parallel()
		raw, shaHex := buildTestZip(t, []zipItem{
			{name: "chrome/chrome-headless-shell", body: []byte("bin"), mode: 0o755},
		})
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(raw)
		}))
		defer srv.Close()
		store, err := NewStore(StoreOptions{
			DataRoot:   t.TempDir(),
			Manifest:   testManifest(shaHex, srv.URL+"/chrome.zip", 1<<20, 2<<20),
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		installed, err := store.InstallFromUpstream(t.Context(), DefaultRuntimeID)
		if err != nil || installed.SHA256 != shaHex {
			t.Fatalf("InstallFromUpstream = (%+v, %v)", installed, err)
		}
		if _, err := store.Remove(t.Context(), DefaultRuntimeID); err != nil {
			t.Fatalf("Remove cleanup: %v", err)
		}
	})
}
