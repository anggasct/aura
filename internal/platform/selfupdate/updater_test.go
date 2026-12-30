package selfupdate_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/selfupdate"
)

type testService struct {
	active        bool
	restartCalls  atomic.Int32
	failReadyOnce bool
	readyCalls    atomic.Int32
	failRestart   bool
}

func (s *testService) IsActive(_ context.Context, _ string) (bool, error) {
	return s.active, nil
}

func (s *testService) Restart(_ context.Context, _ string) error {
	s.restartCalls.Add(1)
	if s.failRestart {
		return errors.New("restart failed")
	}
	return nil
}

func (s *testService) WaitReady(_ context.Context, _ string, _ time.Duration) error {
	call := s.readyCalls.Add(1)
	if s.failReadyOnce && call == 1 {
		return fault.New(selfupdate.ErrorCodeHealthCheckFailed, "probe timed out")
	}
	return nil
}

func makeExecutableScript(t *testing.T, version, commit string) []byte {
	t.Helper()
	return makeExecutableScriptWithProfile(t, version, commit, "native-linux")
}

func makeExecutableScriptWithProfile(t *testing.T, version, commit, profile string) []byte {
	t.Helper()
	return []byte(fmt.Sprintf("#!/usr/bin/env sh\nprintf '{\"version\":%q,\"commit\":%q,\"platform\":\"linux/amd64\",\"profile\":%q}\\n'\n", version, commit, profile))
}

