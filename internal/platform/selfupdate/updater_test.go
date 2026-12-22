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
	return []byte(fmt.Sprintf("#!/usr/bin/env sh\nprintf '{\"version\":%q,\"commit\":%q,\"platform\":\"linux/amd64\",\"profile\":\"native-linux\"}\\n'\n", version, commit))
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

func newReleaseServer(t *testing.T, tag, commit string, archiveBytes []byte, checksumOverride string) *httptest.Server {
	t.Helper()
	assetName := "aura-linux-amd64.tar.gz"
	checksumLine := fmt.Sprintf("%s  %s\n", sha256Hex(archiveBytes), assetName)
	if checksumOverride != "" {
		checksumLine = checksumOverride
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/anggasct/aura/releases/latest":
			http.NotFound(w, r)
		case "/repos/anggasct/aura/releases/tags/" + tag:
			w.Header().Set("Content-Type", "application/json")
			payload := map[string]any{
				"tag_name":         tag,
				"target_commitish": commit,
				"prerelease":       tag == "server-latest",
				"body":             fmt.Sprintf("Rolling build (`%s`).", commit[:min(8, len(commit))]),
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/download/" + assetName},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/download/SHA256SUMS.txt"},
				},
			}
			_ = json.NewEncoder(w).Encode(payload)
		case "/download/" + assetName:
			_, _ = w.Write(archiveBytes)
		case "/download/SHA256SUMS.txt":
			_, _ = w.Write([]byte(checksumLine))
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

	newCommit := "fc1d09f75dd6464c795d5c4128bf6e0bb22acce9"
	newBytes := makeExecutableScript(t, "fc1d09f7", "fc1d09f7")
	archive := makeTarGz(t, map[string][]byte{"aura": newBytes})
	srv := newReleaseServer(t, "server-latest", newCommit, archive, "")
	svc := &testService{active: true}

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Service:    svc,
		Current:    selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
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
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Service:    svc,
		Current:    selfupdate.BuildMeta{Version: "fc1d09f7", Commit: "fc1d09f7"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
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

func TestUpdaterRejectsTamperedChecksumAndTraversal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v0.1.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	archive := makeTarGz(t, map[string][]byte{"aura": makeExecutableScript(t, "v0.2.0", "22222222")})
	badChecksum := strings.Repeat("0", 64) + "  aura-linux-amd64.tar.gz\n"
	srvBadHash := newReleaseServer(t, "server-latest", "2222222222222222222222222222222222222222", archive, badChecksum)

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient: srvBadHash.Client(),
		APIBaseURL: srvBadHash.URL,
		Service:    &testService{},
		Current:    selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := updater.Run(t.Context(), &selfupdate.Request{}); !fault.HasCode(err, selfupdate.ErrorCodeChecksumMismatch) {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}

	traversalArchive := makeTarGz(t, map[string][]byte{"../evil": []byte("nope"), "aura": oldBytes})
	srvTraversal := newReleaseServer(t, "server-latest", "3333333333333333333333333333333333333333", traversalArchive, "")
	updater2, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient: srvTraversal.Client(),
		APIBaseURL: srvTraversal.URL,
		Service:    &testService{},
		Current:    selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := updater2.Run(t.Context(), &selfupdate.Request{}); !fault.HasCode(err, selfupdate.ErrorCodeArchiveInvalid) {
		t.Fatalf("expected archive invalid error on traversal, got %v", err)
	}
	stillOld, _ := os.ReadFile(binPath)
	if !bytes.Equal(stillOld, oldBytes) {
		t.Fatalf("failed updates must leave installed binary untouched")
	}
}

