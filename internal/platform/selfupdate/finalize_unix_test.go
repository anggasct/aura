//go:build unix

package selfupdate_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/selfupdate"
)

func TestJobManagerApplyPhasesIdempotencyLockConflictAndRollback(t *testing.T) {
	t.Parallel()
	storageDir := t.TempDir()
	dbPath := filepath.Join(storageDir, "aura.db")
	db := openTestAuraDB(t, dbPath)
	defer func() { _ = db.Close() }()

	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "aura")
	oldBytes := makeExecutableScript(t, "v0.3.0", "11111111")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}

	key := generateTestMinisignKey(t)
	newBytes := makeExecutableScript(t, "v0.4.0", "22222222")
	archive := makeTarGz(t, map[string][]byte{"aura": newBytes})
	archiveSHA := sha256Hex(archive)
	srv := newSignedReleaseServer(t, releaseFixtureOpts{
		key:          key,
		tag:          "v0.4.0",
		commit:       "2222222222222222222222222222222222222222",
		archiveBytes: archive,
		serveLatest:  true,
	})

	updater, err := selfupdate.New(&selfupdate.Deps{
		HTTPClient:      srv.Client(),
		APIBaseURL:      srv.URL,
		PinnedPublicKey: key.pubB64,
		Current:         selfupdate.BuildMeta{Version: "v0.3.0", Commit: "11111111", Profile: "native-linux"},
		GOOS:            "linux",
		GOARCH:          "amd64",
		BinaryPath:      binPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var phases []selfupdate.JobPhase
	svc := &fakeLifecycleService{active: true}
	mgr, err := selfupdate.NewJobManager(&selfupdate.JobManagerDeps{
		Updater:     updater,
		DB:          db,
		StoragePath: storageDir,
		ConfigPath:  "/etc/aura/config.yaml",
		ServiceName: "aura.service",
		ProbeURL:    "http://127.0.0.1:8281/readyz",
		Service:     svc,
		OnProgress: func(_ context.Context, evt selfupdate.JobProgressEvent) {
			phases = append(phases, evt.State)
		},
		HostingCheck: func(context.Context) selfupdate.HostingStatus {
			return selfupdate.HostingStatus{Mode: selfupdate.HostingModeSystemdBinary, UpdateSupported: true}
		},
	})
	if err != nil {
		t.Fatalf("NewJobManager: %v", err)
	}

	state, err := mgr.ExecuteApply(t.Context(), &selfupdate.ApplyJobRequest{
		Channel:        selfupdate.ChannelStable,
		TargetVersion:  "v0.4.0",
		ExpectedSHA256: archiveSHA,
		IdempotencyKey: "req-1",
	})
	if err != nil {
		t.Fatalf("ExecuteApply: %v", err)
	}
	if state.State != selfupdate.JobPhaseRestarting || state.ExpectedVersion != "v0.4.0" || state.ExpectedCommit != "22222222" {
		t.Fatalf("unexpected apply state: %+v", state)
	}
	wantPhases := []selfupdate.JobPhase{
		selfupdate.JobPhaseDownloading,
		selfupdate.JobPhaseVerifying,
		selfupdate.JobPhaseBackingUp,
		selfupdate.JobPhaseSwapping,
		selfupdate.JobPhaseRestarting,
	}
	if len(phases) != len(wantPhases) {
		t.Fatalf("phases = %v, want %v", phases, wantPhases)
	}
	for i := range wantPhases {
		if phases[i] != wantPhases[i] {
			t.Fatalf("phase[%d] = %q, want %q", i, phases[i], wantPhases[i])
		}
	}
	if svc.spawnCalls.Load() != 1 || svc.spawnConfigPath != "/etc/aura/config.yaml" {
		t.Fatalf("watchdog spawn = calls:%d config:%q", svc.spawnCalls.Load(), svc.spawnConfigPath)
	}

	deduped, err := mgr.ExecuteApply(t.Context(), &selfupdate.ApplyJobRequest{
		Channel:        selfupdate.ChannelStable,
		TargetVersion:  "v0.4.0",
		ExpectedSHA256: archiveSHA,
		IdempotencyKey: "req-1",
	})
	if err != nil {
		t.Fatalf("idempotent ExecuteApply: %v", err)
	}
	if deduped.JobID != state.JobID || svc.spawnCalls.Load() != 1 {
		t.Fatalf("expected idempotent hit returning same job %q, got %q", state.JobID, deduped.JobID)
	}

	lockFile, err := os.OpenFile(filepath.Join(storageDir, "selfupdate", "update.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	defer func() { _ = lockFile.Close() }()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("flock: %v", err)
	}
	if _, err := mgr.ExecuteApply(t.Context(), &selfupdate.ApplyJobRequest{
		Channel:        selfupdate.ChannelStable,
		TargetVersion:  "v0.4.0",
		ExpectedSHA256: archiveSHA,
		IdempotencyKey: "req-2",
	}); !fault.HasCode(err, selfupdate.ErrorCodeInProgress) {
		t.Fatalf("expected in-progress conflict while lock held, got %v", err)
	}
	oldSHA := sha256Hex(oldBytes)
	if _, err := mgr.ExecuteRollback(t.Context(), &selfupdate.RollbackJobRequest{
		TargetVersion:  "v0.3.0",
		TargetSHA256:   oldSHA,
		IdempotencyKey: "rb-locked",
	}); !fault.HasCode(err, selfupdate.ErrorCodeInProgress) {
		t.Fatalf("expected rollback in-progress conflict while lock held, got %v", err)
	}
	_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)

	rbState, err := mgr.ExecuteRollback(t.Context(), &selfupdate.RollbackJobRequest{
		TargetVersion:  "v0.3.0",
		TargetSHA256:   oldSHA,
		IdempotencyKey: "rb-1",
	})
	if err != nil {
		t.Fatalf("ExecuteRollback: %v", err)
	}
	if rbState.Action != selfupdate.ActionRollback || rbState.State != selfupdate.JobPhaseRestarting || rbState.ExpectedVersion != "v0.3.0" {
		t.Fatalf("unexpected rollback state: %+v", rbState)
	}
	restoredNow, _ := os.ReadFile(binPath)
	if !bytes.Equal(restoredNow, oldBytes) {
		t.Fatalf("ExecuteRollback did not swap exact-SHA backup binary into place")
	}
	rbDedup, err := mgr.ExecuteRollback(t.Context(), &selfupdate.RollbackJobRequest{
		TargetVersion:  "v0.3.0",
		TargetSHA256:   oldSHA,
		IdempotencyKey: "rb-1",
	})
	if err != nil || rbDedup.JobID != rbState.JobID {
		t.Fatalf("expected idempotent rollback hit %q, got %q err=%v", rbState.JobID, rbDedup.JobID, err)
	}
}