func makeTarGz(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range entries {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("write tar content: %v", err)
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

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type releaseFixtureOpts struct {
	key              testMinisignKey
	tag              string
	version          string
	commit           string
	profile          string
	timestamp        int64
	archiveBytes     []byte
	checksumOverride string
	omitSignature    bool
	serveLatest      bool
	etag             string
	requestCounter   *atomic.Int32
	checksumCounter  *atomic.Int32
}

func newSignedReleaseServer(t *testing.T, opts releaseFixtureOpts) *httptest.Server {
	t.Helper()
	assetName := "aura-linux-amd64.tar.gz"
	checksumLine := fmt.Sprintf("%s  %s\n", sha256Hex(opts.archiveBytes), assetName)
	if opts.checksumOverride != "" {
		checksumLine = opts.checksumOverride
	}
	ver := opts.version
	if ver == "" {
		ver = opts.tag
	}
	profile := opts.profile
	if profile == "" {
		profile = "native-linux"
	}
	ts := opts.timestamp
	if ts == 0 {
		ts = 1766534400
	}
	comment := formatTrustedComment("anggasct/aura", opts.tag, ver, opts.commit, profile, ts)
	sigBytes := signTestMinisign(t, opts.key, []byte(checksumLine), comment, true)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveRelease := func() {
			if opts.requestCounter != nil {
				opts.requestCounter.Add(1)
			}
			if opts.etag != "" {
				if r.Header.Get("If-None-Match") == opts.etag {
					w.Header().Set("ETag", opts.etag)
					w.WriteHeader(http.StatusNotModified)
					return
				}
				w.Header().Set("ETag", opts.etag)
			}
			w.Header().Set("Content-Type", "application/json")
			assets := []map[string]any{
				{"name": assetName, "browser_download_url": srv.URL + "/download/" + assetName},
				{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/download/SHA256SUMS.txt"},
			}
			if !opts.omitSignature {
				assets = append(assets, map[string]any{
					"name":                 "SHA256SUMS.txt.minisig",
					"browser_download_url": srv.URL + "/download/SHA256SUMS.txt.minisig",
				})
			}
			payload := map[string]any{
				"tag_name":         opts.tag,
				"target_commitish": opts.commit,
				"prerelease":       opts.tag == "server-latest",
				"published_at":     time.Unix(ts, 0).UTC().Format(time.RFC3339),
				"body":             fmt.Sprintf("Build (`%s`).", opts.commit[:min(8, len(opts.commit))]),
				"assets":           assets,
			}
			_ = json.NewEncoder(w).Encode(payload)
		}

		switch r.URL.Path {
		case "/repos/anggasct/aura/releases/latest":
			if opts.serveLatest {
				serveRelease()
				return
			}
			http.NotFound(w, r)
		case "/repos/anggasct/aura/releases/tags/" + opts.tag:
			serveRelease()
		case "/download/" + assetName:
			_, _ = w.Write(opts.archiveBytes)
		case "/download/SHA256SUMS.txt":
			if opts.checksumCounter != nil {
				opts.checksumCounter.Add(1)
			}
			_, _ = w.Write([]byte(checksumLine))
		case "/download/SHA256SUMS.txt.minisig":
			_, _ = w.Write(sigBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestUpdaterCheckAndInstallAndUpToDate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v0.1.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	key := generateTestMinisignKey(t)
	newCommit := "fc1d09f75dd6464c795d5c4128bf6e0bb22acce9"
	newBytes := makeExecutableScript(t, "fc1d09f7", "fc1d09f7")
	archive := makeTarGz(t, map[string][]byte{"aura": newBytes})
	srv := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "server-latest",
		version:      "fc1d09f7",
		commit:       newCommit,
		timestamp:    time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC).Unix(),
		archiveBytes: archive,
	})
	svc := &testService{active: true}

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srv.Client(),
		APIBaseURL:      srv.URL,
		PinnedPublicKey: key.pubB64,
		Service:         svc,
		Current:         selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111", Built: "2026-12-20T00:00:00Z", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	checkRes, err := updater.Run(t.Context(), &selfupdate.Request{CheckOnly: true})
	if err != nil {
		t.Fatalf("check failed: %v", err)
	}
	if checkRes.Status != selfupdate.StatusUpdateAvailable || !checkRes.UpdateAvailable {
		t.Fatalf("unexpected check result: %+v", checkRes)
	}
	if checkRes.TargetCommit != "fc1d09f7" {
		t.Fatalf("target commit = %q, want fc1d09f7", checkRes.TargetCommit)
	}
	afterCheckBytes, _ := os.ReadFile(binPath)
	if !bytes.Equal(afterCheckBytes, oldBytes) {
		t.Fatalf("--check modified binary on disk")
	}

	updateRes, err := updater.Run(t.Context(), &selfupdate.Request{})
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if updateRes.Status != selfupdate.StatusUpdated || !updateRes.ServiceRestarted || updateRes.RolledBack {
		t.Fatalf("unexpected update result: %+v", updateRes)
	}
	if updateRes.BackupPath == "" {
		t.Fatalf("expected backup path to be recorded")
	}
	if _, err := os.Stat(updateRes.BackupPath); err != nil {
		t.Fatalf("backup missing on disk: %v", err)
	}
	installedBytes, _ := os.ReadFile(binPath)
	if !bytes.Equal(installedBytes, newBytes) {
		t.Fatalf("installed binary content mismatch")
	}
	if svc.restartCalls.Load() != 1 {
		t.Fatalf("restart calls = %d, want 1", svc.restartCalls.Load())
	}

	upToDateUpdater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srv.Client(),
		APIBaseURL:      srv.URL,
		PinnedPublicKey: key.pubB64,
		Service:         svc,
		Current:         selfupdate.BuildMeta{Version: "fc1d09f7", Commit: "fc1d09f7", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New upToDate: %v", err)
	}
	noOpRes, err := upToDateUpdater.Run(t.Context(), &selfupdate.Request{})
	if err != nil {
		t.Fatalf("up-to-date run failed: %v", err)
	}
	if noOpRes.Status != selfupdate.StatusUpToDate || noOpRes.UpdateAvailable {
		t.Fatalf("expected up_to_date, got %+v", noOpRes)
	}
	if svc.restartCalls.Load() != 1 {
		t.Fatalf("up-to-date should not restart service")
	}
}

func TestUpdaterRejectsUnsignedTamperedDowngradeAndProfileMismatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v0.3.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	key := generateTestMinisignKey(t)
	newArchive := makeTarGz(t, map[string][]byte{"aura": makeExecutableScript(t, "v0.4.0", "22222222")})

	srvUnsigned := newSignedReleaseServer(t, releaseFixtureOpts{
		key:           key,
		tag:           "v0.4.0",
		commit:        "2222222222222222222222222222222222222222",
		archiveBytes:  newArchive,
		omitSignature: true,
		serveLatest:   true,
	})
	uUnsigned, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvUnsigned.Client(),
		APIBaseURL:      srvUnsigned.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uUnsigned.Run(t.Context(), &selfupdate.Request{}); !fault.HasCode(err, selfupdate.ErrorCodeSignatureInvalid) {
		t.Fatalf("expected signature invalid for missing .minisig, got %v", err)
	}

	badChecksum := strings.Repeat("0", 64) + "  aura-linux-amd64.tar.gz\n"
	srvBadHash := newSignedReleaseServer(t, releaseFixtureOpts{
		key:              key,
		tag:              "server-latest",
		commit:           "2222222222222222222222222222222222222222",
		archiveBytes:     newArchive,
		checksumOverride: badChecksum,
	})
	uBadHash, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvBadHash.Client(),
		APIBaseURL:      srvBadHash.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uBadHash.Run(t.Context(), &selfupdate.Request{}); !fault.HasCode(err, selfupdate.ErrorCodeChecksumMismatch) {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}

	srvDowngrade := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v0.2.0",
		commit:       "3333333333333333333333333333333333333333",
		archiveBytes: newArchive,
		serveLatest:  true,
	})
	uDowngrade, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvDowngrade.Client(),
		APIBaseURL:      srvDowngrade.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uDowngrade.Run(t.Context(), &selfupdate.Request{Version: "v0.2.0", Force: true}); !fault.HasCode(err, selfupdate.ErrorCodeDowngradeRejected) {
		t.Fatalf("expected semver downgrade rejection, got %v", err)
	}

	srvBareSemverDowngrade := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v0.3.0",
		commit:       "3333333333333333333333333333333333333334",
		archiveBytes: newArchive,
	})
	uBareSemverDowngrade, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvBareSemverDowngrade.Client(),
		APIBaseURL:      srvBareSemverDowngrade.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "0.4.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uBareSemverDowngrade.Run(t.Context(), &selfupdate.Request{Version: "v0.3.0", Force: true}); !fault.HasCode(err, selfupdate.ErrorCodeDowngradeRejected) {
		t.Fatalf("expected bare-semver 0.4.0 -> v0.3.0 downgrade rejection, got %v", err)
	}

	srvPreDowngrade := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v1.0.0-rc.2",
		commit:       "3333333333333333333333333333333333333335",
		archiveBytes: newArchive,
	})
	uPreDowngrade, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvPreDowngrade.Client(),
		APIBaseURL:      srvPreDowngrade.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v1.0.0-rc.10", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uPreDowngrade.Run(t.Context(), &selfupdate.Request{Version: "v1.0.0-rc.2", Force: true}); !fault.HasCode(err, selfupdate.ErrorCodeDowngradeRejected) {
		t.Fatalf("expected prerelease v1.0.0-rc.10 -> v1.0.0-rc.2 downgrade rejection, got %v", err)
	}

	srvPreUpgrade := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v1.0.0-rc.10",
		commit:       "3333333333333333333333333333333333333336",
		archiveBytes: newArchive,
	})
	uPreUpgrade, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvPreUpgrade.Client(),
		APIBaseURL:      srvPreUpgrade.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v1.0.0-rc.2", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	preCheck, err := uPreUpgrade.Check(t.Context(), &selfupdate.CheckRequest{Version: "v1.0.0-rc.10"})
	if err != nil || !preCheck.UpdateAvailable {
		t.Fatalf("expected prerelease v1.0.0-rc.2 -> v1.0.0-rc.10 upgrade available, got %+v err=%v", preCheck, err)
	}

	srvRollingOld := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "server-latest",
		commit:       "4444444444444444444444444444444444444444",
		timestamp:    1766000000,
		archiveBytes: newArchive,
	})
	uRollingOld, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvRollingOld.Client(),
		APIBaseURL:      srvRollingOld.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "dev", Commit: "11111111", Built: time.Unix(1766500000, 0).UTC().Format(time.RFC3339), Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uRollingOld.Run(t.Context(), &selfupdate.Request{}); !fault.HasCode(err, selfupdate.ErrorCodeDowngradeRejected) {
		t.Fatalf("expected rolling timestamp downgrade rejection, got %v", err)
	}

	wrongProfileArchive := makeTarGz(t, map[string][]byte{"aura": makeExecutableScriptWithProfile(t, "v0.4.0", "55555555", "core")})
	srvWrongProfile := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v0.4.0",
		commit:       "5555555555555555555555555555555555555555",
		profile:      "native-linux",
		archiveBytes: wrongProfileArchive,
		serveLatest:  true,
	})
	uWrongProfile, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvWrongProfile.Client(),
		APIBaseURL:      srvWrongProfile.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uWrongProfile.Run(t.Context(), &selfupdate.Request{}); !fault.HasCode(err, selfupdate.ErrorCodeProfileMismatch) {
		t.Fatalf("expected staged binary profile mismatch rejection, got %v", err)
	}

	srvTargetChanged := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "server-latest",
		commit:       "6666666666666666666666666666666666666666",
		archiveBytes: newArchive,
	})
	uTargetChanged, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvTargetChanged.Client(),
		APIBaseURL:      srvTargetChanged.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uTargetChanged.Run(t.Context(), &selfupdate.Request{ExpectedSHA256: strings.Repeat("f", 64)}); !fault.HasCode(err, selfupdate.ErrorCodeTargetChanged) {
		t.Fatalf("expected target changed rejection, got %v", err)
	}

	traversalArchive := makeTarGz(t, map[string][]byte{"../evil": []byte("nope"), "aura": oldBytes})
	srvTraversal := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "server-latest",
		commit:       "7777777777777777777777777777777777777777",
		archiveBytes: traversalArchive,
	})
	uTraversal, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srvTraversal.Client(),
		APIBaseURL:      srvTraversal.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := uTraversal.Run(t.Context(), &selfupdate.Request{}); !fault.HasCode(err, selfupdate.ErrorCodeArchiveInvalid) {
		t.Fatalf("expected archive invalid error on traversal, got %v", err)
	}

	stillOld, _ := os.ReadFile(binPath)
	if !bytes.Equal(stillOld, oldBytes) {
		t.Fatalf("failed updates must leave installed binary untouched")
	}
}