func TestUpdaterAutoRollbackOnFailedReadinessAndManualRollback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v0.1.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	newBytes := makeExecutableScript(t, "v0.2.0", "22222222")
	archive := makeTarGz(t, map[string][]byte{"aura": newBytes})
	srv := newReleaseServer(t, "server-latest", "2222222222222222222222222222222222222222", archive, "")
	svc := &testService{active: true, failReadyOnce: true}

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Service:    svc,
		Current:    selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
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
	rbRes, err := updater.Run(t.Context(), &selfupdate.Request{Rollback: true})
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
	archive := makeTarGz(t, map[string][]byte{"aura": makeExecutableScript(t, "v0.2.0", "22222222")})
	srv := newReleaseServer(t, "server-latest", "2222222222222222222222222222222222222222", archive, "")
	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Service:    &testService{},
		Current:    selfupdate.BuildMeta{Version: "v0.1.0", Commit: "11111111"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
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

func TestUpdaterStableReleaseAndSecurityGuards(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v0.9.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}

	newBytes := makeExecutableScript(t, "v1.0.0", "abcdef12")
	archive := makeTarGz(t, map[string][]byte{"aura": newBytes})
	assetName := "aura_1.0.0_linux_amd64.tar.gz"
	checksumLine := fmt.Sprintf("%s  %s\n", sha256Hex(archive), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/anggasct/aura/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.0",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/dl/" + assetName},
					{"name": "checksums.txt", "browser_download_url": srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/insecure":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.1",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": "http://example.com/aura.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": "http://example.com/SHA256SUMS.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(archive)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(checksumLine))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Service:    &testService{},
		Current:    selfupdate.BuildMeta{Version: "v0.9.0", Commit: "11111111"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := updater.Run(t.Context(), &selfupdate.Request{Rollback: true}); !fault.HasCode(err, selfupdate.ErrorCodeRollbackUnavailable) {
		t.Fatalf("expected rollback unavailable, got %v", err)
	}
	if _, err := updater.Run(t.Context(), &selfupdate.Request{Version: "insecure"}); !fault.HasCode(err, selfupdate.ErrorCodeNetworkFailed) {
		t.Fatalf("expected insecure non-HTTPS download rejection, got %v", err)
	}

	res, err := updater.Run(t.Context(), &selfupdate.Request{Version: "latest"})
	if err != nil {
		t.Fatalf("stable update failed: %v", err)
	}
	if res.Status != selfupdate.StatusUpdated || res.TargetTag != "v1.0.0" || res.TargetVersion != "v1.0.0" {
		t.Fatalf("unexpected stable update result: %+v", res)
	}
}

func TestUpdaterSecurityEdgeCasesAndTaggedChangelog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "aura")
	oldBytes := makeExecutableScript(t, "v1.0.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}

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

	var symlinkBuf bytes.Buffer
	gz := gzip.NewWriter(&symlinkBuf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}); err != nil {
		t.Fatalf("write symlink header: %v", err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "aura", Mode: 0o755, Size: int64(len(oldBytes)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("write aura header: %v", err)
	}
	if _, err := tw.Write(oldBytes); err != nil {
		t.Fatalf("write aura content: %v", err)
	}
	_ = tw.Close()
	_ = gz.Close()
	symlinkArchive := symlinkBuf.Bytes()

	corruptBinary := []byte("#!/usr/bin/env sh\necho not-json\n")
	corruptArchive := makeTarGz(t, map[string][]byte{"aura": corruptBinary})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/anggasct/aura/releases/tags/v1.0.0":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":         "v1.0.0",
				"target_commitish": "main",
				"body":             "Changelog mentions `deadbeef` from earlier commit.",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/corrupt.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/corrupt.sha"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/symlink":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":         "symlink",
				"target_commitish": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/symlink.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/symlink.sha"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/corrupt":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":         "corrupt",
				"target_commitish": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/corrupt.tar.gz"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/corrupt.sha"},
				},
			})
		case "/repos/anggasct/aura/releases/tags/redirect":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":         "redirect",
				"target_commitish": "cccccccccccccccccccccccccccccccccccccccc",
				"assets": []map[string]any{
					{"name": "aura-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/redirect"},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/corrupt.sha"},
				},
			})
		case "/dl/symlink.tar.gz":
			_, _ = w.Write(symlinkArchive)
		case "/dl/symlink.sha":
			_, _ = w.Write([]byte(sha256Hex(symlinkArchive) + "  aura-linux-amd64.tar.gz\n"))
		case "/dl/corrupt.tar.gz":
			_, _ = w.Write(corruptArchive)
		case "/dl/corrupt.sha":
			_, _ = w.Write([]byte(sha256Hex(corruptArchive) + "  aura-linux-amd64.tar.gz\n"))
		case "/dl/redirect":
			http.Redirect(w, r, "http://example.com/downgrade.tar.gz", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Service:    &testService{},
		Current:    selfupdate.BuildMeta{Version: "v1.0.0", Commit: "11111111"},
		GOOS:       "linux",
		GOARCH:     "amd64",
		BinaryPath: binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tagRes, err := updater.Run(t.Context(), &selfupdate.Request{Version: "v1.0.0", CheckOnly: true})
	if err != nil {
		t.Fatalf("v1.0.0 check failed: %v", err)
	}
	if tagRes.Status != selfupdate.StatusUpToDate || tagRes.UpdateAvailable {
		t.Fatalf("expected v1.0.0 up_to_date despite changelog hex, got %+v", tagRes)
	}

	if _, err := updater.Run(t.Context(), &selfupdate.Request{Version: "symlink"}); !fault.HasCode(err, selfupdate.ErrorCodeArchiveInvalid) {
		t.Fatalf("expected symlink tar rejection, got %v", err)
	}
	if _, err := updater.Run(t.Context(), &selfupdate.Request{Version: "corrupt"}); !fault.HasCode(err, selfupdate.ErrorCodeBinaryInvalid) {
		t.Fatalf("expected corrupt binary rejection, got %v", err)
	}
	if _, err := updater.Run(t.Context(), &selfupdate.Request{Version: "redirect"}); !fault.HasCode(err, selfupdate.ErrorCodeNetworkFailed) {
		t.Fatalf("expected redirect downgrade rejection, got %v", err)
	}
}
