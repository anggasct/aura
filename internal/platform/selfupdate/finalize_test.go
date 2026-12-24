package selfupdate_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openTestAuraDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	migrations, err := sqlite.History(turnstore.Schema(), storage.Schema())
	if err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, migrations); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	return db
}

func TestFinalizeJobRejectsUntrustedStateAndURLsAndInvalidPhases(t *testing.T) {
	t.Parallel()

	t.Run("rejects symlinked state.json", func(t *testing.T) {
		t.Parallel()
		storageDir := t.TempDir()
		suDir := filepath.Join(storageDir, "selfupdate")
		if err := os.MkdirAll(suDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		target := filepath.Join(t.TempDir(), "outside.json")
		if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(suDir, "state.json")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		err := selfupdate.RunFinalizeJob(t.Context(), &selfupdate.FinalizeOptions{StoragePath: storageDir})
		if !fault.HasCode(err, selfupdate.ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid argument for symlink state.json, got %v", err)
		}
	})

	t.Run("rejects insecure permissions on state.json", func(t *testing.T) {
		t.Parallel()
		storageDir := t.TempDir()
		suDir := filepath.Join(storageDir, "selfupdate")
		if err := os.MkdirAll(suDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(suDir, "state.json"), []byte(`{}`), 0o644); err != nil {
			t.Fatalf("write state: %v", err)
		}
		err := selfupdate.RunFinalizeJob(t.Context(), &selfupdate.FinalizeOptions{StoragePath: storageDir})
		if !fault.HasCode(err, selfupdate.ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid argument for 0644 state.json, got %v", err)
		}
	})

	t.Run("rejects non-loopback probe URL and bad path and bad service", func(t *testing.T) {
		t.Parallel()
		badStates := []*selfupdate.JobState{
			{ServiceName: "aura.service", ProbeURL: "http://10.0.0.1:8281/readyz", BinaryPath: "/bin/aura", BinaryBackupPath: "/bin/aura.bak.1"},
			{ServiceName: "aura.service", ProbeURL: "http://example.com/readyz", BinaryPath: "/bin/aura", BinaryBackupPath: "/bin/aura.bak.1"},
			{ServiceName: "aura.service", ProbeURL: "http://127.0.0.1:8281/metrics", BinaryPath: "/bin/aura", BinaryBackupPath: "/bin/aura.bak.1"},
			{ServiceName: "aura.service", ProbeURL: "http://127.0.0.1:8281/readyz?x=1", BinaryPath: "/bin/aura", BinaryBackupPath: "/bin/aura.bak.1"},
			{ServiceName: "--evil", ProbeURL: "http://127.0.0.1:8281/readyz", BinaryPath: "/bin/aura", BinaryBackupPath: "/bin/aura.bak.1"},
		}
		for _, st := range badStates {
			if err := selfupdate.ValidateFinalizeState(st); !fault.HasCode(err, selfupdate.ErrorCodeInvalidArgument) {
				t.Fatalf("expected validation failure for %+v, got %v", st, err)
			}
		}
		if err := selfupdate.ValidateLoopbackReadyzURL("http://127.0.0.1:8281/readyz"); err != nil {
			t.Fatalf("valid IPv4 loopback failed: %v", err)
		}
		if err := selfupdate.ValidateLoopbackReadyzURL("http://[::1]:8281/readyz"); err != nil {
			t.Fatalf("valid IPv6 loopback failed: %v", err)
		}
	})

	t.Run("rejects non-finalizable phases", func(t *testing.T) {
		t.Parallel()
		for _, phase := range []selfupdate.JobPhase{
			selfupdate.JobPhaseIdle,
			selfupdate.JobPhaseDownloading,
			selfupdate.JobPhaseVerifying,
			selfupdate.JobPhaseBackingUp,
			selfupdate.JobPhaseSwapping,
		} {
			storageDir := t.TempDir()
			now := time.Now().UTC()
			if err := selfupdate.WriteJobStateAtomic(storageDir, &selfupdate.JobState{
				JobID:            "job-early",
				Action:           selfupdate.ActionApply,
				State:            phase,
				ServiceName:      "aura.service",
				ProbeURL:         "http://127.0.0.1:8281/readyz",
				BinaryPath:       "/bin/aura",
				BinaryBackupPath: "/bin/aura.bak.1",
				StartedAt:        now,
				UpdatedAt:        now,
			}); err != nil {
				t.Fatalf("WriteJobStateAtomic(%s): %v", phase, err)
			}
			svc := &fakeLifecycleService{}
			err := selfupdate.RunFinalizeJob(t.Context(), &selfupdate.FinalizeOptions{
				StoragePath: storageDir,
				Service:     svc,
			})
			if !fault.HasCode(err, selfupdate.ErrorCodeInvalidArgument) {
				t.Fatalf("phase %q: expected invalid argument, got %v", phase, err)
			}
		}
	})
}

func TestCreatePreUpdateBackupIntegrityAndPruning(t *testing.T) {
	t.Parallel()
	storageDir := t.TempDir()
	dbPath := filepath.Join(storageDir, "aura.db")
	db := openTestAuraDB(t, dbPath)
	defer func() { _ = db.Close() }()

	for i := range 5 {
		jobID := fmt.Sprintf("job-%d", i)
		backupDir, migrations, err := selfupdate.CreatePreUpdateBackup(t.Context(), db, storageDir, jobID)
		if err != nil {
			t.Fatalf("CreatePreUpdateBackup %d: %v", i, err)
		}
		if len(migrations) == 0 {
			t.Fatalf("expected non-empty schema_migration snapshot")
		}
		ts := time.Now().Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(backupDir, ts, ts)
	}

	entries, err := os.ReadDir(filepath.Join(storageDir, "backups"))
	if err != nil {
		t.Fatalf("read backups dir: %v", err)
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "pre-update-") {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("pre-update backup dirs = %d, want 3", count)
	}
}

type fakeLifecycleService struct {
	mu               sync.Mutex
	actions          []string
	active           bool
	watchdogActive   bool
	spawnUnit        string
	spawnBackupBin   string
	spawnConfigPath  string
	spawnCalls       atomic.Int32
	restartErr       error
	waitReadyMatchFn func(ctx context.Context, probeURL string, timeout time.Duration, ver, commit string) (health.ProbeBody, error)
	waitReadyFn      func(ctx context.Context, probeURL string, timeout time.Duration) error
}

func (f *fakeLifecycleService) record(action string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, action)
}