func TestUpdaterCheckETagCacheAndRefreshThrottle(t *testing.T) {
	t.Parallel()
	key := generateTestMinisignKey(t)
	archive := makeTarGz(t, map[string][]byte{"aura": makeExecutableScript(t, "v0.4.0", "22222222")})
	var relReqs, sumReqs atomic.Int32
	srv := newSignedReleaseServer(t, releaseFixtureOpts{
		key:             key,
		tag:             "v0.4.0",
		commit:          "2222222222222222222222222222222222222222",
		archiveBytes:    archive,
		serveLatest:     true,
		etag:            `"etag-v040"`,
		requestCounter:  &relReqs,
		checksumCounter: &sumReqs,
	})

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srv.Client(),
		APIBaseURL:      srv.URL,
		PinnedPublicKey: key.pubB64,
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, ok := updater.CachedStatus(); ok || relReqs.Load() != 0 {
		t.Fatalf("CachedStatus before any check = %v, %d requests", ok, relReqs.Load())
	}
	res1, err := updater.Check(t.Context(), &selfupdate.CheckRequest{Channel: selfupdate.ChannelStable})
	if err != nil {
		t.Fatalf("first Check: %v", err)
	}
	if cached, ok := updater.CachedStatus(); !ok || !cached.UpdateAvailable || relReqs.Load() != 1 {
		t.Fatalf("CachedStatus after a check = %+v, %v, %d requests", cached, ok, relReqs.Load())
	}
	if !res1.UpdateAvailable || !res1.SignatureValid || res1.SHA256 != sha256Hex(archive) {
		t.Fatalf("unexpected first Check: %+v", res1)
	}
	if relReqs.Load() != 1 || sumReqs.Load() != 1 {
		t.Fatalf("counts after first check = (%d, %d), want (1, 1)", relReqs.Load(), sumReqs.Load())
	}

	now = now.Add(2 * time.Minute)
	if _, err := updater.Check(t.Context(), &selfupdate.CheckRequest{Channel: selfupdate.ChannelStable}); err != nil {
		t.Fatalf("cached Check: %v", err)
	}
	if relReqs.Load() != 1 {
		t.Fatalf("expected 5-min cache hit, got %d requests", relReqs.Load())
	}

	now = now.Add(4 * time.Minute)
	if _, err := updater.Check(t.Context(), &selfupdate.CheckRequest{Channel: selfupdate.ChannelStable}); err != nil {
		t.Fatalf("revalidated Check: %v", err)
	}
	if relReqs.Load() != 2 || sumReqs.Load() != 1 {
		t.Fatalf("expected 304 ETag revalidation without checksum re-download, got (%d, %d)", relReqs.Load(), sumReqs.Load())
	}

	if _, err := updater.Check(t.Context(), &selfupdate.CheckRequest{Channel: selfupdate.ChannelStable, Refresh: true}); err != nil {
		t.Fatalf("first refresh Check: %v", err)
	}
	if relReqs.Load() != 3 {
		t.Fatalf("expected refresh to hit upstream, got %d", relReqs.Load())
	}

	now = now.Add(10 * time.Second)
	if _, err := updater.Check(t.Context(), &selfupdate.CheckRequest{Channel: selfupdate.ChannelStable, Refresh: true}); err != nil {
		t.Fatalf("throttled refresh Check: %v", err)
	}
	if relReqs.Load() != 3 {
		t.Fatalf("expected refresh within 30s to be throttled, got %d", relReqs.Load())
	}

	now = now.Add(25 * time.Second)
	if _, err := updater.Check(t.Context(), &selfupdate.CheckRequest{Channel: selfupdate.ChannelStable, Refresh: true}); err != nil {
		t.Fatalf("unthrottled refresh Check: %v", err)
	}
	if relReqs.Load() != 4 {
		t.Fatalf("expected refresh after 30s to hit upstream, got %d", relReqs.Load())
	}
}

