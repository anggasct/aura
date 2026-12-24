package interpreter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestDefaultManifestHasPinnedDownloadURLsAndHosts(t *testing.T) {
	t.Parallel()
	manifest, err := DefaultManifest()
	if err != nil {
		t.Fatalf("DefaultManifest: %v", err)
	}
	for _, id := range []string{"python", "javascript", "go"} {
		rt, ok := manifest.Lookup(id)
		if !ok {
			t.Fatalf("missing runtime %q in embedded manifest", id)
		}
		if rt.DownloadURL == "" {
			t.Errorf("%s download_url is empty", id)
		}
		if len(rt.AllowedHosts()) == 0 {
			t.Errorf("%s allowed_download_hosts is empty", id)
		}
		if rt.EffectiveMaxArchiveBytes() <= 0 || rt.EffectiveMaxArchiveBytes() > maxArchiveBytes {
			t.Errorf("%s effective max_archive_bytes = %d out of range", id, rt.EffectiveMaxArchiveBytes())
		}
	}
}

func TestParseManifestRejectsInvalidDownloadFields(t *testing.T) {
	t.Parallel()
	validBase := func() Runtime {
		return Runtime{
			ID:                   "python",
			Version:              "3.12.16",
			Archive:              "python.tar.gz",
			DownloadURL:          "https://example.com/python.tar.gz",
			AllowedDownloadHosts: []string{"example.com"},
			MaxArchiveBytes:      1 << 20,
			SHA256:               "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Executable:           "bin/python",
			Argv:                 []string{PlaceholderExecutable, PlaceholderSource},
		}
	}
	cases := []struct {
		name   string
		mutate func(*Runtime)
	}{
		{name: "http scheme", mutate: func(r *Runtime) { r.DownloadURL = "http://example.com/python.tar.gz" }},
		{name: "userinfo in url", mutate: func(r *Runtime) { r.DownloadURL = "https://user:pass@example.com/python.tar.gz" }},
		{name: "invalid allowed host", mutate: func(r *Runtime) { r.AllowedDownloadHosts = []string{"https://bad/host"} }},
		{name: "tiny max_archive_bytes", mutate: func(r *Runtime) { r.MaxArchiveBytes = 128 }},
		{name: "oversize max_archive_bytes", mutate: func(r *Runtime) { r.MaxArchiveBytes = maxArchiveBytes + 1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt := validBase()
			tc.mutate(&rt)
			raw, err := json.Marshal(manifestFile{Runtimes: []Runtime{rt}})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if _, err := ParseManifest(raw); !fault.HasCode(err, ErrorCodeManifestInvalid) {
				t.Fatalf("ParseManifest = %v, want %s", err, ErrorCodeManifestInvalid)
			}
		})
	}
}

func TestInstallFromUpstreamDownloadsVerifiesAndIsIdempotent(t *testing.T) {
	t.Parallel()
	archiveBytes := buildArchive(t, validEntries())
	sum := sha256.Sum256(archiveBytes)
	digest := hex.EncodeToString(sum[:])

	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.tar.gz":
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(archiveBytes)
		case "/bad-digest.tar.gz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(buildArchive(t, append(validEntries(), fileEntry("lib/extra.txt", "tampered", 0o644))))
		case "/oversize.tar.gz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("a"), 4096))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	makeStore := func(t *testing.T, urlPath string, capBytes int64) *Store {
		t.Helper()
		raw, err := json.Marshal(manifestFile{
			Runtimes: []Runtime{{
				ID:              "python",
				Version:         "1.0.0",
				Archive:         "python.tar.gz",
				DownloadURL:     srv.URL + urlPath,
				MaxArchiveBytes: capBytes,
				SHA256:          digest,
				Executable:      "bin/tool",
				Argv:            []string{PlaceholderExecutable, PlaceholderSource},
			}},
		})
		if err != nil {
			t.Fatalf("marshal manifest: %v", err)
		}
		manifest, err := ParseManifest(raw)
		if err != nil {
			t.Fatalf("ParseManifest: %v", err)
		}
		store, err := NewStore(t.TempDir(), manifest, WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		t.Cleanup(func() { _, _ = store.Remove(context.Background(), "python", true) })
		return store
	}

	t.Run("downloads verifies and skips second call idempotently", func(t *testing.T) {
		store := makeStore(t, "/ok.tar.gz", 1<<20)
		res, err := store.InstallFromUpstream(t.Context(), "python")
		if err != nil {
			t.Fatalf("InstallFromUpstream: %v", err)
		}
		if res.Runtime != "python" || res.Version != "1.0.0" {
			t.Fatalf("InstallResult = %+v", res)
		}
		v, err := store.Verify(t.Context(), "python")
		if err != nil || v.State != StateInstalled {
			t.Fatalf("Verify = %+v, err=%v", v, err)
		}
		before := hits.Load()
		if _, err := store.InstallFromUpstream(t.Context(), "python"); err != nil {
			t.Fatalf("second InstallFromUpstream: %v", err)
		}
		if hits.Load() != before {
			t.Fatalf("idempotent InstallFromUpstream re-fetched upstream (%d -> %d)", before, hits.Load())
		}
	})

	t.Run("replaces damaged install cleanly", func(t *testing.T) {
		store := makeStore(t, "/ok.tar.gz", 1<<20)
		damagedDir := filepath.Join(store.runtimesPath(), "python", "1.0.0")
		if err := os.MkdirAll(damagedDir, 0o700); err != nil {
			t.Fatalf("mkdir damaged: %v", err)
		}
		if _, err := store.InstallFromUpstream(t.Context(), "python"); err != nil {
			t.Fatalf("InstallFromUpstream over damaged dir: %v", err)
		}
		v, err := store.Verify(t.Context(), "python")
		if err != nil || v.State != StateInstalled {
			t.Fatalf("Verify after repair = %+v, err=%v", v, err)
		}
	})

	t.Run("rejects digest mismatch", func(t *testing.T) {
		store := makeStore(t, "/bad-digest.tar.gz", 1<<20)
		if _, err := store.InstallFromUpstream(t.Context(), "python"); !fault.HasCode(err, ErrorCodeDigestMismatch) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeDigestMismatch)
		}
	})

	t.Run("rejects HTTP 404", func(t *testing.T) {
		store := makeStore(t, "/missing.tar.gz", 1<<20)
		if _, err := store.InstallFromUpstream(t.Context(), "python"); !fault.HasCode(err, ErrorCodeDownloadFailed) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeDownloadFailed)
		}
	})

	t.Run("rejects oversize archive", func(t *testing.T) {
		store := makeStore(t, "/oversize.tar.gz", 2048)
		if _, err := store.InstallFromUpstream(t.Context(), "python"); !fault.HasCode(err, ErrorCodeArchiveInvalid) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeArchiveInvalid)
		}
	})
}