func (f *fakeLifecycleService) IsActive(_ context.Context, unit string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(unit, "aura-selfupdate-") {
		return f.watchdogActive, nil
	}
	return f.active, nil
}

func (f *fakeLifecycleService) Restart(_ context.Context, serviceName string) error {
	f.record("restart:" + serviceName)
	return f.restartErr
}

func (f *fakeLifecycleService) Stop(_ context.Context, serviceName string) error {
	f.record("stop:" + serviceName)
	f.mu.Lock()
	f.active = false
	f.mu.Unlock()
	return nil
}

func (f *fakeLifecycleService) Start(_ context.Context, serviceName string) error {
	f.record("start:" + serviceName)
	f.mu.Lock()
	f.active = true
	f.mu.Unlock()
	return nil
}

func (f *fakeLifecycleService) ResetFailed(_ context.Context, serviceName string) error {
	f.record("reset-failed:" + serviceName)
	return nil
}

func (f *fakeLifecycleService) WaitInactive(_ context.Context, serviceName string, _ time.Duration) error {
	f.record("wait-inactive:" + serviceName)
	return nil
}

func (f *fakeLifecycleService) WaitReady(ctx context.Context, probeURL string, timeout time.Duration) error {
	f.record("wait-ready")
	if f.waitReadyFn != nil {
		return f.waitReadyFn(ctx, probeURL, timeout)
	}
	return nil
}

func (f *fakeLifecycleService) WaitReadyMatch(ctx context.Context, probeURL string, timeout time.Duration, ver, commit string) (health.ProbeBody, error) {
	f.record("wait-ready-match")
	if f.waitReadyMatchFn != nil {
		return f.waitReadyMatchFn(ctx, probeURL, timeout, ver, commit)
	}
	return health.ProbeBody{Status: health.ProbeStatusReady, Version: ver, Commit: commit}, nil
}

func (f *fakeLifecycleService) SpawnWatchdog(_ context.Context, unitName, backupBinaryPath, configPath string) error {
	f.mu.Lock()
	f.spawnUnit = unitName
	f.spawnBackupBin = backupBinaryPath
	f.spawnConfigPath = configPath
	f.mu.Unlock()
	f.spawnCalls.Add(1)
	f.record("spawn:" + unitName)
	return nil
}

func TestBootReconcilerRespectsActiveWatchdogAndRecoversOrphan(t *testing.T) {
	t.Parallel()
	storageDir := t.TempDir()
	now := time.Now().UTC()
	if err := selfupdate.WriteJobStateAtomic(storageDir, &selfupdate.JobState{
		JobID:        "job-orphan",
		Action:       selfupdate.ActionApply,
		State:        selfupdate.JobPhaseRestarting,
		WatchdogUnit: "aura-selfupdate-job-orphan",
		StartedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("WriteJobStateAtomic: %v", err)
	}

	activeSvc := &fakeLifecycleService{watchdogActive: true}
	st, notified, err := selfupdate.ReconcileBootState(t.Context(), selfupdate.ReconcileOptions{
		StoragePath: storageDir,
		Service:     activeSvc,
	})
	if err != nil || notified || st.State != selfupdate.JobPhaseRestarting {
		t.Fatalf("active watchdog must keep state restarting, got state=%+v notified=%t err=%v", st, notified, err)
	}

	inactiveSvc := &fakeLifecycleService{watchdogActive: false}
	st, notified, err = selfupdate.ReconcileBootState(t.Context(), selfupdate.ReconcileOptions{
		StoragePath: storageDir,
		Service:     inactiveSvc,
	})
	if err != nil || !notified || st.State != selfupdate.JobPhaseFailed || st.NotifiedAt == nil {
		t.Fatalf("inactive watchdog must recover orphan to failed and notify, got state=%+v notified=%t err=%v", st, notified, err)
	}
}