func TestUpdaterAutoRollbackOnFailedReadinessAndExactSHARollback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v0.1.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	key := generateTestMinisignKey(t)
	newBytes := makeExecutableScript(t, "v0.2.0", "22222222")
	archive := makeTarGz(t, map[string][]byte{"aura": newBytes})
	srv := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v0.2.0",
		commit:       "2222222222222222222222222222222222222222",
		archiveBytes: archive,
		serveLatest:  true,
	})
	svc := &testService{active: true, failReadyOnce: true}

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srv.Client(),
		APIBaseURL:      srv.URL,
		PinnedPublicKey: key.pubB64,
		Service:         svc,
		Current:         selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := updater.Run(t.Context(), &selfupdate.Request{})
	if !fault.HasCode(err, selfupdate.ErrorCodeHealthCheckFailed) {
		t.Fatalf("expected health check failure, got %v", err)
	}
	if !res.RolledBack || res.Status != selfupdate.StatusRolledBack {
		t.Fatalf("expected automatic rollback result, got %+v", res)
	}
	restoredBytes, _ := os.ReadFile(binPath)
	if !bytes.Equal(restoredBytes, oldBytes) {
		t.Fatalf("binary was not restored after auto-rollback")
	}
	if svc.restartCalls.Load() != 2 {
		t.Fatalf("expected 2 restarts (new + rollback), got %d", svc.restartCalls.Load())
	}

	svc.failReadyOnce = false
	if _, err := updater.Run(t.Context(), &selfupdate.Request{}); err != nil {
		t.Fatalf("second update failed: %v", err)
	}

	symlinkBak := binPath + ".bak.symlinkevil"
	if err := os.Symlink(binPath, symlinkBak); err != nil {
		t.Fatalf("create symlink backup: %v", err)
	}
	if _, err := selfupdate.FindBackupBySHA256(binPath, strings.Repeat("e", 64)); !fault.HasCode(err, selfupdate.ErrorCodeRollbackUnavailable) {
		t.Fatalf("expected rollback unavailable for wrong SHA, got %v", err)
	}

	oldSHA := sha256Hex(oldBytes)
	matched, err := selfupdate.FindBackupBySHA256(binPath, oldSHA)
	if err != nil || matched == symlinkBak {
		t.Fatalf("FindBackupBySHA256 = %q, err = %v", matched, err)
	}

	rbRes, err := updater.Run(t.Context(), &selfupdate.Request{Rollback: true, ExpectedSHA256: oldSHA})
	if err != nil {
		t.Fatalf("manual rollback failed: %v", err)
	}
	if rbRes.Status != selfupdate.StatusRolledBack || !rbRes.RolledBack || rbRes.TargetCommit != "11111111" {
		t.Fatalf("unexpected manual rollback result: %+v", rbRes)
	}
	afterManualRB, _ := os.ReadFile(binPath)
	if !bytes.Equal(afterManualRB, oldBytes) {
		t.Fatalf("manual rollback did not restore previous binary")
	}
}

func TestUpdaterPinnedDownloadHostEnforcement(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v0.9.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}

	key := generateTestMinisignKey(t)
	newBytes := makeExecutableScript(t, "v1.0.0", "abcdef12")
	archive := makeTarGz(t, map[string][]byte{"aura": newBytes})
	checksumLine := sha256Hex(archive) + "  aura-linux-amd64.tar.gz\n"
	comment := formatTrustedComment("anggasct/aura", "v1.0.0", "v1.0.0", "abcdef12", "native-linux", 1766534400)
	sigBytes := signTestMinisign(t, key, []byte(checksumLine), comment, true)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/anggasct/aura/releases/tags/unpinned":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.0",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": "https://evil.example.com/aura.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt"},
					{"name": "SHA256SUMS.txt.minisig", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt.minisig"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/wrong-repo-host":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.0",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": "https://github.com/attacker/aura/releases/download/v1.0.0/aura-linux-amd64.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt"},
					{"name": "SHA256SUMS.txt.minisig", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt.minisig"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/traversal-dotdot":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.0",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": "https://github.com/anggasct/aura/releases/download/../../../../attacker/aura/releases/download/v1.0.0/aura.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt"},
					{"name": "SHA256SUMS.txt.minisig", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt.minisig"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/traversal-encoded":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.0",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": "https://github.com/anggasct/aura/releases/download/%2e%2e/%2e%2e/attacker/aura/releases/download/v1.0.0/aura.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt"},
					{"name": "SHA256SUMS.txt.minisig", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt.minisig"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/empty-download-prefix":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.0",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": "https://github.com/anggasct/aura/releases/download/"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt"},
					{"name": "SHA256SUMS.txt.minisig", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt.minisig"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/redirect":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.0",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/redirect"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt"},
					{"name": "SHA256SUMS.txt.minisig", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt.minisig"},
				},
			})
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(checksumLine))
		case "/dl/SHA256SUMS.txt.minisig":
			_, _ = w.Write(sigBytes)
		case "/dl/redirect":
			http.Redirect(w, r, "https://evil.example.com/aura.tar.gz", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srv.Client(),
		APIBaseURL:      srv.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.9.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, tag := range []string{"unpinned", "wrong-repo-host", "traversal-dotdot", "traversal-encoded", "empty-download-prefix", "redirect"} {
		if _, err := updater.Run(t.Context(), &selfupdate.Request{Version: tag}); !fault.HasCode(err, selfupdate.ErrorCodeNetworkFailed) {
			t.Fatalf("tag %q: expected network error for unpinned host, got %v", tag, err)
		}
	}
}

func TestUpdaterPrunesBackupsBeyondRetention(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	if err := os.WriteFile(binPath, makeExecutableScript(t, "v0.1.0", "11111111"), 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	baseTime := time.Now().Add(-10 * time.Minute)
	for i := range 4 {
		bak := fmt.Sprintf("%s.bak.aaaaaaaaaaa%d", binPath, i)
		if err := os.WriteFile(bak, makeExecutableScript(t, "v0.0.1", "00000001"), 0o755); err != nil {
			t.Fatalf("write backup: %v", err)
		}
		ts := baseTime.Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(bak, ts, ts)
	}
	key := generateTestMinisignKey(t)
	archive := makeTarGz(t, map[string][]byte{"aura": makeExecutableScript(t, "v0.2.0", "22222222")})
	srv := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v0.2.0",
		commit:       "2222222222222222222222222222222222222222",
		archiveBytes: archive,
		serveLatest:  true,
	})
	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srv.Client(),
		APIBaseURL:      srv.URL,
		PinnedPublicKey: key.pubB64,
		Service:         &testService{},
		Current:         selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := updater.Run(t.Context(), &selfupdate.Request{KeepBackups: 2}); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	bakCount := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "aura.bak.") {
			bakCount++
		}
	}
	if bakCount != 2 {
		t.Fatalf("backup count = %d, want 2", bakCount)
	}
}

func TestUpdaterSecurityEdgeCases(t *testing.T) {
	t.Parallel()
	if _, err := selfupdate.New(&selfupdate.Deps{APIBaseURL: "https://user:pass@api.github.com"}); !fault.HasCode(err, selfupdate.ErrorCodeInvalidArgument) {
		t.Fatalf("expected userinfo rejection in APIBaseURL, got %v", err)
	}

	ctrl := selfupdate.NewSystemdController(nil)
	if _, err := ctrl.IsActive(t.Context(), "--help"); !fault.HasCode(err, selfupdate.ErrorCodeInvalidArgument) {
		t.Fatalf("expected leading-dash service rejection, got %v", err)
	}
	if err := ctrl.Restart(t.Context(), "-bad"); !fault.HasCode(err, selfupdate.ErrorCodeInvalidArgument) {
		t.Fatalf("expected leading-dash service restart rejection, got %v", err)
	}
}
